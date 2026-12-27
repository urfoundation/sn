//go:build linux || darwin

// The startup phase and the weights reader publish through the real progress
// owner and publisher. Synthetic clocks, a fake chain reader and publisher
// barriers stand in for time; nothing waits on a sleep.
package validator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/protocol"
)

// One read and no wait: the observer returns after its first publication.
func releaseWeightsTestOnce(context.Context, time.Duration) bool { return false }

// The 12-11 21:50Z restart: the validator replayed and verified history for
// about an hour, and its progress file kept the previous process's native and
// steering evidence, none of it current, and no age of the hotkey's weights,
// while the weight fallback's timer was stopped for the deploy. Health.py had
// nothing to publish, so the weight age was absent, not stale. A restarted
// process in its replay stage now publishes that it is starting, which stage
// it is in, and the age of its hotkey's weights read from a finalized block.
func TestReleaseProgressStartupPublishesPhaseAndWeightsAge(t *testing.T) {
	// The previous process's last file, steering normally: block 9701756, its
	// commit at 9701749 seven blocks old.
	prior, clock := newReleaseProgressTest(t)
	clock.set(time.Date(2026, 12, 11, 21, 50, 9, 0, time.UTC))
	prior.observeNative(&crv4.EpochScheduleState{CurrentBlock: 9701756, SubnetEpochIndex: 26884, LastEpochBlock: 9701722, Tempo: 360, BlocksSinceLastStep: 34}, nil)
	prior.observeSteering(26884, true, "complete", true)
	prior.observeWeights(releaseWeightsReading{uid: 1, block: 9701756, lastUpdate: 9701749}, nil)
	previous := releaseProgressTestSnapshot(t, prior)
	raw, err := previous.Encode()
	if err != nil {
		t.Fatal(err)
	}
	path := releaseProgressFileTestPath(t)
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}

	// The restarted process at 21:50:39Z, as newReleaseProgress makes it. Its
	// first publication retains the previous file.
	clock.set(time.Date(2026, 12, 11, 21, 50, 39, 0, time.UTC))
	progress := &releaseProgress{now: clock.now, value: releaseProgressStarting(previous.Source, strings.Repeat("5", 32), clock.now().Format(time.RFC3339Nano))}
	publisher := newReleaseProgressPublisherTest(t, progress, path, nil)
	publisher.attempted(t)
	started := releaseProgressFileTestRead(t, path)
	if started.Startup == nil || started.Startup.Phase != "starting" || started.Startup.Stage != 0 || started.Startup.Stages != uint64(len(releaseStartupStages)) {
		t.Fatalf("the restarted process did not publish that it is starting: %+v", started.Startup)
	}
	if started.Weights == nil || started.Weights.Current || started.Weights.AgeBlocks != 7 || started.Weights.LastSuccessAt != previous.Weights.LastSuccessAt {
		t.Fatalf("the previous process's weight age was not kept as not current: %+v", started.Weights)
	}

	// 22:20Z, in the history replay: one weights read at finalized block
	// 9701945, where the hotkey's last write is still 9701749.
	clock.set(time.Date(2026, 12, 11, 22, 20, 0, 0, time.UTC))
	progress.observeStartupStage("disk and intent history")
	reads := 0
	runReleaseWeightsObserver(t.Context(), progress, func(ctx context.Context) (releaseWeightsReading, error) {
		reads++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("a weights read ran without its own deadline")
		}
		return releaseWeightsReading{uid: 1, block: 9701945, lastUpdate: 9701749}, nil
	}, releaseWeightsTestOnce)
	clock.set(clock.now().Add(time.Second))
	publisher.resume <- struct{}{}
	publisher.attempted(t)
	value := releaseProgressFileTestRead(t, path)
	if reads != 1 || value.Startup == nil || value.Startup.Phase != "starting" || value.Startup.Stage != 6 || value.Startup.Stages != 7 {
		t.Fatalf("the replay stage was not published: reads=%d startup=%+v", reads, value.Startup)
	}
	if weights := value.Weights; weights == nil || !weights.Current || weights.Uid != 1 || weights.Block != 9701945 || weights.LastUpdate != 9701749 || weights.AgeBlocks != 196 {
		t.Fatalf("the hotkey's weight age during the startup was not published: %+v", weights)
	}
	// The startup state itself is unchanged: retained, not current.
	if value.Native == nil || value.Native.Current || value.Native.Block != 9701756 ||
		value.Steering == nil || value.Steering.Current || value.Steering.Outcome != "starting" || value.Steering.LastSuccessAt != previous.Steering.LastSuccessAt {
		t.Fatalf("the weights read changed the retained startup evidence: native=%+v steering=%+v", value.Native, value.Steering)
	}
}

