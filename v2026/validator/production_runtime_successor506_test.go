//go:build linux || darwin

// Runtime506 (subtensor tag v506), enacted on Finney from block 9729425 on
// 2026-12-15, is admitted from its review. Before it, a running validator on
// 502 refused 506 as not a successor and held steering. The admitted tuple
// only opens the successor check of the enacted block's own metadata: a 506
// whose consumed storage, call or pallet differs is still refused and held.
package validator

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"

	"github.com/urfoundation/sn/v2026/crv4"
)

// Finney's :code hash, state_getMetadata hash and state_getRuntimeVersion reply
// at block 9729425, the first block of runtime506.
const productionSuccessorTest506Code = "0xbe2a94cfee6188af05c86378158c7d417d053f403dd137fca2f73f01404dafcb"
const productionSuccessorTest506Metadata = "0xa9a1a67f7bc5d7a90f0999a6c06a268046251894a6e3e362c10fa746992b2a93"
const productionSuccessorTest506VersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":506,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

// Serves the enacted runtime506 from the fixture's upgrade block on; change,
// when set, alters its decoded metadata first.
func useProductionSuccessor506(t *testing.T, fixture *productionSuccessorTestFixture, change func(*types.Metadata)) {
	t.Helper()
	metadata, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime506-metadata.scale.gz.base64", productionSuccessorTest506Metadata)
	if change != nil {
		change(metadata)
		var err error
		if wire, err = codec.EncodeToHex(metadata); err != nil {
			t.Fatal(err)
		}
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest506Code, nil
	if err := json.Unmarshal([]byte(productionSuccessorTest506VersionReply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

func newProductionSuccessor506TestFixture(t *testing.T, optIn bool) *productionSuccessorTestFixture {
	t.Helper()
	fixture := newProductionSuccessor50xTestFixture(t, optIn, 502)
	useProductionSuccessor506(t, fixture, nil)
	return fixture
}

// The 2026-12-15 failure: a running validator on 502 meets the enacted 506 at
// the next block and binds its signing view at 506 and transaction version 3
// without a restart. Before the review it refused 506 as not a successor.
func TestProductionRuntimeSuccessorCrossesRuntime502ToTheEnactedRuntime506(t *testing.T) {
	fixture := newProductionSuccessor50xTestFixture(t, true, 502)
	native, cfg := fixture.rpc.native, fixture.cfg
	if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
		t.Fatal(err)
	}
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170)); err != nil || uint32(native.Runtime.SpecVersion) != 502 {
		t.Fatalf("runtime502 is not admitted before the switch: %v", err)
	}
	useProductionSuccessor506(t, fixture, nil)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(175)); err != nil {
		t.Fatalf("the running validator holds on the 506 upgrade: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 506 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 506 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// Admitted, 506 neither spends the release loop's failure budget nor holds
// the production loop.
func TestProductionRuntime506DoesNotHoldSteering(t *testing.T) {
	fixture := newProductionSuccessor506TestFixture(t, true)
	attempts, waits := 0, 0
	err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26961, nil },
		productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
	if err != nil || attempts != 1 {
		t.Fatalf("runtime506 steering made %d attempts: %v", attempts, err)
	}
	fixture = newProductionSuccessor506TestFixture(t, true)
	attempts, waits = 0, 0
	submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
	if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
		t.Fatalf("runtime506 holds steering: %v", err)
	}
	progress := nativeGapHoldTestProgress()
	err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
	if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
		t.Fatalf("runtime506 production steering: %d attempts, %d waits, %+v: %v", attempts, waits, progress.value.Steering, err)
	}
}

// What the review did not admit is still refused and held: the signed opt-in,
// the unreviewed 508, transaction version 2 or 4, another state version, and
// 506 at the earlier API declaration.
func TestProductionRuntime506RetainsAuthorityAndInterfaceRefusals(t *testing.T) {
	for _, fault := range []string{"no-opt-in", "unreviewed-spec", "transaction-version-2", "transaction-version-4", "state-version", "api3"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newProductionSuccessor506TestFixture(t, fault != "no-opt-in")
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
				fixture.successorVersion["specVersion"], want = 508, "not a successor"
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
			if uint32(native.Runtime.SpecVersion) == 506 {
				t.Fatal("the refused 506 bound the signing view")
			}
		})
	}
}

// A 506 whose consumed metadata differs from the reviewed interfaces is refused
// at the enacted block and held: steering signs nothing and the process keeps
// running, exactly as on an unreviewed tuple.
func TestProductionRuntime506WithAChangedConsumedItemStillHolds(t *testing.T) {
	for _, fault := range []string{"producer-storage", "commitments-storage", "commit-call", "pallet-index"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newProductionSuccessor50xTestFixture(t, true, 502)
			native, cfg := fixture.rpc.native, fixture.cfg
			if err := enableReleaseRuntimeSuccession(native, cfg); err != nil {
				t.Fatal(err)
			}
			if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(150)); err != nil {
				t.Fatal(err)
			}
			changed := false
			useProductionSuccessor506(t, fixture, func(metadata *types.Metadata) {
				for index := range metadata.AsMetadataV14.Pallets {
					pallet := &metadata.AsMetadataV14.Pallets[index]
					switch fault {
					case "producer-storage":
						for itemIndex := range pallet.Storage.Items {
							if item := &pallet.Storage.Items[itemIndex]; pallet.Name == crv4.PalletName && string(item.Name) == "SubnetEpochIndex" {
								item.Type.AsMap.Hashers = []types.StorageHasherV10{{IsTwox64Concat: true}}
								changed = true
							}
						}
					case "commitments-storage":
						for itemIndex := range pallet.Storage.Items {
							if item := &pallet.Storage.Items[itemIndex]; string(pallet.Name) == "Commitments" && string(item.Name) == "CommitmentOf" {
								item.Name = "CommitmentOfRenamed"
								changed = true
							}
						}
					case "commit-call":
						if pallet.Name == crv4.PalletName && pallet.HasCalls {
							calls := metadata.AsMetadataV14.EfficientLookup[pallet.Calls.Type.Int64()]
							for variantIndex := range calls.Def.Variant.Variants {
								if variant := &calls.Def.Variant.Variants[variantIndex]; string(variant.Name) == crv4.CallCommitTimelocked {
									variant.Index++
									changed = true
								}
							}
						}
					case "pallet-index":
						if string(pallet.Name) == "Commitments" {
							pallet.Index++
							changed = true
						}
					}
				}
			})
			if !changed {
				t.Fatalf("fault %s changed nothing", fault)
			}
			err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(170))
			if err == nil || !strings.Contains(err.Error(), "is not an admitted successor") {
				t.Fatalf("a 506 with a changed %s was not refused: %v", fault, err)
			}
			var refused *crv4.RuntimeSuccessorRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("%s refusal lost its type: %v", fault, err)
			}
			if held := productionSteeringRuntimeHoldOf(observeReleaseError(fmt.Errorf("prepare: %w", err))); held == nil {
				t.Fatalf("%s refusal is not held: %v", fault, err)
			}
			if uint32(native.Runtime.SpecVersion) == 506 {
				t.Fatal("the refused 506 bound the signing view")
			}
		})
	}
}
