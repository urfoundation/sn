package commitmentoracle

// The oracle loop. Each cycle:
//
//  1. reads the coordinator at the EVM finalized block and stops unless the
//     key's address is the active commitment oracle;
//  2. reconciles its own unfinished transaction, and sends nothing new while
//     one is in flight;
//  3. lists CommitmentOf(netuid, *) at the native finalized head, keeps only
//     the tagged fleet-format entries (commitment.go) that are not mirrored at
//     the EVM finalized block and not older than commitmentMaxAgeBlocks, and
//     derives each one's arguments from that same finalized state
//     (LastCommitment, the canonical block hash and its header). The format
//     alone identifies a fleet: no role, permit or block body is read, so no
//     such read can stop it. The --substrate endpoints are in order of
//     preference: the first is the source of truth, and a later one serves
//     the reads only while every one before it fails. Every other endpoint is
//     a cross-check: one that holds the finalized head must report the same
//     commitment bytes and block hash, or nothing is mirrored; one that is
//     behind it, does not hold its state or does not answer is skipped, with
//     a log line and substrate_cross_checks_skipped;
//  4. mirrors them nearest expiry first, one at a time, each waiting for a
//     final receipt and checking the coordinator's record afterwards.
//
// A failed cycle backs off exponentially up to the maximum backoff. The
// oracle is driven by one goroutine and is not safe for concurrent use.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/crv4"
)

// Operating settings; every bound has a flag in run.go.
type Settings struct {
	Netuid      uint16
	ChainId     uint64
	Coordinator common.Address
	// Holds mirror-sends/, the durable transaction records.
	StateDir string
	// Prometheus textfile; empty writes none.
	MetricsFile    string
	DryRun         bool
	Once           bool
	PollInterval   time.Duration
	MaxBackoff     time.Duration
	ConfirmTimeout time.Duration
	ConfirmPoll    time.Duration
	MaxGasPrice    *big.Int
	MaxGasLimit    uint64
	LowBalanceWei  *big.Int
	// Mirrors sent (or, in a dry run, logged) per cycle.
	MaxSendsPerCycle int
}

// The chain connections of one dial.
type connections struct {
	// The --substrate endpoints in the configured order, the source of truth
	// first.
	natives []nativeReader
	evm     evmClient
}

func (self connections) close() {
	for _, native := range self.natives {
		native.close()
	}
	if self.evm != nil {
		self.evm.close()
	}
}

// Consecutive failed cycles before the connections are dialed again.
const redialAfterFailures = 3

// Bounds one endpoint's reads while choosing the source or cross-checking, so
// an endpoint that hangs counts as failing rather than stalling the cycle.
const nativeReadTimeout = time.Minute

type oracle struct {
	settings    Settings
	address     common.Address
	connections connections
	coordinator *coordinatorReader
	sender      *sender
	metrics     *metrics
	now         func() time.Time
	sleep       func(ctx context.Context, duration time.Duration) error
	logf        func(format string, args ...any)
	// nativeReadTimeout; tests shorten it.
	readTimeout time.Duration
	// Dials fresh connections after repeated failures; nil keeps the first.
	dial func(ctx context.Context) (connections, error)
	// The native finalized head of the last complete cycle.
	processedNative uint64
	failures        int
	// The endpoint the last cycle read and the cross-checks it skipped, by
	// index, so each change is logged once.
	source  int
	skipped map[int]bool
}

func newOracle(settings Settings, address common.Address, connections connections, sender *sender, now func() time.Time, logf func(string, ...any)) *oracle {
	sender.client = connections.evm
	return &oracle{
		settings:    settings,
		address:     address,
		connections: connections,
		coordinator: newCoordinatorReader(connections.evm, settings.Coordinator),
		sender:      sender,
		metrics:     newMetrics(settings, now()),
		now:         now,
		sleep:       sleepContext,
		logf:        logf,
		readTimeout: nativeReadTimeout,
	}
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}

