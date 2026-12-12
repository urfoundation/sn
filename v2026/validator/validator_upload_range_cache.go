//go:build linux || darwin

// Discovery reads the activation journal in fixed ranges from the deployment
// block. A range that ends at or below the finalized EVM head never changes,
// so a process reads it once for each permitted hotkey and keeps the rows.
// Each refresh then reads only the open range at the head, plus the closed
// ranges again for hotkeys that newly hold a permit, all of those hotkeys in
// one OR-list. A process starts with nothing kept: its first scan reads every
// closed range, two at a time after a random start delay, and keeps each one
// it completes even when the refresh fails, so a scan cut by the deadline
// continues where it stopped. Kept rows still pass the canonical-hash recheck
// on every refresh.
//
// The backfill of a newly permitted hotkey is paced. Every process sees the
// permit at the same chain step and reads the same ranges from the same node,
// which also serves the validator. So each process starts it after its own
// random delay, reads a bounded number of ranges in each refresh, and stops a
// refresh's backfill at a time budget or at a transient failure. That does not
// fail the refresh: the open range and the history of every admitted owner's
// hotkey are still read on the refresh's own path, so the admitted owners are
// verified afresh and published while the backfill waits. Until a hotkey's
// history is complete nothing of it is admitted, and no new owner is admitted
// at all (validator_upload_admission.go).
//
// Every range read, cold, open or backfill, asks the node in queries of a
// bounded number of blocks. A node scans a log query's blocks one by one
// against its own time limit, so a smaller query finishes under load that
// would cut a whole range.
//
// Only the owned refresh loop runs discovery; nothing here is shared.
package validator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

// The pacing of one admission's discovery reads. Each process owns its own,
// from defaultValidatorUploadDiscoverySettings; tests change fields before
// the first refresh.
type validatorUploadDiscoverySettings struct {
	// Closed ranges with nothing kept that a cold scan reads at once. A roll
	// restarts several processes together against one node. Non-positive
	// reads one at a time.
	ColdScanParallelism int
	// A process that keeps nothing starts a cold scan of at least this many
	// ranges after a random delay below MaximumColdScanJitter, so the
	// processes of one roll do not all scan at once. A non-positive jitter
	// starts at once.
	ColdScanJitterRanges  int
	MaximumColdScanJitter time.Duration
	// The rows all closed ranges may keep together, about 16 MiB. A range past
	// it is not kept and is read again on every refresh, as before the cache.
	// Only permitted hotkeys' activations are kept.
	KeptRows int
	// A backfill starts after a random delay below this, drawn by each process
	// when it first finds a newly permitted hotkey, because the processes of
	// every host see the permit at the same step. A refresh in the delay reads
	// no backfill and still publishes. Non-positive starts at once.
	MaximumBackfillJitter time.Duration
	// Closed ranges one refresh reads for a backfill, one at a time. Eight a
	// minute from each of a few dozen processes stays well inside what one
	// node answers beside the validator, where all of them reading every range
	// at once did not. Non-positive reads every range left.
	BackfillRangesPerRefresh int
	// A refresh's backfill stops here, the read in flight included, and the
	// refresh publishes. It bounds the delay a backfill adds to a publish.
	// Non-positive bounds it only by the refresh's own deadline.
	BackfillTimeout time.Duration
	// Blocks in one log query. A range of more blocks is read in several
	// queries, joined under every check of one read, so no query runs into
	// the node's own time limit (10 s on frontier) under load. Zero, or more
	// than a range, reads each range in one query.
	BlocksPerQuery uint64
}

// A new instance on each call.
func defaultValidatorUploadDiscoverySettings() *validatorUploadDiscoverySettings {
	return &validatorUploadDiscoverySettings{
		ColdScanParallelism:      2,
		ColdScanJitterRanges:     8,
		MaximumColdScanJitter:    20 * time.Second,
		KeptRows:                 128 * 1024,
		MaximumBackfillJitter:    60 * time.Second,
		BackfillRangesPerRefresh: 8,
		BackfillTimeout:          20 * time.Second,
		BlocksPerQuery:           2500,
	}
}

// A uniform delay in [0, maximum); none for a non-positive maximum.
func validatorUploadRandomDelay(maximum time.Duration) time.Duration {
	if maximum <= 0 {
		return 0
	}
	return rand.N(maximum)
}

// One discovery range. A closed range is full and ends at or below the
// finalized head.
type validatorUploadRange struct {
	from   uint64
	to     uint64
	closed bool
}