// The real constructor's first snapshot, before any stage or chain read,
// already says the process is starting.
func TestReleaseProgressProcessStartReportsStarting(t *testing.T) {
	cfg := validReleaseConfig(t)
	progress, err := newReleaseProgress(t.Context(), &cfg, releaseProgressFileTestPath(t))
	if err != nil || progress == nil {
		t.Fatal("the progress owner was not created", err)
	}
	defer progress.close()
	value := releaseProgressTestSnapshot(t, progress)
	if value.Startup == nil || value.Startup.Phase != "starting" || value.Startup.Stage != 0 || value.Startup.Stages != uint64(len(releaseStartupStages)) || value.Startup.ObservedAt != value.StartedAt {
		t.Fatalf("process start did not report starting: %+v", value.Startup)
	}
	if value.Weights != nil {
		t.Fatalf("process start invented a weight age: %+v", value.Weights)
	}
}

// Each named stage reports its index; steering reports every stage passed and
// never returns to starting. A restart starts again, whatever the previous
// file said, and an unknown name changes nothing.
func TestReleaseProgressStartupStagesAdvanceOnlyForward(t *testing.T) {
	progress, clock := newReleaseProgressTest(t)
	progress.value = releaseProgressStarting(progress.value.Source, progress.value.InstanceId, clock.now().Format(time.RFC3339Nano))
	for index, stage := range releaseStartupStages {
		clock.set(clock.now().Add(time.Minute))
		progress.observeStartupStage(stage)
		value := releaseProgressTestSnapshot(t, progress)
		if value.Startup.Phase != "starting" || value.Startup.Stage != uint64(index+1) || value.Startup.ObservedAt != clock.now().Format(time.RFC3339Nano) {
			t.Fatalf("stage %q reported %+v", stage, value.Startup)
		}
	}
	progress.observeStartupStage("not a stage")
	if value := releaseProgressTestSnapshot(t, progress); value.Startup.Stage != uint64(len(releaseStartupStages)) {
		t.Fatalf("an unknown stage moved the startup: %+v", value.Startup)
	}
	progress.observeStartupComplete()
	progress.observeStartupStage("EVM identity")
	steering := releaseProgressTestSnapshot(t, progress)
	if steering.Startup.Phase != "steering" || steering.Startup.Stage != steering.Startup.Stages {
		t.Fatalf("steering returned to a startup stage: %+v", steering.Startup)
	}
	restarted, _ := newReleaseProgressTest(t)
	restarted.value = releaseProgressStarting(progress.value.Source, strings.Repeat("6", 32), clock.now().Format(time.RFC3339Nano))
	restarted.retain(steering)
	if value := releaseProgressTestSnapshot(t, restarted); value.Startup.Phase != "starting" || value.Startup.Stage != 0 {
		t.Fatalf("a restart retained the previous process's phase: %+v", value.Startup)
	}
	var absent *releaseProgress
	absent.observeStartupStage("EVM identity")
	absent.observeStartupComplete()
	absent.observeWeights(releaseWeightsReading{uid: 1, block: 2, lastUpdate: 1}, nil)
}

