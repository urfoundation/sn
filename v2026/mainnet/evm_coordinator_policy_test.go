// owner-call-coordinator runs on the e2e chain: the v1 coordinator under the
// shipped mainnet policy hash (deploy/mainnet/policy-v1.yml) from epoch 2, the
// pinned Safe 1.4.1 owning it, and pool 1 registered for v2 from epoch 2. The
// owner sends exactly the execTransaction review prints, and STSettlement2
// then closes the new version's epochs inside the wider window.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

// coordinatorPolicyRun runs owner-call-coordinator over the chain's
// coordinator, with the shipped mainnet policy unless args name another.
func (self *upgradeTestChain) coordinatorPolicyRun(command string, args ...string) (string, int, string) {
	self.t.Helper()
	full := []string{command, "--rpc", self.chain.server.URL, "--coordinator", self.coordinator.Hex(), "--function", "schedulePolicy"}
	if !strings.Contains(strings.Join(args, " "), "--protocol-policy") {
		full = append(full, "--protocol-policy", filepath.Join("..", "deploy", "mainnet", "policy-v1.yml"))
	}
	if command == "review" {
		full = append(full, "--safe", self.safe.Hex())
	}
	full = append(full, args...)
	var stdout, stderr bytes.Buffer
	code := runCoordinatorPolicyCommand(context.Background(), full, &stdout, &stderr)
	return stdout.String(), code, stderr.String()
}

func (self *upgradeTestChain) coordinatorPolicyReview(epoch, window uint64) (coordinatorPolicyReview, int, string) {
	self.t.Helper()
	stdout, code, stderr := self.coordinatorPolicyRun("review", "--effective-epoch", strconv.FormatUint(epoch, 10), "--root-commit-window-blocks", strconv.FormatUint(window, 10))
	var result coordinatorPolicyReview
	if code == 0 {
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			self.t.Fatalf("review output: %v\n%s", err, stdout)
		}
	}
	return result, code, stderr
}

func (self *upgradeTestChain) coordinatorVersion(index uint64) stabi.STCoordinatorPolicySnapshot {
	return e2eView(self.e2eFixture, self.coordinator, e2eCoordinatorBinding.PackPolicyByIndex(e2eRao(index)), e2eCoordinatorBinding.UnpackPolicyByIndex)
}

// newCoordinatorPolicyTestChain is the e2e chain at epoch 2, its coordinator
// carrying the shipped mainnet hash in the production cadence from epoch 2,
// still owned by the deployer: the version in force and the policy hash.
func newCoordinatorPolicyTestChain(t *testing.T) (*upgradeTestChain, stabi.STCoordinatorPolicySnapshot, [32]byte) {
	t.Helper()
	safeOwner := newE2EActor("safe-owner")
	f := &upgradeTestChain{e2eFixture: newE2EFixture(t, e2eDefaultFirst, safeOwner), safeOwner: safeOwner}
	f.installSafe(t)
	mainnet, err := protocol.LoadPolicy(filepath.Join("..", "deploy", "mainnet", "policy-v1.yml"))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := mainnet.Hash()
	if err != nil {
		t.Fatal(err)
	}
	// From epoch 2 the coordinator carries the shipped mainnet hash, in the
	// production cadence it already has (50,400 / 1,200 / 14,400 / 120).
	production := f.coordinatorVersion(1)
	if production.EpochBlocks != 50_400 || production.RootCommitWindowBlocks != 1_200 || production.FinalizeOffsetBlocks != 14_400 || production.CloseGraceBlocks != 120 {
		t.Fatalf("the e2e production cadence is not mainnet's: %+v", production)
	}
	production.PolicyHash, production.EffectiveEpoch = hash, 2
	f.must(f.owner, f.coordinator, nil, e2eCoordinatorBinding.PackSchedulePolicy(production))
	f.chain.rollTo(f.end(1) + 1)
	if current := e2eView(f.e2eFixture, f.coordinator, e2eCoordinatorBinding.PackCurrentEpoch(), e2eCoordinatorBinding.UnpackCurrentEpoch); current.Uint64() != 2 {
		t.Fatalf("current epoch %s, want 2", current)
	}
	return f, production, hash
}

