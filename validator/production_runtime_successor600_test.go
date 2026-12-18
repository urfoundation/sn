//go:build linux || darwin

// Runtime600 (upstream tag v600 at e51a5410), proposed on Finney at block
// 9751532 on 2026-12-18 and reviewed before its enactment. A validator that
// admits 509 but not 600 would hold on every native snapshot after it; this
// admits 600 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// The BLAKE2b-256 of the v600 release's srtool Wasm and of its metadata; its
// version reply is runtime509's with spec 600.
const productionSuccessorTest600Code = "0x334855c0480954ea8f29ec080bf073fc6df55448b8a37c581de2983472f18a27"
const productionSuccessorTest600Metadata = "0xa87deddd1793cc9cb8b3504b8ad3f666fb0087e4a72ef2cfc6cd04efc7f4c007"

func useProductionSuccessor600(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime600-metadata.scale.gz.base64", productionSuccessorTest600Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":600`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	if !strings.Contains(reply, `"specVersion":600`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("the 506 version reply no longer has the shape the 600 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest600Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator that crossed 506, 507, 508 and 509 meets 600 and binds
// its signing view at 600 and transaction version 3 without a restart.
// Before this review it would refuse 600 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime509ToRuntime600(t *testing.T) {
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
	} {
		step.use()
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil || uint32(native.Runtime.SpecVersion) != step.spec {
			t.Fatalf("runtime%d is not admitted before the 600 switch: %v", step.spec, err)
		}
	}
	useProductionSuccessor600(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(179)); err != nil {
		t.Fatalf("the running validator holds on the 600 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 600 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 600 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 600 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime600DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor600(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27023, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime600 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor600(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime600 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime600 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 601 is still refused and held.
func TestProductionRuntime600RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor600(t, fixture)
	fixture.successorVersion["specVersion"] = 601
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("601 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 601 refusal is not held: %v", err)
	}
}
