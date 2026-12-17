// Exact public schema evidence exercises normal consumed-interface decoders and
// the real signer; it does not authenticate deployed Wasm source or grant
// runtime authority.
package crv4

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"golang.org/x/crypto/blake2b"
)

// Fixture digests and byte counts name immutable protocol evidence: Finney's
// state_getMetadata at block 9693957, the first block of runtime501, and at
// block 9695241, the first block of runtime502 (the archive node's replies;
// the same bytes at 9695240 for runtime501).
const (
	runtime501TestMetadataSize   = 433073
	runtime501TestMetadataSha256 = "a06f730e1a78a677d3ade5ff4f88044078869bc3c8fe62410f6780c26642dc5b"
	runtime501TestMetadataHash   = "0x8321ebac97880dd8c0dea6857b109ed1d63b79476e1858c3f6f781842f94e394"
	runtime502TestMetadataSize   = 433277
	runtime502TestMetadataSha256 = "df0562612bef33d6f1351366781be4868cd01b9182cac785d218f0aefa16263a"
	runtime502TestMetadataHash   = "0x350d1a364cf005b648672589ec38b2e458d5131352a6012823a2cbe812b87b8c"
)

// Finney's :code hashes from those blocks. Runtime501's is the BLAKE2b-256 of
// subtensor v501's released srtool Wasm (SHA-256 ba1a9fd8); runtime502's is
// the code its set_code extrinsic carries (SHA-256 c65cca0f; upstream published
// no release for the v502 tag).
const runtime501TestCodeHash = "0x5d6b4485af2db94738d748cbd66a01667e79cc4eb8ea62925b3dddac5c836902"
const runtime502TestCodeHash = "0x75c89480832a120dff0163a2abca837efd5b6ed6ea9da3e23ddb8efefff949d3"

var runtime501TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 3, StateVersion: 1}
var runtime502TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 3, StateVersion: 1}

type runtime502TestRuntime struct {
	identity              RuntimeVersionIdentity
	reply, fixture        string
	size                  int
	sha256Hex, hash, code string
	specLow, specHigh     byte
}

var runtime502TestRuntimes = []runtime502TestRuntime{
	{identity: runtime501TestIdentity, reply: runtime501TestVersionReply, fixture: "testdata/runtime501-metadata.scale.gz.base64", size: runtime501TestMetadataSize,
		sha256Hex: runtime501TestMetadataSha256, hash: runtime501TestMetadataHash, code: runtime501TestCodeHash, specLow: 0xf5, specHigh: 0x01},
	{identity: runtime502TestIdentity, reply: runtime502TestVersionReply, fixture: "testdata/runtime502-metadata.scale.gz.base64", size: runtime502TestMetadataSize,
		sha256Hex: runtime502TestMetadataSha256, hash: runtime502TestMetadataHash, code: runtime502TestCodeHash, specLow: 0xf6, specHigh: 0x01},
}

