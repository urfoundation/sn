//go:build linux || darwin

// Runtime509 (upstream tag v509 at 30a3d5cd), enacted on Finney from block
// 9750433 on 2026-12-18. A validator that admits 508 but not 509 holds on
// every native snapshot; this admits 509 at SubnetInfoRuntimeApi version5.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// Finney's :code hash and state_getMetadata hash at block 9750433, the first
// block of runtime509; its version reply is runtime508's with spec 509 and
// SubnetInfoRuntimeApi (0x8375104b299b74c5) at version5.
const productionSuccessorTest509Code = "0x88e1ca4c20acfa9b632874d0368cc03305d3de7bae5869fd68e63938287ead98"
const productionSuccessorTest509Metadata = "0x5190377fd31c7a8f571c534dcdc58f43e909f9ee5e14fad426f27972df25e74d"

func useProductionSuccessor509(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime509-metadata.scale.gz.base64", productionSuccessorTest509Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":509`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	if !strings.Contains(reply, `"specVersion":509`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("the 506 version reply no longer has the shape the 509 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest509Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// The 2026-12-18 failure: a running validator that crossed 506, 507 and 508
// meets the enacted 509, and binds its signing view at 509 and transaction
// version 3 without a restart. Before this review it refused 509 as not a
// successor.
func TestProductionRuntimeSuccessorCrossesRuntime508ToTheEnactedRuntime509(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor506(t, fixture, nil)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170)); err != nil || uint32(native.Runtime.SpecVersion) != 506 {
		t.Fatalf("runtime506 is not admitted before the 507 switch: %v", err)
	}
	useProductionSuccessor507(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(175)); err != nil || uint32(native.Runtime.SpecVersion) != 507 {
		t.Fatalf("runtime507 is not admitted before the 508 switch: %v", err)
	}
	useProductionSuccessor508(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(178)); err != nil || uint32(native.Runtime.SpecVersion) != 508 {
		t.Fatalf("runtime508 is not admitted before the 509 switch: %v", err)
	}
	useProductionSuccessor509(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(179)); err != nil {
		t.Fatalf("the running validator holds on the 509 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 509 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 509 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 509 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime509DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor509(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27002, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime509 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor509(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime509 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime509 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 510 is still refused and held.
func TestProductionRuntime509RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor509(t, fixture)
	fixture.successorVersion["specVersion"] = 510
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("510 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 510 refusal is not held: %v", err)
	}
}
