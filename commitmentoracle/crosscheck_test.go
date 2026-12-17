package commitmentoracle

// The --substrate endpoints in order of preference (owner, 2026-12-11: "snow in
// our production as first choice, and public as fallback generally"): the
// first is the source of truth, a later one serves reads while the ones before
// it fail, and every other one is a cross-check that is skipped when it does
// not hold the finalized head and blocks the mirror when it disagrees.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The endpoints, in the configured order.
func setNatives(oracle *oracle, natives ...nativeReader) {
	oracle.connections.natives = natives
}

// The public archive as the oracle found it on 2026-12-11: its chain ended 480
// blocks before the commitment block, about 2,069 behind the finalized head,
// so it held neither and answered UnknownBlock.
func laggingArchive() *fakeNative {
	native := newFakeNative(nativeHead{number: goldenBlock - 480, hash: [32]byte{0xa1}})
	native.unknownBlocks = true
	return native
}

// Root cause of 2026-12-11: from 11:07Z every cycle logged "not mirroring
// hotkey 0x761a2d3c… block 9698586: substrate endpoint 2:
// wss://archive.chain.opentensor.ai:443 state_getStorage: Client error:
// UnknownBlock", because every later endpoint had to hold the first one's
// finalized head. The first endpoint holds it, so the mirror goes ahead.
func TestCycleMirrorsPastLaggingCrossCheck(t *testing.T) {
	pastCommitmentBlock := newFakeNative(nativeHead{number: goldenFinalized - 2069, hash: [32]byte{0xa2}})
	pastCommitmentBlock.block(goldenBlock, mustHash(t, goldenBlockHashHex))
	pastCommitmentBlock.unknownBlocks = true
	discarded := goldenNative(t)
	discarded.stateErr = nativeCallErr("wss://lite.example", "state_getStorage", errors.New("Client error: UnknownBlock: State already discarded for 0x00"))
	down := goldenNative(t)
	down.downErr = errors.New("dial wss://archive.example failed")
	hung := goldenNative(t)
	hung.hang = true
	cases := []struct {
		name    string
		lagging *fakeNative
	}{
		{name: "behind the commitment block, as on 2026-12-11", lagging: laggingArchive()},
		{name: "past the commitment block, behind the head", lagging: pastCommitmentBlock},
		{name: "holds the head without its state", lagging: discarded},
		{name: "does not answer", lagging: down},
		{name: "hangs", lagging: hung},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			harness := newGoldenHarness(t, testSettings(t.TempDir()), true)
			setNatives(harness.oracle, harness.native, c.lagging)
			harness.oracle.readTimeout = time.Millisecond
			if err := harness.oracle.cycle(context.Background()); err != nil {
				t.Fatal(err)
			}
			metrics := harness.oracle.metrics
			if metrics.pending != 1 || metrics.inconsistent != 0 || !harness.log.contains("would send mirrorCommitment(hotkey=0x"+goldenHotkeyHex) {
				t.Fatalf("pending %d inconsistent %d, want the mirror sent past the lagging endpoint; log %v", metrics.pending, metrics.inconsistent, harness.log.lines)
			}
			if metrics.crossChecksSkipped != 1 || metrics.sourceEndpoint != 1 || metrics.substrateEndpoints != 2 || !harness.log.contains("substrate endpoint 2 is skipped as a cross-check") || !harness.log.contains("rests on substrate endpoint 1 alone") {
				t.Fatalf("skipped %d source %d log %v", metrics.crossChecksSkipped, metrics.sourceEndpoint, harness.log.lines)
			}
		})
	}
}

// With the lagging archive between them, an endpoint that holds the head
// still cross-checks the mirror.
func TestCycleCrossChecksPastLaggingEndpoint(t *testing.T) {
	harness := newGoldenHarness(t, testSettings(t.TempDir()), true)
	setNatives(harness.oracle, harness.native, laggingArchive(), goldenNative(t))
	if err := harness.oracle.cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	metrics := harness.oracle.metrics
	if metrics.pending != 1 || metrics.crossChecksSkipped != 1 || harness.log.contains("alone") {
		t.Fatalf("pending %d skipped %d log %v", metrics.pending, metrics.crossChecksSkipped, harness.log.lines)
	}
}