// One bounded gzip member must match both independent content digests.
func (runtime runtime502TestRuntime) metadataBytes(t *testing.T) []byte {
	t.Helper()
	encoded, err := os.ReadFile(runtime.fixture)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	input := bytes.NewReader(compressed)
	reader, err := gzip.NewReader(input)
	if err != nil {
		t.Fatal(err)
	}
	reader.Multistream(false)
	raw, readErr := io.ReadAll(io.LimitReader(reader, int64(runtime.size)+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != runtime.size || input.Len() != 0 {
		t.Fatalf("bounded %s member differs: read=%v close=%v bytes=%d trailing=%d", runtime.fixture, readErr, closeErr, len(raw), input.Len())
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != runtime.sha256Hex {
		t.Fatalf("%s SHA256 differs", runtime.fixture)
	}
	return raw
}

func (runtime runtime502TestRuntime) metadata(t *testing.T) *types.Metadata {
	t.Helper()
	metadata, hash, err := DecodeRuntimeMetadata(fmt.Sprintf("0x%x", runtime.metadataBytes(t)))
	if err != nil || hash != runtime.hash {
		t.Fatalf("runtime%d normal metadata decoder/pin: %v %s", runtime.identity.SpecVersion, err, hash)
	}
	return metadata
}

func (runtime runtime502TestRuntime) name() string {
	return fmt.Sprintf("runtime%d", runtime.identity.SpecVersion)
}

// Finney skipped runtime500. Runtime501's metadata is the reviewed runtime500
// release metadata byte for byte, apart from the low byte of the spec version
// in the System Version constant (500 is 0x01f4, 501 is 0x01f5).
func TestRuntime501MetadataIsRuntime500sApartFromTheSpecVersion(t *testing.T) {
	raw500, raw501 := runtime500TestMetadataBytes(t), runtime502TestRuntimes[0].metadataBytes(t)
	if len(raw500) != len(raw501) {
		t.Fatalf("runtime501 metadata is %d bytes, runtime500's %d", len(raw501), len(raw500))
	}
	differ := []int{}
	for index := range raw500 {
		if raw500[index] != raw501[index] {
			differ = append(differ, index)
		}
	}
	if len(differ) != 1 || raw500[differ[0]] != 0xf4 || raw501[differ[0]] != 0xf5 || raw501[differ[0]+1] != 0x01 || raw501[differ[0]+2] != 0 || raw501[differ[0]+3] != 0 {
		t.Fatalf("runtime501 metadata differs from runtime500's at %v", differ)
	}
	schema500, schema501 := runtime498TestSchema(t, runtime500TestMetadata(t)), runtime498TestSchema(t, runtime502TestRuntimes[0].metadata(t))
	changed := []string{}
	for key, value := range schema501 {
		if schema500[key] != value {
			changed = append(changed, key)
		}
	}
	if len(schema500) != len(schema501) || !slices.Equal(changed, []string{"constant/System.Version"}) {
		t.Fatalf("runtime501 schema changes %v of runtime500's", changed)
	}
}

// Runtime502 changes runtime501's schema in exactly the reviewed items: it
// appends the Crowdloan.CallWeightExceeded error (27/29) and adds the
// MevShield.LastAnnouncedBlock storage, and changes only the System Version
// constant. It removes nothing, and nothing consumed is among them.
func TestRuntime502SchemaDiffersFromRuntime501OnlyInReviewedItems(t *testing.T) {
	schema501, schema502 := runtime498TestSchema(t, runtime502TestRuntimes[0].metadata(t)), runtime498TestSchema(t, runtime502TestRuntimes[1].metadata(t))
	if len(schema501) < 1900 {
		t.Fatalf("schema census is too small to be whole: %d items", len(schema501))
	}
	added, removed, changed := []string{}, []string{}, []string{}
	for key, value := range schema502 {
		if before, exists := schema501[key]; !exists {
			added = append(added, key)
		} else if before != value {
			changed = append(changed, key)
		}
	}
	for key := range schema501 {
		if _, exists := schema502[key]; !exists {
			removed = append(removed, key)
		}
	}
	slices.Sort(added)
	if len(removed) != 0 || !slices.Equal(changed, []string{"constant/System.Version"}) ||
		!slices.Equal(added, []string{"error/Crowdloan.CallWeightExceeded", "storage/MevShield.LastAnnouncedBlock"}) {
		t.Fatalf("runtime502 adds %v, changes %v and removes %v", added, changed, removed)
	}
	if !strings.HasPrefix(schema502["error/Crowdloan.CallWeightExceeded"], "[27,29,") {
		t.Fatalf("the added Crowdloan error is %s, not appended at 27/29", schema502["error/Crowdloan.CallWeightExceeded"])
	}
}

// Each System Version constant holds the declared identity: 501/3 or 502/3
// with the same 28 APIs as the version reply.
func TestRuntime502SystemVersionConstantMatchesDeclaration(t *testing.T) {
	for _, runtime := range runtime502TestRuntimes {
		value, err := runtime.metadata(t).FindConstantValue("System", "Version")
		if err != nil {
			t.Fatal(err)
		}
		var declared struct {
			Apis [][2]json.RawMessage `json:"apis"`
		}
		if err := json.Unmarshal([]byte(runtime.reply), &declared); err != nil {
			t.Fatal(err)
		}
		offset := 0
		for range 2 {
			if offset >= len(value) || value[offset]&3 != 0 {
				t.Fatal("System Version constant does not start with two short texts")
			}
			offset += 1 + int(value[offset]>>2)
		}
		if offset+13 > len(value) || binary.LittleEndian.Uint32(value[offset+4:]) != runtime.identity.SpecVersion || int(value[offset+12])>>2 != len(declared.Apis) {
			t.Fatalf("System Version constant is not %s's with %d APIs", runtime.name(), len(declared.Apis))
		}
		offset += 13
		for _, api := range declared.Apis {
			if offset+12 > len(value) || fmt.Sprintf(`"0x%x"`, value[offset:offset+8]) != string(api[0]) || fmt.Sprint(binary.LittleEndian.Uint32(value[offset+8:])) != string(api[1]) {
				t.Fatalf("%s System Version constant declares %x, not %s at version %s", runtime.name(), value[offset:offset+12], api[0], api[1])
			}
			offset += 12
		}
		if offset+5 != len(value) || binary.LittleEndian.Uint32(value[offset:]) != 3 || value[offset+4] != 1 {
			t.Fatalf("%s System Version constant ends %x, not transaction version 3 and state version 1", runtime.name(), value[offset:])
		}
	}
}

// All consumed producer and fleet shapes use their existing production checks,
// signed extensions included.
func TestRuntime502ConsumedMetadataInterfaces(t *testing.T) {
	for _, runtime := range runtime502TestRuntimes {
		metadata := runtime.metadata(t)
		if err := ValidateProvisionalRuntimeMetadata(metadata); err != nil {
			t.Fatalf("%s CRv4 interface differs: %v", runtime.name(), err)
		}
		if err := validateValidatorProducerMetadata(metadata); err != nil {
			t.Fatalf("%s producer interface differs: %v", runtime.name(), err)
		}
		for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
			if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
				t.Fatalf("%s fleet purpose %v differs: %v", runtime.name(), purpose, err)
			}
		}
		version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime.reply))
		if err != nil || version != runtime.identity {
			t.Fatalf("%s exact protocol tuple differs: %v %+v", runtime.name(), err, version)
		}
	}
}

