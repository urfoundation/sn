//go:build linux || darwin

// Finney skipped 500: it enacted 501 at block 9693957 and 502 at block 9695241
// (2026-12-10). The reviewed 501 and 502 artifacts and their version4 API
// declarations cross the real production successor path only under the
// already signed successor opt-in, and end both of steering's failure paths:
// the release loop's ten consecutive attempts and the production loop's hold
// ("validator steering hold: ... node-subtensor/501/3/1, which is not a
// successor", then 502/3/1, before this review). A running validator crosses
// from 499 to 501 and from 501 to 502 without a restart.
package validator

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/urfoundation/sn/v2026/crv4"
)

const productionSuccessorTest501Code = "0x5d6b4485af2db94738d748cbd66a01667e79cc4eb8ea62925b3dddac5c836902"
const productionSuccessorTest501Metadata = "0x8321ebac97880dd8c0dea6857b109ed1d63b79476e1858c3f6f781842f94e394"
const productionSuccessorTest502Code = "0x75c89480832a120dff0163a2abca837efd5b6ed6ea9da3e23ddb8efefff949d3"
const productionSuccessorTest502Metadata = "0x350d1a364cf005b648672589ec38b2e458d5131352a6012823a2cbe812b87b8c"

// Finney's state_getRuntimeVersion replies at blocks 9693957 and 9695241, in
// the order the 499 and 500 fixtures write them.
func productionSuccessorTest50xVersionReply(spec int) string {
	return fmt.Sprintf(`{"specName":"node-subtensor","implName":"node-subtensor","authoringVersion":1,"specVersion":%d,"implVersion":1,"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"transactionVersion":3,"systemVersion":1,"stateVersion":1}`, spec)
}

// Serves the 501 or 502 artifact from the fixture's upgrade block on.
func useProductionSuccessor50x(t *testing.T, fixture *productionSuccessorTestFixture, spec int) {
	t.Helper()
	path, metadata, code := "../crv4/testdata/runtime501-metadata.scale.gz.base64", productionSuccessorTest501Metadata, productionSuccessorTest501Code
	if spec == 502 {
		path, metadata, code = "../crv4/testdata/runtime502-metadata.scale.gz.base64", productionSuccessorTest502Metadata, productionSuccessorTest502Code
	}
	_, wire := provisionalValidatorMetadataTest(t, path, metadata)
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, code, nil
	if err := json.Unmarshal([]byte(productionSuccessorTest50xVersionReply(spec)), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

func newProductionSuccessor50xTestFixture(t *testing.T, optIn bool, spec int) *productionSuccessorTestFixture {
	t.Helper()
	fixture := newProductionSuccessorTestFixture(t, optIn)
	useProductionSuccessor50x(t, fixture, spec)
	return fixture
}

// The submit step of both steering loops: the gate that authenticates the
// native runtime at a block the new runtime produced.
func productionSuccessor50xTestSubmit(t *testing.T, fixture *productionSuccessorTestFixture, attempts *int) func() error {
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

func TestProductionRuntimeSuccessorCrossesRuntime501AndRuntime502(t *testing.T) {
	for _, spec := range []int{501, 502} {
		fixture := newProductionSuccessor50xTestFixture(t, true, spec)
		native, cfg := fixture.rpc.native, fixture.cfg
		approved := releaseNativeRuntimeIdentity(cfg)
		if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
			t.Fatal(err)
		}
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
			t.Fatal(err)
		}
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170)); err != nil {
			t.Fatalf("compatible runtime%d API4 successor halted production: %v", spec, err)
		}
		if int(native.Runtime.SpecVersion) != spec || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
			t.Fatalf("signing view did not bind the exact runtime%d successor at transaction version 3", spec)
		}
		if native.ValidateValidatorProducerRuntime(approved) == nil {
			t.Fatalf("runtime%d successor satisfied the unchanged approved anchor itself", spec)
		}
		historical := *native
		if err := authenticateHistoricalNativeRuntimeAtContext(t.Context(), &historical, cfg, mainnetRuntimeTestBlock(150)); err != nil || uint32(historical.Runtime.SpecVersion) != 473 {
			t.Fatalf("runtime%d admission changed the exact historical opening: %v", spec, err)
		}
		if validateReleaseNativeSigningRuntime(&historical, cfg) == nil {
			t.Fatal("historical predecessor view acquired current signing authority")
		}
		if err := validatePreparedNativeRuntimeContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150), mainnetRuntimeTestBlock(170)); err == nil {
			t.Fatalf("runtime%d replayed bytes prepared under its predecessor", spec)
		}
	}
}

