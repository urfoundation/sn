//go:build linux || darwin

// The owner Safe may widen the production root commit window under the
// canonical policy hash (owner 2026-12-14: 14,400 blocks, two days). Both
// cadence readers, current steering and historical decision replay, accept a
// widened window from the coordinator's own snapshot and still refuse one
// below the signed policy's or above its finalize offset.
package validator

import (
	"math/big"
	"strings"
	"testing"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/stabi"
)

// The steady mainnet fixture (release_mainnet_cadence_test.go): 50,400-block
// epochs, a 1,200-block root commit window, a 14,400-block finalize offset
// and 120 blocks of close grace, read through the actual finalized snapshot.
func releaseRootWindowTestCheck(t *testing.T, window uint64) (steer error, replay error) {
	t.Helper()
	authority, fixture := newReleaseMainnetCadenceTestFixture(t)
	snapshot := releaseRateAmendmentTestSnapshot(t, authority.cfg.Policy, 0, 10)
	snapshot.RootCommitWindowBlocks = window
	fixture.set(t, "policyAt", fixture.chain.coordinator.PackPolicyAt(big.NewInt(0)), snapshot)
	read, err := fixture.chain.ReleaseSnapshotContext(t.Context())
	if err != nil {
		t.Fatalf("window %d: the finalized snapshot was not read: %v", window, err)
	}
	if read.Policy.RootCommitWindowBlocks != window {
		t.Fatalf("window %d: the snapshot read %d", window, read.Policy.RootCommitWindowBlocks)
	}
	steerer := &ReleaseSteerer{cfg: authority.cfg, chain: fixture.chain, native: authority.rpc.native}
	steer = steerer.validatePinnedChains(t.Context(), read, &crv4.EpochScheduleState{CurrentBlock: 150}, mainnetRuntimeTestBlock(150))
	replay = validateReleaseDecisionChainV2Policy(fixture.query, read.Policy)
	return steer, replay
}

// Before this change both readers matched the window exactly, so a widened
// window stopped steering ("coordinator policy fields do not match the
// canonical local policy") and refused every replayed decision.
func TestReleaseRootCommitWindowWidenedOnChainIsAccepted(t *testing.T) {
	for _, window := range []uint64{7_200, 14_400} {
		steer, replay := releaseRootWindowTestCheck(t, window)
		if steer != nil {
			t.Errorf("a %d-block root commit window under the canonical hash stopped current steering: %v", window, steer)
		}
		if replay != nil {
			t.Errorf("a %d-block root commit window under the canonical hash refused historical decision replay: %v", window, replay)
		}
	}
}

// The signed policy's own window is accepted as before.
func TestReleaseRootCommitWindowCanonicalStillAccepted(t *testing.T) {
	steer, replay := releaseRootWindowTestCheck(t, 1_200)
	if steer != nil || replay != nil {
		t.Fatalf("the canonical 1,200-block window is refused: steering %v, replay %v", steer, replay)
	}
}

// A window may only widen, up to the coordinator's own bound, the finalize
// offset: below the signed policy's window (down to the close grace) or past
// the finalize offset, both readers refuse it.
func TestReleaseRootCommitWindowOutsideBoundsIsRefused(t *testing.T) {
	for _, window := range []uint64{120, 1_199, 14_401, 50_399} {
		steer, replay := releaseRootWindowTestCheck(t, window)
		if steer == nil || !strings.Contains(steer.Error(), "coordinator policy fields do not match the canonical local policy") {
			t.Errorf("a %d-block root commit window was not refused by current steering: %v", window, steer)
		}
		if replay == nil || !strings.Contains(replay.Error(), "decision on-chain policy fields differ from canonical configuration") {
			t.Errorf("a %d-block root commit window was not refused by historical decision replay: %v", window, replay)
		}
	}
}