// Startup admission: the RPC's chain id, the coordinator's netuid and the
// active commitment oracle at the EVM finalized block must all match. The
// oracle refuses to run otherwise.
func (self *oracle) admit(ctx context.Context) error {
	chainId, err := self.connections.evm.chainId(ctx)
	if err != nil {
		return err
	}
	if !chainId.IsUint64() || chainId.Uint64() != self.settings.ChainId {
		return fmt.Errorf("the EVM RPC reports chain id %s, want %d", chainId, self.settings.ChainId)
	}
	finalized, _, err := self.connections.evm.finalizedBlock(ctx)
	if err != nil {
		return err
	}
	netuid, err := self.coordinator.netuid(ctx, finalized)
	if err != nil {
		return err
	}
	if netuid != self.settings.Netuid {
		return fmt.Errorf("coordinator %s serves netuid %d, want %d", self.settings.Coordinator.Hex(), netuid, self.settings.Netuid)
	}
	active, err := self.coordinator.activeCommitmentOracle(ctx, finalized)
	if err != nil {
		return err
	}
	if active != self.address {
		self.metrics.oracleActive = 0
		return fmt.Errorf("%w: the active oracle at finalized block %d is %s, the key is %s", errNotActiveOracle, finalized, active.Hex(), self.address.Hex())
	}
	self.metrics.oracleActive = 1
	return nil
}

// Runs cycles until ctx ends, or one cycle with Settings.Once.
func (self *oracle) run(ctx context.Context) error {
	for {
		err := self.cycle(ctx)
		if err != nil && ctx.Err() == nil {
			self.failures += 1
			self.metrics.failed(self.now())
			self.logf("cycle failed (%d in a row): %v", self.failures, err)
		} else if err == nil {
			self.failures = 0
			self.metrics.succeeded()
		}
		self.writeMetrics()
		if self.settings.Once || ctx.Err() != nil {
			return err
		}
		if self.failures >= redialAfterFailures && self.dial != nil {
			if connections, dialErr := self.dial(ctx); dialErr == nil {
				self.connections.close()
				self.connections = connections
				self.coordinator = newCoordinatorReader(connections.evm, self.settings.Coordinator)
				self.sender.client = connections.evm
			} else {
				self.logf("redial: %v", dialErr)
			}
		}
		wait := self.settings.PollInterval
		for i := 0; i < self.failures && wait < self.settings.MaxBackoff; i += 1 {
			wait *= 2
		}
		wait = min(wait, max(self.settings.MaxBackoff, self.settings.PollInterval))
		if err := self.sleep(ctx, wait); err != nil {
			return nil
		}
	}
}

func (self *oracle) writeMetrics() {
	if self.settings.MetricsFile == "" {
		return
	}
	if err := self.metrics.write(self.settings.MetricsFile, self.now()); err != nil {
		self.logf("metrics: %v", err)
	}
}

// A mirror waiting to be sent, with its expiry for ordering.
type pendingMirror struct {
	args        mirrorArgs
	expiryBlock uint64
}

