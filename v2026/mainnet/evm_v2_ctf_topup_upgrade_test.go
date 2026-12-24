// The capture the flag upgrade on mainnet's route since 2026-12-19, when the
// proxy moved to the operator top-up implementation: one timelock operation
// upgrades STSettlement2 to STSettlement2CtfTopUp
// (evm/src/STSettlement2CtfTopUp.sol), STSettlement2Ctf with topUp kept, and
// registers pool 1's CTF pool. On the e2e chain the proxy goes to phase C and
// then to the top-up implementation through the pinned Safe, as mainnet's did,
// and is then owned by the reviewed timelock. Review refuses the
// STSettlement2Ctf artifact there, which would drop topUp, and builds the
// folded call from the combined artifact; after the execute the deposit signer
// tops up through the new implementation, and no later review may drop either
// set of calls.
package main

import (
	"bytes"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/urfoundation/sn/v2026/stabi"
)

// writeArtifact writes a forge artifact for review and returns its path.
func writeCtfTopUpTestArtifact(t *testing.T, artifact *e2eArtifact, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".json")
	if err := os.WriteFile(path, artifact.raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// UP-12: mainnet's route. Over the top-up implementation, review refuses the
// STSettlement2Ctf artifact, whose upgrade would drop topUp, and takes the
// STSettlement2CtfTopUp artifact as the capture the flag upgrade, with the
// same folded call, value and checks. The Safe's owner schedules exactly as
// printed, a stranger executes after 72 h: the proxy runs the new
// implementation with every slot from 0 to 50 unchanged, vault2 holds pool
// 2^32 + 1 under the hotkey derived at execution, and the timelock keeps the
// value less the burn. The deposit signer then tops up pool 1's next epoch
// through the new implementation, and a top-up of the CTF pool is refused
// (NoIdOutOfRange). A second review is refused, and so are the top-up and
// STSettlement2Ctf artifacts, each of which would drop one set of calls.
func TestCtfTopUpUpgradeFromTheTopUpImplementationKeepsTopUp(t *testing.T) {
	f := newCtfTestDeployment(t)
	f.upgrade(t)
	topUpArtifact := e2eForgeArtifact(t, "STSettlement2TopUp")
	f.artifact = writeCtfTopUpTestArtifact(t, topUpArtifact, "STSettlement2TopUp")
	live := f.upgrade(t)
	f.handToTimelock(t, f.timelock)
	if f.implementation() != live {
		t.Fatalf("the proxy runs %s, not the top-up implementation %s", f.implementation(), live)
	}

	// STSettlement2Ctf alone would replace the top-up implementation.
	f.refused("the STSettlement2Ctf artifact over the top-up implementation", "the proxy runs the operator top-up implementation "+live.Hex()+": the capture the flag artifact's upgrade would replace it and drop topUp")

	combined := e2eForgeArtifact(t, "STSettlement2CtfTopUp")
	loaded, err := loadUpgradeArtifact(combined.raw)
	if err != nil || !loaded.ctf || !loaded.topUp || loaded.kind() != "capture the flag with operator top-up" {
		t.Fatalf("the STSettlement2CtfTopUp artifact loads as %q (ctf %t, top-up %t): %v", loaded.kind(), loaded.ctf, loaded.topUp, err)
	}
	f.ctf, f.ctfPath = combined, writeCtfTopUpTestArtifact(t, combined, "STSettlement2CtfTopUp")
	// It goes only through the timelock with the registration, as the
	// STSettlement2Ctf artifact does.
	if _, code, stderr := f.review("artifact", f.ctfPath, "timelock", f.timelock.Hex()); code != 2 || !strings.Contains(stderr, "it requires --no-id, --maximum-burn-rao, --first-epoch and --timelock") {
		t.Fatalf("the combined artifact without the registration: exit %d\n%s", code, stderr)
	}
	operation := f.operation()
	before, code, stderr := f.ctfReview()
	if code != 0 || before.Schema != settlement2CtfUpgradeReviewSchema || before.Settlement2.CurrentImplementation != live.Hex() ||
		before.Implementation.Address != operation.implementation.Hex() || before.Timelock.Call.Data != hexutil.Encode(operation.upgrade) ||
		before.Timelock.Call.ValueWei != ctfTestValue.String() || before.Ctf == nil || before.Ctf.PoolId != "4294967297" {
		t.Fatalf("the combined review: exit %d %+v\n%s", code, before, stderr)
	}
	f.schedule(operation)

	// The execute, as printed, from a stranger.
	execute, code, stderr := f.ctfReview("execute", "true")
	if code != 0 || execute.Timelock.Step != "execute" || !execute.Preflight.Ran {
		t.Fatalf("execute review: exit %d %+v\n%s", code, execute, stderr)
	}
	slots := make([]common.Hash, 51)
	for i := range slots {
		slots[i] = f.chain.wordAt(f.settlement, common.BigToHash(big.NewInt(int64(i))))
	}
	receipt := f.must(f.stranger, f.timelock, nil, hexutil.MustDecode(execute.Timelock.ExecuteTx.Data))
	hotkey := f.ctfHotkey(receipt.BlockNumber.Uint64())
	t.Logf("execute(upgradeToAndCall(STSettlement2CtfTopUp, registerCtfPool)): gas %d", receipt.GasUsed)
	if f.implementation() != operation.implementation || f.state(operation.id) != "done" {
		t.Fatalf("after the execute the proxy runs %s and the operation is %s", f.implementation(), f.state(operation.id))
	}
	for i := range slots {
		if f.chain.wordAt(f.settlement, common.BigToHash(big.NewInt(int64(i)))) != slots[i] {
			t.Fatalf("slot %d changed in the upgrade", i)
		}
	}
	if poolHotkey, firstEpoch, ok := f.ctfPool(); !ok || poolHotkey != hotkey || firstEpoch != ctfTestFirstEpoch {
		t.Fatalf("vault2.pools(2^32 + 1): %s from %d, registered %t; want %s from %d", poolHotkey, firstEpoch, ok, hotkey, ctfTestFirstEpoch)
	}
	if balance := f.chain.balance(f.timelock); balance.Cmp(new(big.Int).Sub(ctfTestValue, ctfTestBurn)) != 0 {
		t.Fatalf("the timelock holds %s", balance)
	}

	// The deposit signer tops up pool 1's next epoch through the new
	// implementation, exactly as through the top-up implementation.
	topUp := stabi.NewSTSettlement2TopUp()
	next := new(big.Int).Add(e2eView(f.e2eFixture, f.vault2, e2eVault2Binding.PackLastFundedEpoch(e2eRao(e2eNoID)), e2eVault2Binding.UnpackLastFundedEpoch), common.Big1)
	target := e2eView(f.e2eFixture, f.settlement, topUp.PackTopUpTarget(e2eRao(e2eNoID)), topUp.UnpackTopUpTarget)
	if target.Epoch.Cmp(next) != 0 || target.Hotkey != f.deposit || target.Signer != f.depositSigner.address {
		t.Fatalf("topUpTarget(1) = %+v, want epoch %s, the deposit hotkey and signer", target, next)
	}
	const amount = 700_000_000
	f.chain.emit(f.deposit, f.vault2Coldkey, e2eRao(amount))
	if failed, revert := f.chain.send(f.stranger.key, &f.settlement, nil, topUp.PackTopUp(e2eRao(e2eNoID), next, e2eRao(amount))); failed.Status != types.ReceiptStatusFailed || f.errorName(revert) != "Unauthorized" {
		t.Fatalf("a stranger's top-up: status %d, revert %s", failed.Status, f.errorName(revert))
	}
	if failed, revert := f.chain.send(f.depositSigner.key, &f.settlement, nil, topUp.PackTopUp(ctfTestPoolId, big.NewInt(ctfTestFirstEpoch), common.Big0)); failed.Status != types.ReceiptStatusFailed || !bytes.HasPrefix(revert, combined.abi.Errors["NoIdOutOfRange"].ID.Bytes()[:4]) {
		t.Fatalf("a top-up of the CTF pool: status %d, revert 0x%x, want NoIdOutOfRange()", failed.Status, revert)
	}
	receipt = f.must(f.depositSigner, f.settlement, nil, topUp.PackTopUp(e2eRao(e2eNoID), next, e2eRao(amount)))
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
	if hotkey2, firstEpoch, ok := f.ctfPool(); !ok || hotkey2 != hotkey || firstEpoch != ctfTestFirstEpoch {
		t.Fatal("the top-up changed the CTF pool")
	}
	f.requireConservation()

	// No later review may drop a set of calls, nor repeat the upgrade.
	f.refused("a review after the upgrade", "the proxy already runs the capture the flag with operator top-up implementation", "execute", "true")
	f.refused("the STSettlement2Ctf artifact after the upgrade", "would replace it and drop topUp", "artifact", writeCtfTopUpTestArtifact(t, e2eForgeArtifact(t, "STSettlement2Ctf"), "STSettlement2Ctf"), "salt", common.BigToHash(common.Big1).Hex())
	if _, code, stderr := f.review("artifact", f.artifact, "timelock", f.timelock.Hex(), "salt", common.BigToHash(common.Big1).Hex()); code != 3 || !strings.Contains(stderr, "the proxy runs the capture the flag implementation") {
		t.Fatalf("the top-up artifact after the upgrade: exit %d\n%s", code, stderr)
	}
}

// UP-13: the STSettlement2CtfTopUp artifact's interface is exactly
// STSettlement2Ctf's and STSettlement2TopUp's together, function for function,
// event for event and error for error, so stabi's STSettlement2 binding (the
// STSettlement2Ctf ABI) and its STSettlement2TopUp binding (what the top-up
// adds) serve the proxy whole, and every caller of either parent keeps its
// selectors. Its creation code is not STSettlement2Ctf's, so the two have
// different CREATE2 addresses.
func TestCtfTopUpArtifactIsCtfAndTopUpTogether(t *testing.T) {
	combined, ctf, topUp := e2eForgeArtifact(t, "STSettlement2CtfTopUp"), e2eForgeArtifact(t, "STSettlement2Ctf"), e2eForgeArtifact(t, "STSettlement2TopUp")
	surface := func(parsed abi.ABI) []string {
		var names []string
		for _, method := range parsed.Methods {
			names = append(names, "function "+method.Sig)
		}
		for _, event := range parsed.Events {
			names = append(names, "event "+event.Sig)
		}
		for _, failure := range parsed.Errors {
			names = append(names, "error "+failure.Sig)
		}
		if parsed.HasReceive() {
			names = append(names, "receive")
		}
		slices.Sort(names)
		return names
	}
	union := slices.Compact(slices.Sorted(slices.Values(append(surface(ctf.abi), surface(topUp.abi)...))))
	if got := surface(combined.abi); !slices.Equal(got, union) {
		t.Fatalf("the combined surface\n%s\nwant STSettlement2Ctf's and STSettlement2TopUp's\n%s", strings.Join(got, "\n"), strings.Join(union, "\n"))
	}
	bound, err := stabi.STSettlement2MetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	added, err := stabi.STSettlement2TopUpMetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Compact(slices.Sorted(slices.Values(append(surface(*bound), surface(*added)...)))); !slices.Equal(got, union) {
		t.Fatalf("stabi binds\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(union, "\n"))
	}
	if crypto.Keccak256Hash(combined.creation) == crypto.Keccak256Hash(ctf.creation) {
		t.Fatal("the combined creation code is STSettlement2Ctf's")
	}
}
