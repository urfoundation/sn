// Production waits identify the read phase that owns an uncertain observation.
// They never grant signing, skip retained work, or hide a second hard cause.
package validator

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"time"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/internal/errorwalk"
)

const (
	productionSteeringReadAttemptTimeout = 180 * time.Second
	// The intent read re-verifies the settlement epoch's cumulative attempt
	// cuts, which grow until the epoch ends, and a retry starts that replay
	// over. Its first attempt owns all but the last seconds of the read
	// budget, which still bounds the whole read.
	productionSteeringIntentReadAttemptTimeout = 290 * time.Second
	productionSteeringReadTimeout              = 300 * time.Second
)

// This private closed phase is assigned at the actual read boundary, never
// inferred from error text, current artifact fields or monitor health.
type productionSteeringReadPhase uint8

const (
	productionReadIntent productionSteeringReadPhase = iota + 1
	productionReadReceipt
	productionReadPreparation
	productionReadApplication
)

// Only the intent phase gets the long attempt. The other phases keep the
// shorter one, which leaves a stalled read time to retry within its budget.
func productionSteeringReadAttemptBudget(phase productionSteeringReadPhase) time.Duration {
	if phase == productionReadIntent {
		return productionSteeringIntentReadAttemptTimeout
	}
	return productionSteeringReadAttemptTimeout
}

// Pure unavailable/transport outcomes retain their original cause. Local file
// and lifecycle errors stay hard even when joined to a missing RPC response.
func retryableProductionSteeringRead(err error) bool {
	return retryableProductionSteeringReadWalk(err, false, errorwalk.New[bool, bool]())
}

