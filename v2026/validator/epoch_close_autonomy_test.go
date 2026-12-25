//go:build linux || darwin

// Epoch close autonomy (owner rule 2026-12-15: every epoch closes itself, with no
// deploy, no configuration or vault change and no signature per epoch).
//
// One validator audits twelve consecutive decision epochs of one operator. Nothing
// it reads changes between them: one signed price entry, one signed cap safe harbor
// line (settlement amendment version 5, mainnet/CAP-SAFE-HARBOR.md), one release
// configuration. The epochs are the ones that broke closes on mainnet: a root
// committed late in its window, a root that missed its window, two misses in a row,
// a zero-demand epoch, and an epoch whose usage owes more than the cap. The operator
// sizes each deposit by the rule its server follows under the safe harbor, from
// what is on chain when it sends, and never re-sizes it.
//
// The proof: every audit of every decision epoch is compliant, at the epoch's start,
// after its source epoch's window and at its end, and the pool's weight is what the
// last verified usage earns; in the decision epochs whose source root is not committed
// at their start (4, 6, 9, 11 and 12) it is the safe harbor's own audit that keeps the
// weight. The control is the same run without the signed line: each miss then costs
// the next epoch's weight, which until now only an owner signature per incident (a
// zero-price bridge entry) brought back. A second control deposits the cap at every
// boundary with no line, so the deposit alone is shown to buy nothing; and a
// zero-capture epoch (usage, but no root because nothing was funded) is covered as a
// miss is.
//
// The fixture is the cap safe harbor's (release_cap_safe_harbor_root_cause_test.go):
// epoch e spans [10 + 300e, 10 + 300(e+1)] with a 50-block root window after it,
// epoch 0 is settled with 3 GiB and 40 users, the price entry is in force from epoch
// 1 with a 1 alpha cap, and the pool's quality is 0.9.
package validator

