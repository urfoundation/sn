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

// Fixture digests and byte count name immutable protocol evidence: Finney's
// state_getMetadata at block 9679903, the first block whose state runs
// subtensor v499. Block 9679902 still gives runtime498's metadata
// (runtime498_metadata_test.go) byte for byte.
const runtime499TestMetadataSize = 413082
const runtime499TestMetadataSha256 = "53a8711bef00dc0def175e936b1d75b6f6c17d33dfa15b454d24a0ac75598b22"
const runtime499TestMetadataHash = "0xd1b08ab87bedcdc2e7a17eb582b245db9bc646e9f3f766d8cec9363010e1d23d"

// The state_getStorageHash of :code from block 9679903: the BLAKE2b-256 of
// subtensor v499's released srtool Wasm (SHA-256 29332236).
const runtime499TestCodeHash = "0x394fd5613fb6a726d1c9814e71db722921d5ecffc91bc815a0e8cfbf28a5789c"

var runtime499TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1}

// One bounded gzip member must match both independent content digests.
func runtime499TestMetadataBytes(t *testing.T) []byte {
	t.Helper()
	encoded, err := os.ReadFile("testdata/runtime499-metadata.scale.gz.base64")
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
	raw, readErr := io.ReadAll(io.LimitReader(reader, runtime499TestMetadataSize+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != runtime499TestMetadataSize || input.Len() != 0 {
		t.Fatalf("bounded runtime499 metadata member differs: read=%v close=%v bytes=%d trailing=%d", readErr, closeErr, len(raw), input.Len())
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != runtime499TestMetadataSha256 {
		t.Fatal("runtime499 fixture SHA256 differs")
	}
	return raw
}

func runtime499TestMetadata(t *testing.T) *types.Metadata {
	t.Helper()
	metadata, hash, err := DecodeRuntimeMetadata(fmt.Sprintf("0x%x", runtime499TestMetadataBytes(t)))
	if err != nil || hash != runtime499TestMetadataHash {
		t.Fatalf("runtime499 normal metadata decoder/pin: %v %s", err, hash)
	}
	return metadata
}

// Runtime499 changes runtime498's schema in exactly the reviewed items: it
// removes none, appends the disassociate_hotkey call, its event, its error and
// the HotkeyDisassociatedAt storage, and moves the System Version constant.
// Everything else, every signed extension included, keeps its 498 encoding.
func TestRuntime499SchemaDiffersFromRuntime498OnlyInReviewedItems(t *testing.T) {
	schema498, schema499 := runtime498TestSchema(t, runtime498TestMetadata(t)), runtime498TestSchema(t, runtime499TestMetadata(t))
	if len(schema498) < 1800 {
		t.Fatalf("schema census is too small to be whole: %d items", len(schema498))
	}
	added, removed, changed := []string{}, []string{}, []string{}
	for key, value := range schema499 {
		if before, exists := schema498[key]; !exists {
			added = append(added, key)
		} else if before != value {
			changed = append(changed, key)
		}
	}
	for key := range schema498 {
		if _, exists := schema499[key]; !exists {
			removed = append(removed, key)
		}
	}
	slices.Sort(added)
	slices.Sort(changed)
	if len(removed) != 0 {
		t.Fatalf("runtime499 removes %v", removed)
	}
	if want := []string{
		"call/SubtensorModule.disassociate_hotkey", "error/SubtensorModule.HotkeyStillInUse",
		"event/SubtensorModule.HotkeyDisassociated", "storage/SubtensorModule.HotkeyDisassociatedAt",
	}; !slices.Equal(added, want) {
		t.Fatalf("runtime499 adds %v, not the reviewed %v", added, want)
	}
	if want := []string{"constant/System.Version"}; !slices.Equal(changed, want) {
		t.Fatalf("runtime499 changes %v, not the reviewed %v", changed, want)
	}
	// The appended call, event and error follow runtime498's last indices.
	for key, index := range map[string]string{
		"call/SubtensorModule.disassociate_hotkey": "[7,178,", "event/SubtensorModule.HotkeyDisassociated": "[7,176,", "error/SubtensorModule.HotkeyStillInUse": "[7,210,",
	} {
		if !strings.HasPrefix(schema499[key], index) {
			t.Fatalf("%s is %s, not at %s", key, schema499[key], index)
		}
		for other, value := range schema498 {
			if strings.HasPrefix(other, key[:strings.Index(key, ".")]) && strings.HasPrefix(value, index) {
				t.Fatalf("%s takes the index of runtime498's %s", key, other)
			}
		}
	}
}

// The System Version constant holds the declared identity: 499/2 with the
// same 26 APIs as the version reply.
func TestRuntime499SystemVersionConstantMatchesDeclaration(t *testing.T) {
	value, err := runtime499TestMetadata(t).FindConstantValue("System", "Version")
	if err != nil {
		t.Fatal(err)
	}
	var declared struct {
		Apis [][2]json.RawMessage `json:"apis"`
	}
	if err := json.Unmarshal([]byte(runtime499TestVersionReply), &declared); err != nil {
		t.Fatal(err)
	}
	offset := 0
	for range 2 {
		if offset >= len(value) || value[offset]&3 != 0 {
			t.Fatal("System Version constant does not start with two short texts")
		}
		offset += 1 + int(value[offset]>>2)
	}
	if offset+13 > len(value) || binary.LittleEndian.Uint32(value[offset+4:]) != 499 || int(value[offset+12])>>2 != len(declared.Apis) {
		t.Fatalf("System Version constant is not runtime499's with %d APIs", len(declared.Apis))
	}
	offset += 13
	for _, api := range declared.Apis {
		if offset+12 > len(value) || fmt.Sprintf(`"0x%x"`, value[offset:offset+8]) != string(api[0]) || fmt.Sprint(binary.LittleEndian.Uint32(value[offset+8:])) != string(api[1]) {
			t.Fatalf("System Version constant declares %x, not %s at version %s", value[offset:offset+12], api[0], api[1])
		}
		offset += 12
	}
	if offset+5 != len(value) || binary.LittleEndian.Uint32(value[offset:]) != 2 || value[offset+4] != 1 {
		t.Fatalf("System Version constant ends %x, not transaction version 2 and state version 1", value[offset:])
	}
}

// All consumed producer and fleet shapes use their existing production checks,
// signed extensions included.
func TestRuntime499ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime499TestMetadata(t)
	if err := ValidateProvisionalRuntimeMetadata(metadata); err != nil {
		t.Fatal("runtime499 CRv4 interface differs", err)
	}
	if err := validateValidatorProducerMetadata(metadata); err != nil {
		t.Fatal("runtime499 producer interface differs", err)
	}
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime499 fleet purpose %v differs: %v", purpose, err)
		}
	}
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime499TestVersionReply))
	if err != nil || version != runtime499TestIdentity {
		t.Fatalf("runtime499 exact protocol tuple differs: %v %+v", err, version)
	}
}

