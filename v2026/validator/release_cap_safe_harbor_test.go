//go:build linux || darwin

// The cap safe harbor (settlement amendment version 5, mainnet/CAP-SAFE-HARBOR.md)
// beyond its root cause (release_cap_safe_harbor_root_cause_test.go, whose fixture
// these share): only a deposit of exactly the cap changes, normal epochs keep their
// bytes, the deposit stays compliant once the source statement verifies, consecutive
// misses keep the last verified usage, and the measurement verifier, replay and the
// production row refuse what the chain and the signed entry do not support.
package validator

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/urnetwork/connect/v2026"

	"github.com/urfoundation/sn/v2026/amendment"
	"github.com/urfoundation/sn/v2026/demand/usage"
	"github.com/urfoundation/sn/v2026/ledger"
	"github.com/urfoundation/sn/v2026/protocol"
)

// settleEpoch publishes epoch's ledger of rows, commits its root at block and
// publishes its statement with users, as the operator does once its root is
// committed. It returns the statement.
func (self *capSafeHarborTestFixture) settleEpoch(t *testing.T, epoch uint64, rows []protocol.LedgerUsageRow, users, block uint64) *usage.Statement {
	t.Helper()
	encoded := ledger.EncodeProviderChunks(rows)
	chunks, names := make([]ledger.Ref, len(encoded)), make([]string, len(encoded))
	for index, chunk := range encoded {
		chunks[index] = self.operator.putObject(chunk)
		names[index] = chunks[index].String()
	}
	header, err := ledger.EncodeHeader(&ledger.Header{NoID: 1, Epoch: epoch, Epochs: []ledger.HeaderEpoch{{Epoch: epoch, Providers: chunks}}, Accounts: []ledger.Ref{}})
	if err != nil {
		t.Fatal(err)
	}
	self.commit(t, 1, 10+epoch, epoch, [32]byte{0xac, byte(epoch)}, self.operator.putObject(header), block)
	total, count, err := usage.SumRows(rows)
	if err != nil {
		t.Fatal(err)
	}
	start, end := self.start(epoch), self.start(epoch+1)
	statement := &usage.Statement{DeploymentID: self.cfg.DeploymentID, ChainID: self.cfg.ChainID, GenesisHash: self.cfg.GenesisHash, Netuid: self.cfg.Netuid, Coordinator: common.HexToAddress(self.cfg.Coordinator), VaultV2: self.addresses.Vault, PolicyHash: self.cfg.PolicyHash, NoID: 1, Epoch: epoch,
		Start: usage.Boundary{Number: start, Hash: releaseHex32(self.blocks[start])}, End: usage.Boundary{Number: end, Hash: releaseHex32(self.blocks[end])},
		ProviderChunks: names, ProviderRows: count, TotalUsageBytes: total, TotalUsers: users}
	if err := statement.Seal(self.key); err != nil {
		t.Fatal(err)
	}
	self.operator.publish(t, statement, "")
	return statement
}

// unpublish takes a statement off the operator's API. The fixture's history lists
// every statement of a kind, and a statement under another run is invalid evidence,
// so only one epoch's statement may be listed when a pass reads.
func (self *capSafeHarborTestFixture) unpublish(t *testing.T, statement *usage.Statement) {
	t.Helper()
	hash := self.operator.publish(t, statement, "")
	self.operator.lock.Lock()
	defer self.operator.lock.Unlock()
	delete(self.operator.envelopes, hash)
	delete(self.operator.contentHashKinds, hash)
}

// harborLines are the safe harbor fields an audit's JSON names.
var capSafeHarborTestKeys = []string{`"cap_safe_harbor"`, `"cap_safe_harbor_signature"`, `"usage_source_epoch"`}

func requireNoCapSafeHarbor(t *testing.T, audit DepositAudit) {
	t.Helper()
	encoded, err := json.Marshal(audit)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range capSafeHarborTestKeys {
		if strings.Contains(string(encoded), key) {
			t.Fatalf("an audit the safe harbor did not change names %s: %s", key, encoded)
		}
	}
	if audit.Status == DepositAuditCapSafeHarbor {
		t.Fatalf("%+v", audit)
	}
}

