//go:build linux || darwin

// A chain that stops with a vote pending and resumes under a later runtime
// ends that vote: its signed bytes can never take effect, and native epochs have
// passed. The next vote follows it across a gap, although it was never public.
package validator

import (
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/protocol"
)

const (
	nativeGapUnlandedTestPublic = nativeGapOwnTestLast - 1
	nativeGapUnlandedTestNative = nativeGapOwnTestLast + 11
)

// The stored reason, word for word: retained histories already hold it.
const nativeGapUnlandedTestReason = "steering bytes signed under runtime node-subtensor/604 were not included through block 9410100, whose runtime node-subtensor/607 rejects their signed spec version"

// The newest retained vote: prepared, failed, proved never in a block.
func nativeGapUnlandedTestCurrent() *SteeringIntent {
	intent := nativeGapBridgeTestIntent(nativeGapOwnTestLast, "failed")
	intent.VectorHash, intent.Error = "last", nativeGapUnlandedTestReason
	intent.Prepared = &crv4.PreparedSubmission{AccountNonce: 41, PreparedAtBlock: nativeGapOwnTestBlock + 20, SourceCommitment: &crv4.PreparedSourceCommitment{Hash: releaseHex32([32]byte{0x6d})}}
	return intent
}

// The applied vote before it, whose commitment the source slot still holds.
func nativeGapUnlandedTestApplied() *SteeringIntent {
	intent := nativeGapOwnTestCurrent()
	intent.SubnetEpoch, intent.MeasurementArtifactHash, intent.VectorHash = nativeGapUnlandedTestPublic, nativeGapBridgeTestArtifactHash(nativeGapUnlandedTestPublic), "applied"
	return intent
}

