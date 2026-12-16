//go:build linux || darwin

// Runtime507 (subtensor tag v507: v506 with the spec version raised and a
// set_children change, its metadata v506's apart from the spec version),
// enacted on Finney from block 9730747 on 2026-12-15, during the restart of a
// validator that had just admitted 506. A validator that admits 506 but not
// 507 held again; this admits 507 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// Finney's :code hash and state_getMetadata hash at block 9730747, the first
// block of runtime507; its version reply is runtime506's with spec 507.
const productionSuccessorTest507Code = "0x86a0dc0fc83da66ed325cbce1e79577504cba3aa36d7793c83c2bd70ae69506a"
const productionSuccessorTest507Metadata = "0x469b900de52f96b02e2fc5dadd916b47ecc5a81f0899b53174bc44d78d25c9c2"

func useProductionSuccessor507(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime507-metadata.scale.gz.base64", productionSuccessorTest507Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":507`, 1)
	if reply == productionSuccessorTest506VersionReply {
		t.Fatal("the 506 version reply no longer names spec 506")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest507Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// The 2026-12-15 failure again: a running validator on 502 meets 506 and then
// the enacted 507, and binds its signing view at 507 and transaction version 3
// without a restart. Before this review it refused 507 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime506ToTheEnactedRuntime507(t *testing.T) {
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
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(178)); err != nil {
		t.Fatalf("the running validator holds on the 507 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 507 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 507 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 507 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime507DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor507(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26965, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime507 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor507(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime507 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime507 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 508 is still refused and held.
func TestProductionRuntime507RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor507(t, fixture)
	fixture.successorVersion["specVersion"] = 508
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("508 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 508 refusal is not held: %v", err)
	}
}
