// Review evidence for runtime606 (subtensor PR 3606 at 91c0a68b, 2026-12-30),
// pre-admitted before Finney serves it. The fixture is state_getMetadata of
// upstream's test network, read at its block 8773887: runtime604's metadata
// apart from the spec version. It grants no runtime authority: the successor
// path reads the enacted block's own metadata and checks it.
package crv4

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The test network's state_getRuntimeVersion reply at block 8773887:
// runtime604's 30 runtime APIs with spec 606. The code hash is the BLAKE2b-256
// of :code there, the one PR 3606 names.
const runtime606TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",5],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",6],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0x35cd623a4e02bb0d",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":606,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime606TestMetadataSize   = 484073
	runtime606TestMetadataSha256 = "08f2ecb5202fbe976600ad95ded4c7bf49a17f0461cc1e6532a085a4d22785b0"
	runtime606TestMetadataHash   = "0xe4ebdb0bd87b34fce89d83c8af78e548b4473048f230821b9b1013c1c15ed019"
	runtime606TestCodeHash       = "0x42cd10f1975964debc23a6f4ab2c6fcd391667008f1666d35fbb16726bb672f1"
)

var runtime606TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 3, StateVersion: 1}

var runtime606TestRuntime = runtime502TestRuntime{identity: runtime606TestIdentity, reply: runtime606TestVersionReply, fixture: "testdata/runtime606-metadata.scale.gz.base64",
	size: runtime606TestMetadataSize, sha256Hex: runtime606TestMetadataSha256, hash: runtime606TestMetadataHash, code: runtime606TestCodeHash, specLow: 0x5e, specHigh: 0x02}

// Runtime606's version reply is runtime604's with only the spec version
// raised: every runtime API, SubnetInfoRuntimeApi version5 included, keeps its
// version.
func TestRuntime606DeclaresRuntime604Apis(t *testing.T) {
	reply := strings.Replace(runtime606TestVersionReply, `"specVersion":606`, `"specVersion":604`, 1)
	if reply != runtime604TestVersionReply || !strings.Contains(runtime606TestVersionReply, `["0x8375104b299b74c5",5]`) {
		t.Fatal("runtime606's version reply is not runtime604's with spec 606")
	}
}

// Every consumed producer and fleet shape of the pinned metadata passes the
// existing production checks, and the version reply is the version5
// declaration at its exact tuple.
func TestRuntime606ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime606TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity([]byte(runtime606TestVersionReply))
	if err != nil || version != runtime606TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis([]byte(runtime606TestVersionReply)); err != nil {
		t.Fatalf("the runtime606 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 606 and transaction version 3.
func TestRuntime606ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime606TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 606 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 606 tuple is exact: 606/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration beside 509 and 604; its
// neighbours do not.
func TestRuntime606TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime606TestIdentity) || !reviewedRaisedTransactionVersion(runtime604TestIdentity) || !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatal("606, 604 or 509 is not in the raised transaction versions")
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 609, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 606, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime606TestVersionReply, version)); err == nil {
			t.Fatalf("runtime606 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{606, 3, true}, {604, 3, true}, {509, 3, true}, {502, 3, true}, {606, 2, false}, {606, 4, false}, {609, 3, false}, {609, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits runtime606 at its exact tuple and binds the producer
// signing view at 606 and transaction version 3; without this entry it is
// refused, which would hold steering on Finney from 606's enactment.
func TestRuntime606IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime606TestIdentity, CodeHash: runtime606TestCodeHash, MetadataHash: runtime606TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime606TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime606 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 606 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 609, and 606 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime606NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime606TestIdentity, CodeHash: runtime606TestCodeHash, MetadataHash: runtime606TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime606TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec609", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 609, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime606TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime606TestIdentity, api: 6, want: "is not an admitted successor"},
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
// that declares 606 but whose consumed storage, call or pallet differs from the
// pinned one stays refused, so an enacted 606 that is not this one cannot pass.
func TestRuntime606IsPreAdmittedOnlyWithItsConsumedInterfaces(t *testing.T) {
	for _, fault := range []string{"producer-storage", "commitments-storage", "commit-call", "pallet-index"} {
		t.Run(fault, func(t *testing.T) {
			identity := RuntimeArtifactIdentity{Version: runtime606TestIdentity, CodeHash: runtime606TestCodeHash, MetadataHash: runtime606TestMetadataHash}
			fixture := newRuntimeSuccessionTestFixture(t)
			fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, 5), code: identity.CodeHash,
				metadata: runtime505TestChangedMetadata(t, runtime606TestRuntime, fault)}
			fixture.enable(t, runtimeSuccession473)
			_, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
			if err == nil || !strings.Contains(err.Error(), "is not an admitted successor") || len(fixture.admitted) != 0 {
				t.Fatalf("a 606 with a changed %s was not refused: %v", fault, err)
			}
		})
	}
}