// Native markers retain their complete private verdict. Every other wrapper
// and joined reader is read whole, however deep; a cycle, a nil branch or a
// timeout wrapper cannot hide a hard cause, and a leaf authorizes retry only
// after every sibling does.
func retryableProductionSteeringReadWalk(err error, transportOrigin bool, walk *errorwalk.Walk[bool, bool]) (retryable bool) {
	err = releaseObservedValue(err)
	if errorwalk.Nil(err) {
		return false
	}
	entered, known, step := walk.Enter(err, transportOrigin)
	switch step {
	case errorwalk.Known:
		return known
	case errorwalk.Cyclic:
		return false
	}
	defer func() { walk.Leave(entered, retryable) }()
	// Startup stages classify raw originals, which can still hold net's own
	// dial or lookup timeout; judge it as the context error it stands for.
	if standard, ok := crv4.StandardContextError(err); ok {
		err = standard
	}
	if crv4.IsSubstrateReadTransportCause(err) {
		return crv4.RetryableSubstrateReadTransportError(err)
	}
	if _, ok := err.(*crv4.ReceiptEvidenceUnavailableError); ok {
		return true
	}
	switch cause := err.(type) {
	case *os.PathError, *os.LinkError, *TrailFatalError, *releaseObservedHard, *releaseObservedRefusal:
		return false
	case *releaseObservedNativeRead:
		return cause.retryable
	case *releaseObservedNetworkRead:
		return cause.retryable
	case *url.Error:
		return retryableProductionSteeringReadWalk(cause.Err, true, walk)
	case *net.OpError:
		return retryableProductionSteeringReadWalk(cause.Err, true, walk)
	case *net.DNSError:
		if cause.IsNotFound {
			return false
		}
		if cause.UnwrapErr != nil {
			return retryableProductionSteeringReadWalk(cause.UnwrapErr, true, walk)
		}
		return cause.IsTimeout || cause.IsTemporary
	case *attemptStreamHttpReadError:
		if cause.interrupted {
			return true
		}
		return retryableProductionSteeringReadWalk(cause.cause, true, walk)
	case *chainRpcMissingResponseError:
		return retryableProductionSteeringReadWalk(cause.cause, true, walk)
	case *attemptStreamHTTPIncompleteError:
		return retryableProductionSteeringReadWalk(cause.cause, true, walk)
	case syscall.Errno:
		// Standard errno implements Is; its concrete transport taxonomy is
		// established before the foreign matcher guard below.
		return RetryableEvidenceTransportError(cause)
	case interface{ Is(error) bool }, interface{ As(any) bool }:
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 || len(causes) > errorwalk.MaximumJoinWidth {
			return false
		}
		for _, cause := range causes {
			if !retryableProductionSteeringReadWalk(cause, transportOrigin, walk) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return retryableProductionSteeringReadWalk(wrapped.Unwrap(), transportOrigin, walk)
	}
	// Only a leaf reaches generic evidence classification. No presence search
	// can return an incomplete negative and expose a rejected native subtree.
	retryable, transient := classifyReleaseRetryLeaf(err, false, false, transportOrigin)
	return retryable && transient
}

// A read whose every failure was a deadline. Replaying retained history joins
// one timeout per object read, so a slow backend leaves a large graph of
// deadlines. This keeps the deadline verdict and a sample in one node, never a
// hard, refused, native or unknown leaf.
type productionSteeringReadDeadline struct {
	leaves int
	sample string
}

func (self *productionSteeringReadDeadline) Error() string {
	if self.sample == "" {
		return fmt.Sprintf("production steering read ran out of time (%d deadline leaves)", self.leaves)
	}
	return fmt.Sprintf("production steering read ran out of time (%d deadline leaves; first: %s)", self.leaves, self.sample)
}

// The collapsed graph's only verdict.
func (*productionSteeringReadDeadline) Unwrap() error { return context.DeadlineExceeded }

// A graph deeper than this, or with more nodes, is large; only a large graph
// of deadlines is collapsed. Size never decides a verdict: a large graph with
// any other leaf is kept whole and classified like any other. A single join
// wider than the ordinary 128 children stays malformed.
const (
	productionSteeringDeadlineLargeDepth = 32
	productionSteeringDeadlineLargeNodes = 512
	productionSteeringDeadlineWidth      = errorwalk.MaximumJoinWidth
	productionSteeringDeadlineSample     = 256
)

// Taken by the same single capture that freezes a production read's original
// (observeProductionSteeringRead); the original is never opened twice.
type productionSteeringDeadlineCensus struct {
	nodes         int
	deadlines     int
	cancellations int
	// The graph is large (productionSteeringDeadlineLargeDepth or Nodes).
	exceeded bool
	// Any leaf or marker that is not a deadline, timeout or cancellation.
	other  bool
	sample string
}

func (self *productionSteeringDeadlineCensus) noteURL(cause *url.Error) {
	if self.sample != "" || cause == nil {
		return
	}
	self.sample = cause.Op
	if parsed, err := url.Parse(cause.URL); err == nil {
		self.sample += " " + parsed.Redacted()
	}
	if len(self.sample) > productionSteeringDeadlineSample {
		self.sample = self.sample[:productionSteeringDeadlineSample]
	}
}

// An already observed subgraph is frozen, so reading its values cannot reach
// its mutable original.
func (self *productionSteeringDeadlineCensus) addFrozen(value error) {
	walk := productionSteeringDeadlineWalk{expired: true, walk: errorwalk.New[struct{}, bool]()}
	if !walk.visit(value) {
		self.other = true
		return
	}
	self.deadlines += walk.deadlines
	self.cancellations += walk.cancellations
	if self.sample == "" {
		self.sample = walk.sample
	}
}

// Only a large graph collapses, and only when every leaf was a deadline or
// timeout. A cancellation counts only when the bounded operation itself
// expired, because that expiry canceled its sibling reads.
func (self *productionSteeringDeadlineCensus) collapses(expired bool) bool {
	return self.exceeded && !self.other && self.deadlines > 0 && (self.cancellations == 0 || expired)
}

// Walks an already observed (frozen) graph; it never meets a raw original.
// Each deadline or cancellation leaf counts every time it is met; any other
// node is read once.
type productionSteeringDeadlineWalk struct {
	expired       bool
	deadlines     int
	cancellations int
	sample        string
	walk          *errorwalk.Walk[struct{}, bool]
}

func (self *productionSteeringDeadlineWalk) visit(err error) (deadline bool) {
	err = releaseObservedValue(err)
	if errorwalk.Nil(err) {
		return false
	}
	if standard, ok := crv4.StandardContextError(err); ok {
		err = standard
	}
	switch err {
	case context.DeadlineExceeded, os.ErrDeadlineExceeded:
		self.deadlines++
		return true
	case context.Canceled:
		self.cancellations++
		return self.expired
	}
	entered, known, step := self.walk.Enter(err, struct{}{})
	switch step {
	case errorwalk.Known:
		return known
	case errorwalk.Cyclic:
		return false
	}
	defer func() { self.walk.Leave(entered, deadline) }()
	switch cause := err.(type) {
	case *os.PathError, *os.LinkError, *TrailFatalError, *releaseObservedHard, *releaseObservedRefusal, *releaseObservedNativeRead:
		return false
	case *releaseObservedNetworkRead:
		network, ok := cause.original.(net.Error)
		if !ok || !network.Timeout() {
			return false
		}
		self.deadlines++
		return true
	case *productionSteeringReadDeadline:
		self.deadlines += cause.leaves
		return cause.leaves > 0
	case *url.Error:
		if self.sample == "" {
			census := productionSteeringDeadlineCensus{}
			census.noteURL(cause)
			self.sample = census.sample
		}
		return self.visit(cause.Err)
	case *net.OpError:
		return self.visit(cause.Err)
	case *attemptStreamHttpReadError:
		return self.visit(cause.cause)
	case *attemptStreamHTTPIncompleteError:
		return self.visit(cause.cause)
	case *chainRpcMissingResponseError:
		return self.visit(cause.cause)
	case *attemptReplayReadInterruption:
		return self.visit(cause.cause)
	case *productionSteeringReadWait:
		return self.visit(cause.cause)
	case *releaseObservedCause:
		return self.visit(cause.cause)
	case *releaseObservedCauses:
		return self.visitAll(cause.causes)
	case interface{ Is(error) bool }, interface{ As(any) bool }:
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return self.visitAll(joined.Unwrap())
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return self.visit(wrapped.Unwrap())
	}
	if network, ok := err.(net.Error); ok && network.Timeout() {
		self.deadlines++
		return true
	}
	return false
}

func (self *productionSteeringDeadlineWalk) visitAll(causes []error) bool {
	if len(causes) == 0 || len(causes) > productionSteeringDeadlineWidth {
		return false
	}
	for _, cause := range causes {
		if !self.visit(cause) {
			return false
		}
	}
	return true
}

// The real owner has exhausted its bounded read budget. It can poll again;
// fresh preparation still has to authenticate all retained intent state first.
type productionSteeringReadWait struct {
	phase         productionSteeringReadPhase
	nativeEpoch   uint64
	epochKnown    bool
	extrinsicHash string
	cause         error
}

func (self *productionSteeringReadWait) Error() string {
	return fmt.Sprintf("production steering read phase %d remains unavailable; retained transaction %s is unchanged: %v", self.phase, self.extrinsicHash, self.cause)
}

func (self *productionSteeringReadWait) Unwrap() error { return self.cause }

// A fresh preparation failure whose every cause is a retryable upstream read
// waits for the next poll and spends no steering failure. Any other failure is
// returned observed, so the loop counts it as hard. An existing wait, a held
// epoch and the owner's cancellation pass through unchanged.
func productionPreparationFailure(ctx context.Context, err error) error {
	var wait *productionSteeringReadWait
	var hold *productionSteeringEpochHold
	if err == nil || errors.As(err, &wait) || errors.As(err, &hold) || errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	cause := observeProductionSteeringRead(err, evidenceReadContextError(ctx) == context.DeadlineExceeded)
	if retryableProductionSteeringRead(cause) {
		return &productionSteeringReadWait{phase: productionReadPreparation, cause: cause}
	}
	return cause
}

// An operation that may already have published retained work is never repeated
// here. A pure remote read failure defers to the next normal custody read;
// filesystem/custody/contradiction leaves still force an explicit hard result.
func (self *ReleaseSteerer) productionRetainedReadFailure(ctx context.Context, phase productionSteeringReadPhase, intent *SteeringIntent, err error) error {
	err = observeReleaseError(err)
	if !isOwnerRecycleProductionConfig(self.cfg) || err == nil || errors.Is(ctx.Err(), context.Canceled) || !retryableProductionSteeringRead(err) {
		return err
	}
	if retained := releaseErrorMarker[*productionSteeringReadWait](err); retained != nil {
		return err
	}
	result := &productionSteeringReadWait{phase: phase, cause: err}
	if intent != nil {
		result.nativeEpoch, result.epochKnown = intent.SubnetEpoch, true
		if intent.Prepared != nil {
			result.extrinsicHash = intent.Prepared.ExtrinsicHash
		}
	}
	return result
}

// Read-only callers close their real file/HTTP ownership before retry. The
// finite shared deadline enforces expiry before cancellation is published.
func (self *ReleaseSteerer) productionRead(ctx context.Context, phase productionSteeringReadPhase, intent *SteeringIntent, read func(context.Context) error) error {
	if !isOwnerRecycleProductionConfig(self.cfg) {
		return read(ctx)
	}
	if ctx == nil || read == nil || phase < productionReadIntent || phase > productionReadApplication {
		return errors.New("production steering read owner is incomplete")
	}
	withTimeout, wait := self.productionReadHooks.withTimeout, self.productionReadHooks.wait
	if withTimeout == nil {
		withTimeout = context.WithTimeout
	}
	if wait == nil {
		wait = waitReleaseSnapshotRetry
	}
	operation := ctx
	if evidenceReadContextError(ctx) == nil {
		var cancel context.CancelFunc
		operation, cancel = withTimeout(ctx, productionSteeringReadTimeout)
		defer cancel()
	}
	operation = withRuntimeFinalityOwner(operation)
	var lastErr error
	for {
		if err := errors.Join(evidenceReadContextError(ctx), evidenceReadContextError(operation)); err != nil {
			lastErr = errors.Join(lastErr, err)
			break
		}
		attempt, attemptCancel := withTimeout(operation, productionSteeringReadAttemptBudget(phase))
		if err := errors.Join(evidenceReadContextError(ctx), evidenceReadContextError(operation), evidenceReadContextError(attempt)); err != nil {
			lastErr = errors.Join(lastErr, err)
		} else {
			attemptErr := errors.Join(read(attempt), evidenceReadContextError(attempt))
			expired := evidenceReadContextError(attempt) == context.DeadlineExceeded && evidenceReadContextError(ctx) == nil
			lastErr = observeProductionSteeringRead(attemptErr, expired)
		}
		attemptCancel()
		ownerErr := errors.Join(evidenceReadContextError(ctx), evidenceReadContextError(operation))
		lastErr = errors.Join(lastErr, ownerErr)
		if lastErr == nil {
			return nil
		}
		if !retryableProductionSteeringRead(lastErr) || ownerErr != nil {
			break
		}
		// A refusal for load paces the next attempt (Retry-After, or the
		// rate-limit pause); the read's own deadline still bounds the wait.
		delay := max(releaseSnapshotStartupRetryDelay, releaseRateLimitPause(lastErr, releaseSteeringSettingsFrom(ctx)))
		if err := wait(operation, delay); err != nil {
			lastErr = errors.Join(lastErr, err, evidenceReadContextError(ctx), evidenceReadContextError(operation))
			break
		}
	}
	if !retryableProductionSteeringRead(lastErr) || errors.Is(ctx.Err(), context.Canceled) {
		return errors.Join(lastErr, evidenceReadContextError(ctx))
	}
	result := &productionSteeringReadWait{phase: phase, cause: lastErr}
	if intent != nil {
		result.nativeEpoch, result.epochKnown = intent.SubnetEpoch, true
		if intent.Prepared != nil {
			result.extrinsicHash = intent.Prepared.ExtrinsicHash
		}
	}
	return result
}