// The audit of a missed root carries the entry it applied and the last verified
// usage's evidence: epoch 0's committed header, root, commit and boundaries, under
// the source epoch's window, and the line and signature verify offline.
func TestCapSafeHarborAuditCarriesItsEntryAndEvidence(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	line := fixture.line(1, 2)
	fixture.publish(t, depositPriceTestKey, line)
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	run := fixture.runAt(t)
	requireCapSafeHarborWeight(t, run, 1)
	audit := run.audit
	if audit.CapSafeHarbor != line || audit.CapSafeHarborSignature != capSafeHarborTestSign(t, depositPriceTestKey, line) || audit.UsageSourceEpoch != 0 ||
		audit.CommittedArtifactHash != releaseHex32(fixture.header) || audit.PayoutRoot != releaseHex32([32]byte{0xab}) || audit.RootCommitBlock != 312 || audit.HttpObservationHash == "" ||
		audit.SourceStartBlock != 10 || audit.SourceEndBlock != 310 || audit.ArtifactDeadlineBlock != fixture.deadline(1) || audit.UsageEvidence != usage.EvidenceKind ||
		audit.RateNumeratorRaoPerGiB != 40_000_000 || audit.RateNumeratorRaoPerUser != 1_000_000 || audit.RateDenominator != 1 {
		t.Fatalf("%+v", audit)
	}
	entry, err := verifiedCapSafeHarborEntry(audit.CapSafeHarbor, audit.CapSafeHarborSignature, fixture.cfg.ChainID, fixture.cfg.Netuid, 1, 2)
	if err != nil || entry.Kind() != amendment.KindCapSafeHarbor || entry.FromEpoch != 2 {
		t.Fatal(entry, err)
	}
	// Neither window scan left its own window: epoch 1's [610, 660] and epoch 0's
	// [310, 360].
	for _, query := range fixture.queries() {
		if !(query[0] == 610 && query[1] <= fixture.deadline(1)) && !(query[0] == 310 && query[1] <= fixture.deadline(0)) {
			t.Fatalf("a scan left its window: %v", fixture.queries())
		}
	}
}

// Only a deposit of exactly the cap changes: short, over and the amount epoch 0's
// usage would owe are judged as without the amendment, pending inside the window and
// unavailable after it, with no weight and no safe harbor field.
func TestCapSafeHarborOtherAmountsEarnNoWeight(t *testing.T) {
	for name, deposit := range map[string]int64{"short": capSafeHarborTestCap - 1, "over": capSafeHarborTestCap + 1, "owed by epoch 0": 160_000_000, "nothing": 0} {
		for _, pending := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				fixture := newCapSafeHarborTestFixture(t, 2)
				fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
				fixture.fundAt(t, big.NewInt(deposit), big.NewInt(0))
				status, block := DepositAuditUnavailable, fixture.deadline(1)+5
				if pending {
					status, block = DepositAuditUnavailablePending, fixture.start(2)+5
				}
				fixture.advanceTo(block)
				run := fixture.runAt(t)
				requireDepositUsageRefused(t, run, status, "not committed")
				requireNoCapSafeHarbor(t, run.audit)
				if run.audit.HttpObservationHash != "" || run.audit.RequiredDepositRao != "0" {
					t.Fatalf("%+v", run.audit)
				}
			})
		}
	}
}

