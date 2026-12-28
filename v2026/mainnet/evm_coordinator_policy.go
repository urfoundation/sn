// The governance Safe owns the v1 coordinator directly: registerOperator,
// fixValidatorEvidence and schedulePolicy went as direct execTransaction
// calls at launch (LAUNCH.md, as launched), and so did the epoch 5 cap raise
// (DEPOSIT-PRICES.md §3). A policy version therefore takes effect from the
// Safe's own transaction, with no timelock; only STSettlement2 is behind one.
//
// owner-call-coordinator review builds the call the owner decided on
// 2026-12-14: schedulePolicy of the last scheduled version with only a wider
// root commit window (14,400 blocks, two days) from a later epoch, under the
// same policy hash. It refuses a version the coordinator would refuse
// (STCoordinator._validatePolicy, the epoch rules and its 64 versions) or the
// validators would stop on (validator/release_cadence.go: at least the signed
// policy's window, at most its finalize offset), builds the Safe transaction
// and the owner's execTransaction as owner-call-settlement2 does, and
// preflights the call from the Safe and the execTransaction from the owner at
// one head. readback checks the version the chain holds after the send.
// Neither signs nor sends.
//
// --campaign-deposit-cap-rao also replaces the campaign deposit cap, the
// lifetime limit on every deposit, in the same version (owner 2026-12-15, D10:
// raise it once for about two years, in the same Safe call as the window, since
// each call spends one of the coordinator's 64 versions). Validators accept any
// campaign cap at least the larger of the signed policy's campaign cap and the
// version's epoch cap (validator/release_deposit_price.go
// releaseDepositCapsSuffice); review also refuses one that leaves less than one
// epoch-cap deposit beyond what the coordinator has reserved, or that does not
// change the cap. Without the flag the version keeps the last one's caps, as
// before.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
	"github.com/urfoundation/sn/v2026/validator"
)

const coordinatorPolicyReviewSchema = "urnetwork-mainnet-coordinator-schedule-policy-review-v1"
const coordinatorPolicyReadbackSchema = "urnetwork-mainnet-coordinator-schedule-policy-readback-v1"

// The one call the Safe sends.
const coordinatorSchedulePolicyFunction = "schedulePolicy((bytes32,uint64,uint64,uint64,uint64,uint64,uint64,uint64,uint64,uint64,uint64,uint256,uint256))"

// The least lead, in blocks (an hour at 12 s), between the head and the new
// version's first block. Readers that ask for an epoch's window at its
// boundary read it at their finalized head a few blocks behind, and the
// operator server keeps an epoch's window once read (server
// controller/st_ledger_v2_driver.go stLedgerV2Window): a version mined in the
// epoch's last minutes could be missed by them.
const coordinatorPolicyMinimumLeadBlocks = 300

// A readback that finds another version than the one reviewed exits 3, as a
// refusal does.
var errCoordinatorPolicyDiffers = errors.New("coordinator policy readback differs")

func coordinatorPolicyDifference(reason string) error {
	return fmt.Errorf("%w: %s", errCoordinatorPolicyDiffers, reason)
}

// One schedulePolicy request: the coordinator, its Safe, the signed protocol
// policy the versions carry, and the two fields that change.
type coordinatorPolicyCall struct {
	coordinator    common.Address
	governance     settlement2Governance
	policy         *protocol.Policy
	policyHash     common.Hash
	effectiveEpoch uint64
	window         uint64
	// the new campaign deposit cap in rao; nil keeps the last version's
	campaignCap *big.Int
}

