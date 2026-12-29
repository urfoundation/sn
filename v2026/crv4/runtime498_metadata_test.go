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

// Fixture digests and byte count name immutable protocol evidence: the
// Metadata_metadata of subtensor v498's released srtool Wasm, executed offline
// before the runtime was enacted. It reads no storage, and the same execution
// of v497's released Wasm gives Finney's state_getMetadata at block 9587045
// (runtime497_metadata_test.go) byte for byte.
const runtime498TestMetadataSize = 412195
const runtime498TestMetadataSha256 = "119aa43beb044dd758daf0630d8d301ab266170b2ae3d558b46f24e2cb16c8c6"
const runtime498TestMetadataHash = "0xe3648787aefc118777ec623e31f42709a28eb9542d839026042f93067bab23eb"

// The state_getStorageHash of :code once that Wasm (SHA-256 7521dae3) runs: its
// BLAKE2b-256, which the release's srtool digest also records.
const runtime498TestCodeHash = "0x40d46b2ecf0242659b043822302ba9a9932ef7839bf65ef349706747c911121d"

var runtime498TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1}

// One bounded gzip member must match both independent content digests.
func runtime498TestMetadataBytes(t *testing.T) []byte {
	t.Helper()
	encoded, err := os.ReadFile("testdata/runtime498-metadata.scale.gz.base64")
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
	raw, readErr := io.ReadAll(io.LimitReader(reader, runtime498TestMetadataSize+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != runtime498TestMetadataSize || input.Len() != 0 {
		t.Fatalf("bounded runtime498 metadata member differs: read=%v close=%v bytes=%d trailing=%d", readErr, closeErr, len(raw), input.Len())
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != runtime498TestMetadataSha256 {
		t.Fatal("runtime498 fixture SHA256 differs")
	}
	return raw
}

func runtime498TestMetadata(t *testing.T) *types.Metadata {
	t.Helper()
	metadata, hash, err := DecodeRuntimeMetadata(fmt.Sprintf("0x%x", runtime498TestMetadataBytes(t)))
	if err != nil || hash != runtime498TestMetadataHash {
		t.Fatalf("runtime498 normal metadata decoder/pin: %v %s", err, hash)
	}
	return metadata
}

// Every item of a schema in the profile's own wire terms: pallet indices,
// storage with its modifier, hashers, key, value and default, every call, event
// and error with its index and fields, every constant with its value, and the
// extrinsic with its signed extensions. Documentation does not participate.
func runtime498TestSchema(t *testing.T, metadata *types.Metadata) map[string]string {
	t.Helper()
	out := map[string]string{}
	shape := func(id types.Si1LookupTypeID) any {
		t.Helper()
		value, err := runtimeProfileType(metadata, id, map[int64]int{})
		if err != nil {
			// A type outside the profile's grammar (a bit sequence) still
			// compares by its definition.
			return fmt.Sprintf("unsupported %+v", metadata.AsMetadataV14.EfficientLookup[id.Int64()].Def)
		}
		return value
	}
	put := func(key string, value any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := out[key]; exists {
			t.Fatalf("schema item %s is duplicated", key)
		}
		out[key] = string(raw)
	}
	for _, pallet := range metadata.AsMetadataV14.Pallets {
		name := string(pallet.Name)
		put("pallet/"+name, uint8(pallet.Index))
		if pallet.HasStorage {
			for _, item := range pallet.Storage.Items {
				var encoding any
				if item.Type.IsPlainType {
					encoding = []any{"plain", shape(item.Type.AsPlainType)}
				} else {
					encoding = []any{"map", item.Type.AsMap.Hashers, shape(item.Type.AsMap.Key), shape(item.Type.AsMap.Value)}
				}
				put("storage/"+name+"."+string(item.Name), []any{string(pallet.Storage.Prefix), item.Modifier, fmt.Sprintf("%x", []byte(item.Fallback)), encoding})
			}
		}
		variants := func(kind string, id types.Si1LookupTypeID) {
			t.Helper()
			item := metadata.AsMetadataV14.EfficientLookup[id.Int64()]
			if item == nil || !item.Def.IsVariant {
				t.Fatalf("%s %s is not a variant type", name, kind)
			}
			for _, variant := range item.Def.Variant.Variants {
				fields := []any{}
				for _, field := range variant.Fields {
					fields = append(fields, []any{field.HasName, string(field.Name), shape(field.Type)})
				}
				put(kind+"/"+name+"."+string(variant.Name), []any{uint8(pallet.Index), uint8(variant.Index), fields})
			}
		}
		if pallet.HasCalls {
			variants("call", pallet.Calls.Type)
		}
		if pallet.HasEvents {
			variants("event", pallet.Events.Type)
		}
		if pallet.HasErrors {
			variants("error", pallet.Errors.Type)
		}
		for _, constant := range pallet.Constants {
			put("constant/"+name+"."+string(constant.Name), []any{shape(constant.Type), fmt.Sprintf("%x", []byte(constant.Value))})
		}
	}
	extensions := []any{}
	for _, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
		extensions = append(extensions, []any{string(extension.Identifier), shape(extension.Type), shape(extension.AdditionalSigned)})
	}
	put("extrinsic", []any{uint8(metadata.AsMetadataV14.Extrinsic.Version), extensions})
	return out
}

// Runtime498 changes runtime497's schema in exactly the reviewed items: it
// removes none, appends the gamma calls, events and storage, gives AdminUtils'
// PrecompileEnum its last variant in the three items that carry it, and moves
// the System Version constant. Everything else, every signed extension
// included, keeps its 497 encoding.
func TestRuntime498SchemaDiffersFromRuntime497OnlyInReviewedItems(t *testing.T) {
	schema497, schema498 := runtime498TestSchema(t, runtime497TestMetadata(t)), runtime498TestSchema(t, runtime498TestMetadata(t))
	if len(schema497) < 1800 {
		t.Fatalf("schema census is too small to be whole: %d items", len(schema497))
	}
	added, removed, changed := []string{}, []string{}, []string{}
	for key, value := range schema498 {
		if before, exists := schema497[key]; !exists {
			added = append(added, key)
		} else if before != value {
			changed = append(changed, key)
		}
	}
	for key := range schema497 {
		if _, exists := schema498[key]; !exists {
			removed = append(removed, key)
		}
	}
	slices.Sort(added)
	slices.Sort(changed)
	if len(removed) != 0 {
		t.Fatalf("runtime498 removes %v", removed)
	}
	if want := []string{
		"call/SubtensorModule.deposit_gamma", "call/SubtensorModule.transfer_gamma", "call/SubtensorModule.withdraw_gamma",
		"event/SubtensorModule.GammaDeposited", "event/SubtensorModule.GammaTransferred", "event/SubtensorModule.GammaWithdrawn",
		"storage/SubtensorModule.GammaBalances",
	}; !slices.Equal(added, want) {
		t.Fatalf("runtime498 adds %v, not the reviewed %v", added, want)
	}
	if want := []string{
		"call/AdminUtils.sudo_toggle_evm_precompile", "constant/System.Version", "event/AdminUtils.PrecompileUpdated", "storage/AdminUtils.PrecompileEnable",
	}; !slices.Equal(changed, want) {
		t.Fatalf("runtime498 changes %v, not the reviewed %v", changed, want)
	}
	// The three PrecompileEnum items change by one appended variant.
	const before, after = `["PrecompileRegistry",17,[]]]`, `["PrecompileRegistry",17,[]],["Gamma",18,[]]]`
	for _, key := range changed {
		if key == "constant/System.Version" {
			continue
		}
		if strings.Count(schema497[key], before) != 1 || strings.Replace(schema497[key], before, after, 1) != schema498[key] {
			t.Fatalf("%s changes more than its appended variant:\n%s\n%s", key, schema497[key], schema498[key])
		}
	}
	// The appended calls and events follow runtime497's last indices.
	for key, index := range map[string]string{
		"call/SubtensorModule.deposit_gamma": "[7,175,", "call/SubtensorModule.withdraw_gamma": "[7,176,", "call/SubtensorModule.transfer_gamma": "[7,177,",
		"event/SubtensorModule.GammaDeposited": "[7,173,", "event/SubtensorModule.GammaWithdrawn": "[7,174,", "event/SubtensorModule.GammaTransferred": "[7,175,",
	} {
		if !strings.HasPrefix(schema498[key], index) {
			t.Fatalf("%s is %s, not at %s", key, schema498[key], index)
		}
		for other, value := range schema497 {
			if strings.HasPrefix(other, key[:strings.Index(key, ".")]) && strings.HasPrefix(value, index) {
				t.Fatalf("%s takes the index of runtime497's %s", key, other)
			}
		}
	}
}

// The System Version constant holds the declared identity: 498/2 with the
// same 26 APIs as the version reply.
func TestRuntime498SystemVersionConstantMatchesDeclaration(t *testing.T) {
	value, err := runtime498TestMetadata(t).FindConstantValue("System", "Version")
	if err != nil {
		t.Fatal(err)
	}
	var declared struct {
		Apis [][2]json.RawMessage `json:"apis"`
	}
	if err := json.Unmarshal([]byte(runtime498TestVersionReply), &declared); err != nil {
		t.Fatal(err)
	}
	offset := 0
	for range 2 {
		if offset >= len(value) || value[offset]&3 != 0 {
			t.Fatal("System Version constant does not start with two short texts")
		}
		offset += 1 + int(value[offset]>>2)
	}
	if offset+13 > len(value) || binary.LittleEndian.Uint32(value[offset+4:]) != 498 || int(value[offset+12])>>2 != len(declared.Apis) {
		t.Fatalf("System Version constant is not runtime498's with %d APIs", len(declared.Apis))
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
func TestRuntime498ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime498TestMetadata(t)
	if err := ValidateProvisionalRuntimeMetadata(metadata); err != nil {
		t.Fatal("runtime498 CRv4 interface differs", err)
	}
	if err := validateValidatorProducerMetadata(metadata); err != nil {
		t.Fatal("runtime498 producer interface differs", err)
	}
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime498 fleet purpose %v differs: %v", purpose, err)
		}
	}
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime498TestVersionReply))
	if err != nil || version != runtime498TestIdentity {
		t.Fatalf("runtime498 exact protocol tuple differs: %v %+v", err, version)
	}
}