import (
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/urfoundation/sn/v2026/demand/pricesheet"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

// epochCloseAutonomyEpochs is the run: source epochs 1 to 11, so decision epochs 2
// to 12 audit them, and decision epoch 1 audits the fixture's epoch 0.
const epochCloseAutonomyLastDecision = 12

// epochCloseAutonomyHarborFrom is the first decision epoch of the signed safe harbor
// line, signed once before the run.
const epochCloseAutonomyHarborFrom = 2

// epochCloseAutonomyEpoch is one source epoch: its usage, and when its root is
// committed, in blocks after the epoch's end. missed means never: the root misses its
// window. noRoot is an epoch with no eligible usage, for which the operator's server
// commits no root at all (server controller/st_ledger_v2_driver.go, ErrStLedgerV2NoRoot:
// the commit concludes skipped), so its next deposit has no statement either.
type epochCloseAutonomyEpoch struct {
	gib     uint64
	users   uint64
	commit  uint64
	missed  bool
	noRoot  bool
	comment string
}

// The run's source epochs. Every root but the missed ones is committed inside its
// 50-block window; a normal close commits 2 blocks after the boundary.
var epochCloseAutonomyRun = map[uint64]epochCloseAutonomyEpoch{
	1:  {gib: 1, users: 40, commit: 2, comment: "normal"},
	2:  {gib: 2, users: 40, commit: 2, comment: "normal"},
	3:  {gib: 2, users: 40, commit: 40, comment: "root committed late in its window"},
	4:  {gib: 3, users: 40, commit: 2, comment: "normal"},
	5:  {gib: 3, users: 40, missed: true, comment: "root missed its window"},
	6:  {gib: 2, users: 40, commit: 2, comment: "normal; its root also pays epoch 5"},
	7:  {gib: 40, users: 40, commit: 2, comment: "usage owes more than the cap"},
	8:  {gib: 0, users: 0, commit: 2, noRoot: true, comment: "zero demand: no eligible usage, so no root"},
	9:  {gib: 1, users: 40, commit: 2, comment: "normal"},
	10: {gib: 1, users: 40, missed: true, comment: "first of two misses in a row"},
	11: {gib: 1, users: 40, missed: true, comment: "second of two misses in a row"},
}

// epochCloseAutonomyRows is epoch's provider rows: one row of its usage, under a client
// of its own so every epoch's chunks differ. A zero-demand epoch has none.
func epochCloseAutonomyRows(epoch uint64, gib uint64) []protocol.LedgerUsageRow {
	if gib == 0 {
		return nil
	}
	return []protocol.LedgerUsageRow{{ClientID: [16]byte{0xe0, byte(epoch)}, Coldkey: [32]byte{0xe0, byte(epoch)}, UsageBytes: gib << 30}}
}

// epochCloseAutonomyZeroCaptureRun is the run with epoch 8 a zero-capture epoch instead
// of a zero-demand one: it has usage, but the pool captured nothing for it (it had no
// weight), so the funded total does not exceed the finalized total and the operator's
// server commits no root (server controller/st_ledger_v2_driver.go: the commit concludes
// skipped). Its next deposit has no statement either; that is the self-perpetuating loop
// of the epoch close review's A3.
var epochCloseAutonomyZeroCaptureRun = func() map[uint64]epochCloseAutonomyEpoch {
	run := map[uint64]epochCloseAutonomyEpoch{}
	for epoch, spec := range epochCloseAutonomyRun {
		run[epoch] = spec
	}
	run[8] = epochCloseAutonomyEpoch{gib: 2, users: 40, commit: 2, noRoot: true, comment: "zero capture: usage, but nothing funded, so no root"}
	return run
}()

// epochCloseAutonomyMissDecisions are the decision epochs whose source root is not
// committed when the epoch starts: decision 4 waits for epoch 3's late root, 6 follows
// the miss of 5, 9 follows epoch 8 (no root), and 11 and 12 follow the misses of 10 and
// 11. Without the signed line each of them loses its weight; with it, the safe harbor
// is what keeps it.
var epochCloseAutonomyMissDecisions = []uint64{4, 6, 9, 11, 12}

// epochCloseAutonomyDemand is the demand a verified epoch of run earns at the
// conviction-zero tier of the fixture's entry (0.04 alpha per GiB, 0.001 alpha per
// user), truncated at the 1 alpha cap.
func epochCloseAutonomyDemand(run map[uint64]epochCloseAutonomyEpoch, epoch uint64) *big.Rat {
	gib, users := uint64(3), depositUsageTestUsers
	if epoch != 0 {
		gib, users = run[epoch].gib, run[epoch].users
	}
	demand := new(big.Rat).SetUint64(gib*40_000_000 + users*1_000_000)
	if demand.Cmp(new(big.Rat).SetUint64(capSafeHarborTestCap)) > 0 {
		demand.SetUint64(capSafeHarborTestCap)
	}
	return demand
}

// epochCloseAutonomyRunner drives the fixture through the run in block order.
type epochCloseAutonomyRunner struct {
	*capSafeHarborTestFixture
	// committed is the block each settled source epoch's root was committed at.
	committed map[uint64]uint64
	// deposits is what the operator sent for each decision epoch.
	deposits map[uint64]*big.Int
	// run is the run's source epochs.
	run map[uint64]epochCloseAutonomyEpoch
	// signedLine is whether the signed version 5 line is published to the validator.
	signedLine bool
	// capAtBoundary is whether the operator sizes deposits by the safe harbor's rule:
	// exactly the cap at the boundary while the source root is not committed. The
	// server does so only under the signed line; a run with this and no line shows
	// the cap alone buys no weight.
	capAtBoundary bool
}

// epochCloseAutonomyOptions picks a run, whether the line is signed and how the
// operator sizes deposits.
type epochCloseAutonomyOptions struct {
	run           map[uint64]epochCloseAutonomyEpoch
	line          bool
	capAtBoundary bool
	extra         func(netuid uint16) []*pricesheet.Entry
}

// extra, when set, gives price entries signed after the fixture's first, for its
// deployment's netuid.
func newEpochCloseAutonomyRunner(t *testing.T, harbor bool, extra func(netuid uint16) []*pricesheet.Entry) *epochCloseAutonomyRunner {
	t.Helper()
	return newEpochCloseAutonomyRunnerWith(t, epochCloseAutonomyOptions{run: epochCloseAutonomyRun, line: harbor, capAtBoundary: harbor, extra: extra})
}

func newEpochCloseAutonomyRunnerWith(t *testing.T, options epochCloseAutonomyOptions) *epochCloseAutonomyRunner {
	t.Helper()
	extra := options.extra
	fixture := newCapSafeHarborTestFixture(t, epochCloseAutonomyLastDecision)
	fixture.operator.historyByRun = true
	if extra != nil {
		fixture.price(append([]*pricesheet.Entry{fixture.entry}, extra(fixture.cfg.Netuid)...)...)
	}
	if options.line {
		fixture.publish(t, depositPriceTestKey, fixture.line(1, epochCloseAutonomyHarborFrom))
	} else {
		fixture.publish(t, depositPriceTestKey)
	}
	// The fixture binds the provider and reads deposits for its own decision epoch
	// only; the run decides every epoch from 1.
	coordinator := fixture.chain.coordinator
	for decision := uint64(1); decision <= epochCloseAutonomyLastDecision; decision++ {
		at := new(big.Int).SetUint64(decision)
		for _, operator := range fixture.query.operators {
			id := new(big.Int).SetUint64(operator.noID)
			fixture.set(t, "epochDeposits", coordinator.PackEpochDeposits(at, id), big.NewInt(0))
			fixture.set(t, "epochConvictionAdded", coordinator.PackEpochConvictionAdded(at, id), big.NewInt(0))
			for _, clientID := range operator.providerIDs {
				record := stabi.STCoordinatorBindingRecord{FleetId: [32]byte{0xa1}, Hotkey: chainBatchHotkey(2), ClientKey: [32]byte{0xa2}, CommitmentHash: [32]byte{0xa3}, Generation: 4, ValidFromEpoch: 0, ValidToEpoch: epochCloseAutonomyLastDecision + 1, Uid: 2}
				fixture.set(t, "bindingAt", coordinator.PackBindingAt([16]byte(clientID), at), true, record)
			}
		}
	}
	return &epochCloseAutonomyRunner{capSafeHarborTestFixture: fixture, committed: map[uint64]uint64{0: 312}, deposits: map[uint64]*big.Int{}, run: options.run, signedLine: options.line, capAtBoundary: options.capAtBoundary}
}

// settleThrough commits, in block order, every source epoch root due by block, and
// publishes its statement, as the operator's close does.
func (self *epochCloseAutonomyRunner) settleThrough(t *testing.T, block uint64) {
	t.Helper()
	for epoch := uint64(1); epoch < epochCloseAutonomyLastDecision; epoch++ {
		spec := self.run[epoch]
		at := self.start(epoch+1) + spec.commit
		if _, done := self.committed[epoch]; done || spec.missed || spec.noRoot || at > block {
			continue
		}
		self.settleEpoch(t, epoch, epochCloseAutonomyRows(epoch, spec.gib), spec.users, at)
		self.committed[epoch] = at
	}
}

// decide moves the fixture to decision epoch d.
func (self *epochCloseAutonomyRunner) decide(t *testing.T, decision uint64) {
	t.Helper()
	self.epoch = decision
	self.set(t, "currentEpoch", self.chain.coordinator.PackCurrentEpoch(), new(big.Int).SetUint64(decision))
}

// deposit is the operator's deposit for decision epoch d, sent at block: with the
// source epoch's root committed and its statement published, what that usage owes;
// otherwise, under the safe harbor, exactly the cap at once, and without it nothing
// yet (the deposit waits for a statement that, after a miss, never comes). It is
// never re-sized once sent.
func (self *epochCloseAutonomyRunner) deposit(t *testing.T, decision, block uint64) {
	t.Helper()
	if _, sent := self.deposits[decision]; sent {
		return
	}
	source := decision - 1
	amount := new(big.Int)
	if at, committed := self.committed[source]; committed && at <= block {
		spec := self.run[source]
		total := spec.gib << 30
		users := spec.users
		if source == 0 {
			total, users = 3<<30, depositUsageTestUsers
		}
		owed, _, err := protocol.RequiredDepositRao(total, users, big.NewInt(0), self.entry.DepositPolicy(self.cfg.Policy.Deposit))
		if err != nil {
			t.Fatal(err)
		}
		amount = owed
	} else if self.capAtBoundary && decision >= epochCloseAutonomyHarborFrom {
		amount = big.NewInt(capSafeHarborTestCap)
	} else {
		// Blocked: nothing is sent yet; the next pass looks again.
		self.fundAt(t, amount, big.NewInt(0))
		return
	}
	self.deposits[decision] = amount
	self.fundAt(t, amount, big.NewInt(0))
}

// epochCloseAutonomyResult is one audit of the run.
type epochCloseAutonomyResult struct {
	decision, block uint64
	audit           DepositAudit
	score           *big.Rat
	comment         string
	// sourceCommitted is whether the source epoch's root was committed by the block.
	sourceCommitted bool
}

// play runs the whole run: for each decision epoch, the operator sends its deposit
// one block after the boundary, and the validator decides at the epoch's start,
// late in and just after the source epoch's root window, and at the epoch's end.
func (self *epochCloseAutonomyRunner) play(t *testing.T) []epochCloseAutonomyResult {
	t.Helper()
	var results []epochCloseAutonomyResult
	for decision := uint64(1); decision <= epochCloseAutonomyLastDecision; decision++ {
		self.decide(t, decision)
		start := self.start(decision)
		points := []uint64{start + 1, start + 5, start + 45, self.deadline(decision-1) + 5, self.start(decision+1) - 5}
		for index, block := range points {
			self.settleThrough(t, block)
			self.deposit(t, decision, block)
			if index == 0 {
				continue
			}
			self.advanceTo(block)
			run := self.runAt(t)
			at, committed := self.committed[decision-1]
			results = append(results, epochCloseAutonomyResult{decision: decision, block: block, audit: run.audit, score: run.score, comment: self.run[decision-1].comment, sourceCommitted: committed && at <= block})
		}
	}
	return results
}

// weighedBy is the epoch whose verified usage an audit's weight comes from.
func (result epochCloseAutonomyResult) weighedBy() uint64 {
	if result.audit.CapSafeHarbor != "" {
		return result.audit.UsageSourceEpoch
	}
	return result.audit.SourceEpoch
}

func (result epochCloseAutonomyResult) String() string {
	return fmt.Sprintf("decision epoch %d at block %d (source %d, %s): status %s, compliant %v, weighed by epoch %d, score %v, error %q",
		result.decision, result.block, result.decision-1, result.comment, result.audit.Status, result.audit.Compliant, result.weighedBy(), result.score, result.audit.Error)
}

// epochCloseAutonomyInputs is everything the validator reads that a person could
// change: its release configuration, the price sheet it holds and the amendments
// file, by bytes.
func epochCloseAutonomyInputs(t *testing.T, fixture *capSafeHarborTestFixture) string {
	t.Helper()
	cfg, err := json.Marshal(fixture.cfg)
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := json.Marshal(fixture.steerer.depositPrices.sheet)
	if err != nil {
		t.Fatal(err)
	}
	fixture.steerer.amendments.lock.Lock()
	file := fixture.steerer.amendments.file
	fixture.steerer.amendments.lock.Unlock()
	var amendments strings.Builder
	for _, entry := range file.Entries() {
		line, err := entry.Line()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&amendments, "%s %x\n", line, entry.Signature)
	}
	return string(cfg) + "\n" + string(sheet) + "\n" + amendments.String()
}

