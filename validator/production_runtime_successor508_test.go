//go:build linux || darwin

// Runtime508 (upstream tag v508 at 2ef149c0), enacted on Finney from block
// 9737440 on 2026-12-16. A validator that admits 507 but not 508 held on
// every native snapshot; this admits 508 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// Finney's :code hash and state_getMetadata hash at block 9737440, the first
// block of runtime508; its version reply is runtime507's with spec 508 plus
// TaoRemovalRuntimeApi (0x35cd623a4e02bb0d) at version 1.
const productionSuccessorTest508Code = "0xfff89d91c8b0ad16124429cdfff864269a27cf135a4b5bd572f0890cd73ae9e9"
const productionSuccessorTest508Metadata = "0x5253853b337fc30e062230bf54164a1f7cc5eb66fbfe9a233ab9de5b1484be7e"

func useProductionSuccessor508(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime508-metadata.scale.gz.base64", productionSuccessorTest508Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":508`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	if !strings.Contains(reply, `"specVersion":508`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) {
		t.Fatal("the 506 version reply no longer has the shape the 508 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest508Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// The 2026-12-16 failure: a running validator that crossed 506 and 507 meets
// the enacted 508, and binds its signing view at 508 and transaction version 3
// without a restart. Before this review it refused 508 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime507ToTheEnactedRuntime508(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor506(t, fixture, nil)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(175)); err != nil || uint32(native.Runtime.SpecVersion) != 506 {
		t.Fatalf("runtime506 is not admitted before the 507 switch: %v", err)
	}
	useProductionSuccessor507(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(178)); err != nil || uint32(native.Runtime.SpecVersion) != 507 {
		t.Fatalf("runtime507 is not admitted before the 508 switch: %v", err)
	}
	useProductionSuccessor508(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(179)); err != nil {
		t.Fatalf("the running validator holds on the 508 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 508 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 508 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 508 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime508DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor508(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26983, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime508 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor508(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime508 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime508 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 509 is still refused and held.
func TestProductionRuntime508RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor508(t, fixture)
	fixture.successorVersion["specVersion"] = 509
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("509 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 509 refusal is not held: %v", err)
	}
}
