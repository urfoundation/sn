package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-603.json, the fleet runtime authority for Finney's runtime 603,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from the release's Wasm, which Finney's archive serves at block 9816432,
// the first block of 603, and every fleet runtime purpose its review scope
// covers passes against 603's exact metadata.
func TestRuntime603FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-603.json")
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
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "8f13c4442fd62a29c7f850e1244cc9053104ebb1" {
		t.Fatalf("runtime-603.json is not the v1 document for subtensor v603 8f13c444: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime603TestIdentity || document.RuntimeCodeHash != runtime603TestCodeHash || document.RuntimeMetadataHash != runtime603TestMetadataHash {
		t.Fatalf("runtime-603.json is not runtime603: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime603TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime603 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