// A policy version as the coordinator stores it, every integer in decimal.
type coordinatorPolicyVersion struct {
	PolicyHash                   string `json:"policy_hash"`
	EffectiveEpoch               uint64 `json:"effective_epoch"`
	EffectiveBlock               uint64 `json:"effective_block"`
	EpochBlocks                  uint64 `json:"epoch_blocks"`
	RootCommitWindowBlocks       uint64 `json:"root_commit_window_blocks"`
	FinalizeOffsetBlocks         uint64 `json:"finalize_offset_blocks"`
	CloseGraceBlocks             uint64 `json:"close_grace_blocks"`
	ClaimTTLEpochs               uint64 `json:"claim_ttl_epochs"`
	ClaimGraceEpochs             uint64 `json:"claim_grace_epochs"`
	MaximumBindingValidityEpochs uint64 `json:"maximum_binding_validity_epochs"`
	CommitmentMaxAgeBlocks       uint64 `json:"commitment_max_age_blocks"`
	EpochDepositCapRao           string `json:"epoch_deposit_cap_rao"`
	CampaignDepositCapRao        string `json:"campaign_deposit_cap_rao"`
}

func coordinatorPolicyVersionOf(p stabi.STCoordinatorPolicySnapshot) coordinatorPolicyVersion {
	return coordinatorPolicyVersion{PolicyHash: common.Hash(p.PolicyHash).Hex(), EffectiveEpoch: p.EffectiveEpoch, EffectiveBlock: p.EffectiveBlock,
		EpochBlocks: p.EpochBlocks, RootCommitWindowBlocks: p.RootCommitWindowBlocks, FinalizeOffsetBlocks: p.FinalizeOffsetBlocks,
		CloseGraceBlocks: p.CloseGraceBlocks, ClaimTTLEpochs: p.ClaimTTLEpochs, ClaimGraceEpochs: p.ClaimGraceEpochs,
		MaximumBindingValidityEpochs: p.MaximumBindingValidityEpochs, CommitmentMaxAgeBlocks: p.CommitmentMaxAgeBlocks,
		EpochDepositCapRao: coordinatorPolicyDecimal(p.EpochDepositCapRao), CampaignDepositCapRao: coordinatorPolicyDecimal(p.CampaignDepositCapRao)}
}

func coordinatorPolicyDecimal(value *big.Int) string {
	if value == nil {
		return ""
	}
	return value.String()
}

// coordinatorPolicyArgs names the call's one tuple argument field by field,
// for the Safe transaction's review.
func coordinatorPolicyArgs(p stabi.STCoordinatorPolicySnapshot) map[string]string {
	version := coordinatorPolicyVersionOf(p)
	return map[string]string{
		"next.policyHash": version.PolicyHash, "next.effectiveEpoch": fmt.Sprint(version.EffectiveEpoch), "next.effectiveBlock": fmt.Sprint(version.EffectiveBlock),
		"next.epochBlocks": fmt.Sprint(version.EpochBlocks), "next.rootCommitWindowBlocks": fmt.Sprint(version.RootCommitWindowBlocks),
		"next.finalizeOffsetBlocks": fmt.Sprint(version.FinalizeOffsetBlocks), "next.closeGraceBlocks": fmt.Sprint(version.CloseGraceBlocks),
		"next.claimTTLEpochs": fmt.Sprint(version.ClaimTTLEpochs), "next.claimGraceEpochs": fmt.Sprint(version.ClaimGraceEpochs),
		"next.maximumBindingValidityEpochs": fmt.Sprint(version.MaximumBindingValidityEpochs), "next.commitmentMaxAgeBlocks": fmt.Sprint(version.CommitmentMaxAgeBlocks),
		"next.epochDepositCapRao": version.EpochDepositCapRao, "next.campaignDepositCapRao": version.CampaignDepositCapRao,
	}
}

// coordinatorPolicyEqual compares two versions field by field.
func coordinatorPolicyEqual(a, b stabi.STCoordinatorPolicySnapshot) bool {
	if a.EpochDepositCapRao == nil || b.EpochDepositCapRao == nil || a.CampaignDepositCapRao == nil || b.CampaignDepositCapRao == nil {
		return false
	}
	return coordinatorPolicyVersionOf(a) == coordinatorPolicyVersionOf(b)
}

