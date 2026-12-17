package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-508.json, the fleet runtime authority for Finney's runtime 508,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from Finney's archive (block 9737440, the first block of 508), and
// every fleet runtime purpose its review scope covers passes against 508's
// exact metadata.
func TestRuntime508FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-508.json")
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
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "2ef149c0960e9e5495af2833b35574cb4e69ee8a" {
		t.Fatalf("runtime-508.json is not the v1 document for subtensor v508 2ef149c0: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime508TestIdentity || document.RuntimeCodeHash != runtime508TestCodeHash || document.RuntimeMetadataHash != runtime508TestMetadataHash {
		t.Fatalf("runtime-508.json is not runtime508: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime508TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime508 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