// The fixed ranges from start through head. Boundaries are start plus whole
// multiples of blocksPerRange, so they do not move as the head advances.
func validatorUploadDiscoveryRanges(start, head, blocksPerRange, maximumRanges uint64) ([]validatorUploadRange, error) {
	if blocksPerRange == 0 || head < start {
		return nil, errors.New("validator staging discovery range exceeds its approved domain or bounds")
	}
	var ranges []validatorUploadRange
	for from := start; ; from += blocksPerRange {
		if uint64(len(ranges)) == maximumRanges {
			return nil, errors.New("validator staging complete discovery exceeds its explicit range budget")
		}
		to := from + blocksPerRange - 1
		closed := to <= head
		if !closed {
			to = head
		}
		ranges = append(ranges, validatorUploadRange{from: from, to: to, closed: closed})
		if to == head {
			return ranges, nil
		}
	}
}

// A closed range's rows for the hotkeys it was read for, in canonical order.
// The range cannot gain rows for those hotkeys later.
type validatorUploadClosedRange struct {
	to      uint64
	hotkeys map[[32]byte]bool
	events  []ValidatorUploadActivationEvent
}

// One range read, for some hotkeys.
type validatorUploadRangeRead struct {
	index   int
	from    uint64
	to      uint64
	hotkeys [][32]byte
}

// One refresh's discovery.
type validatorUploadDiscovery struct {
	// The permitted rows of each range, in range order.
	events [][]ValidatorUploadActivationEvent
	// Range reads completed, and closed ranges answered from kept rows alone.
	rangeReads int
	rangesKept int
	// Permitted hotkeys missing from the kept rows of a closed range that this
	// refresh did not read for them, and the number of such ranges. Their
	// history is incomplete, so nothing of them may be admitted.
	pendingHotkeys map[[32]byte]bool
	backfillLeft   int
	// Why this refresh's backfill stopped short: its paced start, its budget
	// or a transient read failure.
	backfillCause error
}

