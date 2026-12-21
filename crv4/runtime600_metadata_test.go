// Review evidence for runtime600, proposed on Finney at block 9751532
// (2026-12-18; upstream tag v600 at e51a5410) and reviewed before it was
// enacted. The fixture is the metadata of the release's srtool Wasm
// (Metadata_metadata); it grants no runtime authority: the successor path reads
// the enacted block's own metadata and checks it.
package crv4

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Runtime600's version reply is runtime509's with spec 600: the release Wasm's
// Core_version declares runtime509's 30 runtime APIs at their versions. The
// code hash is the BLAKE2b-256 of the release's srtool Wasm.
var runtime600TestVersionReply = strings.Replace(runtime509TestVersionReply, `"specVersion":509`, `"specVersion":600`, 1)

const (
	runtime600TestMetadataSize   = 476583
	runtime600TestMetadataSha256 = "92f6e8738897bd3b42f9d01e0770b5226f9ec4fc1715a8c5d68ea94ece89a617"
	runtime600TestMetadataHash   = "0xa87deddd1793cc9cb8b3504b8ad3f666fb0087e4a72ef2cfc6cd04efc7f4c007"
	runtime600TestCodeHash       = "0x334855c0480954ea8f29ec080bf073fc6df55448b8a37c581de2983472f18a27"
)

var runtime600TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 3, StateVersion: 1}

var runtime600TestRuntime = runtime502TestRuntime{identity: runtime600TestIdentity, reply: runtime600TestVersionReply, fixture: "testdata/runtime600-metadata.scale.gz.base64",
	size: runtime600TestMetadataSize, sha256Hex: runtime600TestMetadataSha256, hash: runtime600TestMetadataHash, code: runtime600TestCodeHash, specLow: 0x58, specHigh: 0x02}

// Runtime600's metadata is runtime509's byte for byte apart from the spec
// version in the System Version constant (509 = 0x01fd, 600 = 0x0258).
func TestRuntime600MetadataIsRuntime509sApartFromTheSpecVersion(t *testing.T) {
	old, now := runtime509TestRuntime.metadataBytes(t), runtime600TestRuntime.metadataBytes(t)
	if len(old) != len(now) {
		t.Fatalf("runtime600 metadata is %d bytes, runtime509's %d", len(now), len(old))
	}
	var differ []int
	for i := range old {
		if old[i] != now[i] {
			differ = append(differ, i)
		}
	}
	if len(differ) != 2 || differ[1] != differ[0]+1 || !bytes.Equal(old[differ[0]:differ[0]+2], []byte{0xfd, 0x01}) || !bytes.Equal(now[differ[0]:differ[0]+2], []byte{0x58, 0x02}) {
		t.Fatalf("runtime600 metadata differs from runtime509's at %v", differ)
	}
	if !strings.Contains(runtime600TestVersionReply, `"specVersion":600`) || strings.Replace(runtime600TestVersionReply, `"specVersion":600`, `"specVersion":509`, 1) != runtime509TestVersionReply {
		t.Fatal("runtime600's version reply is not runtime509's with spec 600")
	}
}

// Every consumed producer and fleet shape of the release metadata passes the
// existing production checks, and the version reply is the version5
// declaration at its exact tuple.
func TestRuntime600ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime600TestRuntime.metadata(t)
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
	if err := validateValidatorProducerRuntimeApis([]byte(runtime600TestVersionReply)); err != nil {
		t.Fatalf("the runtime600 declaration is refused: %v", err)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 600 and transaction version 3.
func TestRuntime600ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime600TestRuntime)
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 600 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The 600 tuple is exact: 600/3/1 joins the raised transaction versions, the
// source encoding and the version5 declaration beside 509; its neighbours do not.
func TestRuntime600TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime600TestIdentity) || !reviewedRaisedTransactionVersion(runtime509TestIdentity) {
		t.Fatal("600 or 509 is not in the raised transaction versions")
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 510, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 600, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 4, 6} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime600TestVersionReply, version)); err == nil {
			t.Fatalf("runtime600 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{600, 3, true}, {509, 3, true}, {508, 3, true}, {502, 3, true}, {600, 2, false}, {600, 4, false}, {602, 3, false}, {601, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits runtime600 at its exact tuple and binds the producer
// signing view at 600 and transaction version 3; before this review it refused
// it, which would hold steering on Finney from 600's enactment.
func TestRuntime600IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime600TestIdentity, CodeHash: runtime600TestCodeHash, MetadataHash: runtime600TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 5), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime600TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime600 is not an admitted successor of the approved anchor: %v", err)
	}
	if (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor || len(fixture.admitted) != 1 {
		t.Fatalf("successor lost its exact identity: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if uint32(view.Runtime.SpecVersion) != 600 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// 602, and 600 at another transaction or state version or API declaration,
// stay refused.
func TestRuntime600NeighboursAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime600TestIdentity, CodeHash: runtime600TestCodeHash, MetadataHash: runtime600TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime600TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "spec602", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 2, StateVersion: 1}, api: 5, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 3, StateVersion: 2}, api: 5, want: "not a successor"},
		{name: "api4", version: runtime600TestIdentity, api: 4, want: "is not an admitted successor"},
		{name: "api6", version: runtime600TestIdentity, api: 6, want: "is not an admitted successor"},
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
	if !slices.Contains(reviewedRaisedTransactionVersions, runtime509TestIdentity) {
		t.Fatal("runtime509 left the raised transaction versions")
	}
}