// coordinatorPolicyValid replays STCoordinator._validatePolicy.
func coordinatorPolicyValid(p stabi.STCoordinatorPolicySnapshot) bool {
	if p.PolicyHash == ([32]byte{}) || p.EpochBlocks == 0 || p.RootCommitWindowBlocks == 0 || p.FinalizeOffsetBlocks == 0 || p.CloseGraceBlocks == 0 ||
		p.ClaimTTLEpochs == 0 || p.MaximumBindingValidityEpochs == 0 || p.CommitmentMaxAgeBlocks == 0 ||
		p.EpochDepositCapRao == nil || p.CampaignDepositCapRao == nil || p.EpochDepositCapRao.Sign() <= 0 || p.CampaignDepositCapRao.Sign() <= 0 {
		return false
	}
	return p.CloseGraceBlocks <= p.RootCommitWindowBlocks && p.RootCommitWindowBlocks <= p.FinalizeOffsetBlocks && p.FinalizeOffsetBlocks < p.EpochBlocks &&
		p.ClaimGraceEpochs <= p.ClaimTTLEpochs && p.EpochDepositCapRao.Cmp(p.CampaignDepositCapRao) <= 0
}

// coordinatorPolicyNext is the version review builds: the last scheduled one
// with the effective epoch, its start block and the window replaced, and the
// campaign deposit cap too when campaignCap is not nil.
func coordinatorPolicyNext(last stabi.STCoordinatorPolicySnapshot, effectiveEpoch, effectiveBlock, window uint64, campaignCap *big.Int) stabi.STCoordinatorPolicySnapshot {
	next := last
	next.EffectiveEpoch, next.EffectiveBlock, next.RootCommitWindowBlocks = effectiveEpoch, effectiveBlock, window
	next.EpochDepositCapRao, next.CampaignDepositCapRao = new(big.Int).Set(last.EpochDepositCapRao), new(big.Int).Set(last.CampaignDepositCapRao)
	if campaignCap != nil {
		next.CampaignDepositCapRao = new(big.Int).Set(campaignCap)
	}
	return next
}

// coordinatorPolicyCampaignCap parses --campaign-deposit-cap-rao: a positive
// whole number of rao in decimal that fits the coordinator's uint256.
func coordinatorPolicyCampaignCap(text string) (*big.Int, bool) {
	if text == "" || text[0] < '1' || text[0] > '9' {
		return nil, false
	}
	value, ok := new(big.Int).SetString(text, 10)
	if !ok || value.Sign() <= 0 || value.BitLen() > 256 {
		return nil, false
	}
	return value, true
}

// coordinatorPolicyCampaignAccepted refuses a new campaign deposit cap the
// validators would stop on, or that leaves less than one epoch-cap deposit
// beyond what the coordinator has reserved: the next deposit would revert. The
// validators' rule (validator/release_deposit_price.go
// releaseDepositCapsSuffice) is a campaign cap at least the larger of the signed
// policy's campaign cap and the version's epoch cap.
func coordinatorPolicyCampaignAccepted(policy *protocol.Policy, next stabi.STCoordinatorPolicySnapshot, reserved *big.Int) error {
	floor := new(big.Int).SetUint64(policy.Deposit.TotalTestCampaignCapRao)
	if next.EpochDepositCapRao.Cmp(floor) > 0 {
		floor = next.EpochDepositCapRao
	}
	if next.CampaignDepositCapRao.Cmp(floor) < 0 {
		return upgradeRefusal(fmt.Sprintf("validators stop on a campaign deposit cap of %s rao: it must be at least the larger of the signed policy's campaign cap and the epoch cap, %s rao (validator/release_deposit_price.go)", next.CampaignDepositCapRao, floor))
	}
	if least := new(big.Int).Add(reserved, next.EpochDepositCapRao); next.CampaignDepositCapRao.Cmp(least) < 0 {
		return upgradeRefusal(fmt.Sprintf("a campaign deposit cap of %s rao leaves less than one %s rao epoch deposit beyond the %s rao the coordinator has reserved: the next deposit would revert", next.CampaignDepositCapRao, next.EpochDepositCapRao, reserved))
	}
	return nil
}

