//go:build linux || darwin

// Runtime603 (upstream tag v603 at 8f13c444) runs on Finney since block
// 9816432, 2026-12-27. A validator that admits 602 but not 603 holds on every
// native snapshot from that block; this admits 603 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// Finney's :code hash and metadata hash from block 9816432; its version reply
// is runtime602's with spec 603.
const productionSuccessorTest603Code = "0x7cedc4921cd7e2e6c88de0fb8a9d0ea43236f0a6b6cb8d5969c8724e273d698d"
const productionSuccessorTest603Metadata = "0xa1c6b29cc703ecf085d310333354883d37d3b513ca665fa08abf6d085243fec3"

func useProductionSuccessor603(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime603-metadata.scale.gz.base64", productionSuccessorTest603Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":603`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	reply = strings.Replace(reply, `["0x43580abff6baab45",5]`, `["0x43580abff6baab45",6]`, 1)
	if !strings.Contains(reply, `"specVersion":603`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) || !strings.Contains(reply, `["0x43580abff6baab45",6]`) {
		t.Fatal("the 506 version reply no longer has the shape the 603 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest603Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator that crossed 506, 507, 508, 509, 600, 601 and 602 meets
// 603 and binds its signing view at 603 and transaction version 3 without a
// restart. Before this review it refused 603 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime602ToRuntime603(t *testing.T) {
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
		{func() { useProductionSuccessor508(t, fixture) }, 175, 508},
		{func() { useProductionSuccessor509(t, fixture) }, 176, 509},
		{func() { useProductionSuccessor600(t, fixture) }, 177, 600},
		{func() { useProductionSuccessor601(t, fixture) }, 178, 601},
		{func() { useProductionSuccessor602(t, fixture) }, 179, 602},
	} {
		step.use()
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil || uint32(native.Runtime.SpecVersion) != step.spec {
			t.Fatalf("runtime%d is not admitted before the 603 switch: %v", step.spec, err)
		}
	}
	useProductionSuccessor603(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(180)); err != nil {
		t.Fatalf("the running validator holds on the 603 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 603 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 603 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 603 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime603DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor603(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27085, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime603 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor603(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime603 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime603 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 608 is still refused and held.
func TestProductionRuntime603RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor603(t, fixture)
	fixture.successorVersion["specVersion"] = 608
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("608 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 608 refusal is not held: %v", err)
	}
}