// One pass over finalized state.
func (self *oracle) cycle(ctx context.Context) error {
	evmFinalized, _, err := self.connections.evm.finalizedBlock(ctx)
	if err != nil {
		return err
	}
	self.metrics.evmFinalized = evmFinalized
	active, err := self.coordinator.activeCommitmentOracle(ctx, evmFinalized)
	if err != nil {
		return err
	}
	if active != self.address {
		self.metrics.oracleActive = 0
		return fmt.Errorf("%w: the active oracle at finalized block %d is %s, the key is %s", errNotActiveOracle, evmFinalized, active.Hex(), self.address.Hex())
	}
	self.metrics.oracleActive = 1
	paused, err := self.coordinator.paused(ctx, evmFinalized)
	if err != nil {
		return err
	}
	self.metrics.paused = boolGauge(paused)
	balance, err := self.connections.evm.balanceAt(ctx, self.address, nil)
	if err != nil {
		return err
	}
	self.metrics.setBalance(balance)

	// Our own unfinished transaction first; nothing new is signed while one is
	// in flight.
	unfinished, err := self.sender.unfinished()
	if err != nil {
		return err
	}
	for _, send := range unfinished {
		state, err := self.sender.reconcile(ctx, send)
		if err != nil {
			return err
		}
		switch state {
		case recordPending:
			self.metrics.setInFlight(send.record.SignedUnix, self.now())
			self.logf("mirror %s is not final yet (%s)", send.args, send.record.TransactionHash)
			return nil
		case recordDone:
			if err := self.checkMirrored(ctx, send.args); err != nil {
				return err
			}
			self.metrics.lastMirror = float64(self.now().Unix())
		}
	}
	self.metrics.setInFlight(0, self.now())

	source, head, entries, err := self.readSource(ctx)
	if err != nil {
		return err
	}
	self.metrics.nativeFinalized = head.number
	if self.processedNative != 0 && head.number >= self.processedNative {
		self.metrics.lagBlocks = head.number - self.processedNative
	}
	maxAge, err := self.coordinator.commitmentMaxAgeBlocks(ctx, evmFinalized)
	if err != nil {
		return err
	}
	checks := self.crossChecks(ctx, source, head)

	pending := []pendingMirror{}
	counts := map[skipReason]int{}
	fleetCount := 0
	for _, entry := range entries {
		commitment, err := parseFleetCommitment(entry)
		if errors.Is(err, crv4.ErrLegacyFleetCommitment) {
			counts[skipLegacyFormat] += 1
			continue
		}
		if err != nil {
			counts[skipNotFleetFormat] += 1
			continue
		}
		fleetCount += 1
		mirrored, err := self.coordinator.mirroredCommitment(ctx, commitment.hotkey, evmFinalized)
		if err != nil {
			return err
		}
		reason := mirrorDecision(commitment, head.number, maxAge, mirrored)
		if reason != skipNone {
			counts[reason] += 1
			if reason == skipConflict || reason == skipInconsistent || reason == skipNewerMirrored {
				self.logf("not mirroring hotkey 0x%x commitment 0x%x block %d: %s (mirrored 0x%x at block %d)", commitment.hotkey, commitment.commitmentHash, commitment.commitmentBlock, reason, mirrored.commitmentHash, mirrored.finalizedBlock)
			}
			continue
		}
		args, err := self.derive(ctx, self.connections.natives[source], checks, commitment, head)
		if err != nil {
			counts[skipInconsistent] += 1
			self.logf("not mirroring hotkey 0x%x block %d: %v", commitment.hotkey, commitment.commitmentBlock, err)
			continue
		}
		pending = append(pending, pendingMirror{args: args, expiryBlock: commitment.commitmentBlock + maxAge})
	}
	slices.SortFunc(pending, func(a pendingMirror, b pendingMirror) int {
		if a.expiryBlock != b.expiryBlock {
			if a.expiryBlock < b.expiryBlock {
				return -1
			}
			return 1
		}
		return bytes.Compare(a.args.hotkey[:], b.args.hotkey[:])
	})
	self.metrics.setCommitments(len(entries), fleetCount, counts)
	self.metrics.setPending(len(pending), head.number, pendingExpiries(pending))
	self.reportCrossChecks(checks)

	if paused {
		return errCoordinatorPaused
	}
	sent := 0
	for index, mirror := range pending {
		if sent >= self.settings.MaxSendsPerCycle {
			break
		}
		outcome, send, err := self.sender.send(ctx, mirror.args)
		if err != nil {
			if errors.Is(err, errNotActiveOracle) {
				self.metrics.oracleActive = 0
			}
			return err
		}
		switch outcome {
		case outcomeStale, outcomeInvalid:
			self.logf("preflight of mirror %s reverted (%s); it is re-evaluated next cycle", mirror.args, outcome)
			continue
		case outcomeDryRun:
			sent += 1
			continue
		}
		sent += 1
		self.metrics.mirrorsSent += 1
		state, err := self.waitFinal(ctx, *send)
		if err != nil {
			return err
		}
		switch state {
		case recordPending:
			self.metrics.setInFlight(send.record.SignedUnix, self.now())
			self.logf("mirror %s sent and not final within %s; resuming next cycle", mirror.args, self.settings.ConfirmTimeout)
			return nil
		case recordDropped:
			return fmt.Errorf("mirror %s was dropped (%s)", mirror.args, send.record.TransactionHash)
		}
		if err := self.checkMirrored(ctx, mirror.args); err != nil {
			return err
		}
		self.metrics.lastMirror = float64(self.now().Unix())
		self.metrics.setPending(len(pending)-index-1, head.number, pendingExpiries(pending[index+1:]))
		self.logf("mirrored %s in %s", mirror.args, send.record.TransactionHash)
	}
	self.processedNative = head.number
	self.metrics.lagBlocks = 0
	self.metrics.lastSuccess = float64(self.now().Unix())
	return nil
}