// requireEpochCloseAutonomyWeighted holds a run with the signed line to the proof:
// every audit is compliant and weighted by the last verified usage; every decision
// epoch from the line's first deposits exactly the cap; and in each decision epoch
// whose source root is not committed at its start, every audit taken before that root
// is committed is the safe harbor's own (status cap_safe_harbor, under the signed line
// and its signature, weighted by the last epoch whose root was committed in its own
// window), so the version 5 reader, and nothing else, is what weights it.
func requireEpochCloseAutonomyWeighted(t *testing.T, runner *epochCloseAutonomyRunner, results []epochCloseAutonomyResult) {
	t.Helper()
	if len(results) != 4*epochCloseAutonomyLastDecision {
		t.Fatalf("%d audits, want %d", len(results), 4*epochCloseAutonomyLastDecision)
	}
	for _, result := range results {
		audit := result.audit
		if !audit.Compliant || audit.Disposition != "pool_weight_eligible" || audit.Error != "" || (audit.Status != DepositAuditCompliant && audit.Status != DepositAuditCapSafeHarbor) {
			t.Errorf("not compliant: %s", result)
			continue
		}
		// The weight is what the weighing epoch's verified usage earns, at quality 0.9.
		want := epochCloseAutonomyDemand(runner.run, result.weighedBy())
		want.Mul(want, big.NewRat(9, 10))
		if want.Sign() == 0 {
			if result.score != nil && result.score.Sign() != 0 {
				t.Errorf("zero demand earned weight: %s", result)
			}
			continue
		}
		if result.score == nil || result.score.Cmp(want) != 0 {
			t.Errorf("weight %v, want %v: %s", result.score, want, result)
		}
	}
	// The weighing epoch is the source epoch once its root is committed and, while it
	// is not, the last one whose root was committed in its own window.
	lastVerified := func(result epochCloseAutonomyResult) uint64 {
		source := result.decision - 1
		if result.sourceCommitted {
			return source
		}
		want := source - 1
		for ; ; want-- {
			if _, ok := runner.committed[want]; ok {
				return want
			}
		}
	}
	for _, result := range results {
		if got, want := result.weighedBy(), lastVerified(result); got != want {
			t.Errorf("weighed by epoch %d, want %d: %s", got, want, result)
		}
	}
	// The miss decisions are weighted by the safe harbor itself.
	line := runner.line(1, epochCloseAutonomyHarborFrom)
	harbored := map[uint64]int{}
	for _, result := range results {
		if result.sourceCommitted {
			continue
		}
		if !slices.Contains(epochCloseAutonomyMissDecisions, result.decision) {
			t.Errorf("an audit outside the miss decisions saw no source root: %s", result)
			continue
		}
		audit := result.audit
		if audit.Status != DepositAuditCapSafeHarbor || audit.CapSafeHarbor != line || audit.CapSafeHarborSignature == "" || audit.SourceEpoch != result.decision-1 || audit.UsageSourceEpoch != lastVerified(result) {
			t.Errorf("not the safe harbor's audit (line %q, usage source %d): %s", audit.CapSafeHarbor, audit.UsageSourceEpoch, result)
			continue
		}
		harbored[result.decision]++
	}
	for _, decision := range epochCloseAutonomyMissDecisions {
		if harbored[decision] == 0 {
			t.Errorf("decision epoch %d has no audit the safe harbor weighted", decision)
		}
	}
	// One price entry and one line were signed, once, before the run.
	if entries := runner.steerer.depositPrices.sheet.Entries; len(entries) != 1 {
		t.Fatalf("%d price entries", len(entries))
	}
	// The cost: under the safe harbor the deposit goes out at the boundary, before the
	// source root is committed, so every decision epoch from the line's first deposits
	// exactly the cap, the zero-demand epoch's successor included.
	for decision := uint64(epochCloseAutonomyHarborFrom); decision <= epochCloseAutonomyLastDecision; decision++ {
		if got := runner.deposits[decision]; got == nil || got.Cmp(big.NewInt(capSafeHarborTestCap)) != 0 {
			t.Errorf("decision epoch %d deposited %v, want the cap", decision, got)
		}
	}
}

