//go:build linux || darwin

// The live 499 artifact and its version4 API declaration cross the real
// production successor path only under the already signed successor opt-in,
// and end both of steering's failure paths: the release loop's ten consecutive
// attempts and the production loop's hold.
package validator

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urfoundation/sn/v2026/crv4"
)

const productionSuccessorTest499Code = "0x394fd5613fb6a726d1c9814e71db722921d5ecffc91bc815a0e8cfbf28a5789c"
const productionSuccessorTest499Metadata = "0xd1b08ab87bedcdc2e7a17eb582b245db9bc646e9f3f766d8cec9363010e1d23d"

// Finney's state_getRuntimeVersion at block 9679903, the first block whose
// state runs subtensor v499.
const productionSuccessorTest499VersionReply = `{"specName":"node-subtensor","implName":"node-subtensor","authoringVersion":1,"specVersion":499,"implVersion":1,"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"transactionVersion":2,"systemVersion":1,"stateVersion":1}`

func newProductionSuccessor499TestFixture(t *testing.T, optIn bool) *productionSuccessorTestFixture {
	t.Helper()
	fixture := newProductionSuccessorTestFixture(t, optIn)
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime499-metadata.scale.gz.base64", productionSuccessorTest499Metadata)
	fixture.successorWire, fixture.successorCode = wire, productionSuccessorTest499Code
	if err := json.Unmarshal([]byte(productionSuccessorTest499VersionReply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// The submit step of both steering loops: the gate that authenticates the
// native runtime at a block the new runtime produced.
func productionSuccessor499TestSubmit(t *testing.T, fixture *productionSuccessorTestFixture, attempts *int) func() error {
	t.Helper()
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	return func() error {
		*attempts++
		return authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
	}
}

func TestProductionRuntimeSuccessorCrossesRuntime499(t *testing.T) {
	fixture := newProductionSuccessor499TestFixture(t, true)
	native, cfg := fixture.rpc.native, fixture.cfg
	approved := releaseNativeRuntimeIdentity(cfg)
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170)); err != nil {
		t.Fatalf("compatible runtime499 API4 successor halted production: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 499 || uint32(native.Runtime.TransactionVersion) != 2 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatal("signing view did not bind the exact runtime499 successor at transaction version 2")
	}
	if native.ValidateValidatorProducerRuntime(approved) == nil {
		t.Fatal("runtime499 successor satisfied the unchanged approved anchor itself")
	}
	historical := *native
	if err := authenticateHistoricalNativeRuntimeAtContext(t.Context(), &historical, cfg, mainnetRuntimeTestBlock(150)); err != nil || uint32(historical.Runtime.SpecVersion) != 473 {
		t.Fatal("runtime499 admission changed the exact historical opening", err)
	}
	if validateReleaseNativeSigningRuntime(&historical, cfg) == nil {
		t.Fatal("historical predecessor view acquired current signing authority")
	}
	if err := validatePreparedNativeRuntimeContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150), mainnetRuntimeTestBlock(170)); err == nil {
		t.Fatal("runtime499 replayed bytes prepared under its predecessor")
	}
}

// The crash path: the release loop retries an attempt that this gate refuses
// and ends the process on the tenth ("release steering failed 10 consecutive
// attempts"). Admitted, the first attempt completes the epoch.
func TestProductionRuntime499DoesNotSpendTheSteeringFailureBudget(t *testing.T) {
	fixture := newProductionSuccessor499TestFixture(t, true)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26824, nil },
		productionSuccessor499TestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime499 steering made %d attempts: %v", attempts, err)
	}
}

// The production loop holds steering on a refused runtime instead of ending the
// process: it signs no weights and reads as a hard error ("validator steering
// hold: ... node-subtensor/499/2/1, which is not a successor" before this
// review). Admitted, it is neither held nor failed.
func TestProductionRuntime499DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor499TestFixture(t, true)
	attempts, waits := 0, 0
	submit := productionSuccessor499TestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime499 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err := runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime499 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// What the review did not admit is still refused, and the refusal keeps the
// type and text the hold and the operators rely on: the signed opt-in, the next
// spec, another transaction or state version, 499 at the earlier API
// declaration, 497 at version4 and a changed consumed interface.
func TestProductionRuntime499RetainsAuthorityAndInterfaceRefusals(t *testing.T) {
	for _, fault := range []string{"no-opt-in", "next-spec", "transaction-version", "state-version", "api3", "runtime497-api4"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newProductionSuccessor499TestFixture(t, fault != "no-opt-in")
			native, cfg := fixture.rpc.native, fixture.cfg
			if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
				t.Fatal(err)
			}
			if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
				t.Fatal(err)
			}
			want := ""
			switch fault {
			case "next-spec":
				fixture.successorVersion["specVersion"], want = 500, "not a successor"
			case "transaction-version":
				fixture.successorVersion["transactionVersion"], want = 3, "not a successor"
			case "state-version":
				fixture.successorVersion["stateVersion"], fixture.successorVersion["systemVersion"], want = 2, 2, "not a successor"
			case "api3":
				for _, raw := range fixture.successorVersion["apis"].([]any) {
					if pair := raw.([]any); pair[0] == "0x8375104b299b74c5" {
						pair[1] = float64(3)
					}
				}
				want = "SubnetInfoRuntimeApi version3 requires the reviewed"
			case "runtime497-api4":
				fixture.successorVersion["specVersion"], want = 497, "SubnetInfoRuntimeApi version4 requires the reviewed node-subtensor/498/2/1 or node-subtensor/499/2/1 or node-subtensor/500/3/1 or node-subtensor/501/3/1 or node-subtensor/502/3/1 or node-subtensor/503/3/1 or node-subtensor/504/3/1 or node-subtensor/505/3/1 or node-subtensor/506/3/1 or node-subtensor/507/3/1 or node-subtensor/508/3/1 tuple"
			}
			err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
			if err == nil || want != "" && !strings.Contains(err.Error(), want) {
				t.Fatalf("%s was not refused with %q: %v", fault, want, err)
			}
			if held := productionSteeringRuntimeHoldOf(observeReleaseError(err)); held == nil {
				t.Fatalf("%s refusal is not held: %v", fault, err)
			}
			var unreviewed *crv4.UnreviewedRuntimeError
			var refused *crv4.RuntimeSuccessorRefusedError
			if !errors.As(err, &unreviewed) && !errors.As(err, &refused) {
				t.Fatalf("%s refusal lost its type: %v", fault, err)
			}
		})
	}
}
