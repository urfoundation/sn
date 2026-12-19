//go:build linux || darwin

package validator

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urnetwork/connect/v2026"
)

// This pre-Prepared commitment has no signed extrinsic, envelope or intent
// fields. Exact canonical measurement bytes already include every source
// observation/cut hash; length framing and a fixed domain prevent ambiguity.
func releaseNativeSourceHashV2(measurement []byte) [32]byte {
	data := []byte("urnetwork-validator-native-source-commitment-v2\x00")
	data = binary.LittleEndian.AppendUint64(data, uint64(len(measurement)))
	return sha256.Sum256(append(data, measurement...))
}

func releaseRuntimeIdentityV2(cfg *ReleaseConfig) crv4.RuntimeArtifactIdentity {
	return crv4.RuntimeArtifactIdentity{Version: crv4.RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: cfg.RuntimeSpec, TransactionVersion: cfg.TransactionVersion, StateVersion: cfg.StateVersion}, CodeHash: cfg.RuntimeCodeHash, MetadataHash: cfg.RuntimeMetadataHash}
}

// Semantic startup checks the reverse source link before exposing any live
// workers. Exact head math is subsequently replayed by the V2 intent store;
// this boundary proves native byte identity, finality and real signer authority.
func authenticateReleaseNativeSourceReferenceV2(ctx context.Context, native *crv4.Chain, cfg *ReleaseConfig, intent *SteeringIntent, artifact *ReleaseMeasurementArtifact) error {
	lifecycleCfg := cfg
	var err error
	cfg, err = productionConfigForIntent(cfg, intent)
	if err != nil {
		return err
	}
	if ctx == nil || native == nil || cfg == nil || intent == nil || intent.Prepared == nil || artifact == nil || artifact.Schema != ReleaseMeasurementSchemaV2 {
		return errors.New("V2 native source reference owner is incomplete")
	}
	encoded, err := canonicalReleaseMeasurementBytes(artifact)
	if err != nil {
		return err
	}
	prepared := intent.Prepared
	sourceHash, err := releaseIntentNativeSourceHash(ctx, encoded, intent)
	if err != nil {
		return err
	}
	if prepared.SourceCommitment == nil || prepared.SourceCommitment.Hash != releaseHex32(sourceHash) || !releaseBlockAtOrBefore(artifact.NativeSnapshotBlock, artifact.NativeSnapshotHash, prepared.PreparedAtBlock, prepared.PreparedAtBlockHash) {
		return errors.New("V2 native source does not commit its exact pre-Prepared artifact")
	}
	own := *native
	hash, err := types.NewHashFromHexString(prepared.PreparedAtBlockHash)
	if err != nil {
		return err
	}
	authenticateSource := authenticateHistoricalNativeRuntimeAtContext
	if isOwnerRecycleProductionConfig(cfg) && intent.FinalizedBlock != 0 {
		authenticateSource = authenticateProductionSourceRuntimeAtContext
	}
	if err := authenticateSource(ctx, &own, cfg, hash); err != nil {
		return err
	}
	if err := own.ValidatePreparedSource(prepared); err != nil {
		return err
	}
	hotkey, err := canonicalAttemptHex32("V2 source signer", prepared.HotkeyHex, false)
	if err != nil {
		return err
	}
	allowed, err := releaseHistoricalRuntimeArtifactsAt(cfg, prepared.PreparedAtBlock)
	if err != nil {
		return err
	}
	observed, err := crv4.ReadValidatorScheduleAtContext(ctx, &own, crv4.ValidatorScheduleQuery{GenesisHash: own.GenesisHash, BlockHash: hash, BlockNumber: prepared.PreparedAtBlock, Netuid: cfg.Netuid, Hotkey: hotkey, MaximumSubnetUIDs: releaseNativeValidatorMaximumUIDs}, allowed...)
	matches := observed.Stake.MeetsNonSelfStakeAndPermit() && observed.SubnetEpochIndex == intent.SubnetEpoch && observed.Stake.Identity.UID == intent.SelfUID
	if err := releaseRpcObservationError(err, matches, errors.New("V2 prepared signer lacks actual canonical native schedule/eligibility")); err != nil {
		return err
	}
	if intent.FinalizedBlock == 0 {
		return ctx.Err()
	}
	blockHash, err := types.NewHashFromHexString(intent.FinalizedBlockHash)
	if err != nil {
		return err
	}
	txHash, err := types.NewHashFromHexString(prepared.ExtrinsicHash)
	if err != nil {
		return err
	}
	// The signed source keeps its original authority. Its eventual receipt is
	// a distinct historical read and may belong to a later approved window.
	if isOwnerRecycleProductionConfig(lifecycleCfg) {
		return authenticateProductionFinalizedSourceContext(ctx, &own, lifecycleCfg, prepared,
			&crv4.FinalizedExtrinsic{ExtrinsicHash: txHash, BlockHash: blockHash, BlockNumber: intent.FinalizedBlock})
	}
	if err := authenticateHistoricalNativeRuntimeAtContext(ctx, &own, lifecycleCfg, blockHash); err != nil {
		return err
	}
	return own.VerifyFinalizedSourceContext(ctx, prepared, &crv4.FinalizedExtrinsic{ExtrinsicHash: txHash, BlockHash: blockHash, BlockNumber: intent.FinalizedBlock})
}

func newReleaseSteererV2(cfg *ReleaseConfig, chain *ChainClient, native *crv4.Chain, hotkey *crv4.Keypair, contexts []*ReleaseMeasurementContext, runtime *releaseRuntimeV2) (*ReleaseSteerer, error) {
	var ctx context.Context
	if runtime != nil {
		ctx = runtime.ctx
	}
	return newReleaseSteererV2Context(ctx, cfg, chain, native, hotkey, contexts, runtime)
}