// epochCloseAutonomyUnweighted is the decision epochs with an audit that was refused,
// each once, in order; a refused audit must earn no weight, and must be refused for
// want of its source statement, or, when mismatch allows it, as a mismatch with the
// statement.
func epochCloseAutonomyUnweighted(t *testing.T, results []epochCloseAutonomyResult, mismatch bool) []uint64 {
	t.Helper()
	var unweighted []uint64
	for _, result := range results {
		if !result.audit.Compliant {
			if len(unweighted) == 0 || unweighted[len(unweighted)-1] != result.decision {
				unweighted = append(unweighted, result.decision)
			}
			if result.score != nil {
				t.Errorf("a refused audit earned weight: %s", result)
			}
			status := result.audit.Status
			if status != DepositAuditUnavailablePending && status != DepositAuditUnavailable && !(mismatch && status == DepositAuditMismatch && result.sourceCommitted) {
				t.Errorf("refused as %s: %s", status, result)
			}
		}
	}
	return unweighted
}

// The proof. Twelve decision epochs close with nothing changed between them: one
// signed price entry, one signed safe harbor line, one configuration. Every audit is
// compliant and the pool is weighted by the last verified usage throughout: through
// a late root, a missed root, two misses in a row, a zero-demand epoch (compliant,
// and weighted at zero because no usage earns nothing) and an epoch over the cap. In
// decisions 4, 6, 9, 11 and 12 the safe harbor's audit is what keeps the weight.
func TestEpochCloseAutonomyTwelveEpochsCloseWithNothingChanged(t *testing.T) {
	runner := newEpochCloseAutonomyRunner(t, true, nil)
	before := epochCloseAutonomyInputs(t, runner.capSafeHarborTestFixture)
	results := runner.play(t)
	if after := epochCloseAutonomyInputs(t, runner.capSafeHarborTestFixture); after != before {
		t.Fatalf("the run changed what the validator reads:\nbefore %s\nafter  %s", before, after)
	}
	requireEpochCloseAutonomyWeighted(t, runner, results)
}

