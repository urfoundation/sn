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
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/extrinsic"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/extrinsic/extensions"
	"golang.org/x/crypto/blake2b"
)

// Fixture digests and byte count name immutable protocol evidence: the
// Metadata_metadata of subtensor v500's released srtool Wasm (SHA-256 77f2aa32),
// which Finney's state_getMetadata serves once the proposal at block 9687346
// enacts it. The same reading of v499's release Wasm gives runtime499's
// fixture, Finney's own metadata at block 9679903, byte for byte.
const runtime500TestMetadataSize = 433073
const runtime500TestMetadataSha256 = "e5af815bf97a3c12d87f6f91adfbe34ec1726128e36b92edadc6bd4bdeae7acd"
const runtime500TestMetadataHash = "0xf6da4ad0270036af9f33d3367ca2ff155bc59d0a593f49e504b7a567e7d11b16"

// The BLAKE2b-256 of subtensor v500's released srtool Wasm: the :code hash
// Finney reports once the proposal is enacted.
const runtime500TestCodeHash = "0x31d3fbe96013edee4ab51753224548f171fc7e2f9ceca873f7d3d43000f27288"

var runtime500TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 1}

// One bounded gzip member must match both independent content digests.
func runtime500TestMetadataBytes(t *testing.T) []byte {
	t.Helper()
	encoded, err := os.ReadFile("testdata/runtime500-metadata.scale.gz.base64")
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
	raw, readErr := io.ReadAll(io.LimitReader(reader, runtime500TestMetadataSize+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != runtime500TestMetadataSize || input.Len() != 0 {
		t.Fatalf("bounded runtime500 metadata member differs: read=%v close=%v bytes=%d trailing=%d", readErr, closeErr, len(raw), input.Len())
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != runtime500TestMetadataSha256 {
		t.Fatal("runtime500 fixture SHA256 differs")
	}
	return raw
}

func runtime500TestMetadata(t *testing.T) *types.Metadata {
	t.Helper()
	metadata, hash, err := DecodeRuntimeMetadata(fmt.Sprintf("0x%x", runtime500TestMetadataBytes(t)))
	if err != nil || hash != runtime500TestMetadataHash {
		t.Fatalf("runtime500 normal metadata decoder/pin: %v %s", err, hash)
	}
	return metadata
}

// Runtime500 changes runtime499's schema in exactly the reviewed items. It
// removes none. It adds the PqKeys pallet at index 34, the dormant
// post-quantum consensus administration in AdminUtils (the legacy authority
// calls take the indices swap_authorities and schedule_grandpa_change leave),
// and eight more items. It changes the consensus authority types, two drand
// calls that carry the signature type, swap_coldkey (7/71 to 7/200), the event
// index of CommitBurnConfigSet, the System Version constant and the extrinsic
// type, whose signature becomes SubtensorSignature. Nothing consumed is among
// them: TestRuntime500ConsumedMetadataInterfaces checks those shapes.
func TestRuntime500SchemaDiffersFromRuntime499OnlyInReviewedItems(t *testing.T) {
	schema499, schema500 := runtime498TestSchema(t, runtime499TestMetadata(t)), runtime498TestSchema(t, runtime500TestMetadata(t))
	if len(schema499) < 1800 {
		t.Fatalf("schema census is too small to be whole: %d items", len(schema499))
	}
	added, removed, changed := []string{}, []string{}, []string{}
	for key, value := range schema500 {
		if before, exists := schema499[key]; !exists {
			added = append(added, key)
		} else if before != value {
			changed = append(changed, key)
		}
	}
	for key := range schema499 {
		if _, exists := schema500[key]; !exists {
			removed = append(removed, key)
		}
	}
	slices.Sort(added)
	slices.Sort(changed)
	if len(removed) != 0 {
		t.Fatalf("runtime500 removes %v", removed)
	}
	if want := []string{
		"call/AdminUtils.schedule_grandpa_change", "call/AdminUtils.swap_authorities", "call/Drand.set_beacon_config", "call/Drand.write_pulse",
		"call/Grandpa.report_equivocation", "call/Grandpa.report_equivocation_unsigned", "call/SubtensorModule.swap_coldkey", "constant/System.Version",
		"event/AdminUtils.CommitBurnConfigSet", "event/Grandpa.NewAuthorities", "extrinsic", "storage/Aura.Authorities", "storage/Grandpa.Authorities",
		"storage/Grandpa.PendingChange", "storage/MevShield.AuthorKeys",
	}; !slices.Equal(changed, want) {
		t.Fatalf("runtime500 changes %v, not the reviewed %v", changed, want)
	}
	pq, admin, other := []string{}, []string{}, []string{}
	for _, key := range added {
		switch {
		case key == "pallet/PqKeys" || strings.Contains(key, "/PqKeys."):
			pq = append(pq, key)
		case strings.Contains(key, "/AdminUtils."):
			admin = append(admin, key)
		default:
			other = append(other, key)
		}
	}
	if schema500["pallet/PqKeys"] != "34" || len(pq) != 69 {
		t.Fatalf("runtime500 PqKeys pallet is %s with %d items, not index 34 with the reviewed 69", schema500["pallet/PqKeys"], len(pq))
	}
	if want := []string{
		"call/AdminUtils.activate_pq_consensus", "call/AdminUtils.cancel_pq_consensus_activation", "call/AdminUtils.clear_pq_authority_registrations",
		"call/AdminUtils.force_activate_pq_consensus", "call/AdminUtils.register_pq_authority", "call/AdminUtils.remove_pq_authority",
		"call/AdminUtils.schedule_legacy_grandpa_change", "call/AdminUtils.swap_legacy_authorities",
		"error/AdminUtils.DuplicatePqAuthority", "error/AdminUtils.IncompletePqAuthoritySet", "error/AdminUtils.InvalidPqProofOfPossession",
		"error/AdminUtils.PqAuraSlotNotInFuture", "error/AdminUtils.PqConsensusAlreadyActivated", "error/AdminUtils.PqConsensusAuthorityChangeForbidden",
		"error/AdminUtils.PqConsensusChangeAlreadySignaled", "error/AdminUtils.PqGrandpaSetIdOverflow", "error/AdminUtils.PqGrandpaSignalNotInFuture",
		"event/AdminUtils.PqAuthorityRegistered", "event/AdminUtils.PqAuthorityRegistrationsCleared", "event/AdminUtils.PqAuthorityRemoved",
		"event/AdminUtils.PqConsensusActivated", "event/AdminUtils.PqConsensusActivationCancelled", "event/AdminUtils.PqConsensusForceActivated",
		"storage/AdminUtils.AuthorityAccount", "storage/AdminUtils.PendingAuraAccounts", "storage/AdminUtils.PendingGrandpaRotation",
		"storage/AdminUtils.PqAuraFromSlot", "storage/AdminUtils.PqAuthorityRegistrations", "storage/AdminUtils.PqGrandpaFromSetId",
		"storage/AdminUtils.PqPreviousActivation",
	}; !slices.Equal(admin, want) {
		t.Fatalf("runtime500 adds AdminUtils %v, not the reviewed %v", admin, want)
	}
	if want := []string{
		"call/SubtensorModule.associate_pq_evm_key", "constant/HashedAccounts.OffCurveAutoRegister", "error/Crowdloan.FinalizationCallNotAllowed",
		"error/SubtensorModule.NewColdKeyIsSameWithOld", "storage/Aura.PendingAuthorities", "storage/HashedAccounts.DerivedPqVerification",
		"storage/HashedAccounts.StatelessPqAuthorities", "storage/HashedAccounts.VerifiedDerivedPq",
	}; !slices.Equal(other, want) {
		t.Fatalf("runtime500 adds %v, not the reviewed %v", other, want)
	}
	// swap_coldkey leaves 7/71 empty for 7/200; the appended SubtensorModule
	// call and error follow runtime499's last indices.
	for key, index := range map[string]string{
		"call/SubtensorModule.swap_coldkey": "[7,200,", "call/SubtensorModule.associate_pq_evm_key": "[7,179,", "error/SubtensorModule.NewColdKeyIsSameWithOld": "[7,211,",
	} {
		if !strings.HasPrefix(schema500[key], index) {
			t.Fatalf("%s is %s, not at %s", key, schema500[key], index)
		}
	}
	for key, value := range schema500 {
		if strings.HasPrefix(key, "call/SubtensorModule.") && strings.HasPrefix(value, "[7,71,") {
			t.Fatalf("%s takes swap_coldkey's former index 7/71", key)
		}
	}
}

// The System Version constant holds the declared identity: 500/3 with the
// same 28 APIs as the version reply.
func TestRuntime500SystemVersionConstantMatchesDeclaration(t *testing.T) {
	value, err := runtime500TestMetadata(t).FindConstantValue("System", "Version")
	if err != nil {
		t.Fatal(err)
	}
	var declared struct {
		Apis [][2]json.RawMessage `json:"apis"`
	}
	if err := json.Unmarshal([]byte(runtime500TestVersionReply), &declared); err != nil {
		t.Fatal(err)
	}
	offset := 0
	for range 2 {
		if offset >= len(value) || value[offset]&3 != 0 {
			t.Fatal("System Version constant does not start with two short texts")
		}
		offset += 1 + int(value[offset]>>2)
	}
	if offset+13 > len(value) || binary.LittleEndian.Uint32(value[offset+4:]) != 500 || int(value[offset+12])>>2 != len(declared.Apis) {
		t.Fatalf("System Version constant is not runtime500's with %d APIs", len(declared.Apis))
	}
	offset += 13
	for _, api := range declared.Apis {
		if offset+12 > len(value) || fmt.Sprintf(`"0x%x"`, value[offset:offset+8]) != string(api[0]) || fmt.Sprint(binary.LittleEndian.Uint32(value[offset+8:])) != string(api[1]) {
			t.Fatalf("System Version constant declares %x, not %s at version %s", value[offset:offset+12], api[0], api[1])
		}
		offset += 12
	}
	if offset+5 != len(value) || binary.LittleEndian.Uint32(value[offset:]) != 3 || value[offset+4] != 1 {
		t.Fatalf("System Version constant ends %x, not transaction version 3 and state version 1", value[offset:])
	}
}

// All consumed producer and fleet shapes use their existing production checks,
// signed extensions included.
func TestRuntime500ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime500TestMetadata(t)
	if err := ValidateProvisionalRuntimeMetadata(metadata); err != nil {
		t.Fatal("runtime500 CRv4 interface differs", err)
	}
	if err := validateValidatorProducerMetadata(metadata); err != nil {
		t.Fatal("runtime500 producer interface differs", err)
	}
	for _, purpose := range []FleetRuntimePurpose{FleetRegistrationRead, FleetRegistrationWrite, FleetCommitmentRead, FleetCommitmentWrite, FleetDispatchRead, FleetFrontierRead, FleetFrontierWrite} {
		if err := ValidateFleetRuntimeMetadata(metadata, purpose); err != nil {
			t.Fatalf("runtime500 fleet purpose %v differs: %v", purpose, err)
		}
	}
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime500TestVersionReply))
	if err != nil || version != runtime500TestIdentity {
		t.Fatalf("runtime500 exact protocol tuple differs: %v %+v", err, version)
	}
}

