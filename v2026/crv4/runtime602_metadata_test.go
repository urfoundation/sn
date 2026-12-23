// Review evidence for runtime602, proposed for Finney on 2026-12-22 (upstream
// tag v602 at 2b776f21). The fixture is the metadata the release's srtool Wasm
// returns, which a node serves as state_getMetadata once that Wasm is :code. It
// grants no runtime authority: the successor path reads the enacted block's own
// metadata and checks it.
package crv4

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The version the release's Wasm declares, in the form of Finney's
// state_getRuntimeVersion reply: runtime601's 30 runtime APIs with spec 602 and
// BetaBasketRuntimeApi at version6. The code hash is the BLAKE2b-256 of the
// release's srtool Wasm, which the proposal's call data carries.
const runtime602TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",5],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",6],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":602,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime602TestMetadataSize   = 482225
	runtime602TestMetadataSha256 = "1a87f146eeb735446e1632a255e74362c59caac6d2847d4172cbd23e4efaba3c"
	runtime602TestMetadataHash   = "0x91e643d761e7fc334835c86a11870cd6c70d499fec1831678d548e5214526965"
	runtime602TestCodeHash       = "0x2100c33536a3970b725ffea30b93234c13348884b5276fba01dd61fb1942ec67"
)

var runtime602TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 1}

var runtime602TestRuntime = runtime502TestRuntime{identity: runtime602TestIdentity, reply: runtime602TestVersionReply, fixture: "testdata/runtime602-metadata.scale.gz.base64",
	size: runtime602TestMetadataSize, sha256Hex: runtime602TestMetadataSha256, hash: runtime602TestMetadataHash, code: runtime602TestCodeHash, specLow: 0x5a, specHigh: 0x02}

// Runtime602's version reply is runtime601's with spec 602 and
// BetaBasketRuntimeApi version6, which nothing here consumes; every other
// runtime API, SubnetInfoRuntimeApi version5 included, keeps its version.
func TestRuntime602DeclaresRuntime601Apis(t *testing.T) {
	reply := strings.Replace(runtime602TestVersionReply, `"specVersion":602`, `"specVersion":601`, 1)
	reply = strings.Replace(reply, `["0x43580abff6baab45",6]`, `["0x43580abff6baab45",5]`, 1)
	if reply != runtime601TestVersionReply || !strings.Contains(runtime602TestVersionReply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("runtime602's version reply is not runtime601's with spec 602 and BetaBasketRuntimeApi version6")
	}
}

// Every consumed producer and fleet shape of the release's metadata passes the
// existing production checks, and the version reply is the version5
// declaration at its exact tuple.
func TestRuntime602ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime602TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity([]byte(runtime602TestVersionReply))
	if err != nil || version != runtime602TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis([]byte(runtime602TestVersionReply)); err != nil {
		t.Fatalf("the runtime602 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 602 and transaction version 3.
func TestRuntime602ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime602TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 602 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 602 tuple is exact: 602/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration beside 509 and 601; its
// neighbours do not.
func TestRuntime602TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime602TestIdentity) || !reviewedRaisedTransactionVersion(runtime601TestIdentity) || !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatal("602, 601 or 509 is not in the raised transaction versions")
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 602, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime602TestVersionReply, version)); err == nil {
			t.Fatalf("runtime602 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{602, 3, true}, {601, 3, true}, {509, 3, true}, {502, 3, true}, {602, 2, false}, {602, 4, false}, {603, 3, false}, {603, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits runtime602 at its exact tuple and binds the producer
// signing view at 602 and transaction version 3; before this review it refused
// it, which would hold steering on Finney from 602's enactment.
func TestRuntime602IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime602TestIdentity, CodeHash: runtime602TestCodeHash, MetadataHash: runtime602TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime602TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime602 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 602 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 603, and 602 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime602NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime602TestIdentity, CodeHash: runtime602TestCodeHash, MetadataHash: runtime602TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime602TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec603", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime602TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime602TestIdentity, api: 6, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime601TestIdentity) || !slices.Contains(reviewedRaisedTransactionVersions, runtime509TestIdentity) {
		t.Fatal("runtime601 or runtime509 left the raised transaction versions")
	}
}
