// Review evidence for runtime507, which Finney enacted from block 9730747
// (2026-12-15), about four and a half hours after runtime506. The fixture is
// the archive node's state_getMetadata reply at that block; it grants no
// runtime authority: the successor path reads the enacted block's own metadata
// and checks it.
package crv4

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Finney's state_getRuntimeVersion reply at block 9730747, the first block of
// runtime507 (subtensor tag v507, c105acbe: v506 with the spec version raised
// and a set_children change; its metadata is v506's apart from the spec
// version). It declares runtime506's 29 runtime APIs at their versions.
// The code hash is Finney's :code hash at that block.
const runtime507TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":507,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime507TestMetadataSize   = 463436
	runtime507TestMetadataSha256 = "c2d1e3162972ef9b28f507e528acb9649562a268da70039ca5c28bbf58e2c601"
	runtime507TestMetadataHash   = "0x469b900de52f96b02e2fc5dadd916b47ecc5a81f0899b53174bc44d78d25c9c2"
	runtime507TestCodeHash       = "0x86a0dc0fc83da66ed325cbce1e79577504cba3aa36d7793c83c2bd70ae69506a"
)

var runtime507TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1}

var runtime507TestRuntime = runtime502TestRuntime{identity: runtime507TestIdentity, reply: runtime507TestVersionReply, fixture: "testdata/runtime507-metadata.scale.gz.base64",
	size: runtime507TestMetadataSize, sha256Hex: runtime507TestMetadataSha256, hash: runtime507TestMetadataHash, code: runtime507TestCodeHash, specLow: 0xfb, specHigh: 0x01}

// Runtime507's metadata is runtime506's byte for byte apart from the low byte
// of the spec version in the System Version constant (506 is 0x01fa, 507 is
// 0x01fb), and its version reply is runtime506's apart from the spec version.
func TestRuntime507IsRuntime506ApartFromTheSpecVersion(t *testing.T) {
	raw506, raw507 := runtime506TestRuntime.metadataBytes(t), runtime507TestRuntime.metadataBytes(t)
	if len(raw506) != len(raw507) {
		t.Fatalf("runtime507 metadata is %d bytes, runtime506's %d", len(raw507), len(raw506))
	}
	differ := []int{}
	for index := range raw506 {
		if raw506[index] != raw507[index] {
			differ = append(differ, index)
		}
	}
	if len(differ) != 1 || raw506[differ[0]] != 0xfa || raw507[differ[0]] != 0xfb || raw507[differ[0]+1] != 0x01 || raw507[differ[0]+2] != 0 || raw507[differ[0]+3] != 0 {
		t.Fatalf("runtime507 metadata differs from runtime506's at %v", differ)
	}
	if strings.Replace(runtime506TestVersionReply, `"specVersion":506`, `"specVersion":507`, 1) != runtime507TestVersionReply {
		t.Fatal("runtime507's version reply is not runtime506's with spec 507")
	}
}

// Every consumed producer and fleet shape of the enacted metadata passes the
// existing production checks, and the version reply is the version4
// declaration at its exact tuple.
func TestRuntime507ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime507TestRuntime.metadata(t)
	if err := ValidateProvisionalRuntimeMetadata(metadata); err != nil {
		t.Fatalf("CRv4 interface differs: %v", err)
	}
	if err := validateValidatorProducerMetadata(metadata); err != nil {
		t.Fatalf("producer interface differs: %v", err)
	}
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("fleet purpose %v differs: %v", purpose, err)
		}
	}
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime507TestVersionReply))
	if err != nil || version != runtime507TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime507TestVersionReply)); err != nil {
		t.Fatalf("the enacted runtime507 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 507 and transaction version 3.
func TestRuntime507ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime507TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 507 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 507 tuple is exact: 507/3/1 joins the raised transaction versions, the
// source encoding and the version4 declaration; its neighbours do not.
func TestRuntime507TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime507TestIdentity) {
		t.Fatalf("%+v is not in the raised transaction versions", runtime507TestIdentity)
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 5} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime507TestVersionReply, version)); err == nil {
			t.Fatalf("runtime507 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{507, 3, true}, {506, 3, true}, {502, 3, true}, {507, 2, false}, {507, 4, false}, {509, 3, false}, {509, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits the enacted runtime507 at its exact tuple and binds
// the producer signing view at 507 and transaction version 3; before this
// review it refused it as not a successor, which held steering on Finney from
// block 9730747.
func TestRuntime507IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime507TestIdentity, CodeHash: runtime507TestCodeHash, MetadataHash: runtime507TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 4), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime507TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime507 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 507 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 509, and 507 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime507NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime507TestIdentity, CodeHash: runtime507TestCodeHash, MetadataHash: runtime507TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime507TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec509", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime507TestIdentity, api: 3, want: "is not an admitted successor"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newRuntimeSuccessionTestFixture(t)
			identity := successor
			identity.Version = test.version
			fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, test.api), code: successor.CodeHash, metadata: wire}
			fixture.enable(t, runtimeSuccession473)
			_, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
			if err == nil || !strings.Contains(err.Error(), test.want) || len(fixture.admitted) != 0 {
				t.Fatalf("%s was not refused with %q: %v", test.name, test.want, err)
			}
		})
	}
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime506TestIdentity) {
		t.Fatal("runtime506 left the raised transaction versions")
	}
}
