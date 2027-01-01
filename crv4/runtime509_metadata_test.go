// Review evidence for runtime509, which Finney enacted from block 9750433
// (2026-12-18; upstream tag v509 at 30a3d5cd). The fixture is the archive
// node's state_getMetadata reply at that block; it grants no runtime
// authority: the successor path reads the enacted block's own metadata and
// checks it.
package crv4

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Finney's state_getRuntimeVersion reply at block 9750433, the first block of
// runtime509. It declares runtime508's 30 runtime APIs at their versions apart
// from SubnetInfoRuntimeApi (0x8375104b299b74c5), which goes from version4 to
// version5. The code hash is Finney's :code hash at that block.
const runtime509TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",5],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":509,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime509TestMetadataSize   = 476583
	runtime509TestMetadataSha256 = "1023f28c13fdfbc49e0915370274fa1f281f7247a83823b8ef5f7d4a90843331"
	runtime509TestMetadataHash   = "0x5190377fd31c7a8f571c534dcdc58f43e909f9ee5e14fad426f27972df25e74d"
	runtime509TestCodeHash       = "0x88e1ca4c20acfa9b632874d0368cc03305d3de7bae5869fd68e63938287ead98"
)

var runtime509TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}

var runtime509TestRuntime = runtime502TestRuntime{identity: runtime509TestIdentity, reply: runtime509TestVersionReply, fixture: "testdata/runtime509-metadata.scale.gz.base64",
	size: runtime509TestMetadataSize, sha256Hex: runtime509TestMetadataSha256, hash: runtime509TestMetadataHash, code: runtime509TestCodeHash, specLow: 0xfd, specHigh: 0x01}

// Runtime509's version reply is runtime508's with spec 509 and
// SubnetInfoRuntimeApi at version5; every other API keeps its version.
func TestRuntime509DeclaresRuntime508ApisWithSubnetInfoVersion5(t *testing.T) {
	var reply508, reply509 struct {
		Apis        [][2]any `json:"apis"`
		SpecVersion int      `json:"specVersion"`
	}
	if err := json.Unmarshal([]byte(runtime508TestVersionReply), &reply508); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runtime509TestVersionReply), &reply509); err != nil {
		t.Fatal(err)
	}
	changed := slices.DeleteFunc(slices.Clone(reply509.Apis), func(api [2]any) bool { return slices.Contains(reply508.Apis, api) })
	if reply508.SpecVersion != 508 || reply509.SpecVersion != 509 || len(reply509.Apis) != len(reply508.Apis) || len(changed) != 1 || changed[0] != [2]any{"0x8375104b299b74c5", float64(5)} {
		t.Fatalf("runtime509 declares %d APIs, changed %v", len(reply509.Apis), changed)
	}
	back := strings.Replace(runtime509TestVersionReply, `["0x8375104b299b74c5",5]`, `["0x8375104b299b74c5",4]`, 1)
	if strings.Replace(back, `"specVersion":509`, `"specVersion":508`, 1) != runtime508TestVersionReply {
		t.Fatal("runtime509's version reply is not runtime508's with spec 509 and SubnetInfoRuntimeApi version5")
	}
}

// Every consumed producer and fleet shape of the enacted metadata passes the
// existing production checks, and the version reply is the version4
// declaration at its exact tuple.
func TestRuntime509ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime509TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime509TestVersionReply))
	if err != nil || version != runtime509TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime509TestVersionReply)); err != nil {
		t.Fatalf("the enacted runtime509 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 509 and transaction version 3.
func TestRuntime509ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime509TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 509 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 509 tuple is exact: 509/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration; its neighbours do not.
func TestRuntime509TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatalf("%+v is not in the raised transaction versions", runtime509TestIdentity)
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime509TestVersionReply, version)); err == nil {
			t.Fatalf("runtime509 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{509, 3, true}, {508, 3, true}, {507, 3, true}, {506, 3, true}, {502, 3, true}, {509, 2, false}, {509, 4, false}, {510, 3, false}, {510, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits the enacted runtime509 at its exact tuple and binds
// the producer signing view at 509 and transaction version 3; before this
// review it refused it as not a successor, which held steering on Finney from
// block 9750433.
func TestRuntime509IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime509TestIdentity, CodeHash: runtime509TestCodeHash, MetadataHash: runtime509TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime509TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime509 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 509 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 510, and 509 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime509NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime509TestIdentity, CodeHash: runtime509TestCodeHash, MetadataHash: runtime509TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime509TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec510", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "spec508api5", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "version5 requires the reviewed node-subtensor/509/3/1, node-subtensor/600/3/1, node-subtensor/601/3/1, node-subtensor/602/3/1, node-subtensor/603/3/1, node-subtensor/604/3/1, node-subtensor/605/3/1, node-subtensor/606/3/1, node-subtensor/607/3/1 or node-subtensor/608/3/1 tuple"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime509TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime509TestIdentity, api: 6, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime508TestIdentity) {
		t.Fatal("runtime508 left the raised transaction versions")
	}
}