// Normal epochs keep their bytes: without an entry in force, before its first epoch,
// for another operator, or with the source root committed and its statement owing
// the cap or the exact deposit made, the audit is what it always was.
func TestCapSafeHarborNormalEpochsAreUnchanged(t *testing.T) {
	without := func(t *testing.T, publish func(*capSafeHarborTestFixture)) DepositAudit {
		fixture := newCapSafeHarborTestFixture(t, 2)
		publish(fixture)
		fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
		fixture.advanceTo(fixture.deadline(1) + 5)
		run := fixture.runAt(t)
		requireDepositUsageRefused(t, run, DepositAuditUnavailable, "not committed")
		requireNoCapSafeHarbor(t, run.audit)
		return run.audit
	}
	baseline := without(t, func(*capSafeHarborTestFixture) {})
	for name, publish := range map[string]func(*capSafeHarborTestFixture){
		"no file":           func(*capSafeHarborTestFixture) {},
		"before its epoch":  func(f *capSafeHarborTestFixture) { f.publish(t, depositPriceTestKey, f.line(1, 3)) },
		"another operator":  func(f *capSafeHarborTestFixture) { f.publish(t, depositPriceTestKey, f.line(2, 2)) },
		"another signer":    func(f *capSafeHarborTestFixture) { f.publish(t, capSafeHarborTestOtherKey(t), f.line(1, 2)) },
		"no amendments yet": func(f *capSafeHarborTestFixture) { f.steerer.amendments = &releaseAmendments{} },
	} {
		t.Run(name, func(t *testing.T) {
			if audit := without(t, publish); audit != baseline {
				t.Fatalf("%+v differs from %+v", audit, baseline)
			}
		})
	}
	// The root committed: a statement that owes the cap, or the exact deposit for
	// one that owes less, is compliant as always.
	for name, test := range map[string]struct {
		gib     uint64
		deposit int64
	}{"owes the cap": {30, capSafeHarborTestCap}, "exact deposit": {1, 80_000_000}} {
		t.Run(name, func(t *testing.T) {
			audits := []DepositAudit{}
			for _, entry := range []bool{false, true} {
				fixture := newCapSafeHarborTestFixture(t, 2)
				if entry {
					fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
				}
				fixture.unpublish(t, fixture.statement(t, nil))
				fixture.settleEpoch(t, 1, []protocol.LedgerUsageRow{{ClientID: [16]byte{3}, Coldkey: [32]byte{3}, UsageBytes: test.gib << 30}}, depositUsageTestUsers, fixture.start(2)+2)
				fixture.fundAt(t, big.NewInt(test.deposit), big.NewInt(0))
				fixture.advanceTo(fixture.start(2) + 5)
				run := fixture.runAt(t)
				if run.audit.Status != DepositAuditCompliant || !run.audit.Compliant || run.score == nil || run.audit.UsageBytes != test.gib<<30 {
					t.Fatalf("%+v", run.audit)
				}
				requireNoCapSafeHarbor(t, run.audit)
				audits = append(audits, run.audit)
			}
			if audits[0].HttpObservationHash == "" || audits[0].ArtifactHash != audits[1].ArtifactHash || audits[0].RequiredDepositRao != audits[1].RequiredDepositRao || audits[0].Status != audits[1].Status {
				t.Fatalf("the entry changed a normal audit: %+v, %+v", audits[0], audits[1])
			}
		})
	}
}

func capSafeHarborTestOtherKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// A cap deposit made while the source root was not committed stays compliant once
// the root is committed and its statement verifies, though that usage owes less than
// the cap: the weight moves from epoch 0's usage to epoch 1's own.
func TestCapSafeHarborStaysCompliantOnceTheStatementVerifies(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.start(2) + 5)
	requireCapSafeHarborWeight(t, fixture.runAt(t), 1)
	// Epoch 1's root is committed later in its window, and its statement published:
	// 1 GiB and 40 users, which owe 0.08 alpha.
	fixture.unpublish(t, fixture.statement(t, nil))
	fixture.settleEpoch(t, 1, []protocol.LedgerUsageRow{{ClientID: [16]byte{3}, Coldkey: [32]byte{3}, UsageBytes: 1 << 30}}, depositUsageTestUsers, fixture.start(2)+20)
	fixture.advanceTo(fixture.start(2) + 30)
	run := fixture.runAt(t)
	audit := run.audit
	if audit.Status != DepositAuditCapSafeHarbor || !audit.Compliant || audit.SourceEpoch != 1 || audit.UsageSourceEpoch != 1 || audit.UsageBytes != 1<<30 || audit.RequiredDepositRao != "1000000000" || audit.RootCommitBlock != fixture.start(2)+20 || audit.CapSafeHarbor != fixture.line(1, 2) {
		t.Fatalf("%+v", audit)
	}
	if want := big.NewRat(9*80_000_000, 10); run.score == nil || run.score.Cmp(want) != 0 {
		t.Fatalf("weight %v, want %v, what epoch 1's own usage earns", run.score, want)
	}
	// Without the entry the same cap deposit is the mismatch it always was.
	fixture.steerer.amendments = &releaseAmendments{}
	requireDepositUsageRefused(t, fixture.runAt(t), DepositAuditMismatch, "does not equal")
}

// The safe harbor covers the root, not the statement step: with epoch 1's root
// committed but its statement not published yet, a cap deposit is pending as always,
// with no weight and no safe harbor field, until the statement verifies.
func TestCapSafeHarborCommittedRootWithoutItsStatementIsPendingAsAlways(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	statement := fixture.settleEpoch(t, 1, []protocol.LedgerUsageRow{{ClientID: [16]byte{3}, Coldkey: [32]byte{3}, UsageBytes: 1 << 30}}, depositUsageTestUsers, fixture.start(2)+2)
	fixture.unpublish(t, statement)
	fixture.unpublish(t, fixture.statement(t, nil))
	fixture.advanceTo(fixture.start(2) + 5)
	run := fixture.runAt(t)
	requireDepositUsageRefused(t, run, DepositAuditUnavailablePending, "no usage statement is published")
	requireNoCapSafeHarbor(t, run.audit)
	if run.audit.RootCommitBlock != fixture.start(2)+2 {
		t.Fatalf("%+v", run.audit)
	}
}

