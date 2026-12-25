package validator

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
	gethrpc "github.com/ethereum/go-ethereum/rpc"
	"github.com/gorilla/websocket"
	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/durablevolume"
	"github.com/urnetwork/sdk/v2026"

	"github.com/urfoundation/sn/v2026/clientauth"
	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/internal/errorwalk"
)

const (
	releaseSnapshotStartupAttempts    = 5
	releaseSnapshotStartupRetryDelay  = 2 * time.Second
	releaseExpectedBlockSeconds       = 12
	releaseNativeAuthenticationBlocks = 10
	releaseNativePollingWindows       = 4
)

// releaseNativeEndpointTimeout leaves room for a complete WebSocket dial,
// metadata download, and exact runtime authentication. The public profile
// supplies a 12-second block target; config polling may request a longer
// recovery window, while a caller's own deadline still clamps this bound.
func releaseNativeEndpointTimeout(cfg *ReleaseConfig) time.Duration {
	blockBudget := time.Duration(releaseExpectedBlockSeconds*releaseNativeAuthenticationBlocks) * time.Second
	if cfg == nil || cfg.PollSeconds <= 0 {
		return blockBudget
	}
	pollBudget := time.Duration(cfg.PollSeconds*releaseNativePollingWindows) * time.Second
	if pollBudget > blockBudget {
		return pollBudget
	}
	return blockBudget
}

// Injectable coherent snapshot read used by deterministic retry tests.
type releaseSnapshotLoader func(context.Context) (*ReleaseSnapshot, error)

// Injectable interruptible delay used by deterministic retry tests.
type releaseSnapshotRetryWait func(context.Context, time.Duration) error

type releaseOperatorRuntime struct {
	measurement    *ReleaseMeasurementContext
	stats          *StatsEngine
	engine         releaseTrailRunner
	close          func() error
	attemptUpload  *releaseAttemptUploadV2
	attemptSource  *releaseAttemptUploadSourceV2
	attemptLedger  *AttemptLedger
	authentication *productionOperatorAuthentication
	// installed only while its session is authenticated
	// (releaseOperatorAPIIdentity)
	apiIdentity *releaseOperatorAPIIdentity
	// removes the startup's identity for this operator, when there is one
	removeStartupIdentity func()
}

// An operator runtime's api identity. An identity serves only while its
// session is authenticated: the startup's own serves every read the startup
// makes, through "native retained owner", and the runtime's replaces it once
// the workers start and the runtime's session is admitted (at once outside
// production; when owner.run admits it in production). The startup's is
// removed first, since a host with two installed identities gets neither
// (validatorAPIIdentityOf). A session that is never admitted installs none,
// so its api is read as before, without credentials.
type releaseOperatorAPIIdentity struct {
	origin    string
	identity  *validatorAPIIdentity
	lock      sync.Mutex
	uninstall func()
	closed    bool
}

// Installs the identity for its api origin; once only.
func (self *releaseOperatorAPIIdentity) install() error {
	if self == nil {
		return nil
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.closed || self.uninstall != nil {
		return errors.New("operator api identity is closed or already installed")
	}
	uninstall, err := installValidatorAPIIdentity(self.origin, self.identity)
	if err != nil {
		return err
	}
	self.uninstall = uninstall
	return nil
}

// Removes the identity, or ends its class tokens if it was never installed.
func (self *releaseOperatorAPIIdentity) close() {
	if self == nil {
		return
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.closed {
		return
	}
	self.closed = true
	if self.uninstall != nil {
		self.uninstall()
	} else if self.identity != nil && self.identity.class != nil {
		self.identity.class.close()
	}
}

type releaseTrailRunner interface {
	Run(context.Context, int) error
}

func reportReleaseTrailEngineError(ctx context.Context, runner releaseTrailRunner, noID uint64, concurrency int, output chan<- error) {
	if err := releaseRuntimeError(ctx, runner.Run(ctx, concurrency)); err != nil {
		output <- fmt.Errorf("validator no_id %d trail engine: %w", noID, err)
	}
}

type releaseAttemptState struct {
	stats        *StatsEngine
	ledger       *AttemptLedger
	store        *ProofStore
	uploadSource *releaseAttemptUploadSourceV2
	// the startup's sign-in of an origin operator, which its runtime takes
	startupSignIn *releaseStartupSignIn
}

// Release clients consume provisioned keys only, with their original raw or
// bare-hex grammar over the shared bounded descriptor custody implementation.
func loadClientSeed(path string) ([]byte, error) {
	seed, err := crv4.LoadRawOrBareHexSeedFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return seed[:], nil
}

// Restricts startup retries to transport, provider-capacity, and timeout
// failures. ABI, policy, and contract errors remain immediate hard failures.
func transientReleaseSnapshotError(err error) bool {
	retryable, transient := classifyReleaseSnapshotRetry(err, false)
	return retryable && transient
}

// Evidence consumers may retry only structured transport failures. Replica
// sibling cancellation keeps its narrow owner; diagnostic text grants nothing.
func RetryableEvidenceTransportError(err error) bool {
	retryable, transient := classifyReleaseSnapshotRetryMode(err, false, false, false)
	return retryable && transient
}

// A joined timeout must not hide an integrity failure, and the replica owner's
// sibling cancellation must not hide the timeout that caused it. Every branch
// is checked; cancellation alone never authorizes a retry.
func classifyReleaseSnapshotRetry(err error, siblingCancellation bool) (bool, bool) {
	return classifyReleaseSnapshotRetryMode(err, siblingCancellation, true, false)
}

// Legacy release callers retain their prior diagnostic compatibility. New
// evidence retry owners require typed transport origin for eof and no text match.
func classifyReleaseSnapshotRetryMode(err error, siblingCancellation, legacyText, transportOrigin bool) (bool, bool) {
	return newReleaseRetryClassification(false).classify(err, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: transportOrigin})
}

// Classifies one leaf alone: any child it would open refuses, so no presence
// search can return an incomplete negative.
func classifyReleaseRetryLeaf(err error, siblingCancellation, legacyText, transportOrigin bool) (bool, bool) {
	return newReleaseRetryClassification(true).classify(err, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: transportOrigin})
}

// How a node was reached, which a shared branch's reused verdict must match.
type releaseRetryMode struct {
	siblingCancellation, legacyText, transportOrigin, preparation bool
}

type releaseRetryVerdict struct{ retryable, transient bool }

// One classification of a complete original cause graph, however deep. Nil,
// cyclic and over-wide cause trees are hard refusals. No custom Is/As method
// can turn an opaque error into observed transport authority.
type releaseRetryClassification struct {
	walk *errorwalk.Walk[releaseRetryMode, releaseRetryVerdict]
	// Only the first node is classified; opening any child refuses.
	leaf    bool
	entered bool
}

func newReleaseRetryClassification(leaf bool) *releaseRetryClassification {
	return &releaseRetryClassification{walk: errorwalk.New[releaseRetryMode, releaseRetryVerdict](), leaf: leaf}
}

