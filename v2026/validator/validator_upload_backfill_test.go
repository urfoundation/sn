//go:build linux || darwin

// A hotkey that gains a validator permit is read again in every closed
// discovery range, by every api process at the same chain step, from one node.
// These tests drive the real refresh against the fixture node and check that
// this backfill neither closes the upload lane of the validators already
// admitted nor admits anything from a history that is still being read.
package validator

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/protocol"
)

// A permit census entry that holds no activation of its own: the fixture's
// subnet owner hotkey, which joins the census when set.
var validatorUploadBackfillTestHotkey = [32]byte{0x6f, 0x77, 0x6e}

// The node's own log-query limit, as frontier answers it.
const validatorUploadBackfillTestTimeout = "query timeout of 10 seconds exceeded"

// The end of the last closed range in validatorUploadRangeCacheTestConfig.
var validatorUploadBackfillTestLastClosed = validatorUploadRangeCacheTestClosed[len(validatorUploadRangeCacheTestClosed)-1][1]

// Refreshes as the production loop does: a failure keeps the admitted set only
// while it is transient and inside the last publish's window.
func validatorUploadBackfillTestLoopRefresh(t *testing.T, fixture *validatorUploadAuthorityTestFixture, owner *ValidatorUploadAdmission) error {
	t.Helper()
	err := owner.refresh(t.Context(), fixture.now)
	if err != nil && !owner.retainAfterTransientRefreshFailure(err) {
		owner.invalidate(err)
	}
	return err
}

// The closed ranges among a refresh's queries.
func validatorUploadBackfillTestClosedReads(queries []validatorUploadRangeCacheTestQuery) [][2]uint64 {
	var ranges [][2]uint64
	for _, query := range queries {
		if query.to <= validatorUploadBackfillTestLastClosed {
			ranges = append(ranges, [2]uint64{query.from, query.to})
		}
	}
	return ranges
}

// Begins and closes one upload under a record's own consent key at now.
func validatorUploadBackfillTestBegin(t *testing.T, fixture *validatorUploadAuthorityTestFixture, owner *ValidatorUploadAdmission, record protocol.ValidatorEvidenceActivation, seed byte, now time.Time) error {
	t.Helper()
	signed := fixture.now
	fixture.now = now
	header, sessionHash, digest := validatorUploadAdmissionTestHeader(t, fixture, record, seed, "current-api-client", []byte("object"))
	fixture.now = signed
	lease, err := owner.beginAt(t.Context(), header, sessionHash, 1, digest, 6, now)
	if err != nil {
		return err
	}
	lease.Close()
	return nil
}

// Three processes admit the validator. At one step a second hotkey gains a
// permit, and the node times out every query of a closed range: the backfill
// of that hotkey is what the processes ask for at once. Before, the backfill
// sat on every refresh's publish path. Each refresh failed on the timeout, the
// validator was kept only until the last publish's expiry, and at that expiry
// every process answered its uploads 503. Now the open range and the admitted
// owner are read and published afresh, and the backfill waits.
func TestValidatorUploadAdmissionBackfillTimeoutKeepsTheLaneOpen(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	start := fixture.now
	window := time.Duration(fixture.config().MaximumHeadAgeSeconds) * time.Second
	owners := make([]*ValidatorUploadAdmission, 3)
	for index := range owners {
		owner := validatorUploadRangeCacheTestOwner(t, fixture)
		owner.clock = func() time.Time { return fixture.now }
		// The backfill starts at once, so it meets the timing-out node.
		owner.backfillJitter = func() time.Duration { return 0 }
		validatorUploadRangeCacheTestRefresh(t, fixture, owner)
		// The production loop closes ready after its first attempt.
		close(owner.ready)
		owners[index] = owner
	}
	fixture.subnetOwnerHotkey = validatorUploadBackfillTestHotkey
	fixture.logGate = func(ctx context.Context, from, to uint64) error {
		if to <= validatorUploadRangeCacheTestClosed[len(validatorUploadRangeCacheTestClosed)-1][1] {
			return errors.New(validatorUploadBackfillTestTimeout)
		}
		return nil
	}
	// Two refreshes of each process inside the first publish's window.
	for _, at := range []time.Duration{window / 2, window - time.Second} {
		advanceValidatorUploadSilentDropTestHeads(fixture, start.Add(at))
		for index, owner := range owners {
			if err := validatorUploadBackfillTestLoopRefresh(t, fixture, owner); err != nil {
				t.Logf("process %d refresh at +%s failed: %v", index, at, err)
			}
		}
	}
	now := start.Add(window)
	for index, owner := range owners {
		owner.clock = func() time.Time { return now }
		if err := owner.WaitReady(t.Context()); err != nil {
			t.Errorf("process %d is not current at the first publish's expiry, so the api answers 503: %v", index, err)
		}
		if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, now); err != nil {
			t.Errorf("process %d refused the admitted validator at the first publish's expiry: %v", index, err)
		}
	}
}

