// Pre-admission evidence for runtime504 from its CI try-runtime build. It does
// not authenticate deployed Wasm source or grant runtime authority: the
// successor path reads the enacted block's own metadata and checks it.
package crv4

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
)

// The CI try-runtime build of subtensor PR 3434 at head f951bb0b (504/1/3,
// state 1; not proposed on Finney when this was written): its Core_version as
// the harness decoded it, its V14 metadata, and the BLAKE2b-256 of that Wasm,
// which only names this test artifact (the enacted code will differ).
const runtime504TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0xe0837fce09f4829a",1],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",1],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":504,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime504TestMetadataSize   = 455830
	runtime504TestMetadataSha256 = "228188cdb9e3b0a717ee81497356da5999a4891911404545a4a5f31f6e0651f7"
	runtime504TestMetadataHash   = "0xc1f3e3ad750718de802b53fabad2593b0505852b7d1f3da8930c6855e36ad351"
	runtime504TestCodeHash       = "0xd8795ac545161cc26575346b786b2011010354158a15e0deb5a5345c9be443d1"
)

var runtime504TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 3, StateVersion: 1}
var runtime503TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 503, TransactionVersion: 3, StateVersion: 1}

var runtime504TestRuntime = runtime502TestRuntime{identity: runtime504TestIdentity, reply: runtime504TestVersionReply, fixture: "testdata/runtime504-metadata.scale.gz.base64",
	size: runtime504TestMetadataSize, sha256Hex: runtime504TestMetadataSha256, hash: runtime504TestMetadataHash, code: runtime504TestCodeHash, specLow: 0xf8, specHigh: 0x01}

// Every consumed producer and fleet shape of the CI build passes the existing
// production checks, and its declaration is the version4 one at 504/3/1.
func TestRuntime504CIBuildConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime504TestRuntime.metadata(t)
	if err := ValidateProvisionalRuntimeMetadata(metadata); err != nil {
		t.Fatalf("runtime504 CRv4 interface differs: %v", err)
	}
	if err := validateValidatorProducerMetadata(metadata); err != nil {
		t.Fatalf("runtime504 producer interface differs: %v", err)
	}
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime504 fleet purpose %v differs: %v", purpose, err)
		}
	}
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime504TestVersionReply))
	if err != nil || version != runtime504TestIdentity {
		t.Fatalf("runtime504 tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime504TestVersionReply)); err != nil {
		t.Fatalf("runtime504 declaration refused: %v", err)
	}
}

// The calls the producer and fleets sign keep runtime502's indices, and the
// signed-extension list is runtime502's.
func TestRuntime504ConsumedCallsAndSignedExtensionsMatchRuntime502(t *testing.T) {
	names := func(metadata *types.Metadata) []string {
		out := []string{}
		for _, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
			out = append(out, string(extension.Identifier))
		}
		return out
	}
	metadata502, metadata504 := runtime502TestRuntimes[1].metadata(t), runtime504TestRuntime.metadata(t)
	for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
		before, err502 := metadata502.FindCallIndex(call)
		after, err504 := metadata504.FindCallIndex(call)
		if err502 != nil || err504 != nil || before != after {
			t.Fatalf("%s index differs: 502 %+v, 504 %+v (%v %v)", call, before, after, err502, err504)
		}
	}
	if before, after := names(metadata502), names(metadata504); !slices.Equal(before, after) {
		t.Fatalf("runtime504 signed extensions %v are not runtime502's %v", after, before)
	}
}

// The pre-admitted tuples are exact: 503/3/1 and 504/3/1 join the raised
// transaction versions, their neighbours do not.
func TestRuntime504PreAdmittedTuplesAreExact(t *testing.T) {
	for _, identity := range []RuntimeVersionIdentity{runtime503TestIdentity, runtime504TestIdentity} {
		if !reviewedRaisedTransactionVersion(identity) {
			t.Fatalf("%+v is not in the raised transaction versions", identity)
		}
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 504, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 5} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime504TestVersionReply, version)); err == nil {
			t.Fatalf("runtime504 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
}

// Changes one consumed item of the CI build's metadata, re-encoded.
func runtime504TestChangedMetadata(t *testing.T, fault string) string {
	t.Helper()
	metadata := runtime504TestRuntime.metadata(t)
	changed := false
	for index := range metadata.AsMetadataV14.Pallets {
		pallet := &metadata.AsMetadataV14.Pallets[index]
		switch fault {
		case "producer-storage":
			for itemIndex := range pallet.Storage.Items {
				if item := &pallet.Storage.Items[itemIndex]; pallet.Name == PalletName && string(item.Name) == "SubnetEpochIndex" {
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
		case "pallet-index":
			if string(pallet.Name) == "Commitments" {
				pallet.Index++
				changed = true
			}
		}
	}
	if !changed {
		t.Fatalf("fault %s changed nothing", fault)
	}
	encoded, err := codec.EncodeToHex(metadata)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// The 473 anchor admits the CI build as 504/3/1 and, as the hedge, 503/3/1;
// it refuses 505, 504 at another transaction or state version or API
// declaration, and any 504 whose consumed metadata differs: the tuple only
// opens the check of the enacted block's own metadata.
func TestRuntime504IsAPreAdmittedSuccessorOnlyWithItsConsumedInterfaces(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime504TestIdentity, CodeHash: runtime504TestCodeHash, MetadataHash: runtime504TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime504TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name     string
		version  RuntimeVersionIdentity
		api      int
		metadata string
		want     string
	}{
		{name: "runtime504", version: runtime504TestIdentity, api: 4},
		{name: "runtime503", version: runtime503TestIdentity, api: 4},
		{name: "spec505", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction4", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime504TestIdentity, api: 3, want: "is not an admitted successor"},
		{name: "producer-storage", version: runtime504TestIdentity, api: 4, metadata: runtime504TestChangedMetadata(t, "producer-storage"), want: "is not an admitted successor"},
		{name: "commitments-storage", version: runtime504TestIdentity, api: 4, metadata: runtime504TestChangedMetadata(t, "commitments-storage"), want: "is not an admitted successor"},
		{name: "pallet-index", version: runtime504TestIdentity, api: 4, metadata: runtime504TestChangedMetadata(t, "pallet-index"), want: "is not an admitted successor"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newRuntimeSuccessionTestFixture(t)
			identity := successor
			identity.Version = test.version
			metadata := wire
			if test.metadata != "" {
				metadata = test.metadata
			}
			fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, test.api), code: successor.CodeHash, metadata: metadata}
			fixture.enable(t, runtimeSuccession473)
			artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
			if test.want != "" {
				if err == nil || !strings.Contains(err.Error(), test.want) || len(fixture.admitted) != 0 {
					t.Fatalf("%s was not refused with %q: %v", test.name, test.want, err)
				}
				return
			}
			if err != nil || len(fixture.admitted) != 1 || artifact.Version != test.version {
				t.Fatalf("%s is not an admitted successor of the approved anchor: %v", test.name, err)
			}
			view := *fixture.chain
			if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
				t.Fatalf("%s could not bind the producer signing view: %v", test.name, err)
			}
			if uint32(view.Runtime.SpecVersion) != test.version.SpecVersion || view.Runtime.TransactionVersion != 3 {
				t.Fatalf("%s view signs %d/%d", test.name, view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
			}
		})
	}
}