// Preparation may admit exact cut leaves alongside transport, but it must
// inspect each original edge once. A failed transport pass cannot ask a mutable
// wrapper for a replacement cause in a second cut pass.
func (self *releaseRetryClassification) classify(err error, mode releaseRetryMode) (retryable bool, transient bool) {
	siblingCancellation, legacyText, transportOrigin, preparation := mode.siblingCancellation, mode.legacyText, mode.transportOrigin, mode.preparation
	err = releaseObservedValue(err)
	if errorwalk.Nil(err) || self.leaf && self.entered {
		return false, false
	}
	self.entered = true
	entered, known, step := self.walk.Enter(err, mode)
	switch step {
	case errorwalk.Known:
		return known.retryable, known.transient
	case errorwalk.Cyclic:
		return false, false
	}
	defer func() { self.walk.Leave(entered, releaseRetryVerdict{retryable: retryable, transient: transient}) }()
	if standard, ok := crv4.StandardContextError(err); ok {
		err = standard
	}
	switch err.(type) {
	case *os.PathError, *os.LinkError, *TrailFatalError, *releaseObservedHard, *releaseObservedRefusal:
		return false, false
	}
	switch cause := err.(type) {
	case *releaseObservedNativeRead:
		return cause.retryable, cause.retryable
	case *releaseObservedNetworkRead:
		return cause.retryable, cause.retryable
	}
	if crv4.IsSubstrateReadTransportCause(err) {
		retryable := crv4.RetryableSubstrateReadTransportError(err)
		return retryable, retryable
	}
	if preparation {
		switch err {
		case errAttemptCutPending, errAttemptCutSnapshotStale, errAttemptSettlementSnapshotStale:
			return true, false
		}
	}
	if err == context.Canceled {
		return siblingCancellation, false
	}
	if err == context.DeadlineExceeded {
		return true, true
	}
	// A required read had no class token or bearer yet: the mint and the
	// runtime's sign-in are retried, so a later read may carry them.
	if err == errValidatorAPICredentialMissing {
		return true, true
	}
	if err == net.ErrClosed || err == syscall.ECONNRESET || err == syscall.ECONNREFUSED || err == syscall.EPIPE || err == syscall.ETIMEDOUT {
		return true, true
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		// A replica sibling canceled after another transport refusal may stop
		// at a decoder eof. It is neutral, never a reason to retry by itself.
		actualTransient := legacyText || transportOrigin
		return actualTransient || siblingCancellation, actualTransient
	}
	if err == gethrpc.ErrMissingBatchResponse {
		return transportOrigin, transportOrigin
	}
	switch cause := err.(type) {
	case *websocket.CloseError:
		switch cause.Code {
		case websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseAbnormalClosure,
			websocket.CloseInternalServerErr, websocket.CloseServiceRestart, websocket.CloseTryAgainLater:
			return true, true
		default:
			return false, false
		}
	case *url.Error:
		return self.classify(cause.Err, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: true, preparation: preparation})
	case *net.OpError:
		return self.classify(cause.Err, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: true, preparation: preparation})
	case *net.DNSError:
		if cause.IsNotFound {
			return false, false
		}
		if cause.UnwrapErr != nil {
			return self.classify(cause.UnwrapErr, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: true, preparation: false})
		}
		// The standard resolver can report a timeout without an underlying
		// error. Only this concrete nil-child result grants transport retry.
		retryable := cause.IsTimeout || cause.IsTemporary
		return retryable, retryable
	case *attemptStreamHttpReadError:
		if cause.interrupted {
			return true, true
		}
		return self.classify(cause.cause, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: true, preparation: preparation})
	case *chainRpcMissingResponseError:
		return self.classify(cause.cause, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: true, preparation: preparation})
	case *artifactUnavailable:
		// Its pending projection is not transport authority. Preserve only
		// the complete cause retained by this package's original reader.
		return self.classify(cause.cause, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: transportOrigin, preparation: preparation})
	case syscall.Errno:
		// Standard timeout/temporary errno values retain their taxonomy;
		// their Is method is not foreign matching authority.
		retryable := cause.Timeout() || cause.Temporary()
		return retryable, retryable
	case interface{ Is(error) bool }, interface{ As(any) bool }:
		return false, false
	}
	if status, ok := err.(*clientKeyObservationHttpStatusError); ok {
		// The reader never sends a second reservation after a 429, but the
		// refusal is load, so the owner's next attempt may try again.
		retryable := retryableClientKeyObservationHttpError(err) || status.status == http.StatusTooManyRequests
		return retryable, retryable
	}
	if status, ok := err.(*connect.HttpStatusError); ok {
		// An sdk API read (GET /key) answered by the api or its load balancer.
		// Only the transient status classes retry; the body grants nothing.
		retryable := status.StatusCode == http.StatusRequestTimeout || status.StatusCode == http.StatusTooEarly || status.StatusCode == http.StatusTooManyRequests || status.StatusCode >= 500 && status.StatusCode <= 599
		return retryable, retryable
	}
	if status, ok := err.(*attemptStreamHttpStatusError); ok {
		retryable := status.status == http.StatusRequestTimeout || status.status == http.StatusTooEarly || status.status == http.StatusTooManyRequests || status.status >= 500 && status.status <= 599
		return retryable, retryable
	}
	if status, ok := err.(*releaseHttpGetStatusError); ok {
		retryable := status.status == http.StatusRequestTimeout || status.status == http.StatusTooEarly || status.status == http.StatusTooManyRequests || status.status >= 500 && status.status <= 599
		return retryable, retryable
	}
	if publication, ok := err.(*attemptReplicaPublicationError); ok {
		// This owner's sibling cancellation is scoped to actual publication
		// transport. A preparation cut cannot borrow it as a neutral child.
		retryable, transient := self.classifyAll(publication.causes, releaseRetryMode{siblingCancellation: true, legacyText: legacyText, transportOrigin: transportOrigin, preparation: false})
		if preparation {
			return retryable && transient, transient
		}
		return retryable, transient
	}
	if incomplete, ok := err.(*attemptStreamHTTPIncompleteError); ok {
		if incomplete.cause != nil {
			return self.classify(incomplete.cause, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: true, preparation: false})
		}
		// Closing an owned sibling after another sibling times out can reach
		// this exact typed marker before the body observes cancellation. It is
		// neutral inside that owner; it cannot authorize a retry by itself.
		return siblingCancellation, false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return self.classifyAll(joined.Unwrap(), releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: transportOrigin, preparation: preparation})
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		cause := wrapped.Unwrap()
		if cause == nil {
			return false, false
		}
		return self.classify(cause, releaseRetryMode{siblingCancellation: siblingCancellation, legacyText: legacyText, transportOrigin: transportOrigin, preparation: preparation})
	}
	if netErr, ok := err.(net.Error); ok && (netErr.Timeout() || netErr.Temporary()) {
		return true, true
	}
	statusCode := 0
	switch httpErr := err.(type) {
	case gethrpc.HTTPError:
		statusCode = httpErr.StatusCode
	case *gethrpc.HTTPError:
		statusCode = httpErr.StatusCode
	}
	if statusCode != 0 {
		if statusCode >= http.StatusInternalServerError && statusCode <= 599 {
			return true, true
		}
		switch statusCode {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			return true, true
		}
		return false, false
	}
	if !legacyText {
		return false, false
	}
	message := strings.ToLower(err.Error())
	// Immutable publication uses a deliberately narrow error type at the
	// stream boundary. Preserve its exact-body and ETag failures as hard
	// errors, while allowing a bounded startup retry for transient 5xx
	// responses from either configured origin.
	const uploadStatusMarker = "attempt upload response status is "
	if index := strings.Index(message, uploadStatusMarker); index >= 0 {
		var status int
		if _, scanErr := fmt.Sscanf(message[index+len(uploadStatusMarker):], "%d", &status); scanErr == nil && status >= 500 && status <= 599 {
			return true, true
		}
	}
	for _, marker := range []string{
		"connection refused", "connection reset", "broken pipe", "unexpected eof",
		"upstream overloaded", "temporarily unavailable",
	} {
		if strings.Contains(message, marker) {
			return true, true
		}
	}
	return false, false
}