// The backfill never extends an admission: a refresh publishes only once the
// open range and the admitted owner are read afresh. When those reads time out
// too, the admitted set is kept only until the last publish's expiry; from
// that instant the instance is not current and refuses the upload, and the
// next transient failure clears the set.
func TestValidatorUploadAdmissionBackfillNeverOutlivesTheLastPublish(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	start := fixture.now
	window := time.Duration(fixture.config().MaximumHeadAgeSeconds) * time.Second
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.clock = func() time.Time { return fixture.now }
	owner.backfillJitter = func() time.Duration { return 0 }
	validatorUploadRangeCacheTestRefresh(t, fixture, owner)
	close(owner.ready)
	fixture.subnetOwnerHotkey = validatorUploadBackfillTestHotkey
	fixture.logGate = func(ctx context.Context, from, to uint64) error {
		if to <= validatorUploadBackfillTestLastClosed {
			return errors.New(validatorUploadBackfillTestTimeout)
		}
		return nil
	}
	advanceValidatorUploadSilentDropTestHeads(fixture, start.Add(window/2))
	if err := validatorUploadBackfillTestLoopRefresh(t, fixture, owner); err != nil {
		t.Fatalf("prerequisite: a timed-out backfill still publishes: %v", err)
	}
	renewed := owner.validUntil
	if !renewed.Equal(start.Add(window/2 + window)) {
		t.Fatalf("prerequisite: the publish renewed the window to %s, not %s", renewed, start.Add(window/2+window))
	}
	// Now the open range times out as well.
	fixture.logGate = func(ctx context.Context, from, to uint64) error {
		return errors.New(validatorUploadBackfillTestTimeout)
	}
	for _, at := range []time.Duration{window, window + window/2 - time.Second} {
		advanceValidatorUploadSilentDropTestHeads(fixture, start.Add(at))
		if err := validatorUploadBackfillTestLoopRefresh(t, fixture, owner); err == nil {
			t.Fatal("a refresh whose open range timed out published")
		}
	}
	if !owner.validUntil.Equal(renewed) {
		t.Fatalf("failed refreshes moved the expiry from %s to %s", renewed, owner.validUntil)
	}
	now := renewed.Add(-time.Second)
	owner.clock = func() time.Time { return now }
	if err := owner.WaitReady(t.Context()); err != nil {
		t.Fatalf("the admission inside its window is not current: %v", err)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, now); err != nil {
		t.Fatalf("the admission inside its window refused the validator: %v", err)
	}
	now = renewed
	if err := owner.WaitReady(t.Context()); err == nil || !strings.Contains(err.Error(), "no refresh has published since") {
		t.Fatalf("the admission past its window reported current: %v", err)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, now); err == nil || !strings.Contains(err.Error(), "admission expired") || !errors.Is(err, ErrValidatorUploadAuthorityNotCurrent) {
		t.Fatalf("the admission past its window admitted the validator or hid why: %v", err)
	}
	if owner.retainAfterTransientRefreshFailure(validatorUploadTestRPCError(validatorUploadBackfillTestTimeout)) {
		t.Fatal("a transient failure past the window kept the admitted set")
	}
}

