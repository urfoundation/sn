package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const releaseConnectPolicySelector = "^Test(BlockerGeneratedTables|BlockerDefaultDataSmoke|BlockerDataGuards|BlockerHashVectors|BlockerZeroAlloc|BlockerFalsePositiveProbe|BlockerIp4|BlockerIp6|BlockerToggleRace|CfaaPortClassification|CfaaBlockedIps|CfaaDisabled|CfaaIngressMirrorsSourceDrops|CfaaBlockedPrefixInvariant|CfaaBlockedIp4BruteForce|CfaaBlockedIp4ZeroAlloc|CfaaSearch6|CfaaInspectV6|CfaaBlockedPrefix6Invariant|CfaaInspectIcmp|TelegramCallReflectorRanges|TelegramCallV12TcpFallback|CfaaTelegramCallException|SecurityPolicyAllowsTelegramCallReflectors)$"

const releaseConnectP2PSignalSelector = "^Test(WebRtc|WebRtcMessageRoundTrip|P2pTransportAutoSelectsFastPathForCapablePeer|SignalPipeDropsBeforeDestinationRegistration|DelayedSignalPipe(ResolvesDestinationAtDispatch|DropsMissingDestinationAtDispatch|CancellationReturnsOwnedFrames|FullQueueDoesNotBlockDispatch|CancellationUnblocksCapacitySender)|MatchExpectedUnorderedP2pMessages(AcceptsPermutation|RejectsInvalidContent))$"

const releaseParserFramingSelector = "^Test((Policy|ReleaseConfig|ClaimDaemonConfig|StrictYAML|RenderedValidatorPolicy)RejectsMalformedTrailingYAML|FinalSemanticPathProofArtifact(Count|RejectsMalformedTrailingJSON)|ParseFleetManifestStrictCanonicalRoundTrip|PolicyStrictAndFailClosed|LoadReleaseConfigStrictAndNormalizesOperatorSecrets|ClaimDaemonConfigStrictAndPortable|StrictYAMLRejectsUnknownAndMultipleDocuments|ReleaseGatesPinProviderAndTransportRegressions)$"

// Both gates certify the real modules whose upstream changes affect traffic,
// token lifetime, per-provider accounting, and strict input framing before an
// operator can publish.
func TestReleaseGatesPinProviderAndTransportRegressions(t *testing.T) {
	groups := []struct {
		variable string
		selector string
		pkg      string
	}{
		{variable: "payout_allocation_tests", selector: "^Test(EvenContractPayoutShare|AllocateContractParticipantPayouts|AllocateContractParticipantPayoutEligibilityMatrix)$", pkg: "./model"},
		{variable: "provider_attribution_tests", selector: "^Test(ContractPayout|CompanionContractPayout|ContractParticipant|StEpochProviderUsage|StatsProviderPayouts|StatsProviders|StatsQueryPlans|SearchProviderStatsRollup|RemoveOldSearchProviderStats|RemoveOldVerifyProviderStats)", pkg: "./model"},
		{variable: "transport_identity_tests", selector: "^Test(PlatformTransportAuthSnapshotsAreAtomicAndOwned|PlatformTransportH[13]ReconnectUsesUpdatedAuthSnapshot|TunTcpInboundFlowUsesStableBoundedShards|TunTcpInboundShardHandoffCadenceIsBounded|TunWriteCompletesFiniteTcpInboundHandoffBeforeReturn|TunWriteRetainsTcpInboundYieldCadence|TunWriteBatchFinishesEveryTcpInboundHandoff)$", pkg: "."},
		{variable: "token_transport_tests", selector: "^Test(ApiTokenManager|DeviceRemoteRpcPublicationWakesOnlyOutstandingRefresh|ApiCloseAndWaitJoinsRefreshWorker|DeviceLocalAppliesApiRefreshAndLogout|DeviceRemoteAppliesStandaloneApiRefreshAndLogout)", pkg: "."},
		{variable: "provider_input_tests", selector: "^Test(StCanonicalProviderUsages|StBuildReleaseProviderInputs)", pkg: "./controller"},
		{variable: "test_env_fail_fast_tests", selector: "^Test(DefaultTestEnvReleaseFailFast|RunRetriesUntilPass|RunFailsAfterExhaustion|RunReportsPanicOriginAfterExhaustion)", pkg: "."},
		{variable: "parser_framing_tests", selector: releaseParserFramingSelector, pkg: "./protocol ./miner ./validator ./sim-testnet"},
		{variable: "seed_admission_tests", selector: "^Test(VerifySeedAdmission|VerifySeedRejectsMissingSignature|VerifyClampM)", pkg: "./controller"},
	}
	for _, path := range []string{"../scripts/test-release-1.0-producer-gate.sh", "../scripts/test-release-1.0-local.sh"} {
		value, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		script := string(value)
		strictExport := "export WARP_TEST_ENV_FAIL_FAST=1"
		if strings.Count(script, strictExport) != 1 || strings.Index(script, strictExport) > strings.Index(script, "go test ") {
			t.Fatalf("%s must export strict default TestEnv behavior before its first test", path)
		}
		for _, group := range groups {
			selector, err := releaseConnectPolicySelectorAssignment(script, group.variable)
			if err != nil || selector != group.selector {
				t.Fatalf("%s %s selector = %q, error %v; want %q", path, group.variable, selector, err, group.selector)
			}
			for _, mode := range []string{"", "-race "} {
				command := fmt.Sprintf("go test %s%s -run \"$%s\" -count=1", mode, group.pkg, group.variable)
				if strings.Count(script, command) != 1 {
					t.Fatalf("%s does not execute exactly one %s", path, command)
				}
			}
		}
	}
	// These complete source groups prevent a future test rename from silently
	// escaping the launch selection while its underlying behavior still ships.
	for _, source := range []struct {
		path     string
		selector string
	}{
		{path: "../../server/model/contract_provider_attribution_test.go", selector: groups[1].selector},
		{path: "../../server/model/provider_payout_attribution_test.go", selector: groups[1].selector},
		{path: "../../server/model/provider_model_test.go", selector: groups[1].selector},
		{path: "../../server/model/provider_stats_plan_test.go", selector: groups[1].selector},
		{path: "../../connect/transport_auth_test.go", selector: groups[2].selector},
		{path: "../../sdk/device_token_manager_transport_test.go", selector: groups[3].selector},
		{path: "../../server/controller/st_payout_canonical_test.go", selector: groups[4].selector},
		{path: "../../server/controller/verify_seed_admission_test.go", selector: groups[7].selector},
	} {
		value, err := os.ReadFile(source.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyReleaseSourceTestCoverage(source.selector, "^Test", []string{string(value)}); err != nil {
			t.Fatalf("%s: %v", source.path, err)
		}
	}
	// Require each affected decoder's regression independently of the gate's
	// selectable names; the dedicated harness source includes both entry points.
	for _, source := range []struct {
		path, required string
	}{
		{path: "../protocol/policy_test.go", required: "^TestPolicyRejectsMalformedTrailingYAML$"},
		{path: "../validator/config_test.go", required: "^TestReleaseConfigRejectsMalformedTrailingYAML$"},
		{path: "../miner/claim_daemon_test.go", required: "^TestClaimDaemonConfigRejectsMalformedTrailingYAML$"},
		{path: "trailing_yaml_test.go", required: "^Test"},
	} {
		value, err := os.ReadFile(source.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyReleaseSourceTestCoverage(releaseParserFramingSelector, source.required, []string{string(value)}); err != nil {
			t.Fatalf("%s: %v", source.path, err)
		}
	}
}

const releaseAdversarialSelector = "^Test(Adversarial|Adversary|VerifyAdversary|RPCAdversary|ConsensusWeightComparison|Runtime454)"

const releaseRuntimeClientSelector = "^Test(DialChainContext|FinalizedHeadContext|FinalizedBlock|BlockHashContext|BlockIdentityCache|ExactBlockIdentity|AccountNonceContext|ReleaseStateReaders|ReleaseExactBlock|ReleaseSnapshot|ReleaseSteeringSource|VerifyFinalizedExtrinsicContext|LocateFinalizedExtrinsic|FleetCommitmentAtContext|FleetCommitmentInfo|RuntimeArtifactMetadata|RuntimeMetadataAtContext|FleetRuntime|FleetFinalizedRuntime|BindFleetRuntime|DialFleetNativeContext|ReleaseEpochStartBlockAtContext|ReleaseConfigRequiresExactNativeRuntimeIdentity|InitialReleaseSnapshot|AuthenticatePinnedNativeRuntime|ReleaseNativeEndpointTimeout|ReleaseRuntime459|ReleaseRuntime461|ReleaseRuntime467|ReleaseCurrentRuntime|RuntimeVersion|EVMCheckpoint)"

const releaseSyntheticEVMIdentitySelector = "^Test(WaitFinalized|EVMBlockIdentity|ClaimReceiptIdentity|FinalizedClaimReceipt|SyntheticEVM|EthEVMBlockReader|EVMFinality|FinalizedEVMHead|BoundFinalizedEVMHead|ReceiptRequiresCanonicalHashAndFinalizedHeight|ProducerGatePinsSyntheticEVMIdentityRegressions)"

const releaseSemanticIntegritySelector = "^Test(FinalNative|FinalPublicNative|FinalSemanticFleetAudit|FinalPublicFleetAudit|FinalSemanticVault|FinalSemanticCycleConviction|FinalSemanticCoordinatorRuntime|FinalSemanticCoordinatorUpgrade|FinalClaimPaymentLedger|FinalSemanticReceiptPayload|PublicFinalSemantic|FinalSemanticPoolOperatorVersion|FinalSemanticEpochDeposit|FinalPublicChainVerificationRejectsV2ReceiptOnlyTranscript|FinalSemanticDishonestDepositReceiptPayload|FinalSemanticEvidenceBuildRenderAndArtifacts|FinalSemanticArtifactVerificationCache|FinalSemantic(CampaignArtifactReferences|ReplicatedEnvelope)|FinalSemanticFixture|FinalSemanticOriginalClosure|FinalSemanticArtifactDeploymentAdmission|FinalAttemptFixtureLedgerMatchesDurableProductionWire|FinalFleetLifecycle|FinalSemanticFleetByUIDAt|FinalPayoutAssignmentsAt|FinalPayoutArtifact|FinalSemanticDeployment|FinalSemanticBuilder|FinalSemanticPoolRegistration|FinalSemantic(Pool|Head|Validator)UIDZero|FinalFleetGeneration|FinalSemanticHistorical|FinalSemanticEvidenceFailsClosed|FinalSemanticPathProofArtifact|FinalSemanticPoolAuditDistinguishesUnderpaymentFromRecovery|FinalSemanticPoolWeight|FinalSemanticDishonestDepositDecisionsAndPublicReplay|FinalSemanticSettlementAccountingBindsBothHeadsAndEventDeltas|FinalSemanticCarryModelFailsClosedOnAdjacentAccountingErrors|FinalPublicChainVerificationRequiresTwoCanonicalOperatorOrigins|PublicScenarioBundle|SemanticMismatchBranches|StateMismatchError|FinalEVMLogQueryRanges|FinalCollectedCoordinatorBaselines|FinalCollectorIncludesCompletedSettlementTail|FinalSettlementClosure|ReleaseHistoryRuntimeArtifacts|ProducerGatePinsCompleteAdversarialRegressions|ProducerGatePinsSyntheticEVMIdentityRegressions|ProducerGatePinsSemanticIntegrityRegressions|ProducerGatePinsExactBlockRuntimeClientRegressions|ReleaseSemanticCensus|FinalFleetRenewal|FinalValidatorAuthorityV2|FinalPublicValidatorSourcesV2)"

// Extracts the exact sorted top-level test declarations selected from source.
func releaseSelectedTestDeclarations(selector string, sources []string) ([]string, error) {
	compiled, err := regexp.Compile(selector)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	selected := []string{}
	for _, source := range sources {
		names, err := releaseSourceTestDeclarations(source)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if !compiled.MatchString(name) {
				continue
			}
			if seen[name] {
				return nil, fmt.Errorf("selected test declaration %s is duplicated", name)
			}
			seen[name] = true
			selected = append(selected, name)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("semantic-integrity selector matched no test declarations")
	}
	sort.Strings(selected)
	return selected, nil
}

// Requires the reviewed census to be exact, sorted, unique, and nonempty.
func verifyReleaseSemanticCensus(recorded, selected []string) error {
	if len(recorded) == 0 || len(recorded) != len(selected) {
		return fmt.Errorf("semantic-integrity census count %d differs from selected count %d", len(recorded), len(selected))
	}
	for index := range selected {
		if recorded[index] != selected[index] {
			return fmt.Errorf("semantic-integrity census entry %d is %q, want %q", index, recorded[index], selected[index])
		}
		if index > 0 && recorded[index] <= recorded[index-1] {
			return fmt.Errorf("semantic-integrity census entry %d is not sorted and unique", index)
		}
	}
	return nil
}

// Every declaration in a reviewed source group must remain in its gate even
// when a renamed test no longer matches the original selection prefix.
func verifyReleaseSourceTestCoverage(selector, requiredSelector string, sources []string) error {
	required, err := releaseSelectedTestDeclarations(requiredSelector, sources)
	if err != nil {
		return err
	}
	selected, err := releaseSelectedTestDeclarations(selector, sources)
	if err != nil {
		return err
	}
	for _, name := range required {
		index := sort.SearchStrings(selected, name)
		if index == len(selected) || selected[index] != name {
			return fmt.Errorf("release selector omits source regression %s", name)
		}
	}
	return nil
}

// Extracts one unambiguous shell selector assignment.
func releaseConnectPolicySelectorAssignment(script string, variable string) (string, error) {
	pattern := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(variable) + `='([^'\n]+)'\s*$`)
	matches := pattern.FindAllStringSubmatch(script, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("release gate has %d %s assignments, want exactly 1", len(matches), variable)
	}
	return matches[0][1], nil
}

// Pins every generated-policy consumer selected by either release gate.
func assertReleaseConnectPolicySelector(t *testing.T, script string, variable string) {
	t.Helper()
	selector, err := releaseConnectPolicySelectorAssignment(script, variable)
	if err != nil {
		t.Fatal(err)
	}
	if selector != releaseConnectPolicySelector {
		t.Errorf("%s = %q, want exact generated-policy selector %q", variable, selector, releaseConnectPolicySelector)
	}
}

// Both release gates pin the exact P2P failure and adjacent signaling tests.
func assertReleaseConnectP2PSignalSelector(t *testing.T, script string) {
	t.Helper()
	selector, err := releaseConnectPolicySelectorAssignment(script, "p2p_signal_tests")
	if err != nil {
		t.Fatal(err)
	}
	if selector != releaseConnectP2PSignalSelector {
		t.Errorf("p2p_signal_tests = %q, want exact P2P signaling selector %q", selector, releaseConnectP2PSignalSelector)
	}
	for _, command := range []string{
		`go test . -run "$p2p_signal_tests" -count=1`,
		`go test -race . -run "$p2p_signal_tests" -count=1`,
	} {
		if !strings.Contains(script, command) {
			t.Errorf("release gate omits %s", command)
		}
	}
}

// Rejects a later shell assignment that could replace the reviewed selector.
func TestReleaseConnectPolicySelectorRejectsDuplicateAssignments(t *testing.T) {
	script := "policy_tests='" + releaseConnectPolicySelector + "'\npolicy_tests='^TestWeakened$'\n"
	if _, err := releaseConnectPolicySelectorAssignment(script, "policy_tests"); err == nil {
		t.Fatal("duplicate policy selector assignments accepted")
	}
}

// Rejects a script that omits the reviewed selector entirely.
func TestReleaseConnectPolicySelectorRejectsMissingAssignment(t *testing.T) {
	if _, err := releaseConnectPolicySelectorAssignment("echo no-policy-selector\n", "policy_tests"); err == nil {
		t.Fatal("missing policy selector assignment accepted")
	}
}

// The launch-critical and aggregate gates must execute the same exact P2P
// signaling regression set in ordinary and race modes.
func TestReleaseGatesPinConnectP2PSignalRegressions(t *testing.T) {
	for _, scriptPath := range []string{
		"../scripts/test-release-1.0-producer-gate.sh",
		"../scripts/test-release-1.0-local.sh",
	} {
		scriptBytes, err := os.ReadFile(scriptPath)
		if err != nil {
			t.Fatal(err)
		}
		assertReleaseConnectP2PSignalSelector(t, string(scriptBytes))
	}
}

// The producer gate must exercise every simulator adversarial implementation
// before any release campaign can mutate the shared testnet.
func TestProducerGatePinsCompleteAdversarialRegressions(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	selector, err := releaseConnectPolicySelectorAssignment(script, "adversarial_tests")
	if err != nil {
		t.Fatal(err)
	}
	if selector != releaseAdversarialSelector {
		t.Errorf("adversarial_tests = %q, want exact adversarial selector %q", selector, releaseAdversarialSelector)
	}
	source, err := os.ReadFile("adversary_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseSourceTestCoverage(selector, "^Test(Adversarial|Adversary|VerifyAdversary|RPCAdversary|ConsensusWeightComparison)", []string{string(source)}); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"TestRPCAdversaryRejectsObservedRuntimeCodeHashDrift",
		"TestAdversaryReleaseBytecodeMetricsRejectMalformedAndEmptyRuntime",
		"TestAdversaryAdditionalMetricModelsMeasureMultiMetricRows",
		"TestConsensusWeightComparisonIncludesUIDZero",
	} {
		if !strings.Contains(string(source), "func "+required+"(") || !regexp.MustCompile(selector).MatchString(required) {
			t.Errorf("adversarial source regression %s is absent or unselected", required)
		}
	}
	for _, command := range []string{
		`go test ./sim-testnet -run "$adversarial_tests" -count=1 -timeout 5m`,
		`go test -race ./sim-testnet -run "$adversarial_tests" -count=1 -timeout 10m`,
	} {
		if strings.Count(script, command) != 1 {
			t.Errorf("producer gate has %d copies of %q, want exactly 1", strings.Count(script, command), command)
		}
	}
}

// The first testnet write is gated by the exact EVM number/hash identity,
// canonical-hash reads, bounded batches, cancellation, and the real release
// steering consumer. Keeping the selector exact prevents a later harness edit
// from silently dropping the reorg or 1,000-provider regressions.
func TestProducerGatePinsExactBlockRuntimeClientRegressions(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	selector, err := releaseConnectPolicySelectorAssignment(script, "runtime_client_tests")
	if err != nil {
		t.Fatal(err)
	}
	if selector != releaseRuntimeClientSelector {
		t.Errorf("runtime_client_tests = %q, want exact runtime-client selector %q", selector, releaseRuntimeClientSelector)
	}
	for _, command := range []string{
		`go test ./crv4 ./miner ./validator -run "$runtime_client_tests" -count=1`,
		`go test -race ./crv4 ./miner ./validator -run "$runtime_client_tests" -count=1`,
	} {
		if strings.Count(script, command) != 1 {
			t.Errorf("producer gate has %d copies of %q, want exactly 1", strings.Count(script, command), command)
		}
	}
	identitySources := []string{}
	for _, path := range []string{"../crv4/validator_identity_test.go", "../crv4/validator_identity_replay_test.go", "../crv4/evm_checkpoint_test.go"} {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		identitySources = append(identitySources, string(source))
		if err := verifyReleaseSourceTestCoverage(selector, "^Test", []string{string(source)}); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	// Only this exact opt-in live root is outside the automatic selector;
	// its actual replay comparison must call the covered deterministic helper.
	livePath := "../crv4/validator_identity_live_test.go"
	liveSource, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatal(err)
	}
	identitySources = append(identitySources, string(liveSource))
	if err := verifyReleaseSourceTestCoverage(selector, "^TestRuntimeArtifactMetadataValidatorIdentityReplay", identitySources); err != nil {
		t.Fatal(err)
	}
	liveRoots, err := releaseSelectedTestDeclarations("^Test", []string{string(liveSource)})
	if err != nil || len(liveRoots) != 1 || liveRoots[0] != "TestLiveValidatorIdentityRuntime455Testnet521" {
		t.Fatalf("live identity source has an unreviewed exclusion: roots=%v error=%v", liveRoots, err)
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), livePath, liveSource, 0)
	if err != nil {
		t.Fatal(err)
	}
	replayCalls := 0
	for _, declaration := range parsed.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Name.Name != liveRoots[0] {
			continue
		}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			callee, ok := call.Fun.(*ast.Ident)
			first, firstOK := call.Args[0].(*ast.Ident)
			replay, replayOK := call.Args[1].(*ast.Ident)
			if ok && callee.Name == "validateValidatorIdentityReplay" && firstOK && first.Name == "observed" && replayOK && replay.Name == "replayed" {
				replayCalls++
			}
			return true
		})
	}
	if replayCalls != 1 {
		t.Fatalf("live identity probe has %d exact covered replay comparisons, want 1", replayCalls)
	}
}

