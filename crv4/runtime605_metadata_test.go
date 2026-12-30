// Review evidence for runtime605 (subtensor PR 3605, merged at 3b0401d0,
// 2026-12-29), pre-admitted before Finney enacts it. The fixture is
// state_getMetadata of upstream's development network, read at its block
// 2204314. It is not Finney's: it grants no runtime authority, and the successor
// path reads the enacted block's own metadata and checks it.
package crv4

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The development network's state_getRuntimeVersion reply at block 2204314:
// runtime604's 30 runtime APIs with spec 605. The code hash is the BLAKE2b-256
// of :code there.
const runtime605TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",5],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",6],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":605,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime605TestMetadataSize   = 484690
	runtime605TestMetadataSha256 = "9ca0d2a8fe1d1cca3463557050b27109e74bfe2ff7bf3b066c8b6a541665c22a"
	runtime605TestMetadataHash   = "0x8a349169be817b6ccb06248b4a7affaa541a8c5e4188c51997aca031eb336baf"
	runtime605TestCodeHash       = "0x6a61bbb152e028330d114dffa23eb0962d535b91210f695526ba8dd5ff667de0"
)

var runtime605TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 3, StateVersion: 1}

var runtime605TestRuntime = runtime502TestRuntime{identity: runtime605TestIdentity, reply: runtime605TestVersionReply, fixture: "testdata/runtime605-metadata.scale.gz.base64",
	size: runtime605TestMetadataSize, sha256Hex: runtime605TestMetadataSha256, hash: runtime605TestMetadataHash, code: runtime605TestCodeHash, specLow: 0x5d, specHigh: 0x02}

// Runtime605's version reply is runtime604's with only the spec version
// raised: every runtime API, SubnetInfoRuntimeApi version5 included, keeps its
// version.
func TestRuntime605DeclaresRuntime604Apis(t *testing.T) {
	reply := strings.Replace(runtime605TestVersionReply, `"specVersion":605`, `"specVersion":604`, 1)
	if reply != runtime604TestVersionReply || !strings.Contains(runtime605TestVersionReply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("runtime605's version reply is not runtime604's with spec 605")
	}
}

// Every consumed producer and fleet shape of the pinned metadata passes the
// existing production checks, and the version reply is the version5
// declaration at its exact tuple.
func TestRuntime605ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime605TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity([]byte(runtime605TestVersionReply))
	if err != nil || version != runtime605TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis([]byte(runtime605TestVersionReply)); err != nil {
		t.Fatalf("the runtime605 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 605 and transaction version 3.
func TestRuntime605ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime605TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 605 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 605 tuple is exact: 605/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration beside 509 and 604; its
// neighbours do not.
func TestRuntime605TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime605TestIdentity) || !reviewedRaisedTransactionVersion(runtime604TestIdentity) || !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatal("605, 604 or 509 is not in the raised transaction versions")
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 608, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 605, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime605TestVersionReply, version)); err == nil {
			t.Fatalf("runtime605 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{605, 3, true}, {604, 3, true}, {509, 3, true}, {502, 3, true}, {605, 2, false}, {605, 4, false}, {608, 3, false}, {608, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits runtime605 at its exact tuple and binds the producer
// signing view at 605 and transaction version 3; without this entry it is
// refused, which would hold steering on Finney from 605's enactment.
func TestRuntime605IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime605TestIdentity, CodeHash: runtime605TestCodeHash, MetadataHash: runtime605TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime605TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime605 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 605 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 608, and 605 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime605NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime605TestIdentity, CodeHash: runtime605TestCodeHash, MetadataHash: runtime605TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime605TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec608", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 608, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime605TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime605TestIdentity, api: 6, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime604TestIdentity) || !slices.Contains(reviewedRaisedTransactionVersions, runtime509TestIdentity) {
		t.Fatal("runtime604 or runtime509 left the raised transaction versions")
	}
}

// The entry only opens the check of the enacted block's own metadata: a runtime
// that declares 605 but whose consumed storage, call or pallet differs from the
// pinned one stays refused, so an enacted 605 that is not this one cannot pass.
func TestRuntime605IsPreAdmittedOnlyWithItsConsumedInterfaces(t *testing.T) {
	for _, fault := range []string{"producer-storage", "commitments-storage", "commit-call", "pallet-index"} {
		t.Run(fault, func(t *testing.T) {
			identity := RuntimeArtifactIdentity{Version: runtime605TestIdentity, CodeHash: runtime605TestCodeHash, MetadataHash: runtime605TestMetadataHash}
			fixture := newRuntimeSuccessionTestFixture(t)
			fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, 5), code: identity.CodeHash,
				metadata: runtime505TestChangedMetadata(t, runtime605TestRuntime, fault)}
			fixture.enable(t, runtimeSuccession473)
			_, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
			if err == nil || !strings.Contains(err.Error(), "is not an admitted successor") || len(fixture.admitted) != 0 {
				t.Fatalf("a 605 with a changed %s was not refused: %v", fault, err)
			}
		})
	}
}
