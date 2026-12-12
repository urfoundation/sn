package validator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/urnetwork/connect/v2026"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/payoutartifact"
	"github.com/urfoundation/sn/v2026/stabi"
)

type ReleaseMeasurementContext struct {
	NoID             uint64
	Stats            *StatsEngine
	ClientKey        ClientKeyFunc
	ClientKeyHistory *HTTPClientKeyHistoryReader
	Artifacts        ArtifactReader
	// Audits a source epoch settled under settlement v2 and retains what it read.
	// Only the compact pool gather sets it, for the length of its pass.
	depositUsage func(context.Context, depositUsageRequest) (DepositAudit, error)
}

type ReleaseSteerer struct {
	runtimeV2 *releaseRuntimeV2
	cfg       *ReleaseConfig
	chain     *ChainClient
	native    *crv4.Chain
	hotkey    *crv4.Keypair
	contexts  map[uint64]*ReleaseMeasurementContext
	operators map[uint64]OperatorConfig
	intents   *IntentStore
	headEMA   *HeadEMAStore

	sourceRolePredecessorV2 *releaseSourceRoleWitnessV2
	// A verified signed restore's receipt (RESTORE.md). Nil admits nothing;
	// a stale restore admits exactly the one source slot write its owner signed.
	restoreReceipt *validatorRestoreReceipt
	// Nil in production, where checkSourceRoleMirrorV2 judges a nonzero
	// coordinator mirror. Tests set it to run a fixture under a retired rule.
	sourceRoleMirrorRuleV2 func(context.Context, []byte) error
	productionReadHooks    releaseHttpGetRetryHooks
	// The settlement v2 contracts that move a pool's weight destination (§9.1).
	settlementV2 SettlementV2Addresses

	// A native-tempo egress window is detached exactly once and then reused for
	// retries in that epoch. Without this cache, a transient EVM read failure
	// after rotation could make the retry score a new, nearly empty window.
	headWindowEpoch uint64
	headWindowKnown bool
	headInputsByNO  map[uint64]ReleaseMeasurementInput

	// Uploads each begun intent's head summary in the background. Nil
	// uploads nothing; it never takes part in a steering decision.
	headSummary *headSummaryUploader

	// The signed deposit price sheet. Nil for a deployment with no pinned signer,
	// and for legacy steering, whose transcript cannot carry a signed price.
	depositPrices *releaseDepositPrices
	// The settlement amendments, which fix capture the flag's start and split. Nil
	// for legacy steering, whose transcript cannot carry capture the flag.
	amendments *releaseAmendments
	// What live steering verified of each priced source epoch's committed rows, so
	// later passes need not read them again. Nil verifies them on every pass.
	depositUsageMemo *releaseDepositUsageMemo
	// The most time one operator's usage audit spends reading the operator's answers
	// in a pass. Zero is depositUsageReadTimeLimit. Each operator's share is fixed
	// when the pass gathers its pools (depositUsageReadShare).
	depositUsageReadLimit time.Duration
	// The source epoch whose retention last ran, so that it runs once an epoch.
	depositUsagePruned      bool
	depositUsagePrunedEpoch uint64

	// How far the finalized intent's application look-back has read. Nil reads
	// only the first step after the reveal block on every poll.
	applicationHistory *productionApplicationHistoryMemo
}

func releaseAttemptClaimMatchesBinding(claim AttemptEgressClaim, binding stabi.STCoordinatorBindingRecord, uid uint16) bool {
	return claim.Binding.Active && claim.Binding.UIDFound &&
		claim.Binding.FleetID == releaseHex32(binding.FleetId) &&
		claim.Binding.Hotkey == releaseHex32(binding.Hotkey) &&
		claim.Binding.Generation == binding.Generation && claim.Binding.UID == uid
}