// coordinatorPolicyCampaignDeposits is how many whole epoch-cap deposits a
// version's campaign cap admits beyond what is reserved.
func coordinatorPolicyCampaignDeposits(version stabi.STCoordinatorPolicySnapshot, reserved *big.Int) uint64 {
	left := new(big.Int).Sub(version.CampaignDepositCapRao, reserved)
	if left.Sign() <= 0 || version.EpochDepositCapRao.Sign() <= 0 {
		return 0
	}
	deposits := left.Quo(left, version.EpochDepositCapRao)
	if !deposits.IsUint64() {
		return ^uint64(0)
	}
	return deposits.Uint64()
}

// The review's result: the chain facts the call was checked against, the
// version to schedule, and the Safe's and the owner's transactions.
type coordinatorPolicyReview struct {
	Schema             string                   `json:"schema"`
	ChainId            uint64                   `json:"chain_id"`
	HeadBlock          uint64                   `json:"head_block"`
	Coordinator        string                   `json:"coordinator"`
	Owner              string                   `json:"owner"`
	PolicyDocumentHash string                   `json:"policy_document_hash"`
	CurrentEpoch       uint64                   `json:"current_epoch"`
	PolicyCount        uint64                   `json:"policy_count"`
	MaxPolicyVersions  uint64                   `json:"max_policy_versions"`
	InForce            coordinatorPolicyVersion `json:"in_force"`
	LastScheduled      coordinatorPolicyVersion `json:"last_scheduled"`
	Next               coordinatorPolicyVersion `json:"next"`
	BlocksUntilNext    uint64                   `json:"blocks_until_next"`
	// campaignReserved() at the head, and the whole epoch-cap deposits the next
	// version's campaign cap admits beyond it
	CampaignReserved     string                      `json:"campaign_reserved"`
	NextCampaignDeposits uint64                      `json:"next_campaign_epoch_deposits"`
	CallPreflight        settlement2UpgradePreflight `json:"call_preflight"`
	Safe                 *settlement2UpgradeSafe     `json:"safe,omitempty"`
	SafeTx               *settlement2UpgradeSafeTx   `json:"safe_transaction,omitempty"`
	OwnerTx              *settlement2UpgradeOwnerTx  `json:"owner_transaction,omitempty"`
	Preflight            settlement2UpgradePreflight `json:"preflight"`
}

// The readback's result: the scheduled version and the one before it.
type coordinatorPolicyReadback struct {
	Schema          string                   `json:"schema"`
	ChainId         uint64                   `json:"chain_id"`
	HeadBlock       uint64                   `json:"head_block"`
	Coordinator     string                   `json:"coordinator"`
	CurrentEpoch    uint64                   `json:"current_epoch"`
	PolicyCount     uint64                   `json:"policy_count"`
	Index           uint64                   `json:"index"`
	Scheduled       coordinatorPolicyVersion `json:"scheduled"`
	Previous        coordinatorPolicyVersion `json:"previous"`
	BlocksUntilNext uint64                   `json:"blocks_until_scheduled"`
}

func runCoordinatorPolicyCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = "usage: owner-call-coordinator review|readback --rpc URL --coordinator ADDRESS --protocol-policy POLICY.yml --function schedulePolicy --effective-epoch E --root-commit-window-blocks N [--campaign-deposit-cap-rao RAO] [review: --safe ADDRESS [--sender ADDRESS [--signature OWNER:0xSIGNATURE ...] | --signing-request]] [--retry-window 60s..15m]"
	if len(args) == 0 || args[0] != "review" && args[0] != "readback" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	review := args[0] == "review"
	flags := flag.NewFlagSet("owner-call-coordinator "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	var call coordinatorPolicyCall
	var coordinator, safe, policyPath, function, campaignCap string
	rpcUrl := flags.String("rpc", "", "explicit owned HTTP(S) EVM JSON-RPC URL")
	retryWindow := flags.Duration("retry-window", 60*time.Second, "each read's total retry deadline, 60s through 15m; an attempt is cut at 60s and retried within it")
	flags.StringVar(&coordinator, "coordinator", "", "the v1 coordinator proxy")
	flags.StringVar(&policyPath, "protocol-policy", "", "the signed protocol policy document whose hash the coordinator's versions carry (deploy/mainnet/policy-v1.yml)")
	flags.StringVar(&function, "function", "", "schedulePolicy")
	flags.Uint64Var(&call.effectiveEpoch, "effective-epoch", 0, "the first epoch of the new version")
	flags.Uint64Var(&call.window, "root-commit-window-blocks", 0, "the new version's root commit window, in blocks")
	flags.StringVar(&campaignCap, "campaign-deposit-cap-rao", "", "the new version's campaign deposit cap, in rao (1 alpha is 10^9 rao); left out, the version keeps the last one's")
	signed := func(map[string]bool, *settlement2Governance) bool { return true }
	if review {
		flags.StringVar(&safe, "safe", "", "the governance Safe, which owns the coordinator and sends the call")
		signed = settlement2SafeSigningFlags(flags)
	}
	parsed := flags.Parse(args[1:]) == nil && flags.NArg() == 0
	set := map[string]bool{}
	flags.Visit(func(given *flag.Flag) { set[given.Name] = true })
	complete := parsed && set["rpc"] && set["coordinator"] && set["protocol-policy"] && set["function"] && set["effective-epoch"] && set["root-commit-window-blocks"] && (!review || set["safe"])
	var coordinatorOk, safeOk bool
	call.coordinator, coordinatorOk = poolAddress(coordinator)
	campaignOk := true
	if set["campaign-deposit-cap-rao"] {
		call.campaignCap, campaignOk = coordinatorPolicyCampaignCap(campaignCap)
	}
	if review {
		call.governance.safe, safeOk = poolAddress(safe)
		complete = complete && safeOk && signed(set, &call.governance)
	}
	if !complete || !coordinatorOk || !campaignOk || function != "schedulePolicy" || call.effectiveEpoch == 0 || call.window == 0 || *retryWindow < 60*time.Second || *retryWindow > 15*time.Minute {
		fmt.Fprintln(stderr, "owner-call-coordinator "+args[0]+" requires a nonzero 0x coordinator address (and for review the Safe's), the protocol policy file, --function schedulePolicy, a nonzero effective epoch and window, any --campaign-deposit-cap-rao a positive decimal number of rao; --sender a nonzero 0x address, each --signature OWNER:0x and 65 bytes of hex, and --signing-request with neither; --retry-window 60s through 15m")
		fmt.Fprintln(stderr, usage)
		return 2
	}
	policy, err := protocol.LoadPolicy(policyPath)
	if err != nil {
		fmt.Fprintln(stderr, "owner-call-coordinator "+args[0]+": protocol policy:", err)
		return 2
	}
	call.policy = policy
	if call.policyHash, err = policy.Hash(); err != nil {
		fmt.Fprintln(stderr, "owner-call-coordinator "+args[0]+": protocol policy hash:", err)
		return 2
	}
	client, err := newRpcClient(*rpcUrl, *retryWindow)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	var output any
	if review {
		output, err = reviewCoordinatorPolicy(ctx, client, call)
	} else {
		output, err = readbackCoordinatorPolicy(ctx, client, call)
	}
	if err != nil {
		fmt.Fprintln(stderr, "owner-call-coordinator "+args[0]+":", err)
		if errors.Is(err, errUpgradeRefused) || errors.Is(err, errCoordinatorPolicyDiffers) {
			return 3
		}
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(output); err != nil {
		fmt.Fprintln(stderr, "owner-call-coordinator "+args[0]+" output:", err)
		return 1
	}
	return 0
}

// coordinatorPolicyChain is the coordinator as review and readback read it,
// every view at one head.
type coordinatorPolicyChain struct {
	chain       *upgradeChain
	head        uint64
	coordinator common.Address
	abi         *stabi.STCoordinator
}

func (self coordinatorPolicyChain) uint64View(ctx context.Context, name string, data []byte, unpack func([]byte) (*big.Int, error)) (uint64, error) {
	value, err := ownerCallView(ctx, self.chain, self.coordinator, data, unpack)
	if err != nil {
		return 0, err
	}
	if value == nil || !value.IsUint64() {
		return 0, upgradeRefusal(fmt.Sprintf("%s of %s is not a uint64", name, self.coordinator.Hex()))
	}
	return value.Uint64(), nil
}

func (self coordinatorPolicyChain) version(ctx context.Context, index uint64) (stabi.STCoordinatorPolicySnapshot, error) {
	return ownerCallView(ctx, self.chain, self.coordinator, self.abi.PackPolicyByIndex(new(big.Int).SetUint64(index)), self.abi.UnpackPolicyByIndex)
}

func (self coordinatorPolicyChain) at(ctx context.Context, epoch uint64) (stabi.STCoordinatorPolicySnapshot, error) {
	return ownerCallView(ctx, self.chain, self.coordinator, self.abi.PackPolicyAt(new(big.Int).SetUint64(epoch)), self.abi.UnpackPolicyAt)
}

func openCoordinatorPolicyChain(ctx context.Context, client *rpcClient, coordinator common.Address) (coordinatorPolicyChain, error) {
	chain, head, err := openUpgradeChain(ctx, client)
	if err != nil {
		return coordinatorPolicyChain{}, err
	}
	return coordinatorPolicyChain{chain: chain, head: head, coordinator: coordinator, abi: stabi.NewSTCoordinator()}, nil
}

// coordinatorPolicyAccepted refuses a version the coordinator or the
// validators would refuse, or that the protocol policy does not describe.
func coordinatorPolicyAccepted(call coordinatorPolicyCall, version stabi.STCoordinatorPolicySnapshot) error {
	if common.Hash(version.PolicyHash) != call.policyHash {
		return upgradeRefusal(fmt.Sprintf("the version carries policy hash %s, and the protocol policy hashes to %s", common.Hash(version.PolicyHash).Hex(), call.policyHash.Hex()))
	}
	if !coordinatorPolicyValid(version) {
		return upgradeRefusal(fmt.Sprintf("the coordinator refuses a %d-block root commit window here: it must be from the close grace (%d) to the finalize offset (%d), below the epoch (%d)", version.RootCommitWindowBlocks, version.CloseGraceBlocks, version.FinalizeOffsetBlocks, version.EpochBlocks))
	}
	if !validator.ReleaseCoordinatorCadenceAccepted(*call.policy, version) {
		return upgradeRefusal(fmt.Sprintf("validators stop on a %d-block root commit window: a production version's window is from the signed policy's %d blocks to its finalize offset, %d blocks (validator/release_cadence.go)", version.RootCommitWindowBlocks, call.policy.ProductionCadence.RootCommitWindowBlocks, call.policy.ProductionCadence.FinalizeOffsetBlocks))
	}
	return nil
}

func reviewCoordinatorPolicy(ctx context.Context, client *rpcClient, call coordinatorPolicyCall) (coordinatorPolicyReview, error) {
	var result coordinatorPolicyReview
	view, err := openCoordinatorPolicyChain(ctx, client, call.coordinator)
	if err != nil {
		return result, err
	}
	coordinator := view.abi
	owner, err := ownerCallView(ctx, view.chain, call.coordinator, coordinator.PackOwner(), coordinator.UnpackOwner)
	if err != nil {
		return result, err
	}
	if owner != call.governance.safe {
		if settlement2LooksLikeTimelock(ctx, view.chain, owner) {
			return result, upgradeRefusal(fmt.Sprintf("the coordinator's owner is %s, a TimelockController, not the Safe: this review sends the call from the Safe directly", owner.Hex()))
		}
		return result, upgradeRefusal(fmt.Sprintf("the coordinator's owner is %s, not the Safe %s", owner.Hex(), call.governance.safe.Hex()))
	}
	current, err := view.uint64View(ctx, "currentEpoch", coordinator.PackCurrentEpoch(), coordinator.UnpackCurrentEpoch)
	if err != nil {
		return result, err
	}
	count, err := view.uint64View(ctx, "policyCount", coordinator.PackPolicyCount(), coordinator.UnpackPolicyCount)
	if err != nil {
		return result, err
	}
	maximum, err := view.uint64View(ctx, "MAX_POLICY_VERSIONS", coordinator.PackMAXPOLICYVERSIONS(), coordinator.UnpackMAXPOLICYVERSIONS)
	if err != nil {
		return result, err
	}
	if count == 0 {
		return result, upgradeRefusal("the coordinator holds no policy version")
	}
	if count >= maximum {
		return result, upgradeRefusal(fmt.Sprintf("the coordinator holds %d of its %d policy versions", count, maximum))
	}
	last, err := view.version(ctx, count-1)
	if err != nil {
		return result, err
	}
	inForce, err := view.at(ctx, current)
	if err != nil {
		return result, err
	}
	if common.Hash(inForce.PolicyHash) != call.policyHash || common.Hash(last.PolicyHash) != call.policyHash {
		return result, upgradeRefusal(fmt.Sprintf("the version in force carries %s and the last scheduled %s; the protocol policy hashes to %s", common.Hash(inForce.PolicyHash).Hex(), common.Hash(last.PolicyHash).Hex(), call.policyHash.Hex()))
	}
	if call.effectiveEpoch <= current || call.effectiveEpoch <= last.EffectiveEpoch {
		return result, upgradeRefusal(fmt.Sprintf("the effective epoch %d must be after the current epoch %d and the last scheduled version's %d", call.effectiveEpoch, current, last.EffectiveEpoch))
	}
	if call.campaignCap == nil && call.window == last.RootCommitWindowBlocks {
		return result, upgradeRefusal(fmt.Sprintf("the last scheduled version's window is already %d blocks", call.window))
	}
	if call.campaignCap != nil && last.CampaignDepositCapRao != nil && call.campaignCap.Cmp(last.CampaignDepositCapRao) == 0 {
		return result, upgradeRefusal(fmt.Sprintf("the last scheduled version's campaign deposit cap is already %s rao: leave --campaign-deposit-cap-rao out to keep it", call.campaignCap))
	}
	reserved, err := ownerCallView(ctx, view.chain, call.coordinator, coordinator.PackCampaignReserved(), coordinator.UnpackCampaignReserved)
	if err != nil {
		return result, err
	}
	if reserved == nil || reserved.Sign() < 0 {
		return result, upgradeRefusal("campaignReserved is unreadable")
	}
	start, err := view.uint64View(ctx, "epochStartBlock", coordinator.PackEpochStartBlock(new(big.Int).SetUint64(call.effectiveEpoch)), coordinator.UnpackEpochStartBlock)
	if err != nil {
		return result, err
	}
	if start < view.head+coordinatorPolicyMinimumLeadBlocks {
		return result, upgradeRefusal(fmt.Sprintf("epoch %d starts at block %d, fewer than %d blocks after the head %d: choose a later epoch", call.effectiveEpoch, start, coordinatorPolicyMinimumLeadBlocks, view.head))
	}
	next := coordinatorPolicyNext(last, call.effectiveEpoch, start, call.window, call.campaignCap)
	if err := coordinatorPolicyAccepted(call, next); err != nil {
		return result, err
	}
	if call.campaignCap != nil {
		if err := coordinatorPolicyCampaignAccepted(call.policy, next, reserved); err != nil {
			return result, err
		}
	}
	data := coordinator.PackSchedulePolicy(next)
	// The call itself, from the Safe: the coordinator's own epoch, version,
	// policy and settlement-window checks at the head.
	if _, err := view.chain.call(ctx, &call.governance.safe, nil, call.coordinator, data); err != nil {
		return result, err
	}
	step, err := reviewSettlement2SafeStep(ctx, view.chain, call.governance, call.coordinator, data, coordinatorSchedulePolicyFunction, coordinatorPolicyArgs(next))
	if err != nil {
		return result, err
	}
	preflight, err := step.preflight(ctx, view.chain, call.governance.safe)
	if err != nil {
		return result, err
	}
	var until uint64
	if start > view.head {
		until = start - view.head
	}
	result = coordinatorPolicyReview{
		Schema: coordinatorPolicyReviewSchema, ChainId: mainnetEvmChainId, HeadBlock: view.head, Coordinator: call.coordinator.Hex(), Owner: owner.Hex(),
		PolicyDocumentHash: call.policyHash.Hex(), CurrentEpoch: current, PolicyCount: count, MaxPolicyVersions: maximum,
		InForce: coordinatorPolicyVersionOf(inForce), LastScheduled: coordinatorPolicyVersionOf(last), Next: coordinatorPolicyVersionOf(next), BlocksUntilNext: until,
		CampaignReserved: reserved.String(), NextCampaignDeposits: coordinatorPolicyCampaignDeposits(next, reserved),
		CallPreflight: settlement2UpgradePreflight{Ran: true, Result: "schedulePolicy from the Safe succeeds at the head"},
		Safe:          &step.safe, SafeTx: &step.safeTx, OwnerTx: step.ownerTx, Preflight: preflight,
	}
	return result, ctx.Err()
}

// readbackCoordinatorPolicy finds the version scheduled from the effective
// epoch and requires it to be the one review builds from the version before
// it, in force from that epoch.
func readbackCoordinatorPolicy(ctx context.Context, client *rpcClient, call coordinatorPolicyCall) (coordinatorPolicyReadback, error) {
	var result coordinatorPolicyReadback
	view, err := openCoordinatorPolicyChain(ctx, client, call.coordinator)
	if err != nil {
		return result, err
	}
	coordinator := view.abi
	current, err := view.uint64View(ctx, "currentEpoch", coordinator.PackCurrentEpoch(), coordinator.UnpackCurrentEpoch)
	if err != nil {
		return result, err
	}
	count, err := view.uint64View(ctx, "policyCount", coordinator.PackPolicyCount(), coordinator.UnpackPolicyCount)
	if err != nil {
		return result, err
	}
	for index := count; index > 1; index-- {
		scheduled, err := view.version(ctx, index-1)
		if err != nil {
			return result, err
		}
		if scheduled.EffectiveEpoch > call.effectiveEpoch {
			continue
		}
		if scheduled.EffectiveEpoch < call.effectiveEpoch {
			break
		}
		previous, err := view.version(ctx, index-2)
		if err != nil {
			return result, err
		}
		start, err := view.uint64View(ctx, "epochStartBlock", coordinator.PackEpochStartBlock(new(big.Int).SetUint64(call.effectiveEpoch)), coordinator.UnpackEpochStartBlock)
		if err != nil {
			return result, err
		}
		if previous.EpochDepositCapRao == nil || previous.CampaignDepositCapRao == nil {
			return result, coordinatorPolicyDifference("the version before it has no deposit caps")
		}
		if want := coordinatorPolicyNext(previous, call.effectiveEpoch, start, call.window, call.campaignCap); !coordinatorPolicyEqual(scheduled, want) {
			campaign := "its campaign deposit cap"
			if call.campaignCap != nil {
				campaign = fmt.Sprintf("a campaign deposit cap of %s rao", call.campaignCap)
			}
			return result, coordinatorPolicyDifference(fmt.Sprintf("version %d is not the version before it with only the effective epoch %d, a %d-block window and %s", index-1, call.effectiveEpoch, call.window, campaign))
		}
		if err := coordinatorPolicyAccepted(call, scheduled); err != nil {
			return result, coordinatorPolicyDifference(err.Error())
		}
		inForce, err := view.at(ctx, call.effectiveEpoch)
		if err != nil {
			return result, err
		}
		if !coordinatorPolicyEqual(inForce, scheduled) {
			return result, coordinatorPolicyDifference(fmt.Sprintf("policyAt(%d) is not version %d", call.effectiveEpoch, index-1))
		}
		var until uint64
		if start > view.head {
			until = start - view.head
		}
		return coordinatorPolicyReadback{Schema: coordinatorPolicyReadbackSchema, ChainId: mainnetEvmChainId, HeadBlock: view.head, Coordinator: call.coordinator.Hex(),
			CurrentEpoch: current, PolicyCount: count, Index: index - 1, Scheduled: coordinatorPolicyVersionOf(scheduled), Previous: coordinatorPolicyVersionOf(previous), BlocksUntilNext: until}, ctx.Err()
	}
	return result, coordinatorPolicyDifference(fmt.Sprintf("no version after the first takes effect at epoch %d", call.effectiveEpoch))
}