// A skip is logged when it starts and when it ends, not every cycle.
func TestCrossCheckSkipIsLoggedOnChange(t *testing.T) {
	harness := newGoldenHarness(t, testSettings(t.TempDir()), true)
	lagging := laggingArchive()
	setNatives(harness.oracle, harness.native, lagging)
	for range 2 {
		if err := harness.oracle.cycle(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if count := countLines(harness.log, "is skipped as a cross-check"); count != 1 {
		t.Fatalf("logged the skip %d times", count)
	}
	// It catches up.
	caughtUp := goldenNative(t)
	setNatives(harness.oracle, harness.native, caughtUp)
	if err := harness.oracle.cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if harness.oracle.metrics.crossChecksSkipped != 0 || !harness.log.contains("substrate endpoint 2 cross-checks again") {
		t.Fatalf("skipped %d log %v", harness.oracle.metrics.crossChecksSkipped, harness.log.lines)
	}
}

// An endpoint that holds the finalized head and reports anything else stops
// the mirror, whatever endpoint before it was skipped.
func TestCycleCrossCheckDisagreementBlocks(t *testing.T) {
	otherBytes := goldenNative(t)
	otherBytes.put(goldenHeadHash(), mustHash(t, goldenHotkeyHex), mustHex(t, legacyGoldenRegistrationHex), mustHex(t, goldenLastHex))
	absent := goldenNative(t)
	absent.registrations[goldenHeadHash()] = nil
	otherHash := goldenNative(t)
	otherHash.block(goldenBlock, [32]byte{0x01})
	otherHead := newFakeNative(nativeHead{number: goldenFinalized, hash: [32]byte{0x02}})
	cases := []struct {
		name    string
		natives func(harness *testHarness) []nativeReader
		log     string
	}{
		{name: "other commitment bytes", natives: func(harness *testHarness) []nativeReader { return []nativeReader{harness.native, otherBytes} }, log: "substrate endpoint 2 disagrees on the commitment at the finalized head"},
		{name: "no commitment", natives: func(harness *testHarness) []nativeReader { return []nativeReader{harness.native, absent} }, log: "substrate endpoint 2 disagrees on the commitment at the finalized head"},
		{name: "another hash at the commitment block", natives: func(harness *testHarness) []nativeReader { return []nativeReader{harness.native, otherHash} }, log: "substrate endpoint 2 disagrees on the hash of block 9259873"},
		{name: "another block at the head's height", natives: func(harness *testHarness) []nativeReader { return []nativeReader{harness.native, otherHead} }, log: "substrate endpoint 2 holds block 0x02"},
		{name: "after a lagging endpoint", natives: func(harness *testHarness) []nativeReader {
			return []nativeReader{harness.native, laggingArchive(), otherHash}
		}, log: "substrate endpoint 3 disagrees on the hash of block 9259873"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			harness := newGoldenHarness(t, testSettings(t.TempDir()), true)
			setNatives(harness.oracle, c.natives(harness)...)
			if err := harness.oracle.cycle(context.Background()); err != nil {
				t.Fatal(err)
			}
			metrics := harness.oracle.metrics
			if metrics.pending != 0 || metrics.inconsistent != 1 || !harness.log.contains(c.log) || harness.log.contains("would send") {
				t.Fatalf("pending %d inconsistent %d log %v", metrics.pending, metrics.inconsistent, harness.log.lines)
			}
		})
	}
}

// While the first endpoint fails, the next one serves the reads, and the first
// is read again once it answers.
func TestCycleReadsLaterEndpointWhileFirstFails(t *testing.T) {
	cases := []struct {
		name  string
		fail  func(first *fakeNative)
		error string
	}{
		{name: "does not answer", fail: func(first *fakeNative) { first.downErr = errors.New("dial ws://snow.example failed") }, error: "dial ws://snow.example failed"},
		{name: "hangs", fail: func(first *fakeNative) { first.hang = true }, error: "context deadline exceeded"},
		{name: "cannot list", fail: func(first *fakeNative) {
			first.stateErr = errors.New("ws://snow.example state_getKeysPaged: i/o timeout")
		}, error: "i/o timeout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			harness := newGoldenHarness(t, testSettings(t.TempDir()), true)
			first := goldenNative(t)
			c.fail(first)
			setNatives(harness.oracle, first, harness.native)
			harness.oracle.readTimeout = time.Millisecond
			if err := harness.oracle.cycle(context.Background()); err != nil {
				t.Fatal(err)
			}
			metrics := harness.oracle.metrics
			if metrics.pending != 1 || metrics.sourceEndpoint != 2 || metrics.crossChecksSkipped != 1 || !harness.log.contains("reading substrate endpoint 2: substrate endpoint 1: ") || !harness.log.contains(c.error) {
				t.Fatalf("pending %d source %d skipped %d log %v", metrics.pending, metrics.sourceEndpoint, metrics.crossChecksSkipped, harness.log.lines)
			}
			first.downErr, first.stateErr, first.hang = nil, nil, false
			if err := harness.oracle.cycle(context.Background()); err != nil {
				t.Fatal(err)
			}
			if harness.oracle.metrics.sourceEndpoint != 1 || harness.oracle.metrics.crossChecksSkipped != 0 || !harness.log.contains("reading substrate endpoint 1 again") {
				t.Fatalf("source %d skipped %d log %v", harness.oracle.metrics.sourceEndpoint, harness.oracle.metrics.crossChecksSkipped, harness.log.lines)
			}
		})
	}
}

