// Review evidence for runtime603, live on Finney since block 9816432,
// 2026-12-27 (upstream tag v603 at 8f13c444). The fixture is that block's
// state_getMetadata, byte for byte what the release's srtool Wasm returns. It
// grants no runtime authority: the successor path reads the enacted block's own
// metadata and checks it.
package crv4

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Finney's state_getRuntimeVersion reply at block 9816432: runtime602's 30
// runtime APIs with spec 603. The code hash is the BLAKE2b-256 of the release's
// srtool Wasm, which is :code from that block.
const runtime603TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",5],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",6],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":603,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime603TestMetadataSize   = 482814
	runtime603TestMetadataSha256 = "75bb981e8afb78b52ffcec4f84d828bc133882186b834f84dc396900eadcb021"
	runtime603TestMetadataHash   = "0xa1c6b29cc703ecf085d310333354883d37d3b513ca665fa08abf6d085243fec3"
	runtime603TestCodeHash       = "0x7cedc4921cd7e2e6c88de0fb8a9d0ea43236f0a6b6cb8d5969c8724e273d698d"
)

var runtime603TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1}

var runtime603TestRuntime = runtime502TestRuntime{identity: runtime603TestIdentity, reply: runtime603TestVersionReply, fixture: "testdata/runtime603-metadata.scale.gz.base64",
	size: runtime603TestMetadataSize, sha256Hex: runtime603TestMetadataSha256, hash: runtime603TestMetadataHash, code: runtime603TestCodeHash, specLow: 0x5b, specHigh: 0x02}

// Runtime603's version reply is runtime602's with only the spec version
// raised: every runtime API, SubnetInfoRuntimeApi version5 included, keeps its
// version.
func TestRuntime603DeclaresRuntime602Apis(t *testing.T) {
	reply := strings.Replace(runtime603TestVersionReply, `"specVersion":603`, `"specVersion":602`, 1)
	if reply != runtime602TestVersionReply || !strings.Contains(runtime603TestVersionReply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("runtime603's version reply is not runtime602's with spec 603")
	}
}

// Every consumed producer and fleet shape of the enacted metadata passes the
// existing production checks, and the version reply is the version5
// declaration at its exact tuple.
func TestRuntime603ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime603TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity([]byte(runtime603TestVersionReply))
	if err != nil || version != runtime603TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis([]byte(runtime603TestVersionReply)); err != nil {
		t.Fatalf("the enacted runtime603 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 603 and transaction version 3.
func TestRuntime603ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime603TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 603 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 603 tuple is exact: 603/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration beside 509 and 602; its
// neighbours do not.
func TestRuntime603TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime603TestIdentity) || !reviewedRaisedTransactionVersion(runtime602TestIdentity) || !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatal("603, 602 or 509 is not in the raised transaction versions")
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 604, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime603TestVersionReply, version)); err == nil {
			t.Fatalf("runtime603 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{603, 3, true}, {602, 3, true}, {509, 3, true}, {502, 3, true}, {603, 2, false}, {603, 4, false}, {604, 3, false}, {604, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits runtime603 at its exact tuple and binds the producer
// signing view at 603 and transaction version 3; before this review it refused
// it, which holds steering on Finney from 603's enactment.
func TestRuntime603IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime603TestIdentity, CodeHash: runtime603TestCodeHash, MetadataHash: runtime603TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime603TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime603 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 603 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 604, and 603 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime603NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime603TestIdentity, CodeHash: runtime603TestCodeHash, MetadataHash: runtime603TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime603TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec604", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 604, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime603TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime603TestIdentity, api: 6, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime602TestIdentity) || !slices.Contains(reviewedRaisedTransactionVersions, runtime509TestIdentity) {
		t.Fatal("runtime602 or runtime509 left the raised transaction versions")
	}
}
