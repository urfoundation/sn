//go:build linux || darwin

// Runtime605 (subtensor PR 3605) is pre-admitted before Finney enacts it. A
// validator that admits 604 but not 605 would hold on every native snapshot from
// that block; this admits 605 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// The :code hash and metadata hash of upstream's development network, not of
// Finney; its version reply is runtime604's with spec 605.
const productionSuccessorTest605Code = "0x6a61bbb152e028330d114dffa23eb0962d535b91210f695526ba8dd5ff667de0"
const productionSuccessorTest605Metadata = "0x8a349169be817b6ccb06248b4a7affaa541a8c5e4188c51997aca031eb336baf"

func useProductionSuccessor605(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime605-metadata.scale.gz.base64", productionSuccessorTest605Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":605`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	reply = strings.Replace(reply, `["0x43580abff6baab45",5]`, `["0x43580abff6baab45",6]`, 1)
	if !strings.Contains(reply, `"specVersion":605`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) || !strings.Contains(reply, `["0x43580abff6baab45",6]`) {
		t.Fatal("the 506 version reply no longer has the shape the 605 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest605Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator that crossed 506 to 509 and 600 to 604 meets
// 605 and binds its signing view at 605 and transaction version 3 without a
// restart. Without this entry it refuses 605 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime604ToRuntime605(t *testing.T) {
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
		{func() { useProductionSuccessor507(t, fixture) }, 172, 507},
		{func() { useProductionSuccessor508(t, fixture) }, 173, 508},
		{func() { useProductionSuccessor509(t, fixture) }, 174, 509},
		{func() { useProductionSuccessor600(t, fixture) }, 175, 600},
		{func() { useProductionSuccessor601(t, fixture) }, 176, 601},
		{func() { useProductionSuccessor602(t, fixture) }, 177, 602},
		{func() { useProductionSuccessor603(t, fixture) }, 178, 603},
		{func() { useProductionSuccessor604(t, fixture) }, 179, 604},
	} {
		step.use()
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil || uint32(native.Runtime.SpecVersion) != step.spec {
			t.Fatalf("runtime%d is not admitted before the 605 switch: %v", step.spec, err)
		}
	}
	useProductionSuccessor605(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(180)); err != nil {
		t.Fatalf("the running validator holds on the 605 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 605 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 605 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 605 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime605DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor605(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27085, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime605 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor605(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime605 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime605 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 609 is still refused and held.
func TestProductionRuntime605RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor605(t, fixture)
	fixture.successorVersion["specVersion"] = 609
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("609 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 609 refusal is not held: %v", err)
	}
}