func NewReleaseSteerer(cfg *ReleaseConfig, chain *ChainClient, native *crv4.Chain, hotkey *crv4.Keypair, contexts []*ReleaseMeasurementContext) (*ReleaseSteerer, error) {
	if err := ownerRecycleProductionBoundary(cfg); err != nil {
		return nil, err
	}
	if isOwnerRecycleProductionConfig(cfg) {
		return nil, errors.New("owner-recycle production requires the concrete V2 runtime and durable intent owner")
	}
	if cfg == nil || chain == nil || native == nil || hotkey == nil {
		return nil, errors.New("release steerer requires config, EVM chain, native chain and hotkey")
	}
	if !chain.release {
		return nil, errors.New("release steerer refuses a legacy contract binding")
	}
	byNO := map[uint64]*ReleaseMeasurementContext{}
	for _, measurement := range contexts {
		if measurement == nil || measurement.NoID == 0 || measurement.Stats == nil || measurement.ClientKey == nil || measurement.Artifacts == nil {
			return nil, errors.New("release measurement context is incomplete")
		}
		if byNO[measurement.NoID] != nil {
			return nil, fmt.Errorf("duplicate measurement context for no_id %d", measurement.NoID)
		}
		byNO[measurement.NoID] = measurement
	}
	if len(byNO) != len(cfg.Operators) {
		return nil, fmt.Errorf("measurement context count %d, configured operators %d", len(byNO), len(cfg.Operators))
	}
	operators := make(map[uint64]OperatorConfig, len(cfg.Operators))
	for _, operator := range cfg.Operators {
		operators[operator.NoID] = operator
	}
	intents, err := NewIntentStore(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	headEMA, err := NewHeadEMAStore(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	return &ReleaseSteerer{cfg: cfg, chain: chain, native: native, hotkey: hotkey, contexts: byNO, operators: operators, intents: intents, headEMA: headEMA, settlementV2: releaseSettlementV2Addresses(cfg)}, nil
}

func (s *ReleaseSteerer) validatePinnedChains(ctx context.Context, snapshot *ReleaseSnapshot, nativeState *crv4.EpochScheduleState, nativeHash types.Hash) error {
	if snapshot == nil || nativeState == nil || nativeHash == (types.Hash{}) {
		return errors.New("finalized snapshot is incomplete")
	}
	if s.chain.ChainId().Uint64() != s.cfg.ChainID {
		return fmt.Errorf("EVM chain id %s, configured %d", s.chain.ChainId(), s.cfg.ChainID)
	}
	if !bytes.Equal(s.native.GenesisHash[:], commonHashBytes(s.cfg.GenesisHash)) {
		return fmt.Errorf("native genesis %s does not match configured %s", s.native.GenesisHash.Hex(), s.cfg.GenesisHash)
	}
	if err := validateReleaseNativeSigningRuntime(s.native, s.cfg); err != nil {
		return err
	}
	netuid, err := s.chain.ReleaseNetuidAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash)
	if err != nil {
		return err
	}
	if netuid != s.cfg.Netuid {
		return fmt.Errorf("coordinator netuid %d, configured %d", netuid, s.cfg.Netuid)
	}
	policyHash, err := s.cfg.Policy.Hash()
	if err != nil {
		return err
	}
	if snapshot.Policy.PolicyHash != policyHash {
		return fmt.Errorf("coordinator policy 0x%x does not match local policy 0x%x", snapshot.Policy.PolicyHash, policyHash)
	}
	if snapshot.Policy.EpochDepositCapRao == nil || snapshot.Policy.CampaignDepositCapRao == nil {
		return errors.New("coordinator policy contains nil deposit caps")
	}
	initialCadence := snapshot.Policy.EpochBlocks == s.cfg.Policy.Settlement.EpochBlocks &&
		snapshot.Policy.RootCommitWindowBlocks == s.cfg.Policy.Settlement.RootCommitWindowBlocks &&
		snapshot.Policy.FinalizeOffsetBlocks == s.cfg.Policy.Settlement.FinalizeOffsetBlocks &&
		snapshot.Policy.CloseGraceBlocks == s.cfg.Policy.Settlement.CloseGraceBlocks
	productionCadence := snapshot.Policy.EpochBlocks == s.cfg.Policy.ProductionCadence.EpochBlocks &&
		snapshot.Policy.RootCommitWindowBlocks == s.cfg.Policy.ProductionCadence.RootCommitWindowBlocks &&
		snapshot.Policy.FinalizeOffsetBlocks == s.cfg.Policy.ProductionCadence.FinalizeOffsetBlocks &&
		snapshot.Policy.CloseGraceBlocks == s.cfg.Policy.ProductionCadence.CloseGraceBlocks &&
		snapshot.Policy.EffectiveEpoch >= s.cfg.Policy.ProductionCadence.AfterAcceleratedEpochs
	// The one read of the published price in a steering pass. The rest of the pass
	// takes its price from this refresh, and its amendments from the next.
	s.depositPrices.refresh(ctx)
	s.amendments.refresh(ctx)
	priceEntry, err := s.depositPrices.entryAtEpoch(snapshot.Epoch)
	if err != nil {
		return err
	}
	// A priced audit cannot tell an epoch settlement v2 settles without its
	// contracts: it would find no v1 payout artifact and give that pool no weight.
	if priceEntry != nil && s.cfg.SettlementV2 == nil {
		fmt.Printf("release steer: error: %s\n", releaseDepositPriceWithoutSettlementV2)
	}
	if (!initialCadence && !productionCadence) ||
		snapshot.Policy.ClaimTTLEpochs != s.cfg.Policy.Settlement.ClaimTTLEpochs ||
		snapshot.Policy.ClaimGraceEpochs != s.cfg.Policy.Settlement.ClaimGraceEpochs ||
		snapshot.Policy.MaximumBindingValidityEpochs != s.cfg.Policy.Binding.MaximumValidityEpochs ||
		!releaseDepositCapsSuffice(snapshot.Policy.EpochDepositCapRao, snapshot.Policy.CampaignDepositCapRao, s.cfg.Policy.Deposit, priceEntry) {
		return errors.New("coordinator policy fields do not match the canonical local policy")
	}
	lag := snapshot.BlockNumber
	if nativeState.CurrentBlock > lag {
		lag = nativeState.CurrentBlock - lag
	} else {
		lag -= nativeState.CurrentBlock
	}
	if lag > uint64(s.cfg.Policy.Safety.MaximumFinalizedHeadLagBlocks) {
		return fmt.Errorf("EVM/native finalized head lag %d exceeds policy maximum %d", lag, s.cfg.Policy.Safety.MaximumFinalizedHeadLagBlocks)
	}
	return nil
}

func commonHashBytes(value string) []byte {
	h, err := parseHash32("hash", value)
	if err != nil {
		return nil
	}
	return h[:]
}

// Pin the policy cap explicitly because runtime 454 retains the u16::MAX
// native getter even though legacy storage metadata still exists.
func releaseSubmitOptions(cfg *ReleaseConfig) crv4.SubmitOptions {
	maxWeightLimit := cfg.Policy.Steering.MaxWeightLimitU16
	options := crv4.SubmitOptions{VersionKey: cfg.VersionKey, MaxWeightLimit: &maxWeightLimit}
	if isOwnerRecycleProductionConfig(cfg) {
		options.RequireProductionRuntime = true
		if approved, err := ownerRecycleProductionApproval(cfg); err == nil {
			options.EpochScheduleProfile = approved.Approval.Production.EpochScheduleProfile
		}
	}
	return options
}

type releaseHeadMember struct {
	NoID     uint64
	ClientID connect.Id
}

type releaseHeadResult struct {
	Weights       []ExactWeightInput
	Eligible      []ExactWeightInput
	Bound         map[uint64]map[connect.Id]bool
	Controlled    map[uint16]bool
	EligibleUIDs  []uint16
	SelectedUIDs  []uint16
	RejectedUIDs  []uint16
	StaleBindings []StaleHeadBinding
	Inputs        []ReleaseMeasurementInput
	Bindings      []ReleaseBindingMeasurement
	HeadEMA       []HeadEMAMeasurement
}

// Every live, valid fleet binding is promoted out of its NO's pool accounting
// for as long as that fleet owns a UID. Selection decides native head weight;
// it does not put an unselected-but-still-registered fleet back into the pool.
// Pool fallback begins only after deregistration makes the binding stale.
func excludeLiveHeadMembers(bound map[uint64]map[connect.Id]bool, controlledNO map[uint64]bool, membersByUID map[uint16][]releaseHeadMember) map[uint16]bool {
	controlledHead := map[uint16]bool{}
	for uid, members := range membersByUID {
		for _, member := range members {
			if bound[member.NoID] == nil {
				bound[member.NoID] = map[connect.Id]bool{}
			}
			bound[member.NoID][member.ClientID] = true
			if controlledNO[member.NoID] {
				controlledHead[uid] = true
			}
		}
	}
	return controlledHead
}

func (s *ReleaseSteerer) takeHeadEvidence(subnetEpoch, nativeBlock uint64, nativeHash string, snapshot *ReleaseSnapshot) (map[uint64]ReleaseMeasurementInput, error) {
	if snapshot == nil || snapshot.Epoch == nil || !snapshot.Epoch.IsUint64() {
		return nil, errors.New("head evidence settlement snapshot is invalid")
	}
	if s.headWindowKnown {
		if subnetEpoch < s.headWindowEpoch {
			return nil, fmt.Errorf("native head window epoch regressed from %d to %d", s.headWindowEpoch, subnetEpoch)
		}
		if subnetEpoch == s.headWindowEpoch {
			for noID, input := range s.headInputsByNO {
				if input.SettlementEpoch != snapshot.Epoch.Uint64() {
					return nil, fmt.Errorf("native head window no_id %d crossed settlement epoch %d to %d", noID, input.SettlementEpoch, snapshot.Epoch.Uint64())
				}
				if !releaseBlockAtOrBefore(input.CutNativeBlock, input.CutNativeBlockHash, nativeBlock, strings.ToLower(nativeHash)) || !releaseBlockAtOrBefore(input.CutEVMSnapshotBlock, input.CutEVMSnapshotHash, snapshot.BlockNumber, releaseHex32(snapshot.BlockHash)) {
					return nil, fmt.Errorf("native head window no_id %d is outside the active release decision", noID)
				}
			}
			return s.headInputsByNO, nil
		}
	}
	noIDs := make([]uint64, 0, len(s.contexts))
	for noID := range s.contexts {
		noIDs = append(noIDs, noID)
	}
	sort.Slice(noIDs, func(i, j int) bool { return noIDs[i] < noIDs[j] })
	inputsByNO := make(map[uint64]ReleaseMeasurementInput, len(noIDs))
	for _, noID := range noIDs {
		input, err := s.loadOrDetachReleaseMeasurementInput(noID, subnetEpoch, nativeBlock, nativeHash, snapshot)
		if err != nil {
			return nil, err
		}
		inputsByNO[noID] = input
	}
	s.headWindowEpoch, s.headWindowKnown = subnetEpoch, true
	s.headInputsByNO = inputsByNO
	return inputsByNO, nil
}

func (s *ReleaseSteerer) gatherHead(ctx context.Context, snapshot *ReleaseSnapshot, subnetEpoch, nativeBlock uint64, nativeHash string, hotkeyUIDs map[[32]byte]uint16) (releaseHeadResult, error) {
	if hotkeyUIDs == nil {
		return releaseHeadResult{}, errors.New("release metagraph snapshot is unavailable")
	}
	bound := map[uint64]map[connect.Id]bool{}
	controlledNO := map[uint64]bool{}
	for _, noID := range s.cfg.ControlledNOIDs {
		controlledNO[noID] = true
	}
	fleets := map[FleetScoreKey]map[[32]byte]bool{}
	membersByUID := map[uint16][]releaseHeadMember{}
	var staleBindings []StaleHeadBinding
	// Rotate every operator's head window before doing any remote lookup. This
	// gives one native decision a coherent cut across NOs; a slow binding read
	// cannot move only the later operators into the following tempo.
	inputsByNO, err := s.takeHeadEvidence(subnetEpoch, nativeBlock, nativeHash, snapshot)
	if err != nil {
		return releaseHeadResult{}, err
	}
	noIDs := make([]uint64, 0, len(s.contexts))
	for noID := range s.contexts {
		noIDs = append(noIDs, noID)
	}
	sort.Slice(noIDs, func(i, j int) bool { return noIDs[i] < noIDs[j] })
	inputs := make([]ReleaseMeasurementInput, 0, len(noIDs))
	bindings := make([]ReleaseBindingMeasurement, 0)
	for _, noID := range noIDs {
		measurement := s.contexts[noID]
		bound[noID] = map[connect.Id]bool{}
		input := inputsByNO[noID]
		inputs = append(inputs, input)
		verifiedStats, verifyErr := VerifyReleaseStatsMeasurement(input.Stats)
		if verifyErr != nil {
			return releaseHeadResult{}, fmt.Errorf("no_id %d measurement input: %w", noID, verifyErr)
		}
		if input.Stats.AttemptCut == nil {
			return releaseHeadResult{}, fmt.Errorf("no_id %d measurement input has no signed attempt cut", noID)
		}
		egressClaims, err := AttemptCutEgressClaims(input.Stats.AttemptCut)
		if err != nil {
			return releaseHeadResult{}, fmt.Errorf("no_id %d attempt egress claims: %w", noID, err)
		}
		claimsByClient := map[connect.Id][]AttemptEgressClaim{}
		for _, claim := range egressClaims {
			claimsByClient[claim.Binding.ClientID] = append(claimsByClient[claim.Binding.ClientID], claim)
		}
		providerIDs := make([]connect.Id, 0, len(verifiedStats.Providers))
		for clientID := range verifiedStats.Providers {
			providerIDs = append(providerIDs, clientID)
		}
		sort.Slice(providerIDs, func(i, j int) bool { return providerIDs[i].LessThan(providerIDs[j]) })
		bindingClientIDs := make([][16]byte, len(providerIDs))
		for index, clientID := range providerIDs {
			bindingClientIDs[index] = [16]byte(clientID)
		}
		providerBindings, err := s.chain.ReleaseBindingsAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, bindingClientIDs, snapshot.Epoch)
		if err != nil {
			return releaseHeadResult{}, fmt.Errorf("binding census no_id %d: %w", noID, err)
		}
		for index, clientID := range providerIDs {
			binding := providerBindings[index]
			observation := ReleaseBindingMeasurement{
				NoID: noID, ClientID: clientID.String(), Active: binding.Active,
				FleetID: releaseHex32(binding.Record.FleetId), Hotkey: releaseHex32(binding.Record.Hotkey),
				ClientKey: releaseHex32(binding.Record.ClientKey), LocalClientKey: releaseHex32([32]byte{}),
				CommitmentHash: releaseHex32(binding.Record.CommitmentHash), Generation: binding.Record.Generation,
				ValidFromEpoch: binding.Record.ValidFromEpoch, ValidToEpoch: binding.Record.ValidToEpoch,
				CleanedAtEpoch: binding.Record.CleanedAtEpoch, RecordUID: binding.Record.Uid, Cleaned: binding.Record.Cleaned,
			}
			if !binding.Active {
				bindings = append(bindings, observation)
				continue
			}
			clientKey, ok, err := measurement.ClientKey(clientID)
			if err != nil || !ok {
				if err == nil {
					err = errors.New("client key absent")
				}
				return releaseHeadResult{}, fmt.Errorf("active binding client key no_id %d client %s: %w", noID, clientID, err)
			}
			if clientKey != binding.Record.ClientKey {
				return releaseHeadResult{}, fmt.Errorf("active binding client key mismatch for no_id %d client %s", noID, clientID)
			}
			observation.LocalClientKey = releaseHex32(clientKey)
			uid, found := hotkeyUIDs[binding.Record.Hotkey]
			observation.LiveUIDFound = found
			observation.LiveUID = uid
			bindings = append(bindings, observation)
			if !found || uid != binding.Record.Uid {
				staleBindings = append(staleBindings, StaleHeadBinding{NoID: noID, ClientID: clientID.String(), RecordUID: binding.Record.Uid, LiveUID: uid, Found: found})
				continue
			}
			key := FleetScoreKey{FleetID: binding.Record.FleetId, Hotkey: binding.Record.Hotkey, Generation: binding.Record.Generation, UID: uid}
			if fleets[key] == nil {
				fleets[key] = map[[32]byte]bool{}
			}
			for _, claim := range claimsByClient[clientID] {
				if !releaseAttemptClaimMatchesBinding(claim, binding.Record, uid) {
					continue
				}
				hash, err := parseReleaseHex32("attempt egress hash", claim.EgressIPHash, false)
				if err != nil {
					return releaseHeadResult{}, fmt.Errorf("no_id %d client %s: %w", noID, clientID, err)
				}
				fleets[key][hash] = true
			}
			membersByUID[uid] = append(membersByUID[uid], releaseHeadMember{NoID: noID, ClientID: clientID})
		}
	}
	return finishReleaseHead(s.headEMA, subnetEpoch, s.cfg.Policy, fleets, bound, controlledNO, membersByUID, staleBindings, inputs, bindings)
}

