package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-604.json, the fleet runtime authority for Finney's runtime 604,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from Finney, which serves them since block 9830527, the first block of
// 604, and every fleet runtime purpose its review scope
// covers passes against 604's exact metadata.
func TestRuntime604FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-604.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Schema              string                 `json:"schema"`
		RuntimeSourceCommit string                 `json:"runtime_source_commit"`
		RuntimeVersion      RuntimeVersionIdentity `json:"runtime_version"`
		RuntimeCodeHash     string                 `json:"runtime_code_hash"`
		RuntimeMetadataHash string                 `json:"runtime_metadata_hash"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "c8bd005c7df37d4144a8d11881c51f6cfd2392d1" {
		t.Fatalf("runtime-604.json is not the v1 document for subtensor v604 c8bd005c: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime604TestIdentity || document.RuntimeCodeHash != runtime604TestCodeHash || document.RuntimeMetadataHash != runtime604TestMetadataHash {
		t.Fatalf("runtime-604.json is not runtime604: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime604TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime604 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