// Consecutive misses: epochs 1 and 2 both missed their windows, so epoch 3's cap
// deposit is weighted by epoch 0's usage, the last verified, inside epoch 2's window
// and after it.
func TestCapSafeHarborConsecutiveMissesKeepTheLastVerifiedUsage(t *testing.T) {
	for _, pending := range []bool{false, true} {
		fixture := newCapSafeHarborTestFixture(t, 3)
		fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
		fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
		block := fixture.deadline(2) + 5
		if pending {
			block = fixture.start(3) + 5
		}
		fixture.advanceTo(block)
		run := fixture.runAt(t)
		requireCapSafeHarborWeight(t, run, 2)
		if run.audit.UsageSourceEpoch != 0 || run.audit.RootCommitBlock != 312 {
			t.Fatalf("%+v", run.audit)
		}
	}
}

// With no epoch of verified usage before the source epoch, here the pool's first v2
// epoch, a cap deposit has nothing to be weighted by: no weight, pending inside the
// window and unavailable after it, with the entry it applied and nothing read.
func TestCapSafeHarborWithoutVerifiedUsageEarnsNoWeight(t *testing.T) {
	for _, pending := range []bool{false, true} {
		fixture := newCapSafeHarborTestFixture(t, 2)
		fixture.registerPool(1, 1)
		fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
		fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
		status, block := DepositAuditUnavailable, fixture.deadline(1)+5
		if pending {
			status, block = DepositAuditUnavailablePending, fixture.start(2)+5
		}
		fixture.advanceTo(block)
		before := fixture.operator.requests.Load()
		run := fixture.runAt(t)
		requireDepositUsageRefused(t, run, status, "no earlier epoch")
		if run.audit.CapSafeHarbor != fixture.line(1, 2) || run.audit.UsageSourceEpoch != 0 || run.audit.HttpObservationHash != "" || run.audit.CommittedArtifactHash != "" || fixture.operator.requests.Load() != before {
			t.Fatalf("%+v", run.audit)
		}
	}
}

// At a zero price nothing is audited, so the safe harbor changes nothing.
func TestCapSafeHarborZeroPriceIsUnchanged(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.price(fixture.entry, depositPriceTestZeroEntry(t, fixture.cfg.Netuid, 2))
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	run := fixture.runAt(t)
	if run.audit.Status != DepositAuditZeroPrice || !run.audit.Compliant || run.score == nil {
		t.Fatalf("%+v", run.audit)
	}
	requireNoCapSafeHarbor(t, run.audit)
}