// Widening the window changes nothing else: a version that also changes the
// epoch length, finalize offset or close grace is refused as before.
func TestReleaseRootCommitWindowWideningKeepsOtherFieldsExact(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		change func(*stabi.STCoordinatorPolicySnapshot)
	}{
		{name: "epoch", change: func(policy *stabi.STCoordinatorPolicySnapshot) { policy.EpochBlocks++ }},
		{name: "finalize", change: func(policy *stabi.STCoordinatorPolicySnapshot) { policy.FinalizeOffsetBlocks++ }},
		{name: "close", change: func(policy *stabi.STCoordinatorPolicySnapshot) { policy.CloseGraceBlocks++ }},
	} {
		authority, fixture := newReleaseMainnetCadenceTestFixture(t)
		snapshot := releaseRateAmendmentTestSnapshot(t, authority.cfg.Policy, 0, 10)
		snapshot.RootCommitWindowBlocks = 14_400
		testCase.change(&snapshot)
		fixture.set(t, "policyAt", fixture.chain.coordinator.PackPolicyAt(big.NewInt(0)), snapshot)
		read, err := fixture.chain.ReleaseSnapshotContext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		steerer := &ReleaseSteerer{cfg: authority.cfg, chain: fixture.chain, native: authority.rpc.native}
		if err := steerer.validatePinnedChains(t.Context(), read, &crv4.EpochScheduleState{CurrentBlock: 150}, mainnetRuntimeTestBlock(150)); err == nil {
			t.Errorf("%s: a widened window carried another changed cadence field into current steering", testCase.name)
		}
		if err := validateReleaseDecisionChainV2Policy(fixture.query, read.Policy); err == nil {
			t.Errorf("%s: a widened window carried another changed cadence field into historical decision replay", testCase.name)
		}
	}
}

// The shipped mainnet terms (mainnet-profile.json, deploy/mainnet/policy-v1.yml)
// against the coordinator's versions as they stand (policy index 2, from epoch
// 5: 50,400 / 1,200 / 14,400 / 120, caps 3,000 and 156,000 alpha) and the version
// the owner Safe would schedule, which changes only the window (14,400) and
// the effective epoch. The initial one-day cadence of epoch 0 keeps its exact
// window.
func TestReleaseRootCommitWindowMainnetVersions(t *testing.T) {
	profile, err := readReleaseMainnetProfile()
	if err != nil {
		t.Fatal(err)
	}
	policy := profile.Config.Policy
	hash, err := policy.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if policy.Settlement.EpochBlocks != 7_200 || policy.Settlement.FinalizeOffsetBlocks != 2_400 || policy.ProductionCadence.AfterAcceleratedEpochs != 1 ||
		policy.ProductionCadence.EpochBlocks != 50_400 || policy.ProductionCadence.RootCommitWindowBlocks != 1_200 || policy.ProductionCadence.FinalizeOffsetBlocks != 14_400 {
		t.Fatal("the shipped mainnet policy is not the one this test describes")
	}
	version := func(effective, epochBlocks, window, finalize uint64) stabi.STCoordinatorPolicySnapshot {
		return stabi.STCoordinatorPolicySnapshot{PolicyHash: hash, EffectiveEpoch: effective, EffectiveBlock: 9_448_828,
			EpochBlocks: epochBlocks, RootCommitWindowBlocks: window, FinalizeOffsetBlocks: finalize, CloseGraceBlocks: 120,
			ClaimTTLEpochs: 8, ClaimGraceEpochs: 1, MaximumBindingValidityEpochs: 12, CommitmentMaxAgeBlocks: 100_800,
			EpochDepositCapRao: big.NewInt(3_000_000_000_000), CampaignDepositCapRao: big.NewInt(156_000_000_000_000)}
	}
	replay := func(epoch uint64, actual stabi.STCoordinatorPolicySnapshot) error {
		query := releaseDecisionChainV2Query{policy: policy, boundary: AttemptBoundary{SettlementEpoch: epoch}}
		query.domain.PolicyHash = hash
		return validateReleaseDecisionChainV2Policy(query, actual)
	}
	if err := replay(10, version(5, 50_400, 1_200, 14_400)); err != nil {
		t.Fatalf("the version in force from epoch 5 is refused: %v", err)
	}
	if err := replay(12, version(12, 50_400, 14_400, 14_400)); err != nil {
		t.Fatalf("the owner's 14,400-block version is refused: %v", err)
	}
	if err := replay(12, version(12, 50_400, 14_401, 14_400)); err == nil {
		t.Fatal("a window past the finalize offset is accepted")
	}
	if err := replay(0, version(0, 7_200, 1_200, 2_400)); err != nil {
		t.Fatalf("epoch 0's initial cadence is refused: %v", err)
	}
	if err := replay(0, version(0, 7_200, 2_400, 2_400)); err == nil {
		t.Fatal("the initial cadence's window widened")
	}
}