// A hotkey that gains a permit has its history read over several refreshes,
// at most two ranges each here. Until every closed range is read for it, none
// of its activations is admitted: the fourth range holds a rotation of the
// same owner that supersedes the activation in the first. A request for
// either is answered as not current (503), neither admitted nor refused (403).
// Once the history is complete, the rotation is admitted and the activation
// it superseded is refused.
func TestValidatorUploadAdmissionPartialBackfillAdmitsNothing(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	fixture.subnetOwnerHotkey = validatorUploadBackfillTestHotkey
	fixture.currentPermit = false
	key := ed25519.NewKeyFromSeed(append([]byte{0x42}, make([]byte, 31)...))
	successor := fixture.authority.Expected
	copy(successor.VPK[:], key[32:])
	fixture.publish(t, successor, 1100, key)
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.backfillJitter = func() time.Duration { return 0 }
	owner.discovery.BackfillRangesPerRefresh = 2
	validatorUploadRangeCacheTestRefresh(t, fixture, owner)
	if len(owner.entries) != 0 {
		t.Fatal("prerequisite: nothing admitted without a permit")
	}
	fixture.currentPermit = true
	validator := common.Hash(fixture.authority.Expected.Hotkey)
	for refresh, want := range [][][2]uint64{{{1001, 1030}, {1031, 1060}}, {{1061, 1090}, {1091, 1120}}} {
		queries := validatorUploadRangeCacheTestRefresh(t, fixture, owner)
		if got := validatorUploadBackfillTestClosedReads(queries); !slices.Equal(got, want) {
			t.Fatalf("refresh %d backfilled %v, not %v", refresh, got, want)
		}
		for _, query := range queries {
			if query.to <= validatorUploadBackfillTestLastClosed && !slices.Equal(query.hotkeys, []common.Hash{validator}) {
				t.Fatalf("refresh %d backfill asked for %v", refresh, query.hotkeys)
			}
		}
		if len(owner.entries) != 0 {
			t.Fatalf("refresh %d admitted from a partly read history", refresh)
		}
		for _, test := range []struct {
			record protocol.ValidatorEvidenceActivation
			seed   byte
		}{{fixture.authority.Expected, 0x41}, {successor, 0x42}} {
			if err := validatorUploadBackfillTestBegin(t, fixture, owner, test.record, test.seed, fixture.now); err == nil || !errors.Is(err, ErrValidatorUploadAuthorityNotCurrent) {
				t.Fatalf("refresh %d: an activation under a partly read history was not answered as not current: %v", refresh, err)
			}
		}
	}
	if got := validatorUploadBackfillTestClosedReads(validatorUploadRangeCacheTestRefresh(t, fixture, owner)); !slices.Equal(got, [][2]uint64{{1121, 1150}, {1151, 1180}}) {
		t.Fatalf("the last refresh backfilled %v", got)
	}
	if err := validatorUploadBackfillTestBegin(t, fixture, owner, successor, 0x42, fixture.now); err != nil {
		t.Fatalf("the rotation was not admitted once its history was complete: %v", err)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, fixture.now); err == nil || errors.Is(err, ErrValidatorUploadAuthorityNotCurrent) {
		t.Fatalf("the superseded activation was admitted or not refused: %v", err)
	}
	if got := validatorUploadRangeCacheTestRanges(validatorUploadRangeCacheTestRefresh(t, fixture, owner)); !slices.Equal(got, [][2]uint64{{1181, 1200}}) {
		t.Fatalf("after the backfill a refresh read %v", got)
	}
}

// While a newly permitted hotkey's history waits to be read, the refresh
// renews the owners already admitted but admits no new one, because an unread
// activation could outrank it in a full range. The validator keeps its lane
// past the first publish's expiry. Another operator of its hotkey, published
// meanwhile, waits and is answered as not current; once the history is
// complete it is admitted.
func TestValidatorUploadAdmissionAdmitsNoNewOwnerWhileABackfillIsPending(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	start := fixture.now
	window := time.Duration(fixture.config().MaximumHeadAgeSeconds) * time.Second
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.clock = func() time.Time { return fixture.now }
	owner.backfillJitter = func() time.Duration { return window }
	validatorUploadRangeCacheTestRefresh(t, fixture, owner)
	fixture.subnetOwnerHotkey = validatorUploadBackfillTestHotkey
	operator := fixture.publishOperator(t, 6, 1190)
	advanceValidatorUploadSilentDropTestHeads(fixture, start.Add(window/2))
	if got := validatorUploadRangeCacheTestRanges(validatorUploadRangeCacheTestRefresh(t, fixture, owner)); !slices.Equal(got, [][2]uint64{{1181, 1200}}) {
		t.Fatalf("a refresh before the backfill's start read %v", got)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, start.Add(window)); err != nil {
		t.Fatalf("the admitted validator lost its lane while the backfill waited: %v", err)
	}
	err := validatorUploadDiscoveryTestBegin(t, fixture, owner, operator, fixture.now)
	if err == nil || !errors.Is(err, errValidatorUploadHistoryPending) || !errors.Is(err, ErrValidatorUploadAuthorityNotCurrent) {
		t.Fatalf("a new owner was admitted under an incomplete history, or refused: %v", err)
	}
	advanceValidatorUploadSilentDropTestHeads(fixture, start.Add(window/2+window))
	if got := validatorUploadBackfillTestClosedReads(validatorUploadRangeCacheTestRefresh(t, fixture, owner)); !slices.Equal(got, validatorUploadRangeCacheTestClosed) {
		t.Fatalf("the backfill at its start read %v", got)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, operator, fixture.now); err != nil {
		t.Fatalf("the new owner was not admitted once the history was complete: %v", err)
	}
}