func pendingExpiries(pending []pendingMirror) []uint64 {
	expiries := []uint64{}
	for _, mirror := range pending {
		expiries = append(expiries, mirror.expiryBlock)
	}
	return expiries
}

// The finalized head and the netuid's commitments there, from the first
// endpoint that answers both. A later endpoint is read only while every one
// before it fails. Returns the endpoint's index.
func (self *oracle) readSource(ctx context.Context) (int, nativeHead, []rawCommitment, error) {
	failures := []error{errors.New("no substrate endpoint answered")}
	for index, native := range self.connections.natives {
		readCtx, cancel := context.WithTimeout(ctx, self.readTimeout)
		head, err := native.finalizedHead(readCtx)
		var entries []rawCommitment
		if err == nil {
			entries, err = native.commitments(readCtx, self.settings.Netuid, head.hash)
		}
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("substrate endpoint %d: %w", index+1, err))
			continue
		}
		if index == 0 && self.source != 0 {
			self.logf("reading substrate endpoint 1 again")
		} else if index != 0 && index != self.source {
			self.logf("reading substrate endpoint %d: %v", index+1, errors.Join(failures[1:]...))
		}
		self.source = index
		self.metrics.sourceEndpoint = index + 1
		self.metrics.substrateEndpoints = len(self.connections.natives)
		return index, head, entries, nil
	}
	return 0, nativeHead{}, nil, errors.Join(failures...)
}

// Another endpoint as a cross-check of the source's finalized head.
type crossCheck struct {
	index  int
	native nativeReader
	// Why it cannot cross-check this cycle: it does not hold the head or its
	// state, or does not answer. Nil while it can.
	skipped error
	// A real disagreement: it holds another block at the head's height.
	disagreement error
}

// Every endpoint but the source, with what it holds at the head's height.
func (self *oracle) crossChecks(ctx context.Context, source int, head nativeHead) []*crossCheck {
	checks := []*crossCheck{}
	for index, native := range self.connections.natives {
		if index == source {
			continue
		}
		check := &crossCheck{index: index, native: native}
		readCtx, cancel := context.WithTimeout(ctx, self.readTimeout)
		hash, err := native.blockHash(readCtx, head.number)
		cancel()
		if err != nil {
			check.skipped = err
		} else if hash != head.hash {
			check.disagreement = fmt.Errorf("substrate endpoint %d holds block 0x%x at the finalized head's height %d, not 0x%x", index+1, hash, head.number, head.hash)
		}
		checks = append(checks, check)
	}
	return checks
}

// Sets substrate_cross_checks_skipped and logs each endpoint that starts or
// stops being skipped.
func (self *oracle) reportCrossChecks(checks []*crossCheck) {
	skipped := map[int]bool{}
	for _, check := range checks {
		if check.skipped == nil {
			if self.skipped[check.index] {
				self.logf("substrate endpoint %d cross-checks again", check.index+1)
			}
			continue
		}
		skipped[check.index] = true
		if !self.skipped[check.index] {
			self.logf("substrate endpoint %d is skipped as a cross-check: %v", check.index+1, check.skipped)
		}
	}
	self.skipped = skipped
	self.metrics.crossChecksSkipped = len(skipped)
}

