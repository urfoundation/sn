//go:build linux || darwin

package validator

import "testing"

// The startup history counts the retention from the settlement epoch after
// its newest retained terminal; without a terminal nothing is past it.
func TestStartupHistoryPastRetention(t *testing.T) {
	history := &releaseEvidenceV2StartupHistory{retentionEpoch: 20}
	if !history.pastRetention(12) || history.pastRetention(13) || history.pastRetention(20) {
		t.Fatal("the startup history's retention differs from the attempt object retention")
	}
	if (&releaseEvidenceV2StartupHistory{}).pastRetention(0) {
		t.Fatal("a history without a terminal is past its retention")
	}
}