// The switch as it happened on Finney: one running process admits 499, the
// chain enacts 501 (skipping 500) and then 502, and each next authentication
// admits the new runtime at transaction version 3 under the same signed
// opt-in, without a restart.
func TestProductionRuntimeSuccessorCrossesRuntime499ThenRuntime501ThenRuntime502(t *testing.T) {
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
	for _, step := range []struct {
		block uint64
		spec  int
	}{{175, 501}, {178, 502}} {
		useProductionSuccessor50x(t, fixture, step.spec)
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil {
			t.Fatalf("the running validator holds on the %d upgrade: %v", step.spec, err)
		}
		if int(native.Runtime.SpecVersion) != step.spec || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
			t.Fatalf("after the %d switch the signing view binds %d/%d", step.spec, native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
		}
	}
}

// The crash path: the release loop retries an attempt that this gate refuses
// and ends the process on the tenth ("release steering failed 10 consecutive
// attempts"). Admitted, the first attempt completes the epoch.
func TestProductionRuntime502DoesNotSpendTheSteeringFailureBudget(t *testing.T) {
	for _, spec := range []int{501, 502} {
		fixture := newProductionSuccessor50xTestFixture(t, true, spec)
		attempts, waits := 0, 0
		err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26867, nil },
			productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
		if err != nil || attempts != 1 {
			t.Fatalf("runtime%d steering made %d attempts: %v", spec, attempts, err)
		}
	}
}

// The production loop holds steering on a refused runtime instead of ending the
// process: it signs no weights and reads as a hard error. Admitted, 501 and 502
// are neither held nor failed.
func TestProductionRuntime502DoesNotHoldSteering(t *testing.T) {
	for _, spec := range []int{501, 502} {
		fixture := newProductionSuccessor50xTestFixture(t, true, spec)
		attempts, waits := 0, 0
		submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
		if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
			t.Fatalf("runtime%d holds steering: %v", spec, err)
		}
		progress := nativeGapHoldTestProgress()
		err := runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
		if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
			t.Fatalf("runtime%d production steering: %d attempts, %d waits, %+v: %v", spec, attempts, waits, progress.value.Steering, err)
		}
	}
}

// What the review did not admit is still refused, and the refusal keeps the
// type and text the hold and the operators rely on: the signed opt-in, the
// unreviewed 510, transaction version 2 or 4, another state version, 501 or
// 502 at the earlier API declaration, and 497 at version4.
func TestProductionRuntime502RetainsAuthorityAndInterfaceRefusals(t *testing.T) {
	for _, spec := range []int{501, 502} {
		for _, fault := range []string{"no-opt-in", "unreviewed-spec", "transaction-version-2", "transaction-version-4", "state-version", "api3", "runtime497-api4"} {
			t.Run(fmt.Sprintf("%d/%s", spec, fault), func(t *testing.T) {
				fixture := newProductionSuccessor50xTestFixture(t, fault != "no-opt-in", spec)
				native, cfg := fixture.rpc.native, fixture.cfg
				if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
					t.Fatal(err)
				}
				if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
					t.Fatal(err)
				}
				want := ""
				switch fault {
				case "unreviewed-spec":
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
}
