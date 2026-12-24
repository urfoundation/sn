package validator

// The settlement cadence a coordinator policy version may have under the
// canonical policy hash. The owner Safe schedules versions with schedulePolicy,
// under the same hash, from a later epoch: production cadence once, and the
// deposit caps since. It may also widen the root commit window (owner
// 2026-12-14: 14,400 blocks, two days, so that a failing close has time to be
// fixed). The window is read from the chain wherever it is applied: STSettlement2
// closes and commits epoch e in [end(e), end(e) + policyAt(e).rootCommitWindowBlocks],
// and the deposit audit's deadline for e is the same (release_deposit_usage_v2.go).
// So the window is the one cadence field validators read from each version
// instead of matching it exactly.

import (
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

// releaseCadenceMatches reports whether a coordinator policy version's cadence
// is the canonical policy's: its initial settlement cadence exactly, or its
// production cadence from the first production epoch, with a root commit window
// that releaseRootCommitWindowAccepted accepts. The epoch length, finalize
// offset and close grace stay exact: epoch boundaries, claim expiry and the
// close rule are derived from them.
func releaseCadenceMatches(policy protocol.Policy, actual stabi.STCoordinatorPolicySnapshot) bool {
	settlement := policy.Settlement
	initial := actual.EpochBlocks == settlement.EpochBlocks &&
		actual.RootCommitWindowBlocks == settlement.RootCommitWindowBlocks &&
		actual.FinalizeOffsetBlocks == settlement.FinalizeOffsetBlocks &&
		actual.CloseGraceBlocks == settlement.CloseGraceBlocks
	production := policy.ProductionCadence
	productionMatch := actual.EpochBlocks == production.EpochBlocks &&
		releaseRootCommitWindowAccepted(production, actual.RootCommitWindowBlocks) &&
		actual.FinalizeOffsetBlocks == production.FinalizeOffsetBlocks &&
		actual.CloseGraceBlocks == production.CloseGraceBlocks &&
		actual.EffectiveEpoch >= production.AfterAcceleratedEpochs
	return initial || productionMatch
}

// ReleaseCoordinatorCadenceAccepted is the validators' cadence rule for a
// coordinator policy version, for tools outside this package: sn-mainnet's
// owner-call-coordinator review refuses a version validators would stop on.
func ReleaseCoordinatorCadenceAccepted(policy protocol.Policy, actual stabi.STCoordinatorPolicySnapshot) bool {
	return releaseCadenceMatches(policy, actual)
}

// releaseRootCommitWindowAccepted reports whether a production version's root
// commit window is one validators accept: at least the canonical policy's, so
// a version can only give the operator more time to close and commit, never
// less, and at most the canonical finalize offset, the coordinator's own upper
// bound (STCoordinator._validatePolicy). At that bound a root committed at the
// window's last block still clears vault2's challenge window (14,400 blocks)
// long before the next epoch ends, when it becomes replaceable
// (STSettlement2.registerOperatorPool's CadenceTooShort rule): on mainnet,
// 14,400 + 14,400 of 50,400 blocks.
func releaseRootCommitWindowAccepted(production protocol.CadenceSnapshot, window uint64) bool {
	return production.RootCommitWindowBlocks != 0 &&
		production.RootCommitWindowBlocks <= window &&
		window <= production.FinalizeOffsetBlocks
}