func (s *ReleaseSteerer) gatherPools(ctx context.Context, snapshot *ReleaseSnapshot, bound map[uint64]map[connect.Id]bool, hotkeyUIDs map[[32]byte]uint16, poolObservations *[]ReleasePoolMeasurement) ([]ExactWeightInput, map[uint16]bool, []DepositAudit, error) {
	if hotkeyUIDs == nil || poolObservations == nil {
		return nil, nil, nil, errors.New("pool metagraph snapshot or observation destination is nil")
	}
	count, err := s.chain.ReleaseOperatorCountAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash)
	if err != nil {
		return nil, nil, nil, err
	}
	if count == nil || !count.IsInt64() || count.Sign() < 0 {
		return nil, nil, nil, errors.New("operator count is out of range")
	}
	if snapshot.Epoch == nil || !snapshot.Epoch.IsUint64() {
		return nil, nil, nil, errors.New("settlement epoch is out of range")
	}
	currentEpoch := snapshot.Epoch.Uint64()
	// The decision epoch's signed price, if any, prices the source epoch's usage.
	priceEntry := s.depositPrices.entryAt(currentEpoch)
	depositPolicy := releaseEffectiveDepositPolicy(priceEntry, s.cfg.Policy.Deposit)
	scoringPolicy := releaseScoringPolicy(s.cfg.Policy, depositPolicy)
	currentStartBlock, err := s.chain.ReleaseEpochStartBlockAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, snapshot.Epoch)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("current epoch start block: %w", err)
	}
	if snapshot.Policy.RootCommitWindowBlocks > ^uint64(0)-currentStartBlock {
		return nil, nil, nil, errors.New("artifact deadline overflows uint64")
	}
	artifactDeadline := currentStartBlock + snapshot.Policy.RootCommitWindowBlocks
	var sourceEpoch uint64
	var sourceEpochBig *big.Int
	var sourceStartBlock uint64
	var sourceEndBlock uint64
	var sourceStartHash [32]byte
	var sourceEndHash [32]byte
	// Epoch boundaries are global, so resolve them once before the operator
	// census instead of consuming four public-RPC calls for every pool.
	if currentEpoch >= depositPolicy.UsageLagEpochs {
		sourceEpoch = currentEpoch - depositPolicy.UsageLagEpochs
		sourceEpochBig = new(big.Int).SetUint64(sourceEpoch)
		sourceStartBlock, err = s.chain.ReleaseEpochStartBlockAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, sourceEpochBig)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("source epoch %d start: %w", sourceEpoch, err)
		}
		sourceEndBlock, err = s.chain.ReleaseEpochEndBlockAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, sourceEpochBig)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("source epoch %d end: %w", sourceEpoch, err)
		}
		if sourceStartBlock == 0 || sourceEndBlock <= sourceStartBlock || sourceEndBlock != currentStartBlock || sourceEndBlock > snapshot.BlockNumber {
			return nil, nil, nil, fmt.Errorf("source epoch %d has inconsistent finalized boundaries [%d,%d], current start %d, snapshot %d", sourceEpoch, sourceStartBlock, sourceEndBlock, currentStartBlock, snapshot.BlockNumber)
		}
		sourceStartHash, err = s.chain.BlockHashContext(ctx, sourceStartBlock)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("source epoch %d start hash: %w", sourceEpoch, err)
		}
		sourceEndHash, err = s.chain.BlockHashContext(ctx, sourceEndBlock)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("source epoch %d end hash: %w", sourceEpoch, err)
		}
	}
	controlled := map[uint64]bool{}
	for _, noID := range s.cfg.ControlledNOIDs {
		controlled[noID] = true
	}
	masked := map[uint16]bool{}
	active := 0
	var pools []ExactWeightInput
	var audits []DepositAudit
	for index := int64(0); index < count.Int64(); index++ {
		noIDBig, err := s.chain.ReleaseOperatorIDAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, big.NewInt(index))
		if err != nil || !noIDBig.IsUint64() {
			return nil, nil, nil, fmt.Errorf("operator id at %d: %w", index, err)
		}
		noID := noIDBig.Uint64()
		op, err := s.chain.ReleaseOperatorAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, noIDBig, snapshot.Epoch)
		if err != nil {
			return nil, nil, nil, err
		}
		if !op.Active {
			continue
		}
		active++
		measurement := s.contexts[noID]
		if measurement == nil {
			return nil, nil, nil, fmt.Errorf("active no_id %d has no isolated measurement context", noID)
		}
		poolHotkey, err := s.chain.releasePoolHotkeyContext(ctx, s.settlementV2, snapshot.BlockNumber, snapshot.BlockHash, snapshot.BlockNumber, snapshot.BlockHash, noID, currentEpoch, op.PoolHotkey)
		if err != nil {
			return nil, nil, nil, err
		}
		uid, found := hotkeyUIDs[poolHotkey]
		if !found {
			return nil, nil, nil, fmt.Errorf("active no_id %d pool hotkey has no live UID", noID)
		}
		*poolObservations = append(*poolObservations, ReleasePoolMeasurement{NoID: noID, UID: uid, PoolHotkey: releaseHex32(poolHotkey)})
		deposit, err := s.chain.ReleaseEpochDepositAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, snapshot.Epoch, noIDBig)
		if err != nil {
			return nil, nil, nil, err
		}
		conviction, err := s.chain.ReleaseConvictionAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, noIDBig)
		if err != nil {
			return nil, nil, nil, err
		}
		convictionAdded, err := s.chain.ReleaseEpochConvictionAddedAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, snapshot.Epoch, noIDBig)
		if err != nil {
			return nil, nil, nil, err
		}
		convictionBefore := new(big.Int).Sub(new(big.Int).Set(conviction), deposit)
		convictionBefore.Sub(convictionBefore, convictionAdded)
		if convictionBefore.Sign() < 0 {
			return nil, nil, nil, fmt.Errorf("no_id %d conviction snapshot underflow", noID)
		}

		// Only a signed price in force reads the v2 pool, so every read below
		// happens as it always has when no signed price is.
		usageSettled := false
		usageV2 := s.settlementV2
		if priceEntry != nil && !depositPolicy.IsZeroPrice() && currentEpoch >= depositPolicy.UsageLagEpochs && usageV2.configured() {
			usageSettled, err = s.chain.releaseUsageSettledV2Context(ctx, usageV2, snapshot.BlockNumber, snapshot.BlockHash, noID, sourceEpoch)
			if err != nil {
				return nil, nil, nil, err
			}
		}
		var audit DepositAudit
		if depositPolicy.IsZeroPrice() {
			// Zero price: nothing to size or audit, so no payout artifact is
			// read for steering; the pool is eligible on chain state alone.
			audit = ZeroPriceDepositAudit(currentEpoch, sourceEpoch, noID, deposit, convictionBefore)
		} else if currentEpoch < depositPolicy.UsageLagEpochs {
			audit = baseDepositAudit(currentEpoch, 0, noID, deposit, convictionBefore)
			audit.Status = DepositAuditBootstrap
			audit.Disposition = "zero_pool_weight_bootstrap"
			if deposit.Sign() == 0 {
				audit.Compliant = true
			} else {
				audit.Status = DepositAuditMismatch
				audit.Disposition = "zero_pool_weight"
				audit.Error = "bootstrap epoch deposit must be zero without a prior usage artifact"
			}
		} else if usageSettled {
			audit, err = s.gatherDepositUsageAudit(ctx, releaseDepositUsageGather{snapshot: snapshot, measurement: measurement, vault: usageV2.Vault, noID: noID, epoch: currentEpoch, sourceEpoch: sourceEpoch, sourceStart: sourceStartBlock, sourceEnd: sourceEndBlock, sourceStartHash: sourceStartHash, sourceEndHash: sourceEndHash, deposit: deposit, convictionBefore: convictionBefore, policy: depositPolicy})
			if err != nil {
				return nil, nil, nil, fmt.Errorf("no_id %d source usage: %w", noID, err)
			}
		} else {
			commitment, commitmentErr := s.chain.ReleaseRootCommitmentAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, sourceEpochBig, noIDBig)
			if commitmentErr != nil {
				return nil, nil, nil, fmt.Errorf("no_id %d source root commitment: %w", noID, commitmentErr)
			}
			if commitment.CommitBlock == 0 {
				status := DepositAuditUnavailablePending
				if snapshot.BlockNumber > artifactDeadline {
					status = DepositAuditUnavailable
				}
				audit = FailedDepositAudit(currentEpoch, sourceEpoch, noID, deposit, convictionBefore, status, errors.New("source payout root is not committed on chain"))
			} else {
				artifact, artifactErr := measurement.Artifacts.Read(ctx, sourceEpoch, noID)
				if artifactErr != nil {
					status := DepositAuditInvalid
					if errors.Is(artifactErr, ErrArtifactEquivocation) {
						status = DepositAuditEquivocation
					} else if errors.Is(artifactErr, ErrArtifactUnavailable) {
						status = DepositAuditUnavailablePending
						if snapshot.BlockNumber > artifactDeadline {
							status = DepositAuditUnavailable
						}
					}
					audit = FailedDepositAudit(currentEpoch, sourceEpoch, noID, deposit, convictionBefore, status, artifactErr)
				} else {
					sourceOperator, sourceOperatorErr := s.chain.ReleaseOperatorAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, noIDBig, sourceEpochBig)
					if sourceOperatorErr != nil {
						return nil, nil, nil, fmt.Errorf("no_id %d source operator version: %w", noID, sourceOperatorErr)
					}
					operatorCfg, ok := s.operators[noID]
					if !ok {
						return nil, nil, nil, fmt.Errorf("no_id %d artifact signer is not configured", noID)
					}
					audit = EvaluateDepositArtifact(artifact, DepositArtifactExpectation{
						DeploymentID: s.cfg.DeploymentID, ChainID: s.cfg.ChainID, GenesisHash: s.cfg.GenesisHash,
						Netuid: s.cfg.Netuid, Coordinator: common.HexToAddress(s.cfg.Coordinator), SettlementVault: common.HexToAddress(s.cfg.SettlementVault), PolicyHash: s.cfg.PolicyHash,
						Epoch: sourceEpoch, NoID: noID, Signer: common.HexToAddress(operatorCfg.ArtifactSigner),
						Start:      payoutartifact.Boundary{Number: sourceStartBlock, Hash: fmt.Sprintf("0x%x", sourceStartHash)},
						End:        payoutartifact.Boundary{Number: sourceEndBlock, Hash: fmt.Sprintf("0x%x", sourceEndHash)},
						PayoutRoot: commitment.PayoutRoot, ArtifactHash: commitment.ArtifactHash,
						Committer: commitment.Committer, RootSigner: sourceOperator.RootSigner, CommitBlock: commitment.CommitBlock,
					}, currentEpoch, deposit, convictionBefore, depositPolicy)
				}
			}
		}
		audit.ObservedAtBlock = snapshot.BlockNumber
		// A v2 source epoch's audit keeps its own commit window's end.
		if audit.UsageEvidence == "" {
			audit.ArtifactDeadlineBlock = artifactDeadline
		}
		audits = append(audits, audit)
		if controlled[noID] {
			masked[uid] = true
			continue
		}
		if !audit.Compliant || audit.Status == DepositAuditBootstrap {
			continue
		}
		input, inputOK := s.headInputsByNO[noID]
		if !inputOK {
			return nil, nil, nil, fmt.Errorf("no_id %d has no atomic statistics input", noID)
		}
		verifiedStats, verifyErr := VerifyReleaseStatsMeasurement(input.Stats)
		if verifyErr != nil {
			return nil, nil, nil, fmt.Errorf("no_id %d statistics input: %w", noID, verifyErr)
		}
		quality, qualityErr := ExactPoolQualityFromReleaseStats(verifiedStats, bound[noID])
		if qualityErr != nil {
			return nil, nil, nil, fmt.Errorf("no_id %d pool quality: %w", noID, qualityErr)
		}
		score, err := impliedUsageQuality(audit.UsageBytes, audit.Users, convictionBefore, quality, scoringPolicy)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("no_id %d weight: %w", noID, err)
		}
		pools = append(pools, ExactWeightInput{UID: uid, Score: score})
	}
	if active < s.cfg.Policy.Safety.MinimumHealthyNOCount {
		return nil, nil, nil, fmt.Errorf("active operator count %d below policy minimum %d", active, s.cfg.Policy.Safety.MinimumHealthyNOCount)
	}
	sort.Slice(audits, func(i, j int) bool { return audits[i].NoID < audits[j].NoID })
	sort.Slice(*poolObservations, func(i, j int) bool { return (*poolObservations)[i].NoID < (*poolObservations)[j].NoID })
	return pools, masked, audits, nil
}