// The calls the producer signs keep runtime497's indices, so 498's unchanged
// transaction version 2 is the encoding 494, 495 and 497 were reviewed at.
func TestRuntime498ConsumedCallIndicesMatchRuntime497(t *testing.T) {
	metadataBefore, metadata498 := runtime497TestMetadata(t), runtime498TestMetadata(t)
	for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
		indexBefore, errBefore := metadataBefore.FindCallIndex(call)
		index498, err498 := metadata498.FindCallIndex(call)
		if errBefore != nil || err498 != nil || indexBefore != index498 {
			t.Fatalf("%s index differs: 497 %+v (%v), 498 %+v (%v)", call, indexBefore, errBefore, index498, err498)
		}
	}
}

// Binds a synthetic exact authentication of the released 498 schema and API
// declaration, at the transaction version the runtime declares.
func runtime498TestSourceFixture(t *testing.T) (*sourceRuntimeCapabilityTestFixture, AuthenticatedRuntimeArtifact) {
	t.Helper()
	fixture := newSourceRuntimeCapabilityTestFixture(t)
	fixture.metadata = runtime498TestMetadata(t)
	fixture.identity.Version = runtime498TestIdentity
	client := fixture.chain.API.Client.(*runtimeIdentityTestClient)
	original := client.callContext
	client.callContext = func(ctx context.Context, result any, method string, args ...any) error {
		if err := original(ctx, result, method, args...); err != nil {
			return err
		}
		if method == "state_getRuntimeVersion" {
			*result.(*json.RawMessage) = json.RawMessage(runtime498TestVersionReply)
		}
		return ctx.Err()
	}
	artifact := fixture.bind(t)
	if artifact.MetadataHash != runtime498TestMetadataHash || artifact.Version != runtime498TestIdentity {
		t.Fatal("exact authenticated runtime498 artifact differs from the released schema")
	}
	return fixture, artifact
}