// Both gates explicitly execute the RPC identity regressions at each live
// consumer, including the separately compiled onchain transaction package.
func TestProducerGatePinsSyntheticEVMIdentityRegressions(t *testing.T) {
	for _, path := range []string{"../scripts/test-release-1.0-producer-gate.sh", "../scripts/test-release-1.0-local.sh"} {
		scriptBytes, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		script := string(scriptBytes)
		selector, err := releaseConnectPolicySelectorAssignment(script, "synthetic_evm_identity_tests")
		if err != nil {
			t.Fatal(err)
		}
		if selector != releaseSyntheticEVMIdentitySelector {
			t.Errorf("%s: synthetic identity selector = %q, want %q", path, selector, releaseSyntheticEVMIdentitySelector)
		}
		for _, command := range []string{
			`go test ./miner/onchain ./miner ./sim-testnet -run "$synthetic_evm_identity_tests" -count=1 -timeout 5m`,
			`go test -race ./miner/onchain ./miner ./sim-testnet -run "$synthetic_evm_identity_tests" -count=1 -timeout 10m`,
		} {
			if strings.Count(script, command) != 1 {
				t.Errorf("%s has %d copies of %q, want exactly 1", path, strings.Count(script, command), command)
			}
		}
	}
	for _, sourcePath := range []string{"../miner/onchain/finality_test.go", "../miner/claim_receipt_identity_test.go", "synthetic_evm_identity_test.go", "synthetic_evm_fleet_identity_test.go"} {
		source, err := os.ReadFile(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		all, err := releaseSelectedTestDeclarations("^Test", []string{string(source)})
		if err != nil {
			t.Fatal(err)
		}
		selected, err := releaseSelectedTestDeclarations(releaseSyntheticEVMIdentitySelector, []string{string(source)})
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyReleaseSemanticCensus(all, selected); err != nil {
			t.Errorf("%s: synthetic identity regressions escaped the gate: %v", sourcePath, err)
		}
	}
}

// The producer gate must prove exact native payout causality, every ordinary
// fleet generation, and historical EVM state/receipt identity before it can
// issue the first shared-testnet mutation.
const releaseGateSemanticPublicScenarioRoot = "TestPublicScenarioBundleRequiresReplicatedOwnerCompletionCommit"
const releaseGateSemanticFleetProjectionRoot = "TestFinalSemanticFleetAuditProjectionBindsTheExistingArtifact"
const releaseGateSemanticRuntimeConfigsRoot = "TestFinalSemanticDeploymentBoundaryRuntimeConfigsAreAcceptedByReleaseLoaders"
const releaseGateSemanticBuildArtifactsRoot = "TestFinalSemanticEvidenceBuildRenderAndArtifacts"
const releaseGateSemanticPoolRegistrationRoot = "TestFinalSemanticPoolRegistrationUsesEVMReceiptAndNativeSnapshot"
const releaseGateSemanticOwnerSkip = " -skip '^(" + releaseGateSemanticPublicScenarioRoot + "|" + releaseGateSemanticFleetProjectionRoot + "|" + releaseGateSemanticRuntimeConfigsRoot + "|" + releaseGateSemanticBuildArtifactsRoot + "|" + releaseGateSemanticPoolRegistrationRoot + ")$'"
const releaseGateSemanticSerialSkip = ` -skip "$semantic_serial_skip_tests"`

// Bind serial and parallel source cohorts and five complete replay owners to
// separate finite jobs. Every job keeps the original mode and worker budgets.
func verifyReleaseSemanticExecutionOwners(script string, selected, parallel []string) error {
	ownerCounts := map[string]int{}
	parallelSelector := "^(" + strings.Join(parallel, "|") + ")$"
	serialSkip := strings.TrimSuffix(strings.TrimPrefix(releaseGateSemanticOwnerSkip, " -skip '"), "'") + "|" + parallelSelector
	serialSkipPattern := regexp.MustCompile(serialSkip)
	for _, group := range []struct {
		phase    string
		job      string
		variable string
		selector string
		skip     string
	}{
		{phase: "semantic_serial", job: "semantic-serial", variable: "semantic_integrity_tests", selector: releaseSemanticIntegritySelector, skip: releaseGateSemanticSerialSkip},
		{phase: "semantic_parallel", job: "semantic-parallel", variable: "semantic_parallel_tests", selector: parallelSelector},
		{phase: "semantic_public_scenario", job: "semantic-public-scenario", variable: "semantic_public_scenario_tests", selector: "^" + releaseGateSemanticPublicScenarioRoot + "$"},
		{phase: "semantic_fleet_projection", job: "semantic-fleet-projection", variable: "semantic_fleet_projection_tests", selector: "^" + releaseGateSemanticFleetProjectionRoot + "$"},
		{phase: "semantic_runtime_configs", job: "semantic-runtime-configs", variable: "semantic_runtime_configs_tests", selector: "^" + releaseGateSemanticRuntimeConfigsRoot + "$"},
		{phase: "semantic_build_artifacts", job: "semantic-build-artifacts", variable: "semantic_build_artifacts_tests", selector: "^" + releaseGateSemanticBuildArtifactsRoot + "$"},
		{phase: "semantic_pool_registration", job: "semantic-pool-registration", variable: "semantic_pool_registration_tests", selector: "^" + releaseGateSemanticPoolRegistrationRoot + "$"},
	} {
		function := "release_phase_" + group.phase
		pattern := regexp.MustCompile("(?ms)^[\\t ]*" + function + "\\(\\) \\{\\n(.*?)^[\\t ]*\\}[\\t ]*$")
		phases := pattern.FindAllStringSubmatch(script, -1)
		if len(phases) != 1 {
			return fmt.Errorf("semantic execution needs exactly one %s phase", group.phase)
		}
		selector, err := releaseConnectPolicySelectorAssignment(phases[0][1], group.variable)
		if err != nil || selector != group.selector {
			return fmt.Errorf("semantic execution changed its exact %s selector: %v", group.phase, err)
		}
		var commands []string
		for _, line := range strings.Split(phases[0][1], "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				commands = append(commands, line)
			}
		}
		expected := []string{`cd "$sn_repo"`, group.variable + "='" + group.selector + "'"}
		if group.phase == "semantic_serial" {
			expected = append(expected,
				`semantic_integrity_census="$sn_repo/sim-testnet/semantic-integrity-tests.txt"`,
				`semantic_integrity_actual="$(go test ./sim-testnet -list "$semantic_integrity_tests" | sed -n '/^Test/p' | LC_ALL=C sort)"`,
				`if [[ -z "$semantic_integrity_actual" ]]; then`,
				`echo "semantic-integrity selector matched no tests" >&2`,
				"exit 1",
				"fi",
				`diff -u "$semantic_integrity_census" <(printf '%s\n' "$semantic_integrity_actual")`,
				"semantic_serial_skip_tests='"+serialSkip+"'",
			)
		}
		expected = append(expected,
			`go test ./sim-testnet -run "$`+group.variable+`" -count=1`+group.skip+" -parallel=4 -timeout 15m",
			`go test -race ./sim-testnet -run "$`+group.variable+`" -count=1`+group.skip+" -parallel=4 -timeout 25m",
		)
		if !slices.Equal(commands, expected) {
			return fmt.Errorf("semantic execution changed %s commands or scoped budgets", group.phase)
		}
		start := "release_gate_start " + group.job + " " + function
		conditions, err := releaseGateRegistrationConditions(script, start)
		invocation := regexp.MustCompile("(?m)^" + regexp.QuoteMeta(start) + "[\\t ]*$")
		calls := invocation.FindAllStringIndex(script, -1)
		definition := pattern.FindStringIndex(script)
		if err != nil || len(conditions) != 0 || len(calls) != 1 || calls[0][0] < definition[1] {
			return fmt.Errorf("semantic execution lacks independent %s admission: %v", group.phase, err)
		}
		selectedPattern := regexp.MustCompile(selector)
		count := 0
		for _, name := range selected {
			if selectedPattern.MatchString(name) && (group.phase != "semantic_serial" || !serialSkipPattern.MatchString(name)) {
				ownerCounts[name]++
				count++
			}
		}
		expectedCount := 1
		if group.phase == "semantic_serial" {
			expectedCount = len(selected) - len(parallel) - 5
		} else if group.phase == "semantic_parallel" {
			expectedCount = len(parallel)
		}
		if count == 0 || count != expectedCount {
			return fmt.Errorf("semantic %s execution differs from its complete source census", group.phase)
		}
	}
	for _, name := range selected {
		if ownerCounts[name] != 1 {
			return fmt.Errorf("semantic source %s has %d execution owners, want exactly one", name, ownerCounts[name])
		}
	}
	return nil
}

// The full source census and both original executable modes remain mandatory,
// including all five exact full replay owners and adjacent new regressions.
func TestProducerGatePinsSemanticIntegrityRegressions(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	selector, err := releaseConnectPolicySelectorAssignment(script, "semantic_integrity_tests")
	if err != nil {
		t.Fatal(err)
	}
	if selector != releaseSemanticIntegritySelector {
		t.Errorf("semantic_integrity_tests = %q, want exact semantic-integrity selector %q", selector, releaseSemanticIntegritySelector)
	}
	testFiles, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	testSources := make([]string, 0, len(testFiles))
	allTestSource := strings.Builder{}
	for _, testFile := range testFiles {
		source, readErr := os.ReadFile(testFile)
		if readErr != nil {
			t.Fatal(readErr)
		}
		testSource := string(source)
		testSources = append(testSources, testSource)
		allTestSource.WriteString(testSource)
	}
	selectedDeclarations, err := releaseSelectedTestDeclarations(selector, testSources)
	if err != nil {
		t.Fatal(err)
	}
	// Trace helpers too: a new indirect full-fixture user must not restore a
	// long serial prefix before Go releases the parallel roots.
	declarations := map[string]*ast.FuncDecl{}
	callees := map[string]map[string]bool{}
	for _, source := range testSources {
		parsed, err := parser.ParseFile(token.NewFileSet(), "fixture_test.go", source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv != nil || function.Body == nil {
				continue
			}
			name := function.Name.Name
			declarations[name] = function
			callees[name] = map[string]bool{}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if ok {
					if identifier, ok := call.Fun.(*ast.Ident); ok {
						callees[name][identifier.Name] = true
					}
				}
				return true
			})
		}
	}
	var parallelRoots []string
	singleReplay := regexp.MustCompile(strings.TrimSuffix(strings.TrimPrefix(releaseGateSemanticOwnerSkip, " -skip '"), "'"))
	for _, name := range selectedDeclarations {
		function := declarations[name]
		if function == nil || function.Body == nil {
			t.Fatalf("semantic source declaration %s is unavailable", name)
		}
		if singleReplay.MatchString(name) || len(function.Body.List) == 0 {
			continue
		}
		statement, ok := function.Body.List[0].(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := statement.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			continue
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Parallel" {
			continue
		}
		identifier, ok := selector.X.(*ast.Ident)
		if ok && identifier.Name == "t" {
			parallelRoots = append(parallelRoots, name)
		}
	}
	sort.Strings(parallelRoots)
	censusBytes, err := os.ReadFile("semantic-integrity-tests.txt")
	if err != nil {
		t.Fatal(err)
	}
	census := strings.Fields(string(censusBytes))
	if string(censusBytes) != strings.Join(census, "\n")+"\n" {
		t.Error("semantic-integrity census must contain one test name per line and a final newline")
	}
	if err := verifyReleaseSemanticCensus(census, selectedDeclarations); err != nil {
		t.Error(err)
		t.Errorf("semantic-integrity census differs from the exact selected declarations\nrecorded:\n%s\nselected:\n%s", strings.Join(census, "\n"), strings.Join(selectedDeclarations, "\n"))
	}
	allTestSourceText := allTestSource.String()
	for _, required := range []string{
		"TestFinalSemanticArtifactVerificationCacheBindsExactBytesAndIsConcurrent",
		"TestFinalSemanticCampaignArtifactReferencesDecodeEachByteOnce",
		"TestFinalSemanticCampaignArtifactReferencesOwnDecodedInput",
		"TestFinalSemanticCampaignArtifactReferencesPreserveJSONValues",
		"TestFinalSemanticCampaignArtifactReferencesKeepDocumentAndDepthBounds",
		"TestFinalSemanticCampaignArtifactReferencesJoinEveryRecord",
		"TestFinalSemanticReplicatedEnvelopeVerifiesOwnedBytesOnce",
		"TestFinalSemanticReplicatedEnvelopePreservesEveryRejection",
		"TestFinalSemanticReplicatedEnvelopeRechecksCurrentIdentity",
		"TestFinalSemanticReplicatedEnvelopeHonorsCancellationAfterRead",
		"TestFinalNativeSourceDecodesEachPlanOnce",
		"TestFinalNativeSourcePlanReuseAuthenticatesChangedValidBytes",
		"TestFinalNativeSourcePlanReuseDoesNotCacheFailure",
		"TestFinalNativeSourcePlanReuseIsArchiveLocal",
		"TestFinalNativeSourcePlanReuseRejectsChangedBytes",
		"TestFinalNativeSourcePlanReuseRejectsRehashedBudget",
		"TestFinalCollectorIncludesCompletedSettlementTail",
		"TestFinalSettlementClosureLastWindowNeedsNoNextIntent",
		"TestFinalSettlementClosureRejectsRehashedProofOmission",
		"TestFinalSettlementClosureRejectsConflictingSuccessorTransition",
		"TestFinalSettlementClosureRejectsDomainCensusAndBoundaryChanges",
		"TestFinalSettlementClosureProofProjectionUsesExactEpochBounds",
		"TestFinalSettlementClosureWaitHonorsPublicationAndCancellation",
		"TestFinalSettlementClosureWaitAuthenticatesLastWindow",
		"TestFinalSettlementClosureCollectedGraphRejectsAttemptOmission",
		"TestFinalSemanticFixtureTerminalTransitionMatchesSuccessorMeasurement",
		"TestFinalAttemptFixtureLedgerMatchesDurableProductionWire",
		"TestReleaseSemanticCensusPinsSettlementClosureRegressions",
		"TestFinalSemanticFixtureRewardDecisionsFollowAllVerifiedCycles",
		"TestFinalSemanticFixtureLifecycleCensusPreservesVerifiedTop200Boundary",
		"TestFinalSemanticFixtureWorkersJoinAllCasesWithBoundedConcurrency",
		"TestFinalSemanticFixtureWorkersRejectNonReturningCases",
		"TestFinalSemanticFixtureHotkeyDecodeWorkIsBounded",
		"TestFinalSemanticFixtureHotkeyDecodeTracksExactBytes",
		"TestFinalSemanticFixtureHotkeyDecodeJoinsConcurrentReaders",
		"TestFinalSemanticFixtureGenerationLookupDoesNotAllocateCensus",
		"TestFinalSemanticFixtureChainCasesKeepExactCensusAndPrivateReaders",
		"TestFinalSemanticFixtureChainCasesJoinAllFailuresAndCancellation",
		"TestFinalFleetGenerationSourcePlanIndexDoesNotRecopyUnchangedBytes",
		"TestFinalFleetGenerationSourceRecordRetainsOwnedBytesAndDetectsChanges",
		"TestFinalFleetGenerationSourceRecordKeepsPathLookupAndMissingErrors",
		"TestFinalFleetLifecycleHeadAtUsesExactSettlementTransitions",
		"TestFinalSemanticFleetByUIDAtRejectsTerminalBackdatingAndAmbiguity",
		"TestFinalPayoutAssignmentsAtUsesExactLifecycleEpochMembership",
		"TestFinalFleetLifecyclePublicReplayRejectsEventAndVectorSubstitution",
		"TestFinalSemanticEvidenceFailsClosed",
		"TestFinalSemanticPathProofArtifactCount",
		"TestFinalSemanticPathProofArtifactRejectsMalformedTrailingJSON",
		"TestFinalSemanticPoolAuditDistinguishesUnderpaymentFromRecovery",
		"TestFinalSemanticPoolWeightPricesAuditedUsageAtTheConvictionZeroTier",
		"TestFinalSemanticPoolWeightBuilderRowsAgreeWithTheValidatorAndTheVerifier",
		"TestFinalSemanticDishonestDepositDecisionsAndPublicReplay",
		"TestFinalSemanticSettlementAccountingBindsBothHeadsAndEventDeltas",
		"TestFinalSemanticCarryModelFailsClosedOnAdjacentAccountingErrors",
		"TestFinalPublicChainVerificationRequiresTwoCanonicalOperatorOrigins",
		"TestFinalSemanticHistoricalCaptureUsesLiveDeploymentForZeroPlanBlock",
		"TestFinalSemanticHistoricalCoordinatorTargetCensusIncludesAllFinalizedActions",
		"TestFinalSemanticHistoricalCommitmentOracleScheduleBindsCalldataEventAndPostcondition",
		"TestFinalSemanticHistoricalReceiptArtifactRejectsEnvelopeAndLogMutations",
		"TestFinalSemanticHistoricalCoordinatorBaselinesReplayEveryInitialization",
		"TestFinalSemanticHistoricalCoordinatorReceiptTranscriptPinsExecutionHead",
		"TestFinalSemanticHistoricalCoordinatorTimelineArtifactRebuildsTransitions",
		"TestFinalSemanticHistoricalCoordinatorTimelineBindsExecutionAndPostState",
		"TestFinalSemanticHistoricalCoordinatorTimelineBuildsCompleteArchiveRanges",
		"TestFinalSemanticHistoricalCoordinatorTimelineCarriesLaterPlanCallAcrossOldUpgrade",
		"TestFinalSemanticHistoricalCoordinatorTimelineRejectsBrokenTransitionChain",
		"TestFinalSemanticHistoricalCoordinatorTimelineRejectsMixedUpgradeBlock",
		"TestFinalSemanticHistoricalCoordinatorTimelineRejectsSubstitutedBaseline",
		"TestFinalSemanticHistoricalOracleWindowArtifactRejectsBoundMutations",
		"TestFinalSemanticHistoricalOracleWindowDigestBindsPublicChronologyProjection",
		"TestFinalSemanticHistoricalOracleWindowTranscriptRejectsMutations",
		"TestFinalSemanticHistoricalOracleWindowOnChainBindsCoordinatorProxy",
		"TestFinalSemanticHistoricalReaderFactorySnapshotCannotMutateVerifiedCopy",
		"TestFinalSemanticHistoricalPlanHistoryRejectsBareNamespace",
		"TestFinalSemanticDeploymentBoundarySeparatesProxyHistoryFromReleaseGraph",
		"TestFinalSemanticDeploymentBoundaryRuntimeConfigsAreAcceptedByReleaseLoaders",
		"TestFinalSemanticHistoricalArtifactCensusIncludesCarriedFleetProofs",
		"TestFinalFleetGenerationSourceRetainsBothChallengerPostconditionsForReplay",
		"TestFinalSemanticBuilderDepositReceiptSelectsExactCumulativePrefix",
		"TestFinalSemanticBuilderDepositReceiptRejectsNonCanonicalAuditAmounts",
		"TestFinalSemanticBuilderDepositReceiptRejectsNonpositiveDepositEvent",
		"TestFinalSemanticBuilderDepositReceiptRejectsLaterDepositsWithinObservedHead",
		"TestFinalSemanticBuilderDepositReceiptExcludesHistoricalEmitterAndGeneration",
		"TestFinalSemanticBuilderBindsDishonestUnderpaymentToValidatorRecovery",
		"TestFinalSemanticBuilderRejectsIncompleteRecoveryValidatorCensus",
		"TestFinalSemanticBuilderChecksEveryRecoveryObservationHead",
		"TestFinalSemanticHeadUIDZeroIsValidAndStillUnique",
		"TestFinalSemanticHeadUIDZeroRejectsMismatchedRegistration",
		"TestFinalSemanticPoolUIDZeroIsValidAndStillUnique",
		"TestFinalSemanticValidatorUIDZeroIsValidAndStillUnique",
		"TestFinalSemanticValidatorUIDZeroRejectsMismatchedRegistration",
		"TestPublicScenarioBundleRequiresReplicatedOwnerCompletionCommit",
		"TestStateMismatchErrorPreservesCausesWithoutFormattingNilWraps",
		"TestSemanticMismatchBranchesNeverWrapPotentiallyNilErrors",
		"TestFinalEVMLogQueryRangesRespectOfficialInclusiveLimit",
		"TestFinalCollectedCoordinatorBaselinesRequireInitializerLog",
		"TestReleaseHistoryRuntimeArtifactsCoverExactReviewedVersionDomain",
		"TestProducerGatePinsCompleteAdversarialRegressions",
		"TestProducerGatePinsSyntheticEVMIdentityRegressions",
		"TestProducerGatePinsSemanticIntegrityRegressions",
		"TestProducerGatePinsExactBlockRuntimeClientRegressions",
		"TestProducerGatePinsExactBlockRuntimeClientRegressionsNativeStakeCoverage",
		"TestProducerGatePinsExactBlockRuntimeClientRegressionsNativeStakeStartup",
		"TestReleaseSemanticCensusPinsCompleteRegressionSourceGroups",
	} {
		selected, selectErr := releaseSelectedTestDeclarations(selector, []string{"func " + required + "(t *testing.T) {}\n"})
		if selectErr != nil || len(selected) != 1 || selected[0] != required {
			t.Errorf("semantic-integrity selector omits lifecycle proof %s", required)
		}
		if !strings.Contains(allTestSourceText, "func "+required+"(") {
			t.Errorf("semantic-integrity proof %s is absent from source", required)
		}
	}
	for _, censusCommand := range []string{
		`semantic_integrity_census="$sn_repo/sim-testnet/semantic-integrity-tests.txt"`,
		`semantic_integrity_actual="$(go test ./sim-testnet -list "$semantic_integrity_tests" | sed -n '/^Test/p' | LC_ALL=C sort)"`,
		`diff -u "$semantic_integrity_census" <(printf '%s\n' "$semantic_integrity_actual")`,
		`semantic-integrity selector matched no tests`,
	} {
		if strings.Count(script, censusCommand) != 1 {
			t.Errorf("producer gate has %d copies of %q, want exactly 1", strings.Count(script, censusCommand), censusCommand)
		}
	}
	if err := verifyReleaseSemanticExecutionOwners(script, selectedDeclarations, parallelRoots); err != nil {
		t.Fatalf("semantic replay lacks exact independently admitted owners: %v", err)
	}
	parallelSelector := "^(" + strings.Join(parallelRoots, "|") + ")$"
	for _, changedRoots := range [][]string{parallelRoots[1:], append(slices.Clone(parallelRoots), parallelRoots[0])} {
		changedSelector := "^(" + strings.Join(changedRoots, "|") + ")$"
		changed := strings.Replace(script, "semantic_parallel_tests='"+parallelSelector+"'", "semantic_parallel_tests='"+changedSelector+"'", 1)
		if err := verifyReleaseSemanticExecutionOwners(changed, selectedDeclarations, parallelRoots); err == nil {
			t.Fatal("semantic execution accepted an omitted or duplicated parallel root")
		}
	}
	for _, replacement := range []string{"", releaseGateSemanticOwnerSkip, " -skip '^Test'"} {
		changed := strings.Replace(script, releaseGateSemanticSerialSkip, replacement, 1)
		if err := verifyReleaseSemanticExecutionOwners(changed, selectedDeclarations, parallelRoots); err == nil {
			t.Fatal("semantic execution accepted combined or omitted replay owners", replacement)
		}
	}
	for _, owner := range []struct {
		phase    string
		job      string
		variable string
	}{
		{phase: "semantic_serial", job: "semantic-serial", variable: "semantic_integrity_tests"},
		{phase: "semantic_parallel", job: "semantic-parallel", variable: "semantic_parallel_tests"},
		{phase: "semantic_public_scenario", job: "semantic-public-scenario", variable: "semantic_public_scenario_tests"},
		{phase: "semantic_fleet_projection", job: "semantic-fleet-projection", variable: "semantic_fleet_projection_tests"},
		{phase: "semantic_runtime_configs", job: "semantic-runtime-configs", variable: "semantic_runtime_configs_tests"},
		{phase: "semantic_build_artifacts", job: "semantic-build-artifacts", variable: "semantic_build_artifacts_tests"},
		{phase: "semantic_pool_registration", job: "semantic-pool-registration", variable: "semantic_pool_registration_tests"},
	} {
		start := "release_gate_start " + owner.job + " release_phase_" + owner.phase
		for _, replacement := range []string{"# " + start, start + "\n" + start, "if false; then\n" + start + "\nfi", "release_phase_unused() {\n" + start + "\n}"} {
			if err := verifyReleaseSemanticExecutionOwners(strings.Replace(script, start, replacement, 1), selectedDeclarations, parallelRoots); err == nil {
				t.Fatal("semantic execution accepted altered job admission", replacement)
			}
		}
		for _, race := range []bool{false, true} {
			command, timeout := "go test", "15m"
			if race {
				command, timeout = "go test -race", "25m"
			}
			command += ` ./sim-testnet -run "$` + owner.variable + `" -count=1`
			if owner.phase == "semantic_serial" {
				command += releaseGateSemanticSerialSkip
			}
			command += " -parallel=4 -timeout " + timeout
			for _, replacement := range []string{
				"# " + command, command + "\n" + command, command + " || true", command + " -skip '^Test'",
				strings.Replace(command, "-timeout "+timeout, "-timeout 90m", 1),
				strings.Replace(command, "-count=1", "-count=0", 1),
				strings.Replace(command, "-parallel=4", "-parallel=8", 1),
			} {
				if strings.Count(script, command) != 1 {
					t.Fatal("semantic execution mutation lost its unique command", command)
				}
				if err := verifyReleaseSemanticExecutionOwners(strings.Replace(script, command, replacement, 1), selectedDeclarations, parallelRoots); err == nil {
					t.Fatal("semantic execution accepted altered mode ownership", replacement)
				}
			}
		}
	}
	wrapper := declarations["runFinalSemanticTestCases"]
	scheduler := declarations["runFinalSemanticTestCasesWithSpawn"]
	if err := verifyReleaseSemanticTestScheduler(wrapper, scheduler); err != nil {
		t.Fatal(err)
	}
	// Mutate only this parsed copy: losing either the worker bound or the
	// per-callback join must still be rejected by the structural gate itself.
	var workerLoop, callbackLoop *ast.RangeStmt
	ast.Inspect(scheduler.Body, func(node ast.Node) bool {
		loop, ok := node.(*ast.RangeStmt)
		if !ok {
			return true
		}
		if _, ok := loop.X.(*ast.CallExpr); ok {
			workerLoop = loop
		} else if source, ok := loop.X.(*ast.Ident); ok && source.Name == "indices" {
			callbackLoop = loop
		}
		return true
	})
	if workerLoop == nil || callbackLoop == nil {
		t.Fatal("semantic scheduler structural controls lost their loop targets")
	}
	bound := workerLoop.X
	workerLoop.X = ast.NewIdent("unboundedWorkers")
	boundErr := verifyReleaseSemanticTestScheduler(wrapper, scheduler)
	workerLoop.X = bound
	if boundErr == nil || !strings.Contains(boundErr.Error(), "bounded worker loop") {
		t.Fatalf("semantic scheduler accepted a lost worker bound: %v", boundErr)
	}
	statements := callbackLoop.Body.List
	callbackLoop.Body.List = statements[:len(statements)-1]
	joinErr := verifyReleaseSemanticTestScheduler(wrapper, scheduler)
	callbackLoop.Body.List = statements
	if joinErr == nil || !strings.Contains(joinErr.Error(), "joined callback") {
		t.Fatalf("semantic scheduler accepted a lost callback join: %v", joinErr)
	}
	chainReplay := declarations["TestFinalSemanticEvidenceBuildRenderAndArtifacts"]
	chainFactory := declarations["finalSemanticChainVerificationTestCases"]
	if err := verifyReleaseSemanticChainReplayCases(chainReplay, chainFactory); err != nil {
		t.Fatal(err)
	}
	// These parsed-source mutations must not evade the pin by leaving the
	// independent scheduler and callback-census regression tests intact.
	var factoryCall, schedulerCall *ast.CallExpr
	ast.Inspect(chainReplay.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, ok := call.Fun.(*ast.Ident); ok {
			switch name.Name {
			case "finalSemanticChainVerificationTestCases":
				factoryCall = call
			case "runFinalSemanticTestCases":
				schedulerCall = call
			}
		}
		return true
	})
	if factoryCall == nil || schedulerCall == nil {
		t.Fatal("main semantic replay structural controls lost their call targets")
	}
	fullVerifier := factoryCall.Args[1]
	factoryCall.Args[1] = ast.NewIdent("bypassFullChainVerification")
	verifierErr := verifyReleaseSemanticChainReplayCases(chainReplay, chainFactory)
	factoryCall.Args[1] = fullVerifier
	if verifierErr == nil {
		t.Fatal("main semantic replay accepted a bypassed full verifier")
	}
	boundedScheduler := schedulerCall.Fun
	schedulerCall.Fun = ast.NewIdent("runSerialSemanticTestCases")
	schedulerErr := verifyReleaseSemanticChainReplayCases(chainReplay, chainFactory)
	schedulerCall.Fun = boundedScheduler
	if schedulerErr == nil {
		t.Fatal("main semantic replay accepted a replaced bounded scheduler")
	}
	var chainInputs *ast.CompositeLit
	ast.Inspect(chainFactory.Body, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if ok && len(assignment.Lhs) == 1 && len(assignment.Rhs) == 1 {
			if name, ok := assignment.Lhs[0].(*ast.Ident); ok && name.Name == "inputs" {
				chainInputs, _ = assignment.Rhs[0].(*ast.CompositeLit)
			}
		}
		return true
	})
	if chainInputs == nil {
		t.Fatal("main semantic replay structural control lost its case census")
	}
	allChainInputs := chainInputs.Elts
	chainInputs.Elts = allChainInputs[:len(allChainInputs)-1]
	censusErr := verifyReleaseSemanticChainReplayCases(chainReplay, chainFactory)
	chainInputs.Elts = allChainInputs
	if censusErr == nil {
		t.Fatal("main semantic replay accepted an omitted chain case")
	}
	fixtureUsers := map[string]bool{"finalSemanticFixture": true}
	for changed := true; changed; {
		changed = false
		for caller, calls := range callees {
			if fixtureUsers[caller] {
				continue
			}
			for callee := range calls {
				if fixtureUsers[callee] {
					fixtureUsers[caller], changed = true, true
					break
				}
			}
		}
	}
	for name := range fixtureUsers {
		if !strings.HasPrefix(name, "Test") {
			continue
		}
		function := declarations[name]
		parallel := false
		if function != nil && len(function.Body.List) != 0 {
			if statement, ok := function.Body.List[0].(*ast.ExprStmt); ok {
				if call, ok := statement.X.(*ast.CallExpr); ok && len(call.Args) == 0 {
					if selector, ok := call.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Parallel" {
						identifier, ok := selector.X.(*ast.Ident)
						parallel = ok && identifier.Name == "t"
					}
				}
			}
		}
		if !parallel {
			t.Errorf("release-scale fixture consumer %s must start with t.Parallel under the bounded gate", name)
		}
	}
	if finalSemanticTestCaseWorkers != 4 {
		t.Fatalf("independent semantic view workers=%d, want exactly 4", finalSemanticTestCaseWorkers)
	}
	// Barriers prove useful concurrency, independent mutable snapshots, full
	// completion despite errors, and canonical reporting without sleep races.
	view := finalPublicScenarioTestView{
		objects: map[string][]byte{"object": []byte("immutable")}, commitVisible: map[int]bool{1: true},
		supplementHistory: map[int][]string{1: {"original"}}, objectOverrides: map[int]map[string][]byte{1: {"override": []byte("immutable")}},
	}
	started := make(chan struct{}, finalSemanticTestCaseWorkers)
	release := make(chan struct{})
	var completed atomic.Uint64
	cases := make([]finalSemanticTestCase, 2*finalSemanticTestCaseWorkers)
	caseErrs := make([]error, len(cases))
	for index := range cases {
		copy := view.snapshot()
		caseErrs[index] = fmt.Errorf("case%d", index)
		cases[index] = finalSemanticTestCase{name: fmt.Sprint(index), verify: func(context.Context) error {
			if index < finalSemanticTestCaseWorkers {
				started <- struct{}{}
				<-release
			}
			copy.objects["object"] = []byte("replaced")
			copy.commitVisible[1] = false
			copy.supplementHistory[1][0] = "replaced"
			copy.objectOverrides[1]["override"] = nil
			completed.Or(uint64(1) << index)
			return caseErrs[index]
		}}
	}
	done := make(chan []error, 1)
	go func() { done <- runFinalSemanticTestCases(context.Background(), cases) }()
	for range finalSemanticTestCaseWorkers {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			close(release)
			<-done
			t.Fatal("independent semantic views did not reach the explicit concurrency barrier")
		}
	}
	close(release)
	results := <-done
	if completed.Load() != uint64(1)<<len(cases)-1 || len(results) != len(cases) {
		t.Fatalf("semantic cases were skipped after a failure: completed=%b results=%d", completed.Load(), len(results))
	}
	for index, err := range results {
		if !errors.Is(err, caseErrs[index]) {
			t.Errorf("semantic result%d lost canonical failure order: %v", index, err)
		}
	}
	if string(view.objects["object"]) != "immutable" || !view.commitVisible[1] || view.supplementHistory[1][0] != "original" || string(view.objectOverrides[1]["override"]) != "immutable" {
		t.Fatal("parallel public-replay view poisoned another snapshot's mutable state")
	}
}