// Reads the ranges for the permitted hotkeys. Closed ranges with nothing kept
// are read first, several at a time; then the open range, and the backfills
// that an admitted owner's hotkey needs (requiredHotkeys), one at a time. A
// failure of any of these fails the refresh once the completed reads are kept.
// The other backfills come last and are paced (see the file comment): their
// paced start, their budget or a transient failure leaves their hotkeys
// pending, while a refused or malformed answer still fails the refresh. Every
// row of a block that this refresh did not read is rechecked against the
// canonical block hash.
//
// A changed canonical hash discredits every kept range, not only the one
// that showed it: they are all dropped, so the next refresh scans cold, as a
// new process does, and reads the chain as it is now.
func (self *ValidatorUploadAdmission) discoverValidatorUploadRanges(ctx context.Context, ranges []validatorUploadRange, hotkeys [][32]byte, requiredHotkeys map[[32]byte]bool, observer ValidatorUploadObserver) (_ validatorUploadDiscovery, resultErr error) {
	defer func() {
		if errors.Is(resultErr, errValidatorUploadCanonicalChanged) {
			clear(self.closedRanges)
			self.closedRangeRows = 0
		}
	}()
	result := validatorUploadDiscovery{events: make([][]ValidatorUploadActivationEvent, len(ranges)), pendingHotkeys: make(map[[32]byte]bool)}
	// An empty census reads nothing.
	if len(hotkeys) == 0 {
		self.backfillNotBefore = time.Time{}
		return result, ctx.Err()
	}
	permitted := make(map[[32]byte]bool, len(hotkeys))
	for _, hotkey := range hotkeys {
		permitted[hotkey] = true
	}
	var cold, warm, backfill []validatorUploadRangeRead
	for index, scanned := range ranges {
		request := validatorUploadRangeRead{index: index, from: scanned.from, to: scanned.to, hotkeys: hotkeys}
		kept := self.closedRanges[scanned.from]
		switch {
		case !scanned.closed:
			warm = append(warm, request)
		case kept == nil || kept.to != scanned.to:
			cold = append(cold, request)
		default:
			request.hotkeys = nil
			required := false
			for _, hotkey := range hotkeys {
				if !kept.hotkeys[hotkey] {
					request.hotkeys = append(request.hotkeys, hotkey)
					required = required || requiredHotkeys[hotkey]
				}
			}
			switch {
			case len(request.hotkeys) == 0:
			case required:
				// An admitted owner's own history is never deferred: renewing
				// it must see every later publication of that owner.
				warm = append(warm, request)
			default:
				backfill = append(backfill, request)
			}
		}
	}
	if len(cold) >= self.discovery.ColdScanJitterRanges && len(self.closedRanges) == 0 && self.coldScanJitter != nil {
		if delay := self.coldScanJitter(); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return result, ctx.Err()
			case <-timer.C:
			}
		}
	}
	blocksPerQuery := self.config.BlocksPerRange
	if 0 < self.discovery.BlocksPerQuery && self.discovery.BlocksPerQuery < blocksPerQuery {
		blocksPerQuery = self.discovery.BlocksPerQuery
	}
	read := func(ctx context.Context, request validatorUploadRangeRead) ([]ValidatorUploadActivationEvent, error) {
		return self.chain.validatorUploadActivationEventsInQueriesContext(ctx, self.config.Deployment, request.from, request.to, self.config.BlocksPerRange, maximumValidatorUploadRangeRows, blocksPerQuery, request.hotkeys, observer)
	}
	// The read rechecked each of its rows' blocks.
	checked := make(map[uint64][32]byte)
	served := make([]bool, len(ranges))
	// One completed read: an open range's rows are this refresh's; a closed
	// range's join its kept rows and stay kept.
	keep := func(request validatorUploadRangeRead, rows []ValidatorUploadActivationEvent) error {
		for _, event := range rows {
			checked[event.Block] = event.BlockHash
		}
		served[request.index] = true
		result.rangeReads++
		scanned := ranges[request.index]
		if !scanned.closed {
			result.events[request.index] = rows
			return nil
		}
		// Rows of hotkeys that lost their permit are dropped; such a
		// hotkey is read again if it regains one.
		var prior []ValidatorUploadActivationEvent
		hotkeysRead := make(map[[32]byte]bool, len(hotkeys))
		if kept := self.closedRanges[scanned.from]; kept != nil && kept.to == scanned.to {
			for hotkey := range kept.hotkeys {
				if permitted[hotkey] {
					hotkeysRead[hotkey] = true
				}
			}
			for _, event := range kept.events {
				if permitted[event.Hotkey] {
					prior = append(prior, event)
				}
			}
		}
		for _, hotkey := range request.hotkeys {
			hotkeysRead[hotkey] = true
		}
		events, err := mergeValidatorUploadRangeEvents(prior, rows)
		if err != nil {
			return err
		}
		self.keepValidatorUploadClosedRange(scanned.from, &validatorUploadClosedRange{to: scanned.to, hotkeys: hotkeysRead, events: events})
		result.events[request.index] = events
		return nil
	}
	// Each completed read is kept before a failed one fails the refresh.
	for _, reads := range []struct {
		requests []validatorUploadRangeRead
		parallel int
	}{{cold, self.discovery.ColdScanParallelism}, {warm, 1}} {
		rows, done, err := readValidatorUploadRanges(ctx, reads.requests, reads.parallel, read)
		for position, request := range reads.requests {
			if done[position] {
				if err := keep(request, rows[position]); err != nil {
					return result, err
				}
			}
		}
		if err != nil {
			return result, err
		}
	}
	// The paced backfill of hotkeys that no admitted owner holds.
	backfillDone := make([]bool, len(backfill))
	if len(backfill) != 0 {
		now := self.clock()
		if self.backfillNotBefore.IsZero() {
			var delay time.Duration
			if self.backfillJitter != nil {
				delay = max(self.backfillJitter(), 0)
			}
			self.backfillNotBefore = now.Add(delay)
		}
		if now.Before(self.backfillNotBefore) {
			result.backfillCause = fmt.Errorf("the backfill starts at %s", self.backfillNotBefore.UTC().Format(time.RFC3339))
		} else {
			requests := backfill
			if limit := self.discovery.BackfillRangesPerRefresh; 0 < limit && limit < len(requests) {
				requests = requests[:limit]
			}
			var backfillCtx context.Context
			var cancel context.CancelFunc
			if self.discovery.BackfillTimeout > 0 {
				backfillCtx, cancel = context.WithTimeout(ctx, self.discovery.BackfillTimeout)
			} else {
				backfillCtx, cancel = context.WithCancel(ctx)
			}
			rows, done, err := readValidatorUploadRanges(backfillCtx, requests, 1, read)
			budgetEnded := backfillCtx.Err() != nil
			cancel()
			for position, request := range requests {
				if done[position] {
					if err := keep(request, rows[position]); err != nil {
						return result, err
					}
					backfillDone[position] = true
				}
			}
			if err != nil {
				switch {
				case ctx.Err() != nil || errors.Is(err, errValidatorUploadCanonicalChanged):
					return result, err
				case budgetEnded:
					result.backfillCause = fmt.Errorf("the backfill reached its %s budget: %w", self.discovery.BackfillTimeout, err)
				case transientValidatorUploadRefreshError(err):
					result.backfillCause = err
				default:
					return result, err
				}
			}
		}
	}
	for position, request := range backfill {
		if backfillDone[position] {
			continue
		}
		result.backfillLeft++
		for _, hotkey := range request.hotkeys {
			result.pendingHotkeys[hotkey] = true
		}
	}
	if result.backfillLeft == 0 {
		self.backfillNotBefore = time.Time{}
	}
	for index, scanned := range ranges {
		if served[index] {
			continue
		}
		kept := self.closedRanges[scanned.from]
		if kept == nil {
			return result, errors.New("validator staging closed range was neither kept nor read")
		}
		result.rangesKept++
		for _, event := range kept.events {
			if permitted[event.Hotkey] {
				result.events[index] = append(result.events[index], event)
			}
		}
	}
	for _, events := range result.events {
		for _, event := range events {
			hash, done := checked[event.Block]
			if !done {
				if err := self.chain.recheckValidatorUploadBlockContext(ctx, event.Block, event.BlockHash); err != nil {
					return result, err
				}
				checked[event.Block], hash = event.BlockHash, event.BlockHash
			}
			if hash != event.BlockHash {
				return result, errValidatorUploadCanonicalChanged
			}
		}
	}
	return result, ctx.Err()
}