// With no endpoint answering, the cycle fails: last_cycle_ok drops and the
// no-success alerts run.
func TestCycleFailsWhenNoEndpointAnswers(t *testing.T) {
	harness := newGoldenHarness(t, testSettings(t.TempDir()), true)
	harness.native.downErr = errors.New("dial ws://snow.example failed")
	archive := laggingArchive()
	archive.downErr = errors.New("dial wss://archive.example failed")
	setNatives(harness.oracle, harness.native, archive)
	err := harness.oracle.cycle(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no substrate endpoint answered") || !strings.Contains(err.Error(), "substrate endpoint 2: dial wss://archive.example failed") {
		t.Fatalf("cycle error %v", err)
	}
}

func TestNativeCallErrMarksBlocksNotHeld(t *testing.T) {
	cases := []struct {
		message string
		notHeld bool
	}{
		{message: "Client error: UnknownBlock: Header was not found in the database: 0xae797aadfb30ba71143b81046bd8fecf11f57b7ca5b6017d1b07128877e64d37", notHeld: true},
		{message: "Client error: UnknownBlock: State already discarded for 0xae797aadfb30ba71143b81046bd8fecf11f57b7ca5b6017d1b07128877e64d37", notHeld: true},
		{message: "dial tcp 172.28.208.185:9944: connect: connection refused"},
		{message: "429 Too Many Requests"},
	}
	for _, c := range cases {
		err := nativeCallErr("wss://archive.example:443", "state_getStorage", errors.New(c.message))
		if errors.Is(err, errBlockNotHeld) != c.notHeld || !strings.Contains(err.Error(), "wss://archive.example:443 state_getStorage: ") || !strings.Contains(err.Error(), c.message) {
			t.Errorf("%q: %v", c.message, err)
		}
	}
}

// An endpoint down when the oracle starts is dialed again on the next read,
// and a failed read other than a block it does not hold redials it.
func TestLazyNativeDialsAgainAfterFailure(t *testing.T) {
	native := goldenNative(t)
	dials := 0
	lazy := &lazyNative{dial: func(ctx context.Context) (nativeReader, error) {
		dials += 1
		if dials == 1 {
			return nil, errors.New("dial ws://snow.example failed")
		}
		return native, nil
	}}
	ctx := context.Background()
	if _, err := lazy.finalizedHead(ctx); err == nil {
		t.Fatal("read through a failed dial")
	}
	if head, err := lazy.finalizedHead(ctx); err != nil || head.number != goldenFinalized || dials != 2 {
		t.Fatalf("head %d err %v dials %d", head.number, err, dials)
	}
	if _, err := lazy.blockHash(ctx, goldenFinalized+1); !errors.Is(err, errBlockNotHeld) {
		t.Fatalf("block past the chain: %v", err)
	}
	if _, err := lazy.finalizedHead(ctx); err != nil || dials != 2 {
		t.Fatalf("redialed after a block it does not hold: err %v dials %d", err, dials)
	}
	native.downErr = errors.New("websocket: close 1006")
	if _, err := lazy.finalizedHead(ctx); err == nil {
		t.Fatal("read through a closed connection")
	}
	native.downErr = nil
	if _, err := lazy.finalizedHead(ctx); err != nil || dials != 3 {
		t.Fatalf("did not redial after a failed read: err %v dials %d", err, dials)
	}
}

func countLines(log *testLog, text string) int {
	count := 0
	for _, line := range log.lines {
		if strings.Contains(line, text) {
			count += 1
		}
	}
	return count
}