// The calls the producer and fleets sign keep runtime499's indices; the
// transaction version moves to 3 only for swap_coldkey, which nothing signs here.
func TestRuntime500ConsumedCallIndicesMatchRuntime499(t *testing.T) {
	metadata499, metadata500 := runtime499TestMetadata(t), runtime500TestMetadata(t)
	for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
		index499, err499 := metadata499.FindCallIndex(call)
		index500, err500 := metadata500.FindCallIndex(call)
		if err499 != nil || err500 != nil || index499 != index500 {
			t.Fatalf("%s index differs: 499 %+v (%v), 500 %+v (%v)", call, index499, err499, index500, err500)
		}
	}
}

// The extension list is runtime499's with CheckPqBinding, zero bytes both ways,
// directly before CheckMetadataHash; the signer has its no-op mutator. Only that
// exact entry leaves the consumed profile: a renamed, moved, duplicated or
// non-empty one still changes it, for every signing purpose.
func TestRuntime500SignedExtensionsAddOnlyTheInertPqBinding(t *testing.T) {
	names := func(metadata *types.Metadata) []string {
		out := []string{}
		for _, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
			out = append(out, string(extension.Identifier))
		}
		return out
	}
	before, after := names(runtime499TestMetadata(t)), names(runtime500TestMetadata(t))
	if want := slices.Insert(slices.Clone(before), len(before)-1, "CheckPqBinding"); len(before) != 13 || !slices.Equal(after, want) || before[12] != "CheckMetadataHash" {
		t.Fatalf("runtime500 signed extensions %v are not runtime499's %v with CheckPqBinding before CheckMetadataHash", after, before)
	}
	if _, ok := extrinsic.PayloadMutatorFns[extensions.SignedExtensionName("CheckPqBinding")]; !ok {
		t.Fatal("the signer cannot build a runtime500 payload: CheckPqBinding has no mutator")
	}
	check := func(metadata *types.Metadata) []error {
		errs := []error{ValidateProvisionalRuntimeMetadata(metadata), validateValidatorProducerMetadata(metadata)}
		for _, purpose := range []FleetRuntimePurpose{FleetRegistrationWrite, FleetCommitmentWrite} {
			errs = append(errs, ValidateFleetRuntimeMetadata(metadata, purpose))
		}
		return errs
	}
	for _, err := range check(runtime500TestMetadata(t)) {
		if err != nil {
			t.Fatal("runtime500's exact extension list is refused", err)
		}
	}
	for _, fault := range []string{"renamed", "first", "after-metadata-hash", "duplicated", "explicit-u32", "implicit-u32", "path"} {
		t.Run(fault, func(t *testing.T) {
			metadata := runtime500TestMetadata(t)
			list := slices.Clone(metadata.AsMetadataV14.Extrinsic.SignedExtensions)
			binding, spec := list[12], list[1]
			switch fault {
			case "renamed":
				list[12].Identifier = "CheckPqBindingV2"
			case "first":
				list = append([]types.SignedExtensionMetadataV14{binding}, slices.Delete(list, 12, 13)...)
			case "after-metadata-hash":
				list[12], list[13] = list[13], list[12]
			case "duplicated":
				list = slices.Insert(list, 12, binding)
			case "explicit-u32":
				list[12].Type = spec.AdditionalSigned
			case "implicit-u32":
				list[12].AdditionalSigned = spec.AdditionalSigned
			case "path":
				list[12].Type = list[6].Type // CheckWeight: empty, but not pallet_pq_keys' type
			}
			metadata.AsMetadataV14.Extrinsic.SignedExtensions = list
			for _, err := range check(metadata) {
				if err == nil || !strings.Contains(err.Error(), "signed-extensions changed") {
					t.Fatalf("%s CheckPqBinding was not refused as a signed-extension change: %v", fault, err)
				}
			}
		})
	}
}