// Startup reads have a bounded context while the completed steerer retains its
// enclosing runtime lifecycle. Canceling a successful startup attempt cannot
// cancel the service or remove the predecessor proof's read budget.
func newReleaseSteererV2Context(ctx context.Context, cfg *ReleaseConfig, chain *ChainClient, native *crv4.Chain, hotkey *crv4.Keypair, contexts []*ReleaseMeasurementContext, runtime *releaseRuntimeV2) (*ReleaseSteerer, error) {
	if err := ownerRecycleProductionBoundary(cfg); err != nil {
		return nil, err
	}
	if ctx == nil || cfg == nil || chain == nil || !chain.release || native == nil || hotkey == nil || runtime == nil || runtime.ctx == nil || runtime.hotkey == nil || runtime.native != native || runtime.chain != chain || runtime.hotkey.PublicKey() != hotkey.PublicKey() {
		return nil, errors.New("V2 steerer requires its actual authenticated production root")
	}
	if !reflect.DeepEqual(*cfg, runtime.cfg) {
		return nil, errors.New("V2 steerer configuration differs from its authenticated startup owner")
	}
	ownedCfg := runtime.cfg
	byNo := make(map[uint64]*ReleaseMeasurementContext, len(contexts))
	for _, measurement := range contexts {
		if measurement == nil || measurement.NoID == 0 || measurement.Stats == nil || measurement.ClientKey == nil || measurement.ClientKeyHistory == nil {
			return nil, errors.New("V2 measurement context lacks actual key-history/Stats ownership")
		}
		if _, ok := measurement.Artifacts.(*HTTPArtifactReader); !ok {
			return nil, errors.New("V2 measurement requires the concrete bounded operator HTTP reader")
		}
		if byNo[measurement.NoID] != nil {
			return nil, errors.New("V2 measurement operator is duplicated")
		}
		copy := *measurement
		byNo[measurement.NoID] = &copy
	}
	operators := make(map[uint64]OperatorConfig, len(cfg.Operators))
	for _, operator := range ownedCfg.Operators {
		if byNo[operator.NoID] == nil {
			return nil, errors.New("V2 measurement configured census differs")
		}
		operators[operator.NoID] = operator
	}
	if len(byNo) != len(operators) {
		return nil, errors.New("V2 measurement context census differs")
	}
	intents, err := newReleaseIntentStoreV2(runtime)
	if err != nil {
		return nil, err
	}
	if _, err := intents.currentV2(ctx); err != nil {
		return nil, err
	}
	ema, err := NewHeadEMAStoreV2(ctx, ownedCfg.StateDir, ownedCfg.EvidenceV2.Bounds.HeadEMA)
	if err != nil {
		return nil, err
	}
	ema.v2.provisionalEpochGaps = runtime.history != nil && runtime.history.retainedStartup && provisionalClosedNativeInputEnabled(&ownedCfg)
	ema.v2.historyAdoption = runtime.history.historyAdoption
	ema.v2.nativeGapBridge = runtime.history.nativeGapBridge
	amendments, err := newReleaseAmendments(&ownedCfg)
	if err != nil {
		return nil, err
	}
	self := &ReleaseSteerer{cfg: &ownedCfg, chain: chain, native: native, hotkey: runtime.hotkey, contexts: byNo, operators: operators, intents: intents, headEMA: ema, runtimeV2: runtime, settlementV2: releaseSettlementV2Addresses(&ownedCfg), depositPrices: newReleaseDepositPrices(&ownedCfg), amendments: amendments, depositUsageMemo: newReleaseDepositUsageMemo(), applicationHistory: newProductionApplicationHistoryMemo()}
	if err := requireReleaseEvidenceV2Runtime(self); err != nil {
		return nil, err
	}
	self.sourceRolePredecessorV2, err = authenticateReleaseSourceRolePredecessorV2(ctx, &ownedCfg, native, self.hotkey.PublicKey())
	if err != nil {
		return nil, err
	}
	self.restoreReceipt, err = loadValidatorRestoreReceipt(&ownedCfg)
	if err != nil {
		return nil, err
	}
	return self, nil
}

// Startup and submission require the same concrete V2 disk, source, session
// and intent owners. A lost V2 owner cannot select the legacy submission path.
func requireReleaseEvidenceV2Runtime(self *ReleaseSteerer) error {
	if self == nil || self.cfg == nil || self.runtimeV2 == nil || self.intents == nil || self.intents.v2 == nil || self.intents.v2.runtime != self.runtimeV2 || self.headEMA == nil {
		return errors.New("V2 production startup and submission ownership is incomplete; legacy fallback is forbidden")
	}
	runtime := self.runtimeV2
	if runtime.ctx == nil || runtime.history == nil || runtime.disk == nil || runtime.gate == nil || runtime.hotkey == nil || runtime.native == nil || runtime.chain == nil || !runtime.chain.release || self.hotkey != runtime.hotkey || self.native != runtime.native || self.chain != runtime.chain {
		return errors.New("V2 production chain or semantic startup owner differs")
	}
	if isOwnerRecycleProductionConfig(self.cfg) && (runtime.preparation == nil || runtime.preparation.requested == nil || runtime.preparation.ready == nil) {
		return errors.New("V2 production fresh preparation ownership is absent")
	}
	if err := runtime.ctx.Err(); err != nil {
		return err
	}
	if !reflect.DeepEqual(*self.cfg, runtime.cfg) {
		return errors.New("V2 production configuration differs from its authenticated startup owner")
	}
	if err := self.cfg.Validate(); err != nil {
		return err
	}
	if len(self.contexts) != len(runtime.cfg.Operators) || len(self.operators) != len(runtime.cfg.Operators) || len(runtime.runtimes) != len(runtime.cfg.Operators) || len(runtime.sources) != len(runtime.cfg.Operators) {
		return errors.New("V2 production operator ownership census differs")
	}
	for _, operator := range runtime.cfg.Operators {
		measurement, state := self.contexts[operator.NoID], runtime.disk.states[operator.NoID]
		if measurement == nil || measurement.NoID != operator.NoID || state == nil || measurement.Stats != state.stats || measurement.ClientKey == nil || measurement.ClientKeyHistory == nil || self.operators[operator.NoID] != operator {
			return errors.New("V2 production measurement differs from its actual disk or client-key owner")
		}
		reader, ok := measurement.Artifacts.(*HTTPArtifactReader)
		if !ok || reader == nil || reader.baseURL == nil || reader.baseURL.String() != operator.APIURL || reader.deploymentID != self.cfg.DeploymentID || reader.netuid != self.cfg.Netuid {
			return errors.New("V2 production artifact reader differs from its configured source")
		}
	}
	if isOwnerRecycleProductionConfig(self.cfg) {
		return validateReleaseReservedAttemptCensusOwnershipV2(self.cfg, runtime.origins, runtime.runtimes)
	}
	_, err := releaseReservedAttemptCensusReplicasV2(self.cfg, runtime.origins, runtime.runtimes)
	return err
}

