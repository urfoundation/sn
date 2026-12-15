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
// last verified usage earns. The control is the same run without the signed line:
// each miss then costs the next epoch's weight, which until now only an owner
// signature per incident (a zero-price bridge entry) brought back.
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

	"github.com/urfoundation/sn/demand/pricesheet"
	"github.com/urfoundation/sn/protocol"
	"github.com/urfoundation/sn/stabi"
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

// epochCloseAutonomyDemand is the demand a verified epoch earns at the conviction-zero
// tier of the fixture's entry (0.04 alpha per GiB, 0.001 alpha per user), truncated at
// the 1 alpha cap.
func epochCloseAutonomyDemand(epoch uint64) *big.Rat {
	gib, users := uint64(3), depositUsageTestUsers
	if epoch != 0 {
		gib, users = epochCloseAutonomyRun[epoch].gib, epochCloseAutonomyRun[epoch].users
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
	// harbor is whether the signed version 5 line is published, and so whether the
	// operator sizes deposits by the safe harbor's rule.
	harbor bool
}

// extra, when set, gives price entries signed after the fixture's first, for its
// deployment's netuid.
func newEpochCloseAutonomyRunner(t *testing.T, harbor bool, extra func(netuid uint16) []*pricesheet.Entry) *epochCloseAutonomyRunner {
	t.Helper()
	fixture := newCapSafeHarborTestFixture(t, epochCloseAutonomyLastDecision)
	fixture.operator.historyByRun = true
	if extra != nil {
		fixture.price(append([]*pricesheet.Entry{fixture.entry}, extra(fixture.cfg.Netuid)...)...)
	}
	if harbor {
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
	return &epochCloseAutonomyRunner{capSafeHarborTestFixture: fixture, committed: map[uint64]uint64{0: 312}, deposits: map[uint64]*big.Int{}, harbor: harbor}
}

// settleThrough commits, in block order, every source epoch root due by block, and
// publishes its statement, as the operator's close does.
func (self *epochCloseAutonomyRunner) settleThrough(t *testing.T, block uint64) {
	t.Helper()
	for epoch := uint64(1); epoch < epochCloseAutonomyLastDecision; epoch++ {
		spec := epochCloseAutonomyRun[epoch]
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
		spec := epochCloseAutonomyRun[source]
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
	} else if self.harbor && decision >= epochCloseAutonomyHarborFrom {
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
			results = append(results, epochCloseAutonomyResult{decision: decision, block: block, audit: run.audit, score: run.score})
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
		result.decision, result.block, result.decision-1, epochCloseAutonomyRun[result.decision-1].comment, result.audit.Status, result.audit.Compliant, result.weighedBy(), result.score, result.audit.Error)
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

// The proof. Twelve decision epochs close with nothing changed between them: one
// signed price entry, one signed safe harbor line, one configuration. Every audit is
// compliant and the pool is weighted by the last verified usage throughout: through
// a late root, a missed root, two misses in a row, a zero-demand epoch (compliant,
// and weighted at zero because no usage earns nothing) and an epoch over the cap.
func TestEpochCloseAutonomyTwelveEpochsCloseWithNothingChanged(t *testing.T) {
	runner := newEpochCloseAutonomyRunner(t, true, nil)
	before := epochCloseAutonomyInputs(t, runner.capSafeHarborTestFixture)
	results := runner.play(t)
	if after := epochCloseAutonomyInputs(t, runner.capSafeHarborTestFixture); after != before {
		t.Fatalf("the run changed what the validator reads:\nbefore %s\nafter  %s", before, after)
	}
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
		want := epochCloseAutonomyDemand(result.weighedBy())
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
	for _, result := range results {
		source := result.decision - 1
		want := source
		if at, committed := runner.committed[source]; !committed || at > result.block {
			for want = source - 1; ; want-- {
				if _, ok := runner.committed[want]; ok {
					break
				}
			}
		}
		if got := result.weighedBy(); got != want {
			t.Errorf("weighed by epoch %d, want %d: %s", got, want, result)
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

// The control, and the root cause: the same run without the signed safe harbor line.
// A missed root leaves the next epoch's deposit unpriceable, so the pool has no
// weight for that whole epoch; so does every epoch after two misses, and a root
// committed late leaves its next epoch unweighted until the commit. On mainnet only an
// owner-signed zero-price entry per incident brought the weight back (epochs 8 and 10).
func TestEpochCloseAutonomyWithoutTheSafeHarborEachMissCostsTheNextEpoch(t *testing.T) {
	runner := newEpochCloseAutonomyRunner(t, false, nil)
	results := runner.play(t)
	var unweighted []uint64
	for _, result := range results {
		if !result.audit.Compliant {
			if len(unweighted) == 0 || unweighted[len(unweighted)-1] != result.decision {
				unweighted = append(unweighted, result.decision)
			}
			if result.score != nil {
				t.Errorf("a refused audit earned weight: %s", result)
			}
		}
	}
	// Decision 4 waits for epoch 3's late root; 6 follows the miss of 5; 9 follows the
	// zero-demand epoch 8, which has no root; 11 and 12 follow the misses of 10 and 11.
	if want := []uint64{4, 6, 9, 11, 12}; !slices.Equal(unweighted, want) {
		t.Fatalf("unweighted decision epochs %v, want %v", unweighted, want)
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