// The calls the producer and fleets sign keep runtime500's and runtime499's
// indices, and the signed-extension list is runtime500's: CheckPqBinding, zero
// bytes both ways, directly before CheckMetadataHash.
func TestRuntime502ConsumedCallsAndSignedExtensionsMatchRuntime500(t *testing.T) {
	names := func(metadata *types.Metadata) []string {
		out := []string{}
		for _, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
			out = append(out, string(extension.Identifier))
		}
		return out
	}
	metadata499, metadata500 := runtime499TestMetadata(t), runtime500TestMetadata(t)
	for _, runtime := range runtime502TestRuntimes {
		metadata := runtime.metadata(t)
		for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
			index499, err499 := metadata499.FindCallIndex(call)
			index500, err500 := metadata500.FindCallIndex(call)
			index, err := metadata.FindCallIndex(call)
			if err499 != nil || err500 != nil || err != nil || index != index500 || index != index499 {
				t.Fatalf("%s %s index differs: 499 %+v, 500 %+v, now %+v (%v)", runtime.name(), call, index499, index500, index, err)
			}
		}
		if before, after := names(metadata500), names(metadata); len(after) != 14 || !slices.Equal(after, before) || after[12] != "CheckPqBinding" || after[13] != "CheckMetadataHash" {
			t.Fatalf("%s signed extensions %v are not runtime500's %v", runtime.name(), after, before)
		}
	}
}

// Binds a synthetic exact authentication of the schema and API declaration, at
// the transaction version the runtime declares.
func runtime502TestSourceFixture(t *testing.T, runtime runtime502TestRuntime) (*sourceRuntimeCapabilityTestFixture, AuthenticatedRuntimeArtifact) {
	t.Helper()
	fixture := newSourceRuntimeCapabilityTestFixture(t)
	fixture.metadata = runtime.metadata(t)
	fixture.identity.Version = runtime.identity
	client := fixture.chain.API.Client.(*runtimeIdentityTestClient)
	original := client.callContext
	client.callContext = func(ctx context.Context, result any, method string, args ...any) error {
		if err := original(ctx, result, method, args...); err != nil {
			return err
		}
		if method == "state_getRuntimeVersion" {
			*result.(*json.RawMessage) = json.RawMessage(runtime.reply)
		}
		return ctx.Err()
	}
	artifact := fixture.bind(t)
	if artifact.MetadataHash != runtime.hash || artifact.Version != runtime.identity {
		t.Fatalf("exact authenticated %s artifact differs from the reviewed schema", runtime.name())
	}
	return fixture, artifact
}

// Exact synthetic artifact authentication reaches the public staging capability
// check with the 501 and 502 metadata and API4 declarations before signing can
// bind, and the bound signing view carries transaction version 3.
func TestRuntime502ValidatorProducerCapability(t *testing.T) {
	for _, runtime := range runtime502TestRuntimes {
		fixture, artifact := runtime502TestSourceFixture(t, runtime)
		if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err == nil {
			t.Fatalf("%s read-only artifact authentication granted producer signing capability", runtime.name())
		}
		if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
			t.Fatalf("%s staging capability refused the exact authenticated artifact: %v", runtime.name(), err)
		}
		if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
			t.Fatalf("%s producer capability could not bind: %v", runtime.name(), err)
		}
		if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
			t.Fatalf("%s signing view lost its exact purpose proof: %v", runtime.name(), err)
		}
		if uint32(fixture.chain.Runtime.SpecVersion) != runtime.identity.SpecVersion || fixture.chain.Runtime.TransactionVersion != 3 {
			t.Fatalf("%s signing view binds %d/%d", runtime.name(), fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
		}
	}
}