// The measurement verifier refuses a safe harbor audit the signed entry or the cap
// does not support.
func TestCapSafeHarborForgedAuditsAreRefused(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	run := fixture.runAt(t)
	verified, err := VerifyReleaseStatsMeasurement(fixture.stats)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(audit DepositAudit) error {
		decision := *run.decision
		decision.DepositAudits = append([]DepositAudit{audit}, run.decision.DepositAudits[1:]...)
		_, _, _, err := releaseMeasurementPools(&decision, map[uint64]VerifiedReleaseStats{1: verified, 2: verified}, map[uint64]map[connect.Id]bool{}, map[uint64]bool{})
		return err
	}
	if err := verify(run.audit); err != nil {
		t.Fatal(err)
	}
	signedBy := func(key *ecdsa.PrivateKey, line string) func(*DepositAudit) {
		return func(audit *DepositAudit) {
			audit.CapSafeHarbor, audit.CapSafeHarborSignature = line, capSafeHarborTestSign(t, key, line)
		}
	}
	for name, change := range map[string]func(*DepositAudit){
		"another signer":      signedBy(capSafeHarborTestOtherKey(t), fixture.line(1, 2)),
		"another operator":    signedBy(depositPriceTestKey, fixture.line(2, 2)),
		"a later first epoch": signedBy(depositPriceTestKey, fixture.line(1, 3)),
		"another deployment":  signedBy(depositPriceTestKey, capSafeHarborTestLine(964, 25, 1, 2)),
		"no entry":            func(audit *DepositAudit) { audit.CapSafeHarbor, audit.CapSafeHarborSignature = "", "" },
		"no signature":        func(audit *DepositAudit) { audit.CapSafeHarborSignature = "" },
		"uppercase signature": func(audit *DepositAudit) {
			audit.CapSafeHarborSignature = strings.ToUpper(audit.CapSafeHarborSignature)
		},
		"short of the cap":    func(audit *DepositAudit) { audit.ObservedDepositRao = "999999999" },
		"another requirement": func(audit *DepositAudit) { audit.RequiredDepositRao = "160000000" },
		"a later usage epoch": func(audit *DepositAudit) { audit.UsageSourceEpoch = 2 },
		"no usage evidence": func(audit *DepositAudit) {
			audit.ArtifactHash, audit.CommittedArtifactHash, audit.HttpObservationHash, audit.PayoutRoot, audit.RootCommitBlock = "", "", "", "", 0
		},
		"another tier": func(audit *DepositAudit) { audit.RateNumeratorRaoPerGiB = 20_000_000 },
		"pending after window": func(audit *DepositAudit) {
			audit.Status, audit.Compliant, audit.Disposition, audit.Error = DepositAuditUnavailablePending, false, "zero_pool_weight", "x"
		},
		"a usage epoch, no entry": func(audit *DepositAudit) {
			*audit = run.decision.DepositAudits[0]
			audit.CapSafeHarbor, audit.CapSafeHarborSignature, audit.Status = "", "", DepositAuditCompliant
		},
		"a mismatch with an entry": func(audit *DepositAudit) {
			audit.Status, audit.Compliant, audit.Disposition, audit.Error, audit.ObservedDepositRao = DepositAuditMismatch, false, "zero_pool_weight", "x", "1"
		},
	} {
		audit := run.audit
		change(&audit)
		if err := verify(audit); err == nil {
			t.Errorf("%s: the verifier accepted %+v", name, audit)
		}
	}
}

// Replay judges by the decision's own entry, which must authenticate, and by the
// chain: a claim the chain does not support, or a forged entry, stops it.
func TestCapSafeHarborReplayRefusesWhatTheChainDoesNotSupport(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	run := fixture.runAt(t)
	replay := func(claimed DepositAudit, observed *releaseDecisionChainV2Observation) error {
		custody := &releaseEvidenceV2StartupReferences{remaining: fixture.cfg.EvidenceV2.Bounds.MaxHistoryBytes}
		defer custody.close()
		audit, err := fixture.history().historicalDepositAuditWithCaptureV2(t.Context(), observed, observed.operators[0], claimed, run.decision, custody)
		if err == nil && audit != claimed {
			return errDepositUsageReadTimeSpent
		}
		return err
	}
	observed, err := fixture.observe(t, run.decision)
	if err != nil {
		t.Fatal(err)
	}
	if !observed.operators[0].harborRead || observed.operators[0].harborSource == nil || observed.operators[0].harborSource.epoch != 0 {
		t.Fatalf("%+v", observed.operators[0])
	}
	if err := replay(run.audit, observed); err != nil {
		t.Fatal(err)
	}
	forged := run.audit
	forged.CapSafeHarborSignature = capSafeHarborTestSign(t, capSafeHarborTestOtherKey(t), forged.CapSafeHarbor)
	if err := replay(forged, observed); err == nil {
		t.Fatal("replay accepted another signer's entry")
	}
	// The usage that weighs the pool is the retained statement's, which the pure
	// verifier cannot see and replay reads.
	inflated := run.audit
	inflated.UsageBytes++
	if err := replay(inflated, observed); err == nil {
		t.Fatal("replay accepted usage the retained statement does not hold")
	}
	unread := *observed
	unread.operators = append([]releaseDecisionChainV2Operator{}, observed.operators...)
	unread.operators[0].harborRead, unread.operators[0].harborSource = false, nil
	if err := replay(run.audit, &unread); err == nil {
		t.Fatal("replay accepted a safe harbor its observation never looked for")
	}
	other := *observed
	other.operators = append([]releaseDecisionChainV2Operator{}, observed.operators...)
	other.operators[0].deposit = big.NewInt(capSafeHarborTestCap - 1)
	if err := replay(run.audit, &other); err == nil {
		t.Fatal("replay accepted a safe harbor for a deposit other than the cap")
	}
}

