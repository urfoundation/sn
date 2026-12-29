//go:build linux || darwin

// Runtime504 (subtensor PR 3434, head f951bb0b; upstream skips 503) is
// pre-admitted from its CI try-runtime build. The admitted tuple only opens the
// successor check of the enacted block's own metadata: a 504 whose consumed
// storage, call or pallet differs is still refused and held, as 501 and 502
// were before their review.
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

const productionSuccessorTest504Code = "0xd8795ac545161cc26575346b786b2011010354158a15e0deb5a5345c9be443d1"
const productionSuccessorTest504Metadata = "0xc1f3e3ad750718de802b53fabad2593b0505852b7d1f3da8930c6855e36ad351"

// The CI try-runtime build's Core_version (29 APIs: runtime502's 28 and the
// unconsumed LendingRuntimeApi).
const productionSuccessorTest504VersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0xe0837fce09f4829a",1],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",1],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":504,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

// Serves the CI build of 504 from the fixture's upgrade block on; change, when
// set, alters its decoded metadata first.
func useProductionSuccessor504(t *testing.T, fixture *productionSuccessorTestFixture, change func(*types.Metadata)) {
	t.Helper()
	metadata, wire := provisionalValidatorMetadataTest(t, "../crv4/testdata/runtime504-metadata.scale.gz.base64", productionSuccessorTest504Metadata)
	if change != nil {
		change(metadata)
		var err error
		if wire, err = codec.EncodeToHex(metadata); err != nil {
			t.Fatal(err)
		}
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, productionSuccessorTest504Code, nil
	if err := json.Unmarshal([]byte(productionSuccessorTest504VersionReply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

// A running validator on 502 crosses to the pre-admitted 504 at transaction
// version 3 without a restart.
func TestProductionRuntimeSuccessorCrossesRuntime502ThenRuntime504(t *testing.T) {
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
	useProductionSuccessor504(t, fixture, nil)
	if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(178)); err != nil {
		t.Fatalf("the running validator holds on the pre-admitted 504: %v", err)
	}
	if uint32(native.Runtime.SpecVersion) != 504 || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
		t.Fatalf("after the 504 switch the signing view binds %d/%d", native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
	}
}

// A 504 whose consumed metadata differs from the reviewed interfaces is refused
// at the enacted block and held: steering signs nothing and the process keeps
// running, exactly as on an unreviewed tuple.
func TestProductionRuntime504WithAChangedConsumedItemStillHolds(t *testing.T) {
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
			useProductionSuccessor504(t, fixture, func(metadata *types.Metadata) {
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
				t.Fatalf("a 504 with a changed %s was not refused: %v", fault, err)
			}
			var refused *crv4.RuntimeSuccessorRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("%s refusal lost its type: %v", fault, err)
			}
			if held := productionSteeringRuntimeHoldOf(observeReleaseError(fmt.Errorf("prepare: %w", err))); held == nil {
				t.Fatalf("%s refusal is not held: %v", fault, err)
			}
			if uint32(native.Runtime.SpecVersion) == 504 {
				t.Fatal("the refused 504 bound the signing view")
			}
		})
	}
}