// The owner's decision of 2026-12-14: the root commit window widens from 1,200
// to 14,400 blocks from a later epoch, through the Safe, under the same hash.
func TestOwnerCallCoordinatorWidensTheRootCommitWindowThroughTheSafe(t *testing.T) {
	f, production, hash := newCoordinatorPolicyTestChain(t)

	if _, code, stderr := f.coordinatorPolicyReview(3, 14_400); code != 3 || !strings.Contains(stderr, "not the Safe") {
		t.Fatalf("a review while another account owns the coordinator: exit %d\n%s", code, stderr)
	}
	f.must(f.owner, f.coordinator, nil, e2eCoordinatorBinding.PackTransferOwnership(f.safe))

	for _, refusal := range []struct {
		name, want    string
		epoch, window uint64
		args          []string
	}{
		{name: "the current epoch", want: "must be after the current epoch 2", epoch: 2, window: 14_400},
		{name: "past the finalize offset", want: "the coordinator refuses a 14401-block root commit window", epoch: 3, window: 14_401},
		{name: "below the signed window", want: "validators stop on a 1199-block root commit window", epoch: 3, window: 1_199},
		{name: "no change", want: "already 1200 blocks", epoch: 3, window: 1_200},
		{name: "another policy", want: "the protocol policy hashes to", epoch: 3, window: 14_400, args: []string{"--protocol-policy", filepath.Join("..", "deploy", "testnet", "policy-v1.yml")}},
	} {
		args := append([]string{"--effective-epoch", strconv.FormatUint(refusal.epoch, 10), "--root-commit-window-blocks", strconv.FormatUint(refusal.window, 10)}, refusal.args...)
		if _, code, stderr := f.coordinatorPolicyRun("review", args...); code != 3 || !strings.Contains(stderr, refusal.want) {
			t.Fatalf("%s: exit %d, want 3 naming %q\n%s", refusal.name, code, refusal.want, stderr)
		}
	}
	for _, usage := range [][]string{
		{"--effective-epoch", "3"},
		{"--effective-epoch", "3", "--root-commit-window-blocks", "0"},
		{"--effective-epoch", "3", "--root-commit-window-blocks", "14400", "--function", "assignSurplus"},
	} {
		if _, code, _ := f.coordinatorPolicyRun("review", usage...); code != 2 {
			t.Fatalf("%v: exit %d, want 2", usage, code)
		}
	}
	if _, code, stderr := f.coordinatorPolicyRun("readback", "--effective-epoch", "3", "--root-commit-window-blocks", "14400"); code != 3 || !strings.Contains(stderr, "no version after the first takes effect at epoch 3") {
		t.Fatalf("a readback before the send: exit %d\n%s", code, stderr)
	}

	review, code, stderr := f.coordinatorPolicyReview(3, 14_400)
	if code != 0 {
		t.Fatalf("review: exit %d\n%s", code, stderr)
	}
	want := production
	want.EffectiveEpoch, want.EffectiveBlock, want.RootCommitWindowBlocks = 3, f.end(2), 14_400
	if review.Next != coordinatorPolicyVersionOf(want) || review.LastScheduled != coordinatorPolicyVersionOf(f.coordinatorVersion(2)) || review.InForce != review.LastScheduled ||
		review.PolicyDocumentHash != common.Hash(hash).Hex() || review.CurrentEpoch != 2 || review.PolicyCount != 3 || review.MaxPolicyVersions != 64 ||
		!review.CallPreflight.Ran || !review.Preflight.Ran || review.Owner != f.safe.Hex() || review.Safe.Nonce != "0" ||
		review.SafeTx.To != f.coordinator.Hex() || review.SafeTx.Function != coordinatorSchedulePolicyFunction || review.SafeTx.Args["next.rootCommitWindowBlocks"] != "14400" ||
		review.SafeTx.Data != hexutil.Encode(e2eCoordinatorBinding.PackSchedulePolicy(want)) || review.OwnerTx.From != f.safeOwner.address.Hex() || review.OwnerTx.To != f.safe.Hex() ||
		review.SafeTx.SafeTxHash != f.safeHash(settlement2UpgradeReview{SafeTx: review.SafeTx}).Hex() {
		t.Fatalf("review %+v", review)
	}

	// The owner sends the execTransaction review printed.
	f.must(f.safeOwner, f.safe, nil, hexutil.MustDecode(review.OwnerTx.Data))
	if count := e2eView(f.e2eFixture, f.coordinator, e2eCoordinatorBinding.PackPolicyCount(), e2eCoordinatorBinding.UnpackPolicyCount); count.Uint64() != 4 {
		t.Fatalf("policy count %s, want 4", count)
	}
	for epoch, window := range map[uint64]uint64{2: 1_200, 3: 14_400, 4: 14_400} {
		if at := e2eView(f.e2eFixture, f.coordinator, e2eCoordinatorBinding.PackPolicyAt(e2eRao(epoch)), e2eCoordinatorBinding.UnpackPolicyAt); at.RootCommitWindowBlocks != window || common.Hash(at.PolicyHash) != common.Hash(hash) {
			t.Fatalf("policyAt(%d): window %d, hash %x", epoch, at.RootCommitWindowBlocks, at.PolicyHash)
		}
	}
	stdout, code, stderr := f.coordinatorPolicyRun("readback", "--effective-epoch", "3", "--root-commit-window-blocks", "14400")
	var readback coordinatorPolicyReadback
	if code != 0 || json.Unmarshal([]byte(stdout), &readback) != nil || readback.Index != 3 || readback.Scheduled != review.Next || readback.Previous != review.LastScheduled {
		t.Fatalf("readback: exit %d %+v\n%s", code, readback, stderr)
	}
	if _, code, stderr := f.coordinatorPolicyRun("readback", "--effective-epoch", "3", "--root-commit-window-blocks", "7200"); code != 3 || !strings.Contains(stderr, "is not the version before it") {
		t.Fatalf("a readback of another window: exit %d\n%s", code, stderr)
	}

	// STSettlement2 applies each epoch's own window: epoch 2 keeps 1,200
	// blocks, epochs 3 and 4 have 14,400.
	f.chain.rollTo(f.end(2) + 1_201)
	f.refused(f.anyone, f.settlement, nil, e2eSettlementBinding.PackCloseOperatorEpoch(e2eRao(2), e2eRao(e2eNoID)), "InvalidWindow")
	f.chain.rollTo(f.end(3) + 1_201)
	f.must(f.anyone, f.settlement, nil, e2eSettlementBinding.PackCloseOperatorEpoch(e2eRao(3), e2eRao(e2eNoID)))
	f.chain.rollTo(f.end(4) + 14_401)
	f.refused(f.anyone, f.settlement, nil, e2eSettlementBinding.PackCloseOperatorEpoch(e2eRao(4), e2eRao(e2eNoID)), "InvalidWindow")
	if last := e2eView(f.e2eFixture, f.vault2, e2eVault2Binding.PackLastFundedEpoch(e2eRao(e2eNoID)), e2eVault2Binding.UnpackLastFundedEpoch); last.Cmp(big.NewInt(3)) != 0 {
		t.Fatalf("vault2's last funded epoch %s, want 3", last)
	}

	// A version is not reviewed for an epoch that starts within the hour: a
	// reader at its boundary could miss it.
	f.chain.rollTo(f.end(5) - 100)
	if _, code, stderr := f.coordinatorPolicyReview(6, 7_200); code != 3 || !strings.Contains(stderr, "fewer than 300 blocks after the head") {
		t.Fatalf("an epoch starting within the hour: exit %d\n%s", code, stderr)
	}
}

