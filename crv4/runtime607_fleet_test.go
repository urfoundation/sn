package crv4

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// catalog-604-607.json, the fleet runtime authority for Finney's runtimes 604 and
// 607, restates for each runtime exactly the identity, `:code` hash and metadata
// hash these tests hold (607's from upstream's test network, which Finney serves
// too), and lists only purposes whose consumed items that runtime's exact metadata
// carries.
func TestRuntime604And607FleetCatalogEntriesMatchTheReviewedRuntimes(t *testing.T) {
	requireFleetCatalogRuntimes(t, "catalog-604-607.json", runtime604TestRuntime, runtime607TestRuntime)
}

// The published catalog lists exactly these reviewed runtimes, in this order.
func requireFleetCatalogRuntimes(t *testing.T, name string, runtimes ...runtime502TestRuntime) {
	t.Helper()
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/" + name)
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
	if len(catalog.RuntimeCatalog) != len(runtimes) {
		t.Fatalf("the catalog lists %d runtimes, want %d", len(catalog.RuntimeCatalog), len(runtimes))
	}
	every := []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite}
	for index, runtime := range runtimes {
		entry := catalog.RuntimeCatalog[index]
		if entry.RuntimeVersion != runtime.identity || entry.RuntimeCodeHash != runtime.code || entry.RuntimeMetadataHash != runtime.hash {
			t.Fatalf("catalog entry %d is not runtime %d: %+v", index, runtime.identity.SpecVersion, entry)
		}
		if !slices.Equal(entry.Purposes, every) {
			t.Fatalf("runtime %d lists purposes %v, want every fleet purpose %v", runtime.identity.SpecVersion, entry.Purposes, every)
		}
		metadata := runtime.metadata(t)
		for _, purpose := range entry.Purposes {
			if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
				t.Fatalf("runtime %d fleet purpose %s differs: %v", runtime.identity.SpecVersion, purpose, err)
			}
		}
	}
}
