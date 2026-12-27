//go:build linux || darwin

// A restarted validator replays and verifies history for up to an hour before
// its steering loop runs, and until 12-11 its progress file said nothing new
// in that time: every domain stayed retained and not current, and nothing read
// the hotkey's weights while the weight fallback's timer was stopped for the
// deploy. The file now says which startup stage the process is in and, from
// the native identity stage on, how old the hotkey's own on-chain weights are,
// read every minute at a finalized block, through the startup and afterward.
// The reader is telemetry only: it signs nothing, holds no protocol owner, and
// a failed read never stops the validator.
package validator

import (
	"context"
	"errors"
	"time"

	"github.com/urfoundation/sn/v2026/crv4"
)

// In order; a stage's 1-based index is the progress file's startup stage. A
// non-production run skips activation history and native retained owner.
var releaseStartupStages = [...]string{"EVM identity", "native identity", "activation history", "server-key history", "API sign-in", "disk and intent history", "native retained owner"}

const (
	// Finney finalizes about five blocks a minute.
	releaseWeightsInterval    = time.Minute
	releaseWeightsReadTimeout = time.Minute
)

// A finalized head that did not move between two reads a minute apart is a
// stalled node or a finality stall: the age it shows is frozen, not current.
var errReleaseWeightsHeadStalled = errors.New("finalized head did not advance since the last weights read")

// One read of the hotkey's weight write at one finalized block.
type releaseWeightsReading struct {
	uid        uint16
	block      uint64
	lastUpdate uint64
}

// Reads the hotkey's weight write at the current finalized head.
type releaseWeightsReader func(context.Context) (releaseWeightsReading, error)

// Starts the joined reader; stop cancels and joins it. A run without a
// progress file reads nothing.
func startReleaseWeightsObserver(ctx context.Context, progress *releaseProgress, read releaseWeightsReader) (stop func()) {
	if progress == nil || read == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runReleaseWeightsObserver(ctx, progress, read, waitReleaseWeights)
	}()
	return func() {
		cancel()
		<-done
	}
}

// Real time between reads; false once ctx ends.
func waitReleaseWeights(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// One read, then one wait, until ctx ends. Each read has its own deadline, and
// a canceled run publishes nothing more.
func runReleaseWeightsObserver(ctx context.Context, progress *releaseProgress, read releaseWeightsReader, wait func(context.Context, time.Duration) bool) {
	var last uint64
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, releaseWeightsReadTimeout)
		reading, err := read(attempt)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err == nil && reading.block <= last {
			err = errReleaseWeightsHeadStalled
		}
		// Only a published current read moves the head the next must pass.
		if progress.observeWeights(reading, err) {
			last = reading.block
		}
		if !wait(ctx, releaseWeightsInterval) {
			return
		}
	}
}

// The production reader owns native, a private copy of the connection's view
// taken before any other worker shares it. Each read authenticates the
// finalized head's runtime as a steering snapshot does, reads the hotkey's UID
// and its LastUpdate there, and rechecks the block as canonical.
func releaseNativeWeightsReader(cfg *ReleaseConfig, native crv4.Chain, hotkey [32]byte) releaseWeightsReader {
	return func(ctx context.Context) (releaseWeightsReading, error) {
		hash, err := authenticatePinnedNativeRuntimeContext(ctx, &native, cfg)
		if err != nil {
			return releaseWeightsReading{}, err
		}
		number, _, err := native.CanonicalHeaderAtContext(ctx, hash)
		if err != nil {
			return releaseWeightsReading{}, err
		}
		uid, err := readReleaseHotkeyUIDV2(ctx, cfg, &native, hotkey, hash, number)
		if err != nil {
			return releaseWeightsReading{}, err
		}
		written, err := native.LastUpdateAtContext(ctx, cfg.Netuid, uid, hash)
		if err != nil {
			return releaseWeightsReading{}, err
		}
		if err := native.CheckCanonicalBlockAtContext(ctx, hash, number); err != nil {
			return releaseWeightsReading{}, err
		}
		return releaseWeightsReading{uid: uid, block: number, lastUpdate: written}, nil
	}
}