// Distinguish the synchronous pool-creation seam from its joined callback
// children; a callback Goexit must not require unbounded replacement workers.
func verifyReleaseSemanticTestScheduler(wrapper, scheduler *ast.FuncDecl) error {
	isName := func(node ast.Node, want string) bool {
		name, ok := node.(*ast.Ident)
		return ok && name.Name == want
	}
	if wrapper == nil || wrapper.Body == nil || len(wrapper.Body.List) != 1 || scheduler == nil || scheduler.Body == nil {
		return errors.New("bounded semantic test scheduler or its sole wrapper is missing")
	}
	returned, ok := wrapper.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(returned.Results) != 1 {
		return errors.New("semantic scheduler wrapper does not return its sole delegate")
	}
	delegate, ok := returned.Results[0].(*ast.CallExpr)
	if !ok || !isName(delegate.Fun, scheduler.Name.Name) || len(delegate.Args) != 3 || !isName(delegate.Args[0], "ctx") || !isName(delegate.Args[1], "cases") {
		return errors.New("semantic scheduler wrapper lost its exact context, cases, or spawn delegate")
	}
	launcher, ok := delegate.Args[2].(*ast.FuncLit)
	if !ok || len(launcher.Type.Params.List) != 1 || len(launcher.Type.Params.List[0].Names) != 1 || len(launcher.Body.List) != 1 {
		return errors.New("semantic scheduler wrapper lost its sole worker launcher")
	}
	launch, ok := launcher.Body.List[0].(*ast.GoStmt)
	if !ok || !isName(launch.Call.Fun, launcher.Type.Params.List[0].Names[0].Name) || len(launch.Call.Args) != 0 {
		return errors.New("semantic scheduler wrapper must launch exactly its supplied worker")
	}
	boundedLoops, workerStarts, callbackStarts := 0, 0, 0
	var boundedLoop *ast.RangeStmt
	ast.Inspect(scheduler.Body, func(node ast.Node) bool {
		if _, ok := node.(*ast.GoStmt); ok {
			callbackStarts++
		}
		if call, ok := node.(*ast.CallExpr); ok && isName(call.Fun, "spawn") {
			workerStarts++
		}
		loop, ok := node.(*ast.RangeStmt)
		if !ok {
			return true
		}
		call, ok := loop.X.(*ast.CallExpr)
		if !ok || !isName(call.Fun, "min") || len(call.Args) != 2 || !isName(call.Args[0], "finalSemanticTestCaseWorkers") {
			return true
		}
		length, ok := call.Args[1].(*ast.CallExpr)
		if ok && isName(length.Fun, "len") && len(length.Args) == 1 && isName(length.Args[0], "cases") {
			boundedLoops++
			boundedLoop = loop
		}
		return true
	})
	if boundedLoops != 1 || workerStarts != 1 || callbackStarts != 1 {
		return fmt.Errorf("semantic scheduler lost its sole bounded worker loop: bounded=%d starts=%d callbacks=%d", boundedLoops, workerStarts, callbackStarts)
	}
	var worker *ast.FuncLit
	for _, statement := range boundedLoop.Body.List {
		expression, ok := statement.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := expression.X.(*ast.CallExpr)
		if ok && isName(call.Fun, "spawn") && len(call.Args) == 1 {
			worker, _ = call.Args[0].(*ast.FuncLit)
		}
	}
	if worker == nil {
		return errors.New("semantic scheduler moved worker creation outside its bounded worker loop")
	}
	joinedCallbacks := 0
	ast.Inspect(worker.Body, func(node ast.Node) bool {
		loop, ok := node.(*ast.RangeStmt)
		if !ok || !isName(loop.X, "indices") {
			return true
		}
		for index, statement := range loop.Body.List {
			launch, ok := statement.(*ast.GoStmt)
			if !ok || index+1 != len(loop.Body.List)-1 {
				continue
			}
			callback, ok := launch.Call.Fun.(*ast.FuncLit)
			if !ok || len(launch.Call.Args) != 0 || len(callback.Body.List) != 2 {
				continue
			}
			completion, ok := callback.Body.List[0].(*ast.DeferStmt)
			if !ok || !isName(completion.Call.Fun, "close") || len(completion.Call.Args) != 1 {
				continue
			}
			completionChannel, ok := completion.Call.Args[0].(*ast.Ident)
			join, joinOK := loop.Body.List[index+1].(*ast.ExprStmt)
			if !ok || !joinOK {
				continue
			}
			receive, ok := join.X.(*ast.UnaryExpr)
			if ok && receive.Op == token.ARROW && isName(receive.X, completionChannel.Name) {
				joinedCallbacks++
			}
		}
		return true
	})
	if joinedCallbacks != 1 {
		return fmt.Errorf("semantic scheduler must retain exactly one joined callback per worker: got %d", joinedCallbacks)
	}
	return nil
}

// Pin the actual release-scale caller, not just its independently tested
// helper: all ten private-reader cases must reach the full verifier through
// the bounded, joined scheduler whose implementation is checked above.
func verifyReleaseSemanticChainReplayCases(replay, factory *ast.FuncDecl) error {
	if replay == nil || replay.Body == nil || factory == nil || factory.Body == nil {
		return errors.New("main semantic chain replay or its ten-case factory is missing")
	}
	isName := func(node ast.Node, want string) bool {
		name, ok := node.(*ast.Ident)
		return ok && name.Name == want
	}
	factoryCalls, schedulerCalls, directReplays := 0, 0, 0
	ast.Inspect(replay.Body, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallExpr); ok {
			switch {
			case isName(call.Fun, factory.Name.Name):
				factoryCalls++
			case isName(call.Fun, "runFinalSemanticTestCases"):
				schedulerCalls++
			case isName(call.Fun, "VerifyFinalSemanticEvidenceOnChain"):
				directReplays++
			}
		}
		return true
	})
	if factoryCalls != 1 || schedulerCalls != 1 || directReplays != 0 {
		return fmt.Errorf("main semantic replay lost its sole bounded full-verifier dispatch: factories=%d schedulers=%d direct=%d", factoryCalls, schedulerCalls, directReplays)
	}
	caseName, joined := "", false
	for _, statement := range replay.Body.List {
		if assignment, ok := statement.(*ast.AssignStmt); ok && len(assignment.Lhs) == 1 && len(assignment.Rhs) == 1 {
			call, ok := assignment.Rhs[0].(*ast.CallExpr)
			name, named := assignment.Lhs[0].(*ast.Ident)
			if ok && named && isName(call.Fun, factory.Name.Name) && len(call.Args) == 2 && isName(call.Args[0], "first") && isName(call.Args[1], "VerifyFinalSemanticEvidenceOnChain") {
				caseName = name.Name
			}
		}
		if loop, ok := statement.(*ast.RangeStmt); ok && caseName != "" {
			call, ok := loop.X.(*ast.CallExpr)
			if ok && isName(call.Fun, "runFinalSemanticTestCases") && len(call.Args) == 2 && isName(call.Args[1], caseName) && isName(loop.Key, "index") && isName(loop.Value, "err") {
				joined = true
			}
		}
	}
	if !joined {
		return errors.New("main semantic replay must report its full-verifier case results from the bounded scheduler in order")
	}
	wantNames := []string{"valid", "archive-unavailable", "applied-weight", "custody", "settlement-accounting", "owner-stake", "reserve-receipt", "epoch-deposit", "operator-version", "pool-expiry"}
	var inputs *ast.CompositeLit
	verifierCalls, validVerifierCalls := 0, 0
	ast.Inspect(factory.Body, func(node ast.Node) bool {
		if assignment, ok := node.(*ast.AssignStmt); ok && len(assignment.Lhs) == 1 && len(assignment.Rhs) == 1 && isName(assignment.Lhs[0], "inputs") {
			inputs, _ = assignment.Rhs[0].(*ast.CompositeLit)
		}
		if call, ok := node.(*ast.CallExpr); ok && isName(call.Fun, "verify") {
			verifierCalls++
			if len(call.Args) == 3 && isName(call.Args[0], "ctx") && isName(call.Args[1], "evidence") {
				if reader, ok := call.Args[2].(*ast.SelectorExpr); ok && isName(reader.X, "input") && reader.Sel.Name == "reader" {
					validVerifierCalls++
				}
			}
		}
		return true
	})
	if inputs == nil || len(inputs.Elts) != len(wantNames) || verifierCalls != 1 || validVerifierCalls != 1 {
		return errors.New("semantic chain case factory must retain exactly ten cases and its sole full-verifier callback")
	}
	for index, element := range inputs.Elts {
		input, ok := element.(*ast.CompositeLit)
		found := false
		if ok {
			for _, field := range input.Elts {
				entry, ok := field.(*ast.KeyValueExpr)
				if ok && isName(entry.Key, "name") {
					name, ok := entry.Value.(*ast.BasicLit)
					found = ok && name.Kind == token.STRING && name.Value == fmt.Sprintf("%q", wantNames[index])
				}
			}
		}
		if !found {
			return fmt.Errorf("semantic chain case %d must remain %q", index, wantNames[index])
		}
	}
	return nil
}

// Review the complete deployment, chronology, fleet, registration, and builder
// source groups independently of the checked-in list. A list regenerated from
// a weakened selector must still fail when it drops one of these regressions
// or the exact-byte artifact verification cache proofs.
func TestReleaseSemanticCensusPinsCompleteRegressionSourceGroups(t *testing.T) {
	for _, group := range []struct {
		pattern  string
		required string
	}{
		{pattern: "final_semantic_deployment_anchor_test.go", required: "^Test"},
		{pattern: "final_semantic_deployment_boundary_test.go", required: "^Test"},
		{pattern: "final_semantic_chronology*_test.go", required: "^Test"},
		{pattern: "final_semantic_public_chronology_test.go", required: "^Test"},
		{pattern: "final_semantic_historical_capture_test.go", required: "^Test"},
		{pattern: "final_semantic_fleet_generation*_test.go", required: "^Test"},
		{pattern: "final_semantic_fleet_renewal_test.go", required: "^Test"},
		{pattern: "final_semantic_lifecycle_renewal_test.go", required: "^Test"},
		{pattern: "final_semantic_coverage_v2_test.go", required: "^Test"},
		{pattern: "final_semantic_authority_v2_test.go", required: "^Test"},
		{pattern: "final_semantic_public_*v2_test.go", required: "^Test"},
		{pattern: "final_semantic_native*_test.go", required: "^Test"},
		{pattern: "final_semantic_registration_test.go", required: "^Test"},
		{pattern: "final_semantic_artifact_authority_test.go", required: "^Test"},
		{pattern: "final_semantic_source_builder_test.go", required: "^TestFinalSemanticBuilder"},
		{pattern: "final_semantic_evidence_test.go", required: "^TestFinal(SemanticArtifactVerificationCache|AttemptFixtureLedger)"},
		{pattern: "final_semantic_pool_weight_test.go", required: "^Test"},
		{pattern: "final_semantic_chain_fixture_test.go", required: "^Test"},
		{pattern: "final_semantic_path_proof_test.go", required: "^Test"},
		{pattern: "final_semantic_settlement_tail_test.go", required: "^Test"},
		{pattern: "final_semantic_settlement_closure_test.go", required: "^Test"},
		{pattern: "final_semantic_settlement_fixture_test.go", required: "^Test"},
		{pattern: "final_semantic_fixture_work_test.go", required: "^Test"},
		{pattern: "final_semantic_fixture_closure_reuse_test.go", required: "^Test"},
		{pattern: "final_semantic_commit_test.go", required: "^TestFinalSemanticOriginalClosure"},
		{pattern: "campaign_artifact_references_test.go", required: "^Test"},
		{pattern: "campaign_replica_verification_test.go", required: "^Test"},
		{pattern: "release_gate_validator_stake_test.go", required: "^Test"},
	} {
		paths, err := filepath.Glob(group.pattern)
		if err != nil || len(paths) == 0 {
			t.Fatalf("regression source group %s is absent: %v", group.pattern, err)
		}
		for _, path := range paths {
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyReleaseSourceTestCoverage(releaseSemanticIntegritySelector, group.required, []string{string(source)}); err != nil {
				t.Errorf("%s: %v", path, err)
			}
		}
	}
}

// A syntactically valid selector and exact recorded subset are insufficient
// when an adjacent declaration has escaped its independently reviewed group.
func TestReleaseSemanticCensusRejectsSourceSelectorOmissions(t *testing.T) {
	for _, control := range []struct {
		source   string
		omission string
	}{
		{source: "func TestFinalNativeAlpha(t *testing.T) {}\nfunc TestRenamedAdjacent(t *testing.T) {}\n", omission: "^TestFinalNative"},
		{source: "func TestProducerGatePinsExactBlockRuntimeClientRegressionsNativeStakeCoverage(t *testing.T) {}\nfunc TestProducerGatePinsExactBlockRuntimeClientRegressionsNativeStakeStartup(t *testing.T) {}\n", omission: "^TestProducerGatePinsExactBlockRuntimeClientRegressionsNativeStakeCoverage$"},
	} {
		if err := verifyReleaseSourceTestCoverage("^Test", "^Test", []string{control.source}); err != nil {
			t.Fatal(err)
		}
		for _, selector := range []string{control.omission, "^TestMissing$"} {
			if err := verifyReleaseSourceTestCoverage(selector, "^Test", []string{control.source}); err == nil {
				t.Errorf("source selector %q accepted an omitted regression", selector)
			}
		}
	}
}

// An exact reviewed list is accepted only when source selection and persisted
// ordering agree byte-for-entry.
func TestReleaseSemanticCensusAcceptsExactSortedSelection(t *testing.T) {
	sources := []string{
		"func TestFinalNativeZulu(t *testing.T) {}\nfunc TestUnselected(t *testing.T) {}\n",
		"func TestFinalNativeAlpha(t *testing.T) {}\n",
	}
	selected, err := releaseSelectedTestDeclarations(`^TestFinalNative`, sources)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"TestFinalNativeAlpha", "TestFinalNativeZulu"}
	if err := verifyReleaseSemanticCensus(want, selected); err != nil {
		t.Fatal(err)
	}
}

