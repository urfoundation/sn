//go:build linux || darwin

// Runtime608 (subtensor PR 3612) is live on Finney since block 9844527. A
// validator that admits 607 but not 608 holds on every native snapshot from that
// block on; this admits 608 the same way.
package validator

import (
	"encoding/json"
	"strings"
	"testing"
)

// The :code hash and metadata hash of Finney at block 9844527; the version reply
// is runtime607's with spec 608.
const productionSuccessorTest608Code = "0x7e4ef57ed4b256a5af6f2552eb9099f61a39e279bae412e00a91b04c59128f3f"
const productionSuccessorTest608Metadata = "0x867b7291719398975ac7942911a3b041b8bb4e1efb1da56d450a1d303ffe18d9"

func useProductionSuccessor608(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime608-metadata.scale.gz.base64", productionSuccessorTest608Metadata)
	reply := strings.Replace(productionSuccessorTest506VersionReply, `"specVersion":506`, `"specVersion":608`, 1)
	reply = strings.Replace(reply, `["0xc0de4984d112f3b4",1],`, `["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],`, 1)
	reply = strings.Replace(reply, `["0x8375104b299b74c5",4]`, `["0x8375104b299b74c5",5]`, 1)
	reply = strings.Replace(reply, `["0x43580abff6baab45",5]`, `["0x43580abff6baab45",6]`, 1)
	if !strings.Contains(reply, `"specVersion":608`) || !strings.Contains(reply, `["0x35cd623a4e02bb0d",1]`) || !strings.Contains(reply, `["0x8375104b299b74c5",5]`) || !strings.Contains(reply, `["0x43580abff6baab45",6]`) {
		t.Fatal("the 506 version reply no longer has the shape the 608 reply is built from")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest608Code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator on 607 meets 608, or on 604 meets it at once, and binds its
// signing view at each and transaction version 3 without a restart.
func TestProductionRuntimeSuccessorCrossesRuntime607ToRuntime608(t *testing.T) {
	for _, through := range [][]uint32{{604, 607, 608}, {604, 608}} {
		fixture := newProductionSuccessor50xTestFixture(t, true, 502)
		native, cfg := fixture.rpc.native, fixture.cfg
		if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
			t.Fatal(err)
		}
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
			t.Fatal(err)
		}
		use := map[uint32]func(*testing.T, *productionSuccessorTestFixture){604: useProductionSuccessor604, 607: useProductionSuccessor607, 608: useProductionSuccessor608}
		for step, spec := range through {
			use[spec](t, fixture)
			if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(171+uint64(step))); err != nil {
				t.Fatalf("the running validator holds on the %d upgrade of %v: %v", spec, through, err)
			}
			if uint32(native.Runtime.SpecVersion) != spec || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
				t.Fatalf("after the %d switch of %v the signing view binds %d/%d", spec, through, native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
			}
		}
	}
}

// Admitted, 608 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime608DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor608(t, fixture)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 27085, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime608 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor50xTestFixture(t, true, 502)
	useProductionSuccessor608(t, fixture)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime608 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime608 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// The unreviewed 609 is still refused and held.
func TestProductionRuntime608RetainsTheUnreviewedNeighbourRefusal(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	useProductionSuccessor608(t, fixture)
	fixture.successorVersion["specVersion"] = 609
	err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	if err == nil || !strings.Contains(err.Error(), "not a successor") {
		t.Fatalf("609 was not refused: %v", err)
	}
	if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
		t.Fatalf("the 609 refusal is not held: %v", err)
	}
}