// Each process draws its own start for a backfill, so processes that see a
// permit at the same step do not all read the node at once. A refresh before
// its process's start reads only the open range and still renews the window.
func TestValidatorUploadDiscoveryBackfillStartsAtEachProcessesOwnDelay(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	start := fixture.now
	window := time.Duration(fixture.config().MaximumHeadAgeSeconds) * time.Second
	delays := []time.Duration{10 * time.Second, 40 * time.Second}
	owners := make([]*ValidatorUploadAdmission, len(delays))
	for index, delay := range delays {
		owner := validatorUploadRangeCacheTestOwner(t, fixture)
		owner.clock = func() time.Time { return fixture.now }
		owner.backfillJitter = func() time.Duration { return delay }
		validatorUploadRangeCacheTestRefresh(t, fixture, owner)
		owners[index] = owner
	}
	fixture.subnetOwnerHotkey = validatorUploadBackfillTestHotkey
	for _, step := range []struct {
		at   time.Duration
		want []int
	}{
		{at: 0, want: []int{0, 0}},
		{at: 20 * time.Second, want: []int{6, 0}},
		{at: 45 * time.Second, want: []int{0, 6}},
	} {
		advanceValidatorUploadSilentDropTestHeads(fixture, start.Add(step.at))
		for index, owner := range owners {
			if got := len(validatorUploadBackfillTestClosedReads(validatorUploadRangeCacheTestRefresh(t, fixture, owner))); got != step.want[index] {
				t.Fatalf("at +%s process %d backfilled %d ranges, not %d", step.at, index, got, step.want[index])
			}
			if !owner.validUntil.Equal(fixture.now.Add(window)) {
				t.Fatalf("at +%s process %d did not renew its window: %s", step.at, index, owner.validUntil)
			}
		}
	}
}

