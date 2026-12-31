//go:build linux || darwin

// How a pending intent ended is stored as its reason. Two of the reasons are
// written only after the receipt scan read every finalized block from the
// intent's preparation through a boundary and found its extrinsic in none, at a
// boundary past which its signed bytes can never be included. A third, a failed
// dispatch, means the extrinsic was in a block. Whoever needs an intent that
// never was in one asks here; every other failure is not known to be such.
package validator

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

const (
	productionPendingNonceSpentReason      = "steering nonce %d was consumed by a different finalized extrinsic by scanned block %d"
	productionPendingRuntimeReplacedReason = "steering bytes signed under runtime %s/%d were not included through block %d, whose runtime %s/%d rejects their signed spec version"
)

var (
	productionPendingNonceSpentPattern      = regexp.MustCompile(`^steering nonce ([0-9]+) was consumed by a different finalized extrinsic by scanned block ([0-9]+)$`)
	productionPendingRuntimeReplacedPattern = regexp.MustCompile(`^steering bytes signed under runtime ([^\s/]+)/([0-9]+) were not included through block ([0-9]+), whose runtime ([^\s/]+)/([0-9]+) rejects their signed spec version$`)
)

// Another finalized extrinsic spent the nonce by block.
func productionPendingNonceSpent(nonce uint32, block uint64) error {
	return fmt.Errorf(productionPendingNonceSpentReason, nonce, block)
}

// The boundary's runtime refuses bytes bound to the earlier spec for good.
func productionPendingRuntimeReplaced(signedName string, signedVersion, block uint64, boundaryName string, boundaryVersion uint64) error {
	return fmt.Errorf(productionPendingRuntimeReplacedReason, signedName, signedVersion, block, boundaryName, boundaryVersion)
}

// Whether a failed intent is proved never to have been in a block. The stored
// reason must be exactly one the pending owner writes for this intent's own
// nonce or signing runtime, through a block at or after its preparation.
func productionPendingNeverIncluded(intent *SteeringIntent) bool {
	if intent == nil || intent.Status != "failed" || intent.Prepared == nil || intent.ExtrinsicHash != "" || intent.FinalizedBlock != 0 || intent.FinalizedBlockHash != "" || intent.ApplicationBlock != 0 {
		return false
	}
	if match := productionPendingNonceSpentPattern.FindStringSubmatch(intent.Error); match != nil {
		nonce, nonceErr := strconv.ParseUint(match[1], 10, 32)
		block, blockErr := strconv.ParseUint(match[2], 10, 64)
		return errors.Join(nonceErr, blockErr) == nil && uint32(nonce) == intent.Prepared.AccountNonce && block >= intent.Prepared.PreparedAtBlock &&
			productionPendingNonceSpent(uint32(nonce), block).Error() == intent.Error
	}
	if match := productionPendingRuntimeReplacedPattern.FindStringSubmatch(intent.Error); match != nil {
		signed, signedErr := strconv.ParseUint(match[2], 10, 32)
		block, blockErr := strconv.ParseUint(match[3], 10, 64)
		boundary, boundaryErr := strconv.ParseUint(match[5], 10, 32)
		return errors.Join(signedErr, blockErr, boundaryErr) == nil && match[1] == match[4] && boundary > signed && block >= intent.Prepared.PreparedAtBlock &&
			productionPendingRuntimeReplaced(match[1], signed, block, match[4], boundary).Error() == intent.Error
	}
	return false
}
