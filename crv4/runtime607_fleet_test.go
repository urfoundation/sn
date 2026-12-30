package crv4

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
)

// catalog-604-607.json, the fleet runtime authority for Finney's runtimes 604 and
// 607, restates for each runtime exactly the identity, `:code` hash and metadata
// hash these tests hold (607's from upstream's test network, which Finney serves
// too), and lists only purposes whose consumed items that runtime's exact metadata
// carries.
func TestRuntime604And607FleetCatalogEntriesMatchTheReviewedRuntimes(t *testing.T) {
	raw, err := os.ReadFile("../mainnet/fleet-runtime-authority/catalog-604-607.json")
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
	runtimes := []struct {
		identity   RuntimeVersionIdentity
		code, hash string
		metadata   *types.Metadata
	}{
		{runtime604TestIdentity, runtime604TestCodeHash, runtime604TestMetadataHash, runtime604TestRuntime.metadata(t)},
		{runtime607TestIdentity, runtime607TestCodeHash, runtime607TestMetadataHash, runtime607TestRuntime.metadata(t)},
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
		for _, purpose := range entry.Purposes {
			if err := ValidateFleetRuntimeMetadata(runtime.metadata, purpose); err != nil {
				t.Fatalf("runtime %d fleet purpose %s differs: %v", runtime.identity.SpecVersion, purpose, err)
			}
		}
	}
}