// An empty or nonmatching selector must fail before the producer can mistake
// a vacuous Go test invocation for evidence.
func TestReleaseSemanticCensusRejectsZeroSelection(t *testing.T) {
	for _, selector := range []string{"^TestMissing$", "^$"} {
		if _, err := releaseSelectedTestDeclarations(selector, []string{"func TestFinalNativeAlpha(t *testing.T) {}\n"}); err == nil {
			t.Errorf("selector %q accepted zero declarations", selector)
		}
	}
}

// Every addition, deletion, rename, duplicate, and ordering change is release
// fatal until the checked-in list receives explicit review.
func TestReleaseSemanticCensusRejectsDeclarationDrift(t *testing.T) {
	selected := []string{"TestFinalNativeAlpha", "TestFinalNativeBeta"}
	cases := []struct {
		label    string
		recorded []string
	}{
		{label: "missing", recorded: []string{"TestFinalNativeAlpha"}},
		{label: "added", recorded: []string{"TestFinalNativeAlpha", "TestFinalNativeBeta", "TestFinalNativeGamma"}},
		{label: "renamed", recorded: []string{"TestFinalNativeAlpha", "TestFinalNativeDelta"}},
		{label: "duplicate", recorded: []string{"TestFinalNativeAlpha", "TestFinalNativeAlpha"}},
		{label: "out of order", recorded: []string{"TestFinalNativeBeta", "TestFinalNativeAlpha"}},
	}
	for _, testCase := range cases {
		if err := verifyReleaseSemanticCensus(testCase.recorded, selected); err == nil {
			t.Errorf("%s census drift accepted", testCase.label)
		}
	}
	if _, err := releaseSelectedTestDeclarations(`^TestFinalNative`, []string{
		"func TestFinalNativeAlpha(t *testing.T) {}\n",
		"func TestFinalNativeAlpha(t *testing.T) {}\n",
	}); err == nil {
		t.Error("duplicate selected source declaration accepted")
	}
}

// Both release gates must detect whole-file and adjacent identifier rewrites
// before trying to compile the simulator package they can corrupt.
func TestReleaseGatesRunSourceIntegrityBeforeSimulatorCompile(t *testing.T) {
	for _, scriptPath := range []string{
		"../scripts/test-release-1.0-producer-gate.sh",
		"../scripts/test-release-1.0-local.sh",
	} {
		scriptBytes, err := os.ReadFile(scriptPath)
		if err != nil {
			t.Fatal(err)
		}
		script := string(scriptBytes)
		for _, command := range []string{
			"go test ./sim-testnet/sourceguard -count=1",
			"go run ./sim-testnet/sourceguard ./sim-testnet",
		} {
			if strings.Count(script, command) != 1 {
				t.Errorf("%s has %d copies of %q, want exactly 1", scriptPath, strings.Count(script, command), command)
			}
		}
		integrityIndex := strings.Index(script, "go run ./sim-testnet/sourceguard ./sim-testnet")
		compileIndex := strings.Index(script, "Go tests")
		if strings.Contains(scriptPath, "producer") {
			compileIndex = strings.Index(script, "compile complete simulator and validator graph")
		}
		if integrityIndex < 0 || compileIndex < 0 || integrityIndex >= compileIndex {
			t.Errorf("%s does not run source-integrity validation before simulator compilation", scriptPath)
		}
	}
}

// The command with longer, shorter, disabled and implicit deadlines than its
// own number of minutes.
func releaseGateChangedDeadlines(command string) []string {
	current := regexp.MustCompile(` -timeout ([0-9]+)m `).FindStringSubmatch(command)
	if current == nil {
		panic("release gate command has no deadline of minutes: " + command)
	}
	minutes, _ := strconv.Atoi(current[1])
	var changed []string
	for _, deadline := range []string{" -timeout " + strconv.Itoa(2*minutes) + "m ", " -timeout " + strconv.Itoa(minutes/2) + "m ", " -timeout 0 ", " "} {
		changed = append(changed, strings.Replace(command, current[0], deadline, 1))
	}
	return changed
}

// connect-all-normal runs the whole connect package in one process, with its
// measured deadline; its race run and the shuffled ordering run in shards.
var releaseGateConnectPackageJobs = []struct{ job, phase, command string }{
	{job: "connect-all-normal", phase: "connect_all_normal", command: "go test -count=1 -timeout 240m ."},
}

// The aggregate certificate retains process-global ordering and residue that
// shards erase: connect's normal run stays one process. Its race run, about
// ten hours, and the reproducible alternate ordering run in shards.
func TestAggregateGateRunsUnshardedConnectRaceCertificates(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-release-1.0-local.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	for _, job := range releaseGateConnectPackageJobs {
		if strings.Count(script, job.command) != 1 {
			t.Errorf("aggregate gate has %d copies of %q, want exactly 1", strings.Count(script, job.command), job.command)
		}
	}
}

// The connect package job is exactly its one unsharded command, admitted once,
// unconditionally, and refuses a longer, shorter, disabled or implicit
// deadline.
func TestReleaseGateConnectJobsKeepTheirDeadlines(t *testing.T) {
	t.Parallel()
	script := readReleaseGateLocalScript(t)
	for _, job := range releaseGateConnectPackageJobs {
		body := []string{`cd "$workspace/connect"`, job.command}
		if err := verifyReleaseGateExactPhase(script, job.job, job.phase, body); err != nil {
			t.Fatal(err)
		}
		for _, changed := range releaseGateChangedDeadlines(job.command) {
			if verifyReleaseGateExactPhase(strings.Replace(script, job.command, changed, 1), job.job, job.phase, body) == nil {
				t.Fatalf("%s accepted %q", job.job, changed)
			}
		}
	}
}

// A sibling release module can advance while the long race and Solidity gates
// are running. The final check must cover every module hashed by the release
// lock and occur after all other checked-in gate work.
func TestLocalReleaseGateRechecksCompleteWorkspaceAtEnd(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-release-1.0-local.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	assertReleaseConnectPolicySelector(t, script, "security_table_tests")
	if err := verifyReleaseGatePrivateServiceProfile(script); err != nil {
		t.Fatal(err)
	}
	const repositories = "release_repos=(sn server connect sdk glog quic-go goidenticons proxy userwireguard warp gvisor sidecar operator-core vault xops config)"
	if !strings.Contains(script, repositories) || !strings.Contains(script, `for repo in "${release_repos[@]}"`) {
		t.Fatal("local release gate does not check every release repository")
	}
	if !strings.Contains(script, `git -C "$workspace/$repo" diff --check`) || !strings.Contains(script, `git -C "$workspace/$repo" diff --cached --check`) {
		t.Fatal("local release gate does not check both unstaged and staged patches")
	}
	if !strings.Contains(script, `go list ./... | grep -Ev '^github[.]com/urnetwork/server/connect/sim-latency(/|$)'`) ||
		!strings.Contains(script, `go test "${server_packages[@]}" -run '^$'`) {
		t.Fatal("local release gate does not compile the executable server packages in SN scope")
	}
	for _, unrelated := range []string{`/baseline/verify.sh`, `go test ./connect/sim-latency`, `go test -race ./connect/sim-latency`} {
		if strings.Contains(script, unrelated) {
			t.Fatalf("SN release gate includes unrelated calibration qualification: %s", unrelated)
		}
	}
	if err := verifyReleaseGateSubtensorInfrastructureScope(script); err != nil {
		t.Fatal(err)
	}
	// A mapfile process substitution masks go-list/grep failure even under
	// `set -euo pipefail`, potentially turning a broken package census into an
	// empty successful compile gate. Materialize and validate the pipeline
	// result before splitting it into the argv array.
	if strings.Contains(script, `mapfile -t server_packages < <(go list`) ||
		!strings.Contains(script, `server_package_list="$(go list ./... | grep -Ev '^github[.]com/urnetwork/server/connect/sim-latency(/|$)')"`) ||
		!strings.Contains(script, `[[ -n "$server_package_list" ]]`) ||
		!strings.Contains(script, `mapfile -t server_packages <<<"$server_package_list"`) {
		t.Fatal("local release gate can mask a failed or empty executable server package census")
	}
	for _, required := range []string{
		"CoreStClient(BlockHashes|FinalizedHead|Epoch)",
		"StSyncChainEventsBatchesCanonicalEventBlocks",
		"StSyncChainEventsRejectsIncompleteCanonicalBatchBeforeMutation",
		"StAccountReconcile",
		"VerifySimulationAssignmentFilter(BlocksSeedPendingAndFutureAssignments|DoesNotAffectAnotherValidator)",
		"AuthNetworkClientFeedsConfiguredProxyEgressNamespace",
		"PaymentReconcile(SkipsStripeWithSKUOnlyVault|MalformedCredentialResourcesSkipAllStores)",
		"StripeReconcileCredentialsRequireNonblankAPIToken",
		"StTransactionIntentReservationUsesChainAccountNonceScope",
		"StTransactionAttemptCandidatesConvergeOnOneWinner",
		"StatsAlphaPriceURLIsMainnetOnly",
		"StatsGaugeVecReplaceDeletesStaleSeries",
		"go test -timeout 90m ./monitor -count=1",
		"go test -race -timeout 180m ./monitor -count=1",
		"ParallelEvalCancellationJoinsAttemptWorker",
		"PlatformTransportCloseAndWaitJoinsPendingDial",
		"StreamReplacementReceiveDoesNotJoinAndPublishesAfterOldExit",
		"AddrGeneratorCloseEndsTheWalk",
		"ClientCancelClosesContractManagerAdmission",
		"PeerConnectionResolveNetCancelsStunAndTurnLookups",
		"WebRtcPeerTeardownCancelsBlockedStunResolution",
		"PeerConnPionStartupAndTeardownAreSerialized",
		"WebRtcManagerCloseAndWaitReleasesOwnedResources",
		"WebRtcTestManagersHaveJoiningOwners",
		"P2pStreamProbeStreamSequenceCancelSynchronouslyWithdrawsReadiness",
		"ZZZNoPerInstanceLifecycleResidue",
		"BlockerGeneratedTables",
		"CfaaBlockedPrefix6Invariant",
		"CfaaInspectIcmp",
		"go test ./blocker ./security -count=1",
		"go test -race ./blocker ./security -count=1",
		"ApiCloseAndWaitJoinsRefreshWorker",
		"NetworkSpaceCloseJoinsClientStrategyRelease",
		"NetworkSpaceManagerReplacementDoesNotHoldStateLockDuringClose",
		"NetworkSpaceManagerStaleRemovePreservesReplacement",
		"NetworkSpaceManagerStaleActiveSelectionPreservesReplacement",
		"NetworkSpaceCloseJoinsAsyncLocalStateAndRejectsLateJob",
		"NetworkSpaceManagerCloseRejectsRacingUpdate",
		"SimProviderDisconnectJoinsPendingTransportDial",
		"SimProviderCloseJoinsPendingTransportDial",
		"DeviceLocalProviderCloseAndWaitJoinsAdmittedMigration",
		"DeviceLocalCloseAndWaitJoinsOwnedApiRefresh",
		"DeviceLocalCloseAndWaitJoinsDestinationGeneration",
		"SecurityPolicyMonitorCloseAndWaitJoinsRun",
		"DeviceLocalRpcManagerCloseAndWaitJoinsAccept",
		"DeviceRemoteRpcCloseAndWaitJoinsAdmittedCallback",
		"DeviceRemoteCloseAndWaitJoinsBlockedDial",
		"DeviceRemoteSetRpcServerRejectsAfterClose",
		"RpcClientCallParentCancellationClosesTransport",
		"DeviceLocalAppliesApiRefreshAndLogout",
		"DeviceRemoteAppliesStandaloneApiRefreshAndLogout",
		"ApiSubnetHeadlessBindings",
		"ApiHeadlessAuthAndProviderBindings",
		"ApiSubnetPoolClaimEscapesNoUserInputIntoQuery",
		"RedeemBalanceCodeDecodeAndClassify",
		"Stripe.*",
		"sdk/build",
		"go test ./cmd/mobileexports -count=1",
		"go test -race ./cmd/mobileexports -count=1",
		"sdk_sibling_contract_tests='^Test(SdkApiUrlsMatchServerRoutes|ApiAdminRoutesMatchTheServer|SdkModulesKeepConnectFingerprintDependencies|LicenseYmlUpToDate)$'",
		`go test . -run "$sdk_sibling_contract_tests" -count=1`,
		`go test -race . -run "$sdk_sibling_contract_tests" -count=1`,
		`cd "$workspace/sdk/js"`,
		`go run gen_openapi.go -spec "$workspace/connect/api/bringyour.yml" -check`,
		"go run gen_types.go -check",
		"go run gen_lag.go -check",
		"DatabaseTimeMatchesPostgresPrecision",
		"RouterRetainsDirectH3LoopbackSettings",
		"RouterDirectH3LoopbackCompletesHandshake",
		"TestConnectionVerifyEgressDisabledAvoidsVerifySettings",
		"ConnectQuicHandshakeLimitCountsUnvalidatedHandshakes",
		"ConnectHandlerBuildsUnvalidatedHandshakeLimitFromSettings",
		"TestAuthorizationLeaseAttributesOnlyItsAdmissionCheck",
		"TestConnectionVerifyEgressUsesControllerHashNamespace",
		"TestIncrementRateLimitWindowResetsAtExactBoundary",
		"TestPlatformPacketConnClampsQuic(SocketRequests|RequestToDeviceMemoryTarget)",
		"ProxyDeviceManagerSharesOneNetworkSpaceLifetime",
		"ProxyDeviceManagerCloseAndWaitJoinsOwnedNetworkSpace",
		"ProxyDeviceManagerCloseJoinsAdmittedOpenAndRejectsLateOpen",
		"ProxyDeviceManagerPreservesInjectedNetworkSpace",
		"WgClientStackCloseAndWaitJoinsTCPDispatcher",
		"TunnelAttemptCloseJoinsPumpBeforeGenerator",
		"TunnelAttemptCloseReleasesPartialConstruction",
		"go test -race ./connect",
		"export WARP_ENV=local",
		"export WARP_SERVICE=test",
		"go test -race ./controller -run \"$controller_db_tests\"",
		"go test -race ./model -run \"$model_db_tests\"",
		"go test -timeout 40m ./proxy -count=1",
		`go test -timeout 40m . ./cli/stnativefees ./controller ./model -run "$native_fee_settlement_tests" -count=1`,
		`go test -race -timeout 40m . ./cli/stnativefees ./controller ./model -run "$native_fee_settlement_tests" -count=1`,
	} {
		if !strings.Contains(script, required) {
			t.Errorf("local release gate omits operator regression %s", required)
		}
	}
	databaseIndex := strings.Index(script, `if [[ "${RUN_SERVER_DB_TESTS:-0}" == "1" ]]`)
	for _, databaseTest := range []string{
		"StSyncChainEventsBatchesCanonicalEventBlocks",
		"StSyncChainEventsRejectsIncompleteCanonicalBatchBeforeMutation",
		"StAccountReconcile",
		"VerifySimulationAssignmentFilter(BlocksSeedPendingAndFutureAssignments|DoesNotAffectAnotherValidator)",
		"AuthNetworkClientFeedsConfiguredProxyEgressNamespace",
		"PaymentReconcile(SkipsStripeWithSKUOnlyVault|MalformedCredentialResourcesSkipAllStores)",
		"TestConnectionVerifyEgressUsesControllerHashNamespace",
		"ConnectQuicSpoofedSourceSpendsNoRateLimit",
		"ConnectQuicValidatedSourceIsChargedAsBefore",
		"ConnectH3ListenerBoundsUnvalidatedHandshakeFlood",
		"ConnectStateQueryMetricActualHandshakes",
		"TestIncrementRateLimitWindowResetsAtExactBoundary",
		"StTransactionIntentReservationUsesChainAccountNonceScope",
		"StTransactionAttemptCandidatesConvergeOnOneWinner",
		"go test -timeout 90m ./monitor -count=1",
		"go test -race -timeout 180m ./monitor -count=1",
		`go test -timeout 40m . ./cli/stnativefees ./controller ./model -run "$native_fee_settlement_tests" -count=1`,
		`go test -race -timeout 40m . ./cli/stnativefees ./controller ./model -run "$native_fee_settlement_tests" -count=1`,
	} {
		if testIndex := strings.Index(script, databaseTest); databaseIndex < 0 || testIndex <= databaseIndex {
			t.Errorf("database-backed operator regression %s is outside the isolated database gate", databaseTest)
		}
	}
	patchIndex := strings.LastIndex(script, `echo "[release-1.0] patch hygiene"`)
	lockIndex := strings.LastIndex(script, `go test ./sim-testnet -run '^TestReleaseLockMatchesCheckout$' -count=1`)
	passedIndex := strings.LastIndex(script, `echo "[release-1.0] local release gate passed"`)
	if patchIndex < 0 || lockIndex <= patchIndex || passedIndex <= lockIndex {
		t.Fatalf("final release-lock ordering patch=%d lock=%d passed=%d", patchIndex, lockIndex, passedIndex)
	}
}

// The gate admits stateful tests only through its owned service environment;
// inherited or literal authorities cannot replace the private preflight.
func verifyReleaseGatePrivateServiceProfile(script string) error {
	for _, forbidden := range []string{
		"local-pg.bringyour.com", "local-redis.bringyour.com",
		"BRINGYOUR_POSTGRES_HOSTNAME=", "BRINGYOUR_REDIS_HOSTNAME=",
	} {
		if strings.Contains(script, forbidden) {
			return fmt.Errorf("release gate overrides private service authority with %q", forbidden)
		}
	}
	previous, phase, manifest := -1, -1, -1
	for _, command := range []string{
		`release_gate_services_start "$release_gate_root" "$workspace" "$sn_repo/deploy/testnet/release.lock.yml"`,
		`export RELEASE_GATE_SERVICE_ENV="$release_gate_service_root/environment.sh"`,
		`release_phase_server_db() {`,
		`export WARP_ENV=local`,
		`export WARP_SERVICE=test`,
		`source "$RELEASE_GATE_SERVICE_ENV"`,
		`source "$workspace/server/test-env.sh"`,
		`test_env_validate_suite_resource_manifest "$TEST_ENV_SUITE_RESOURCE_MANIFEST" "$WARP_VAULT_HOME" "$WARP_CONFIG_HOME"`,
		`release_gate_start server-db release_phase_server_db`,
	} {
		// Sibling history owners install the same private profile independently.
		// Bind these steps to this phase; global matches can borrow another job.
		search, offset := script, 0
		if phase >= 0 && command != `release_gate_start server-db release_phase_server_db` {
			end := regexp.MustCompile(`(?m)^[\t ]*\}[\t ]*$`).FindStringIndex(script[phase:])
			if end == nil {
				return fmt.Errorf("release gate private-service phase is incomplete")
			}
			search, offset = script[phase:phase+end[0]], phase
		}
		pattern := regexp.MustCompile(`(?m)^[\t ]*` + regexp.QuoteMeta(command) + `[\t ]*$`)
		matches := pattern.FindAllStringIndex(search, -1)
		if len(matches) != 1 || matches[0][0]+offset <= previous {
			return fmt.Errorf("release gate must retain one ordered private-service step %q", command)
		}
		previous = matches[0][0] + offset
		if command == `release_phase_server_db() {` {
			phase = previous
		}
		if strings.HasPrefix(command, "test_env_validate_suite_resource_manifest ") {
			manifest = previous
		}
	}
	firstTest := strings.Index(script[phase:], "go test ")
	phaseEnd := regexp.MustCompile(`(?m)^[\t ]*\}[\t ]*$`).FindStringIndex(script[phase:])
	if firstTest < 0 || phaseEnd == nil || phase+firstTest <= manifest || phase+phaseEnd[0] <= phase+firstTest || phase+phaseEnd[0] >= previous {
		return fmt.Errorf("release gate stateful tests do not follow private preflight and manifest inside their admitted phase")
	}
	return nil
}

// The exact binding generator must fail before runtime attestation and long
// language suites, not near the end after their work has already completed.
func TestReleaseGatesPreflightBindingToolBeforeLongWork(t *testing.T) {
	testCases := []struct {
		path          string
		sourceMarker  string
		runtimeMarker string
		longMarker    string
	}{
		{
			path:          "../scripts/test-release-1.0-local.sh",
			sourceMarker:  "source-freeze preflight",
			runtimeMarker: "runtime 454 source attestation",
			longMarker:    "sn Go tests",
		},
		{
			path:          "../scripts/test-release-1.0-producer-gate.sh",
			sourceMarker:  "source-freeze preflight",
			runtimeMarker: "runtime 454 source attestation",
			longMarker:    "compile complete simulator and validator graph",
		},
	}
	const preflight = `"$sn_repo/stabi/generate.sh" --preflight`
	for _, testCase := range testCases {
		scriptBytes, err := os.ReadFile(testCase.path)
		if err != nil {
			t.Fatal(err)
		}
		script := string(scriptBytes)
		if count := strings.Count(script, preflight); count != 1 {
			t.Errorf("%s binding preflight count = %d, want 1", testCase.path, count)
			continue
		}
		sourceIndex := strings.Index(script, testCase.sourceMarker)
		preflightIndex := strings.Index(script, preflight)
		runtimeIndex := strings.Index(script, testCase.runtimeMarker)
		longIndex := strings.Index(script, testCase.longMarker)
		if sourceIndex < 0 || preflightIndex <= sourceIndex || runtimeIndex <= preflightIndex || longIndex <= preflightIndex {
			t.Errorf("%s preflight ordering source=%d preflight=%d runtime=%d long=%d", testCase.path, sourceIndex, preflightIndex, runtimeIndex, longIndex)
		}
	}
}

// The complete race package, then its five name-pattern owners, exhausted
// their 90-minute clocks at gate load. Every root, including future roots, now
// runs in exactly one of the simulator's race shards, each admitted with its
// own deadline.
func TestLocalReleaseGateAllowsCompleteSimulatorRaceSuite(t *testing.T) {
	t.Parallel()
	if err := verifyReleaseGateShardJobs(readReleaseGateLocalScript(t), releaseGateSimulatorRaceShards); err != nil {
		t.Fatal(err)
	}
	verifyReleaseGateShardsPartition(t, releaseGateSimulatorRaceShards, 1000)
}