// A backfill read that never answers is cut at the refresh's backfill budget,
// and the refresh publishes with the hotkey pending. Before, it held the
// refresh until the refresh's own deadline, and the refresh failed.
func TestValidatorUploadDiscoveryBackfillStopsAtItsBudget(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.backfillJitter = func() time.Duration { return 0 }
	owner.discovery.BackfillTimeout = 50 * time.Millisecond
	var reports []validatorUploadRefreshReport
	owner.refreshReport = func(report validatorUploadRefreshReport) { reports = append(reports, report) }
	validatorUploadRangeCacheTestRefresh(t, fixture, owner)
	fixture.subnetOwnerHotkey = validatorUploadBackfillTestHotkey
	// A closed range's query answers only when it is abandoned.
	fixture.logGate = func(ctx context.Context, from, to uint64) error {
		if to > validatorUploadBackfillTestLastClosed {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}
	if err := owner.refresh(t.Context(), fixture.now); err != nil {
		t.Fatalf("a backfill that never answered failed the refresh: %v", err)
	}
	report := reports[len(reports)-1]
	if report.backfillLeft != len(validatorUploadRangeCacheTestClosed) || report.pendingHotkeys != 1 || report.backfillCause == nil || !strings.Contains(report.backfillCause.Error(), "budget") {
		t.Fatalf("the cut backfill was not reported pending: %d ranges, %d hotkeys, %v", report.backfillLeft, report.pendingHotkeys, report.backfillCause)
	}
	if line := validatorUploadRefreshReportLine(report); !strings.Contains(line, "; backfill 6 ranges left for 1 newly permitted hotkeys (the backfill reached its 50ms budget") {
		t.Fatalf("the refresh line does not name the pending backfill: %s", line)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, fixture.now); err != nil {
		t.Fatalf("the admitted validator lost its lane: %v", err)
	}
}

// A range of more blocks than BlocksPerQuery is read in queries of at most
// that many blocks, which cover it exactly and in order; admission is as with
// one query per range. A node that answers a row before its query's blocks is
// refused, since the row would join the next query's answer out of place.
func TestValidatorUploadDiscoveryReadsARangeInBoundedQueries(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.discovery.BlocksPerQuery = 8
	var want [][2]uint64
	for _, scanned := range append(slices.Clone(validatorUploadRangeCacheTestClosed), [2]uint64{1181, 1200}) {
		for from := scanned[0]; from <= scanned[1]; from += 8 {
			want = append(want, [2]uint64{from, min(from+7, scanned[1])})
		}
	}
	if got := validatorUploadRangeCacheTestRanges(validatorUploadRangeCacheTestRefresh(t, fixture, owner)); !slices.Equal(got, want) {
		t.Fatalf("the ranges were read in queries %v, not %v", got, want)
	}
	if err := validatorUploadDiscoveryTestBegin(t, fixture, owner, fixture.authority.Expected, fixture.now); err != nil {
		t.Fatalf("bounded queries lost the validator's activation: %v", err)
	}
	fixture.fault = "event-before-query"
	restarted := validatorUploadRangeCacheTestOwner(t, fixture)
	restarted.discovery.BlocksPerQuery = 8
	if err := restarted.refresh(t.Context(), fixture.now); err == nil || !strings.Contains(err.Error(), "outside its query's blocks") {
		t.Fatalf("a row before its query's blocks was accepted: %v", err)
	}
}

// An admitted owner's hotkey missing from a kept range is read in that range
// on the refresh's own path, even while a backfill would wait for its start,
// and a failure of that read fails the refresh: renewing the owner needs every
// later publication of it.
func TestValidatorUploadDiscoveryReadsAnAdmittedOwnersHistoryAtOnce(t *testing.T) {
	t.Parallel()
	fixture := newValidatorUploadAuthorityTestFixture(t)
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.clock = func() time.Time { return fixture.now }
	owner.backfillJitter = func() time.Duration { return time.Hour }
	validatorUploadRangeCacheTestRefresh(t, fixture, owner)
	validator := fixture.authority.Expected.Hotkey
	// The validator's hotkey is missing from the second range's kept rows, as
	// when it was out of the census while that range was kept.
	delete(owner.closedRanges[1031].hotkeys, validator)
	queries := validatorUploadRangeCacheTestRefresh(t, fixture, owner)
	if got := validatorUploadRangeCacheTestRanges(queries); !slices.Equal(got, [][2]uint64{{1031, 1060}, {1181, 1200}}) {
		t.Fatalf("the admitted owner's missing range was not read at once: %v", got)
	}
	if !slices.Equal(queries[0].hotkeys, []common.Hash{common.Hash(validator)}) {
		t.Fatalf("the missing range was asked for %v", queries[0].hotkeys)
	}
	delete(owner.closedRanges[1061].hotkeys, validator)
	fixture.logGate = func(ctx context.Context, from, to uint64) error {
		if from == 1061 {
			return errors.New(validatorUploadBackfillTestTimeout)
		}
		return nil
	}
	if err := owner.refresh(t.Context(), fixture.now); err == nil || !strings.Contains(err.Error(), "query timeout") {
		t.Fatalf("a failed read of an admitted owner's history did not fail the refresh: %v", err)
	}
}

// Each admission draws its backfill delay below its own MaximumBackfillJitter,
// 60 s by default; a non-positive bound starts at once.
func TestValidatorUploadDiscoveryBackfillDelayIsBounded(t *testing.T) {
	t.Parallel()
	maximum := defaultValidatorUploadDiscoverySettings().MaximumBackfillJitter
	if maximum != 60*time.Second {
		t.Fatalf("the default backfill delay bound is %s", maximum)
	}
	for range 1000 {
		if delay := validatorUploadRandomDelay(maximum); delay < 0 || delay >= maximum {
			t.Fatalf("backfill delay %s is outside [0, %s)", delay, maximum)
		}
	}
	fixture := newValidatorUploadAuthorityTestFixture(t)
	owner := validatorUploadRangeCacheTestOwner(t, fixture)
	owner.discovery.MaximumBackfillJitter = time.Millisecond
	for range 100 {
		if delay := owner.backfillJitter(); delay < 0 || delay >= time.Millisecond {
			t.Fatalf("the admission's backfill delay %s ignores its own bound", delay)
		}
	}
	for _, bound := range []time.Duration{0, -time.Second} {
		owner.discovery.MaximumBackfillJitter = bound
		if delay := owner.backfillJitter(); delay != 0 {
			t.Fatalf("a bound of %s delayed the backfill by %s", bound, delay)
		}
	}
}
