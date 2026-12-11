// Pre-admission evidence for runtime505 and runtime503 from their CI
// try-runtime builds. It does not authenticate deployed Wasm source or grant
// runtime authority: the successor path reads the enacted block's own metadata
// and checks it.
package crv4

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"golang.org/x/crypto/blake2b"
)

// Runtime503 is the CI try-runtime build of subtensor hotfix/v502 at 18f9c888
// (PR 3441, closed unmerged: deployed runtime502 merged into main with
// lending), whose CI merge ref f2c22ac0 has its exact tree; the CI build of
// release-505 at cebd8ee7, still declaring 503, has byte-identical metadata.
// Runtime505 is the CI try-runtime build of subtensor PR 3442
// (lending-v2.3-shorts at 9039135a, which bumps release-505 to spec 505)
// merged into release-505 at d9db2ad8 (CI merge ref a2801564). Both declare
// runtime502's 28 runtime APIs at their versions beside the unconsumed
// LendingRuntimeApi and the build-only TryRuntime API. The code hashes are the
// BLAKE2b-256 of each decompressed build and only name these test artifacts.
const runtime503TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0xe0837fce09f4829a",1],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",1],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":503,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`
const runtime505TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0xe0837fce09f4829a",1],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",1],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":505,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime503TestMetadataSize   = 456034
	runtime503TestMetadataSha256 = "a70fd7774b1c15f0b0d30942d7385a0d63ec2a50f6a9fdd0dd0ea6f55ef9e873"
	runtime503TestMetadataHash   = "0xf6cf6d43411d1b5fc712032fdc7b0f906287a8e0375976b1f4b7584908bf0da7"
	runtime503TestCodeHash       = "0x7b8cd828c8b1aa244ae7f9286ae980c2cee91040261700a5a0fb8b9462b5ccc3"
	runtime505TestMetadataSize   = 457367
	runtime505TestMetadataSha256 = "06f99761970130ed8c2151fa086faa5b28b91723eb5c79f4f08d687c0f3e3a8e"
	runtime505TestMetadataHash   = "0x13862652057d61ff4e6ce696a305499fc03cd95381fbfd0140928ea0d3ebacf7"
	runtime505TestCodeHash       = "0xdbe1c4bd9b53a2cb9c4f8c1dbd25e0b146355f8464401b3966f461675f8e8e68"
)

var runtime505TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 3, StateVersion: 1}

var runtime505TestRuntimes = []runtime502TestRuntime{
	{identity: runtime503TestIdentity, reply: runtime503TestVersionReply, fixture: "testdata/runtime503-metadata.scale.gz.base64", size: runtime503TestMetadataSize,
		sha256Hex: runtime503TestMetadataSha256, hash: runtime503TestMetadataHash, code: runtime503TestCodeHash, specLow: 0xf7, specHigh: 0x01},
	{identity: runtime505TestIdentity, reply: runtime505TestVersionReply, fixture: "testdata/runtime505-metadata.scale.gz.base64", size: runtime505TestMetadataSize,
		sha256Hex: runtime505TestMetadataSha256, hash: runtime505TestMetadataHash, code: runtime505TestCodeHash, specLow: 0xf9, specHigh: 0x01},
}

// The two APIs the CI builds declare beyond runtime502's: LendingRuntimeApi,
// which nothing here calls, and the try-runtime build's TryRuntime.
var runtime505TestExtraApis = []string{`"0x4fd044c5acf6fd0b"`, `"0xe0837fce09f4829a"`}

// Every consumed producer and fleet shape passes the existing production
// checks, and each declaration is the version4 one at its exact tuple.
func TestRuntime505ConsumedMetadataInterfaces(t *testing.T) {
	for _, runtime := range runtime505TestRuntimes {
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
			t.Fatalf("%s tuple differs: %v %+v", runtime.name(), err, version)
		}
		if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime.reply)); err != nil {
			t.Fatalf("%s declaration refused: %v", runtime.name(), err)
		}
	}
}