// Keeps the additive contract-lane diagnostic in both release paths instead
// of merely compiling its regression without executing it.
func TestReleaseGatesExerciseContractSenderRoleDiagnostic(t *testing.T) {
	testCases := []struct {
		path     string
		commands []string
	}{
		{
			path: "../scripts/test-release-1.0-local.sh",
			commands: []string{
				`go test . -run "$contract_sender_diagnostic_tests" -count=1`,
				`go test -race . -run "$contract_sender_diagnostic_tests" -count=1`,
			},
		},
		{
			path: "../scripts/test-release-1.0-producer-gate.sh",
			commands: []string{
				`go test . -run '^TestCreateContractReportsSenderSequenceRole$' -count=1`,
			},
		},
	}
	for _, testCase := range testCases {
		scriptBytes, err := os.ReadFile(testCase.path)
		if err != nil {
			t.Errorf("read %s: %v", testCase.path, err)
			continue
		}
		script := string(scriptBytes)
		if testCase.path == "../scripts/test-release-1.0-local.sh" && !strings.Contains(script, `contract_sender_diagnostic_tests='^TestCreateContractReportsSenderSequenceRole$'`) {
			t.Errorf("%s lacks the exact contract sender diagnostic selector", testCase.path)
		}
		for _, command := range testCase.commands {
			if strings.Count(script, command) != 1 {
				t.Errorf("%s contains %d copies of %q, want 1", testCase.path, strings.Count(script, command), command)
			}
		}
	}
}

// The reviewed classification of every tracked Go module in the release
// repositories. A module is live when a released binary or library builds from
// it; the source freeze verifies each live module tidy and only inventories
// the others.
var releaseSourceFreezeLiveModules = []string{
	"connect", "connect/sctp", "connect/yamux", "glog", "goidenticons", "operator-core", "operator-core/coretest", "proxy", "quic-go",
	"sdk", "sdk/build", "sdk/cgo", "sdk/js", "server", "server/third_party/go-redis", "server/third_party/pgx", "server/third_party/utls",
	"sidecar", "sidecar/smtpproof", "sidecar/third_party/go-sev-guest", "sidecar/third_party/go-smtp", "sidecar/third_party/go-tdx-guest",
	"sidecar/third_party/logger", "sidecar/third_party/mox", "sidecar/third_party/rrule-go", "sn",
	"sn/third_party/go-substrate-rpc-client", "sn/third_party/npipe", "userwireguard", "warp", "xops/echo",
}

var releaseSourceFreezeNonReleaseModules = []string{
	"connect/tools/flightgate-devices", "connect/vlessinterop", "sdk/cgo/build", "sdk/egress",
	"sdk/packaging", "sdk/tools/regionorder", "server/connect/sim-latency/baseline",
	"server/connect/sim-latency/baseline/prelaunch-cold-r9-2026-10-25/principal-reproduction",
	"server/tools/competition-census-memory-projector", "server/tools/competition-qa-capacity-guard",
	"server/tools/competition-qualification-index", "server/tools/competition-worker-image-archive",
	"sidecar/cli", "sidecar/goapp/testdata/notes", "sidecar/mlsinterop",
}

// The gVisor fork reaches release binaries through local replacements: its
// repository provenance is checked, and its untidy module is only inventoried.
var releaseSourceFreezeForkModules = []string{"gvisor"}

// One of the freeze script's module arrays, in its declared order.
func releaseSourceFreezeModuleArray(t *testing.T, script, name string) []string {
	t.Helper()
	declarations := regexp.MustCompile(`(?m)^`+name+`=\(([^)]*)\)$`).FindAllStringSubmatch(script, -1)
	if len(declarations) != 1 {
		t.Fatalf("source freeze declares %s %d times, want 1", name, len(declarations))
	}
	return strings.Fields(declarations[0][1])
}