// The production source write, end to end on the 501 and 502 schemas: the
// metadata builds the atomic batch, the real signer signs it with the bound
// runtime's versions through the CheckPqBinding mutator, and the independent
// fixed encoding reproduces the payload and verifies the signature. The
// payload differs from a reviewed transaction-version-1 payload of the same
// attempt only in its signed spec and transaction version u32s. A signature
// made at transaction version 2 or 1 does not verify, and the signed spec keeps
// a submission from passing as another runtime's.
func TestRuntime502SourceSubmissionSignsTransactionVersion3(t *testing.T) {
	for _, runtime := range runtime502TestRuntimes {
		for _, mecid := range []*uint8{nil, new(uint8)} {
			fixture, _ := runtime502TestSourceFixture(t, runtime)
			prepared, key := sourcePreparedTest(t)
			prepared.Mecid = mecid
			prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = runtime.identity.SpecVersion, 3
			prepared.SourceCommitment.GenesisHash = fixture.chain.GenesisHash.Hex()
			ciphertext, err := codec.HexDecodeString(prepared.CiphertextHex)
			if err != nil {
				t.Fatal(err)
			}
			call, err := fixture.chain.newSourceCommitmentBatchCall(prepared.Netuid, mecid, types.Hash{9}, ciphertext, prepared.RevealRound, prepared.CommitRevealVersion)
			if err != nil {
				t.Fatalf("%s source capability refused the exact authenticated view: %v", runtime.name(), err)
			}
			sign := func(transactionVersion types.U32) {
				t.Helper()
				view := *fixture.chain
				version := *fixture.chain.Runtime
				version.TransactionVersion = transactionVersion
				view.Runtime = &version
				ext, err := view.NewSignedExtrinsic(key, call, prepared.AccountNonce)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := codec.Encode(*ext)
				if err != nil {
					t.Fatal(err)
				}
				hash := blake2b.Sum256(raw)
				prepared.ExtrinsicHex, prepared.ExtrinsicHash = codec.HexEncodeToString(raw), types.Hash(hash).Hex()
			}
			sign(3)
			if err := fixture.chain.ValidatePreparedSource(prepared); err != nil {
				t.Fatalf("%s metadata changes the fixed source encoding: %v", runtime.name(), err)
			}
			if _, err := prepared.Validate(); err != nil {
				t.Fatalf("%s signer did not sign the transaction-version-3 payload: %v", runtime.name(), err)
			}
			_, _, payload, err := preparedSourceEncoding(prepared)
			if err != nil {
				t.Fatal(err)
			}
			_, _, oldPayload, err := preparedSourceEncoding(sourceRuntime455PreparedTest(t, 461, mecid))
			if err != nil {
				t.Fatal(err)
			}
			versions := len(payload) - 4*2 - 32*2 - 1
			if len(payload) != len(oldPayload) || !bytes.Equal(payload[:versions], oldPayload[:versions]) ||
				!bytes.Equal(payload[versions:versions+8], []byte{runtime.specLow, runtime.specHigh, 0, 0, 3, 0, 0, 0}) || !bytes.Equal(payload[versions+8:], oldPayload[versions+8:]) {
				t.Fatalf("%s payload changes more than its signed versions: %x", runtime.name(), payload[versions:versions+8])
			}
			for _, stale := range []types.U32{2, 1} {
				sign(stale)
				if _, err := prepared.Validate(); err == nil {
					t.Fatalf("a transaction-version-%d signature verified as a %s submission", stale, runtime.name())
				}
			}
			sign(3)
			for _, relabel := range []struct{ spec, transaction uint32 }{
				{runtime.identity.SpecVersion, 1}, {runtime.identity.SpecVersion, 2}, {runtime.identity.SpecVersion, 4}, {509, 3}, {500, 3}, {501, 3}, {502, 3}, {499, 2},
			} {
				if relabel.spec == runtime.identity.SpecVersion && relabel.transaction == 3 {
					continue
				}
				changed := *prepared
				source := *prepared.SourceCommitment
				source.RuntimeSpec, source.TransactionVersion = relabel.spec, relabel.transaction
				changed.SourceCommitment = &source
				if _, err := changed.Validate(); err == nil {
					t.Fatalf("%s submission was accepted as %d/%d", runtime.name(), relabel.spec, relabel.transaction)
				}
			}
		}
	}
}