// Apart from the two extra APIs, each build declares runtime502's runtime APIs
// in order at their versions, and of the identity fields only the spec version
// moves.
func TestRuntime505KeepsEveryRuntimeApiOfRuntime502(t *testing.T) {
	var declared502 runtime502TestDeclared
	if err := json.Unmarshal([]byte(runtime502TestVersionReply), &declared502); err != nil {
		t.Fatal(err)
	}
	for _, runtime := range runtime505TestRuntimes {
		var declared runtime502TestDeclared
		if err := json.Unmarshal([]byte(runtime.reply), &declared); err != nil {
			t.Fatal(err)
		}
		kept := slices.DeleteFunc(slices.Clone(declared.Apis), func(api [2]json.RawMessage) bool { return slices.Contains(runtime505TestExtraApis, string(api[0])) })
		if declared.SpecVersion != runtime.identity.SpecVersion || len(declared.Apis) != 30 || len(kept) != 28 || len(declared502.Apis) != 28 {
			t.Fatalf("%s API census differs: spec %d, %d APIs, %d kept", runtime.name(), declared.SpecVersion, len(declared.Apis), len(kept))
		}
		if declared.SpecName != declared502.SpecName || declared.ImplName != declared502.ImplName || declared.AuthoringVersion != declared502.AuthoringVersion ||
			declared.ImplVersion != declared502.ImplVersion || declared.SystemVersion != declared502.SystemVersion || declared.TransactionVersion != 3 || declared.StateVersion != 1 {
			t.Fatalf("%s identity fields differ from runtime502's: impl %d, tx %d, state %d", runtime.name(), declared.ImplVersion, declared.TransactionVersion, declared.StateVersion)
		}
		for index, api := range kept {
			if string(api[0]) != string(declared502.Apis[index][0]) || string(api[1]) != string(declared502.Apis[index][1]) {
				t.Fatalf("%s API %d is %s at %s, not runtime502's %s at %s", runtime.name(), index, api[0], api[1], declared502.Apis[index][0], declared502.Apis[index][1])
			}
		}
	}
}

