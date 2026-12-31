//go:build linux || darwin

// A vote that changes after a start is the only one verified again. The start
// resumes an accepted record, so it rebuilds options for the newest vote alone;
// the vote before it must not lose its verdict when that newest one changes.
package validator

import (
	"context"
	"fmt"
	"testing"
)

// The fixture's native epoch signed again after its first vote failed: a real
// successor artifact, envelope and vector over the same cuts and chain reads.
func intentV2ChangedAfterStartTestResign(t *testing.T, fixture *productionContinuationTestFixture) *SteeringIntent {
	t.Helper()
	measurement, cfg := fixture.production.operator.measurement, fixture.production.cfg
	measurement.provider.artifact.PreviousArtifactHash = ReleaseMeasurementContentHash(measurement.encoded)
	encoded, _, err := SealReleaseMeasurementArtifactV2(t.Context(), measurement.provider.artifact, fixture.production.providerOptions(t))
	if err != nil {
		t.Fatalf("seal the successor measurement: %v", err)
	}
	measurement.encoded = encoded
	stage, provider := fixture.production.stage(t)
	intent, envelope := fixture.production.intentAndEnvelope(t, stage, provider)
	intent.MeasurementArtifactPath, intent.MeasurementArtifactSize, err = persistReleaseMeasurementArtifact(cfg.StateDir, encoded, intent.MeasurementArtifactHash)
	if err != nil {
		t.Fatal(err)
	}
	intent.MeasurementEnvelopePath, intent.MeasurementEnvelopeSize, err = persistReleaseMeasurementEnvelope(cfg.StateDir, envelope, intent.MeasurementEnvelopeHash)
	if err != nil {
		t.Fatal(err)
	}
	return intent
}

// The stored reason, as the pending owner writes it, of a vote whose nonce
// another finalized extrinsic spent.
func intentV2ChangedAfterStartTestReason(intent *SteeringIntent) error {
	return fmt.Errorf("steering nonce %d was consumed by a different finalized extrinsic by scanned block %d", intent.Prepared.AccountNonce, intent.Prepared.PreparedAtBlock+1)
}

// Two real retained votes, the last one pending.
func intentV2ChangedAfterStartTestHistory(t *testing.T) (*productionContinuationTestFixture, *SteeringIntent) {
	t.Helper()
	fixture := newProductionContinuationTestFixture(t)
	first, err := fixture.steerer.intents.beginV2(t.Context(), *fixture.intent)
	if err != nil {
		t.Fatalf("actual nonempty V2 begin: %v", err)
	}
	if err := fixture.steerer.intents.markFailedV2(t.Context(), first.VectorHash, intentV2ChangedAfterStartTestReason(first)); err != nil {
		t.Fatalf("actual V2 failure: %v", err)
	}
	last, err := fixture.steerer.intents.beginV2(t.Context(), *intentV2ChangedAfterStartTestResign(t, fixture))
	if err != nil {
		t.Fatalf("actual V2 successor begin: %v", err)
	}
	return fixture, last
}

// The start's store reuses the whole record, then the pending vote ends. The
// next read repeats exactly what the next start would: the changed vote and its
// lineage to the one before it. Verifying from the first vote again would ask
// the origin for objects it no longer has once they are past their retention,
// and every read of a long history would then fail.
func TestIntentV2ChangedAfterStartKeepsEarlierVerdicts(t *testing.T) {
	fixture, last := intentV2ChangedAfterStartTestHistory(t)
	verified := newReleaseStartupVerified()
	ctx := withReleaseStartupVerified(t.Context(), verified)
	start := func() *IntentStore {
		t.Helper()
		store, err := newReleaseIntentStoreV2(fixture.runtime)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	read := func(store *IntentStore, status string) int {
		t.Helper()
		requests := fixture.artifactReads.Load()
		current, err := store.currentV2(ctx)
		if err != nil || current == nil || current.VectorHash != last.VectorHash || current.Status != status {
			t.Fatalf("read of the %s vote: %v", status, err)
		}
		return int(fixture.artifactReads.Load() - requests)
	}
	whole := read(start(), "pending")
	running := start()
	if objects := read(running, "pending"); objects != 0 {
		t.Fatalf("a start repeated %d object reads of an accepted record", objects)
	}
	if err := running.markFailedV2(ctx, last.VectorHash, intentV2ChangedAfterStartTestReason(last)); err != nil {
		t.Fatalf("actual V2 failure after a start: %v", err)
	}
	changed := read(running, "failed")
	if changed == 0 || changed >= whole {
		t.Fatalf("the changed vote was verified with %d object reads, the whole history takes %d", changed, whole)
	}
	if repeated := read(running, "failed"); repeated != 0 {
		t.Fatalf("the verified change was not reused: %d object reads", repeated)
	}
	digests, _ := intentV2ChangedAfterStartTestDigests(t, running)
	if running.v2.verified == nil || running.v2.verified.reusablePrefix(running.v2.verifiedAuthority(), digests) != len(digests) {
		t.Fatal("the read left no verdict for the changed history")
	}
}

// The same change read by the process that starts next costs the same.
func TestIntentV2ChangedAfterStartCostsWhatANewStartCosts(t *testing.T) {
	fixture, last := intentV2ChangedAfterStartTestHistory(t)
	verified := newReleaseStartupVerified()
	ctx := withReleaseStartupVerified(t.Context(), verified)
	read := func(ctx context.Context, store *IntentStore) int {
		t.Helper()
		requests := fixture.artifactReads.Load()
		if current, err := store.currentV2(ctx); err != nil || current == nil || current.VectorHash != last.VectorHash {
			t.Fatalf("actual V2 read: %v", err)
		}
		return int(fixture.artifactReads.Load() - requests)
	}
	stores := make([]*IntentStore, 3)
	for index := range stores {
		var err error
		if stores[index], err = newReleaseIntentStoreV2(fixture.runtime); err != nil {
			t.Fatal(err)
		}
	}
	read(ctx, stores[0])
	if objects := read(ctx, stores[1]); objects != 0 {
		t.Fatalf("a start repeated %d object reads of an accepted record", objects)
	}
	accepted := newReleaseStartupVerified()
	accepted.intents = append([][32]byte(nil), verified.intents...)
	if err := stores[1].markFailedV2(ctx, last.VectorHash, intentV2ChangedAfterStartTestReason(last)); err != nil {
		t.Fatal(err)
	}
	running := read(ctx, stores[1])
	next := read(withReleaseStartupVerified(t.Context(), accepted), stores[2])
	if running != next || next == 0 {
		t.Fatalf("the running process read %d objects for one changed vote, the next start reads %d", running, next)
	}
}

func intentV2ChangedAfterStartTestDigests(t *testing.T, store *IntentStore) ([][32]byte, []SteeringIntent) {
	t.Helper()
	history, err := store.authenticatedIntentsV2(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all := make([]*SteeringIntent, len(history))
	for index := range history {
		all[index] = &history[index]
	}
	return intentV2VerifiedHistoryTestDigests(t, all), history
}