// Every joined original shares the same walk and must support the exact
// mode; a neutral sibling alone never establishes an actual transport failure.
func (self *releaseRetryClassification) classifyAll(causes []error, mode releaseRetryMode) (bool, bool) {
	if len(causes) == 0 || len(causes) > errorwalk.MaximumJoinWidth || self.leaf {
		return false, false
	}
	transient := false
	for _, cause := range causes {
		retryable, actualTransient := self.classify(cause, mode)
		if !retryable {
			return false, false
		}
		transient = transient || actualTransient
	}
	return true, transient
}

// Retries only the initial terminal publication. A failed stream leaves its
// exact durable closure in releaseRuntimeV2, so the next advance can resume
// the same publication without refolding measurements or changing signed
// inputs. Each retry uses a newly finalized snapshot and remains bounded by
// the same startup retry budget as the initial chain read.
func advanceInitialReleaseWithRetry(ctx context.Context, initial *ReleaseSnapshot, load releaseSnapshotLoader, advance func(context.Context, *ReleaseSnapshot) error, wait releaseSnapshotRetryWait) error {
	if ctx == nil || initial == nil || load == nil || advance == nil || wait == nil {
		return errors.New("initial release publication retry dependencies are incomplete")
	}
	snapshot := initial
	var lastErr error
	for attempt := 1; attempt <= releaseSnapshotStartupAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := advance(ctx, snapshot); err == nil {
			return nil
		} else {
			lastErr = err
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if !transientReleaseSnapshotError(err) {
				return err
			}
		}
		if attempt == releaseSnapshotStartupAttempts {
			break
		}
		if err := wait(ctx, releaseSnapshotRetryDelayForError(lastErr)); err != nil {
			return err
		}
		fresh, err := load(ctx)
		if err != nil {
			lastErr = err
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if !transientReleaseSnapshotError(err) {
				return err
			}
			continue
		}
		snapshot = fresh
	}
	return fmt.Errorf("initial release publication failed after %d transient attempts: %w", releaseSnapshotStartupAttempts, lastErr)
}

// Waits between bounded startup attempts while remaining interruptible.
func waitReleaseSnapshotRetry(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// Loads the first coherent finalized snapshot without turning a single public
// RPC capacity event into a supervised process restart.
func loadInitialReleaseSnapshot(ctx context.Context, load releaseSnapshotLoader, wait releaseSnapshotRetryWait) (*ReleaseSnapshot, error) {
	if ctx == nil || load == nil || wait == nil {
		return nil, errors.New("initial release snapshot retry dependencies are incomplete")
	}
	var lastErr error
	for attempt := 1; attempt <= releaseSnapshotStartupAttempts; attempt++ {
		snapshot, err := load(ctx)
		if err == nil {
			return snapshot, nil
		}
		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if !transientReleaseSnapshotError(err) {
			return nil, err
		}
		if attempt < releaseSnapshotStartupAttempts {
			if err := wait(ctx, releaseSnapshotRetryDelayForError(lastErr)); err != nil {
				return nil, err
			}
		}
	}
	return nil, fmt.Errorf("initial release snapshot failed after %d transient attempts: %w", releaseSnapshotStartupAttempts, lastErr)
}

// Replays the same immutable retained lineage after a transport timeout. Each
// attempt rechecks complete bytes, hashes, signatures and disk ownership;
// policy, identity and full-content integrity failures remain immediate.
func loadReleaseSteererV2WithRetry(ctx context.Context, load func() (*ReleaseSteerer, error), wait releaseSnapshotRetryWait) (*ReleaseSteerer, error) {
	if ctx == nil || load == nil || wait == nil {
		return nil, errors.New("release V2 startup replay dependencies are incomplete")
	}
	var lastErr error
	for attempt := 1; attempt <= releaseSnapshotStartupAttempts; attempt++ {
		steerer, err := load()
		if err == nil {
			return steerer, nil
		}
		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if !transientReleaseSnapshotError(err) {
			return nil, err
		}
		if attempt < releaseSnapshotStartupAttempts {
			if err := wait(ctx, releaseSnapshotRetryDelayForError(lastErr)); err != nil {
				return nil, err
			}
		}
	}
	return nil, fmt.Errorf("release V2 startup replay failed after %d transient attempts: %w", releaseSnapshotStartupAttempts, lastErr)
}

// releaseSeedAttemptInterval leaves 25% headroom below the server's locked
// per-minute hard cap and spaces every attempt (including idempotent retries)
// across all workers. Headroom absorbs fixed-window phase and process-restart
// overlap without weakening the server-side abuse bound.
func releaseSeedAttemptInterval(hardLimit int) (time.Duration, error) {
	if hardLimit <= 0 {
		return 0, errors.New("hard seed rate limit must be positive")
	}
	// floor(3*hardLimit/4), arranged without multiplication overflow.
	safeLimit := (hardLimit/4)*3 + (hardLimit%4)*3/4
	if safeLimit < 1 {
		safeLimit = 1
	}
	if int64(safeLimit) > int64(time.Minute) {
		return 0, errors.New("hard seed rate limit exceeds nanosecond pacing capacity")
	}
	divisor := time.Duration(safeLimit)
	interval := time.Minute / divisor
	if time.Minute%divisor != 0 {
		interval++
	}
	return interval, nil
}

func newReleaseAttemptBoundaryResolver(ctx context.Context, chain *ChainClient, cfg *ReleaseConfig) *cachedAttemptBoundaryResolver {
	return newCachedAttemptBoundaryResolverWithLifecycle(ctx, &chainAttemptBoundaryRPC{chain: chain, netuid: cfg.Netuid}, releaseNativeEndpointTimeout(cfg))
}

func loadReleaseAttemptState(cfg *ReleaseConfig, op OperatorConfig, validatorUID uint16) (*releaseAttemptState, error) {
	return loadReleaseAttemptStateWithObserver(cfg, op, validatorUID, nil)
}

// A call-local observer retains the actual acquired ledger for deterministic
// ownership tests. It cannot skip any production load or recovery operation.
func loadReleaseAttemptStateWithObserver(cfg *ReleaseConfig, op OperatorConfig, validatorUID uint16, ledgerOpened func(*AttemptLedger)) (state *releaseAttemptState, returnErr error) {
	seed, err := loadClientSeed(op.ClientKeySeedFile)
	if err != nil {
		return nil, fmt.Errorf("no_id %d client key: %w", op.NoID, err)
	}
	stats := NewStatsEngine(StatsConfig{
		AMin:             cfg.Policy.Verify.ReliabilityAMin,
		AlphaNumerator:   1,
		AlphaDenominator: 10,
		LatRefMillis:     4000,
	})
	if err := stats.Load(op.StateDir); err != nil {
		return nil, fmt.Errorf("no_id %d stats: %w", op.NoID, err)
	}
	ledger, err := NewAttemptLedger(op.StateDir, AttemptLedgerIdentity{
		DeploymentID: cfg.DeploymentID, ChainID: cfg.ChainID, GenesisHash: strings.ToLower(cfg.GenesisHash),
		Netuid: cfg.Netuid, ValidatorID: cfg.ValidatorID, ValidatorUID: validatorUID, NoID: op.NoID,
	}, ed25519.NewKeyFromSeed(seed))
	if err != nil {
		return nil, fmt.Errorf("no_id %d attempt ledger: %w", op.NoID, err)
	}
	transferred := false
	defer func() {
		if !transferred {
			returnErr = errors.Join(returnErr, releaseStageError(fmt.Sprintf("no_id %d refused attempt ledger shutdown", op.NoID), ledger.Close()))
		}
	}()
	if ledgerOpened != nil {
		ledgerOpened(ledger)
	}
	if err := stats.AttachAttemptLedger(ledger, op.StateDir); err != nil {
		return nil, fmt.Errorf("no_id %d attempt ledger recovery: %w", op.NoID, err)
	}
	store, err := NewProofStore(op.StateDir)
	if err != nil {
		return nil, fmt.Errorf("no_id %d proof projection: %w", op.NoID, err)
	}
	if err := store.ReconcileAttemptProofs(ledger); err != nil {
		return nil, fmt.Errorf("no_id %d proof projection reconciliation: %w", op.NoID, err)
	}
	transferred = true
	return &releaseAttemptState{stats: stats, ledger: ledger, store: store}, nil
}

func releasePriorSettlementBoundary(ctx context.Context, chain *ChainClient, snapshot *ReleaseSnapshot) (AttemptBoundary, error) {
	if ctx == nil || chain == nil || snapshot == nil || snapshot.Epoch == nil || !snapshot.Epoch.IsUint64() || snapshot.Epoch.Sign() == 0 {
		return AttemptBoundary{}, errors.New("cannot resolve the prior settlement boundary")
	}
	startBlock, err := chain.ReleaseEpochStartBlockAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, snapshot.Epoch)
	if err != nil {
		return AttemptBoundary{}, fmt.Errorf("current settlement start block: %w", err)
	}
	if startBlock == 0 {
		return AttemptBoundary{}, errors.New("current settlement start block is zero")
	}
	block := startBlock - 1
	hash, err := chain.BlockHashContext(ctx, block)
	if err != nil {
		return AttemptBoundary{}, fmt.Errorf("prior settlement terminal block: %w", err)
	}
	epoch, err := chainViewAtHashContext(ctx, chain, block, hash, chain.coordinator.PackCurrentEpoch(), chain.coordinator.UnpackCurrentEpoch)
	if err != nil {
		return AttemptBoundary{}, fmt.Errorf("prior settlement terminal epoch: %w", err)
	}
	if epoch == nil || !epoch.IsUint64() || epoch.Uint64() != snapshot.Epoch.Uint64()-1 {
		return AttemptBoundary{}, errors.New("prior settlement terminal block has the wrong epoch")
	}
	return AttemptBoundary{SettlementEpoch: epoch.Uint64(), EVMBlock: block, EVMBlockHash: attemptHex32(hash)}, nil
}