// The control, and the root cause: the same run without the signed safe harbor line.
// A missed root leaves the next epoch's deposit unpriceable, so the pool has no
// weight for that whole epoch; so does every epoch after two misses, and a root
// committed late leaves its next epoch unweighted until the commit. On mainnet only an
// owner-signed zero-price entry per incident brought the weight back (epochs 8 and 10).
func TestEpochCloseAutonomyWithoutTheSafeHarborEachMissCostsTheNextEpoch(t *testing.T) {
	runner := newEpochCloseAutonomyRunner(t, false, nil)
	// Decision 4 waits for epoch 3's late root; 6 follows the miss of 5; 9 follows the
	// zero-demand epoch 8, which has no root; 11 and 12 follow the misses of 10 and 11.
	if got := epochCloseAutonomyUnweighted(t, runner.play(t), false); !slices.Equal(got, epochCloseAutonomyMissDecisions) {
		t.Fatalf("unweighted decision epochs %v, want %v", got, epochCloseAutonomyMissDecisions)
	}
}

// The reader is what weights them, not the deposit: the operator deposits exactly the
// cap at every boundary, as under the safe harbor, but no line is signed. Decisions
// 4, 6, 9, 11 and 12 lose their weight while their source root is not committed, for
// want of its statement; and once a statement verifies, a cap above what the usage
// owes is a mismatch, so every decision but 1 (sized by its statement, before the
// line's first epoch) and 8 (whose source epoch 7 owes more than the cap) loses it
// too. The audits refused are exactly the ones the line weights as cap_safe_harbor.
func TestEpochCloseAutonomyTheCapWithoutTheLineEarnsNothing(t *testing.T) {
	harbor := newEpochCloseAutonomyRunnerWith(t, epochCloseAutonomyOptions{run: epochCloseAutonomyRun, line: true, capAtBoundary: true})
	harborResults := harbor.play(t)
	capOnly := newEpochCloseAutonomyRunnerWith(t, epochCloseAutonomyOptions{run: epochCloseAutonomyRun, line: false, capAtBoundary: true})
	capOnlyResults := capOnly.play(t)
	if got, want := epochCloseAutonomyUnweighted(t, capOnlyResults, true), []uint64{2, 3, 4, 5, 6, 7, 9, 10, 11, 12}; !slices.Equal(got, want) {
		t.Fatalf("unweighted decision epochs %v, want %v", got, want)
	}
	for _, result := range capOnlyResults {
		if !result.sourceCommitted && result.audit.Compliant {
			t.Errorf("a cap with no line and no source root earned weight: %s", result)
		}
	}
	for decision := uint64(epochCloseAutonomyHarborFrom); decision <= epochCloseAutonomyLastDecision; decision++ {
		if harbor.deposits[decision].Cmp(capOnly.deposits[decision]) != 0 {
			t.Fatalf("decision epoch %d: the runs deposited %v and %v", decision, harbor.deposits[decision], capOnly.deposits[decision])
		}
	}
	if len(harborResults) != len(capOnlyResults) {
		t.Fatalf("%d and %d audits", len(harborResults), len(capOnlyResults))
	}
	for i := range capOnlyResults {
		refused, harbored := !capOnlyResults[i].audit.Compliant, harborResults[i].audit.Status == DepositAuditCapSafeHarbor
		if refused != harbored {
			t.Errorf("audit %d: refused without the line %v, weighted by the line %v:\n  %s\n  %s", i, refused, harbored, capOnlyResults[i], harborResults[i])
		}
	}
}