// The calls the producer signs keep runtime498's indices, so 499's unchanged
// transaction version 2 is the encoding 494, 495, 497 and 498 were reviewed at.
func TestRuntime499ConsumedCallIndicesMatchRuntime498(t *testing.T) {
	metadataBefore, metadata499 := runtime498TestMetadata(t), runtime499TestMetadata(t)
	for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
		indexBefore, errBefore := metadataBefore.FindCallIndex(call)
		index499, err499 := metadata499.FindCallIndex(call)
		if errBefore != nil || err499 != nil || indexBefore != index499 {
			t.Fatalf("%s index differs: 498 %+v (%v), 499 %+v (%v)", call, indexBefore, errBefore, index499, err499)
		}
	}
}

// Binds a synthetic exact authentication of the live 499 schema and API
// declaration, at the transaction version the runtime declares.
func runtime499TestSourceFixture(t *testing.T) (*sourceRuntimeCapabilityTestFixture, AuthenticatedRuntimeArtifact) {
	t.Helper()
	fixture := newSourceRuntimeCapabilityTestFixture(t)
	fixture.metadata = runtime499TestMetadata(t)
	fixture.identity.Version = runtime499TestIdentity
	client := fixture.chain.API.Client.(*runtimeIdentityTestClient)
	original := client.callContext
	client.callContext = func(ctx context.Context, result any, method string, args ...any) error {
		if err := original(ctx, result, method, args...); err != nil {
			return err
		}
		if method == "state_getRuntimeVersion" {
			*result.(*json.RawMessage) = json.RawMessage(runtime499TestVersionReply)
		}
		return ctx.Err()
	}
	artifact := fixture.bind(t)
	if artifact.MetadataHash != runtime499TestMetadataHash || artifact.Version != runtime499TestIdentity {
		t.Fatal("exact authenticated runtime499 artifact differs from the live schema")
	}
	return fixture, artifact
}