// The kept rows of a range and a backfill's rows are of different hotkeys.
// Their union passes the checks that one read of the range makes. Two hashes
// for one block mean the chain changed under the kept rows.
func mergeValidatorUploadRangeEvents(prior, rows []ValidatorUploadActivationEvent) ([]ValidatorUploadActivationEvent, error) {
	events := make([]ValidatorUploadActivationEvent, 0, len(prior)+len(rows))
	events = append(append(events, prior...), rows...)
	if len(events) > maximumValidatorUploadRangeRows {
		return nil, errors.New("validator staging event result is absent or exceeds its bound")
	}
	slices.SortStableFunc(events, func(a, b ValidatorUploadActivationEvent) int {
		if order := cmp.Compare(a.Block, b.Block); order != 0 {
			return order
		}
		return cmp.Compare(a.Index, b.Index)
	})
	digests := make(map[[32]byte]bool, len(events))
	for index, event := range events {
		if digests[event.Digest] {
			return nil, errors.New("validator staging event digest is duplicated")
		}
		digests[event.Digest] = true
		if index == 0 || event.Block != events[index-1].Block {
			continue
		}
		if event.BlockHash != events[index-1].BlockHash {
			return nil, errValidatorUploadCanonicalChanged
		}
		if event.Index == events[index-1].Index {
			return nil, errors.New("validator staging events are not a strict canonical order")
		}
	}
	return events, nil
}

// Replaces a range's kept rows, unless that would pass the kept-row budget.
func (self *ValidatorUploadAdmission) keepValidatorUploadClosedRange(from uint64, entry *validatorUploadClosedRange) {
	if prior := self.closedRanges[from]; prior != nil {
		self.closedRangeRows -= len(prior.events)
		delete(self.closedRanges, from)
	}
	if self.closedRangeRows+len(entry.events) > self.discovery.KeptRows {
		return
	}
	self.closedRanges[from] = entry
	self.closedRangeRows += len(entry.events)
}

// Makes reads at most parallel at a time and returns their rows in request
// order, with which of them completed. The first failure cancels the reads in
// flight, starts no others and is the error returned.
func readValidatorUploadRanges(ctx context.Context, requests []validatorUploadRangeRead, parallel int, read func(context.Context, validatorUploadRangeRead) ([]ValidatorUploadActivationEvent, error)) ([][]ValidatorUploadActivationEvent, []bool, error) {
	rows := make([][]ValidatorUploadActivationEvent, len(requests))
	done := make([]bool, len(requests))
	if len(requests) == 0 {
		return rows, done, ctx.Err()
	}
	parallel = max(parallel, 1)
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	slots := make(chan struct{}, parallel)
	var group sync.WaitGroup
	var failure error
	var failureOnce sync.Once
	for index := range requests {
		select {
		case slots <- struct{}{}:
		case <-readCtx.Done():
		}
		// A failed read cancels before it frees its slot, so no read starts
		// after a failure.
		if readCtx.Err() != nil {
			break
		}
		group.Add(1)
		go func() {
			defer group.Done()
			defer func() { <-slots }()
			value, err := read(readCtx, requests[index])
			if err != nil {
				failureOnce.Do(func() {
					failure = err
					cancel()
				})
				return
			}
			rows[index], done[index] = value, true
		}()
	}
	group.Wait()
	if failure != nil {
		return rows, done, failure
	}
	return rows, done, ctx.Err()
}