// Exact synthetic artifact authentication reaches the public staging capability
// check with the released metadata and API4 declaration before signing can
// bind, and the bound signing view carries transaction version 2.
func TestRuntime498ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime498TestSourceFixture(t)
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err == nil {
		t.Fatal("read-only artifact authentication granted producer signing capability")
	}
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatal("runtime498 staging capability refused the exact authenticated artifact", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatal("runtime498 producer capability could not bind", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatal("runtime498 signing view lost its exact purpose proof", err)
	}
	if fixture.chain.Runtime.SpecVersion != 498 || fixture.chain.Runtime.TransactionVersion != 2 {
		t.Fatalf("runtime498 signing view binds %d/%d, not the authenticated 498/2", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The production source write, end to end on the released 498 schema: the
// metadata builds the atomic batch, the real signer signs it with the bound
// runtime's versions, and the independent fixed encoding (the bytes the chain
// verifies: call, extra, then spec, transaction version, genesis, era birth and
// the absent metadata hash) reproduces the payload and verifies the signature.
// A signature made at transaction version 1 does not verify for runtime498, and
// the signed spec keeps a runtime498 submission from passing as runtime497's.
func TestRuntime498SourceSubmissionSignsTransactionVersion2(t *testing.T) {
	for _, mecid := range []*uint8{nil, new(uint8)} {
		fixture, _ := runtime498TestSourceFixture(t)
		prepared, key := sourcePreparedTest(t)
		prepared.Mecid = mecid
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = 498, 2
		prepared.SourceCommitment.GenesisHash = fixture.chain.GenesisHash.Hex()
		ciphertext, err := codec.HexDecodeString(prepared.CiphertextHex)
		if err != nil {
			t.Fatal(err)
		}
		call, err := fixture.chain.newSourceCommitmentBatchCall(prepared.Netuid, mecid, types.Hash{9}, ciphertext, prepared.RevealRound, prepared.CommitRevealVersion)
		if err != nil {
			t.Fatal("runtime498 source capability refused the exact authenticated view", err)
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
			t.Fatal("runtime498 metadata changes the fixed source encoding", err)
		}
		if _, err := prepared.Validate(); err != nil {
			t.Fatal("runtime498 signer did not sign the transaction-version-2 payload", err)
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
			!bytes.Equal(payload[versions:versions+8], []byte{0xf2, 0x01, 0, 0, 2, 0, 0, 0}) || !bytes.Equal(payload[versions+8:], oldPayload[versions+8:]) {
			t.Fatalf("runtime498 payload changes more than its signed versions: %x", payload[versions:versions+8])
		}
		sign(1)
		if _, err := prepared.Validate(); err == nil {
			t.Fatal("a transaction-version-1 signature verified as a runtime498 submission")
		}
		sign(2)
		for _, relabel := range []struct{ spec, transaction uint32 }{{498, 1}, {498, 3}, {500, 2}, {499, 2}, {497, 2}, {496, 2}, {495, 2}, {494, 2}} {
			changed := *prepared
			source := *prepared.SourceCommitment
			source.RuntimeSpec, source.TransactionVersion = relabel.spec, relabel.transaction
			changed.SourceCommitment = &source
			if _, err := changed.Validate(); err == nil {
				t.Fatalf("runtime498 submission was accepted as %d/%d", relabel.spec, relabel.transaction)
			}
		}
	}
}

// Only the exact reviewed identities' raised transaction version is a fixed
// source encoding; their neighbours stay unsupported before any signature check.
func TestRuntime498SourceEncodingAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{498, 2, true}, {497, 2, true}, {495, 2, true}, {494, 2, true}, {498, 1, true}, {467, 1, true}, {498, 3, false}, {496, 2, false}, {500, 2, false}, {0, 1, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The real 473 anchor admits the released runtime498, at transaction version 2
// and the version4 API declaration, as its own exact successor; the
// never-enacted 496, the next spec, identities with a raised version and 498 at
// the earlier API declaration are refused. Before this review the anchor
// refused 498 as "not a successor".
func TestRuntime498IsAnAdmittedSuccessorAtTransactionVersion2(t *testing.T) {
	raw := runtime498TestMetadataBytes(t)
	successor := RuntimeArtifactIdentity{Version: runtime498TestIdentity, CodeHash: runtime498TestCodeHash, MetadataHash: runtime498TestMetadataHash}
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "runtime498", version: runtime498TestIdentity, api: 4},
		{name: "spec496", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 496, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "spec500", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction3", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime498TestIdentity, api: 3, want: "is not an admitted successor"},
		{name: "api5", version: runtime498TestIdentity, api: 5, want: "is not an admitted successor"},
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
				t.Fatal("runtime498 is not an admitted successor of the approved anchor", err)
			}
			approved, ok := artifact.RuntimeSuccessorOf()
			if !ok || approved != runtimeSuccession473 || (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor ||
				len(fixture.admitted) != 1 || fixture.admitted[0].Artifact != successor {
				t.Fatalf("runtime498 successor lost its exact identity or anchor: %+v", artifact)
			}
			view := *fixture.chain
			if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
				t.Fatal("runtime498 successor could not bind the producer signing view", err)
			}
			if err := view.ValidateValidatorProducerRuntimeSuccessor(runtimeSuccession473); err != nil {
				t.Fatal(err)
			}
			if view.Runtime.SpecVersion != 498 || view.Runtime.TransactionVersion != 2 {
				t.Fatalf("runtime498 successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
			}
		})
	}
}

// The stake and schedule readers accept the reviewed raised transaction
// version with its version4 declaration and nothing next to it.
func TestRuntime498StakeReadAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{version: runtime498TestIdentity, api: 4},
		{version: runtime497TestIdentity, api: 3},
		{version: runtime498TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: runtime497TestIdentity, api: 4, want: "version4 requires the reviewed"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 496, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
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