// The production row checks a safe harbor audit's evidence against the chain: the
// last verified usage the chain names, or, once the source root is committed, the
// source epoch's own commit.
func TestCapSafeHarborOwnerRecycleMatchesTheChain(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	run := fixture.runAt(t)
	observed, err := fixture.observe(t, run.decision)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyOwnerRecycleDepositAuditSource(run.audit, observed.operators[0], observed, run.decision); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*DepositAudit){
		"usage epoch":  func(audit *DepositAudit) { audit.UsageSourceEpoch = 1 },
		"ledger hash":  func(audit *DepositAudit) { audit.CommittedArtifactHash = releaseHex32([32]byte{9}) },
		"commit block": func(audit *DepositAudit) { audit.RootCommitBlock++ },
		"boundary":     func(audit *DepositAudit) { audit.SourceEndBlock++ },
		"no evidence":  func(audit *DepositAudit) { audit.CommittedArtifactHash = "" },
	} {
		changed := run.audit
		change(&changed)
		if err := verifyOwnerRecycleDepositAuditSource(changed, observed.operators[0], observed, run.decision); err == nil {
			t.Errorf("%s: production accepted a changed safe harbor audit", name)
		}
	}
	committed := observed.operators[0]
	committed.usageCommit = &releaseDepositUsageCommit{seq: 1, root: [32]byte{1}, ledgerHash: [32]byte{2}, block: 615}
	if err := verifyOwnerRecycleDepositAuditSource(run.audit, committed, observed, run.decision); err == nil {
		t.Fatal("production accepted the last verified usage for a committed source root")
	}
}

// Replay from an archive, without validator state, reaches the same audit: the
// capture holds the observation, under the source epoch's slot, and epoch 0's
// ledger objects, which the safe harbor read.
func TestCapSafeHarborReplaysFromAnArchiveWithoutValidatorState(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	run := fixture.runAt(t)
	reader, err := NewHTTPArtifactReader(fixture.cfg.Operators[0].APIURL, fixture.cfg.DeploymentID, fixture.cfg.Netuid)
	if err != nil {
		t.Fatal(err)
	}
	_, path, err := releaseDepositObservationRequestV2(&fixture.cfg, fixture.steerer.hotkey.PublicKey(), run.decision, run.audit, reader)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if ReleaseMeasurementContentHash(observation) != run.audit.HttpObservationHash {
		t.Fatal("the safe harbor's observation is not in its source epoch's slot")
	}
	sources := map[ReleaseEvidenceV2CaptureSource][]byte{}
	if err := emitDepositUsageObjectsV2(t.Context(), fixture.cfg.StateDir, fixture.cfg.Operators[0].APIURL, run.audit, depositUsageTestExchanges(t, observation), func(source ReleaseEvidenceV2CaptureSource, encoded []byte) error {
		sources[source] = encoded
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(sources) == 0 {
		t.Fatal("no ledger object of the last verified usage was emitted")
	}
	name, err := filepath.Rel(fixture.cfg.StateDir, path)
	if err != nil {
		t.Fatal(err)
	}
	sources[ReleaseEvidenceV2CaptureSource{Kind: "private", Name: filepath.ToSlash(name)}] = observation
	archiveSources := map[ReleaseEvidenceV2CaptureSource]ReleaseEvidenceV2ArchiveSource{}
	for source, encoded := range sources {
		archiveSources[source] = ReleaseEvidenceV2ArchiveSource{Source: source, SizeBytes: uint64(len(encoded)), ContentHash: ReleaseMeasurementContentHash(encoded)}
	}
	observed, err := fixture.observe(t, run.decision)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(fixture.cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	root := newAttemptSettlementRuntimeV2TestStateDir(t)
	owner := &releaseEvidenceV2ArchiveOwner{ctx: t.Context(), cfg: fixture.cfg, root: root, sources: archiveSources, readSource: func(_ context.Context, source ReleaseEvidenceV2CaptureSource) ([]byte, error) {
		return sources[source], nil
	}}
	if owner.anchor, err = os.Lstat(root); err != nil {
		t.Fatal(err)
	}
	custody := &releaseEvidenceV2StartupReferences{remaining: fixture.cfg.EvidenceV2.Bounds.MaxHistoryBytes, archive: owner}
	replayed, err := fixture.history().historicalDepositAuditWithCaptureV2(t.Context(), observed, observed.operators[0], run.audit, run.decision, custody)
	if err != nil || replayed != run.audit {
		t.Fatalf("archive replay %+v differs from %+v: %v", replayed, run.audit, err)
	}
}