// Only the exact reviewed identities' raised transaction version is a fixed
// source encoding; their neighbours stay unsupported before any signature
// check, and the earlier reviewed ones stay supported.
func TestRuntime502SourceEncodingAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{501, 3, true}, {502, 3, true}, {500, 3, true}, {499, 2, true}, {498, 2, true}, {502, 1, true}, {467, 1, true},
		{501, 2, false}, {501, 4, false}, {502, 2, false}, {502, 4, false}, {509, 3, false}, {506, 2, false}, {0, 1, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The real 473 anchor admits runtime501 and runtime502, at transaction version
// 3 and the version4 API declaration, as exact successors; the unreviewed 509,
// either at transaction version 2 or 4 or state version 2, either at another
// API declaration and 497 at version4 are refused. Before this review the
// anchor refused both as "not a successor".
func TestRuntime502IsAnAdmittedSuccessorAtTransactionVersion3(t *testing.T) {
	for _, runtime := range runtime502TestRuntimes {
		raw := runtime.metadataBytes(t)
		successor := RuntimeArtifactIdentity{Version: runtime.identity, CodeHash: runtime.code, MetadataHash: runtime.hash}
		spec := runtime.identity.SpecVersion
		for _, test := range []struct {
			name    string
			version RuntimeVersionIdentity
			api     int
			want    string
		}{
			{name: runtime.name(), version: runtime.identity, api: 4},
			{name: "spec509", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
			{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: spec, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
			{name: "transaction4", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: spec, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "not a successor"},
			{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: spec, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
			{name: "api3", version: runtime.identity, api: 3, want: "is not an admitted successor"},
			{name: "api5", version: runtime.identity, api: 5, want: "is not an admitted successor"},
			{name: "runtime497-api4", version: runtime497TestIdentity, api: 4, want: "version4 requires the reviewed node-subtensor/498/2/1 or node-subtensor/499/2/1 or node-subtensor/500/3/1 or node-subtensor/501/3/1 or node-subtensor/502/3/1 or node-subtensor/503/3/1 or node-subtensor/504/3/1 or node-subtensor/505/3/1 or node-subtensor/506/3/1 or node-subtensor/507/3/1 or node-subtensor/508/3/1 tuple"},
		} {
			t.Run(runtime.name()+"/"+test.name, func(t *testing.T) {
				fixture := newRuntimeSuccessionTestFixture(t)
				identity := successor
				identity.Version = test.version
				fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, test.api), code: successor.CodeHash, metadata: fmt.Sprintf("0x%x", raw)}
				fixture.enable(t, runtimeSuccession473)
				artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
				if test.want != "" {
					if err == nil || !strings.Contains(err.Error(), test.want) || len(fixture.admitted) != 0 {
						t.Fatalf("%s was not refused with %q: %v", test.name, test.want, err)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s is not an admitted successor of the approved anchor: %v", runtime.name(), err)
				}
				approved, ok := artifact.RuntimeSuccessorOf()
				if !ok || approved != runtimeSuccession473 || (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor ||
					len(fixture.admitted) != 1 || fixture.admitted[0].Artifact != successor {
					t.Fatalf("%s successor lost its exact identity or anchor: %+v", runtime.name(), artifact)
				}
				view := *fixture.chain
				if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
					t.Fatalf("%s successor could not bind the producer signing view: %v", runtime.name(), err)
				}
				if err := view.ValidateValidatorProducerRuntimeSuccessor(runtimeSuccession473); err != nil {
					t.Fatal(err)
				}
				if uint32(view.Runtime.SpecVersion) != spec || view.Runtime.TransactionVersion != 3 {
					t.Fatalf("%s successor view signs %d/%d", runtime.name(), view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
				}
			})
		}
	}
}

// The stake and schedule readers accept the reviewed raised transaction
// version with its version4 declaration and nothing next to it, and keep
// accepting the earlier reviewed runtimes.
func TestRuntime502StakeReadAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{version: runtime502TestIdentity, api: 4},
		{version: runtime501TestIdentity, api: 4},
		{version: runtime500TestIdentity, api: 4},
		{version: runtime499TestIdentity, api: 4},
		{version: runtime502TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: runtime501TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: runtime497TestIdentity, api: 4, want: "version4 requires the reviewed"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
	} {
		fixture := newValidatorStakeCapabilityTestFixture(t)
		identity := fixture.stake.identity
		identity.version = test.version
		identity.allowed[0].Version = test.version
		fixture.apiVersions = json.RawMessage(fmt.Sprintf(`[["0x8375104b299b74c5",%d]]`, test.api))
		fixture.publish(t)
		_, err := fixture.stake.read()
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Fatalf("stake read at %+v with API%d: %v", test.version, test.api, err)
		}
	}
}
