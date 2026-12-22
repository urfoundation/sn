//go:build linux || darwin

// Runtime602 (upstream tag v602 at 2b776f21), proposed for Finney on
// 2026-12-22. A validator that admits 601 but not 602 holds on every native
// snapshot after its enactment; this admits 602 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// The release Wasm's :code hash and metadata hash; its version reply is
// runtime601's with spec 602 and BetaBasketRuntimeApi version6.
const productionSuccessorTest602Code = "0x2100c33536a3970b725ffea30b93234c13348884b5276fba01dd61fb1942ec67"
const productionSuccessorTest602Metadata = "0x91e643d761e7fc334835c86a11870cd6c70d499fec1831678d548e5214526965"

func useProductionSuccessor602(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime602-metadata.scale.gz.base64", productionSuccessorTest602Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":602`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	reply = strings.Replace(reply, `["0x43580abff6baab45",5]`, `["0x43580abff6baab45",6]`, 1)
	if !strings.Contains(reply, `"specVersion":602`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) || !strings.Contains(reply, `["0x43580abff6baab45",6]`) {
		t.Fatal("the 506 version reply no longer has the shape the 602 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest602Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator that crossed 506, 507, 508, 509, 600 and 601 meets 602 and
// binds its signing view at 602 and transaction version 3 without a restart.
// Before this review it refused 602 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime601ToRuntime602(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		use   func()
		block uint64
		spec  uint32
	}{
		{func() { useProductionSuccessor506(t, fixture, nil) }, 171, 506},
		{func() { useProductionSuccessor507(t, fixture) }, 174, 507},
		{func() { useProductionSuccessor508(t, fixture) }, 176, 508},
		{func() { useProductionSuccessor509(t, fixture) }, 178, 509},
		{func() { useProductionSuccessor600(t, fixture) }, 179, 600},
		{func() { useProductionSuccessor601(t, fixture) }, 180, 601},
	} {
		step.use()
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil || uint32(native.Runtime.SpecVersion) != step.spec {
			t.Fatalf("runtime%d is not admitted before the 602 switch: %v", step.spec, err)
		}
	}
	useProductionSuccessor602(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(181)); err != nil {
		t.Fatalf("the running validator holds on the 602 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 602 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 602 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 602 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime602DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor602(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27085, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime602 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor602(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime602 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime602 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 603 is still refused and held.
func TestProductionRuntime602RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor602(t, fixture)
	fixture.successorVersion["specVersion"] = 603
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("603 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 603 refusal is not held: %v", err)
	}
}
