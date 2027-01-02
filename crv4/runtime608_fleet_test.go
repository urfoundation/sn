package crv4

import "testing"

// catalog-604-607-608.json adds Finney's runtime 608 to the runtimes of
// catalog-604-607.json. Each entry restates exactly the identity, `:code` hash and
// metadata hash these tests hold, and lists only purposes whose consumed items that
// runtime's exact metadata carries.
func TestRuntime604And607And608FleetCatalogEntriesMatchTheReviewedRuntimes(t *testing.T) {
	requireFleetCatalogRuntimes(t, "catalog-604-607-608.json", runtime604TestRuntime, runtime607TestRuntime, runtime608TestRuntime)
}