// A head that did not advance, a failed read and an impossible write each keep
// the last good age as not current, so a frozen node cannot report a young
// age; the next advanced read is current again.
func TestReleaseWeightsObserverKeepsOnlyAdvancingReadsCurrent(t *testing.T) {
	progress, clock := newReleaseProgressTest(t)
	type step struct {
		reading releaseWeightsReading
		err     error
		current bool
		age     uint64
	}
	unavailable := errors.New("synthetic unavailable native read")
	steps := []step{
		{reading: releaseWeightsReading{uid: 1, block: 100, lastUpdate: 90}, current: true, age: 10},
		{reading: releaseWeightsReading{uid: 1, block: 100, lastUpdate: 90}, age: 10},
		{err: unavailable, age: 10},
		{reading: releaseWeightsReading{uid: 1, block: 101, lastUpdate: 102}, age: 10},
		{reading: releaseWeightsReading{uid: 1, block: 99, lastUpdate: 90}, age: 10},
		{reading: releaseWeightsReading{uid: 1, block: 105, lastUpdate: 101}, current: true, age: 4},
	}
	index, lastSuccess := 0, ""
	read := func(context.Context) (releaseWeightsReading, error) {
		return steps[index].reading, steps[index].err
	}
	wait := func(_ context.Context, duration time.Duration) bool {
		if duration != releaseWeightsInterval {
			t.Fatalf("reads are %v apart, want %v", duration, releaseWeightsInterval)
		}
		value := releaseProgressTestSnapshot(t, progress)
		expected := steps[index]
		if expected.current {
			lastSuccess = clock.now().Format(time.RFC3339Nano)
		}
		if weights := value.Weights; weights == nil || weights.Current != expected.current || weights.AgeBlocks != expected.age ||
			weights.LastSuccessAt != lastSuccess || weights.ObservedAt != clock.now().Format(time.RFC3339Nano) {
			t.Fatalf("read %d published %+v, want current=%v age=%d", index, weights, expected.current, expected.age)
		}
		clock.set(clock.now().Add(releaseWeightsInterval))
		index++
		return index < len(steps)
	}
	runReleaseWeightsObserver(t.Context(), progress, read, wait)
	if index != len(steps) {
		t.Fatalf("the observer stopped after %d reads", index)
	}
}

// Stopping joins a read in flight, and a read canceled by the stop publishes
// nothing. A run without a progress file starts no reader.
func TestReleaseWeightsObserverStopJoinsWithoutPublishing(t *testing.T) {
	progress, _ := newReleaseProgressTest(t)
	entered := make(chan struct{})
	stop := startReleaseWeightsObserver(t.Context(), progress, func(ctx context.Context) (releaseWeightsReading, error) {
		close(entered)
		<-ctx.Done()
		return releaseWeightsReading{uid: 1, block: 2, lastUpdate: 1}, nil
	})
	<-entered
	stop()
	if value := releaseProgressTestSnapshot(t, progress); value.Weights != nil {
		t.Fatalf("a canceled read was published: %+v", value.Weights)
	}
	startReleaseWeightsObserver(t.Context(), nil, func(context.Context) (releaseWeightsReading, error) {
		t.Fatal("a run without a progress file read the chain")
		return releaseWeightsReading{}, nil
	})()
}

