package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-600.json, the fleet runtime authority for Finney's runtime 600,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from Finney's archive (block 9751811, the first block of 600), and
// every fleet runtime purpose its review scope covers passes against 600's
// exact metadata.
func TestRuntime600FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-600.json")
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
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "e51a5410a594c9e9db91ea3cac66c093e0c832ce" {
		t.Fatalf("runtime-600.json is not the v1 document for subtensor v600 e51a5410: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime600TestIdentity || document.RuntimeCodeHash != runtime600TestCodeHash || document.RuntimeMetadataHash != runtime600TestMetadataHash {
		t.Fatalf("runtime-600.json is not runtime600: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime600TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime600 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