func (s *ReleaseSteerer) foldSettlementEpoch(ctx context.Context, snapshot *ReleaseSnapshot) error {
	if snapshot == nil || snapshot.Epoch == nil || !snapshot.Epoch.IsUint64() {
		return errors.New("settlement snapshot is invalid")
	}
	noIDs := make([]uint64, 0, len(s.contexts))
	for noID := range s.contexts {
		noIDs = append(noIDs, noID)
	}
	sort.Slice(noIDs, func(i, j int) bool { return noIDs[i] < noIDs[j] })
	participants := make([]AttemptSettlementParticipant, 0, len(noIDs))
	for _, noID := range noIDs {
		stats := s.contexts[noID].Stats
		if stats == nil {
			return fmt.Errorf("no_id %d has no settlement statistics", noID)
		}
		participants = append(participants, AttemptSettlementParticipant{NoID: noID, StateDir: measurementStateDir(s.cfg, noID), Stats: stats})
	}
	return advanceReleaseSettlementSnapshot(ctx, s.cfg.StateDir, snapshot, participants, func(ctx context.Context, snapshot *ReleaseSnapshot) (AttemptBoundary, error) {
		return releasePriorSettlementBoundary(ctx, s.chain, snapshot)
	})
}

func measurementStateDir(cfg *ReleaseConfig, noID uint64) string {
	for _, op := range cfg.Operators {
		if op.NoID == noID {
			return op.StateDir
		}
	}
	return cfg.StateDir
}