// Steady state is unchanged: the same native, intent, settlement and steering
// observations publish the same evidence, field for field, whether or not
// startup stages and weight reads are interleaved with them.
func TestReleaseProgressSteadyStateUnchangedByStartupAndWeights(t *testing.T) {
	run := func(extra bool) []byte {
		t.Helper()
		progress, clock := newReleaseProgressTest(t)
		created := clock.now().Format(time.RFC3339Nano)
		progress.value = releaseProgressStarting(progress.value.Source, progress.value.InstanceId, created)
		for step := range 4 {
			clock.set(clock.now().Add(time.Minute))
			if extra {
				progress.observeStartupStage(releaseStartupStages[step])
				progress.observeWeights(releaseWeightsReading{uid: 1, block: 100 + uint64(step), lastUpdate: 90}, nil)
			}
			progress.observeNative(&crv4.EpochScheduleState{CurrentBlock: 100 + uint64(step), SubnetEpochIndex: 7, LastEpochBlock: 90, Tempo: 360, BlocksSinceLastStep: 10 + uint64(step)}, nil)
			progress.observeIntent(progress.nextSequence(), &protocol.ValidatorIntentProgress{ConfigHash: progress.value.Source.ConfigHash,
				VectorHash: "0x" + strings.Repeat("4", 64), NativeEpoch: 7, Status: "pending", CreatedAt: created, ProgressAt: created}, nil)
			progress.observeSettlement(progress.nextSequence(), &protocol.ValidatorSettlementObservation{CursorKnown: true, Epoch: 9, TargetEpoch: 9}, nil)
			progress.observeSteering(7, true, []string{"working", "epoch_wait", "reveal_wait", "complete"}[step], true)
			if extra && step == 3 {
				progress.observeStartupComplete()
			}
			if extra && step == 2 {
				progress.observeWeights(releaseWeightsReading{}, errors.New("synthetic unavailable native read"))
			}
		}
		value := releaseProgressTestSnapshot(t, progress)
		if value.Startup == nil || (value.Startup.Phase == "steering") != extra || (value.Weights != nil) != extra {
			t.Fatalf("interleaved=%v published startup %+v and weights %+v", extra, value.Startup, value.Weights)
		}
		value.Startup, value.Weights = nil, nil
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if plain, interleaved := run(false), run(true); string(plain) != string(interleaved) {
		t.Fatalf("startup and weights evidence changed steady-state evidence:\n%s\n%s", plain, interleaved)
	}
}

// The production reader, against the strict fake native node of the steering
// tests: it authenticates the finalized head, then reads the hotkey's own UID
// and that UID's LastUpdate there. A later head reads the same write older.
func TestReleaseNativeWeightsReaderReadsHotkeyWriteAtFinalizedHead(t *testing.T) {
	fixture, native, _ := newProductionNonceWaitFixture(t, 0)
	native.lastUpdateAt = func(number uint64) uint64 { return map[bool]uint64{true: 101, false: 90}[number > 100] }
	read := releaseNativeWeightsReader(fixture.steerer.cfg, *fixture.steerer.native, fixture.steerer.hotkey.PublicKey())
	for _, head := range []uint64{102, 110} {
		fixture.production.head = head
		reading, err := read(t.Context())
		if want := (releaseWeightsReading{uid: fixture.intent.SelfUID, block: head, lastUpdate: 101}); err != nil || reading != want {
			t.Fatalf("head %d read %+v, want %+v: %v", head, reading, want, err)
		}
	}
}

// The public root with a progress file starts the weights reader at its native
// identity stage. Against the startup fixture's strict native node, before
// any steering owner exists, it reads the hotkey's LastUpdate at the finalized
// head, with no latest-metadata read and no native write.
func TestProductionStartupRunReleaseReadsWeightsAge(t *testing.T) {
	fixture := newProductionStartupTestFixture(t)
	fixture.selectEmptyDeployment(t)
	head := fixture.continuation.production.head
	read := make(chan uint64, 1)
	var once sync.Once
	fixture.native.lastUpdateAt = func(number uint64) uint64 {
		once.Do(func() { read <- number })
		return 90
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- RunReleaseWithProgress(fixture.storageContext(ctx), fixture.configPath, releaseProgressFileTestPath(t))
	}()
	select {
	case number := <-read:
		if number != head {
			t.Fatalf("the weights read selected block %d, want the finalized head %d", number, head)
		}
	case err := <-done:
		t.Fatalf("RunRelease returned before its weights read: %v", err)
	case <-t.Context().Done():
		t.Fatal("RunRelease never read the hotkey's weights")
	}
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("the weights reader changed the public root's result: %v", err)
	}
	fixture.stateLock.Lock()
	latestReads, writeRequests := fixture.latestReads, fixture.writeRequests
	fixture.stateLock.Unlock()
	if latestReads != 0 || writeRequests != 0 || len(fixture.native.broadcasts) != 0 {
		t.Fatal("the weights reader queried latest metadata or sent a native request")
	}
}
