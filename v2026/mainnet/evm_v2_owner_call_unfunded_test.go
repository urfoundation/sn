// --allow-unfunded schedules an assignment through the timelock before
// vault2's surplus covers it, so the 72 h delay runs while the surplus is
// still being funded. These tests run on the e2e chain in mainnet's timelock
// configuration (evm_v2_timelock_test.go): the review records the shortfall
// and accepts exactly the revert InvalidSurplus() at the schedule step, the
// Safe's owner schedules exactly what review prints, nothing executes while
// the surplus is short, and once it is funded a stranger executes the printed
// execute.
package main

import (
	"bytes"
	"context"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// ownerCallStdout runs the owner-call review and returns its exact output.
func (self *upgradeTestChain) ownerCallStdout(args ...string) (string, int, string) {
	self.t.Helper()
	full := append([]string{"review", "--rpc", self.chain.server.URL, "--settlement2", self.settlement.Hex(), "--safe", self.safe.Hex()}, args...)
	var stdout, stderr bytes.Buffer
	code := runSettlement2OwnerCallCommand(context.Background(), full, &stdout, &stderr)
	return stdout.String(), code, stderr.String()
}

// vault2Surplus is vault2's liveEscrowStake() - escrowAccounted().
func (self *upgradeTestChain) vault2Surplus() *big.Int {
	return new(big.Int).Sub(e2eView(self.e2eFixture, self.vault2, e2eVault2Binding.PackLiveEscrowStake(), e2eVault2Binding.UnpackLiveEscrowStake), self.vault2Counter(e2eVault2Binding.PackEscrowAccounted))
}

// The accepted revert is exactly vault2's InvalidSurplus(), four bytes and no
// arguments; anything else, even the same selector with more data, is not.
func TestSettlement2UnfundedAcceptsOnlyInvalidSurplus(t *testing.T) {
	selector := crypto.Keccak256([]byte("InvalidSurplus()"))[:4]
	if !bytes.Equal(settlement2InvalidSurplus, selector) || hexutil.Encode(settlement2InvalidSurplus) != "0xaf7269dc" {
		t.Fatalf("InvalidSurplus() revert data %x, want %x", settlement2InvalidSurplus, selector)
	}
	stringType, err := abi.NewType("string", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	reason, err := abi.Arguments{{Type: stringType}}.Pack("InvalidSurplus()")
	if err != nil {
		t.Fatal(err)
	}
	unfunded := &settlement2UnfundedCall{}
	if !unfunded.accepts(bytes.Clone(selector)) {
		t.Fatal("InvalidSurplus() is not accepted")
	}
	for name, revert := range map[string][]byte{
		"no data":                   nil,
		"empty data":                {},
		"a short selector":          selector[:3],
		"the selector with an arg":  append(bytes.Clone(selector), 0),
		"InvalidEpoch()":            crypto.Keccak256([]byte("InvalidEpoch()"))[:4],
		"UnknownPool()":             crypto.Keccak256([]byte("UnknownPool()"))[:4],
		"Error(string) naming it":   append([]byte{0x08, 0xc3, 0x79, 0xa0}, reason...),
		"a panic":                   append(crypto.Keccak256([]byte("Panic(uint256)"))[:4], common.LeftPadBytes([]byte{0x11}, 32)...),
		"InvalidSurplus() repeated": append(bytes.Clone(selector), selector...),
	} {
		if unfunded.accepts(revert) {
			t.Fatalf("%s (%x) is accepted", name, revert)
		}
	}
}

// Plan B: the Safe schedules assignSurplus(1, 2, X) while vault2's surplus is
// short of X. Without the flag review refuses; with it the review prints the
// same schedule a funded review would, recording the shortfall. While the
// surplus is short no execute step passes review and execution reverts
// InvalidSurplus(); once funded, a stranger executes exactly the printed
// execute.
func TestOwnerCallSettlement2AllowUnfunded(t *testing.T) {
	safeOwner, stranger := newE2EActor("safe-owner"), newE2EActor("stranger")
	f := &upgradeTestChain{e2eFixture: newE2EFixture(t, e2eDefaultFirst, safeOwner, stranger), safeOwner: safeOwner}
	f.installSafe(t)
	f.upgrade(t)
	timelock := f.installTimelock(t, settlement2TimelockMinDelay, []common.Address{f.safe}, []common.Address{{}}, common.Address{})
	f.handToTimelock(t, timelock)
	f.chain.rollTo(f.end(f.firstEpoch))
	f.chain.emit(f.escrowV1, f.vault2Coldkey, e2eRao(5_000_000_000))
	f.must(f.anyone, f.vault2, nil, e2eVault2Binding.PackAbsorbStake(f.escrowV1))
	surplus := f.vault2Surplus()
	if surplus.Sign() <= 0 {
		t.Fatalf("surplus %s", surplus)
	}
	args := func(amount *big.Int, extra ...string) []string {
		return append([]string{"--function", "assignSurplus", "--no-id", "1", "--epoch", "2", "--amount", amount.String(), "--timelock", timelock.Hex()}, extra...)
	}

	// The flag is for assignSurplus through the timelock, at the schedule
	// step only.
	for _, usage := range [][]string{
		{"--function", "assignSurplus", "--no-id", "1", "--epoch", "2", "--amount", surplus.String(), "--allow-unfunded"},
		args(surplus, "--allow-unfunded", "--execute"),
		{"--function", "recordV1Sweep", "--no-id", "1", "--epoch", "2", "--artifact-hash", common.Hash{1}.Hex(), "--timelock", timelock.Hex(), "--allow-unfunded"},
	} {
		if _, code, _ := f.ownerCall(usage...); code != 2 {
			t.Fatalf("%v: exit %d, want 2", usage, code)
		}
	}

	// --retry-window takes 60s through 15m, as the other read commands do.
	for _, window := range []string{"59s", "16m", "0s", "-1m"} {
		if _, code, _ := f.ownerCall(args(surplus, "--retry-window", window)...); code != 2 {
			t.Fatalf("--retry-window %s: exit %d, want 2", window, code)
		}
	}

	// While the surplus covers the amount, the flag changes nothing: the
	// review is the same, byte for byte, with any retry window.
	plain, code, stderr := f.ownerCallStdout(args(surplus)...)
	if code != 0 {
		t.Fatalf("a funded review: exit %d\n%s", code, stderr)
	}
	flagged, code, stderr := f.ownerCallStdout(args(surplus, "--allow-unfunded", "--retry-window", "15m")...)
	if code != 0 || flagged != plain {
		t.Fatalf("a funded review with the flag: exit %d\n%s\nwant\n%s\n%s", code, flagged, plain, stderr)
	}

	// Short of the amount: refused without the flag, printed with it.
	shortfall := e2eRao(1_234_567_891)
	amount := new(big.Int).Add(surplus, shortfall)
	if _, code, stderr := f.ownerCall(args(amount)...); code != 3 || !strings.Contains(stderr, "the amount "+amount.String()+" exceeds vault2's surplus "+surplus.String()) {
		t.Fatalf("an unfunded review without the flag: exit %d\n%s", code, stderr)
	}
	assignData, err := settlement2PhaseCAbi.Pack("assignSurplus", big.NewInt(e2eNoID), big.NewInt(2), amount)
	if err != nil {
		t.Fatal(err)
	}
	id := settlement2TimelockOperation(f.settlement, new(big.Int), assignData, common.Hash{})
	schedule, err := settlement2TimelockAbi.Pack("schedule", f.settlement, new(big.Int), assignData, [32]byte{}, [32]byte{}, big.NewInt(settlement2TimelockMinDelay))
	if err != nil {
		t.Fatal(err)
	}
	execute, err := settlement2TimelockAbi.Pack("execute", f.settlement, new(big.Int), assignData, [32]byte{}, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	review, code, stderr := f.ownerCall(args(amount, "--allow-unfunded")...)
	if code != 0 || review.Timelock == nil || review.Safe == nil || review.SafeTx == nil || review.OwnerTx == nil {
		t.Fatalf("an unfunded review with the flag: exit %d %+v\n%s", code, review, stderr)
	}
	section := review.Timelock
	if review.Chain["surplus"] != surplus.String() || review.Chain["unfunded_shortfall"] != shortfall.String() ||
		section.Step != "schedule" || section.OperationId != id.Hex() || section.OperationState != "unset" ||
		section.Call.Data != hexutil.Encode(assignData) || section.Call.Args["amount"] != amount.String() ||
		section.ExecuteTx.Data != hexutil.Encode(execute) ||
		!section.CallPreflight.Ran || !strings.Contains(section.CallPreflight.Result, "reverts InvalidSurplus() at the head, as the amount exceeds vault2's surplus by "+shortfall.String()+" rao: accepted with --allow-unfunded") ||
		!review.Preflight.Ran || review.Preflight.Result != "execTransaction from the owner returns true at the head" ||
		review.SafeTx.To != timelock.Hex() || review.SafeTx.Data != hexutil.Encode(schedule) || review.OwnerTx.To != f.safe.Hex() {
		t.Fatalf("an unfunded review with the flag: %+v %+v %+v", review.Chain, section, review.SafeTx)
	}

	// The acceptance is exactly the schedule step's InvalidSurplus(): with it
	// offered, any other revert of the call still refuses. Each review pins
	// the head it opens at.
	accept := &settlement2UnfundedCall{result: "accepted"}
	direct := func(execute bool, data []byte, unfunded *settlement2UnfundedCall) (settlement2TimelockReview, error) {
		t.Helper()
		client, err := newRpcClient(f.chain.server.URL, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		chain, _, err := openUpgradeChain(context.Background(), client)
		if err != nil {
			t.Fatal(err)
		}
		governance := settlement2Governance{safe: f.safe, timelock: timelock, execute: execute}
		call := settlement2TimelockCall{Target: f.settlement.Hex(), ValueWei: "0", Data: hexutil.Encode(data), Function: "assignSurplus(uint256,uint256,uint256)"}
		return reviewSettlement2Timelock(context.Background(), chain, governance, f.settlement, call, data, new(big.Int), true, nil, unfunded)
	}
	if accepted, err := direct(false, assignData, accept); err != nil || !accepted.timelock.CallPreflight.Ran || accepted.timelock.CallPreflight.Result != "accepted" {
		t.Fatalf("the InvalidSurplus() schedule: %v %+v", err, accepted.timelock.CallPreflight)
	}
	if _, err := direct(false, assignData, nil); err == nil || !strings.Contains(err.Error(), "the call from the timelock: ") || !strings.Contains(err.Error(), "data 0xaf7269dc") {
		t.Fatalf("the InvalidSurplus() schedule without acceptance: %v", err)
	}
	for name, epoch := range map[string]int64{"InvalidEpoch()": 3} {
		data, err := settlement2PhaseCAbi.Pack("assignSurplus", big.NewInt(e2eNoID), big.NewInt(epoch), amount)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := direct(false, data, accept); err == nil || !strings.Contains(err.Error(), "the call from the timelock: ") ||
			!strings.Contains(err.Error(), hexutil.Encode(crypto.Keccak256([]byte(name))[:4])) {
			t.Fatalf("a %s schedule with acceptance offered: %v", name, err)
		}
	}
	unknown, err := settlement2PhaseCAbi.Pack("assignSurplus", big.NewInt(e2eNoID+1), big.NewInt(2), amount)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := direct(false, unknown, accept); err == nil || !strings.Contains(err.Error(), "the call from the timelock: ") {
		t.Fatalf("an unknown pool's schedule with acceptance offered: %v", err)
	}

	// The owner sends exactly the printed transaction: the timelock schedules
	// exactly the reviewed assignment.
	receipt := f.must(f.safeOwner, f.safe, nil, hexutil.MustDecode(review.OwnerTx.Data))
	f.requireScheduled(receipt, timelock, id, assignData)
	ready := e2eBlockTime(receipt.BlockNumber.Uint64()) + settlement2TimelockMinDelay
	if _, code, stderr := f.ownerCall(args(amount, "--allow-unfunded")...); code != 3 || !strings.Contains(stderr, "the operation "+id.Hex()+" is already scheduled") {
		t.Fatalf("a second schedule: exit %d\n%s", code, stderr)
	}

	// Ready but unfunded: the execute step's review refuses, acceptance is
	// never offered there, and anyone's execute reverts InvalidSurplus().
	f.chain.rollTo(timelockReadyBlock(ready) + 1)
	if _, code, stderr := f.ownerCall(args(amount, "--execute")...); code != 3 || !strings.Contains(stderr, "exceeds vault2's surplus "+surplus.String()) {
		t.Fatalf("an unfunded execute review: exit %d\n%s", code, stderr)
	}
	if _, err := direct(true, assignData, accept); err == nil || !strings.Contains(err.Error(), "the call from the timelock: ") {
		t.Fatalf("the execute step with acceptance offered: %v", err)
	}
	if failed, revert := f.chain.send(stranger.key, &timelock, nil, execute); failed.Status != types.ReceiptStatusFailed || !bytes.Equal(revert, settlement2InvalidSurplus) {
		t.Fatalf("an unfunded execute on chain: status %d revert %x", failed.Status, revert)
	}

	// Funded: the shortfall absorbed into the escrow, the execute step passes
	// without the flag, and a stranger executes the printed execute.
	f.chain.emit(f.escrowV1, f.vault2Coldkey, new(big.Int).Add(shortfall, e2eRao(1_000)))
	f.must(f.anyone, f.vault2, nil, e2eVault2Binding.PackAbsorbStake(f.escrowV1))
	if funded := f.vault2Surplus(); funded.Cmp(amount) < 0 {
		t.Fatalf("surplus %s after the absorb, short of %s", funded, amount)
	}
	executeReview, code, stderr := f.ownerCall(args(amount, "--execute")...)
	if code != 0 || executeReview.Timelock == nil || executeReview.Timelock.Step != "execute" || executeReview.Timelock.ExecuteTx.Data != hexutil.Encode(execute) ||
		executeReview.Chain["unfunded_shortfall"] != "" || !executeReview.Preflight.Ran {
		t.Fatalf("a funded execute review: exit %d %+v\n%s", code, executeReview, stderr)
	}
	receipt = f.must(stranger, timelock, nil, hexutil.MustDecode(executeReview.Timelock.ExecuteTx.Data))
	f.requireExecuted(receipt, timelock, id, assignData)
	if !f.logged(receipt, f.vault2, f.vault2ABI.Events["SurplusAssigned"].ID, common.BigToHash(big.NewInt(e2eNoID)), common.BigToHash(big.NewInt(2))) {
		t.Fatal("the execute assigned nothing")
	}
	if got := e2eView(f.e2eFixture, f.vault2, e2eVault2Binding.PackCapturedTotal(big.NewInt(e2eNoID)), e2eVault2Binding.UnpackCapturedTotal); got.Cmp(amount) != 0 {
		t.Fatalf("captured total %s, want %s", got, amount)
	}
	if _, code, _ := f.ownerCall(slices.Concat(args(amount, "--allow-unfunded"))...); code != 3 {
		t.Fatalf("a schedule of the executed operation: exit %d, want 3", code)
	}
	f.requireConservation()
}
