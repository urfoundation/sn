package crv4

import (
	"encoding/json"
	"os"
	"testing"
)

// runtime-507.json, the fleet runtime authority for Finney's runtime 507,
// restates exactly the identity, `:code` hash and metadata hash these tests
// hold from Finney's archive (block 9730747, the first block of 507), and
// every fleet runtime purpose its review scope covers passes against 507's
// exact metadata.
func TestRuntime507FleetAuthorityMatchesTheReviewedRuntime(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/runtime-507.json")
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
	if document.Schema != "urnetwork-mainnet-fleet-runtime-authority-v1" || document.RuntimeSourceCommit != "3b2f5daf69a64b6626f2d9f00939aaf1e96d307a" {
		t.Fatalf("runtime-507.json is not the v1 document for subtensor release-507 3b2f5daf: %s, %s", document.Schema, document.RuntimeSourceCommit)
	}
	if document.RuntimeVersion != runtime507TestIdentity || document.RuntimeCodeHash != runtime507TestCodeHash || document.RuntimeMetadataHash != runtime507TestMetadataHash {
		t.Fatalf("runtime-507.json is not runtime507: %+v %s %s", document.RuntimeVersion, document.RuntimeCodeHash, document.RuntimeMetadataHash)
	}
	metadata := runtime507TestRuntime.metadata(t)
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime507 fleet purpose %s differs: %v", purpose, err)
		}
	}
}