// The owner's decision of 2026-12-15 (D10): raise the campaign deposit cap once
// for about two years in the same Safe call as the wider root commit window, so
// one schedulePolicy spends one of the coordinator's 64 versions. The version
// carries both; readback checks both; a later version may raise the cap alone.
func TestOwnerCallCoordinatorRaisesTheCampaignCapWithTheWindowInOneCall(t *testing.T) {
	f, production, hash := newCoordinatorPolicyTestChain(t)
	f.must(f.owner, f.coordinator, nil, e2eCoordinatorBinding.PackTransferOwnership(f.safe))
	mainnet, err := protocol.LoadPolicy(filepath.Join("..", "deploy", "mainnet", "policy-v1.yml"))
	if err != nil {
		t.Fatal(err)
	}
	reserved := e2eView(f.e2eFixture, f.coordinator, e2eCoordinatorBinding.PackCampaignReserved(), e2eCoordinatorBinding.UnpackCampaignReserved)
	epochCap := production.EpochDepositCapRao
	floor := new(big.Int).SetUint64(mainnet.Deposit.TotalTestCampaignCapRao)
	if epochCap.Cmp(floor) > 0 {
		floor = epochCap
	}
	if least := new(big.Int).Add(reserved, epochCap); least.Cmp(floor) > 0 {
		floor = least
	}
	// About two years of epoch-cap deposits beyond what is reserved.
	raised := new(big.Int).Add(reserved, new(big.Int).Mul(epochCap, big.NewInt(104)))
	review := func(epoch, window uint64, args ...string) (coordinatorPolicyReview, int, string) {
		full := append([]string{"--effective-epoch", strconv.FormatUint(epoch, 10), "--root-commit-window-blocks", strconv.FormatUint(window, 10)}, args...)
		stdout, code, stderr := f.coordinatorPolicyRun("review", full...)
		var result coordinatorPolicyReview
		if code == 0 {
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("review output: %v\n%s", err, stdout)
			}
		}
		return result, code, stderr
	}

	for _, refusal := range []struct{ name, campaign, want string }{
		{name: "no change", campaign: production.CampaignDepositCapRao.String(), want: "campaign deposit cap is already"},
		{name: "below the validators' floor", campaign: new(big.Int).Sub(floor, big.NewInt(1)).String(), want: "campaign deposit cap of"},
	} {
		if _, code, stderr := review(3, 14_400, "--campaign-deposit-cap-rao", refusal.campaign); code != 3 || !strings.Contains(stderr, refusal.want) {
			t.Fatalf("%s: exit %d, want 3 naming %q\n%s", refusal.name, code, refusal.want, stderr)
		}
	}
	for _, campaign := range []string{"0", "-1", "012", "1e14", "abc", "", "0x10"} {
		if _, code, _ := review(3, 14_400, "--campaign-deposit-cap-rao", campaign); code != 2 {
			t.Fatalf("--campaign-deposit-cap-rao %q: exit %d, want 2", campaign, code)
		}
	}

	result, code, stderr := review(3, 14_400, "--campaign-deposit-cap-rao", raised.String())
	if code != 0 {
		t.Fatalf("review: exit %d\n%s", code, stderr)
	}
	want := production
	want.EffectiveEpoch, want.EffectiveBlock, want.RootCommitWindowBlocks, want.CampaignDepositCapRao = 3, f.end(2), 14_400, raised
	if result.Next != coordinatorPolicyVersionOf(want) || result.LastScheduled != coordinatorPolicyVersionOf(f.coordinatorVersion(2)) ||
		result.SafeTx.Args["next.rootCommitWindowBlocks"] != "14400" || result.SafeTx.Args["next.campaignDepositCapRao"] != raised.String() ||
		result.SafeTx.Args["next.epochDepositCapRao"] != epochCap.String() || result.SafeTx.Data != hexutil.Encode(e2eCoordinatorBinding.PackSchedulePolicy(want)) ||
		result.CampaignReserved != reserved.String() || result.NextCampaignDeposits != 104 || !result.CallPreflight.Ran || !result.Preflight.Ran ||
		result.OwnerTx.To != f.safe.Hex() || result.OwnerTx.From != f.safeOwner.address.Hex() {
		t.Fatalf("review %+v", result)
	}

	// The owner sends the execTransaction review printed: one version, both fields.
	f.must(f.safeOwner, f.safe, nil, hexutil.MustDecode(result.OwnerTx.Data))
	if count := e2eView(f.e2eFixture, f.coordinator, e2eCoordinatorBinding.PackPolicyCount(), e2eCoordinatorBinding.UnpackPolicyCount); count.Uint64() != 4 {
		t.Fatalf("policy count %s, want 4", count)
	}
	for epoch, wantVersion := range map[uint64]stabi.STCoordinatorPolicySnapshot{2: production, 3: want} {
		at := e2eView(f.e2eFixture, f.coordinator, e2eCoordinatorBinding.PackPolicyAt(e2eRao(epoch)), e2eCoordinatorBinding.UnpackPolicyAt)
		if at.RootCommitWindowBlocks != wantVersion.RootCommitWindowBlocks || at.CampaignDepositCapRao.Cmp(wantVersion.CampaignDepositCapRao) != 0 || at.EpochDepositCapRao.Cmp(epochCap) != 0 || common.Hash(at.PolicyHash) != common.Hash(hash) {
			t.Fatalf("policyAt(%d): %+v", epoch, at)
		}
	}
	stdout, code, stderr := f.coordinatorPolicyRun("readback", "--effective-epoch", "3", "--root-commit-window-blocks", "14400", "--campaign-deposit-cap-rao", raised.String())
	var readback coordinatorPolicyReadback
	if code != 0 || json.Unmarshal([]byte(stdout), &readback) != nil || readback.Index != 3 || readback.Scheduled != result.Next || readback.Previous != result.LastScheduled {
		t.Fatalf("readback: exit %d %+v\n%s", code, readback, stderr)
	}
	for _, other := range [][]string{
		{"--effective-epoch", "3", "--root-commit-window-blocks", "14400"},
		{"--effective-epoch", "3", "--root-commit-window-blocks", "14400", "--campaign-deposit-cap-rao", new(big.Int).Add(raised, big.NewInt(1)).String()},
	} {
		if _, code, stderr := f.coordinatorPolicyRun("readback", other...); code != 3 || !strings.Contains(stderr, "is not the version before it") {
			t.Fatalf("a readback of %v: exit %d\n%s", other, code, stderr)
		}
	}

	// A later version may raise the cap alone, keeping the window it has.
	again := new(big.Int).Add(raised, epochCap)
	if _, code, stderr := review(4, 14_400); code != 3 || !strings.Contains(stderr, "already 14400 blocks") {
		t.Fatalf("no change at all: exit %d\n%s", code, stderr)
	}
	if result, code, stderr := review(4, 14_400, "--campaign-deposit-cap-rao", again.String()); code != 0 || result.Next.RootCommitWindowBlocks != 14_400 || result.Next.CampaignDepositCapRao != again.String() || result.NextCampaignDeposits != 105 {
		t.Fatalf("a cap raise alone: exit %d %+v\n%s", code, result.Next, stderr)
	}
}