// Each fixed provider key comes from the same independently observed binding
// projection used by head assembly; inactive/stale/local-key mismatches never
// acquire a current key merely because an attempt carries one.
func installReleaseBindingKeysV2(ctx context.Context, artifact *ReleaseMeasurementArtifact, options *ReleaseMeasurementV2Options) error {
	providers := make(map[uint64]map[connect.Id]bool, len(artifact.Inputs))
	for _, input := range artifact.Inputs {
		known, err := admitReleaseMeasurementV2ProviderCensus(ctx, input, options.Operators[input.NoID])
		if err != nil {
			return err
		}
		providers[input.NoID] = known
	}
	_, bound, _, _, active, err := releaseMeasurementBindingObservations(artifact, providers)
	if err != nil {
		return err
	}
	for _, input := range artifact.Inputs {
		operator := options.Operators[input.NoID]
		operator.Measurement.CurrentBindingKVs = make(map[connect.Id]FleetScoreKey, len(bound[input.NoID]))
		for id := range bound[input.NoID] {
			operator.Measurement.CurrentBindingKVs[id] = active[fmt.Sprintf("%020d:%s", input.NoID, id)]
		}
		options.Operators[input.NoID] = operator
	}
	return ctx.Err()
}

func (self *ReleaseSteerer) restoreHeadEmaV2(ctx context.Context, intent *SteeringIntent) error {
	if intent == nil {
		return nil
	}
	artifact, _, err := self.intents.measurementArtifactV2(ctx, intent)
	if err != nil {
		return err
	}
	if err := self.runtimeV2.publishDepositAuditV2(ctx, artifact); err != nil {
		return err
	}
	return self.headEMA.CommitForEpochV2(ctx, artifact.SubnetEpoch, artifact.HeadEMA, artifact.Policy.Steering.HeadScoreEMA)
}

const releaseSourceRoleMirrorV2Rejection = "validator source hotkey has an existing fleet commitment mirror or malformed role response"

// The metadata slot is not shared with a fleet signing identity. A coordinator
// mirror rejects the role unless it is an exact copy of this hotkey's own
// native write; an occupied native slot is allowed only when it equals a
// separately authenticated finalized validator source intent.
func (self *ReleaseSteerer) checkSourceRoleV2(ctx context.Context, snapshot *ReleaseSnapshot, nativeHash types.Hash, previous *SteeringIntent) error {
	data := self.chain.coordinator.PackMirroredCommitments(self.hotkey.PublicKey())
	raw, err := self.chain.ethCallAtHashContext(ctx, common.HexToAddress(self.cfg.Coordinator), data, snapshot.BlockNumber, snapshot.BlockHash)
	if err != nil {
		return err
	}
	if len(raw) != 96 {
		return errors.New(releaseSourceRoleMirrorV2Rejection)
	}
	if !slices.Equal(raw, make([]byte, 96)) {
		rule := self.checkSourceRoleMirrorV2
		if self.sourceRoleMirrorRuleV2 != nil {
			rule = self.sourceRoleMirrorRuleV2
		}
		if err := rule(ctx, raw); err != nil {
			return err
		}
	}
	observed, err := self.native.SourceCommitmentSlotAtContext(ctx, self.cfg.Netuid, self.hotkey.PublicKey(), nativeHash)
	if err != nil {
		return err
	}
	if observed == nil {
		return nil
	}
	matches := func(intent *SteeringIntent) bool {
		return intent != nil && intent.Prepared != nil && intent.Prepared.SourceCommitment != nil && intent.FinalizedBlock != 0 && intent.Prepared.SourceCommitment.Hash == releaseHex32(observed.Hash) && intent.FinalizedBlock == observed.CommitmentBlock
	}
	if matches(previous) {
		return ctx.Err()
	}
	if self.sourceRolePredecessorV2.matches(self.cfg.Netuid, self.hotkey.PublicKey(), observed) {
		return ctx.Err()
	}
	history, err := self.intents.authenticatedIntentsV2(ctx)
	if err != nil {
		return err
	}
	for index := range history {
		if matches(&history[index]) {
			return ctx.Err()
		}
	}
	// A stale restore's slot holds the old home's last decision, which the
	// owner signed; any other unretained write still stops steering.
	if self.restoreReceipt.admitsSourceSlot(observed) {
		return ctx.Err()
	}
	return errors.New("validator source native slot belongs to another role or unretained write")
}

// mirroredCommitments returns (commitmentHash, finalizedBlockHash,
// finalizedBlock): a native registration, the block that wrote it and that
// block's hash. The mirror passes only if, at that block hash, this hotkey's
// slot held exactly that hash written at exactly that block: a copy of the
// validator's own write, since only the hotkey can write its slot. Such a copy
// cannot make the validator a fleet member, because bindFleetMember also needs
// the hotkey's sr25519 signature over a fleet binding, which the validator
// never signs. The proof reads the archived block, not a retained intent, so
// it outlives intent history and evidence generations. Keys come from the
// current pinned metadata and the registration is decoded exactly, so a
// changed layout fails closed.
func (self *ReleaseSteerer) checkSourceRoleMirrorV2(ctx context.Context, raw []byte) error {
	if len(raw) != 96 || !slices.Equal(raw[64:88], make([]byte, 24)) {
		return errors.New(releaseSourceRoleMirrorV2Rejection)
	}
	commitmentHash, blockHash := [32]byte(raw[:32]), types.Hash(raw[32:64])
	block := binary.BigEndian.Uint64(raw[88:])
	if commitmentHash == ([32]byte{}) || blockHash == (types.Hash{}) || block == 0 {
		return errors.New(releaseSourceRoleMirrorV2Rejection)
	}
	observed, err := self.native.SourceCommitmentAtContext(ctx, self.cfg.Netuid, self.hotkey.PublicKey(), blockHash)
	if err != nil {
		return fmt.Errorf("%s: read the mirrored native write at block %d: %w", releaseSourceRoleMirrorV2Rejection, block, err)
	}
	if crv4.ValidateFleetCommitmentWrite(commitmentHash, block, observed) != nil || observed.FinalizedHash != blockHash {
		return errors.New(releaseSourceRoleMirrorV2Rejection)
	}
	return ctx.Err()
}

