//go:build linux || darwin

// Runtime503 (subtensor hotfix/v502) and runtime505 (subtensor PR 3443,
// release-505; its spec bump comes from PR 3442) are admitted from their CI
// try-runtime builds. The admitted tuple only opens the successor check of the
// enacted block's own metadata: a 505 whose consumed storage, call or pallet
// differs is still refused and held, as 501 and 502 were before their review.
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

const productionSuccessorTest503Code = "0x7b8cd828c8b1aa244ae7f9286ae980c2cee91040261700a5a0fb8b9462b5ccc3"
const productionSuccessorTest503Metadata = "0xf6cf6d43411d1b5fc712032fdc7b0f906287a8e0375976b1f4b7584908bf0da7"
const productionSuccessorTest505Code = "0xdbe1c4bd9b53a2cb9c4f8c1dbd25e0b146355f8464401b3966f461675f8e8e68"
const productionSuccessorTest505Metadata = "0x13862652057d61ff4e6ce696a305499fc03cd95381fbfd0140928ea0d3ebacf7"

// Serves the CI build of 503 or 505 from the fixture's upgrade block on;
// change, when set, alters its decoded metadata first. Both builds' Core_version
// is the 504 build's with the spec version swapped.
func useProductionSuccessor505(t *testing.T, fixture *productionSuccessorTestFixture, spec int, change func(*types.Metadata)) {
	t.Helper()
	path, hash, code := "../crv4/testdata/runtime505-metadata.scale.gz.base64", productionSuccessorTest505Metadata, productionSuccessorTest505Code
	if spec == 503 {
		path, hash, code = "../crv4/testdata/runtime503-metadata.scale.gz.base64", productionSuccessorTest503Metadata, productionSuccessorTest503Code
	}
	metadata, wire := provisionalValidatorMetadataTest(t, path, hash)
	if change != nil {
		change(metadata)
		var err error
		if wire, err = codec.EncodeToHex(metadata); err != nil {
			t.Fatal(err)
		}
	}
	reply := strings.Replace(productionSuccessorTest504VersionReply, `"specVersion":504`, fmt.Sprintf(`"specVersion":%d`, spec), 1)
	if reply == productionSuccessorTest504VersionReply {
		t.Fatal("the 504 version reply no longer names spec 504")
	}
	fixture.successorWire, fixture.successorCode, fixture.successorVersion = wire, code, nil
	if err := json.Unmarshal([]byte(reply), &fixture.successorVersion); err != nil {
		t.Fatal(err)
	}
}

func newProductionSuccessor505TestFixture(t *testing.T, optIn bool, spec int) *productionSuccessorTestFixture {
	t.Helper()
	fixture := newProductionSuccessor50xTestFixture(t, optIn, 502)
	useProductionSuccessor505(t, fixture, spec, nil)
	return fixture
}

// A running validator on 502 crosses to 503 and then to 505 at transaction
// version 3 without a restart.
func TestProductionRuntimeSuccessorCrossesRuntime502ThenRuntime503ThenRuntime505(t *testing.T) {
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
	for _, step := range []struct {
		block uint64
		spec  int
	}{{175, 503}, {178, 505}} {
		useProductionSuccessor505(t, fixture, step.spec, nil)
		if err := authenticatePinnedNativeRuntimeAtContext(t.Context(), native, cfg, mainnetRuntimeTestBlock(step.block)); err != nil {
			t.Fatalf("the running validator holds on the %d upgrade: %v", step.spec, err)
		}
		if int(native.Runtime.SpecVersion) != step.spec || uint32(native.Runtime.TransactionVersion) != 3 || validateReleaseNativeSigningRuntime(native, cfg) != nil {
			t.Fatalf("after the %d switch the signing view binds %d/%d", step.spec, native.Runtime.SpecVersion, native.Runtime.TransactionVersion)
		}
	}
}

// Admitted, 503 and 505 neither spend the release loop's failure budget nor
// hold the production loop.
func TestProductionRuntime505DoesNotHoldSteering(t *testing.T) {
	for _, spec := range []int{503, 505} {
		fixture := newProductionSuccessor505TestFixture(t, true, spec)
		attempts, waits := 0, 0
		err := runReleaseSteeringLoopWithWait(t.Context(), func() (uint64, error) { return 26900, nil },
			productionSuccessor50xTestSubmit(t, fixture, &attempts), func() bool { waits++; return waits < 3*releaseSteeringFailureLimit })
		if err != nil || attempts != 1 {
			t.Fatalf("runtime%d steering made %d attempts: %v", spec, attempts, err)
		}
		fixture = newProductionSuccessor505TestFixture(t, true, spec)
		attempts, waits = 0, 0
		submit := productionSuccessor50xTestSubmit(t, fixture, &attempts)
		if err := observeReleaseError(submit()); productionSteeringRuntimeHoldOf(err) != nil || err != nil {
			t.Fatalf("runtime%d holds steering: %v", spec, err)
		}
		progress := nativeGapHoldTestProgress()
		err = runReleaseProductionSteeringLoopWithWait(t.Context(), submit, func() bool { waits++; return waits < 4 }, progress)
		if err != nil || attempts != 5 || progress.value.Steering == nil || progress.value.Steering.Outcome != "complete" {
			t.Fatalf("runtime%d production steering: %d attempts, %d waits, %+v: %v", spec, attempts, waits, progress.value.Steering, err)
		}
	}
}

// What the review did not admit is still refused and held: the signed opt-in,
// the unreviewed 506, transaction version 2 or 4, another state version, and
// 505 at the earlier API declaration.
func TestProductionRuntime505RetainsAuthorityAndInterfaceRefusals(t *testing.T) {
	for _, fault := range []string{"no-opt-in", "unreviewed-spec", "transaction-version-2", "transaction-version-4", "state-version", "api3"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newProductionSuccessor505TestFixture(t, fault != "no-opt-in", 505)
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
				fixture.successorVersion["specVersion"], want = 506, "not a successor"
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
			if uint32(native.Runtime.SpecVersion) == 505 {
				t.Fatal("the refused 505 bound the signing view")
			}
		})
	}
}

// A 505 whose consumed metadata differs from the reviewed interfaces is refused
// at the enacted block and held: steering signs nothing and the process keeps
// running, exactly as on an unreviewed tuple.
func TestProductionRuntime505WithAChangedConsumedItemStillHolds(t *testing.T) {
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
			useProductionSuccessor505(t, fixture, 505, func(metadata *types.Metadata) {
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
				t.Fatalf("a 505 with a changed %s was not refused: %v", fault, err)
			}
			var refused *crv4.RuntimeSuccessorRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("%s refusal lost its type: %v", fault, err)
			}
			if held := productionSteeringRuntimeHoldOf(observeReleaseError(fmt.Errorf("prepare: %w", err))); held == nil {
				t.Fatalf("%s refusal is not held: %v", fault, err)
			}
			if uint32(native.Runtime.SpecVersion) == 505 {
				t.Fatal("the refused 505 bound the signing view")
			}
		})
	}
}