// The campaign cap rules apart from the chain: the validators' floor, at least
// one epoch-cap deposit beyond what is reserved, and the deposits it admits.
func TestCoordinatorPolicyCampaignCap(t *testing.T) {
	alpha := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1_000_000_000)) }
	policy := &protocol.Policy{}
	policy.Deposit.TotalTestCampaignCapRao = 196_000_000_000
	// Mainnet on 2026-12-15: 3,000 alpha epoch cap, 156,000 alpha campaign cap,
	// 3,000 alpha reserved.
	version := stabi.STCoordinatorPolicySnapshot{EpochDepositCapRao: alpha(3_000), CampaignDepositCapRao: alpha(156_000)}
	if got := coordinatorPolicyCampaignDeposits(version, alpha(3_000)); got != 51 {
		t.Fatalf("deposits %d, want 51", got)
	}
	version.CampaignDepositCapRao = alpha(315_000)
	if got := coordinatorPolicyCampaignDeposits(version, alpha(3_000)); got != 104 {
		t.Fatalf("deposits %d, want 104", got)
	}
	if err := coordinatorPolicyCampaignAccepted(policy, version, alpha(3_000)); err != nil {
		t.Fatal(err)
	}
	if got := coordinatorPolicyCampaignDeposits(version, alpha(316_000)); got != 0 {
		t.Fatalf("deposits past the cap %d, want 0", got)
	}
	for _, refused := range []struct {
		campaign, reserved *big.Int
		want               string
	}{
		{campaign: new(big.Int).Sub(alpha(3_000), big.NewInt(1)), reserved: big.NewInt(0), want: "validators stop"},
		{campaign: new(big.Int).Sub(alpha(6_000), big.NewInt(1)), reserved: alpha(3_000), want: "leaves less than one"},
		{campaign: alpha(100_000), reserved: alpha(100_000), want: "leaves less than one"},
	} {
		version.CampaignDepositCapRao = refused.campaign
		if err := coordinatorPolicyCampaignAccepted(policy, version, refused.reserved); err == nil || !strings.Contains(err.Error(), refused.want) {
			t.Fatalf("campaign %s reserved %s: %v, want %q", refused.campaign, refused.reserved, err, refused.want)
		}
	}
	// a small epoch cap: the signed policy's campaign cap is the floor
	version.EpochDepositCapRao, version.CampaignDepositCapRao = big.NewInt(10_000_000_000), big.NewInt(195_999_999_999)
	if err := coordinatorPolicyCampaignAccepted(policy, version, big.NewInt(0)); err == nil || !strings.Contains(err.Error(), "validators stop") {
		t.Fatalf("below the signed campaign cap: %v", err)
	}
	for text, ok := range map[string]bool{"315000000000000": true, "1": true, "0": false, "-1": false, "+5": false, "012": false, " 5": false, "5 ": false, "1e9": false, "": false,
		"115792089237316195423570985008687907853269984665640564039457584007913129639935": true, "115792089237316195423570985008687907853269984665640564039457584007913129639936": false} {
		if _, got := coordinatorPolicyCampaignCap(text); got != ok {
			t.Errorf("coordinatorPolicyCampaignCap(%q) = %v, want %v", text, got, ok)
		}
	}
}