func (s *ReleaseSteerer) checkApplication(ctx context.Context, snapshot *ReleaseSnapshot, hotkeyUIDs map[[32]byte]uint16) error {
	current, err := s.intents.Current()
	if err != nil || current == nil || current.Status != "finalized" {
		return err
	}
	if hotkeyUIDs == nil {
		return errors.New("cannot track applied weights without a metagraph snapshot")
	}
	uid, found := hotkeyUIDs[s.hotkey.PublicKey()]
	if !found {
		return errors.New("cannot track applied weights without live validator UID")
	}
	hash, err := authenticatePinnedNativeRuntimeContext(ctx, s.native, s.cfg)
	if err != nil {
		return err
	}
	block, _, err := s.native.CanonicalHeaderAtContext(ctx, hash)
	if err != nil {
		return fmt.Errorf("read applied-weight finalized header at %s: %w", hash.Hex(), err)
	}
	row, err := s.native.WeightsAtContext(ctx, s.cfg.Netuid, uid, hash)
	if err != nil {
		return err
	}
	if block < current.RevealBlock {
		return nil
	}
	want := map[uint16]uint16{}
	for i, targetUID := range current.UIDs {
		if i < len(current.Values) {
			want[targetUID] = current.Values[i]
		}
	}
	got := map[uint16]uint16{}
	for _, pair := range row {
		got[uint16(pair.UID)] = uint16(pair.Value)
	}
	if len(want) != len(got) {
		return nil
	}
	for targetUID, value := range want {
		if got[targetUID] != value {
			return nil
		}
	}
	if err := s.native.CheckCanonicalBlockAtContext(ctx, hash, block); err != nil {
		return err
	}
	return s.intents.MarkApplied(current.VectorHash, block, hash.Hex())
}

// restoreHeadEMA completes the second half of the intent/EMA write protocol.
// The intent is the durable authority: if a crash lands after Begin but before
// the EMA state write, its verified artifact deterministically replays the
// missing commit before any pending submission or later epoch is processed.
func (s *ReleaseSteerer) restoreHeadEMA(intent *SteeringIntent) error {
	if intent == nil {
		return nil
	}
	artifact, verified, err := s.intents.MeasurementArtifact(intent)
	if err != nil {
		return fmt.Errorf("restore head EMA measurement: %w", err)
	}
	if err := VerifyReleaseMeasurementIntent(intent, artifact, verified); err != nil {
		return fmt.Errorf("restore head EMA intent: %w", err)
	}
	if err := s.headEMA.CommitForEpoch(artifact.SubnetEpoch, artifact.HeadEMA, artifact.Policy.Steering.HeadScoreEMA); err != nil {
		return fmt.Errorf("restore head EMA state: %w", err)
	}
	return nil
}

