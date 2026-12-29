//go:build linux || darwin

// The reviewed 500 artifact and its version4 API declaration cross the real
// production successor path only under the already signed successor opt-in,
// and end both of steering's failure paths: the release loop's ten consecutive
// attempts and the production loop's hold. The running validator crosses from
// 499 to 500 without a restart.
package validator

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urfoundation/sn/v2026/crv4"
)

const productionSuccessorTest500Code = "0x31d3fbe96013edee4ab51753224548f171fc7e2f9ceca873f7d3d43000f27288"
const productionSuccessorTest500Metadata = "0xf6da4ad0270036af9f33d3367ca2ff155bc59d0a593f49e504b7a567e7d11b16"

// The Core_version of subtensor v500's released srtool Wasm, in the order
// Finney's state_getRuntimeVersion writes it (v499's gives that reply exactly).
const productionSuccessorTest500VersionReply = `{"specName":"node-subtensor","implName":"node-subtensor","authoringVersion":1,"specVersion":500,"implVersion":1,"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"transactionVersion":3,"systemVersion":1,"stateVersion":1}`

// Serves the 500 artifact from the fixture's upgrade block on.
func useProductionSuccessor500(t *testing.T, fixture *productionSuccessorTestFixture) {
	t.Helper()
	_, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime500-metadata.scale.gz.base64", productionSuccessorTest500Metadata)
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest500Code, nil
	if err := json.Unmarshal([]byte(productionSuccessorTest500VersionReply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

func newProductionSuccessor500TestFixture(t *testing.T, optIn bool) *productionSuccessorTestFixture {
	t.Helper()
	fixture := newProductionSuccessorTestFixture(t, optIn)
	useProductionSuccessor500(t, fixture)
	return fixture
}

// The submit step of both steering loops: the gate that authenticates the
// native runtime at a block the new runtime produced.
func productionSuccessor500TestSubmit(t *testing.T, fixture *productionSuccessorTestFixture, attempts *int) func() error {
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

func TestProductionRuntimeSuccessorCrossesRuntime500(t *testing.T) {
	fixture := newProductionSuccessor500TestFixture(t, true)
	native, cfg := fixture.rpc.native, fixture.cfg
	approved := releaseNativeRuntimeIdentity(cfg)
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170)); err != nil {
		t.Fatalf("compatible runtime500 API4 successor halted production: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 500 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatal("signing view did not bind the exact runtime500 successor at transaction version 3")
	}
	if native.ValidateValidatorProducerRuntime(approved) == nil {
		t.Fatal("runtime500 successor satisfied the unchanged approved anchor itself")
	}
	historical := *native
	if err := authenticateHistoricalNativeRuntimeAtContext(t.Context(), &historical, cfg, mainnetRuntimeTestBlock(150)); err != nil || uint32(historical.Runtime.SpecVersion) != 473 {
		t.Fatal("runtime500 admission changed the exact historical opening", err)
	}
	if validateReleaseNativeSigningRuntime(&historical, cfg) == nil {
		t.Fatal("historical predecessor view acquired current signing authority")
	}
	if err := validatePreparedNativeRuntimeContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150), mainnetRuntimeTestBlock(170)); err == nil {
		t.Fatal("runtime500 replayed bytes prepared under its predecessor")
	}
}

// The switch as it happens on snow: one running process admits 499, the chain
// enacts 500, and the next authentication admits 500 at transaction version 3
// under the same signed opt-in, without a restart; 499 stays admitted until then.
func TestProductionRuntimeSuccessorCrossesRuntime499ThenRuntime500(t *testing.T) {
	fixture := newProductionSuccessor499TestFixture(t, true)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170)); err != nil {
		t.Fatalf("runtime499 is no longer admitted before the switch: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 499 || uint32(native.Runtime.TransactionVersion) != 2 {
		t.Fatalf("before the switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
	useProductionSuccessor500(t, fixture)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(175)); err != nil {
		t.Fatalf("the running validator holds on the 500 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 500 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// The crash path: the release loop retries an attempt that this gate refuses
// and ends the process on the tenth ("release steering failed 10 consecutive
// attempts"). Admitted, the first attempt completes the epoch.
func TestProductionRuntime500DoesNotSpendTheSteeringFailureBudget(t *testing.T) {
	fixture := newProductionSuccessor500TestFixture(t, true)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26852, nil },
		productionSuccessor500TestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime500 steering made %d attempts: %v", attempts, err)
	}
}

// The production loop holds steering on a refused runtime instead of ending the
// process: it signs no weights and reads as a hard error ("validator steering
// hold: ... node-subtensor/500/3/1, which is not a successor" before this
// review). Admitted, it is neither held nor failed.
func TestProductionRuntime500DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor500TestFixture(t, true)
	attempts, waits := 0, 0
	submit := productionSuccessor500TestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime500 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err := runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime500 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// What the review did not admit is still refused, and the refusal keeps the
// type and text the hold and the operators rely on: the signed opt-in, the next
// spec, transaction version 2 or 4, another state version, 500 at the earlier
// API declaration, 497 at version4 and a changed consumed interface.
func TestProductionRuntime500RetainsAuthorityAndInterfaceRefusals(t *testing.T) {
	for _, fault := range []string{"no-opt-in", "next-spec", "transaction-version-2", "transaction-version-4", "state-version", "api3", "runtime497-api4"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newProductionSuccessor500TestFixture(t, fault != "no-opt-in")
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
				fixture.successorVersion["specVersion"], want = 510, "not a successor"
			case "transaction-version-2":
				fixture.successorVersion["transactionVersion"], want = 2, "not a successor"
			case "transaction-version-4":
				fixture.successorVersion["transactionVersion"], want = 4, "not a successor"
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
				fixture.successorVersion["specVersion"], fixture.successorVersion["transactionVersion"] = 497, 2
				want = "SubnetInfoRuntimeApi version4 requires the reviewed node-subtensor/498/2/1 or node-subtensor/499/2/1 or node-subtensor/500/3/1 or node-subtensor/501/3/1 or node-subtensor/502/3/1 or node-subtensor/503/3/1 or node-subtensor/504/3/1 or node-subtensor/505/3/1 or node-subtensor/506/3/1 or node-subtensor/507/3/1 or node-subtensor/508/3/1 tuple"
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