func (self *ReleaseSteerer) submitOnceV2(ctx context.Context) (resultErr error) {
	if err := ownerRecycleProductionBoundary(self.cfg); err != nil {
		return err
	}
	diagnostic := newReleasePreparationDiagnostic(ctx, releasePreparationRetainedIntent, 0, false, 0, false)
	defer func() { diagnostic.finish(resultErr) }()
	// Runtime authentication mutates a signing view, never the process-wide
	// metadata pointer used concurrently by independent native observers.
	owned := *self
	native := *self.native
	owned.native = &native
	self = &owned
	var retained *SteeringIntent
	if isOwnerRecycleProductionConfig(self.cfg) {
		if err := self.productionRead(ctx, productionReadIntent, nil, func(readCtx context.Context) error {
			var err error
			retained, err = self.intents.currentV2(readCtx)
			return err
		}); err != nil {
			return err
		}
		if retained != nil && retained.Status == "pending" {
			resolved, err := self.reconcileProductionPendingV2(ctx, retained, nil)
			if err != nil {
				return err
			}
			if resolved {
				return ErrSteeringAlreadyFinal
			}
			// A terminal foreign-nonce/dispatch outcome was durably recorded;
			// the next poll reopens it before considering a successor decision.
			return &productionSteeringTransition{nativeEpoch: retained.SubnetEpoch}
		}
		if retained != nil && retained.Status == "finalized" {
			return self.observeProductionApplicationV2(ctx, retained)
		}
		if err := self.requestProductionPreparation(retained); err != nil {
			return err
		}
	}
	preparingProduction := isOwnerRecycleProductionConfig(self.cfg)
	defer func() {
		if preparingProduction {
			resultErr = productionPreparationFailure(ctx, resultErr)
		}
	}()
	var nativeHash types.Hash
	var nativeState *crv4.EpochScheduleState
	diagnostic.move(releasePreparationNativeSnapshot)
	err := self.productionRead(ctx, productionReadPreparation, retained, func(readCtx context.Context) error {
		var err error
		nativeHash, err = authenticatePinnedNativeRuntimeContext(readCtx, self.native, self.cfg)
		if err != nil {
			return fmt.Errorf("authenticate native runtime before steering snapshot: %w", err)
		}
		nativeState, err = self.native.EpochScheduleStateAtContext(readCtx, self.cfg.Netuid, nativeHash)
		return err
	})
	self.runtimeProgress().observeNative(nativeState, err)
	if err != nil {
		return err
	}
	if nativeState != nil {
		diagnostic.setNativeEpoch(nativeState.SubnetEpochIndex)
	}
	// A failed intent's native epoch is signed again only while still needed.
	if hold, err := self.productionResignHold(ctx, retained, nativeHash, nativeState); err != nil {
		return err
	} else if hold != nil {
		return hold
	}
	var snapshot *ReleaseSnapshot
	diagnostic.move(releasePreparationEvmSnapshot)
	err = self.productionRead(ctx, productionReadPreparation, retained, func(readCtx context.Context) error {
		var err error
		snapshot, err = self.chain.ReleaseSnapshotContext(readCtx)
		return err
	})
	if err != nil {
		return err
	}
	diagnostic.move(releasePreparationPinnedChains)
	if err := self.validatePinnedChains(ctx, snapshot, nativeState, nativeHash); err != nil {
		return err
	}
	self.pruneDepositUsageV2(ctx, snapshot)
	var hotkeyUids map[[32]byte]uint16
	loadHotkeyUids := func() error {
		if hotkeyUids != nil {
			return nil
		}
		var err error
		hotkeyUids, err = self.chain.MetagraphHotkeysAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, self.cfg.Netuid)
		if err != nil {
			return fmt.Errorf("snapshot release metagraph: %w", err)
		}
		return nil
	}
	diagnostic.move(releasePreparationRetainedHead)
	current, err := self.intents.currentV2(ctx)
	if err != nil {
		return err
	}
	if err := requireOwnerRecycleProductionFirstIntent(self.cfg, current, nativeState.SubnetEpochIndex); err != nil {
		return err
	}
	if err := self.intents.v2.historyAdoption.requireFirstEpoch(current, nativeState.SubnetEpochIndex); err != nil {
		return err
	}
	if err := self.intents.v2.nativeGapBridge.requireFirstEpoch(current, nativeState.SubnetEpochIndex); err != nil {
		return err
	}
	if held := self.runtimeV2.heldNativeGap(current, nativeState.SubnetEpochIndex); held != nil {
		return held
	}
	if err := self.restoreHeadEmaV2(ctx, current); err != nil {
		return err
	}
	if current != nil && current.Status == "finalized" {
		if err := loadHotkeyUids(); err != nil {
			return err
		}
		if err := self.checkApplicationV2(ctx, snapshot, hotkeyUids); err != nil {
			return err
		}
	}
	if current, err = self.intents.currentV2(ctx); err != nil {
		return err
	} else if current != nil {
		if current.Status == "pending" {
			resolved, err := self.reconcilePendingV2(ctx, current, nativeState)
			if err != nil {
				return err
			}
			if resolved {
				return ErrSteeringAlreadyFinal
			}
			current, err = self.intents.currentV2(ctx)
			if err != nil {
				return err
			}
		}
		if current.SubnetEpoch == nativeState.SubnetEpochIndex {
			if current.Status == "finalized" || current.Status == "applied" {
				return ErrSteeringAlreadyFinal
			}
		}
		if current.SubnetEpoch < nativeState.SubnetEpochIndex && current.Status != "applied" && current.Status != "failed" {
			return fmt.Errorf("prior subnet epoch %d intent is %s; refusing a new commit", current.SubnetEpoch, current.Status)
		}
	}
	allowWeightRejection := provisionalNativeWeightRejectionEnabled(self.cfg, self.runtimeV2.history, current)
	allowReadRetry := provisionalFreshNativePreparationEnabled(self.cfg, self.runtimeV2.history, current)
	defer func() {
		resultErr = classifyProvisionalNativeRead(allowReadRetry, nativeState.SubnetEpochIndex, resultErr)
	}()
	diagnostic.move(releasePreparationMetagraph)
	if err := loadHotkeyUids(); err != nil {
		return err
	}
	runtimeIdentity := releaseRuntimeIdentityV2(self.cfg)
	diagnostic.move(releasePreparationNativeSchedule)
	observed, err := crv4.ReadValidatorScheduleAtContext(ctx, self.native, crv4.ValidatorScheduleQuery{GenesisHash: self.native.GenesisHash, BlockHash: nativeHash, BlockNumber: nativeState.CurrentBlock, Netuid: self.cfg.Netuid, Hotkey: self.hotkey.PublicKey(), MaximumSubnetUIDs: releaseNativeValidatorMaximumUIDs}, runtimeIdentity)
	scheduleMatches := observed.Stake.MeetsNonSelfStakeAndPermit() && observed.SubnetEpochIndex == nativeState.SubnetEpochIndex && hotkeyUids[self.hotkey.PublicKey()] == observed.Stake.Identity.UID
	if err := releaseRpcObservationError(err, scheduleMatches, errors.New("V2 current native validator schedule/stake/permit differs from independent EVM registration")); err != nil {
		return err
	}
	// A gap no edge admits is already decided here, but the attempt still takes
	// this epoch's cut, as it always has: the cut rotates the egress window, so
	// the first fold after a bridge measures one tempo, and a failed one would
	// otherwise leave new trails refused. Only the verdict skips the budget.
	nativeGap := self.nativeGapHoldFor(current, nativeState.SubnetEpochIndex)
	diagnostic.move(releasePreparationCollect)
	inputs, options, err := self.runtimeV2.collect(ctx, self, current, snapshot, nativeState.SubnetEpochIndex, nativeState.CurrentBlock, nativeHash.Hex(), hotkeyUids)
	if err != nil {
		return nativeGap.attemptFailed(err)
	}
	if current != nil {
		options.Expected.PreviousArtifactHash = current.MeasurementArtifactHash
	}
	// Only current treasury authority answers an empty provider allocation
	// with its reserve-only row; every other path still refuses to submit.
	options.treasuryReserveFallback = treasuryReserveFallbackConfig(self.cfg)
	settlement := options.Settlement
	options.Settlement = nil
	diagnostic.move(releasePreparationGatherHead)
	head, err := self.gatherHeadV2(ctx, snapshot, nativeState.SubnetEpochIndex, nativeState.CurrentBlock, nativeHash.Hex(), hotkeyUids, inputs, options)
	if err != nil {
		if nativeGap != nil && releaseOnlyErrors(err, errReleaseHeadEMANativeGap) {
			// After this epoch's cut, so the first fold across the edge measures
			// one tempo, exactly as it does across a pinned edge.
			if err := self.recordNativeGapEdge(ctx, current, nativeGap, nativeHash); err != nil {
				return err
			}
			self.runtimeV2.holdNativeGap(nativeGap)
			return nativeGap
		}
		return nativeGap.attemptFailed(err)
	}
	diagnostic.move(releasePreparationMeasurement)
	selfUid, found := hotkeyUids[self.hotkey.PublicKey()]
	if !found {
		return fmt.Errorf("self-mask: validator hotkey has no live UID on netuid %d", self.cfg.Netuid)
	}
	previousArtifactHash := ""
	if current, currentErr := self.intents.currentV2(ctx); currentErr != nil {
		return currentErr
	} else if current != nil {
		previousArtifactHash = current.MeasurementArtifactHash
	}
	controlledNoIds := append(make([]uint64, 0, len(self.cfg.ControlledNOIDs)), self.cfg.ControlledNOIDs...)
	sort.Slice(controlledNoIds, func(i, j int) bool { return controlledNoIds[i] < controlledNoIds[j] })
	measurementArtifact := &ReleaseMeasurementArtifact{
		Schema: ReleaseMeasurementSchemaV2, DeploymentID: self.cfg.DeploymentID, ChainID: self.cfg.ChainID,
		GenesisHash: strings.ToLower(self.cfg.GenesisHash), Coordinator: self.cfg.Coordinator,
		SettlementVault: self.cfg.SettlementVault, ValidatorID: self.cfg.ValidatorID, Netuid: self.cfg.Netuid,
		SubnetEpoch: nativeState.SubnetEpochIndex, NativeSnapshotBlock: nativeState.CurrentBlock,
		NativeSnapshotHash: strings.ToLower(nativeHash.Hex()), EVMSnapshotBlock: snapshot.BlockNumber,
		EVMSnapshotHash: releaseHex32(snapshot.BlockHash), SettlementEpoch: snapshot.Epoch.Uint64(),
		PolicyHash: strings.ToLower(self.cfg.PolicyHash), Policy: self.cfg.Policy,
		PreviousArtifactHash: previousArtifactHash, ControlledNOIDs: controlledNoIds,
		Inputs: head.Inputs, Bindings: head.Bindings, HeadEMA: head.HeadEMA,
		SelfUID: selfUid, DepositPriceEntry: newReleaseDepositPriceEntry(self.depositPrices.entryAt(snapshot.Epoch.Uint64())),
	}
	closure, err := self.runtimeV2.closureForDecision(ctx, snapshot.Epoch.Uint64())
	if err != nil {
		return err
	}
	measurementArtifact.SettlementClosureV2 = closure
	options.Settlement = settlement
	self.headInputsByNO = make(map[uint64]ReleaseMeasurementInput, len(head.Inputs))
	for _, input := range head.Inputs {
		self.headInputsByNO[input.NoID] = input
	}
	poolObservations, depositAudits, err := self.gatherPoolsV2(ctx, snapshot, head.Bound, hotkeyUids, measurementArtifact)
	if err != nil {
		return err
	}
	measurementArtifact.Pools, measurementArtifact.DepositAudits = poolObservations, depositAudits
	options.Bindings, options.Pools, options.DepositAudits = head.Bindings, poolObservations, depositAudits
	if err := self.gatherCaptureTheFlagV2(ctx, snapshot, hotkeyUids, measurementArtifact, &options); err != nil {
		return err
	}
	if err := installReleaseBindingKeysV2(ctx, measurementArtifact, &options); err != nil {
		return err
	}
	options, err = self.runtimeV2.measurementReplayOptionsV2(ctx, options, "submit-artifact")
	if err != nil {
		return err
	}
	measurementBytes, measurementHash, submissionReplay, err := self.runtimeV2.sealSubmissionArtifactV2(ctx, measurementArtifact, options)
	if err != nil {
		return classifyProvisionalNativeWeights(ctx, allowWeightRejection, nativeState.SubnetEpochIndex, snapshot.Epoch.Uint64(), err)
	}
	defer submissionReplay.close()
	measurementPath, measurementSize, err := persistReleaseMeasurementArtifact(self.cfg.StateDir, measurementBytes, measurementHash)
	if err != nil {
		return err
	}
	var verified VerifiedReleaseMeasurementV2
	if submissionReplay != nil {
		verified, err = submissionReplay.verify(ctx, measurementBytes)
	} else {
		options, err = self.runtimeV2.measurementReplayOptionsV2(ctx, options, "submit-decision")
		if err == nil {
			_, verified, err = DecodeReleaseMeasurementArtifactV2(ctx, measurementBytes, options)
		}
	}
	if err != nil {
		return err
	}
	verifiedMeasurement := verified.Decision
	var productionStage *ownerRecycleProductionStage
	if isOwnerRecycleProductionConfig(self.cfg) {
		options, err = self.runtimeV2.measurementReplayOptionsV2(ctx, options, "owner-recycle-production")
		if err != nil {
			return err
		}
		productionStage, err = prepareOwnerRecycleProductionDecision(ctx, self.cfg, self.native, self.chain, measurementBytes, measurementArtifact, verifiedMeasurement, options)
		if err != nil {
			return err
		}
		if excluded := uint64(len(productionStage.proof.Row.ExcludedHeadUids)); excluded != 0 {
			releaseDiagnostic(ctx, "steering", "head_fleets_excluded", nativeState.SubnetEpochIndex, true, excluded)
		}
		verifiedMeasurement, err = ownerRecycleProductionRowDecision(verifiedMeasurement, productionStage.proof.Row)
		if err != nil {
			return err
		}
	}
	uids := verifiedMeasurement.UIDs
	scores := verifiedMeasurement.Scores
	encodedScores, err := rationalJSON(scores)
	if err != nil {
		return err
	}
	eligibleScores := make([]*big.Rat, len(verifiedMeasurement.EligibleHead))
	for index := range verifiedMeasurement.EligibleHead {
		eligibleScores[index] = verifiedMeasurement.EligibleHead[index].Score
	}
	encodedEligibleScores, err := rationalJSON(eligibleScores)
	if err != nil {
		return err
	}
	preparedRuntimeHash, err := authenticatePinnedNativeRuntimeContext(ctx, self.native, self.cfg)
	if err != nil {
		return fmt.Errorf("authenticate native runtime before preparing steering: %w", err)
	}
	if err := self.checkSourceRoleV2(ctx, snapshot, preparedRuntimeHash, current); err != nil {
		return err
	}
	submitOptions := releaseSubmitOptions(self.cfg)
	submitOptions.SourceHash = releaseNativeSourceHashV2(measurementBytes)
	if productionStage != nil {
		submitOptions.SourceHash = productionStage.sourceHash
	}
	if err := self.runtimeV2.authenticationPending(current); err != nil {
		return err
	}
	prepared, err := crv4.PrepareWeightsCRv4ExactAtContext(ctx, self.native, self.hotkey, self.cfg.Netuid, uids, scores, submitOptions, preparedRuntimeHash)
	if err != nil {
		return classifyProvisionalNativeWeights(ctx, allowWeightRejection, nativeState.SubnetEpochIndex, snapshot.Epoch.Uint64(), err)
	}
	preparedHash, err := types.NewHashFromHexString(prepared.PreparedAtBlockHash)
	if err != nil {
		return fmt.Errorf("decode prepared steering runtime hash: %w", err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, self.native, self.cfg, preparedHash); err != nil {
		return fmt.Errorf("authenticate prepared steering runtime at %s: %w", preparedHash.Hex(), err)
	}
	if prepared.SubnetEpoch != nativeState.SubnetEpochIndex {
		return fmt.Errorf("native epoch crossed during steering snapshot: started %d prepared %d", nativeState.SubnetEpochIndex, prepared.SubnetEpoch)
	}
	var envelopeBytes []byte
	var envelopeHash string
	if submissionReplay != nil {
		envelopeBytes, envelopeHash, _, err = submissionReplay.sealEnvelope(ctx, measurementBytes, selfUid, self.hotkey, strings.ToLower(prepared.ExtrinsicHash), time.Now().UTC())
	} else {
		options, err = self.runtimeV2.measurementReplayOptionsV2(ctx, options, "submit-envelope")
		if err == nil {
			envelopeBytes, envelopeHash, _, err = SealReleaseMeasurementEnvelopeV2(ctx, measurementBytes, selfUid, self.hotkey, strings.ToLower(prepared.ExtrinsicHash), time.Now().UTC(), options)
		}
	}
	if err != nil {
		return err
	}
	envelopePath, envelopeSize, err := persistReleaseMeasurementEnvelope(self.cfg.StateDir, envelopeBytes, envelopeHash)
	if err != nil {
		return err
	}
	var productionIntent *OwnerRecycleProductionIntent
	if productionStage != nil {
		productionIntent, err = sealOwnerRecycleProductionIntent(ctx, productionStage, self.hotkey, prepared, envelopeHash)
		if err != nil {
			return err
		}
	}
	// From this point an intent may exist even when its write returns an error.
	// Its normal durable reconciliation must own every subsequent retry.
	allowReadRetry = false
	preparingProduction = false
	var durableIntent *SteeringIntent
	defer func() {
		resultErr = self.productionRetainedReadFailure(ctx, productionReadIntent, durableIntent, resultErr)
	}()
	var treasuryIntent *TreasuryProductionIntent
	if self.cfg.TreasuryApproval != nil {
		treasuryIntent, productionIntent = productionIntent, nil
	}
	intent, err := self.intents.beginV2(ctx, SteeringIntent{
		ValidatorID:             self.cfg.ValidatorID,
		Netuid:                  self.cfg.Netuid,
		SubnetEpoch:             nativeState.SubnetEpochIndex,
		NativeSnapshotBlock:     nativeState.CurrentBlock,
		NativeSnapshotHash:      nativeHash.Hex(),
		EVMSnapshotBlock:        snapshot.BlockNumber,
		EVMSnapshotHash:         fmt.Sprintf("0x%x", snapshot.BlockHash),
		SettlementEpoch:         snapshot.Epoch.Uint64(),
		PolicyHash:              self.cfg.PolicyHash,
		MeasurementArtifactPath: measurementPath,
		MeasurementArtifactHash: measurementHash,
		MeasurementArtifactSize: measurementSize,
		MeasurementEnvelopePath: envelopePath,
		MeasurementEnvelopeHash: envelopeHash,
		MeasurementEnvelopeSize: envelopeSize,
		OwnerRecycle:            productionIntent,
		Treasury:                treasuryIntent,
		SelfUID:                 selfUid,
		MaskedUIDs:              verifiedMeasurement.MaskedUIDs,
		EligibleHeadUIDs:        headSelectionUIDs(verifiedMeasurement.EligibleHead),
		EligibleHeadScores:      encodedEligibleScores,
		SelectedHeadUIDs:        headSelectionUIDs(verifiedMeasurement.SelectedHead),
		RejectedHeadUIDs:        headSelectionUIDs(verifiedMeasurement.RejectedHead),
		StaleHeadBindings:       verifiedMeasurement.StaleBindings,
		DepositAudits:           depositAudits,
		UIDs:                    uids,
		Scores:                  encodedScores,
		Prepared:                prepared,
	})
	if err != nil {
		return err
	}
	durableIntent = intent
	// The decided head result goes to the operator in the background; this
	// copies and returns at once, and cannot fail or change this commit.
	self.offerHeadSummary(intent, measurementArtifact)
	if err := self.runtimeV2.publishDepositAuditV2(ctx, measurementArtifact); err != nil {
		return err
	}
	if err := self.headEMA.CommitForEpochV2(ctx, measurementArtifact.SubnetEpoch, measurementArtifact.HeadEMA, measurementArtifact.Policy.Steering.HeadScoreEMA); err != nil {
		return fmt.Errorf("commit head EMA after steering intent: %w", err)
	}
	submissionConfig, err := self.intents.ownerRecyclePreparedConfig(ctx, self.cfg, prepared)
	if err != nil {
		return err
	}
	if err := self.runtimeV2.authenticationPending(intent); err != nil {
		return err
	}
	result, attempted, err := submitPreparedNativeRuntimeContext(ctx, self.native, submissionConfig, prepared)
	if err != nil {
		if !attempted {
			return err
		}
		// The error can occur after broadcast but before finality was observed.
		// Preserve an uncertain pending state so a restart cannot double-submit.
		return self.productionPendingSubmissionFailure(ctx, intent, intent.SubnetEpoch, err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, self.native, self.cfg, result.FinalizedBlockHash); err != nil {
		return fmt.Errorf("authenticate steering finality at %s: %w", result.FinalizedBlockHash.Hex(), self.recordReleasePendingError(intent.VectorHash, err))
	}
	return self.intents.markFinalizedV2(ctx, intent.VectorHash, result.TxHash.Hex(), result.FinalizedBlock, result.FinalizedBlockHash.Hex(), result.RevealBlock, result.Values)
}

func (self *ReleaseSteerer) reconcilePendingV2(ctx context.Context, current *SteeringIntent, nativeState *crv4.EpochScheduleState) (bool, error) {
	if isOwnerRecycleProductionConfig(self.cfg) {
		return self.reconcileProductionPendingV2(ctx, current, nativeState)
	}
	if current == nil || current.Status != "pending" || current.Prepared == nil {
		return false, errors.New("cannot reconcile a non-pending steering intent")
	}
	if _, err := current.Prepared.Validate(); err != nil {
		return false, fmt.Errorf("validate pending steering submission: %w", err)
	}
	preparedRuntimeHash, err := types.NewHashFromHexString(current.Prepared.PreparedAtBlockHash)
	if err != nil {
		return false, fmt.Errorf("pending steering preparation hash: %w", err)
	}
	historical := *self.native
	decisionCfg, err := productionConfigForIntent(self.cfg, current)
	if err != nil {
		return false, err
	}
	if err := authenticateHistoricalNativeRuntimeAtContext(ctx, &historical, decisionCfg, preparedRuntimeHash); err != nil {
		return false, fmt.Errorf("authenticate pending steering preparation runtime at %s: %w", preparedRuntimeHash.Hex(), err)
	}
	hash, err := types.NewHashFromHexString(current.Prepared.ExtrinsicHash)
	if err != nil {
		return false, fmt.Errorf("pending steering extrinsic hash: %w", err)
	}
	receipt, found, err := historical.LocateFinalizedExtrinsic(ctx, hash, current.Prepared.PreparedAtBlock)
	if err != nil {
		cause := fmt.Errorf("reconcile pending steering finality: %w", err)
		if isOwnerRecycleProductionConfig(self.cfg) && decisionCfg.ownerRecycleProduction.historicalOnly && nativeState != nil &&
			ctx != nil && !errors.Is(ctx.Err(), context.Canceled) && RetryableEvidenceTransportError(err) {
			return false, &productionPendingReconciliation{nativeEpoch: nativeState.SubnetEpochIndex, extrinsicHash: current.Prepared.ExtrinsicHash, cause: cause}
		}
		return false, cause
	}
	if found {
		if err := authenticateHistoricalNativeRuntimeAtContext(ctx, &historical, self.cfg, receipt.BlockHash); err != nil {
			return false, fmt.Errorf("authenticate recovered steering finality at %s: %w", receipt.BlockHash.Hex(), err)
		}
		if sourceErr := historical.VerifyFinalizedSourceContext(ctx, current.Prepared, receipt); sourceErr != nil {
			var dispatch *crv4.FinalizedDispatchError
			if errors.As(sourceErr, &dispatch) {
				return false, self.intents.markFailedV2(ctx, current.VectorHash, sourceErr)
			}
			return false, sourceErr
		}
		if err := self.intents.markFinalizedV2(ctx, current.VectorHash, receipt.ExtrinsicHash.Hex(), receipt.BlockNumber, receipt.BlockHash.Hex(), current.Prepared.RevealBlock, current.Prepared.Values); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := ownerRecycleProductionBoundary(self.cfg); err != nil {
		return false, err
	}
	if current.SubnetEpoch < nativeState.SubnetEpochIndex {
		err := fmt.Errorf("unfinalized steering submission expired at subnet epoch %d", current.SubnetEpoch)
		if markErr := self.intents.markFailedV2(ctx, current.VectorHash, err); markErr != nil {
			return false, markErr
		}
		return false, nil
	}
	if current.SubnetEpoch > nativeState.SubnetEpochIndex {
		return false, fmt.Errorf("pending steering epoch %d is ahead of finalized epoch %d", current.SubnetEpoch, nativeState.SubnetEpochIndex)
	}
	if isOwnerRecycleProductionConfig(self.cfg) && decisionCfg.ownerRecycleProduction.historicalOnly {
		return false, &productionPendingReconciliation{nativeEpoch: nativeState.SubnetEpochIndex, extrinsicHash: current.Prepared.ExtrinsicHash}
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, &historical, self.cfg, preparedRuntimeHash); err != nil {
		return false, fmt.Errorf("pending steering replay uses a historical signing runtime: %w", err)
	}
	nonceHash, err := authenticatePinnedNativeRuntimeContext(ctx, self.native, self.cfg)
	if err != nil {
		return false, fmt.Errorf("authenticate steering nonce runtime: %w", err)
	}
	if err := validatePreparedNativeRuntimeContext(ctx, self.native, self.cfg, preparedRuntimeHash, nonceHash); err != nil {
		return false, err
	}
	finalizedNonce, err := self.native.AccountNonceAtContext(ctx, self.hotkey.PublicKey(), nonceHash)
	if err != nil {
		return false, err
	}
	if finalizedNonce > current.Prepared.AccountNonce {
		err := fmt.Errorf("steering nonce %d was consumed by a different finalized extrinsic", current.Prepared.AccountNonce)
		if markErr := self.intents.markFailedV2(ctx, current.VectorHash, err); markErr != nil {
			return false, markErr
		}
		return false, nil
	}
	if finalizedNonce < current.Prepared.AccountNonce {
		return false, fmt.Errorf("steering nonce gap: finalized %d, prepared %d", finalizedNonce, current.Prepared.AccountNonce)
	}
	replayHash, err := authenticatePinnedNativeRuntimeContext(ctx, self.native, self.cfg)
	if err != nil {
		return false, fmt.Errorf("authenticate native runtime before pending replay: %w", err)
	}
	if err := validatePreparedNativeRuntimeContext(ctx, self.native, self.cfg, preparedRuntimeHash, replayHash); err != nil {
		return false, err
	}
	submissionConfig, err := self.intents.ownerRecyclePreparedConfig(ctx, self.cfg, current.Prepared)
	if err != nil {
		return false, err
	}
	if err := validateOwnerRecyclePreparedAuthorization(submissionConfig, current.Prepared); err != nil {
		return false, err
	}
	result, err := crv4.SubmitPrepared(ctx, self.native, current.Prepared)
	if err != nil {
		return false, self.recordReleasePendingError(current.VectorHash, err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, self.native, self.cfg, result.FinalizedBlockHash); err != nil {
		return false, fmt.Errorf("authenticate replayed steering finality at %s: %w", result.FinalizedBlockHash.Hex(), self.recordReleasePendingError(current.VectorHash, err))
	}
	if err := self.intents.markFinalizedV2(ctx, current.VectorHash, result.TxHash.Hex(), result.FinalizedBlock, result.FinalizedBlockHash.Hex(), result.RevealBlock, result.Values); err != nil {
		return false, err
	}
	return true, nil
}

func (self *ReleaseSteerer) checkApplicationV2(ctx context.Context, snapshot *ReleaseSnapshot, hotkeyUids map[[32]byte]uint16) error {
	current, err := self.intents.currentV2(ctx)
	if err != nil || current == nil || current.Status != "finalized" {
		return err
	}
	if hotkeyUids == nil {
		return errors.New("cannot track applied weights without a metagraph snapshot")
	}
	uid, found := hotkeyUids[self.hotkey.PublicKey()]
	if !found {
		return errors.New("cannot track applied weights without live validator UID")
	}
	hash, err := authenticatePinnedNativeRuntimeContext(ctx, self.native, self.cfg)
	if err != nil {
		return err
	}
	block, _, err := self.native.CanonicalHeaderAtContext(ctx, hash)
	if err != nil {
		return fmt.Errorf("read applied-weight finalized header at %s: %w", hash.Hex(), err)
	}
	row, err := self.native.WeightsAtContext(ctx, self.cfg.Netuid, uid, hash)
	if err != nil {
		return err
	}
	if block < current.RevealBlock {
		return nil
	}
	want := map[uint16]uint16{}
	for i, targetUid := range current.UIDs {
		if i < len(current.Values) {
			want[targetUid] = current.Values[i]
		}
	}
	got := map[uint16]uint16{}
	for _, pair := range row {
		got[uint16(pair.UID)] = uint16(pair.Value)
	}
	if len(want) != len(got) {
		return nil
	}
	for targetUid, value := range want {
		if got[targetUid] != value {
			return nil
		}
	}
	if err := self.native.CheckCanonicalBlockAtContext(ctx, hash, block); err != nil {
		return err
	}
	return self.intents.markAppliedV2(ctx, current.VectorHash, block, hash.Hex())
}