// Binds a synthetic exact authentication of the 500 schema and API
// declaration, at the transaction version the runtime declares.
func runtime500TestSourceFixture(t *testing.T) (*sourceRuntimeCapabilityTestFixture, AuthenticatedRuntimeArtifact) {
	t.Helper()
	fixture := newSourceRuntimeCapabilityTestFixture(t)
	fixture.metadata = runtime500TestMetadata(t)
	fixture.identity.Version = runtime500TestIdentity
	client := fixture.chain.API.Client.(*runtimeIdentityTestClient)
	original := client.callContext
	client.callContext = func(ctx context.Context, result any, method string, args ...any) error {
		if err := original(ctx, result, method, args...); err != nil {
			return err
		}
		if method == "state_getRuntimeVersion" {
			*result.(*json.RawMessage) = json.RawMessage(runtime500TestVersionReply)
		}
		return ctx.Err()
	}
	artifact := fixture.bind(t)
	if artifact.MetadataHash != runtime500TestMetadataHash || artifact.Version != runtime500TestIdentity {
		t.Fatal("exact authenticated runtime500 artifact differs from the reviewed schema")
	}
	return fixture, artifact
}

// Exact synthetic artifact authentication reaches the public staging capability
// check with the 500 metadata and API4 declaration before signing can bind,
// and the bound signing view carries transaction version 3.
func TestRuntime500ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime500TestSourceFixture(t)
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err == nil {
		t.Fatal("read-only artifact authentication granted producer signing capability")
	}
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatal("runtime500 staging capability refused the exact authenticated artifact", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatal("runtime500 producer capability could not bind", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatal("runtime500 signing view lost its exact purpose proof", err)
	}
	if fixture.chain.Runtime.SpecVersion != 500 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("runtime500 signing view binds %d/%d, not the authenticated 500/3", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The production source write, end to end on the 500 schema: the metadata
// builds the atomic batch, the real signer signs it with the bound runtime's
// versions through the CheckPqBinding mutator, and the independent fixed
// encoding (the bytes the chain verifies: call, extra, then spec, transaction
// version, genesis, era birth and the absent metadata hash) reproduces the
// payload and verifies the signature. The payload has the same length as a
// transaction-version-1 one: CheckPqBinding adds no byte. A signature made at
// transaction version 2 or 1 does not verify for runtime500, and the signed
// spec keeps a runtime500 submission from passing as runtime499's.
func TestRuntime500SourceSubmissionSignsTransactionVersion3(t *testing.T) {
	for _, mecid := range []*uint8{nil, new(uint8)} {
		fixture, _ := runtime500TestSourceFixture(t)
		prepared, key := sourcePreparedTest(t)
		prepared.Mecid = mecid
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = 500, 3
		prepared.SourceCommitment.GenesisHash = fixture.chain.GenesisHash.Hex()
		ciphertext, err := codec.HexDecodeString(prepared.CiphertextHex)
		if err != nil {
			t.Fatal(err)
		}
		call, err := fixture.chain.newSourceCommitmentBatchCall(prepared.Netuid, mecid, types.Hash{9}, ciphertext, prepared.RevealRound, prepared.CommitRevealVersion)
		if err != nil {
			t.Fatal("runtime500 source capability refused the exact authenticated view", err)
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
		sign(3)
		if err := fixture.chain.ValidatePreparedSource(prepared); err != nil {
			t.Fatal("runtime500 metadata changes the fixed source encoding", err)
		}
		if _, err := prepared.Validate(); err != nil {
			t.Fatal("runtime500 signer did not sign the transaction-version-3 payload", err)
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
			!bytes.Equal(payload[versions:versions+8], []byte{0xf4, 0x01, 0, 0, 3, 0, 0, 0}) || !bytes.Equal(payload[versions+8:], oldPayload[versions+8:]) {
			t.Fatalf("runtime500 payload changes more than its signed versions: %x", payload[versions:versions+8])
		}
		for _, stale := range []types.U32{2, 1} {
			sign(stale)
			if _, err := prepared.Validate(); err == nil {
				t.Fatalf("a transaction-version-%d signature verified as a runtime500 submission", stale)
			}
		}
		sign(3)
		for _, relabel := range []struct{ spec, transaction uint32 }{{500, 1}, {500, 2}, {500, 4}, {501, 3}, {499, 3}, {499, 2}, {498, 2}} {
			changed := *prepared
			source := *prepared.SourceCommitment
			source.RuntimeSpec, source.TransactionVersion = relabel.spec, relabel.transaction
			changed.SourceCommitment = &source
			if _, err := changed.Validate(); err == nil {
				t.Fatalf("runtime500 submission was accepted as %d/%d", relabel.spec, relabel.transaction)
			}
		}
	}
}

// Only the exact reviewed identities' raised transaction version is a fixed
// source encoding; their neighbours stay unsupported before any signature
// check, and runtime499's stays supported through the switch.
func TestRuntime500SourceEncodingAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{500, 3, true}, {499, 2, true}, {498, 2, true}, {497, 2, true}, {495, 2, true}, {494, 2, true}, {500, 1, true}, {467, 1, true},
		{500, 2, false}, {500, 4, false}, {499, 3, false}, {509, 3, false}, {501, 2, false}, {0, 1, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The real 473 anchor admits runtime500, at transaction version 3 and the
// version4 API declaration, as its own exact successor; an unreviewed later spec, 500 at
// transaction version 2 or 4 or state version 2, 499 at transaction version 3,
// 500 at another API declaration and 497 at version4 are refused. Before this
// review the anchor refused 500 as "not a successor".
func TestRuntime500IsAnAdmittedSuccessorAtTransactionVersion3(t *testing.T) {
	raw := runtime500TestMetadataBytes(t)
	successor := RuntimeArtifactIdentity{Version: runtime500TestIdentity, CodeHash: runtime500TestCodeHash, MetadataHash: runtime500TestMetadataHash}
	for _, test := range []struct {
		name    string
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{name: "runtime500", version: runtime500TestIdentity, api: 4},
		{name: "spec509", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction4", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "spec499-transaction3", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime500TestIdentity, api: 3, want: "is not an admitted successor"},
		{name: "api5", version: runtime500TestIdentity, api: 5, want: "is not an admitted successor"},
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
				t.Fatal("runtime500 is not an admitted successor of the approved anchor", err)
			}
			approved, ok := artifact.RuntimeSuccessorOf()
			if !ok || approved != runtimeSuccession473 || (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor ||
				len(fixture.admitted) != 1 || fixture.admitted[0].Artifact != successor {
				t.Fatalf("runtime500 successor lost its exact identity or anchor: %+v", artifact)
			}
			view := *fixture.chain
			if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
				t.Fatal("runtime500 successor could not bind the producer signing view", err)
			}
			if err := view.ValidateValidatorProducerRuntimeSuccessor(runtimeSuccession473); err != nil {
				t.Fatal(err)
			}
			if view.Runtime.SpecVersion != 500 || view.Runtime.TransactionVersion != 3 {
				t.Fatalf("runtime500 successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
			}
		})
	}
}

// The stake and schedule readers accept the reviewed raised transaction
// version with its version4 declaration and nothing next to it, and keep
// accepting runtime499 for the switch.
func TestRuntime500StakeReadAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{version: runtime500TestIdentity, api: 4},
		{version: runtime499TestIdentity, api: 4},
		{version: runtime498TestIdentity, api: 4},
		{version: runtime500TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: runtime497TestIdentity, api: 4, want: "version4 requires the reviewed"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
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