// Exact synthetic artifact authentication reaches the public staging capability
// check with the live metadata and API4 declaration before signing can bind,
// and the bound signing view carries transaction version 2.
func TestRuntime499ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime499TestSourceFixture(t)
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err == nil {
		t.Fatal("read-only artifact authentication granted producer signing capability")
	}
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatal("runtime499 staging capability refused the exact authenticated artifact", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatal("runtime499 producer capability could not bind", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatal("runtime499 signing view lost its exact purpose proof", err)
	}
	if fixture.chain.Runtime.SpecVersion != 499 || fixture.chain.Runtime.TransactionVersion != 2 {
		t.Fatalf("runtime499 signing view binds %d/%d, not the authenticated 499/2", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The production source write, end to end on the live 499 schema: the
// metadata builds the atomic batch, the real signer signs it with the bound
// runtime's versions, and the independent fixed encoding (the bytes the chain
// verifies: call, extra, then spec, transaction version, genesis, era birth and
// the absent metadata hash) reproduces the payload and verifies the signature.
// A signature made at transaction version 1 does not verify for runtime499, and
// the signed spec keeps a runtime499 submission from passing as runtime498's.
func TestRuntime499SourceSubmissionSignsTransactionVersion2(t *testing.T) {
	for _, mecid := range []*uint8{nil, new(uint8)} {
		fixture, _ := runtime499TestSourceFixture(t)
		prepared, key := sourcePreparedTest(t)
		prepared.Mecid = mecid
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = 499, 2
		prepared.SourceCommitment.GenesisHash = fixture.chain.GenesisHash.Hex()
		ciphertext, err := codec.HexDecodeString(prepared.CiphertextHex)
		if err != nil {
			t.Fatal(err)
		}
		call, err := fixture.chain.newSourceCommitmentBatchCall(prepared.Netuid, mecid, types.Hash{9}, ciphertext, prepared.RevealRound, prepared.CommitRevealVersion)
		if err != nil {
			t.Fatal("runtime499 source capability refused the exact authenticated view", err)
		}
		sign := func(transactionVersion types.U32) {
			t.Helper()
			view := *fixture.chain
			runtime := *fixture.chain.Runtime
			runtime.TransactionVersion = transactionVersion
			view.Runtime = &runtime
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
		sign(2)
		if err := fixture.chain.ValidatePreparedSource(prepared); err != nil {
			t.Fatal("runtime499 metadata changes the fixed source encoding", err)
		}
		if _, err := prepared.Validate(); err != nil {
			t.Fatal("runtime499 signer did not sign the transaction-version-2 payload", err)
		}
		_, _, payload, err := preparedSourceEncoding(prepared)
		if err != nil {
			t.Fatal(err)
		}
		_, _, oldPayload, err := preparedSourceEncoding(sourceRuntime455PreparedTest(t, 461, mecid))
		if err != nil {
			t.Fatal(err)
		}
		// Only the signed spec and transaction version u32s differ from a reviewed
		// transaction-version-1 payload of the same attempt.
		versions := len(payload) - 4*2 - 32*2 - 1
		if len(payload) != len(oldPayload) || !bytes.Equal(payload[:versions], oldPayload[:versions]) ||
			!bytes.Equal(payload[versions:versions+8], []byte{0xf3, 0x01, 0, 0, 2, 0, 0, 0}) || !bytes.Equal(payload[versions+8:], oldPayload[versions+8:]) {
			t.Fatalf("runtime499 payload changes more than its signed versions: %x", payload[versions:versions+8])
		}
		sign(1)
		if _, err := prepared.Validate(); err == nil {
			t.Fatal("a transaction-version-1 signature verified as a runtime499 submission")
		}
		sign(2)
		for _, relabel := range []struct{ spec, transaction uint32 }{{499, 1}, {499, 3}, {500, 2}, {498, 2}, {497, 2}, {496, 2}, {495, 2}, {494, 2}} {
			changed := *prepared
			source := *prepared.SourceCommitment
			source.RuntimeSpec, source.TransactionVersion = relabel.spec, relabel.transaction
			changed.SourceCommitment = &source
			if _, err := changed.Validate(); err == nil {
				t.Fatalf("runtime499 submission was accepted as %d/%d", relabel.spec, relabel.transaction)
			}
		}
	}
}

// Only the exact reviewed identities' raised transaction version is a fixed
// source encoding; their neighbours stay unsupported before any signature check.
func TestRuntime499SourceEncodingAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{499, 2, true}, {498, 2, true}, {497, 2, true}, {495, 2, true}, {494, 2, true}, {499, 1, true}, {467, 1, true}, {499, 3, false}, {496, 2, false}, {500, 2, false}, {0, 1, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The real 473 anchor admits the live runtime499, at transaction version 2 and
// the version4 API declaration, as its own exact successor; the never-enacted
// 496, the next spec, identities with a raised version, 499 at another API
// declaration and 497 at version4 are refused. Before this review the anchor
// refused 499 as "not a successor".
func TestRuntime499IsAnAdmittedSuccessorAtTransactionVersion2(t *testing.T) {
	raw := runtime499TestMetadataBytes(t)
	successor := RuntimeArtifactIdentity{Version: runtime499TestIdentity, CodeHash: runtime499TestCodeHash, MetadataHash: runtime499TestMetadataHash}
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "runtime499", version: runtime499TestIdentity, api: 4},
		{name: "spec496", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 496, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "spec500", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction3", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime499TestIdentity, api: 3, want: "is not an admitted successor"},
		{name: "api5", version: runtime499TestIdentity, api: 5, want: "is not an admitted successor"},
		{name: "runtime497-api4", version: runtime497TestIdentity, api: 4, want: "version4 requires the reviewed node-subtensor/498/2/1 or node-subtensor/499/2/1 or node-subtensor/500/3/1 or node-subtensor/501/3/1 or node-subtensor/502/3/1 or node-subtensor/503/3/1 or node-subtensor/504/3/1 or node-subtensor/505/3/1 or node-subtensor/506/3/1 or node-subtensor/507/3/1 or node-subtensor/508/3/1 tuple"},
	} {
		t.Run(test.name, func(t *testing.T) {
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
				t.Fatal("runtime499 is not an admitted successor of the approved anchor", err)
			}
			approved, ok := artifact.RuntimeSuccessorOf()
			if !ok || approved != runtimeSuccession473 || (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor ||
				len(fixture.admitted) != 1 || fixture.admitted[0].Artifact != successor {
				t.Fatalf("runtime499 successor lost its exact identity or anchor: %+v", artifact)
			}
			view := *fixture.chain
			if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
				t.Fatal("runtime499 successor could not bind the producer signing view", err)
			}
			if err := view.ValidateValidatorProducerRuntimeSuccessor(runtimeSuccession473); err != nil {
				t.Fatal(err)
			}
			if view.Runtime.SpecVersion != 499 || view.Runtime.TransactionVersion != 2 {
				t.Fatalf("runtime499 successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
			}
		})
	}
}

// The stake and schedule readers accept the reviewed raised transaction
// version with its version4 declaration and nothing next to it.
func TestRuntime499StakeReadAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{version: runtime499TestIdentity, api: 4},
		{version: runtime498TestIdentity, api: 4},
		{version: runtime497TestIdentity, api: 3},
		{version: runtime499TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: runtime497TestIdentity, api: 4, want: "version4 requires the reviewed"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 496, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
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