// Only an edge the validator recorded itself starts at a vote that never
// landed, and it admits that vote's successor and nothing else. The same edge
// from a pinned file is refused, alone and beside others.
func TestNativeGapBridgeAdmitsAPredecessorThatNeverLanded(t *testing.T) {
	t.Parallel()
	applied, current := nativeGapUnlandedTestApplied(), nativeGapUnlandedTestCurrent()
	F := nativeGapUnlandedTestNative + 1
	edge := ReleaseNativeGapBridgeEdge{LastNativeEpoch: current.SubnetEpoch, LastArtifactHash: current.MeasurementArtifactHash, FirstNativeEpoch: F}
	cfg := nativeGapOwnTestConfig(t)
	if err := recordReleaseNativeGapOwnEdge(cfg, edge); err != nil {
		t.Fatal(err)
	}
	bridge, err := readReleaseNativeGapOwnEdges(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := bridge.matchHistory(t.Context(), []*SteeringIntent{applied, current})
	if err != nil || owner.crossed {
		t.Fatalf("a start refused the edge from a vote that never landed: %v", err)
	}
	next := nativeGapBridgeTestIntent(F+2, "pending")
	if !owner.allowsIntentEdge(current, next) {
		t.Fatal("the edge did not admit its successor")
	}
	if err := validateSteeringIntentSuccessorWithGapsV2(current, next, owner.allowsIntentEdge(current, next)); err != nil {
		t.Fatalf("the crossing vote was refused: %v", err)
	}
	if owner.allowsIntentEdge(current, nativeGapBridgeTestIntent(F-1, "pending")) || owner.allowsIntentEdge(applied, next) {
		t.Fatal("the edge admitted an earlier epoch or another predecessor")
	}
	if crossed, err := bridge.matchHistory(t.Context(), []*SteeringIntent{applied, current, next}); err != nil || !crossed.crossed {
		t.Fatalf("a restart refused the crossed history: %v", err)
	}
	for name, change := range map[string]func(*SteeringIntent){
		"pending":                      func(intent *SteeringIntent) { intent.Status, intent.Error = "pending", "" },
		"finalized":                    func(intent *SteeringIntent) { intent.Status, intent.Error, intent.FinalizedBlock = "finalized", "", 5 },
		"failed after a finalized one": func(intent *SteeringIntent) { intent.FinalizedBlock = 5 },
		"failed with an extrinsic":     func(intent *SteeringIntent) { intent.ExtrinsicHash = releaseHex32([32]byte{1}) },
		"failed in its dispatch": func(intent *SteeringIntent) {
			intent.Error = (&crv4.FinalizedDispatchError{Detail: "SubtensorModule"}).Error()
		},
		"failed for another reason": func(intent *SteeringIntent) { intent.Error = "expired" },
		"failed with a block hash":  func(intent *SteeringIntent) { intent.FinalizedBlockHash = releaseHex32([32]byte{1}) },
	} {
		changed := *current
		change(&changed)
		if _, err := bridge.matchHistory(t.Context(), []*SteeringIntent{applied, &changed}); err == nil {
			t.Fatalf("a start accepted an edge from a %s vote", name)
		}
		if owner.allowsIntentEdge(&changed, next) {
			t.Fatalf("an edge crossed from a %s vote", name)
		}
	}
	// By hand: no proof from the chain stands behind it.
	pinned := nativeGapBridgeEdgesTestBridge(edge)
	if _, err := pinned.matchHistory(t.Context(), []*SteeringIntent{applied, current}); err == nil {
		t.Fatal("a pinned edge started at a vote that never landed")
	}
	if (&releaseNativeGapBridgeV2{bridge: pinned}).allowsIntentEdge(current, next) {
		t.Fatal("a pinned edge crossed from a vote that never landed")
	}
	// Beside a pinned file, and in the config's own copy, it stays recorded;
	// the pinned file's edges gain nothing from it.
	before := nativeGapBridgeTestIntent(nativeGapUnlandedTestPublic-4, "applied")
	pinned = nativeGapBridgeEdgesTestBridge(ReleaseNativeGapBridgeEdge{LastNativeEpoch: before.SubnetEpoch, LastArtifactHash: before.MeasurementArtifactHash, FirstNativeEpoch: applied.SubnetEpoch})
	merged, err := mergeReleaseNativeGapBridges(&pinned, bridge)
	if err != nil {
		t.Fatal(err)
	}
	copied := merged.clone()
	if _, err := copied.matchHistory(t.Context(), []*SteeringIntent{before, applied, current}); err != nil {
		t.Fatalf("a recorded edge lost its proof beside a pinned file: %v", err)
	}
	unlanded := *before
	unlanded.Status, unlanded.Error, unlanded.Prepared = "failed", nativeGapUnlandedTestReason, current.Prepared
	if _, err := copied.matchHistory(t.Context(), []*SteeringIntent{&unlanded, applied, current}); err == nil {
		t.Fatal("a pinned edge borrowed the recorded edge's proof")
	}
}

// The slot decides, and it must still hold the applied vote before the failed
// one. Everything else that stopped the automatic edge still does.
func TestNativeGapOwnEdgeRuleAfterAVoteThatNeverLanded(t *testing.T) {
	t.Parallel()
	approved, native := nativeGapOwnTestApproved(26990), nativeGapUnlandedTestNative
	applied, current, slot := nativeGapUnlandedTestApplied(), nativeGapUnlandedTestCurrent(), nativeGapOwnTestSlot()
	if refusal := releaseNativeGapOwnEdgeRefusalAfter(true, current, applied, native, approved, slot); refusal != "" {
		t.Fatalf("the gap after a vote that never landed was refused: %s", refusal)
	}
	with := func(intent *SteeringIntent, change func(*SteeringIntent)) *SteeringIntent {
		changed := *intent
		change(&changed)
		return &changed
	}
	own := &crv4.FinalizedCommitment{Hash: [32]byte{0x6d}, CommitmentBlock: nativeGapOwnTestBlock + 9}
	laterBlock := nativeGapOwnTestSlot()
	laterBlock.CommitmentBlock++
	for _, test := range []struct {
		name            string
		plain           bool
		current, public *SteeringIntent
		native          uint64
		approved        func(uint64) bool
		observed        *crv4.FinalizedCommitment
		want            string
	}{
		{"its own commitment is public after all", true, current, applied, native, approved, own, nativeGapEdgeSourceSlot},
		{"the slot was written again", true, current, applied, native, approved, laterBlock, nativeGapEdgeSourceSlot},
		{"slot read empty", true, current, applied, native, approved, nil, nativeGapEdgeSourceSlot},
		{"no public decision", true, current, nil, native, approved, slot, nativeGapEdgePredecessorStatus},
		{"itself as the public decision", true, current, current, native, approved, own, nativeGapEdgePredecessorStatus},
		{"the public decision failed", true, current, with(applied, func(intent *SteeringIntent) { intent.Status = "failed" }), native, approved, slot, nativeGapEdgePredecessorStatus},
		{"the public decision waits", true, current, with(applied, func(intent *SteeringIntent) { intent.Status = "finalized" }), native, approved, slot, nativeGapEdgePredecessorStatus},
		{"pending may still land", true, with(current, func(intent *SteeringIntent) { intent.Status = "pending" }), applied, native, approved, slot, nativeGapEdgePredecessorStatus},
		{"its dispatch failed in a block", true, with(current, func(intent *SteeringIntent) {
			intent.Error = (&crv4.FinalizedDispatchError{Detail: "SubtensorModule"}).Error()
		}), applied, native, approved, slot, nativeGapEdgePredecessorStatus},
		{"it failed for another reason", true, with(current, func(intent *SteeringIntent) { intent.Error = "expired" }), applied, native, approved, slot, nativeGapEdgePredecessorStatus},
		{"it reached a finalized block", true, with(current, func(intent *SteeringIntent) { intent.FinalizedBlock = 7 }), applied, native, approved, slot, nativeGapEdgePredecessorStatus},
		{"provisional or adopted history", false, current, applied, native, approved, slot, nativeGapEdgeNotPlainProduction},
		{"no gap at all", true, current, applied, current.SubnetEpoch + 1, approved, slot, nativeGapEdgeTooLong},
		{"longer than the bound", true, current, applied, current.SubnetEpoch + releaseNativeGapOwnEdgeMaximumEpochs + 1, approved, slot, nativeGapEdgeTooLong},
		{"approval ends at this epoch", true, current, applied, native, nativeGapOwnTestApproved(native), slot, nativeGapEdgeApprovalWindow},
	} {
		if refusal := releaseNativeGapOwnEdgeRefusalAfter(test.plain, test.current, test.public, test.native, test.approved, test.observed); refusal != test.want {
			t.Errorf("%s: got %q, want %q", test.name, refusal, test.want)
		}
	}
}

// Only votes that never landed are passed over on the way back, and an edge is
// never started at a vote a later start could confuse with another.
func TestNativeGapPublicDecision(t *testing.T) {
	t.Parallel()
	applied, current := *nativeGapUnlandedTestApplied(), *nativeGapUnlandedTestCurrent()
	retried := current
	retried.VectorHash, retried.MeasurementArtifactHash = "first try", nativeGapBridgeTestArtifactHash(1)
	landed := current
	landed.VectorHash, landed.FinalizedBlock, landed.MeasurementArtifactHash = "landed", 7, nativeGapBridgeTestArtifactHash(2)
	dispatched := current
	dispatched.VectorHash, dispatched.Error, dispatched.MeasurementArtifactHash = "dispatched", (&crv4.FinalizedDispatchError{}).Error(), nativeGapBridgeTestArtifactHash(3)
	repeated := current
	repeated.VectorHash = "same artifact"
	for _, test := range []struct {
		name    string
		history []SteeringIntent
		want    string
	}{
		{"nothing retained", nil, ""},
		{"applied is its own", []SteeringIntent{current, applied}, "applied"},
		{"before one failed vote", []SteeringIntent{applied, current}, "applied"},
		{"before a retry of the same epoch", []SteeringIntent{applied, retried, current}, "applied"},
		{"a failed vote that landed is the newest", []SteeringIntent{applied, landed, current}, "landed"},
		{"a failed dispatch was in a block", []SteeringIntent{applied, dispatched, current}, "dispatched"},
		{"none ever landed", []SteeringIntent{retried, current}, ""},
		{"two votes share epoch and artifact", []SteeringIntent{applied, repeated, current}, ""},
	} {
		got := ""
		if public := releaseNativeGapPublicDecision(test.history); public != nil {
			got = public.VectorHash
		}
		if got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

// The whole recovery on the edge rules, from the hold to the crossing: the
// head state is the failed vote's, the recorded edge idles until its first
// epoch, the next input folds once, and a second gap refuses again.
func TestNativeGapOwnEdgeResumesAfterAVoteThatNeverLanded(t *testing.T) {
	t.Parallel()
	limits := headEMAStoreV2TestLimits()
	budget := releaseHeadV2Budget{limit: limits.MaxControlBytes}
	alpha := protocol.Rational{Numerator: 1, Denominator: 4}
	key := FleetScoreKey{FleetID: [32]byte{1}, Hotkey: [32]byte{2}, Generation: 1, UID: 7}
	store, err := NewHeadEMAStoreV2(t.Context(), newReleaseHeadV2TestStateDir(t), limits)
	if err != nil {
		t.Fatal(err)
	}
	applied, current, E := nativeGapUnlandedTestApplied(), nativeGapUnlandedTestCurrent(), nativeGapUnlandedTestNative
	if _, _, err := store.FoldForEpochV2(t.Context(), current.SubnetEpoch, map[FleetScoreKey]*big.Rat{key: big.NewRat(8, 1)}, alpha); err != nil {
		t.Fatal(err)
	}
	if err := store.admitReleaseHeadV2Known(t.Context(), E, alpha, limits.MaxEntries, budget); !errors.Is(err, errReleaseHeadEMANativeGap) {
		t.Fatalf("head admission without an edge: %v", err)
	}
	public := releaseNativeGapPublicDecision([]SteeringIntent{*applied, *current})
	if refusal := releaseNativeGapOwnEdgeRefusalAfter(true, current, public, E, nativeGapOwnTestApproved(26990), nativeGapOwnTestSlot()); refusal != "" {
		t.Fatal(refusal)
	}
	cfg, F := nativeGapOwnTestConfig(t), E+1
	if err := recordReleaseNativeGapOwnEdge(cfg, ReleaseNativeGapBridgeEdge{LastNativeEpoch: current.SubnetEpoch, LastArtifactHash: current.MeasurementArtifactHash, FirstNativeEpoch: F}); err != nil {
		t.Fatal(err)
	}
	own, err := readReleaseNativeGapOwnEdges(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := own.matchHistory(t.Context(), []*SteeringIntent{applied, current})
	if err != nil || owner.crossed {
		t.Fatalf("the next start refused its own pending edge: %v", err)
	}
	if err := owner.requireFirstEpoch(current, E); err != ErrSteeringAlreadyFinal {
		t.Fatalf("the rest of the recording epoch must idle: %v", err)
	}
	store.v2.nativeGapBridge = owner
	if err := errors.Join(owner.requireFirstEpoch(current, F), store.admitReleaseHeadV2Known(t.Context(), F, alpha, limits.MaxEntries, budget)); err != nil {
		t.Fatalf("the first epoch was refused: %v", err)
	}
	_, records, err := store.FoldForEpochV2(t.Context(), F, map[FleetScoreKey]*big.Rat{key: big.NewRat(4, 1)}, alpha)
	if err != nil || len(records) != 1 || records[0].Prior.Numerator != "8" || records[0].Next.Numerator != "7" {
		t.Fatalf("the crossing fold: %+v %v", records, err)
	}
	crossing := nativeGapBridgeTestIntent(F, "applied")
	if err := validateSteeringIntentSuccessorWithGapsV2(current, crossing, (&releaseIntentV2Owner{nativeGapBridge: owner}).allowsIntentGap(current, crossing)); err != nil {
		t.Fatalf("the crossing vote was refused: %v", err)
	}
	if crossed, err := own.matchHistory(t.Context(), []*SteeringIntent{applied, current, crossing}); err != nil || !crossed.crossed {
		t.Fatalf("a restart refused the crossed history: %v", err)
	}
	if !store.refusesNativeEpochGap(F + 2) {
		t.Fatal("the edge admitted a second gap")
	}
}

// Through the real slot decoder: the slot an applied vote's finalized write
// left admits the edge from a later vote that never landed.
func TestRecordNativeGapEdgeAfterAVoteThatNeverLanded(t *testing.T) {
	fixture := newProductionContinuationTestFixture(t)
	native := installProductionContinuationNative(t, fixture)
	pending := fixture.beginAndLoseAcknowledgement(t, native)
	native.receiptNumber, fixture.production.head = 101, 102
	fixture.production.extrinsicsKVs = map[uint64][]string{101: {pending.Prepared.ExtrinsicHex}}
	if err := fixture.steerer.submitOnceV2(t.Context()); !errors.Is(err, ErrSteeringAlreadyFinal) {
		t.Fatalf("the original receipt did not reconcile: %v", err)
	}
	native.applied = true
	fixture.production.head = max(uint64(102), pending.Prepared.RevealBlock)
	var transition *productionSteeringTransition
	if err := fixture.steerer.submitOnceV2(t.Context()); !errors.As(err, &transition) || transition.revealWait {
		t.Fatalf("the row did not apply: %v", err)
	}
	public, err := fixture.steerer.intents.currentV2(t.Context())
	if err != nil || public == nil || public.Status != "applied" {
		t.Fatalf("no applied intent: %v", err)
	}
	current := nativeGapUnlandedTestCurrent()
	current.SubnetEpoch = public.SubnetEpoch + 1
	current.MeasurementArtifactHash = nativeGapBridgeTestArtifactHash(current.SubnetEpoch)
	path := filepath.Join(fixture.steerer.cfg.StateDir, releaseNativeGapOwnEdgesName)
	hold := &productionNativeGapHold{lastEpoch: current.SubnetEpoch, lastStatus: current.Status, lastArtifactHash: current.MeasurementArtifactHash, nativeEpoch: current.SubnetEpoch + 2}
	// Without the vote before it there is nothing the slot could prove.
	if err := fixture.steerer.recordNativeGapEdgeAfter(t.Context(), current, nil, hold, fixture.production.block(public.FinalizedBlock)); err != nil || hold.edgeRefused != nativeGapEdgePredecessorStatus {
		t.Fatalf("refused %q: %v", hold.edgeRefused, err)
	}
	// The retained history's last vote is another one: hold and look again.
	var failed *productionNativeGapHold
	if err := fixture.steerer.recordNativeGapEdge(t.Context(), current, hold, fixture.production.block(public.FinalizedBlock)); !errors.As(err, &failed) || failed.cause == nil {
		t.Fatalf("a vote the store does not hold recorded an edge: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refusal wrote the edges file: %v", err)
	}
	err = fixture.steerer.recordNativeGapEdgeAfter(t.Context(), current, public, hold, fixture.production.block(public.FinalizedBlock))
	var recorded *productionNativeGapEdgeRecorded
	if !errors.As(err, &recorded) || hold.edgeRefused != "" {
		t.Fatalf("the applied vote's slot did not admit the edge: refused %q: %v", hold.edgeRefused, err)
	}
	want := ReleaseNativeGapBridgeEdge{LastNativeEpoch: current.SubnetEpoch, LastArtifactHash: current.MeasurementArtifactHash, FirstNativeEpoch: current.SubnetEpoch + 3}
	own, err := readReleaseNativeGapOwnEdges(fixture.steerer.cfg.StateDir)
	if err != nil || !slices.Equal(own.Edges(), []ReleaseNativeGapBridgeEdge{want}) {
		t.Fatalf("the file does not hold the edge: %v %v", own, err)
	}
}

// Through the real retained store: two failed tries of one epoch and nothing
// public before them leave no decision the slot could prove, and write no edge.
func TestRecordNativeGapEdgeNeedsAPublicDecisionInTheRetainedHistory(t *testing.T) {
	fixture, last := intentV2ChangedAfterStartTestHistory(t)
	store := fixture.steerer.intents
	if err := store.markFailedV2(t.Context(), last.VectorHash, intentV2ChangedAfterStartTestReason(last)); err != nil {
		t.Fatal(err)
	}
	current, err := store.currentV2(t.Context())
	if err != nil || !productionPendingNeverIncluded(current) {
		t.Fatalf("the retained vote did not end unlanded: %v", err)
	}
	history, err := store.authenticatedIntentsV2(t.Context())
	if err != nil || len(history) != 2 || releaseNativeGapPublicDecision(history) != nil {
		t.Fatalf("%d retained votes named a public decision: %v", len(history), err)
	}
	hold := &productionNativeGapHold{lastEpoch: current.SubnetEpoch, lastStatus: current.Status, lastArtifactHash: current.MeasurementArtifactHash, nativeEpoch: current.SubnetEpoch + 2}
	installProductionContinuationNative(t, fixture)
	var recorded *productionNativeGapEdgeRecorded
	if err := fixture.steerer.recordNativeGapEdge(t.Context(), current, hold, fixture.production.block(100)); errors.As(err, &recorded) {
		t.Fatalf("an edge was recorded without a public decision: %+v", recorded.edge)
	}
	if _, err := os.Lstat(filepath.Join(fixture.steerer.cfg.StateDir, releaseNativeGapOwnEdgesName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refusal wrote the edges file: %v", err)
	}
}