// A zero-capture epoch (A3): epoch 8 has usage, but the pool captured nothing for it,
// so the server commits no root. Under the line the next deposit goes out at the cap
// and decision 9 is weighted by epoch 7's verified usage, which breaks the loop; the
// rest of the run is as before. Without the line, decision 9 loses its weight as after
// a miss.
func TestEpochCloseAutonomyAZeroCaptureEpochIsCoveredLikeAMiss(t *testing.T) {
	runner := newEpochCloseAutonomyRunnerWith(t, epochCloseAutonomyOptions{run: epochCloseAutonomyZeroCaptureRun, line: true, capAtBoundary: true})
	before := epochCloseAutonomyInputs(t, runner.capSafeHarborTestFixture)
	results := runner.play(t)
	if after := epochCloseAutonomyInputs(t, runner.capSafeHarborTestFixture); after != before {
		t.Fatalf("the run changed what the validator reads:\nbefore %s\nafter  %s", before, after)
	}
	requireEpochCloseAutonomyWeighted(t, runner, results)
	for _, result := range results {
		if result.decision == 9 && (result.weighedBy() != 7 || result.score == nil || result.score.Sign() == 0) {
			t.Errorf("decision 9 not weighted by epoch 7's usage: %s", result)
		}
	}
	control := newEpochCloseAutonomyRunnerWith(t, epochCloseAutonomyOptions{run: epochCloseAutonomyZeroCaptureRun})
	if got := epochCloseAutonomyUnweighted(t, control.play(t), false); !slices.Equal(got, epochCloseAutonomyMissDecisions) {
		t.Fatalf("without the line, unweighted decision epochs %v, want %v", got, epochCloseAutonomyMissDecisions)
	}
}

// What the safe harbor replaces: with the control's rules, a zero-price entry signed
// for the epoch after a miss restores its weight. That is one owner signature, one sn
// commit and one site roll per incident, and the next priced epoch needs another entry.
func TestEpochCloseAutonomyTheOldBridgeNeededASignaturePerMiss(t *testing.T) {
	runner := newEpochCloseAutonomyRunner(t, false, func(netuid uint16) []*pricesheet.Entry {
		return []*pricesheet.Entry{depositPriceTestZeroEntry(t, netuid, 6), depositPriceTestEntry(t, netuid, 7, capSafeHarborTestCap)}
	})
	for _, result := range runner.play(t) {
		if result.decision == 6 && (result.audit.Status != DepositAuditZeroPrice || !result.audit.Compliant) {
			t.Fatalf("the bridge entry did not weight the epoch after the miss: %s", result)
		}
	}
	if entries := runner.steerer.depositPrices.sheet.Entries; len(entries) != 3 {
		t.Fatalf("%d entries, want 3: the bridge and the price after it are two more signatures", len(entries))
	}
}
