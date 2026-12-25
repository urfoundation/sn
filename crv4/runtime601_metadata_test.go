// Review evidence for runtime601, which Finney enacted from block 9773892
// (2026-12-21; upstream tag v601 at 26b0fa55). The fixture is the archive
// node's state_getMetadata reply at that block; it grants no runtime
// authority: the successor path reads the enacted block's own metadata and
// checks it.
package crv4

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Finney's state_getRuntimeVersion reply at block 9773892, the first block of
// runtime601: runtime600's 30 runtime APIs at their versions with spec 601.
// The code hash is Finney's :code hash at that block, the BLAKE2b-256 of the
// v601 release's srtool Wasm.
const runtime601TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",5],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":601,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime601TestMetadataSize   = 481450
	runtime601TestMetadataSha256 = "14b4e77b8c5ec62faaf27094be712c1155a7c873948224c0b02bb29de8299f38"
	runtime601TestMetadataHash   = "0x82e263dbf194cfd26c721d3c8bcfb679a45bc0336327a7250bdfec032ed6e845"
	runtime601TestCodeHash       = "0xa98bc8fce22ffcf5217bc9dffb6a459369be1e0fc29be14467c75121b2c2bf7c"
)

var runtime601TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 3, StateVersion: 1}

var runtime601TestRuntime = runtime502TestRuntime{identity: runtime601TestIdentity, reply: runtime601TestVersionReply, fixture: "testdata/runtime601-metadata.scale.gz.base64",
	size: runtime601TestMetadataSize, sha256Hex: runtime601TestMetadataSha256, hash: runtime601TestMetadataHash, code: runtime601TestCodeHash, specLow: 0x59, specHigh: 0x02}

// Runtime601's version reply is runtime600's with spec 601: every runtime API,
// SubnetInfoRuntimeApi version5 included, keeps its version.
func TestRuntime601DeclaresRuntime600Apis(t *testing.T) {
	if strings.Replace(runtime601TestVersionReply, `"specVersion":601`, `"specVersion":600`, 1) != runtime600TestVersionReply || !strings.Contains(runtime601TestVersionReply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("runtime601's version reply is not runtime600's with spec 601")
	}
}

// Every consumed producer and fleet shape of the enacted metadata passes the
// existing production checks, and the version reply is the version5
// declaration at its exact tuple.
func TestRuntime601ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime601TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity([]byte(runtime601TestVersionReply))
	if err != nil || version != runtime601TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis([]byte(runtime601TestVersionReply)); err != nil {
		t.Fatalf("the enacted runtime601 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 601 and transaction version 3.
func TestRuntime601ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime601TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 601 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 601 tuple is exact: 601/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration beside 509 and 600; its
// neighbours do not.
func TestRuntime601TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime601TestIdentity) || !reviewedRaisedTransactionVersion(runtime600TestIdentity) || !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatal("601, 600 or 509 is not in the raised transaction versions")
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 601, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime601TestVersionReply, version)); err == nil {
			t.Fatalf("runtime601 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{601, 3, true}, {600, 3, true}, {509, 3, true}, {502, 3, true}, {601, 2, false}, {601, 4, false}, {603, 3, false}, {603, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits runtime601 at its exact tuple and binds the producer
// signing view at 601 and transaction version 3; before this review it refused
// it, which held steering on Finney from 601's enactment.
func TestRuntime601IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime601TestIdentity, CodeHash: runtime601TestCodeHash, MetadataHash: runtime601TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime601TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime601 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 601 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 603, and 601 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime601NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime601TestIdentity, CodeHash: runtime601TestCodeHash, MetadataHash: runtime601TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime601TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec603", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime601TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime601TestIdentity, api: 6, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime600TestIdentity) || !slices.Contains(reviewedRaisedTransactionVersions, runtime509TestIdentity) {
		t.Fatal("runtime600 or runtime509 left the raised transaction versions")
	}
}