// Each fixture's System Version constant is the declaration it is paired with:
// its spec version, its APIs, transaction version 3 and state version 1.
func TestRuntime505SystemVersionConstantMatchesDeclaration(t *testing.T) {
	for _, runtime := range runtime505TestRuntimes {
		value, err := runtime.metadata(t).FindConstantValue("System", "Version")
		if err != nil {
			t.Fatal(err)
		}
		var declared runtime502TestDeclared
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

// The calls the producer and fleets sign keep runtime502's indices, and the
// signed-extension list is runtime502's, CheckPqBinding before
// CheckMetadataHash.
func TestRuntime505ConsumedCallsAndSignedExtensionsMatchRuntime502(t *testing.T) {
	names := func(metadata *types.Metadata) []string {
		out := []string{}
		for _, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
			out = append(out, string(extension.Identifier))
		}
		return out
	}
	metadata502 := runtime502TestRuntimes[1].metadata(t)
	for _, runtime := range runtime505TestRuntimes {
		metadata := runtime.metadata(t)
		for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
			before, err502 := metadata502.FindCallIndex(call)
			after, err := metadata.FindCallIndex(call)
			if err502 != nil || err != nil || before != after {
				t.Fatalf("%s %s index differs: 502 %+v, now %+v (%v %v)", runtime.name(), call, before, after, err502, err)
			}
		}
		if before, after := names(metadata502), names(metadata); len(after) != 14 || !slices.Equal(after, before) || after[12] != "CheckPqBinding" || after[13] != "CheckMetadataHash" {
			t.Fatalf("%s signed extensions %v are not runtime502's %v", runtime.name(), after, before)
		}
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries transaction version 3.
func TestRuntime505ValidatorProducerCapability(t *testing.T) {
	for _, runtime := range runtime505TestRuntimes {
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

// The production source write on the 503 and 505 schemas: the metadata builds
// the atomic batch, the real signer signs it with the bound runtime's versions,
// and the independent fixed encoding reproduces the payload and verifies the
// signature. The payload differs from a reviewed transaction-version-1 payload
// of the same attempt only in its signed spec and transaction version u32s, and
// no other spec or transaction version verifies.
func TestRuntime505SourceSubmissionSignsTransactionVersion3(t *testing.T) {
	for _, runtime := range runtime505TestRuntimes {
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
				{runtime.identity.SpecVersion, 1}, {runtime.identity.SpecVersion, 2}, {runtime.identity.SpecVersion, 4}, {506, 3}, {502, 3}, {503, 3}, {504, 3}, {505, 3},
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

// The pre-admitted 505 tuple is exact: 505/3/1 joins the raised transaction
// versions, the source encoding and the version4 declaration; its neighbours
// do not.
func TestRuntime505PreAdmittedTupleIsExact(t *testing.T) {
	for _, identity := range []RuntimeVersionIdentity{runtime503TestIdentity, runtime505TestIdentity} {
		if !reviewedRaisedTransactionVersion(identity) {
			t.Fatalf("%+v is not in the raised transaction versions", identity)
		}
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 505, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 5} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime505TestVersionReply, version)); err == nil {
			t.Fatalf("runtime505 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{505, 3, true}, {503, 3, true}, {504, 3, true}, {502, 3, true}, {505, 2, false}, {505, 4, false}, {506, 3, false}, {506, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// Changes one consumed item of a CI build's metadata, re-encoded.
func runtime505TestChangedMetadata(t *testing.T, runtime runtime502TestRuntime, fault string) string {
	t.Helper()
	metadata := runtime.metadata(t)
	changed := false
	for index := range metadata.AsMetadataV14.Pallets {
		pallet := &metadata.AsMetadataV14.Pallets[index]
		switch fault {
		case "producer-storage":
			for itemIndex := range pallet.Storage.Items {
				if item := &pallet.Storage.Items[itemIndex]; pallet.Name == PalletName && string(item.Name) == "SubnetEpochIndex" {
					item.Type.AsMap.Hashers = []types.StorageHasherV10{{IsTwox64Concat: true}}
					changed = true
				}
			}
		case "commitments-storage":
			for itemIndex := range pallet.Storage.Items {
				if item := &pallet.Storage.Items[itemIndex]; string(pallet.Name) == "Commitments" && string(item.Name) == "CommitmentOf" {
					item.Name = "CommitmentOfRenamed"
					changed = true
				}
			}
		case "commit-call":
			if pallet.Name == PalletName && pallet.HasCalls {
				calls := metadata.AsMetadataV14.EfficientLookup[pallet.Calls.Type.Int64()]
				for variantIndex := range calls.Def.Variant.Variants {
					if variant := &calls.Def.Variant.Variants[variantIndex]; string(variant.Name) == CallCommitTimelocked {
						variant.Index++
						changed = true
					}
				}
			}
		case "pallet-index":
			if string(pallet.Name) == "Commitments" {
				pallet.Index++
				changed = true
			}
		}
	}
	if !changed {
		t.Fatalf("fault %s changed nothing", fault)
	}
	encoded, err := codec.EncodeToHex(metadata)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// The 473 anchor admits each CI build at its exact tuple and binds the producer
// signing view at transaction version 3. It refuses 506, either at another
// transaction or state version or API declaration, and either whose consumed
// metadata differs: the tuple only opens the check of the enacted block's own
// metadata.
func TestRuntime505IsAPreAdmittedSuccessorOnlyWithItsConsumedInterfaces(t *testing.T) {
	for _, runtime := range runtime505TestRuntimes {
		successor := RuntimeArtifactIdentity{Version: runtime.identity, CodeHash: runtime.code, MetadataHash: runtime.hash}
		wire := fmt.Sprintf("0x%x", runtime.metadataBytes(t))
		spec := runtime.identity.SpecVersion
		for _, test := range []struct {
			name     string
			version  RuntimeVersionIdentity
			api      int
			metadata string
			want     string
		}{
			{name: runtime.name(), version: runtime.identity, api: 4},
			{name: "spec506", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
			{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: spec, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
			{name: "transaction4", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: spec, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "not a successor"},
			{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: spec, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
			{name: "api3", version: runtime.identity, api: 3, want: "is not an admitted successor"},
			{name: "api5", version: runtime.identity, api: 5, want: "is not an admitted successor"},
			{name: "producer-storage", version: runtime.identity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime, "producer-storage"), want: "is not an admitted successor"},
			{name: "commitments-storage", version: runtime.identity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime, "commitments-storage"), want: "is not an admitted successor"},
			{name: "commit-call", version: runtime.identity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime, "commit-call"), want: "is not an admitted successor"},
			{name: "pallet-index", version: runtime.identity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime, "pallet-index"), want: "is not an admitted successor"},
		} {
			t.Run(runtime.name()+"/"+test.name, func(t *testing.T) {
				fixture := newRuntimeSuccessionTestFixture(t)
				identity := successor
				identity.Version = test.version
				metadata := wire
				if test.metadata != "" {
					metadata = test.metadata
				}
				fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, test.api), code: successor.CodeHash, metadata: metadata}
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

// The stake and schedule readers accept 503 and 505 with their version4
// declaration and nothing next to them.
func TestRuntime505StakeReadAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{version: runtime505TestIdentity, api: 4},
		{version: runtime503TestIdentity, api: 4},
		{version: runtime502TestIdentity, api: 4},
		{version: runtime505TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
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