// Construct all sixteen repositories and every classified Go module without
// making ordinary tests depend on the developer's current dirty worktree.
func releaseSourceFreezeFixture(t *testing.T) string {
	t.Helper()
	configCount := 0
	if value, present := os.LookupEnv("GIT_CONFIG_COUNT"); present {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			t.Fatalf("invalid inherited Git configuration count: %q", value)
		}
		configCount = parsed
	}
	workspace := t.TempDir()
	remoteRoot := filepath.Join(workspace, ".release-remotes")
	if err := os.MkdirAll(remoteRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	var rewrites [][2]string
	branches := map[string]string{
		"sn": "main", "server": "main", "connect": "main", "sdk": "main",
		"glog": "master", "quic-go": "main", "goidenticons": "main", "proxy": "main", "userwireguard": "master",
		"warp": "main", "gvisor": "go", "sidecar": "main", "operator-core": "main", "vault": "main", "xops": "main", "config": "main",
	}
	origins := map[string]string{
		"sn": "urfoundation/sn", "server": "urnetwork/server",
		"connect": "urnetwork/connect", "sdk": "urnetwork/sdk", "glog": "urnetwork/glog", "quic-go": "urnetwork/quic-go",
		"goidenticons": "urnetwork/goidenticons", "proxy": "urnetwork/proxy", "userwireguard": "urnetwork/userwireguard",
		"warp": "urnetwork/warp", "gvisor": "urnetwork/gvisor", "sidecar": "urnetwork/sidecar", "operator-core": "urnetwork/operator-core",
		"vault": "urnetwork/vault", "xops": "urnetwork/xops", "config": "urnetwork/config",
	}
	modules := slices.Concat(releaseSourceFreezeLiveModules, releaseSourceFreezeNonReleaseModules, releaseSourceFreezeForkModules)
	for repo, branch := range branches {
		root := filepath.Join(workspace, repo)
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, module := range modules {
			if module != repo && !strings.HasPrefix(module, repo+"/") {
				continue
			}
			moduleRoot := filepath.Join(workspace, filepath.FromSlash(module))
			if err := os.MkdirAll(moduleRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			moduleName := "example.invalid/" + strings.ReplaceAll(module, "/", "-")
			if err := os.WriteFile(filepath.Join(moduleRoot, "go.mod"), []byte("module "+moduleName+"\n\ngo 1.24\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if repo == "server" {
			archiveRoot := filepath.Join(root, "connect", "sim-latency", "baseline")
			readme := "Preserved measurement inputs are Go test source files.\nThe module file is covered by the manifest.\n"
			if err := os.WriteFile(filepath.Join(archiveRoot, "README.md"), []byte(readme), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(archiveRoot, "MANIFEST.sha256"), []byte("fixture\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(archiveRoot, "verify.sh"), []byte("#!/usr/bin/env bash\nset -euo pipefail\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		runTestGit(t, root, "init", "-q", "-b", branch)
		runTestGit(t, root, "add", ".")
		runTestGit(t, root, "commit", "-qm", "fixture source")
		originURL := "git@github.com:" + origins[repo] + ".git"
		if repo == "server" {
			originURL = "https://github.com/" + origins[repo] + ".git"
		}
		runTestGit(t, root, "config", "remote.origin.url", originURL)
		runTestGit(t, root, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
		runTestGit(t, root, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
		runTestGit(t, root, "config", "branch."+branch+".remote", "origin")
		runTestGit(t, root, "config", "branch."+branch+".merge", "refs/heads/"+branch)
		bareRoot := filepath.Join(remoteRoot, repo+".git")
		command := exec.Command("git", "clone", "--bare", "-q", root, bareRoot)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("create %s fixture remote: %v\n%s", repo, err, output)
		}
		rewrites = append(rewrites, [2]string{"url.file://" + filepath.ToSlash(bareRoot) + ".insteadOf", originURL})
	}
	// Append only local transport rewrites. Replacing the global configuration
	// would discard the caller's identity before later fixture commits.
	for index, rewrite := range rewrites {
		suffix := strconv.Itoa(configCount + index)
		t.Setenv("GIT_CONFIG_KEY_"+suffix, rewrite[0])
		t.Setenv("GIT_CONFIG_VALUE_"+suffix, rewrite[1])
	}
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(configCount+len(rewrites)))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// A Git version without these rewrite controls must refuse the GitHub
	// transport rather than fetch from or push to it.
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	return workspace
}

// The freeze command accepts a complete clean fixture and emits an exact
// sixteen-repository revision/upstream snapshot.
func TestReleaseSourceFreezeRecordsCompleteCleanWorkspace(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	command := exec.Command("../scripts/check-release-source-freeze.sh", workspace)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("clean source freeze: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 16 {
		t.Fatalf("source freeze recorded %d repositories, want 16: %s", len(lines), output)
	}
	expectedOrigins := map[string]string{
		"sn": "github.com/urfoundation/sn", "server": "github.com/urnetwork/server",
		"connect": "github.com/urnetwork/connect", "sdk": "github.com/urnetwork/sdk", "glog": "github.com/urnetwork/glog", "quic-go": "github.com/urnetwork/quic-go",
		"goidenticons": "github.com/urnetwork/goidenticons", "proxy": "github.com/urnetwork/proxy", "userwireguard": "github.com/urnetwork/userwireguard",
		"warp": "github.com/urnetwork/warp", "gvisor": "github.com/urnetwork/gvisor", "sidecar": "github.com/urnetwork/sidecar",
		"operator-core": "github.com/urnetwork/operator-core", "vault": "github.com/urnetwork/vault",
		"xops": "github.com/urnetwork/xops", "config": "github.com/urnetwork/config",
	}
	seen := map[string]bool{}
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(fields[1]) ||
			!strings.HasPrefix(fields[2], "origin/") || fields[3] != expectedOrigins[fields[0]] {
			t.Fatalf("non-canonical source freeze record %q", line)
		}
		if seen[fields[0]] {
			t.Fatalf("duplicate source freeze record %q", line)
		}
		seen[fields[0]] = true
	}
	for name := range expectedOrigins {
		if !seen[name] {
			t.Errorf("source freeze omitted %s", name)
		}
	}
}

// Warp is needed by the server's full module graph even when the simulator
// does not launch the separate server/alt entry point.
func TestReleaseSourceFreezeRequiresWarpProvenance(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	warpRoot := filepath.Join(workspace, "warp")
	run := func(want string) {
		t.Helper()
		output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
		if err == nil || !strings.Contains(string(output), want) {
			t.Fatalf("Warp source admission wanted %q: %v\n%s", want, err, output)
		}
	}
	retained := filepath.Join(workspace, ".retained-warp")
	if err := os.Rename(warpRoot, retained); err != nil {
		t.Fatal(err)
	}
	run("release repository is missing or not a Git checkout: " + warpRoot)
	output, err := exec.Command("bash", "-c", `set -euo pipefail; source ../scripts/release-gate-jobs.sh; workspace="$1"; release_gate_diagnostic_inventory`, "bash", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "incomplete diagnostic Git checkout: warp") {
		t.Fatalf("diagnostic inventory omitted the missing Warp checkout: %v\n%s", err, output)
	}
	if err := os.Rename(retained, warpRoot); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(warpRoot, "README.md")
	if err := os.WriteFile(readme, []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("tracked, staged, or untracked changes: warp")
	if err := os.WriteFile(readme, []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, warpRoot, "config", "remote.origin.url", "git@github.com:attacker/warp.git")
	run("origin github.com/attacker/warp, want github.com/urnetwork/warp")
	runTestGit(t, warpRoot, "config", "remote.origin.url", "git@github.com:urnetwork/warp.git")
	if err := os.WriteFile(readme, []byte("unpublished\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, warpRoot, "add", "README.md")
	runTestGit(t, warpRoot, "commit", "-qm", "unpublished Warp source")
	run("is not reachable from origin/main")
}

// Release builds compile the gVisor fork through the local replacements of SN
// and the server, so the freeze holds it to the same provenance as every other
// repository: present, clean, the reviewed origin and published on origin/go.
// Its own module is inventoried and never verified tidy.
func TestReleaseSourceFreezeRequiresGvisorProvenance(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	gvisorRoot := filepath.Join(workspace, "gvisor")
	// The fork requires a module it never imports, which go mod tidy drops.
	manifest := "module example.invalid/gvisor\n\ngo 1.24\n\nrequire example.invalid/glog v0.0.0\n\nreplace example.invalid/glog => ../glog\n"
	if err := os.WriteFile(filepath.Join(gvisorRoot, "go.mod"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, gvisorRoot, "commit", "-qam", "leave the fork untidy")
	runTestGit(t, gvisorRoot, "update-ref", "refs/remotes/origin/go", "HEAD")
	runTestGit(t, gvisorRoot, "push", "-q", "--force", "origin", "HEAD:refs/heads/go")
	var stderr strings.Builder
	command := exec.Command("../scripts/check-release-source-freeze.sh", workspace)
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("published gVisor fork was refused: %v\n%s", err, stderr.String())
	}
	if !regexp.MustCompile(`(?m)^gvisor\t[0-9a-f]{40}\torigin/go\tgithub\.com/urnetwork/gvisor$`).Match(output) {
		t.Fatalf("source freeze did not record the gVisor fork's provenance:\n%s", output)
	}
	if strings.Contains(stderr.String(), "verify tidy Go module: gvisor") {
		t.Fatalf("source freeze verified the inventoried gVisor fork tidy:\n%s", stderr.String())
	}
	run := func(want string) {
		t.Helper()
		output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
		if err == nil || !strings.Contains(string(output), want) {
			t.Fatalf("gVisor source admission wanted %q: %v\n%s", want, err, output)
		}
	}
	retained := filepath.Join(workspace, ".retained-gvisor")
	if err := os.Rename(gvisorRoot, retained); err != nil {
		t.Fatal(err)
	}
	run("release repository is missing or not a Git checkout: " + gvisorRoot)
	inventory, err := exec.Command("bash", "-c", `set -euo pipefail; source ../scripts/release-gate-jobs.sh; workspace="$1"; release_gate_diagnostic_inventory`, "bash", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(inventory), "incomplete diagnostic Git checkout: gvisor") {
		t.Fatalf("diagnostic inventory omitted the missing gVisor checkout: %v\n%s", err, inventory)
	}
	if err := os.Rename(retained, gvisorRoot); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(gvisorRoot, "README.md")
	if err := os.WriteFile(readme, []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("tracked, staged, or untracked changes: gvisor")
	if err := os.WriteFile(readme, []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A copied checkout without its remote cannot establish provenance.
	runTestGit(t, gvisorRoot, "config", "--unset", "remote.origin.url")
	run("release repository gvisor has unsupported origin URL: ")
	runTestGit(t, gvisorRoot, "config", "remote.origin.url", "git@github.com:google/gvisor.git")
	run("origin github.com/google/gvisor, want github.com/urnetwork/gvisor")
	runTestGit(t, gvisorRoot, "config", "remote.origin.url", "git@github.com:urnetwork/gvisor.git")
	if err := os.WriteFile(readme, []byte("unpublished\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, gvisorRoot, "add", "README.md")
	runTestGit(t, gvisorRoot, "commit", "-qm", "unpublished gVisor source")
	run("is not reachable from origin/go")
}

// SN and the server compile the sidecar checkout through their local
// replacements of the sidecar module and its smtpproof module, so the freeze
// holds it to every repository's provenance: present, clean, the reviewed
// origin and published on origin/main. It verifies those two modules, the
// go-smtp fork and the mox subset tidy, and only inventories the ur binary's
// and the test peers'.
func TestReleaseSourceFreezeRequiresSidecarProvenance(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	sidecarRoot := filepath.Join(workspace, "sidecar")
	for _, module := range []string{"sidecar/cli", "sidecar/mlsinterop"} {
		releaseSourceFreezeUntidyModule(t, workspace, module)
	}
	var stderr strings.Builder
	command := exec.Command("../scripts/check-release-source-freeze.sh", workspace)
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("published sidecar checkout was refused: %v\n%s", err, stderr.String())
	}
	if !regexp.MustCompile(`(?m)^sidecar\t[0-9a-f]{40}\torigin/main\tgithub\.com/urnetwork/sidecar$`).Match(output) {
		t.Fatalf("source freeze did not record the sidecar checkout's provenance:\n%s", output)
	}
	verified := []string{}
	for _, match := range regexp.MustCompile(`(?m)^verify tidy Go module: (sidecar.*)$`).FindAllStringSubmatch(stderr.String(), -1) {
		verified = append(verified, match[1])
	}
	if !slices.Equal(verified, []string{"sidecar", "sidecar/smtpproof", "sidecar/third_party/go-smtp", "sidecar/third_party/mox"}) {
		t.Fatalf("source freeze verified %q of the sidecar's modules tidy, want the module, smtpproof, go-smtp and mox", verified)
	}
	run := func(want string) {
		t.Helper()
		output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
		if err == nil || !strings.Contains(string(output), want) {
			t.Fatalf("sidecar source admission wanted %q: %v\n%s", want, err, output)
		}
	}
	retained := filepath.Join(workspace, ".retained-sidecar")
	if err := os.Rename(sidecarRoot, retained); err != nil {
		t.Fatal(err)
	}
	run("release repository is missing or not a Git checkout: " + sidecarRoot)
	inventory, err := exec.Command("bash", "-c", `set -euo pipefail; source ../scripts/release-gate-jobs.sh; workspace="$1"; release_gate_diagnostic_inventory`, "bash", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(inventory), "incomplete diagnostic Git checkout: sidecar") {
		t.Fatalf("diagnostic inventory omitted the missing sidecar checkout: %v\n%s", err, inventory)
	}
	if err := os.Rename(retained, sidecarRoot); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(sidecarRoot, "README.md")
	if err := os.WriteFile(readme, []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("tracked, staged, or untracked changes: sidecar")
	if err := os.WriteFile(readme, []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, sidecarRoot, "config", "remote.origin.url", "git@github.com:someone/sidecar.git")
	run("origin github.com/someone/sidecar, want github.com/urnetwork/sidecar")
	runTestGit(t, sidecarRoot, "config", "remote.origin.url", "git@github.com:urnetwork/sidecar.git")
	if err := os.WriteFile(readme, []byte("unpublished\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, sidecarRoot, "add", "README.md")
	runTestGit(t, sidecarRoot, "commit", "-qm", "unpublished sidecar source")
	run("is not reachable from origin/main")
	// Published, the module itself is still verified tidy: one that requires a
	// module it never imports is refused at the sidecar module.
	manifest := "module example.invalid/sidecar\n\ngo 1.24\n\nrequire example.invalid/glog v0.0.0\n\nreplace example.invalid/glog => ../glog\n"
	if err := os.WriteFile(filepath.Join(sidecarRoot, "go.mod"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, sidecarRoot, "commit", "-qam", "leave the sidecar module untidy")
	runTestGit(t, sidecarRoot, "update-ref", "refs/remotes/origin/main", "HEAD")
	runTestGit(t, sidecarRoot, "push", "-q", "--force", "origin", "HEAD:refs/heads/main")
	untidy, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(untidy), "-require example.invalid/glog v0.0.0") {
		t.Fatalf("untidy sidecar module was accepted or refused without its tidy difference: %v\n%s", err, untidy)
	}
	stopped := regexp.MustCompile(`(?m)^verify tidy Go module: (.+)$`).FindAllStringSubmatch(string(untidy), -1)
	if len(stopped) == 0 || stopped[len(stopped)-1][1] != "sidecar" {
		t.Fatalf("source freeze did not stop at the untidy sidecar module:\n%s", untidy)
	}
}

// Connect and the server import URnetwork's quic-go from its own repository,
// so the freeze holds it to the same provenance as every other repository:
// present, clean, the reviewed origin rather than upstream quic-go, and
// published on origin/main.
func TestReleaseSourceFreezeRequiresQuicGoProvenance(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	quicRoot := filepath.Join(workspace, "quic-go")
	output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).Output()
	if err != nil {
		t.Fatalf("published quic-go fork was refused: %v", err)
	}
	if !regexp.MustCompile(`(?m)^quic-go\t[0-9a-f]{40}\torigin/main\tgithub\.com/urnetwork/quic-go$`).Match(output) {
		t.Fatalf("source freeze did not record quic-go's provenance:\n%s", output)
	}
	run := func(want string) {
		t.Helper()
		output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
		if err == nil || !strings.Contains(string(output), want) {
			t.Fatalf("quic-go source admission wanted %q: %v\n%s", want, err, output)
		}
	}
	retained := filepath.Join(workspace, ".retained-quic-go")
	if err := os.Rename(quicRoot, retained); err != nil {
		t.Fatal(err)
	}
	run("release repository is missing or not a Git checkout: " + quicRoot)
	inventory, err := exec.Command("bash", "-c", `set -euo pipefail; source ../scripts/release-gate-jobs.sh; workspace="$1"; release_gate_diagnostic_inventory`, "bash", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(inventory), "incomplete diagnostic Git checkout: quic-go") {
		t.Fatalf("diagnostic inventory omitted the missing quic-go checkout: %v\n%s", err, inventory)
	}
	if err := os.Rename(retained, quicRoot); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(quicRoot, "README.md")
	if err := os.WriteFile(readme, []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("tracked, staged, or untracked changes: quic-go")
	if err := os.WriteFile(readme, []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Upstream quic-go is not URnetwork's fork.
	runTestGit(t, quicRoot, "config", "remote.origin.url", "git@github.com:quic-go/quic-go.git")
	run("origin github.com/quic-go/quic-go, want github.com/urnetwork/quic-go")
	runTestGit(t, quicRoot, "config", "remote.origin.url", "git@github.com:urnetwork/quic-go.git")
	if err := os.WriteFile(readme, []byte("unpublished\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, quicRoot, "add", "README.md")
	runTestGit(t, quicRoot, "commit", "-qm", "unpublished quic-go source")
	run("is not reachable from origin/main")
}

// Every sibling checkout from which SN's go.mod takes a module is one of the
// fenced release repositories, so a release cannot compile a sibling that no
// gate checks. URnetwork's quic-go joined when connect and the server began
// importing it.
func TestReleaseGatesFenceEverySiblingThatSNReplaces(t *testing.T) {
	gomod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../scripts/check-release-source-freeze.sh")
	if err != nil {
		t.Fatal(err)
	}
	fenced := releaseSourceFreezeModuleArray(t, string(script), "release_repos")
	siblings := map[string]bool{}
	for _, line := range strings.Split(string(gomod), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "replace" {
			continue
		}
		arrow := slices.Index(fields, "=>")
		if len(fields) < 4 || arrow < 2 || arrow+1 >= len(fields) {
			t.Fatalf("go.mod replace directive %q is not one this test reads", line)
		}
		if target, ok := strings.CutPrefix(fields[arrow+1], "../"); ok {
			siblings[strings.Split(target, "/")[0]] = true
		}
	}
	if !siblings["quic-go"] {
		t.Fatal("SN's go.mod no longer takes a module from the ../quic-go sibling")
	}
	for sibling := range siblings {
		if !slices.Contains(fenced, sibling) {
			t.Errorf("SN compiles the ../%s sibling, which no release gate fences", sibling)
		}
	}
}

// Cleanliness and provenance must be established before a tracked verifier can
// execute; otherwise a dirty checkout could run arbitrary code before failing.
func TestReleaseSourceFreezeRejectsDirtyVerifierBeforeExecution(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	marker := filepath.Join(workspace, "verifier-executed")
	verifier := filepath.Join(workspace, "server", "connect", "sim-latency", "baseline", "verify.sh")
	body := "#!/usr/bin/env bash\nset -euo pipefail\ntouch \"" + marker + "\"\n"
	if err := os.WriteFile(verifier, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "tracked, staged, or untracked changes: server") {
		t.Fatalf("dirty verifier was accepted: %v\n%s", err, output)
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("dirty verifier executed before rejection: %v", statErr)
	}
}

// Indexed arrays and lookup functions retain compatibility with the Bash 3.2
// still shipped by some otherwise supported checkout hosts.
func TestReleaseSourceFreezeDoesNotRequireAssociativeArrays(t *testing.T) {
	script, err := os.ReadFile("../scripts/check-release-source-freeze.sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(script), "declare -A") {
		t.Fatal("source-freeze gate requires Bash associative arrays")
	}
}

// A local origin/* ref cannot establish provenance when the remote itself was
// replaced; require the exact reviewed GitHub repository after normalization.
func TestReleaseSourceFreezeRejectsWrongOrigin(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	serverRoot := filepath.Join(workspace, "server")
	runTestGit(t, serverRoot, "config", "remote.origin.url", "git@github.com:attacker/server.git")
	output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "origin github.com/attacker/server, want github.com/urnetwork/server") {
		t.Fatalf("wrong repository origin was accepted: %v\n%s", err, output)
	}
}

// SN must still match the current canonical branch. A stale local tracking
// ref cannot authorize the older executable when the remote has advanced.
func TestReleaseSourceFreezeRefreshesRemoteBeforeAcceptingRevision(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	advanceRoot := filepath.Join(t.TempDir(), "sn-advance")
	command := exec.Command("git", "clone", "-q", "git@github.com:urfoundation/sn.git", advanceRoot)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("clone fixture SN remote: %v\n%s", err, output)
	}
	if err := os.WriteFile(filepath.Join(advanceRoot, "remote.yml"), []byte("advanced\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, advanceRoot, "add", "remote.yml")
	runTestGit(t, advanceRoot, "commit", "-qm", "advance authoritative remote")
	runTestGit(t, advanceRoot, "push", "-q", "origin", "HEAD:refs/heads/main")
	output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "sn revision") || !strings.Contains(string(output), "differs from origin/main") {
		t.Fatalf("stale SN executable source was accepted: %v\n%s", err, output)
	}
}

// A dependency's tested commit remains the snapshot identity after upstream
// advances, but fresh canonical history must still contain that exact commit.
func TestReleaseSourceFreezeRetainsPublishedDependencyWhenUpstreamAdvances(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	freeze := func() string {
		t.Helper()
		var stderr strings.Builder
		command := exec.Command("../scripts/check-release-source-freeze.sh", workspace)
		command.Stderr = &stderr
		output, err := command.Output()
		if err != nil {
			t.Fatalf("published dependency source freeze: %v\n%s", err, stderr.String())
		}
		return string(output)
	}
	revision := func(root, ref string) string {
		t.Helper()
		return strings.TrimSpace(string(testGitOutput(t, root, "rev-parse", ref)))
	}
	baseline := freeze()
	for _, repository := range []struct{ name, branch string }{{"config", "main"}, {"glog", "master"}} {
		root := filepath.Join(workspace, repository.name)
		tested := revision(root, "HEAD")
		advanceRoot := filepath.Join(t.TempDir(), repository.name)
		origin := "git@github.com:urnetwork/" + repository.name + ".git"
		if output, err := exec.Command("git", "clone", "-q", origin, advanceRoot).CombinedOutput(); err != nil {
			t.Fatalf("clone dependency remote: %v\n%s", err, output)
		}
		remoteFile := filepath.Join(advanceRoot, "remote.yml")
		if err := os.WriteFile(remoteFile, []byte("advanced\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, advanceRoot, "add", "remote.yml")
		runTestGit(t, advanceRoot, "commit", "-qm", "advance dependency upstream")
		runTestGit(t, advanceRoot, "push", "-q", "origin", "HEAD:refs/heads/"+repository.branch)
		if got := freeze(); got != baseline || revision(root, "HEAD") != tested {
			t.Fatalf("upstream advancement changed the exact tested %s snapshot", repository.name)
		}
		if revision(root, "origin/"+repository.branch) != revision(advanceRoot, "HEAD") {
			t.Fatalf("%s ancestry admission did not refresh its canonical upstream", repository.name)
		}
		// A formerly published commit becomes inadmissible when canonical
		// history is rewound past it or rewritten onto a divergent child.
		runTestGit(t, root, "reset", "--hard", "origin/"+repository.branch)
		runTestGit(t, advanceRoot, "push", "-q", "--force", "origin", tested+":refs/heads/"+repository.branch)
		for _, history := range []string{"rewound", "divergent"} {
			if history == "divergent" {
				runTestGit(t, advanceRoot, "reset", "--hard", tested)
				if err := os.WriteFile(remoteFile, []byte("divergent\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				runTestGit(t, advanceRoot, "add", "remote.yml")
				runTestGit(t, advanceRoot, "commit", "-qm", "replace dependency history")
				runTestGit(t, advanceRoot, "push", "-q", "--force", "origin", "HEAD:refs/heads/"+repository.branch)
			}
			output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
			if err == nil || !strings.Contains(string(output), repository.name+" revision") || !strings.Contains(string(output), "is not reachable from origin/"+repository.branch) {
				t.Fatalf("%s %s history admitted an excluded commit: %v\n%s", repository.name, history, err, output)
			}
		}
		runTestGit(t, root, "reset", "--hard", tested)
	}
	if got := freeze(); got != baseline {
		t.Fatal("dependency admission replaced the retained snapshot after canonical history changed")
	}
}

// Module census follows reviewed Git source, not ignored runtime/build trees
// that can contain generated go.mod files without changing a release commit.
func TestReleaseSourceFreezeIgnoresIgnoredRuntimeModules(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	serverRoot := filepath.Join(workspace, "server")
	runTestGit(t, serverRoot, "config", "core.excludesFile", filepath.Join(serverRoot, ".git", "release-test-excludes"))
	if err := os.WriteFile(filepath.Join(serverRoot, ".git", "release-test-excludes"), []byte("runtime/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeRoot := filepath.Join(serverRoot, "runtime")
	if err := os.Mkdir(runtimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeRoot, "go.mod"), []byte("module example.invalid/generated\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput(); err != nil {
		t.Fatalf("ignored generated module changed the tracked release census: %v\n%s", err, output)
	}
}

// Reproduce the former patch-hygiene gap for both untracked and ordinary
// tracked changes, then prove a clean commit still fails when upstream lags.
func TestReleaseSourceFreezeRejectsDirtyUntrackedAndUnsynchronizedRepositories(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	script := "../scripts/check-release-source-freeze.sh"
	run := func() (string, error) {
		output, err := exec.Command(script, workspace).CombinedOutput()
		return string(output), err
	}
	untracked := filepath.Join(workspace, "config", "untracked.yml")
	if err := os.WriteFile(untracked, []byte("unreviewed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := run(); err == nil || !strings.Contains(output, "tracked, staged, or untracked changes: config") {
		t.Fatalf("untracked source was accepted: %v\n%s", err, output)
	}
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(workspace, "config", "README.md")
	if err := os.WriteFile(readme, []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := run(); err == nil || !strings.Contains(output, "tracked, staged, or untracked changes: config") {
		t.Fatalf("tracked source was accepted: %v\n%s", err, output)
	}
	if err := os.WriteFile(readme, []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "config", "reviewed.yml"), []byte("reviewed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, filepath.Join(workspace, "config"), "add", "reviewed.yml")
	runTestGit(t, filepath.Join(workspace, "config"), "commit", "-qm", "advance without upstream")
	if output, err := run(); err == nil || !strings.Contains(output, "is not reachable from origin/main") {
		t.Fatalf("unsynchronized source was accepted: %v\n%s", err, output)
	}
}

// Any new go.mod must be deliberately classified as buildable or archived;
// an unreviewed nested module cannot silently escape tidy verification.
func TestReleaseSourceFreezeRejectsUnclassifiedGoModule(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	serverRoot := filepath.Join(workspace, "server")
	moduleRoot := filepath.Join(serverRoot, "new-module")
	if err := os.Mkdir(moduleRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moduleRoot, "go.mod"), []byte("module example.invalid/new-module\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, serverRoot, "add", "new-module/go.mod")
	runTestGit(t, serverRoot, "commit", "-qm", "add unclassified module")
	runTestGit(t, serverRoot, "update-ref", "refs/remotes/origin/main", "HEAD")
	runTestGit(t, serverRoot, "push", "-q", "--force", "origin", "HEAD:refs/heads/main")
	output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "module inventory differs") || !strings.Contains(string(output), "server/new-module") {
		t.Fatalf("unclassified Go module was accepted: %v\n%s", err, output)
	}
}

// A separately classified dataset stays outside the live tidy census and is
// not independently qualified by the SN release gate.
func TestReleaseSourceFreezeExcludesNonReleaseDatasetQualification(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/check-release-source-freeze.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	const dataset = "server/connect/sim-latency/baseline"
	if !slices.Contains(releaseSourceFreezeModuleArray(t, script, "non_release_modules"), dataset) ||
		slices.Contains(releaseSourceFreezeModuleArray(t, script, "live_modules"), dataset) ||
		!strings.Contains(script, `"${live_modules[@]}" "${non_release_modules[@]}"`) ||
		!strings.Contains(script, "GOWORK=off go mod tidy -diff") {
		t.Fatal("source freeze does not classify the excluded dataset separately from every live tidy module")
	}
	if strings.Contains(script, "/verify.sh") || strings.Contains(script, "MANIFEST.sha256") {
		t.Fatal("source freeze executes qualification for an excluded dataset")
	}
}

// The freeze classifies exactly the reviewed census: a module cannot move
// between the classes, join one or leave one without this review changing. Only
// the live array reaches the tidy loop.
func TestReleaseSourceFreezeClassifiesEveryReleaseModule(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/check-release-source-freeze.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	if live := releaseSourceFreezeModuleArray(t, script, "live_modules"); !slices.Equal(live, releaseSourceFreezeLiveModules) {
		t.Errorf("source freeze live modules %q, want %q", live, releaseSourceFreezeLiveModules)
	}
	if nonRelease := releaseSourceFreezeModuleArray(t, script, "non_release_modules"); !slices.Equal(nonRelease, releaseSourceFreezeNonReleaseModules) {
		t.Errorf("source freeze non-release modules %q, want %q", nonRelease, releaseSourceFreezeNonReleaseModules)
	}
	if fork := releaseSourceFreezeModuleArray(t, script, "fork_modules"); !slices.Equal(fork, releaseSourceFreezeForkModules) {
		t.Errorf("source freeze fork modules %q, want %q", fork, releaseSourceFreezeForkModules)
	}
	for _, module := range slices.Concat(releaseSourceFreezeNonReleaseModules, releaseSourceFreezeForkModules) {
		if slices.Contains(releaseSourceFreezeLiveModules, module) {
			t.Errorf("%s is classified both live and inventoried", module)
		}
	}
	if strings.Count(script, `for module in "${live_modules[@]}"; do`) != 1 || strings.Count(script, "go mod tidy") != 1 {
		t.Error("source freeze does not verify exactly the live modules tidy")
	}
}

// A local replacement in SN's go.mod is a module that its builds link, so each
// one is a live module or a fork: a fork that joins go.mod alone would stop the
// freeze at its module inventory.
func TestReleaseSourceFreezeClassifiesEveryLocalReplacement(t *testing.T) {
	manifest, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	replacements := regexp.MustCompile(`(?m)^replace \S+ => (\.\.?/\S+)$`).FindAllStringSubmatch(string(manifest), -1)
	if len(replacements) == 0 {
		t.Fatal("SN's go.mod replaces no module with a checkout")
	}
	classified := slices.Concat(releaseSourceFreezeLiveModules, releaseSourceFreezeForkModules)
	for _, replacement := range replacements {
		// from the workspace, where SN is sn
		if module := path.Join("sn", replacement[1]); !slices.Contains(classified, module) {
			t.Errorf("SN builds with %s, which is neither a live module nor a fork", module)
		}
	}
}

// Replace a fixture module's go.mod with one that requires its unused parent
// module, which go mod tidy drops without a network, and publish the commit.
func releaseSourceFreezeUntidyModule(t *testing.T, workspace, module string) {
	t.Helper()
	repo, relative, nested := strings.Cut(module, "/")
	if !nested {
		t.Fatalf("%s has no parent module to require", module)
	}
	root := filepath.Join(workspace, repo)
	parent := strings.Repeat("../", strings.Count(relative, "/")+1)
	manifest := "module example.invalid/" + strings.ReplaceAll(module, "/", "-") + "\n\ngo 1.24\n\nrequire example.invalid/" + repo + " v0.0.0\n\nreplace example.invalid/" + repo + " => " + parent + "\n"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(relative), "go.mod"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	branch := strings.TrimSpace(string(testGitOutput(t, root, "rev-parse", "--abbrev-ref", "HEAD")))
	runTestGit(t, root, "commit", "-qam", "leave "+module+" untidy")
	runTestGit(t, root, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
	runTestGit(t, root, "push", "-q", "--force", "origin", "HEAD:refs/heads/"+branch)
}

// The nested modules that back a release replacement are live: the freeze
// refuses each one untidy, at that module, before it reaches the next.
func TestReleaseSourceFreezeRejectsUntidyReplacementModule(t *testing.T) {
	for _, module := range []string{"connect/sctp", "sidecar/smtpproof", "sn/third_party/go-substrate-rpc-client"} {
		t.Run(module, func(t *testing.T) {
			workspace := releaseSourceFreezeFixture(t)
			releaseSourceFreezeUntidyModule(t, workspace, module)
			output, err := exec.Command("../scripts/check-release-source-freeze.sh", workspace).CombinedOutput()
			if err == nil {
				t.Fatalf("untidy live module %s was accepted:\n%s", module, output)
			}
			repo, _, _ := strings.Cut(module, "/")
			if !strings.Contains(string(output), "diff current/go.mod tidy/go.mod") ||
				!strings.Contains(string(output), "-require example.invalid/"+repo+" v0.0.0") {
				t.Fatalf("untidy live module %s was refused without its tidy difference: %v\n%s", module, err, output)
			}
			verified := regexp.MustCompile(`(?m)^verify tidy Go module: (.+)$`).FindAllStringSubmatch(string(output), -1)
			if len(verified) == 0 || verified[len(verified)-1][1] != module {
				t.Fatalf("source freeze did not stop at untidy %s:\n%s", module, output)
			}
		})
	}
}

// A non-release module is inventoried and never verified tidy: the freeze
// records the complete workspace with every one of them left untidy.
func TestReleaseSourceFreezeDoesNotTidyNonReleaseModules(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	for _, module := range releaseSourceFreezeNonReleaseModules {
		releaseSourceFreezeUntidyModule(t, workspace, module)
	}
	var stderr strings.Builder
	command := exec.Command("../scripts/check-release-source-freeze.sh", workspace)
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("untidy non-release modules were refused: %v\n%s", err, stderr.String())
	}
	if lines := strings.Split(strings.TrimSpace(string(output)), "\n"); len(lines) != 16 {
		t.Fatalf("source freeze recorded %d repositories, want 16: %s", len(lines), output)
	}
	verified := []string{}
	for _, match := range regexp.MustCompile(`(?m)^verify tidy Go module: (.+)$`).FindAllStringSubmatch(stderr.String(), -1) {
		verified = append(verified, match[1])
	}
	if !slices.Equal(verified, releaseSourceFreezeLiveModules) {
		t.Fatalf("source freeze verified %q tidy, want exactly the live modules %q", verified, releaseSourceFreezeLiveModules)
	}
}

// Both release entry points validate a clean source snapshot before testing
// and compare a second full snapshot only after the release-lock check.
func TestReleaseGatesBracketWorkWithExactSourceFreezeSnapshots(t *testing.T) {
	for _, scriptPath := range []string{"../scripts/test-release-1.0-local.sh", "../scripts/test-release-1.0-producer-gate.sh"} {
		scriptBytes, err := os.ReadFile(scriptPath)
		if err != nil {
			t.Fatal(err)
		}
		script := string(scriptBytes)
		if strings.Count(script, "check-release-source-freeze.sh") != 2 ||
			!strings.Contains(script, `if [[ "$final_release_source_snapshot" != "$release_source_snapshot" ]]`) {
			t.Errorf("%s does not bracket work with exact source snapshots", scriptPath)
		}
		lockIndex := strings.LastIndex(script, "TestReleaseLockMatchesCheckout")
		freezeIndex := strings.LastIndex(script, "check-release-source-freeze.sh")
		passedIndex := strings.LastIndex(script, "gate passed")
		if lockIndex < 0 || freezeIndex <= lockIndex || passedIndex <= freezeIndex {
			t.Errorf("%s terminal source-freeze order lock=%d freeze=%d pass=%d", scriptPath, lockIndex, freezeIndex, passedIndex)
		}
	}
}

// Mirrors the strict release manifest so unknown or missing provenance fields
// fail the deterministic gate test before the network-backed checker runs.
type releaseRuntimeMetadataArtifactManifest struct {
	SchemaVersion         uint32                           `json:"schema_version"`
	Network               string                           `json:"network"`
	SubstrateRPCURL       string                           `json:"substrate_rpc_url"`
	GenesisHash           string                           `json:"genesis_hash"`
	RuntimeSpecName       string                           `json:"runtime_spec_name"`
	TransactionVersion    uint32                           `json:"transaction_version"`
	StateVersion          uint8                            `json:"state_version"`
	MetadataVersion       uint32                           `json:"metadata_version"`
	RuntimeCodeStorageKey string                           `json:"runtime_code_storage_key"`
	PolkadotSDKRevision   string                           `json:"polkadot_sdk_revision"`
	Artifacts             []releaseRuntimeMetadataArtifact `json:"artifacts"`
}

// Binds one historical observation to its exact source ref, Wasm bytes and
// runtime-produced metadata bytes.
type releaseRuntimeMetadataArtifact struct {
	IndependentRpc       *bool   `json:"independent_rpc,omitempty"`
	ObservationRpcUrl    string  `json:"observation_rpc_url,omitempty"`
	SpecVersion          uint32  `json:"spec_version"`
	SourceRefKind        string  `json:"source_ref_kind"`
	SourceRefName        string  `json:"source_ref_name"`
	SourceCommit         string  `json:"source_commit"`
	ObservationBlock     uint64  `json:"observation_block"`
	ObservationBlockHash string  `json:"observation_block_hash"`
	CodeSource           string  `json:"code_source"`
	CodeURL              *string `json:"code_url"`
	CodeSize             uint64  `json:"code_size"`
	CodeSHA256           string  `json:"code_sha256"`
	CodeBlake2b256       string  `json:"code_blake2b_256"`
	MetadataSize         uint64  `json:"metadata_size"`
	MetadataSHA256       string  `json:"metadata_sha256"`
	MetadataBlake2b256   string  `json:"metadata_blake2b_256"`
}

// The reviewed455 manifest adds both mapping sources to its prior31 paths.
const releaseRuntime455SourceFileCount = 33

// Go decision models are useful supplements, but they cannot prove what the
// deployed FRAME runtime contains. Require both release entry points to hash
// the exact reviewed upstream Rust sources and execute the exact observed Wasm
// under a storage-free host boundary before any local gate work begins.
func TestReleaseGatesAttestPinnedRuntime454RustSource(t *testing.T) {
	manifestBytes, err := os.ReadFile("../docs/spec/runtime-v454-source.sha256")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(manifestBytes)), "\n")
	if len(rows) != 29 {
		t.Fatalf("runtime 454 source manifest has %d rows, want 29", len(rows))
	}
	requiredPaths := map[string]bool{
		"pallets/drand/src/tests.rs":                                          false,
		"pallets/drand/src/verifier.rs":                                       false,
		"pallets/proxy/src/lib.rs":                                            false,
		"pallets/proxy/src/tests.rs":                                          false,
		"pallets/subtensor/runtime-api/src/lib.rs":                            false,
		"pallets/subtensor/src/benchmarks/benchmarks.rs":                      false,
		"pallets/subtensor/src/epoch/math.rs":                                 false,
		"pallets/subtensor/src/lib.rs":                                        false,
		"pallets/subtensor/src/macros/dispatches.rs":                          false,
		"pallets/subtensor/src/macros/errors.rs":                              false,
		"pallets/subtensor/src/macros/hooks.rs":                               false,
		"pallets/subtensor/src/migrations/migrate_cleanup_staking_hotkeys.rs": false,
		"pallets/subtensor/src/migrations/migrate_storage_bloat_v2.rs":        false,
		"pallets/subtensor/src/rpc_info/metagraph.rs":                         false,
		"pallets/subtensor/src/staking/claim_root.rs":                         false,
		"pallets/subtensor/src/staking/stake_utils.rs":                        false,
		"pallets/subtensor/src/subnets/subnet.rs":                             false,
		"pallets/subtensor/src/subnets/weights.rs":                            false,
		"pallets/subtensor/src/tests/claim_root.rs":                           false,
		"pallets/subtensor/src/tests/migration.rs":                            false,
		"pallets/subtensor/src/tests/move_stake.rs":                           false,
		"pallets/subtensor/src/tests/networks.rs":                             false,
		"pallets/subtensor/src/tests/swap_hotkey_with_subnet.rs":              false,
		"pallets/subtensor/src/utils/misc.rs":                                 false,
		"precompiles/src/balance_transfer.rs":                                 false,
		"primitives/share-pool/src/lib.rs":                                    false,
		"runtime/src/lib.rs":                                                  false,
		"runtime/tests/claim_root_weight.rs":                                  false,
		"runtime/tests/precompiles.rs":                                        false,
	}
	for _, row := range rows {
		fields := strings.Fields(row)
		if len(fields) != 2 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(fields[0]) {
			t.Fatalf("non-canonical runtime 454 source row %q", row)
		}
		if _, ok := requiredPaths[fields[1]]; !ok {
			t.Fatalf("unexpected runtime 454 source path %q", fields[1])
		}
		requiredPaths[fields[1]] = true
	}
	for path, present := range requiredPaths {
		if !present {
			t.Errorf("runtime 454 source manifest omits %s", path)
		}
	}
	metadataManifestBytes, err := os.ReadFile("../docs/spec/runtime-metadata-static-source.sha256")
	if err != nil {
		t.Fatal(err)
	}
	metadataRows := strings.Split(strings.TrimSpace(string(metadataManifestBytes)), "\n")
	if len(metadataRows) != 30 {
		t.Fatalf("runtime metadata source manifest has %d rows, want 30", len(metadataRows))
	}
	wantMetadataCommits := map[string]string{
		"head:release-v451": "d78d9cc6a6ee4d805f74a35414baaef8be025a5f",
		"tag:v452":          "da06f033663896ef2fdbbfc3ecc68ca908fba0f5",
		"tag:v453":          "823bdcbc58a29f60b243be4737a7c72b34ac7d93",
		"tag:v454":          "14cde6410fe8ec81a940e290c56f94a632a0988d",
		"commit:67dcf7f791dc495064c293f080a0702cb433e51e": "67dcf7f791dc495064c293f080a0702cb433e51e",
		"commit:a7ae07e5dd37b552f27aa8e4d7716c522eef9aa7": "a7ae07e5dd37b552f27aa8e4d7716c522eef9aa7",
		"commit:70378404b56c12a85bc8cd163aca2f32cf4d1b80": "70378404b56c12a85bc8cd163aca2f32cf4d1b80",
		"commit:8d5f20ec1a5e5d90295d43046dacdefc54aaed06": "8d5f20ec1a5e5d90295d43046dacdefc54aaed06",
		"commit:7c9d45ebd423c7f6b0b477e11414fe2fe3a3794b": "7c9d45ebd423c7f6b0b477e11414fe2fe3a3794b",
		"commit:c6bcb4a7400764c94c1d1b1938514c6c2dd3d33b": "c6bcb4a7400764c94c1d1b1938514c6c2dd3d33b",
	}
	seenMetadataPaths := map[string]bool{}
	for _, row := range metadataRows {
		fields := strings.Fields(row)
		if len(fields) != 5 {
			t.Fatalf("non-canonical runtime metadata source row %q", row)
		}
		ref := fields[0] + ":" + fields[1]
		if wantMetadataCommits[ref] != fields[2] || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(fields[3]) {
			t.Fatalf("non-canonical runtime metadata source row %q", row)
		}
		if fields[4] != "runtime/src/lib.rs" && fields[4] != "runtime/tests/metadata.rs" && fields[4] != "support/procedural-fork/src/construct_runtime/expand/metadata.rs" {
			t.Fatalf("unexpected runtime metadata source path %q", fields[4])
		}
		key := ref + ":" + fields[4]
		if seenMetadataPaths[key] {
			t.Fatalf("duplicate runtime metadata source row %q", key)
		}
		seenMetadataPaths[key] = true
	}
	artifactManifestBytes, err := os.ReadFile("../docs/spec/runtime-metadata-artifacts.json")
	if err != nil {
		t.Fatal(err)
	}
	var artifactManifest releaseRuntimeMetadataArtifactManifest
	if err := decodeStrictJSONBytes(artifactManifestBytes, &artifactManifest); err != nil {
		t.Fatalf("decode runtime metadata artifact manifest: %v", err)
	}
	if artifactManifest.SchemaVersion != 1 || artifactManifest.Network != "bittensor-testnet" ||
		artifactManifest.SubstrateRPCURL != "https://test.finney.opentensor.ai:443" ||
		artifactManifest.GenesisHash != testnetGenesis || artifactManifest.RuntimeSpecName != "node-subtensor" ||
		artifactManifest.TransactionVersion != 1 || artifactManifest.StateVersion != 1 || artifactManifest.MetadataVersion != 14 ||
		artifactManifest.RuntimeCodeStorageKey != "0x3a636f6465" ||
		artifactManifest.PolkadotSDKRevision != "cacb4310f20c7cac83eb3ccd8ed5a5ad4212608a" {
		t.Fatalf("runtime metadata artifact manifest identity=%+v", artifactManifest)
	}
	if len(artifactManifest.Artifacts) != 10 {
		t.Fatalf("runtime metadata artifact manifest has %d artifacts, want 10", len(artifactManifest.Artifacts))
	}
	wantArtifacts := map[uint32]releaseRuntimeMetadataArtifact{
		451: {
			SpecVersion: 451, SourceRefKind: "head", SourceRefName: "release-v451", SourceCommit: "d78d9cc6a6ee4d805f74a35414baaef8be025a5f",
			ObservationBlock: 7887357, ObservationBlockHash: "0x1e708e8ce43d0205a7b9841874d7c3fa59bcc100af5f6dc6f7e087ea7b2d92ac",
			CodeSource: "substrate-storage", CodeSize: 2514870, CodeSHA256: "7a16d39f2c1f7c9984834a7cede18baf1d08306707bc8aeb0e2409324b2ec56f",
			CodeBlake2b256: "0xf3554a22dfcefa9b42b3a0a5e58c1e6c871795ecc9ea9da78bf0900e23e57c08",
			MetadataSize:   334487, MetadataSHA256: "39787898474fa5d27ce07097c30f1c7ba1472abdcb2c88b7957039eba1144ba7",
			MetadataBlake2b256: "0xeecd7e7c00377caec23c3dc754fd621963cc456fa5d02a4f66ff267b0494bd9d",
		},
		452: {
			SpecVersion: 452, SourceRefKind: "tag", SourceRefName: "v452", SourceCommit: "da06f033663896ef2fdbbfc3ecc68ca908fba0f5",
			ObservationBlock: 7891059, ObservationBlockHash: "0x638f2b015e5b6e11b27ee7aaae272f0965ba2f7c1b71dcb50472bfe99676b236",
			CodeSource: "github-release", CodeSize: 2515476, CodeSHA256: "05616e9ddf330e4c0f880fff1fb155162b7837bb4171b7ffc779680379eb9d8b",
			CodeBlake2b256: "0x40a8c3c99a47d6739b086236308535fab26d5fd4cc5c88eb83f6a3c8b928f7cc",
			MetadataSize:   334487, MetadataSHA256: "79fc9235a87651a0cd5b93856d4b5696ffb8a0bd26c6f30a1f1402ac8aaad195",
			MetadataBlake2b256: "0x2e1d4f992a978fdd58652c8cf434c26bb8f89170e6a0fdbc9362b29e8fe8a835",
		},
		453: {
			SpecVersion: 453, SourceRefKind: "tag", SourceRefName: "v453", SourceCommit: "823bdcbc58a29f60b243be4737a7c72b34ac7d93",
			ObservationBlock: 7925883, ObservationBlockHash: "0x87c707403ffe5b36afb7796e1bd84126cdbcf181a61f97c3f1491c8354ae96f0",
			CodeSource: "github-release", CodeSize: 2515038, CodeSHA256: "9e51859faf28a69365005e7dd7f152f239a305c468869b2f54303aba938d840e",
			CodeBlake2b256: "0xabe169cc148e2a63068772788c191fa6566f02aa2ea9afb80cdeb28217bab4d4",
			MetadataSize:   334667, MetadataSHA256: "99380e7d01eccc41ffa1304e782658c86b38ba9986acefa371e79ad367f76658",
			MetadataBlake2b256: "0xb00e7e0188d537136a973df4d5c5f2c86ef903ffff49c1cf8d129dabc98b07ce",
		},
		454: {
			SpecVersion: 454, SourceRefKind: "tag", SourceRefName: "v454", SourceCommit: "14cde6410fe8ec81a940e290c56f94a632a0988d",
			ObservationBlock: 7934387, ObservationBlockHash: "0x5b3f3455125d78812299002a1926792a6876b03ac636ae53e93e4115f15a392b",
			CodeSource: "github-release", CodeSize: 2515968, CodeSHA256: "a55e76b4f4620bcdb4c787e499c87a35abb9913ba4cde001b08a00d1945ac4db",
			CodeBlake2b256: "0x725e3d1eca8d5c29c1f0fa6476d5360661b852f52aebad979d6636e227a431ef",
			MetadataSize:   334642, MetadataSHA256: "b592bafacd0f3cce1340a91f237f82a531968bd833cbd27339328c80ce92b1cf",
			MetadataBlake2b256: "0x4d17516b694ef8d18f8a565dcb2df0117e7a0018a3ffa40812c91a1621225702",
		},
		455: {
			SpecVersion: 455, SourceRefKind: "commit", SourceRefName: "67dcf7f791dc495064c293f080a0702cb433e51e", SourceCommit: "67dcf7f791dc495064c293f080a0702cb433e51e",
			ObservationBlock: 7961421, ObservationBlockHash: "0x93a1140a57ad2996e6a7bf52f64b7e25025b11a929d7bc08d734598e7eaa64e3",
			CodeSource: "substrate-storage", CodeSize: 2516332, CodeSHA256: "232bfc0d65ec2dbe4280b152e23f13879df9692d2286dd08c6ba14483deee00f",
			CodeBlake2b256: "0xbca85925668cabb2880164610d64eda2e4d9bf2777994f9cdfdb9d36253ce74a",
			MetadataSize:   334642, MetadataSHA256: "74c4067de4bf2eba95156e8a46c793b52fcd9862dfeb28502632e46416979ec7",
			MetadataBlake2b256: "0x16da562c347a354c55eb1ad5cd5094343afe7acdc12e5b526bf6c8cb12e866bc",
		},
	}
	wantArtifacts[458] = releaseRuntimeMetadataArtifact{
		SpecVersion: 458, SourceRefKind: "commit", SourceRefName: "a7ae07e5dd37b552f27aa8e4d7716c522eef9aa7", SourceCommit: "a7ae07e5dd37b552f27aa8e4d7716c522eef9aa7",
		ObservationBlock: 8006567, ObservationBlockHash: "0xc814242904668bad31b388b36ed31a0c1ffd3b180b173727f5e3d20ea5c8aba4",
		ObservationRpcUrl: artifactManifest.Artifacts[5].ObservationRpcUrl,
		CodeSource:        "substrate-storage", CodeSize: 2519192, CodeSHA256: "d763c0210bbd113c065a4e8d538cdd3f5e9b40ba259a5136b77e0a495c364241",
		CodeBlake2b256: "0x2fdb28e5c3fe4e79844b25dee09ed960e90004432ea2bd98079aba4c5530c51a",
		MetadataSize:   335297, MetadataSHA256: "17ebfa2551978a1567da990ac9650e6f01802f578696c552a7c6f9f4b1391405",
		MetadataBlake2b256: "0x040088e73e34ed5561372aa51b07b56e41cf7f390312837b074434f30452593d",
	}
	wantArtifacts[459] = releaseRuntimeMetadataArtifact{
		SpecVersion: 459, SourceRefKind: "commit", SourceRefName: "70378404b56c12a85bc8cd163aca2f32cf4d1b80", SourceCommit: "70378404b56c12a85bc8cd163aca2f32cf4d1b80",
		ObservationBlock: 8013770, ObservationBlockHash: "0xab776262d2a5ac8ac3acf0fad5e33ac3be431628d386457f903d85eb4e8d9225",
		ObservationRpcUrl: artifactManifest.Artifacts[6].ObservationRpcUrl, IndependentRpc: artifactManifest.Artifacts[6].IndependentRpc,
		CodeSource: "substrate-storage", CodeSize: 2524988, CodeSHA256: "c78bef5489149655254d5fb01a0e8c5c61846b0b322a54cb9ca2c86a14df8284",
		CodeBlake2b256: "0x558275958401c026fa4a4159466d49eabd08c761f0c801390593fcba91dee69b",
		MetadataSize:   336358, MetadataSHA256: "52256b0b4a5c682e94e1d68a7b7a5dc1ba4114cfde4fb39057be808a8443673d",
		MetadataBlake2b256: "0xcf97fac54fee756137f42e53deeeca828959a74c6d87274898db2c36a33c4fef",
	}
	wantArtifacts[460] = releaseRuntimeMetadataArtifact{
		SpecVersion: 460, SourceRefKind: "commit", SourceRefName: "8d5f20ec1a5e5d90295d43046dacdefc54aaed06", SourceCommit: "8d5f20ec1a5e5d90295d43046dacdefc54aaed06",
		ObservationBlock: 8014242, ObservationBlockHash: "0x6ba8842851af6d0d53ca97f867d5075c5d2a4e4580a60300e3d1b975e1d0966d",
		ObservationRpcUrl: artifactManifest.Artifacts[7].ObservationRpcUrl, IndependentRpc: artifactManifest.Artifacts[7].IndependentRpc,
		CodeSource: "substrate-storage", CodeSize: 2525524, CodeSHA256: "12b9affec176cbb79c7e5db253d3d0e47f4cb575ce4501ef10de6578afbb817f",
		CodeBlake2b256: "0xa2ba599cc0ee97abaa078cf54498ad020957a32cdc2cb7c1e5b9fa14bf5cad3d",
		MetadataSize:   336358, MetadataSHA256: "0e18eed4701255a567411bdc646c76eba355cf41bcb5fcbed8f673a458118e1a",
		MetadataBlake2b256: "0x98574118d8447c31b72c57402bdda481203f58273ae175a3b6c1da44400e934c",
	}
	if independent := artifactManifest.Artifacts[7].IndependentRpc; independent == nil || *independent || artifactManifest.Artifacts[7].ObservationRpcUrl != artifactManifest.Artifacts[6].ObservationRpcUrl {
		t.Fatal("runtime460 lost its owned-node provenance")
	}
	if independent := artifactManifest.Artifacts[6].IndependentRpc; independent == nil || *independent || artifactManifest.Artifacts[6].ObservationRpcUrl != artifactManifest.Artifacts[5].ObservationRpcUrl {
		t.Fatal("runtime459 lost its owned-node provenance")
	}
	wantArtifacts[461] = releaseRuntimeMetadataArtifact{
		SpecVersion: 461, SourceRefKind: "commit", SourceRefName: "7c9d45ebd423c7f6b0b477e11414fe2fe3a3794b", SourceCommit: "7c9d45ebd423c7f6b0b477e11414fe2fe3a3794b",
		ObservationBlock: 8018145, ObservationBlockHash: "0x43093d12230005ca09a38835fb1506e7b018fb52233597e68ad50c440c2d7272",
		ObservationRpcUrl: artifactManifest.Artifacts[8].ObservationRpcUrl, IndependentRpc: artifactManifest.Artifacts[8].IndependentRpc,
		CodeSource: "substrate-storage", CodeSize: 2534293, CodeSHA256: "a236f7d2ac285615ee1789953e5e009464cc96f357d48278a848f82cdc771cc4",
		CodeBlake2b256: "0x15cf19d2f4f8e2a8a6f46cb735db8f9f03ba3775866188fa93799ad3a040da2e",
		MetadataSize:   344267, MetadataSHA256: "ddeffac09b36b85f584ad08b11441f7eae184728a67fa286c0c9b919d27f0405",
		MetadataBlake2b256: "0x98b2cfd0d6633488dfe5b3b70b869d5753aa3c42396533013df131e4e0e5ca68",
	}
	if independent := artifactManifest.Artifacts[8].IndependentRpc; independent == nil || *independent || artifactManifest.Artifacts[8].ObservationRpcUrl != artifactManifest.Artifacts[7].ObservationRpcUrl {
		t.Fatal("runtime461 lost its owned-node provenance")
	}
	wantArtifacts[467] = releaseRuntimeMetadataArtifact{
		SpecVersion: 467, SourceRefKind: "commit", SourceRefName: "c6bcb4a7400764c94c1d1b1938514c6c2dd3d33b", SourceCommit: "c6bcb4a7400764c94c1d1b1938514c6c2dd3d33b",
		ObservationBlock: 8035539, ObservationBlockHash: "0x616f0e3c91b64e88b4815d760e068f9fd53c8beb7ac854fdb06bc5c34c9d5064",
		ObservationRpcUrl: artifactManifest.Artifacts[9].ObservationRpcUrl, IndependentRpc: artifactManifest.Artifacts[9].IndependentRpc,
		CodeSource: "substrate-storage", CodeSize: 2541439, CodeSHA256: "5a4218a3198cf276bf531643ca6813438781b72dc9fac57fa83a3ffe49f9a81a",
		CodeBlake2b256: "0x2f175dcc64196ec8a6b9235f8d7cfd84efef6c68bb925c4455949591cef9f6d2",
		MetadataSize:   347304, MetadataSHA256: "1dcdc906dc30bba1a07323fd48bd0554fdedff0ef5b5391a171a0d1b24f19093",
		MetadataBlake2b256: "0xb0fae6d022b74faf948e3b98463b98b46c4738e87348e24340f91146ededa4bf",
	}
	if independent := artifactManifest.Artifacts[9].IndependentRpc; independent == nil || *independent || artifactManifest.Artifacts[9].ObservationRpcUrl != artifactManifest.Artifacts[8].ObservationRpcUrl {
		t.Fatal("runtime467 lost its owned-node provenance")
	}
	wantVersions := []uint32{451, 452, 453, 454, 455, 458, 459, 460, 461, 467}
	for index, artifact := range artifactManifest.Artifacts {
		want, ok := wantArtifacts[artifact.SpecVersion]
		if !ok || artifact.SpecVersion != wantVersions[index] {
			t.Fatalf("runtime metadata artifact %d has unexpected version %d", index, artifact.SpecVersion)
		}
		if artifact.CodeURL != nil {
			want.CodeURL = artifact.CodeURL
			wantURL := fmt.Sprintf("https://github.com/RaoFoundation/subtensor/releases/download/v%d/subtensor.wasm", artifact.SpecVersion)
			if artifact.CodeSource != "github-release" || *artifact.CodeURL != wantURL {
				t.Fatalf("runtime metadata artifact %d URL/source=%s/%s", artifact.SpecVersion, *artifact.CodeURL, artifact.CodeSource)
			}
		} else if (artifact.SpecVersion != 451 && artifact.SpecVersion != 455 && artifact.SpecVersion != 458 && artifact.SpecVersion != 459 && artifact.SpecVersion != 460 && artifact.SpecVersion != 461 && artifact.SpecVersion != 467) || artifact.CodeSource != "substrate-storage" {
			t.Fatalf("runtime metadata artifact %d lacks its release URL", artifact.SpecVersion)
		}
		if artifact != want {
			t.Fatalf("runtime metadata artifact %d=%+v, want %+v", artifact.SpecVersion, artifact, want)
		}
	}

	checkerBytes, err := os.ReadFile("../scripts/check-runtime-v454-source.sh")
	if err != nil {
		t.Fatal(err)
	}
	checker := string(checkerBytes)
	for _, required := range []string{
		"https://github.com/RaoFoundation/subtensor",
		"https://raw.githubusercontent.com/RaoFoundation/subtensor",
		"v454",
		"14cde6410fe8ec81a940e290c56f94a632a0988d",
		"runtime-v454-source.sha256",
		"runtime-metadata-static-source.sha256",
		"runtime-v455-source.sha256",
		"67dcf7f791dc495064c293f080a0702cb433e51e",
		fmt.Sprintf("expected_current_files=%d", releaseRuntime455SourceFileCount),
		"expected_metadata_files=30",
		"d78d9cc6a6ee4d805f74a35414baaef8be025a5f",
		"da06f033663896ef2fdbbfc3ecc68ca908fba0f5",
		"support/procedural-fork/src/construct_runtime/expand/metadata.rs",
		"runtime/tests/metadata.rs",
		"git ls-remote --heads",
		"git ls-remote --tags",
		"SUBTENSOR_RUNTIME_SOURCE",
		"status --porcelain=v1 --untracked-files=all",
		"sha256sum",
	} {
		if !strings.Contains(checker, required) {
			t.Errorf("runtime source checker omits %q", required)
		}
	}
	artifactCheckerBytes, err := os.ReadFile("../scripts/check-runtime-metadata-artifacts.sh")
	if err != nil {
		t.Fatal(err)
	}
	artifactChecker := string(artifactCheckerBytes)
	for _, required := range []string{
		"runtime-metadata-artifacts.json",
		"tools/runtime-metadata-probe",
		"Cargo.toml",
		"chain_getBlockHash",
		"state_getStorageHash",
		"state_getStorage",
		"cargo build",
		"--locked",
		"probe_process_ids",
		"wait \"${probe_process_ids[$spec_version]}\"",
		"sha256sum",
		"runtime metadata artifacts verified",
		"[451, 452, 453, 454, 455, 458, 459, 460, 461, 467]",
		"455:commit:67dcf7f791dc495064c293f080a0702cb433e51e:67dcf7f791dc495064c293f080a0702cb433e51e:substrate-storage:",
	} {
		if !strings.Contains(artifactChecker, required) {
			t.Errorf("runtime metadata artifact checker omits %q", required)
		}
	}

	for _, scriptPath := range []string{"../scripts/test-release-1.0-local.sh", "../scripts/test-release-1.0-producer-gate.sh"} {
		scriptBytes, err := os.ReadFile(scriptPath)
		if err != nil {
			t.Fatal(err)
		}
		script := string(scriptBytes)
		attestation := strings.Index(script, "check-runtime-v454-source.sh")
		artifactAttestation := strings.Index(script, "check-runtime-metadata-artifacts.sh")
		preflight := strings.Index(script, "check-release-source-freeze.sh")
		if strings.Count(script, "check-runtime-v454-source.sh") != 1 || strings.Count(script, "check-runtime-metadata-artifacts.sh") != 1 ||
			attestation <= preflight || artifactAttestation <= attestation {
			t.Errorf("%s does not attest runtime source and exact artifacts immediately after source-freeze preflight", scriptPath)
		}
	}
}

// Retains the exact454 comparison and adds the455 mapping implementation and
// dispatcher consumed by the probe; prior stake/weight/CRv4 sources stay exact.
func TestReleaseGatesAttestRuntime455SourceCompatibility(t *testing.T) {
	previousRaw, err := os.ReadFile("../docs/spec/runtime-v454-source.sha256")
	if err != nil {
		t.Fatal(err)
	}
	currentRaw, err := os.ReadFile("../docs/spec/runtime-v455-source.sha256")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, row := range strings.Split(strings.TrimSpace(string(previousRaw)), "\n") {
		fields := strings.Fields(row)
		if len(fields) != 2 || want[fields[1]] != "" {
			t.Fatalf("malformed historical source row %q", row)
		}
		want[fields[1]] = fields[0]
	}
	if len(want) != 29 {
		t.Fatalf("historical source census=%d want29", len(want))
	}
	want["runtime/src/lib.rs"] = "6f27f32d953abd9d575abbce59830f17d0d6e2e46be726967d446490d63c4ec3"
	want["runtime/src/proxy_filters/call_groups.rs"] = "cee455a93bfa30753473f110d31caf659d3500b4464f9d45c58e1584e97545c6"
	want["runtime/src/proxy_filters/mod.rs"] = "2f6d18d04f3c333815a254878c51fa018bb794f8f605316b9452f95f8d4ee640"
	want["precompiles/src/address_mapping.rs"] = "92015242464366decc76c9de0eedddba8ff35793c69401afc4ed45b54e977dd7"
	want["precompiles/src/lib.rs"] = "9a6b78cdad3aa54d6519c1268515bd83e41ead8e2dd7c416ffb87e55c5f9fb24"
	if len(want) != releaseRuntime455SourceFileCount {
		t.Fatalf("reviewed runtime455 source census=%d want%d", len(want), releaseRuntime455SourceFileCount)
	}
	if err := verifyReleaseRuntimeSourceCensus(string(currentRaw), want); err != nil {
		t.Fatal(err)
	}
	checkerRaw, err := os.ReadFile("../scripts/check-runtime-v454-source.sh")
	if err != nil {
		t.Fatal(err)
	}
	checker := string(checkerRaw)
	for _, fragment := range []string{
		"current_commit=\"67dcf7f791dc495064c293f080a0702cb433e51e\"",
		fmt.Sprintf("expected_current_files=%d", releaseRuntime455SourceFileCount), "expected_files=29", "expected_metadata_files=30",
		"SUBTENSOR_RUNTIME455_SOURCE", "current_seen_paths", "current_observed", "current_expected",
		"current_count", "runtime source verified ref_kind=commit",
	} {
		if !strings.Contains(checker, fragment) {
			t.Errorf("current source attestation omits %q", fragment)
		}
	}
}

// Requires every reviewed path and digest exactly once, independently of order.
func verifyReleaseRuntimeSourceCensus(manifest string, expectedKVs map[string]string) error {
	seen := map[string]bool{}
	for _, row := range strings.Split(strings.TrimSpace(manifest), "\n") {
		fields := strings.Fields(row)
		if len(fields) != 2 || seen[fields[1]] || expectedKVs[fields[1]] == "" || expectedKVs[fields[1]] != fields[0] {
			return fmt.Errorf("current source is duplicated, substituted or differs from the reviewed comparison: %q", row)
		}
		seen[fields[1]] = true
	}
	if len(seen) != len(expectedKVs) {
		return fmt.Errorf("current source census=%d want%d", len(seen), len(expectedKVs))
	}
	return nil
}

// Synthetic source identities exercise the same validator used by the real gate.
func TestReleaseGatesAttestRuntimeSourceCensusRejectsDrift(t *testing.T) {
	dispatcherHash, mapperHash := strings.Repeat("11", 32), strings.Repeat("22", 32)
	dispatcher := dispatcherHash + "  synthetic/dispatcher.rs"
	mapper := mapperHash + "  synthetic/address_mapping.rs"
	expectedKVs := map[string]string{"synthetic/dispatcher.rs": dispatcherHash, "synthetic/address_mapping.rs": mapperHash}
	for _, manifest := range []string{dispatcher + "\n" + mapper, mapper + "\n" + dispatcher + "\n"} {
		if err := verifyReleaseRuntimeSourceCensus(manifest, expectedKVs); err != nil {
			t.Fatalf("complete reviewed source census was refused: %v", err)
		}
	}
	for _, testCase := range []struct{ name, manifest string }{
		{name: "omitted mapping", manifest: dispatcher},
		{name: "omitted dispatcher", manifest: mapper},
		{name: "duplicate in place of mapping", manifest: dispatcher + "\n" + dispatcher},
		{name: "extra duplicate", manifest: dispatcher + "\n" + mapper + "\n" + mapper},
		{name: "substituted path", manifest: dispatcher + "\n" + mapperHash + "  synthetic/unreviewed.rs"},
		{name: "substituted digest", manifest: dispatcher + "\n" + dispatcherHash + "  synthetic/address_mapping.rs"},
		{name: "extra field", manifest: dispatcher + "\n" + mapper + " extra"},
		{name: "empty manifest", manifest: ""},
	} {
		if err := verifyReleaseRuntimeSourceCensus(testCase.manifest, expectedKVs); err == nil {
			t.Fatalf("%s escaped reviewed source census", testCase.name)
		}
	}
}

// Actual source declarations and joined producer commands must include458,
// not merely compile the new tests without ever selecting their bodies.
func TestProducerGatePinsRuntime458ArtifactAndEncodingRegressions(t *testing.T) {
	raw, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	group := releaseEvidenceV2GateGroup{
		phase: "runtime", variable: "runtime455_tests", packages: []string{"./sim-testnet"},
		sources:  map[string][]string{"./sim-testnet": releaseEvidenceV2GateSources(t, []string{"runtime_identity_458_test.go", "runtime_identity_459_test.go", "runtime_identity_460_test.go", "runtime_identity_461_test.go", "release_runtime458_source_test.go", "release_runtime459_source_test.go", "release_runtime460_source_test.go", "release_runtime461_source_test.go", "fleet_history_batch_test.go", "final_semantic_rpc_transport_test.go"})},
		commands: []string{`go test ./sim-testnet -run "$runtime455_tests" -count=1`, `go test -race ./sim-testnet -run "$runtime455_tests" -count=1`},
	}
	if err := verifyReleaseEvidenceV2GateGroup(script, group); err != nil {
		t.Fatal(err)
	}
	for _, command := range group.commands {
		changed := strings.Replace(script, command, "# omitted: "+command, 1)
		if err := verifyReleaseEvidenceV2GateGroup(changed, group); err == nil {
			t.Fatalf("current artifact gate lost command %q", command)
		}
	}
	selector, err := releaseConnectPolicySelectorAssignment(script, group.variable)
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range []string{"Runtime461|", "Runtime460|", "Runtime459|", "Runtime458|", "ReleaseSubstrateDial|", "CarriedFleetHistory|", "FinalSemanticRPC|"} {
		changedSelector := strings.Replace(selector, family, "", 1)
		changed := strings.Replace(script, group.variable+"='"+selector+"'", group.variable+"='"+changedSelector+"'", 1)
		if changed == script || verifyReleaseEvidenceV2GateGroup(changed, group) == nil {
			t.Fatal("current runtime/history/transport family can disappear from its actual producer job")
		}
	}
	runtimeSelector, err := releaseConnectPolicySelectorAssignment(script, "runtime_client_tests")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseSourceTestCoverage(runtimeSelector, "^Test", releaseEvidenceV2GateSources(t, []string{"../validator/runtime_identity_458_test.go", "../validator/runtime_identity_459_test.go", "../validator/runtime_identity_460_test.go", "../validator/runtime_identity_461_test.go", "../miner/fleet_runtime_458_test.go", "../crv4/validator_stake_runtime458_test.go", "../crv4/validator_stake_runtime459_test.go", "../crv4/validator_stake_runtime460_test.go", "../crv4/validator_stake_runtime461_test.go", "../crv4/reviewed_runtime_test.go", "../crv4/runtime_identity_test.go", "../crv4/runtime_identity_capacity_test.go"})); err != nil {
		t.Fatal(err)
	}
	nativeSelector, err := releaseConnectPolicySelectorAssignment(script, "native_evidence_tests")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseSourceTestCoverage(nativeSelector, "^Test", releaseEvidenceV2GateSources(t, []string{"../crv4/source_commitment_runtime455_test.go", "../crv4/source_commitment_runtime458_test.go", "../crv4/source_commitment_runtime459_test.go", "../crv4/source_commitment_runtime460_test.go", "../crv4/source_commitment_runtime461_test.go"})); err != nil {
		t.Fatal(err)
	}
}

// Both gates, the source freeze and the diagnostic inventory fence one exact
// repository set. The retired operator-proxy module is no longer checked out,
// tested or frozen by any of them.
func TestReleaseGatesFenceOneRepositorySetWithoutOperatorProxy(t *testing.T) {
	const repositories = "sn server connect sdk glog quic-go goidenticons proxy userwireguard warp gvisor sidecar operator-core vault xops config"
	declaration := "release_repos=(" + repositories + ")"
	for _, gate := range []struct {
		path        string
		declaration string
		loop        string
	}{
		{path: "../scripts/test-release-1.0-local.sh", declaration: declaration, loop: `for repo in "${release_repos[@]}"`},
		{path: "../scripts/test-release-1.0-producer-gate.sh", declaration: declaration, loop: `for repo in "${release_repos[@]}"`},
		{path: "../scripts/check-release-source-freeze.sh", declaration: declaration, loop: `for repo in "${release_repos[@]}"`},
		// The diagnostic inventory can run before a gate declares its array.
		{path: "../scripts/release-gate-jobs.sh", declaration: "for repo in " + repositories + "; do", loop: "for repo in " + repositories + "; do"},
	} {
		scriptBytes, err := os.ReadFile(gate.path)
		if err != nil {
			t.Fatal(err)
		}
		script := string(scriptBytes)
		if strings.Count(script, gate.declaration) != 1 || !strings.Contains(script, gate.loop) {
			t.Errorf("%s does not fence the exact release repository set", gate.path)
		}
		for _, retired := range []string{"operator-proxy", "operator_proxy"} {
			if strings.Contains(script, retired) {
				t.Errorf("%s still names the retired %s repository", gate.path, retired)
			}
		}
	}
}

// A diagnostic gate admits the complete current workspace; the retired
// operator-proxy checkout is not part of its inventory.
func TestReleaseGateDiagnosticInventoryAcceptsCompleteWorkspace(t *testing.T) {
	workspace := releaseSourceFreezeFixture(t)
	output, err := exec.Command("bash", "-c", `set -euo pipefail; source ../scripts/release-gate-jobs.sh; workspace="$1"; release_gate_diagnostic_inventory`, "bash", workspace).CombinedOutput()
	if err != nil || len(output) != 0 {
		t.Fatalf("complete workspace failed the diagnostic inventory: %v\n%s", err, output)
	}
}

func TestSolidityStaticGateCoversEveryDeployedRoot(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-solidity-static.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifySolidityStaticRootCensus(string(scriptBytes)); err != nil {
		t.Fatal(err)
	}
}

// Keep the live launch path bounded without weakening acceptance. Deterministic
// semantic fixtures qualify the evidence schema here, while production capture
// reconstruction and broad suites remain in the concurrent offline phase.
func TestProducerGateSeparatesCaptureFromProductionAnalysis(t *testing.T) {
	scriptBytes, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	assertReleaseConnectPolicySelector(t, script, "policy_tests")
	if err := verifyReleaseGatePrivateServiceProfile(script); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../validator/*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("enumerate producer validator roots: files=%d err=%v", len(files), err)
	}
	sources := make([]string, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		sources = append(sources, string(data))
	}
	if err := verifyReleaseProducerSelection(script, sources); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"go test ./validator ./sim-testnet -run '^$'",
		"authenticated release driver",
		"ExecutableAttestation|StopExecutableAttestation|ReleaseExecutable|AuthenticateCommandExecutable|RunMain|ParseReleaseExecutableBuildInfo|PushedSNRevision|ParseCurrentSNRevision|ReleaseGitNetworkEnvironment",
		"go test ./sim-testnet -run \"$executable_attestation_tests\"",
		"go test -race ./sim-testnet -run \"$executable_attestation_tests\"",
		"FinalCollected(Bundle|File|Chain)|FinalSemantic(PublicCapture|LaunchFoundation)",
		"ScenarioProcessLogGate|ReleaseAndProductionScenariosRequireProcessLogGate|ScenarioCompletion",
		"CampaignEvidence|DirectScenarioCompletion|EvidenceFileHashes",
		"ExactReleaseCampaignGate|ScenarioCampaignAttempt|ProductionHandoff|InitialScenarioFailure|ProductionPolicyEvidence",
		"PrepareSignedAttemptStateNamespace|ClassifyValidatorAttemptState",
		"go test -race ./validator",
		"go test -race ./sim-testnet",
		"forge test --summary",
		"go run ./sim-testnet/gencontracts --check",
		"./stabi/generate.sh --check",
		"go test ./st ./startifact",
		"Generated policy data is executable release input",
		"BlockerGeneratedTables|BlockerDefaultDataSmoke|BlockerDataGuards|BlockerHashVectors",
		"CfaaPortClassification|CfaaBlockedIps|CfaaDisabled|CfaaIngressMirrorsSourceDrops|CfaaBlockedPrefixInvariant",
		"CfaaBlockedIp4BruteForce|CfaaBlockedIp4ZeroAlloc|CfaaSearch6|CfaaInspectV6|CfaaBlockedPrefix6Invariant|CfaaInspectIcmp",
		"go test . -run \"$policy_tests\"",
		"go test -race . -run \"$policy_tests\"",
		"go test ./blocker ./security -count=1",
		"go test -race ./blocker ./security -count=1",
		"VerifyController(FullTrailFlow|PoisonAndFailurePaths",
		"StSyncChainEventsBatchesCanonicalEventBlocks",
		"StTransactionIntentReservationUsesChainAccountNonceScope",
		"go test ./sim-testnet -run '^TestReleaseLockMatchesCheckout$'",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("launch-critical producer gate omits %s", required)
		}
	}
	for _, deferred := range []string{
		"go test ./...",
		"ProduceFinalSemanticOutputs",
		"go test -race -parallel=4 -timeout 90m ./sim-testnet -count=1",
		"test-solidity-static.sh",
	} {
		if strings.Contains(script, deferred) {
			t.Errorf("offline acceptance work %s leaked into the launch-critical gate", deferred)
		}
	}
	lockIndex := strings.LastIndex(script, "TestReleaseLockMatchesCheckout")
	passedIndex := strings.LastIndex(script, "launch-critical gate passed")
	if lockIndex < 0 || passedIndex <= lockIndex {
		t.Fatalf("producer gate is not release-lock fenced: lock=%d pass=%d", lockIndex, passedIndex)
	}
}

// Alternative order is immaterial, but each reviewed group and every actual
// selected validator root must survive additions to the producer selector.
func verifyReleaseProducerSelection(script string, sources []string) error {
	const required = "Attempt|DiskAttempt|TrailPolicyDepth|StatsWrite|StatsMultiBatch|StatsSettlement|Deposited|ReleaseMeasurement|IntentStore|SteeringIntent|ExactPoolQuality|HeadEMA|ReleaseSteeringLoop|ReleaseSettlementRefresh|ReleaseArchiveV2|ReleaseHistoryAdoptionV2|ReleaseNativeObservationV2"
	selector, err := releaseConnectPolicySelectorAssignment(script, "producer_tests")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(selector, "^Test(") || !strings.HasSuffix(selector, ")") {
		return fmt.Errorf("producer selector must retain its prefix-selection boundary")
	}
	alternatives := map[string]bool{}
	for _, alternative := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(selector, "^Test("), ")"), "|") {
		alternatives[alternative] = true
	}
	for _, alternative := range strings.Split(required, "|") {
		if !alternatives[alternative] {
			return fmt.Errorf("producer selector omits required alternative %s", alternative)
		}
	}
	if err := verifyReleaseSourceTestCoverage(selector, "^Test("+required+")", sources); err != nil {
		return err
	}
	for _, command := range []string{
		`go test ./validator -run "$producer_tests" -count=1`,
		`go test -race ./validator -run "$producer_tests" -count=1`,
	} {
		if strings.Count(script, command) != 1 {
			return fmt.Errorf("producer gate must execute exactly one %s", command)
		}
	}
	return nil
}

// Expanding or reordering alternatives must not recreate the old contiguous-
// substring requirement when the actual producer root set is retained.
func TestReleaseProducerSelectionAcceptsIndependentAlternativeOrder(t *testing.T) {
	data, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	selector, err := releaseConnectPolicySelectorAssignment(script, "producer_tests")
	if err != nil {
		t.Fatal(err)
	}
	alternatives := strings.Split(strings.TrimSuffix(strings.TrimPrefix(selector, "^Test("), ")"), "|")
	for left, right := 0, len(alternatives)-1; left < right; left, right = left+1, right-1 {
		alternatives[left], alternatives[right] = alternatives[right], alternatives[left]
	}
	reordered := "^Test(" + strings.Join(alternatives, "|") + "|FutureProducerBoundary)"
	script = strings.Replace(script, "producer_tests='"+selector+"'", "producer_tests='"+reordered+"'", 1)
	sources := []string{"func TestAttemptOwnedBoundary(t *testing.T) {}\nfunc TestStatsWriteAdjacentBoundary(t *testing.T) {}\n"}
	if err := verifyReleaseProducerSelection(script, sources); err != nil {
		t.Fatal(err)
	}
}

// Required old and newly added groups, prefix semantics, and both execution
// modes remain independently checked after the selector guard is repaired.
func TestReleaseProducerSelectionRejectsRequiredRootOmission(t *testing.T) {
	data, err := os.ReadFile("../scripts/test-release-1.0-producer-gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	selector, err := releaseConnectPolicySelectorAssignment(script, "producer_tests")
	if err != nil {
		t.Fatal(err)
	}
	sources := []string{"func TestAttemptOwnedBoundary(t *testing.T) {}\nfunc TestStatsWriteAdjacentBoundary(t *testing.T) {}\n"}
	for _, omitted := range []string{"|Deposited", "|StatsWrite", "|ReleaseSettlementRefresh", "|ReleaseArchiveV2", "|ReleaseHistoryAdoptionV2", "|ReleaseNativeObservationV2"} {
		changed := strings.Replace(script, "producer_tests='"+selector+"'", "producer_tests='"+strings.Replace(selector, omitted, "", 1)+"'", 1)
		if err := verifyReleaseProducerSelection(changed, sources); err == nil {
			t.Errorf("producer guard admitted omitted %s", omitted)
		}
	}
	for _, changed := range []string{
		strings.Replace(script, "producer_tests='"+selector+"'", "producer_tests='"+selector+"$'", 1),
		strings.Replace(script, `go test -race ./validator -run "$producer_tests" -count=1`, ":", 1),
	} {
		if err := verifyReleaseProducerSelection(changed, sources); err == nil {
			t.Error("producer guard admitted narrowed roots or missing race execution")
		}
	}
}

// Both actual gate profiles must reject missing, redirected, or reordered
// admission steps without starting any service or test subprocess.
func TestReleaseGatePrivateProfileRejectsSharedRedirectsAndReordering(t *testing.T) {
	for _, path := range []string{"../scripts/test-release-1.0-producer-gate.sh", "../scripts/test-release-1.0-local.sh"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		script := string(data)
		if err := verifyReleaseGatePrivateServiceProfile(script); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, command := range []string{
			`release_gate_services_start "$release_gate_root" "$workspace" "$sn_repo/deploy/testnet/release.lock.yml"`,
			`export WARP_ENV=local`,
			`export WARP_SERVICE=test`,
			`source "$RELEASE_GATE_SERVICE_ENV"`,
			`source "$workspace/server/test-env.sh"`,
			`test_env_validate_suite_resource_manifest "$TEST_ENV_SUITE_RESOURCE_MANIFEST" "$WARP_VAULT_HOME" "$WARP_CONFIG_HOME"`,
		} {
			if err := verifyReleaseGatePrivateServiceProfile(strings.Replace(script, command, ":", 1)); err == nil {
				t.Errorf("%s admitted missing %s", path, command)
			}
		}
		reordered := strings.Replace(script, `source "$RELEASE_GATE_SERVICE_ENV"`, "private_profile_source_placeholder", 1)
		reordered = strings.Replace(reordered, `source "$workspace/server/test-env.sh"`, `source "$RELEASE_GATE_SERVICE_ENV"`, 1)
		reordered = strings.Replace(reordered, "private_profile_source_placeholder", `source "$workspace/server/test-env.sh"`, 1)
		for _, changed := range []string{
			reordered,
			script + "\nexport BRINGYOUR_POSTGRES_HOSTNAME=local-pg.bringyour.com\n",
			script + "\nexport BRINGYOUR_REDIS_HOSTNAME=127.0.0.1\n",
			strings.Replace(script, `source "$RELEASE_GATE_SERVICE_ENV"`, `source "$workspace/server/test-env.sh"`, 1),
			strings.Replace(script, `source "$RELEASE_GATE_SERVICE_ENV"`, "go test ./controller\n"+`source "$RELEASE_GATE_SERVICE_ENV"`, 1),
		} {
			if err := verifyReleaseGatePrivateServiceProfile(changed); err == nil {
				t.Errorf("%s admitted shared, duplicate, or premature database admission", path)
			}
		}
	}
}

func assertReleaseGateAssignmentFilterProfile(t *testing.T, scriptPath, gate string) {
	t.Helper()
	scriptBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	profileIndex := strings.Index(script, "export WARP_ENV=local")
	if profileIndex < 0 {
		t.Fatalf("%s gate has no isolated database profile", gate)
	}
	beforeProfile, databaseProfile := script[:profileIndex], script[profileIndex:]
	for _, name := range []string{
		"VerifySimulationAssignmentFilter(BlocksSeedPendingAndFutureAssignments|DoesNotAffectAnotherValidator)",
		"StSyncChainEventsBatchesCanonicalEventBlocks",
		"StTransactionIntentReservationUsesChainAccountNonceScope",
		"StDepositCustody(ReconcilesPreparedFundingBeforeNewSizing|StagesRoundingOnceAndCreditsExactPrincipal|LostFundingReplyDoesNotRepeatTransfer|RetainsUnderfundedSuccessWithoutAnotherTransfer)",
		"StReplacementWaitReadErrorCannotAuthorizeReplacement",
	} {
		if strings.Contains(beforeProfile, name) || !strings.Contains(databaseProfile, name) {
			t.Errorf("database-backed %s test %s is not confined to the isolated profile", gate, name)
		}
	}
	match := regexp.MustCompile(`(?m)^\s*filter_pure_tests='([^'\n]+)'\s*$`).FindStringSubmatch(script)
	if len(match) != 2 {
		t.Fatalf("%s gate has no explicit pure assignment-filter selector", gate)
	}
	selector, err := regexp.Compile(match[1])
	if err != nil {
		t.Fatalf("compile pure assignment-filter selector: %v", err)
	}
	files, err := filepath.Glob(filepath.Join("..", "..", "server", "controller", "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("enumerate operator controller tests: files=%d err=%v", len(files), err)
	}
	selected := 0
	for _, file := range files {
		raw, readErr := os.ReadFile(file)
		if readErr != nil {
			t.Fatal(readErr)
		}
		names, err := releaseSourceTestDeclarations(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if !strings.HasPrefix(name, "TestVerifySimulationAssignmentFilter") || !selector.MatchString(name) {
				continue
			}
			selected++
			if strings.HasSuffix(file, "_db_test.go") {
				t.Errorf("pre-profile selector admits database test %s from %s", name, file)
			}
		}
	}
	if selected < 10 {
		t.Fatalf("pure assignment-filter coverage unexpectedly shrank to %d tests", selected)
	}
}

func TestProducerGateDoesNotSelectDatabaseTestsBeforeItsIsolatedProfile(t *testing.T) {
	assertReleaseGateAssignmentFilterProfile(t, "../scripts/test-release-1.0-producer-gate.sh", "producer")
}

func TestLocalGateDoesNotSelectDatabaseTestsBeforeItsIsolatedProfile(t *testing.T) {
	assertReleaseGateAssignmentFilterProfile(t, "../scripts/test-release-1.0-local.sh", "local")
}
