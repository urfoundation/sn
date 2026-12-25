package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-602.json, the fleet runtime authority for Finney's runtime 602,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from the release's Wasm, which Finney's archive serves at block 9781144,
// the first block of 602, and every fleet runtime purpose its review scope
// covers passes against 602's exact metadata.
func TestRuntime602FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-602.json")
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
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "2b776f21d01eab2c6bab28d8157d764448fa9040" {
		t.Fatalf("runtime-602.json is not the v1 document for subtensor v602 2b776f21: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime602TestIdentity || document.RuntimeCodeHash != runtime602TestCodeHash || document.RuntimeMetadataHash != runtime602TestMetadataHash {
		t.Fatalf("runtime-602.json is not runtime602: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime602TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime602 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