// Derives the mirror arguments from the source's finalized state. Every other
// endpoint that holds that state must report the same commitment bytes at the
// head and the same canonical hash at the commitment block; one that does not
// hold it or does not answer is skipped for the rest of the cycle.
func (self *oracle) derive(ctx context.Context, source nativeReader, checks []*crossCheck, commitment fleetCommitment, head nativeHead) (mirrorArgs, error) {
	lastCommitment, err := source.lastCommitment(ctx, self.settings.Netuid, commitment.hotkey, head.hash)
	if err != nil {
		return mirrorArgs{}, err
	}
	blockHash, err := source.blockHash(ctx, commitment.commitmentBlock)
	if err != nil {
		return mirrorArgs{}, err
	}
	headerNumber, err := source.headerNumber(ctx, blockHash)
	if err != nil {
		return mirrorArgs{}, err
	}
	args, err := deriveMirrorArgs(commitment, head.number, lastCommitment, blockHash, headerNumber)
	if err != nil {
		return mirrorArgs{}, err
	}
	expected, err := source.commitment(ctx, self.settings.Netuid, commitment.hotkey, head.hash)
	if err != nil {
		return mirrorArgs{}, err
	}
	confirmed := 0
	for _, check := range checks {
		if check.disagreement != nil {
			return mirrorArgs{}, check.disagreement
		}
		if check.skipped != nil {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, self.readTimeout)
		raw, err := check.native.commitment(readCtx, self.settings.Netuid, commitment.hotkey, head.hash)
		var hash [32]byte
		if err == nil && bytes.Equal(raw, expected) {
			hash, err = check.native.blockHash(readCtx, commitment.commitmentBlock)
		}
		cancel()
		switch {
		case err != nil:
			check.skipped = err
		case !bytes.Equal(raw, expected):
			return mirrorArgs{}, fmt.Errorf("substrate endpoint %d disagrees on the commitment at the finalized head", check.index+1)
		case hash != blockHash:
			return mirrorArgs{}, fmt.Errorf("substrate endpoint %d disagrees on the hash of block %d", check.index+1, commitment.commitmentBlock)
		default:
			confirmed += 1
		}
	}
	if confirmed == 0 && len(checks) != 0 {
		self.logf("hotkey 0x%x block %d: no other substrate endpoint could cross-check it, so it rests on substrate endpoint %d alone", commitment.hotkey, commitment.commitmentBlock, self.source+1)
	}
	return args, nil
}

// Waits up to ConfirmTimeout for a sent record to become final or dropped.
func (self *oracle) waitFinal(ctx context.Context, send pendingSend) (recordState, error) {
	deadline := self.now().Add(self.settings.ConfirmTimeout)
	for {
		state, err := self.sender.reconcile(ctx, send)
		if err != nil || state != recordPending {
			return state, err
		}
		if !self.now().Before(deadline) {
			return recordPending, nil
		}
		if err := self.sleep(ctx, self.settings.ConfirmPoll); err != nil {
			return recordPending, err
		}
	}
}

// The coordinator's record at the EVM finalized block must equal the mirror.
func (self *oracle) checkMirrored(ctx context.Context, args mirrorArgs) error {
	finalized, _, err := self.connections.evm.finalizedBlock(ctx)
	if err != nil {
		return err
	}
	record, err := self.coordinator.mirroredCommitment(ctx, args.hotkey, finalized)
	if err != nil {
		return err
	}
	if !args.matches(record) && record.finalizedBlock <= args.finalizedBlock {
		return fmt.Errorf("after mirroring %s the coordinator holds commitment 0x%x block %d block hash 0x%x", args, record.commitmentHash, record.finalizedBlock, record.finalizedBlockHash)
	}
	return nil
}
