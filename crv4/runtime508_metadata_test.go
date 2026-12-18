// Review evidence for runtime508, which Finney enacted from block 9737440
// (2026-12-16; upstream tag v508 at 2ef149c0). The fixture is the archive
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

// Finney's state_getRuntimeVersion reply at block 9737440, the first block of
// runtime508. It declares runtime507's 29 runtime APIs at their versions plus
// TaoRemovalRuntimeApi (0x35cd623a4e02bb0d) at version 1. The code hash is
// Finney's :code hash at that block.
const runtime508TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":508,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime508TestMetadataSize   = 471040
	runtime508TestMetadataSha256 = "c2a196289e8a289a9880fffdd0144900b7dcd28a80d6c9d4ba1808265de4d528"
	runtime508TestMetadataHash   = "0x5253853b337fc30e062230bf54164a1f7cc5eb66fbfe9a233ab9de5b1484be7e"
	runtime508TestCodeHash       = "0xfff89d91c8b0ad16124429cdfff864269a27cf135a4b5bd572f0890cd73ae9e9"
)

var runtime508TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 3, StateVersion: 1}

var runtime508TestRuntime = runtime502TestRuntime{identity: runtime508TestIdentity, reply: runtime508TestVersionReply, fixture: "testdata/runtime508-metadata.scale.gz.base64",
	size: runtime508TestMetadataSize, sha256Hex: runtime508TestMetadataSha256, hash: runtime508TestMetadataHash, code: runtime508TestCodeHash, specLow: 0xfc, specHigh: 0x01}

// Runtime508's version reply is runtime507's with spec 508 and one more
// runtime API, TaoRemovalRuntimeApi at version 1, which sn does not call.
func TestRuntime508DeclaresRuntime507ApisPlusTaoRemoval(t *testing.T) {
	var reply507, reply508 struct {
		Apis        [][2]any `json:"apis"`
		SpecVersion int      `json:"specVersion"`
	}
	if err := json.Unmarshal([]byte(runtime507TestVersionReply), &reply507); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runtime508TestVersionReply), &reply508); err != nil {
		t.Fatal(err)
	}
	added := slices.DeleteFunc(slices.Clone(reply508.Apis), func(api [2]any) bool { return slices.Contains(reply507.Apis, api) })
	if reply507.SpecVersion != 507 || reply508.SpecVersion != 508 || len(reply508.Apis) != len(reply507.Apis)+1 || len(added) != 1 || added[0] != [2]any{"0x35cd623a4e02bb0d", float64(1)} {
		t.Fatalf("runtime508 declares %d APIs, added %v", len(reply508.Apis), added)
	}
	without := strings.Replace(runtime508TestVersionReply, `["0x35cd623a4e02bb0d",1],`, "", 1)
	if strings.Replace(without, `"specVersion":508`, `"specVersion":507`, 1) != runtime507TestVersionReply {
		t.Fatal("runtime508's version reply is not runtime507's with spec 508 and TaoRemovalRuntimeApi")
	}
}

// Every consumed producer and fleet shape of the enacted metadata passes the
// existing production checks, and the version reply is the version4
// declaration at its exact tuple.
func TestRuntime508ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime508TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime508TestVersionReply))
	if err != nil || version != runtime508TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime508TestVersionReply)); err != nil {
		t.Fatalf("the enacted runtime508 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 508 and transaction version 3.
func TestRuntime508ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime508TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 508 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 508 tuple is exact: 508/3/1 joins the raised transaction versions, the
// source encoding and the version4 declaration; its neighbours do not.
func TestRuntime508TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime508TestIdentity) {
		t.Fatalf("%+v is not in the raised transaction versions", runtime508TestIdentity)
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 508, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 5} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime508TestVersionReply, version)); err == nil {
			t.Fatalf("runtime508 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{508, 3, true}, {507, 3, true}, {506, 3, true}, {502, 3, true}, {508, 2, false}, {508, 4, false}, {510, 3, false}, {510, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits the enacted runtime508 at its exact tuple and binds
// the producer signing view at 508 and transaction version 3; before this
// review it refused it as not a successor, which held steering on Finney from
// block 9737440.
func TestRuntime508IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime508TestIdentity, CodeHash: runtime508TestCodeHash, MetadataHash: runtime508TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 4), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime508TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime508 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 508 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 510, and 508 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime508NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime508TestIdentity, CodeHash: runtime508TestCodeHash, MetadataHash: runtime508TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime508TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec510", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime508TestIdentity, api: 3, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime507TestIdentity) {
		t.Fatal("runtime507 left the raised transaction versions")
	}
}
