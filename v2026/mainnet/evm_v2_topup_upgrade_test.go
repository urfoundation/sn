// The operator top-up upgrade (evm/src/STSettlement2TopUp.sol) on the e2e
// chain: review builds it from the phase C implementation exactly as phase
// C's own upgrade, upgradeToAndCall(implementation, 0x) through the Safe; the
// pool's deposit signer then tops up its next epoch, which vault2's
// SurplusAssigned and the proxy's OperatorTopUp record; the owner-call
// review's recovery guard counts the top-up as ordinary funding, never as the
// recovery; and neither a phase C nor the same top-up artifact may replace it.
package main

import (
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/ledger"
	"github.com/urfoundation/sn/v2026/stabi"
)

func TestUpgradeSettlement2ToTheOperatorTopUp(t *testing.T) {
	safeOwner := newE2EActor("safe-owner")
	f := &upgradeTestChain{e2eFixture: newE2EFixture(t, e2eDefaultFirst, safeOwner), safeOwner: safeOwner}
	f.installSafe(t)
	f.upgrade(t)
	phaseCArtifact := f.artifact
	topUpArtifact := e2eForgeArtifact(t, "STSettlement2TopUp")
	f.artifact = filepath.Join(t.TempDir(), "STSettlement2TopUp.json")
	if err := os.WriteFile(f.artifact, topUpArtifact.raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadUpgradeArtifact(topUpArtifact.raw)
	if err != nil || loaded.kind() != "operator top-up" {
		t.Fatalf("the top-up artifact loads as %q: %v", loaded.kind(), err)
	}
	implementation := f.upgrade(t)
	if got := common.BytesToAddress(f.chain.wordAt(f.settlement, common.HexToHash(contractImplementationSlot)).Bytes()); got != implementation {
		t.Fatalf("the proxy runs %s, not the top-up implementation %s", got.Hex(), implementation.Hex())
	}
	if _, code, stderr := f.review(); code != 3 || !strings.Contains(stderr, "already runs the operator top-up implementation") {
		t.Fatalf("a second review: exit %d\n%s", code, stderr)
	}
	one := common.BigToHash(common.Big1).Hex()
	if _, code, stderr := f.review("artifact", phaseCArtifact, "salt", one); code != 3 || !strings.Contains(stderr, "would replace it and drop topUp") {
		t.Fatalf("a phase C artifact over the top-up implementation: exit %d\n%s", code, stderr)
	}
	// The rollback to phase C is reviewed only on purpose, and only with the
	// phase C artifact.
	if review, code, stderr := f.review("artifact", phaseCArtifact, "salt", one, "drop-top-up", "true"); code != 0 || review.Settlement2.CurrentImplementation != implementation.Hex() {
		t.Fatalf("the phase C rollback with --drop-top-up: exit %d\n%s", code, stderr)
	}
	if _, code, stderr := f.review("drop-top-up", "true"); code != 2 || !strings.Contains(stderr, "--drop-top-up goes only with the phase C artifact") {
		t.Fatalf("--drop-top-up with the top-up artifact: exit %d\n%s", code, stderr)
	}

	// A recovery still open over the pool's next epoch, as epoch 3's was on
	// mainnet before epoch 8.
	topUp := stabi.NewSTSettlement2TopUp()
	next := new(big.Int).Add(e2eView(f.e2eFixture, f.vault2, e2eVault2Binding.PackLastFundedEpoch(e2eRao(e2eNoID)), e2eVault2Binding.UnpackLastFundedEpoch), common.Big1)
	const recovery = 3_000_000_000
	schedule := &ledger.RecoverySchedule{Vault: f.vault2, NoID: e2eNoID, Sources: []ledger.Recovery{{Epoch: 1, Amount: recovery}}, FromBlock: 1, ThroughEpoch: next.Uint64() + 1}
	settlement2RecoverySchedule = func(vault [20]byte, noID uint64) *ledger.RecoverySchedule {
		if vault == schedule.Vault && noID == schedule.NoID {
			copied := *schedule
			return &copied
		}
		return nil
	}
	t.Cleanup(func() { settlement2RecoverySchedule = ledger.ScheduledRecovery })

	// The deposit signer tops up the next epoch with what its wallet gave
	// vault2's coldkey on the deposit hotkey; no one else may.
	const amount = 700_000_000
	f.chain.emit(f.deposit, f.vault2Coldkey, e2eRao(amount))
	call := topUp.PackTopUp(e2eRao(e2eNoID), next, e2eRao(amount))
	if _, err := f.chain.call(f.settlement, call); err == nil {
		t.Fatal("an anonymous top-up passed")
	}
	receipt := f.must(f.depositSigner, f.settlement, nil, call)
	parsed, err := stabi.STSettlement2TopUpMetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	if !f.logged(receipt, f.settlement, parsed.Events["OperatorTopUp"].ID, common.BigToHash(e2eRao(e2eNoID)), common.BigToHash(next), f.deposit) ||
		!f.logged(receipt, f.vault2, f.vault2ABI.Events["SurplusAssigned"].ID, common.BigToHash(e2eRao(e2eNoID)), common.BigToHash(next)) {
		t.Fatal("the top-up logged no OperatorTopUp or SurplusAssigned")
	}
	if got := f.chain.stake(f.deposit, f.vault2Coldkey); got.Sign() != 0 {
		t.Fatalf("vault2's coldkey still holds %s on the deposit hotkey", got)
	}
	f.requireConservation()

	// The top-up placed none of the recovery: the owner's assignment must
	// still place all of it, in one call.
	f.chain.emit(f.escrowV1, f.vault2Coldkey, e2eRao(recovery))
	f.must(f.anyone, f.vault2, nil, e2eVault2Binding.PackAbsorbStake(f.escrowV1))
	short := new(big.Int).SetUint64(recovery - 1)
	if _, code, stderr := f.ownerCall("--function", "assignSurplus", "--no-id", "1", "--epoch", next.String(), "--amount", short.String()); code != 3 || !strings.Contains(stderr, "leaves 1 rao of the scheduled recovery unplaced") {
		t.Fatalf("a short assignment beside a top-up: exit %d\n%s", code, stderr)
	}
	review, code, stderr := f.ownerCall("--function", "assignSurplus", "--no-id", "1", "--epoch", next.String(), "--amount", new(big.Int).SetUint64(recovery).String())
	if code != 0 || review.Chain["recovery_unplaced"] != new(big.Int).SetUint64(recovery).String() {
		t.Fatalf("the assignment placing the recovery: exit %d %+v\n%s", code, review.Chain, stderr)
	}
}
