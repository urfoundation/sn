package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-506.json, the fleet runtime authority for Finney's runtime 506,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from Finney's archive (block 9729425, the first block of 506), and
// every fleet runtime purpose its review scope covers passes against 506's
// exact metadata.
func TestRuntime506FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-506.json")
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
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "536013fa7f00bff3aa254cc818d80d64da4772c9" {
		t.Fatalf("runtime-506.json is not the v1 document for subtensor tag v506: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime506TestIdentity || document.RuntimeCodeHash != runtime506TestCodeHash || document.RuntimeMetadataHash != runtime506TestMetadataHash {
		t.Fatalf("runtime-506.json is not runtime506: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime506TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime506 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