// reconcilePending proves whether the exact write-ahead extrinsic finalized,
// or replays those same bytes while its finalized nonce remains usable. It
// never regenerates ciphertext and never allocates a replacement nonce under
// uncertainty.
func (s *ReleaseSteerer) reconcilePending(ctx context.Context, current *SteeringIntent, nativeState *crv4.EpochScheduleState) (bool, error) {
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
	historical := *s.native
	if err := authenticateHistoricalNativeRuntimeAtContext(ctx, &historical, s.cfg, preparedRuntimeHash); err != nil {
		return false, fmt.Errorf("authenticate pending steering preparation runtime at %s: %w", preparedRuntimeHash.Hex(), err)
	}
	hash, err := types.NewHashFromHexString(current.Prepared.ExtrinsicHash)
	if err != nil {
		return false, fmt.Errorf("pending steering extrinsic hash: %w", err)
	}
	receipt, found, err := historical.LocateFinalizedExtrinsic(ctx, hash, current.Prepared.PreparedAtBlock)
	if err != nil {
		return false, fmt.Errorf("reconcile pending steering finality: %w", err)
	}
	if found {
		if err := authenticateHistoricalNativeRuntimeAtContext(ctx, &historical, s.cfg, receipt.BlockHash); err != nil {
			return false, fmt.Errorf("authenticate recovered steering finality at %s: %w", receipt.BlockHash.Hex(), err)
		}
		if err := historical.VerifyFinalizedExtrinsicContext(ctx, receipt.BlockHash, receipt.ExtrinsicHash); err != nil {
			return false, err
		}
		if current.Prepared.SourceCommitment != nil {
			if err := historical.VerifyFinalizedSourceContext(ctx, current.Prepared, receipt); err != nil {
				return false, err
			}
		}
		if err := s.intents.MarkFinalized(current.VectorHash, receipt.ExtrinsicHash.Hex(), receipt.BlockNumber, receipt.BlockHash.Hex(), current.Prepared.RevealBlock, current.Prepared.Values); err != nil {
			return false, err
		}
		return true, nil
	}
	// Historical inclusion can close an old intent, but absent inclusion its
	// original signing runtime must still be the current approved artifact.
	if err := ownerRecycleProductionBoundary(s.cfg); err != nil {
		return false, err
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, &historical, s.cfg, preparedRuntimeHash); err != nil {
		return false, fmt.Errorf("pending steering replay uses a historical signing runtime: %w", err)
	}
	if current.SubnetEpoch < nativeState.SubnetEpochIndex {
		err := fmt.Errorf("unfinalized steering submission expired at subnet epoch %d", current.SubnetEpoch)
		if markErr := s.intents.MarkFailed(current.VectorHash, err); markErr != nil {
			return false, markErr
		}
		return false, nil
	}
	if current.SubnetEpoch > nativeState.SubnetEpochIndex {
		return false, fmt.Errorf("pending steering epoch %d is ahead of finalized epoch %d", current.SubnetEpoch, nativeState.SubnetEpochIndex)
	}
	nonceHash, err := authenticatePinnedNativeRuntimeContext(ctx, s.native, s.cfg)
	if err != nil {
		return false, fmt.Errorf("authenticate steering nonce runtime: %w", err)
	}
	if err := validatePreparedNativeRuntimeContext(ctx, s.native, s.cfg, preparedRuntimeHash, nonceHash); err != nil {
		return false, err
	}
	finalizedNonce, err := s.native.AccountNonceAtContext(ctx, s.hotkey.PublicKey(), nonceHash)
	if err != nil {
		return false, err
	}
	if finalizedNonce > current.Prepared.AccountNonce {
		err := fmt.Errorf("steering nonce %d was consumed by a different finalized extrinsic", current.Prepared.AccountNonce)
		if markErr := s.intents.MarkFailed(current.VectorHash, err); markErr != nil {
			return false, markErr
		}
		return false, nil
	}
	if finalizedNonce < current.Prepared.AccountNonce {
		return false, fmt.Errorf("steering nonce gap: finalized %d, prepared %d", finalizedNonce, current.Prepared.AccountNonce)
	}
	replayHash, err := authenticatePinnedNativeRuntimeContext(ctx, s.native, s.cfg)
	if err != nil {
		return false, fmt.Errorf("authenticate native runtime before pending replay: %w", err)
	}
	if err := validatePreparedNativeRuntimeContext(ctx, s.native, s.cfg, preparedRuntimeHash, replayHash); err != nil {
		return false, err
	}
	result, err := crv4.SubmitPrepared(ctx, s.native, current.Prepared)
	if err != nil {
		return false, s.recordReleasePendingError(current.VectorHash, err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, s.native, s.cfg, result.FinalizedBlockHash); err != nil {
		return false, fmt.Errorf("authenticate replayed steering finality at %s: %w", result.FinalizedBlockHash.Hex(), s.recordReleasePendingError(current.VectorHash, err))
	}
	if err := s.intents.MarkFinalized(current.VectorHash, result.TxHash.Hex(), result.FinalizedBlock, result.FinalizedBlockHash.Hex(), result.RevealBlock, result.Values); err != nil {
		return false, err
	}
	return true, nil
}

func (s *ReleaseSteerer) SubmitOnce(ctx context.Context) error {
	if err := ownerRecycleProductionBoundary(s.cfg); err != nil {
		return err
	}
	if isOwnerRecycleProductionConfig(s.cfg) || s.runtimeV2 != nil || s.intents != nil && s.intents.v2 != nil || s.cfg != nil && s.cfg.EvidenceV2.Schema != "" {
		if err := requireReleaseEvidenceV2Runtime(s); err != nil {
			return err
		}
		return s.submitOnceV2(ctx)
	}
	nativeHash, err := authenticatePinnedNativeRuntimeContext(ctx, s.native, s.cfg)
	if err != nil {
		return fmt.Errorf("authenticate native runtime before steering snapshot: %w", err)
	}
	nativeState, err := s.native.EpochScheduleStateAtContext(ctx, s.cfg.Netuid, nativeHash)
	if err != nil {
		return err
	}
	snapshot, err := s.chain.ReleaseSnapshotContext(ctx)
	if err != nil {
		return err
	}
	if err := s.validatePinnedChains(ctx, snapshot, nativeState, nativeHash); err != nil {
		return err
	}
	var hotkeyUIDs map[[32]byte]uint16
	loadHotkeyUIDs := func() error {
		if hotkeyUIDs != nil {
			return nil
		}
		var err error
		hotkeyUIDs, err = s.chain.MetagraphHotkeysAtHashContext(ctx, snapshot.BlockNumber, snapshot.BlockHash, s.cfg.Netuid)
		if err != nil {
			return fmt.Errorf("snapshot release metagraph: %w", err)
		}
		return nil
	}
	current, err := s.intents.Current()
	if err != nil {
		return err
	}
	if err := s.restoreHeadEMA(current); err != nil {
		return err
	}
	if current != nil && current.Status == "finalized" {
		if err := loadHotkeyUIDs(); err != nil {
			return err
		}
		if err := s.checkApplication(ctx, snapshot, hotkeyUIDs); err != nil {
			return err
		}
	}
	if current, err = s.intents.Current(); err != nil {
		return err
	} else if current != nil {
		if current.Status == "pending" {
			resolved, err := s.reconcilePending(ctx, current, nativeState)
			if err != nil {
				return err
			}
			if resolved {
				return ErrSteeringAlreadyFinal
			}
			current, err = s.intents.Current()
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
	if err := s.foldSettlementEpoch(ctx, snapshot); err != nil {
		return err
	}
	if err := loadHotkeyUIDs(); err != nil {
		return err
	}
	head, err := s.gatherHead(ctx, snapshot, nativeState.SubnetEpochIndex, nativeState.CurrentBlock, nativeHash.Hex(), hotkeyUIDs)
	if err != nil {
		return err
	}
	var poolObservations []ReleasePoolMeasurement
	_, _, depositAudits, err := s.gatherPools(ctx, snapshot, head.Bound, hotkeyUIDs, &poolObservations)
	if err != nil {
		return err
	}
	selfUID, found := hotkeyUIDs[s.hotkey.PublicKey()]
	if !found {
		return fmt.Errorf("self-mask: validator hotkey has no live UID on netuid %d", s.cfg.Netuid)
	}
	previousArtifactHash := ""
	if current, currentErr := s.intents.Current(); currentErr != nil {
		return currentErr
	} else if current != nil {
		previousArtifactHash = current.MeasurementArtifactHash
	}
	controlledNOIDs := append(make([]uint64, 0, len(s.cfg.ControlledNOIDs)), s.cfg.ControlledNOIDs...)
	sort.Slice(controlledNOIDs, func(i, j int) bool { return controlledNOIDs[i] < controlledNOIDs[j] })
	measurementArtifact := &ReleaseMeasurementArtifact{
		Schema: ReleaseMeasurementSchema, DeploymentID: s.cfg.DeploymentID, ChainID: s.cfg.ChainID,
		GenesisHash: strings.ToLower(s.cfg.GenesisHash), Coordinator: s.cfg.Coordinator,
		SettlementVault: s.cfg.SettlementVault, ValidatorID: s.cfg.ValidatorID, Netuid: s.cfg.Netuid,
		SubnetEpoch: nativeState.SubnetEpochIndex, NativeSnapshotBlock: nativeState.CurrentBlock,
		NativeSnapshotHash: strings.ToLower(nativeHash.Hex()), EVMSnapshotBlock: snapshot.BlockNumber,
		EVMSnapshotHash: releaseHex32(snapshot.BlockHash), SettlementEpoch: snapshot.Epoch.Uint64(),
		PolicyHash: strings.ToLower(s.cfg.PolicyHash), Policy: s.cfg.Policy,
		PreviousArtifactHash: previousArtifactHash, ControlledNOIDs: controlledNOIDs,
		Inputs: head.Inputs, Bindings: head.Bindings, HeadEMA: head.HeadEMA,
		Pools: poolObservations, DepositAudits: depositAudits, SelfUID: selfUID,
	}
	measurementBytes, measurementHash, verifiedMeasurement, err := SealReleaseMeasurementArtifact(measurementArtifact)
	if err != nil {
		return err
	}
	measurementPath, measurementSize, err := persistReleaseMeasurementArtifact(s.cfg.StateDir, measurementBytes, measurementHash)
	if err != nil {
		return err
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
	preparedRuntimeHash, err := authenticatePinnedNativeRuntimeContext(ctx, s.native, s.cfg)
	if err != nil {
		return fmt.Errorf("authenticate native runtime before preparing steering: %w", err)
	}
	prepared, err := crv4.PrepareWeightsCRv4ExactAtContext(ctx, s.native, s.hotkey, s.cfg.Netuid, uids, scores, releaseSubmitOptions(s.cfg), preparedRuntimeHash)
	if err != nil {
		return err
	}
	preparedHash, err := types.NewHashFromHexString(prepared.PreparedAtBlockHash)
	if err != nil {
		return fmt.Errorf("decode prepared steering runtime hash: %w", err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, s.native, s.cfg, preparedHash); err != nil {
		return fmt.Errorf("authenticate prepared steering runtime at %s: %w", preparedHash.Hex(), err)
	}
	if prepared.SubnetEpoch != nativeState.SubnetEpochIndex {
		return fmt.Errorf("native epoch crossed during steering snapshot: started %d prepared %d", nativeState.SubnetEpochIndex, prepared.SubnetEpoch)
	}
	envelopeBytes, envelopeHash, _, err := SealReleaseMeasurementEnvelope(measurementBytes, selfUID, s.hotkey, strings.ToLower(prepared.ExtrinsicHash), time.Now().UTC())
	if err != nil {
		return err
	}
	envelopePath, envelopeSize, err := persistReleaseMeasurementEnvelope(s.cfg.StateDir, envelopeBytes, envelopeHash)
	if err != nil {
		return err
	}
	intent, err := s.intents.Begin(SteeringIntent{
		ValidatorID:             s.cfg.ValidatorID,
		Netuid:                  s.cfg.Netuid,
		SubnetEpoch:             nativeState.SubnetEpochIndex,
		NativeSnapshotBlock:     nativeState.CurrentBlock,
		NativeSnapshotHash:      nativeHash.Hex(),
		EVMSnapshotBlock:        snapshot.BlockNumber,
		EVMSnapshotHash:         fmt.Sprintf("0x%x", snapshot.BlockHash),
		SettlementEpoch:         snapshot.Epoch.Uint64(),
		PolicyHash:              s.cfg.PolicyHash,
		MeasurementArtifactPath: measurementPath,
		MeasurementArtifactHash: measurementHash,
		MeasurementArtifactSize: measurementSize,
		MeasurementEnvelopePath: envelopePath,
		MeasurementEnvelopeHash: envelopeHash,
		MeasurementEnvelopeSize: envelopeSize,
		SelfUID:                 selfUID,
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
	if err := s.headEMA.CommitForEpoch(measurementArtifact.SubnetEpoch, measurementArtifact.HeadEMA, measurementArtifact.Policy.Steering.HeadScoreEMA); err != nil {
		return fmt.Errorf("commit head EMA after steering intent: %w", err)
	}
	result, attempted, err := submitPreparedNativeRuntimeContext(ctx, s.native, s.cfg, prepared)
	if err != nil {
		if !attempted {
			return err
		}
		// The error can occur after broadcast but before finality was observed.
		// Preserve an uncertain pending state so a restart cannot double-submit.
		return s.recordReleasePendingError(intent.VectorHash, err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(ctx, s.native, s.cfg, result.FinalizedBlockHash); err != nil {
		return fmt.Errorf("authenticate steering finality at %s: %w", result.FinalizedBlockHash.Hex(), s.recordReleasePendingError(intent.VectorHash, err))
	}
	return s.intents.MarkFinalized(intent.VectorHash, result.TxHash.Hex(), result.FinalizedBlock, result.FinalizedBlockHash.Hex(), result.RevealBlock, result.Values)
}

// Workload admission shares the actual failed-attempt ceiling used by the
// native epoch loop; it does not grant permission for an extra retry.
const ReleaseSteeringFailureLimit = 10

const releaseSteeringFailureLimit = ReleaseSteeringFailureLimit

// The spent failure budget keeps its own text when release observation
// freezes the graph, so the supervisor's error still names the limit.
type releaseSteeringFailureLimitError struct {
	failures int
	cause    error
}

func (self *releaseSteeringFailureLimitError) Error() string {
	return fmt.Sprintf("release steering failed %d consecutive attempts: %v", self.failures, self.cause)
}

func (self *releaseSteeringFailureLimitError) Unwrap() error { return self.cause }

// runReleaseSteeringLoop retries an incomplete native epoch until the exact
// intent is finalized. Merely observing an epoch never suppresses a retry.
// Repeated failures become process-visible, and advancing past an incomplete
// epoch fails closed instead of silently creating a gap in public lineage.
func runReleaseSteeringLoop(ctx context.Context, poll time.Duration, epoch func() (uint64, error), submit func() error) error {
	return runReleaseSteeringLoopWithDeferral(ctx, poll, epoch, submit, false)
}

func runReleaseSteeringLoopWithDeferral(ctx context.Context, poll time.Duration, epoch func() (uint64, error), submit func() error, allowDeferral bool) error {
	return runReleaseSteeringLoopWithPermissions(ctx, poll, epoch, submit, allowDeferral, false)
}

func runReleaseSteeringLoopWithPermissions(ctx context.Context, poll time.Duration, epoch func() (uint64, error), submit func() error, allowDeferral, allowFreshWeights bool) error {
	if ctx == nil || poll <= 0 || epoch == nil || submit == nil {
		return errors.New("release steering loop configuration is incomplete")
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	return runReleaseSteeringLoopWithWaitAndPermissions(ctx, epoch, submit, func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			return true
		}
	}, allowDeferral, allowFreshWeights)
}

// Injects only the existing poll decision so tests can force a ready tick
// alongside cancellation without depending on the select scheduler.
func runReleaseSteeringLoopWithWait(ctx context.Context, epoch func() (uint64, error), submit func() error, wait func() bool) error {
	return runReleaseSteeringLoopWithWaitAndDeferral(ctx, epoch, submit, wait, false)
}

func runReleaseSteeringLoopWithWaitAndDeferral(ctx context.Context, epoch func() (uint64, error), submit func() error, wait func() bool, allowDeferral bool) error {
	return runReleaseSteeringLoopWithWaitAndPermissions(ctx, epoch, submit, wait, allowDeferral, false)
}

func runReleaseSteeringLoopWithWaitAndPermissions(ctx context.Context, epoch func() (uint64, error), submit func() error, wait func() bool, allowDeferral, allowFreshWeights bool) error {
	if ctx == nil || epoch == nil || submit == nil || wait == nil {
		return errors.New("release steering loop configuration is incomplete")
	}
	var targetEpoch uint64
	targetKnown := false
	completed := false
	deferred := false
	weightRejected := false
	retryableCut := false
	pendingReconciliation := false
	rejectedAttempts := 0
	failures := 0
	// At most the existing failure budget is retained. Expected drain polls
	// keep prior causes; a completed retry clears the recovered failures.
	var pendingErr error
	var schedulerErr error
	for {
		// A ready poll may win alongside cancellation; never let that
		// decision authorize another scheduler read or submission.
		if ctx.Err() != nil {
			return releaseRuntimeError(ctx, errors.Join(pendingErr, schedulerErr))
		}
		currentEpoch, err := epoch()
		err = observeReleaseError(err)
		if ctx.Err() != nil {
			return releaseRuntimeError(ctx, errors.Join(pendingErr, schedulerErr, err))
		}
		if err == nil {
			schedulerErr = nil
			if targetKnown && currentEpoch < targetEpoch {
				return errors.Join(fmt.Errorf("release steering epoch regressed from %d to %d", targetEpoch, currentEpoch), pendingErr)
			}
			if !targetKnown || currentEpoch > targetEpoch {
				if targetKnown && !completed && !deferred && !weightRejected && !retryableCut && !pendingReconciliation {
					return errors.Join(fmt.Errorf("release steering advanced from incomplete epoch %d to %d", targetEpoch, currentEpoch), pendingErr)
				}
				if targetKnown && retryableCut {
					fmt.Printf("release steer: provisional native epoch %d retryable cut continued in native epoch %d; no process restart\n", targetEpoch, currentEpoch)
				}
				if targetKnown && pendingReconciliation {
					fmt.Printf("release steer: original pending transaction from native epoch %d requires receipt or expiry reconciliation in native epoch %d; no completion inferred\n", targetEpoch, currentEpoch)
				}
				targetEpoch, targetKnown, completed, failures = currentEpoch, true, false, 0
				deferred = false
				retryableCut = false
				pendingReconciliation = false
				weightRejected, rejectedAttempts = false, 0
				pendingErr = nil
			}
			if !completed && !deferred {
				err = observeReleaseError(submit())
				closedInput := releaseErrorMarker[*provisionalClosedNativeInput](err)
				rejected := releaseErrorMarker[*provisionalNativeWeightRejection](err)
				interrupted := releaseErrorMarker[*provisionalNativeReadInterruption](err)
				replayInterrupted := releaseErrorMarker[*attemptReplayReadInterruption](err)
				originalPending := releaseErrorMarker[*productionPendingReconciliation](err)
				pendingReconciliation = false
				retryablePreparation, interruptedPreparation := classifyReleasePreparationRetry(err)
				if err == nil || releaseOnlyErrors(err, ErrSteeringAlreadyFinal) {
					completed, failures = true, 0
					retryableCut = false
					weightRejected = false
					pendingErr = nil
				} else if originalPending != nil && originalPending.nativeEpoch == targetEpoch && releaseOnlyErrors(err, originalPending) {
					// This is a real retained intent awaiting observation, not a
					// failed preparation or permission to skip its native outcome.
					// Keep prior hard causes; the next epoch must reconcile it.
					pendingReconciliation = pendingErr == nil
					weightRejected, retryableCut = false, false
					fmt.Printf("release steer: %v; retrying receipt observation on next poll\n", originalPending)
				} else if closedInput != nil && (allowDeferral || allowFreshWeights && closedInput.beforeFirstIntent) && closedInput.nativeEpoch == targetEpoch && releaseOnlyErrors(err, errProvisionalClosedNativeInput) && pendingErr == nil {
					deferred, failures, pendingErr = true, 0, nil
					retryableCut = false
					fmt.Printf("release steer: %v; waiting for next native epoch\n", closedInput)
				} else if (allowDeferral || allowFreshWeights) && rejected != nil && rejected.nativeEpoch == targetEpoch && releaseOnlyErrors(err, rejected) {
					// Funding and eligibility can change before this native epoch
					// ends. Keep the existing poll/retry, without killing independent
					// proof workers or erasing an unrelated unresolved failure.
					weightRejected = pendingErr == nil
					retryableCut = false
					rejectedAttempts++
					fmt.Printf("release steer: %v; rejected attempt %d; retrying on next poll\n", rejected, rejectedAttempts)
				} else if allowFreshWeights && interrupted != nil && interrupted.nativeEpoch == targetEpoch && releaseOnlyErrors(err, interrupted) {
					weightRejected = false
					retryableCut = pendingErr == nil
					fmt.Printf("release steer: %v; retrying authenticated preparation on next poll\n", interrupted)
				} else if replayInterrupted != nil && RetryableEvidenceTransportError(err) {
					weightRejected = false
					retryableCut = allowDeferral && pendingErr == nil
					// Retained intent reads replay before the pre-intent handler.
					// Retry the read without spending native failures; existing
					// intent reconciliation and strict epoch continuity still apply.
					fmt.Printf("release steer: %v; retrying authenticated compact replay on next poll\n", err)
				} else if retryablePreparation && !interruptedPreparation {
					weightRejected = false
					retryableCut = allowDeferral && pendingErr == nil
					// Parallel operators may report different cut waits. Keep each
					// reservation and the previous failure budget while trails drain
					// or the next poll supplies the fresh canonical snapshot.
					if !releaseOnlyErrors(err, errAttemptCutPending) {
						fmt.Printf("release steer: %v; retrying on next poll\n", err)
					}
				} else if allowDeferral && (retryablePreparation || transientReleaseSnapshotError(err)) {
					weightRejected = false
					retryableCut = pendingErr == nil
					// An interrupted authenticated replica body retains its immutable
					// cut and retry context, including another operator's cut wait.
					// Mixed integrity or lifecycle errors remain nonretryable.
					fmt.Printf("release steer: %v; retrying authenticated collection on next poll\n", err)
				} else {
					weightRejected = false
					retryableCut = false
					failures++
					pendingErr = errors.Join(pendingErr, err)
					fmt.Printf("release steer: subnet epoch %d attempt %d: %v\n", targetEpoch, failures, err)
				}
			}
		} else if RetryableEvidenceTransportError(err) {
			// This read creates no native intent. Keep the current epoch and
			// pending submission unchanged while its bounded transport retries.
			schedulerErr = err
			fmt.Printf("release steer: finalized scheduler read interrupted: %v; retrying on next poll\n", err)
		} else {
			schedulerErr = nil
			pendingReconciliation = false
			weightRejected = false
			retryableCut = false
			failures++
			pendingErr = errors.Join(pendingErr, err)
			fmt.Printf("release steer: finalized scheduler attempt %d: %v\n", failures, err)
		}
		if failures >= releaseSteeringFailureLimit {
			return releaseRuntimeError(ctx, &releaseSteeringFailureLimitError{failures: failures, cause: pendingErr})
		}
		if !wait() {
			return releaseRuntimeError(ctx, errors.Join(pendingErr, schedulerErr))
		}
	}
}

// runReleaseSteeringOperation bounds one RPC-bearing steering operation. The
// outer service context remains responsible for shutdown; an operation deadline
// returns transport stalls to the loop so retained intent state can be retried
// without restarting the validator or duplicating a prepared submission.
func runReleaseSteeringOperation(ctx context.Context, timeout time.Duration, operation func(context.Context) error) error {
	if ctx == nil || timeout <= 0 || operation == nil {
		return errors.New("release steering operation configuration is incomplete")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	operationCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return operation(operationCtx)
}

// Run supervises release steering until cancellation or a process-fatal state
// error. The caller must propagate a non-nil result to its service supervisor.
func (s *ReleaseSteerer) Run(ctx context.Context) error {
	poll := time.Duration(s.cfg.PollSeconds) * time.Second
	if isOwnerRecycleProductionConfig(s.cfg) {
		return s.runProductionSteering(ctx, poll)
	}
	return runReleaseSteeringLoopWithPermissions(ctx, poll, func() (uint64, error) {
		var epoch uint64
		err := runConfiguredReleaseSteeringOperation(ctx, func(operationCtx context.Context) error {
			finalized, err := authenticatePinnedNativeRuntimeContext(operationCtx, s.native, s.cfg)
			if err != nil {
				return err
			}
			state, err := s.native.EpochScheduleStateAtContext(operationCtx, s.cfg.Netuid, finalized)
			if err != nil {
				return err
			}
			epoch = state.SubnetEpochIndex
			return nil
		})
		return epoch, err
	}, func() error {
		return runConfiguredReleaseSteeringOperation(ctx, s.SubmitOnce)
	}, provisionalClosedNativeInputEnabled(s.cfg), provisionalNativeWeightRejectionEnabled(s.cfg, s.runtimeV2.history, nil))
}