// Runtime startup shares one call path with deterministic identity-admission
// tests. Production has no observer and cannot bypass the same admission.
func startReleaseOperator(ctx context.Context, cfg *ReleaseConfig, op OperatorConfig, epochFn func() uint64, attemptResolver AttemptBoundaryResolver, attemptState *releaseAttemptState) (*releaseOperatorRuntime, error) {
	return startReleaseOperatorWithAdmission(ctx, cfg, op, epochFn, attemptResolver, attemptState, nil)
}

// A private synchronous observer exposes only the copied public key and may
// stop tests before API, JWT, strategy or transport ownership begins.
func startReleaseOperatorWithAdmission(ctx context.Context, cfg *ReleaseConfig, op OperatorConfig, epochFn func() uint64, attemptResolver AttemptBoundaryResolver, attemptState *releaseAttemptState, beforeRuntime func([32]byte) error) (*releaseOperatorRuntime, error) {
	if ctx == nil || cfg == nil || epochFn == nil || attemptResolver == nil || attemptState == nil || attemptState.stats == nil || attemptState.ledger == nil || attemptState.store == nil {
		return nil, fmt.Errorf("no_id %d prepared attempt state is incomplete", op.NoID)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stats, ledger := attemptState.stats, attemptState.ledger
	store := attemptState.store
	seedAttemptInterval, err := releaseSeedAttemptInterval(cfg.Policy.Verify.HardSeedPerMinutePerSource)
	if err != nil {
		return nil, fmt.Errorf("no_id %d seed pacing: %w", op.NoID, err)
	}
	seed, err := loadClientSeed(op.ClientKeySeedFile)
	if err != nil {
		return nil, fmt.Errorf("no_id %d client key: %w", op.NoID, err)
	}
	privateKey := ed25519.NewKeyFromSeed(seed)
	publicKey := privateKey.Public().(ed25519.PublicKey)
	if !bytes.Equal(publicKey, ledger.vpk) || validateAttemptLedgerIdentity(ledger.identity, publicKey) != nil {
		return nil, fmt.Errorf("no_id %d client key differs from prepared attempt ledger", op.NoID)
	}
	identity := ledger.identity
	if identity.DeploymentID != cfg.DeploymentID || identity.ChainID != cfg.ChainID || identity.GenesisHash != strings.ToLower(cfg.GenesisHash) ||
		identity.Netuid != cfg.Netuid || identity.ValidatorID != cfg.ValidatorID || identity.NoID != op.NoID {
		return nil, fmt.Errorf("no_id %d prepared attempt ledger identity differs from operator configuration", op.NoID)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if beforeRuntime != nil {
		var copiedPublicKey [32]byte
		copy(copiedPublicKey[:], publicKey)
		if err := beforeRuntime(copiedPublicKey); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	artifactReader, err := NewHTTPArtifactReader(op.APIURL, cfg.DeploymentID, cfg.Netuid)
	if err != nil {
		return nil, fmt.Errorf("no_id %d artifact reader: %w", op.NoID, err)
	}
	// An origin operator's runtime adopts the session the startup signed in
	// before its replay, and takes that sign-in as its first.
	strategy, api, signedIn := attemptState.startupSignIn.take(op.NoID)
	if api == nil {
		strategy, api = newReleaseOperatorAPI(ctx, op)
	}
	if isOwnerRecycleProductionConfig(cfg) {
		return newProductionReleaseOperator(ctx, cfg, op, epochFn, attemptResolver, attemptState, seed, privateKey, artifactReader, seedAttemptInterval, strategy, api, signedIn)
	}
	var byClientJWT string
	var clientID connect.Id
	if signedIn != nil && signedIn.token != "" {
		byClientJWT, clientID = signedIn.token, signedIn.clientID
	} else {
		byClientJWT, clientID, err = clientauth.LoadOrCreateClientJwt(ctx, api, op.NetworkJWTFile, op.ClientJWTFile, fmt.Sprintf("validator-%d no-%d release-1.0", cfg.ValidatorID, op.NoID))
	}
	if err != nil {
		closeErr := api.CloseAndWait(context.Background())
		strategy.Close()
		if clientauth.IsNetworkCredentialRejected(err) {
			err = fmt.Errorf("%w; sign in again and write a fresh network JWT to %s", err, op.NetworkJWTFile)
		}
		return nil, errors.Join(fmt.Errorf("no_id %d authentication: %w", op.NoID, err), releaseStageError("authentication API shutdown", closeErr))
	}

	upload, err := newReleaseAttemptUploadV2(ctx, op, cfg.EvidenceV2.Bounds, api.GetByJwt)
	if err != nil {
		closeErr := api.CloseAndWait(context.Background())
		strategy.Close()
		return nil, errors.Join(fmt.Errorf("no_id %d attempt upload: %w", op.NoID, err), releaseStageError("upload API shutdown", closeErr))
	}
	cancelled := atomic.Bool{}
	clientSettings := connect.DefaultClientSettings()
	clientSettings.ClientKeySeed = seed
	clientOOB := connect.NewApiOutOfBandControl(ctx, strategy, byClientJWT, op.APIURL)
	identityClient := connect.NewClient(ctx, clientID, clientOOB, clientSettings)
	instanceID := connect.NewId()
	platformTransport := connect.NewPlatformTransportWithDefaults(ctx, strategy, identityClient.RouteManager(), op.ConnectURL, &connect.ClientAuth{
		ByJwt: byClientJWT, InstanceId: instanceID, AppVersion: RequireVersion(),
	})
	transport := NewTunnelTransport(ctx, strategy, TunnelTransportConfig{ApiUrl: op.APIURL, ConnectUrl: op.ConnectURL, ByClientJwt: api.GetByJwt, SourceClientId: clientID, Clients: op.Concurrency})
	refreshSub := api.AddJwtRefreshListener(clientauth.JwtRefreshListenerFunc(func(jwt string) {
		if err := clientauth.WriteToken(op.ClientJWTFile, jwt); err != nil {
			releaseDiagnostic(ctx, "operator", "jwt_save_failed", 0, false, 0, releaseDiagnosticFacts{operatorId: op.NoID, operatorKnown: true, cause: releaseDiagnosticHardError})
			cancelled.Store(true)
			upload.close()
			transport.Close()
		}
		clientOOB.SetByJwt(jwt)
		platformTransport.SetAuth(&connect.ClientAuth{ByJwt: jwt, InstanceId: instanceID, AppVersion: RequireVersion()})
	}))
	logoutSub := api.AddAuthLogoutListener(clientauth.AuthLogoutListenerFunc(func() {
		upload.close()
		transport.Close()
		_ = clientauth.MarkRejected(op.ClientJWTFile, op.NetworkJWTFile)
		cancelled.Store(true)
	}))
	api.StartJwtRefresh()
	var closeOnce sync.Once
	var closeErr error
	closeResources := func() error {
		closeOnce.Do(func() {
			upload.close()
			closeErr = errors.Join(closeErr, releaseStageError("tunnel transport", transport.CloseAndWait(context.Background())))
			refreshSub.Close()
			logoutSub.Close()
			closeErr = errors.Join(closeErr, releaseStageError("platform transport", platformTransport.CloseAndWait(context.Background())))
			closeErr = errors.Join(closeErr, releaseStageError("identity client", identityClient.CloseAndWait(context.Background())))
			closeErr = errors.Join(closeErr, releaseStageError("out-of-band control", clientOOB.CloseAndWait(context.Background())))
			closeErr = errors.Join(closeErr, releaseStageError("API", api.CloseAndWait(context.Background())))
			strategy.Close()
		})
		return closeErr
	}

	requests, err := openReleaseProviderAttemptRequests(ctx, cfg, op, ledger, clientID, privateKey)
	if err != nil {
		return nil, errors.Join(err, closeResources())
	}
	closeConnection := closeResources
	closeResources = func() error { return errors.Join(closeConnection(), requests.Close()) }
	engine := NewTrailEngine(clientID, privateKey, transport, NewApiServerKeyRing(api), NewFindProvidersSeedPicker(api, clientID), stats, store, epochFn, TrailEngineConfig{
		M:                   cfg.Policy.Verify.TrailDepth,
		StepTimeout:         time.Duration(cfg.Policy.Verify.StepTimeoutSeconds) * time.Second,
		SeedAttemptInterval: seedAttemptInterval,
		AttemptLedger:       ledger, AttemptBoundaryResolver: attemptResolver, RequestJournal: requests,
	})
	keyHistoryReader, err := NewHTTPClientKeyHistoryReader(op.APIURL, func() string {
		if cancelled.Load() || ctx.Err() != nil {
			return ""
		}
		return api.GetByJwt()
	})
	if err != nil {
		return nil, errors.Join(err, closeResources())
	}
	measurement := &ReleaseMeasurementContext{
		NoID:             op.NoID,
		Stats:            stats,
		Artifacts:        artifactReader,
		ClientKeyHistory: keyHistoryReader,
		ClientKey: func(id connect.Id) ([32]byte, bool, error) {
			if cancelled.Load() {
				return [32]byte{}, false, errors.New("operator authentication is no longer valid")
			}
			sdkID, err := sdk.ParseId(id.String())
			if err != nil {
				return [32]byte{}, false, err
			}
			result, err := api.GetClientKeySyncWithContext(ctx, &sdk.GetClientKeyArgs{ClientId: sdkID})
			if err != nil {
				return [32]byte{}, false, err
			}
			if result == nil || len(result.PublicKey) != ed25519.PublicKeySize {
				return [32]byte{}, false, nil
			}
			var key [32]byte
			copy(key[:], result.PublicKey)
			return key, true, nil
		},
	}
	// while it holds a rate class token, every api request carries it and the
	// bearer, once the workers start (releaseOperatorAPIIdentity)
	var removeStartupIdentity func()
	if signedIn != nil {
		removeStartupIdentity = signedIn.removeIdentity
	}
	validatorIdentity, err := newReleaseValidatorAPIIdentity(ctx, op, func() string {
		if cancelled.Load() || ctx.Err() != nil {
			return ""
		}
		return api.GetByJwt()
	}, attemptState.uploadSource)
	if err != nil {
		return nil, errors.Join(err, closeResources())
	}
	apiIdentity := &releaseOperatorAPIIdentity{origin: op.APIURL, identity: validatorIdentity}
	closeWithIdentity := closeResources
	closeResources = func() error {
		apiIdentity.close()
		return closeWithIdentity()
	}
	return &releaseOperatorRuntime{
		measurement:           measurement,
		attemptUpload:         upload,
		attemptSource:         attemptState.uploadSource,
		attemptLedger:         ledger,
		stats:                 stats,
		engine:                engine,
		close:                 newReleaseOperatorClose(stats, op.StateDir, closeResources),
		apiIdentity:           apiIdentity,
		removeStartupIdentity: removeStartupIdentity,
	}, nil
}

// dialPinnedNative tries ordered release endpoints with an independent bound
// for each context-aware dial and immutable runtime authentication attempt.
func dialPinnedNative(ctx context.Context, cfg *ReleaseConfig) (*crv4.Chain, error) {
	if ctx == nil || cfg == nil {
		return nil, errors.New("pinned native dial context is incomplete")
	}
	var errs []error
	wantGenesis, _ := parseHash32("genesis_hash", cfg.GenesisHash)
	for _, endpoint := range cfg.Substrate {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		endpointCtx, cancel := context.WithTimeout(ctx, releaseNativeEndpointTimeout(cfg))
		chain, err := crv4.DialChainContext(endpointCtx, endpoint)
		if err != nil {
			cancel()
			errs = append(errs, fmt.Errorf("%s: %w", endpoint, err))
			continue
		}
		if chain.GenesisHash != typesHash(wantGenesis) {
			cancel()
			chain.API.Client.Close()
			errs = append(errs, fmt.Errorf("%s: genesis does not match release pin", endpoint))
			continue
		}
		if err := enableReleaseProvisionalRuntimeCompatibility(chain, cfg); err != nil {
			cancel()
			chain.API.Client.Close()
			errs = append(errs, fmt.Errorf("%s: provisional runtime authority: %w", endpoint, err))
			continue
		}
		// Only signed production configs reach here through read-only activation;
		// legacy and bootstrap configs keep their exact pins.
		if isOwnerRecycleProductionConfig(cfg) {
			if err := enableReleaseRuntimeSuccession(chain, cfg); err != nil {
				cancel()
				chain.API.Client.Close()
				errs = append(errs, fmt.Errorf("%s: runtime successor authority: %w", endpoint, err))
				continue
			}
		}
		if _, err := authenticatePinnedNativeRuntimeContext(endpointCtx, chain, cfg); err != nil {
			cancel()
			chain.API.Client.Close()
			errs = append(errs, fmt.Errorf("%s: runtime identity does not match release pin: %w", endpoint, err))
			continue
		}
		cancel()
		return chain, nil
	}
	return nil, fmt.Errorf("no pinned Substrate endpoint answered: %w", errors.Join(errs...))
}

func typesHash(value [32]byte) [32]byte { return value }

// RunRelease starts the production validator modules under a caller-owned
// lifecycle. CLIs and integration harnesses share this exact entry point.
func RunRelease(ctx context.Context, configPath string) (returnErr error) {
	return runReleaseWithActivationSetup(ctx, configPath, nil)
}

// Optional operational output cannot grant authority or change the configured
// protocol owner. A publisher failure never cancels validation or reconciliation.
func RunReleaseWithProgress(ctx context.Context, configPath, progressPath string) error {
	return runReleaseWithStartupAndProgressV2(ctx, configPath, nil, nil, nil, progressPath)
}

// An already pinned native gap bridge only admits its one missed-native edge;
// with a nil bridge this is exactly RunReleaseWithProgress.
func RunReleaseWithNativeGapBridge(ctx context.Context, configPath, progressPath string, bridge *ReleaseNativeGapBridge) error {
	return runReleaseWithStartupAndProgressV2(ctx, configPath, nil, nil, bridge, progressPath)
}

func runReleaseWithActivationSetup(ctx context.Context, configPath string, retainedSetup *ProvisionalActivationSetupV2) (returnErr error) {
	return runReleaseWithStartupV2(ctx, configPath, retainedSetup, nil)
}

func runReleaseWithStartupV2(ctx context.Context, configPath string, retainedSetup *ProvisionalActivationSetupV2, adoption *ReleaseHistoryAdoptionV2) (returnErr error) {
	return runReleaseWithStartupAndProgressV2(ctx, configPath, retainedSetup, adoption, nil, "")
}

// One optional publisher shares only the parent lifecycle, never its signer,
// stores or retry decisions. Its deferred close always joins the owned worker.
func runReleaseWithStartupAndProgressV2(ctx context.Context, configPath string, retainedSetup *ProvisionalActivationSetupV2, adoption *ReleaseHistoryAdoptionV2, bridge *ReleaseNativeGapBridge, progressPath string) (returnErr error) {
	if ctx == nil {
		return errors.New("release production lifecycle context is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := LoadReleaseConfig(configPath)
	if errors.Is(err, ErrReleaseEvidenceV2ActivationPending) && retainedSetup == nil && adoption == nil && bridge == nil {
		// The inputs are missing. The lifecycle allows run to finish an
		// activation that was prepared and published earlier once its epoch
		// has begun; it never signs, publishes or invents one. A signed schema 3
		// config reports ErrReleaseProductionActivationPending instead and is
		// never completed in place.
		fmt.Fprintf(os.Stderr, "validator: evidence_v2 inputs are not rendered; completing the pending activation\n")
		if completeErr := CompletePendingReleaseActivation(ctx, configPath, os.Stderr); completeErr != nil {
			return errors.Join(err, completeErr)
		}
		cfg, err = LoadReleaseConfig(configPath)
	}
	if err != nil {
		return err
	}
	if err := requireReleaseDurableReference(ctx, cfg); err != nil {
		return err
	}
	if adoption != nil {
		if retainedSetup != nil {
			return errors.New("strict history adoption cannot select provisional startup")
		}
		if err := adoption.configure(cfg, configPath); err != nil {
			return err
		}
	}
	// Edges this validator recorded itself join any pinned ones. Only a plain
	// production run has them; provisional and adopted history never reach this.
	if isOwnerRecycleProductionConfig(cfg) && retainedSetup == nil && adoption == nil {
		own, err := readReleaseNativeGapOwnEdges(cfg.StateDir)
		if err != nil {
			return err
		}
		if bridge, err = mergeReleaseNativeGapBridges(bridge, own); err != nil {
			return err
		}
	}
	if bridge != nil {
		if retainedSetup != nil || adoption != nil {
			return errors.New("native gap bridge cannot select provisional startup or history adoption")
		}
		if err := bridge.configure(cfg); err != nil {
			return err
		}
		// A v1 bridge prints exactly its one line; a v2 bridge prints each
		// earlier edge, then the last one, which alone can still be pending.
		edges := bridge.Edges()
		for _, edge := range edges[:len(edges)-1] {
			fmt.Fprintf(os.Stderr, "validator: native gap bridge edge from native epoch %d (%s) to the first intent at native epoch %d or later\n", edge.LastNativeEpoch, edge.LastArtifactHash, edge.FirstNativeEpoch)
		}
		last := edges[len(edges)-1]
		fmt.Fprintf(os.Stderr, "validator: native gap bridge from native epoch %d (%s) to the first intent at native epoch %d or later; release idles before it\n", last.LastNativeEpoch, last.LastArtifactHash, last.FirstNativeEpoch)
	}
	if retainedSetup != nil {
		if err := retainedSetup.validate(cfg, configPath); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "validator: provisional retained activation setup; final_acceptance=false; source_plan=%s handoff=%s\n", retainedSetup.SourcePlanHash, retainedSetup.contentHash)
	}
	closeStorage, err := retainReleaseDurableDirectories(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, closeStorage()) }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Replays under the configured replay roots, startup's included, remove
	// their fresh scratch child once it is closed.
	replayScratch := newReplayScratchRetirement(cfg, os.Stderr)
	ctx = withReplayScratchRetirement(ctx, replayScratch)
	ctx, diagnosticOwner, diagnosticErr := newReleaseDiagnostics(ctx, os.Stderr, time.Now)
	if diagnosticErr != nil {
		return diagnosticErr
	}
	defer func() {
		// Diagnostic cleanup cannot stop reconciliation or replace its result.
		// The owner retains close faults as unavailable and joins before return.
		err := diagnosticOwner.close()
		if hooks, ok := ctx.Value(releaseDiagnosticHooksKey{}).(releaseDiagnosticHooks); ok && hooks.afterClose != nil {
			hooks.afterClose(diagnosticOwner, err)
		}
	}()
	ctx = withProductionReceiptCacheDiagnostic(ctx, func(value productionReceiptCacheObservation) {
		var stage uint8
		switch value.stage {
		case productionReceiptCacheRead:
			stage = 1
		case productionReceiptCacheWrite:
			stage = 2
		}
		releaseDiagnostic(ctx, "steering", "receipt_cache_disabled", value.nativeEpoch, true, 0, releaseDiagnosticFacts{phase: productionReadReceipt, cacheStage: stage})
	})
	if hooks, ok := ctx.Value(releaseDiagnosticHooksKey{}).(releaseDiagnosticHooks); ok && hooks.afterCreate != nil {
		hooks.afterCreate(ctx, diagnosticOwner)
	}
	progress, progressErr := newReleaseProgress(ctx, cfg, progressPath)
	if progressErr != nil {
		releaseDiagnostic(ctx, "progress", "publisher_disabled_configuration", 0, false, 0)
	}
	defer progress.close()

	if isOwnerRecycleProductionConfig(cfg) {
		if _, err := RetainOwnerRecycleApproval(ctx, cfg); err != nil {
			return err
		}
	}
	hotkeySeed, err := crv4.LoadSeedFile(cfg.HotkeySeedFile)
	if err != nil {
		return fmt.Errorf("production hotkey seed: %w", err)
	}
	hotkey, err := crv4.KeypairFromSeed(hotkeySeed)
	if err != nil {
		return err
	}
	if isOwnerRecycleProductionConfig(cfg) {
		approval, err := ownerRecycleProductionApproval(cfg)
		if err != nil || hotkey.PublicKey() != approval.Approval.ValidatorHotkey {
			return errors.Join(errors.New("owner-recycle production hotkey differs from independent approval"), err)
		}
	}
	production := isOwnerRecycleProductionConfig(cfg)
	// Verified startup work outlives a failed stage attempt and serves the
	// live service, so a retry resumes instead of starting from nothing.
	var verified *releaseStartupVerified
	if production {
		verified = newReleaseStartupVerified()
		ctx = withReleaseStartupVerified(ctx, verified)
		ctx = withReleaseCutReplayMemo(ctx, newReleaseCutReplayMemo())
		defer func() {
			if err := verified.flush(); err != nil {
				fmt.Fprintf(os.Stderr, "validator: startup verified progress record not written: %v\n", err)
			}
		}()
	}
	startupStage := func(stage string, operation func(context.Context) error) error {
		progress.observeStartupStage(stage)
		if production {
			return awaitProductionStartupStage(ctx, cfg, progress, stage, operation)
		}
		return operation(ctx)
	}
	var chain *ChainClient
	defer func() {
		if chain != nil {
			chain.Close()
		}
	}()
	if err := startupStage("EVM identity", func(attempt context.Context) error {
		if chain != nil {
			chain.Close()
		}
		var err error
		chain, err = DialReleaseChainContext(attempt, cfg.RPC, common.HexToAddress(cfg.Coordinator))
		return err
	}); err != nil {
		return err
	}
	var native *crv4.Chain
	defer func() {
		if native != nil {
			native.API.Client.Close()
		}
	}()
	if err := startupStage("native identity", func(attempt context.Context) error {
		if native != nil {
			native.API.Client.Close()
		}
		var err error
		if production {
			native, err = dialProductionNativeHistory(attempt, cfg)
		} else {
			native, err = dialPinnedNative(attempt, cfg)
		}
		return err
	}); err != nil {
		return err
	}
	// The hotkey's weight age is read from here on, through the hour-long
	// history replay below. Its private view is copied while this goroutine
	// still owns native alone, and the reader joins before native closes.
	stopWeights := startReleaseWeightsObserver(ctx, progress, releaseNativeWeightsReader(cfg, *native, hotkey.PublicKey()))
	defer stopWeights()

	var settlementEpoch atomic.Uint64
	var snapshot *ReleaseSnapshot
	var activationInputs []releaseEvidenceV2ActivationInput
	if production {
		// Historical signatures and pinned chain observations can reopen old
		// liability without asking current preparation for permission first.
		err = startupStage("activation history", func(attempt context.Context) error {
			var err error
			activationInputs, err = loadReleaseEvidenceV2ActivationInputsWithRetainedSetup(attempt, cfg, chain, native, hotkey.PublicKey(), nil)
			return err
		})
		if err != nil {
			return fmt.Errorf("reserved upload activation startup: %w", err)
		}
	} else {
		snapshot, err = loadInitialReleaseSnapshot(ctx, chain.ReleaseSnapshotContext, waitReleaseSnapshotRetry)
		if err != nil {
			return err
		}
		settlementEpoch.Store(snapshot.Epoch.Uint64())
		if retainedSetup != nil {
			activationInputs, err = loadReleaseEvidenceV2ActivationInputsWithRetainedSetup(ctx, cfg, chain, native, hotkey.PublicKey(), retainedSetup)
			if err != nil {
				return fmt.Errorf("reserved upload activation startup: %w", err)
			}
		}
		var validatorUID uint16
		var found bool
		if retainedSetup != nil {
			validatorUID, found, err = findProvisionalValidatorUIDAtHashContext(ctx, chain, snapshot, cfg.Netuid, hotkey.PublicKey(), activationInputs)
		} else {
			validatorUID, found, err = chain.FindUidByHotkeyAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, cfg.Netuid, hotkey.PublicKey())
		}
		if err != nil || !found {
			return fmt.Errorf("release validator hotkey has no UID at finalized EVM block %d: %w", snapshot.BlockNumber, err)
		}
		if _, err := authenticateReleaseValidatorStakeContext(ctx, native, cfg, hotkey.PublicKey(), validatorUID); err != nil {
			return err
		}
		if retainedSetup == nil {
			activationInputs, err = loadReleaseEvidenceV2ActivationInputsWithRetainedSetup(ctx, cfg, chain, native, hotkey.PublicKey(), nil)
			if err != nil {
				return fmt.Errorf("reserved upload activation startup: %w", err)
			}
		}
	}
	// A single configured operator's own server holds the only public evidence
	// replica; otherwise the first two configured operators hold copies.
	origins, err := releaseEvidenceV2ConfiguredOrigins(cfg)
	if err != nil {
		return err
	}
	if _, err := newReleaseEvidenceV2StartupReaders(origins, cfg.EvidenceV2.Bounds.Cut); err != nil {
		return err
	}
	var serverKeys map[uint64]map[byte]ed25519.PublicKey
	if err := startupStage("server-key history", func(attempt context.Context) error {
		var err error
		serverKeys, err = readReleaseServerKeysV2(attempt, cfg)
		return err
	}); err != nil {
		return fmt.Errorf("release V2 server-key startup: %w", err)
	}
	if production && releaseStartupVerifiedPersistenceFrom(ctx) {
		if authority, err := releaseStartupVerifiedAuthorityFor(cfg, hotkey.PublicKey(), serverKeys); retainedSetup != nil || adoption != nil || err != nil {
			fmt.Fprintf(os.Stderr, "validator: startup verified progress is not kept for this run: %v\n", errors.Join(err, errors.New("only a plain production history keeps it")))
		} else {
			verified.enableRecord(cfg.StateDir, hotkey, authority, os.Stderr)
		}
	}
	// The replay reads the attempt objects at the origins, which answer only
	// signed-in validators once their reads close (owner decisions 51 and 55,
	// 2026-12-12; docs/ATTEMPT-READS-SIGN-IN.md §1). Each origin operator's
	// session signs in here, and passes to its runtime after the replay.
	signIns := map[uint64]*releaseStartupSignIn{}
	defer func() {
		for _, signIn := range signIns {
			returnErr = errors.Join(returnErr, signIn.close())
		}
	}()
	var replayLocal bool
	var replayLocalNoID uint64
	if err := startupStage("API sign-in", func(attempt context.Context) error {
		var err error
		replayLocal, replayLocalNoID, err = signInReleaseStartupOrigins(ctx, attempt, cfg, origins, activationInputs, signIns)
		return err
	}); err != nil {
		return fmt.Errorf("release V2 api sign-in startup: %w", err)
	}
	if replayLocal {
		// An origin's sign-in needs the operator: the replay admits local
		// bytes, and that operator's runtime latches as before.
		releaseDiagnostic(ctx, "startup", "startup_replay_local", 0, false, 0, releaseDiagnosticFacts{operatorId: replayLocalNoID, operatorKnown: true, cause: releaseDiagnosticHardError})
	}
	var disk *releaseEvidenceV2DiskState
	defer func() {
		cancel()
		if disk != nil {
			returnErr = errors.Join(returnErr, disk.close())
		}
	}()
	var runtimeV2 *releaseRuntimeV2
	if err := startupStage("disk and intent history", func(attempt context.Context) error {
		// A failed semantic attempt closes the old disk census before a new
		// dormant image is acquired. Its durable journals remain untouched.
		if disk != nil {
			if err := disk.close(); err != nil {
				return err
			}
			disk = nil
		}
		var err error
		disk, err = openReleaseEvidenceV2DiskState(attempt, cfg, activationInputs, serverKeys)
		if err != nil {
			return fmt.Errorf("release V2 disk startup: %w", err)
		}
		runtimeV2, err = newReleaseRuntimeV2(withReleaseStartupLocalReplay(attempt, replayLocal), cfg, chain, native, hotkey, activationInputs, serverKeys, origins, disk)
		if err != nil {
			return errors.Join(err, disk.close())
		}
		return nil
	}); err != nil {
		return fmt.Errorf("release V2 semantic startup: %w", err)
	}
	// Each session passes to its runtime. The startup's identities keep
	// serving every startup read, through "native retained owner"; the
	// runtimes' replace them when the workers start.
	for noID, signIn := range signIns {
		if state := disk.states[noID]; state != nil {
			state.startupSignIn = signIn
		}
	}
	if err := verified.flush(); err != nil {
		fmt.Fprintf(os.Stderr, "validator: startup verified progress record not written: %v\n", err)
	}
	// Bounded startup has closed all temporary replay/reference owners. The
	// completed runtime now belongs to the enclosing service, not that attempt.
	runtimeV2.ctx = ctx
	runtimeV2.progress = progress
	if production {
		epoch, err := runtimeV2.authenticatedStartupEpoch()
		if err != nil {
			return err
		}
		settlementEpoch.Store(epoch)
	}
	progress.observeSettlement(progress.nextSequence(), runtimeV2.progressSettlement(settlementEpoch.Load()), nil)
	attemptBoundaryResolver := newReleaseAttemptBoundaryResolver(ctx, chain, cfg)
	defer attemptBoundaryResolver.close()
	runtimeV2.publishEpoch = func(epoch uint64) {
		attemptBoundaryResolver.invalidateLatest()
		settlementEpoch.Store(epoch)
	}

	var runtimes []*releaseOperatorRuntime
	workersOwnResources := false
	defer func() {
		if !workersOwnResources {
			cancel()
			for _, runtime := range runtimes {
				returnErr = errors.Join(returnErr, runtime.close())
			}
		}
	}()
	for _, op := range cfg.Operators {
		runtime, err := startReleaseOperator(ctx, cfg, op, settlementEpoch.Load, attemptBoundaryResolver.Resolve, disk.states[op.NoID])
		if err != nil {
			return err
		}
		runtimes = append(runtimes, runtime)
	}
	if err := runtimeV2.attach(runtimes); err != nil {
		return err
	}
	measurements := make([]*ReleaseMeasurementContext, len(runtimes))
	for index, runtime := range runtimes {
		measurements[index] = runtime.measurement
	}
	var steerer *ReleaseSteerer
	if production {
		err = startupStage("native retained owner", func(attempt context.Context) error {
			var err error
			steerer, err = newReleaseSteererV2Context(attempt, cfg, chain, native, hotkey, measurements, runtimeV2)
			return err
		})
	} else {
		steerer, err = loadReleaseSteererV2WithRetry(ctx, func() (*ReleaseSteerer, error) {
			return newReleaseSteererV2(cfg, chain, native, hotkey, measurements, runtimeV2)
		}, waitReleaseSnapshotRetry)
	}
	if err != nil {
		return fmt.Errorf("release V2 native startup: %w", err)
	}
	// Each tempo's head summary goes to every configured operator over its
	// attempt-upload session, off the steering path (head-summary-v1).
	headSummary := newReleaseHeadSummaryUploader(ctx, cfg, hotkey, runtimes)
	defer headSummary.close()
	steerer.headSummary = headSummary
	if production {
		fmt.Fprintf(os.Stderr, "validator: startup reused %d already verified history units\n", verified.skippedUnits())
		if err := verified.flush(); err != nil {
			fmt.Fprintf(os.Stderr, "validator: startup verified progress record not written: %v\n", err)
		}
		go verified.flushUntilDone(ctx, os.Stderr)
	}
	if !production {
		if err := advanceInitialReleaseWithRetry(ctx, snapshot, chain.ReleaseSnapshotContext, runtimeV2.advance, waitReleaseSnapshotRetry); err != nil {
			return fmt.Errorf("release V2 initial terminal publication: %w", err)
		}
	}
	// The audit starts only after the runtime confirmed the settlement_v2
	// contracts in its first advance.
	ledgerAudit, err := newReleaseSettlementV2Audit(ctx, cfg, chain, runtimeV2.settlementV2Confirmed)
	if err != nil {
		return fmt.Errorf("settlement v2 ledger audit startup: %w", err)
	}
	// The workers start now. A runtime whose session is already admitted
	// (outside production) takes over from the startup's identity at once; a
	// production runtime does when owner.run admits its session.
	for _, runtime := range runtimes {
		if runtime.authentication != nil {
			continue
		}
		if runtime.removeStartupIdentity != nil {
			runtime.removeStartupIdentity()
		}
		if err := runtime.apiIdentity.install(); err != nil {
			return err
		}
	}
	workersOwnResources = true
	// Children earlier processes left go to a slow background sweep that
	// starts after startup and never blocks steering. It ends with this run.
	sweepCtx, stopSweep := context.WithCancel(ctx)
	sweepDone := replayScratch.start(sweepCtx)
	defer func() {
		stopSweep()
		<-sweepDone
	}()
	var trailReady <-chan struct{}
	if production {
		trailReady = runtimeV2.preparation.ready
	}
	return runReleaseOperatorWorkers(ctx, cancel, cfg, runtimes, releaseRuntimeOperations{
		providerRequests: runtimeV2.runProviderRequestPublications,
		refresh: func(ctx context.Context) error {
			if production {
				return steerer.runProductionPreparationAndRefresh(ctx)
			}
			return runReleaseSettlementRefresh(ctx, time.Duration(cfg.PollSeconds)*time.Second, chain.ReleaseSnapshotContext, runtimeV2.advance, func(*ReleaseSnapshot) {}, waitReleaseSnapshotRetry)
		},
		ledgerAudit: ledgerAudit.worker(),
		newSteerer: func([]*ReleaseMeasurementContext) (releaseSteererRunner, error) {
			return steerer, nil
		},
		running: func() {
			releaseDiagnostic(ctx, "runtime", "runtime_active", 0, false, 0)
			progress.observeStartupComplete()
		},
		trailReady: trailReady,
	})
}

func runReleaseConfig(configPath, progressPath string, reference durablevolume.Reference, ledger SettlementV2RuntimeOptions, bridge *ReleaseNativeGapBridge, keepVerified bool) {
	ctx := WithSettlementV2RuntimeOptions(context.Background(), ledger)
	if reference.Path != "" || reference.Sha256 != "" {
		ctx = durablevolume.WithReference(ctx, reference)
	}
	if keepVerified {
		ctx = withReleaseStartupVerifiedPersistence(ctx)
	}
	event := connect.NewEventWithContext(ctx)
	event.SetOnSignals(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM)
	if err := releaseProcessError(event.Ctx(), RunReleaseWithNativeGapBridge(event.Ctx(), configPath, progressPath, bridge)); err != nil {
		panic(err)
	}
}
