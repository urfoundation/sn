package crv4

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// catalog-501-502.json, the fleet runtime authority for Finney's runtimes 501
// and 502, restates for each runtime exactly the identity, `:code` hash and
// metadata hash these tests hold from Finney's archive (the first block each
// runtime ran), and lists only purposes whose consumed items that runtime's
// exact metadata carries.
func TestRuntime501And502FleetCatalogEntriesMatchTheReviewedRuntimes(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/catalog-501-502.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		RuntimeCatalog []struct {
			RuntimeVersion      RuntimeVersionIdentity `json:"runtime_version"`
			RuntimeCodeHash     string                 `json:"runtime_code_hash"`
			RuntimeMetadataHash string                 `json:"runtime_metadata_hash"`
			Purposes            []FleetRuntimePurpose  `json:"purposes"`
		} `json:"runtime_catalog"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.RuntimeCatalog) != len(runtime502TestRuntimes) {
		t.Fatalf("the catalog lists %d runtimes, want %d", len(catalog.RuntimeCatalog), len(runtime502TestRuntimes))
	}
	every := []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite}
	for index, runtime := range runtime502TestRuntimes {
		entry := catalog.RuntimeCatalog[index]
		if entry.RuntimeVersion != runtime.identity || entry.RuntimeCodeHash != runtime.code || entry.RuntimeMetadataHash != runtime.hash {
			t.Fatalf("catalog entry %d is not %s: %+v", index, runtime.name(), entry)
		}
		if !slices.Equal(entry.Purposes, every) {
			t.Fatalf("%s lists purposes %v, want every fleet purpose %v", runtime.name(), entry.Purposes, every)
		}
		metadata := runtime.metadata(t)
		for _, purpose := range entry.Purposes {
			if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
				t.Fatalf("%s fleet purpose %s differs: %v", runtime.name(), purpose, err)
			}
		}
	}
}
