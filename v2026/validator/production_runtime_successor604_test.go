//go:build linux || darwin

// Runtime604 (upstream tag v604 at c8bd005c) runs on Finney since block
// 9830527, 2026-12-29. A validator that admits 603 but not 604 holds on every
// native snapshot from that block; this admits 604 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// Finney's :code hash and metadata hash since block 9830527; its version reply
// is runtime603's with spec 604.
const productionSuccessorTest604Code = "0xd64f4d424435dc3fe6938f9ffaea60394fc3f2aff4640241715c7f7e143dbcaf"
const productionSuccessorTest604Metadata = "0x9712e9fb77f3f698741ff9375618b8c902249ec74148cd7b08e9944e309a5e29"

func useProductionSuccessor604(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime604-metadata.scale.gz.base64", productionSuccessorTest604Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":604`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	reply = strings.Replace(reply, `["0x43580abff6baab45",5]`, `["0x43580abff6baab45",6]`, 1)
	if !strings.Contains(reply, `"specVersion":604`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) || !strings.Contains(reply, `["0x43580abff6baab45",6]`) {
		t.Fatal("the 506 version reply no longer has the shape the 604 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest604Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator that crossed 506 to 509 and 600 to 603 meets
// 604 and binds its signing view at 604 and transaction version 3 without a
// restart. Before this review it refused 604 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime603ToRuntime604(t *testing.T) {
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
		{func() { useProductionSuccessor507(t, fixture) }, 173, 507},
		{func() { useProductionSuccessor508(t, fixture) }, 174, 508},
		{func() { useProductionSuccessor509(t, fixture) }, 175, 509},
		{func() { useProductionSuccessor600(t, fixture) }, 176, 600},
		{func() { useProductionSuccessor601(t, fixture) }, 177, 601},
		{func() { useProductionSuccessor602(t, fixture) }, 178, 602},
		{func() { useProductionSuccessor603(t, fixture) }, 179, 603},
	} {
		step.use()
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil || uint32(native.Runtime.SpecVersion) != step.spec {
			t.Fatalf("runtime%d is not admitted before the 604 switch: %v", step.spec, err)
		}
	}
	useProductionSuccessor604(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(180)); err != nil {
		t.Fatalf("the running validator holds on the 604 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 604 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 604 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 604 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime604DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor604(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27085, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime604 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor604(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime604 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime604 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 605 is still refused and held.
func TestProductionRuntime604RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor604(t, fixture)
	fixture.successorVersion["specVersion"] = 605
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("605 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 605 refusal is not held: %v", err)
	}
}
