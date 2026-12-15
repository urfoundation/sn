// Review evidence for runtime506, which Finney enacted from block 9729425
// (2026-12-15). The fixture is the archive node's state_getMetadata reply at
// that block; it does not authenticate deployed Wasm source or grant runtime
// authority: the successor path reads the enacted block's own metadata and
// checks it.
package crv4

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"golang.org/x/crypto/blake2b"
)

// Finney's state_getRuntimeVersion reply at block 9729425, the first block of
// runtime506 (subtensor tag v506, 536013fa). It declares runtime502's 28
// runtime APIs, ShieldApi (0x1c4585bd5c707202) at version 2 instead of 1, and
// LendingRuntimeApi (0x4fd044c5acf6fd0b) at version 2. The code hash is
// Finney's :code hash at that block, the BLAKE2b-256 of the v506 release's
// Wasm (3405123 bytes).
const runtime506TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0x4fd044c5acf6fd0b",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",2]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":506,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

const (
	runtime506TestMetadataSize   = 463436
	runtime506TestMetadataSha256 = "53e1aa8e72b19cb981abc3be489582dd43f0a94cae7dfd38e325257868a445f8"
	runtime506TestMetadataHash   = "0xa9a1a67f7bc5d7a90f0999a6c06a268046251894a6e3e362c10fa746992b2a93"
	runtime506TestCodeHash       = "0xbe2a94cfee6188af05c86378158c7d417d053f403dd137fca2f73f01404dafcb"
)

var runtime506TestIdentity = RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1}

var runtime506TestRuntime = runtime502TestRuntime{identity: runtime506TestIdentity, reply: runtime506TestVersionReply, fixture: "testdata/runtime506-metadata.scale.gz.base64",
	size: runtime506TestMetadataSize, sha256Hex: runtime506TestMetadataSha256, hash: runtime506TestMetadataHash, code: runtime506TestCodeHash, specLow: 0xfa, specHigh: 0x01}

const runtime506TestShieldApi, runtime506TestLendingApi = `"0x1c4585bd5c707202"`, `"0x4fd044c5acf6fd0b"`

// Every consumed producer and fleet shape of the enacted metadata passes the
// existing production checks, and the version reply is the version4
// declaration at its exact tuple.
func TestRuntime506ConsumedMetadataInterfaces(t *testing.T) {
	metadata := runtime506TestRuntime.metadata(t)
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
	version, err := DecodeRuntimeVersionIdentity(json.RawMessage(runtime506TestVersionReply))
	if err != nil || version != runtime506TestIdentity {
		t.Fatalf("tuple differs: %v %+v", err, version)
	}
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime506TestVersionReply)); err != nil {
		t.Fatalf("the enacted runtime506 declaration is refused: %v", err)
	}
}

// Runtime506 declares runtime502's runtime APIs in order at their versions,
// apart from ShieldApi at version 2 and the added LendingRuntimeApi at
// version 2, neither of which anything here calls; SubnetInfoRuntimeApi stays
// at version 4. Of the identity fields only the spec version moves.
func TestRuntime506KeepsEveryConsumedRuntimeApiOfRuntime502(t *testing.T) {
	var declared502, declared runtime502TestDeclared
	if err := json.Unmarshal([]byte(runtime502TestVersionReply), &declared502); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runtime506TestVersionReply), &declared); err != nil {
		t.Fatal(err)
	}
	if declared.SpecVersion != 506 || len(declared.Apis) != 29 || len(declared502.Apis) != 28 {
		t.Fatalf("API census differs: spec %d, %d APIs, runtime502 %d", declared.SpecVersion, len(declared.Apis), len(declared502.Apis))
	}
	if declared.SpecName != declared502.SpecName || declared.ImplName != declared502.ImplName || declared.AuthoringVersion != declared502.AuthoringVersion ||
		declared.ImplVersion != declared502.ImplVersion || declared.SystemVersion != declared502.SystemVersion || declared.TransactionVersion != 3 || declared.StateVersion != 1 {
		t.Fatalf("identity fields differ from runtime502's: impl %d, tx %d, state %d", declared.ImplVersion, declared.TransactionVersion, declared.StateVersion)
	}
	lending := slices.IndexFunc(declared.Apis, func(api [2]json.RawMessage) bool { return string(api[0]) == runtime506TestLendingApi })
	if lending < 0 || string(declared.Apis[lending][1]) != "2" {
		t.Fatal("LendingRuntimeApi is not declared at version 2")
	}
	kept := slices.Delete(slices.Clone(declared.Apis), lending, lending+1)
	for index, api := range kept {
		version502 := string(declared502.Apis[index][1])
		if string(api[0]) == runtime506TestShieldApi {
			version502 = "2"
		}
		if string(api[0]) != string(declared502.Apis[index][0]) || string(api[1]) != version502 {
			t.Fatalf("API %d is %s at %s, not runtime502's %s at %s", index, api[0], api[1], declared502.Apis[index][0], declared502.Apis[index][1])
		}
		if string(api[0]) == `"0x8375104b299b74c5"` && string(api[1]) != "4" {
			t.Fatalf("SubnetInfoRuntimeApi is version %s", api[1])
		}
	}
}

// The System Version constant is the declaration it is paired with: spec 506,
// its 29 APIs, transaction version 3 and state version 1.
func TestRuntime506SystemVersionConstantMatchesDeclaration(t *testing.T) {
	value, err := runtime506TestRuntime.metadata(t).FindConstantValue("System", "Version")
	if err != nil {
		t.Fatal(err)
	}
	var declared runtime502TestDeclared
	if err := json.Unmarshal([]byte(runtime506TestVersionReply), &declared); err != nil {
		t.Fatal(err)
	}
	offset := 0
	for range 2 {
		if offset >= len(value) || value[offset]&3 != 0 {
			t.Fatal("System Version constant does not start with two short texts")
		}
		offset += 1 + int(value[offset]>>2)
	}
	if offset+13 > len(value) || int(value[offset+4])|int(value[offset+5])<<8 != 506 || value[offset+6] != 0 || value[offset+7] != 0 || int(value[offset+12])>>2 != len(declared.Apis) {
		t.Fatalf("System Version constant is not runtime506's with %d APIs", len(declared.Apis))
	}
	offset += 13
	for _, api := range declared.Apis {
		if offset+12 > len(value) || fmt.Sprintf(`"0x%x"`, value[offset:offset+8]) != string(api[0]) || fmt.Sprint(int(value[offset+8])|int(value[offset+9])<<8) != string(api[1]) {
			t.Fatalf("System Version constant declares %x, not %s at version %s", value[offset:offset+12], api[0], api[1])
		}
		offset += 12
	}
	if offset+5 != len(value) || value[offset] != 3 || value[offset+1] != 0 || value[offset+2] != 0 || value[offset+3] != 0 || value[offset+4] != 1 {
		t.Fatalf("System Version constant ends %x, not transaction version 3 and state version 1", value[offset:])
	}
}

// Against runtime502's schema, runtime506 removes nothing, changes only the
// System Version constant, and adds only the Lending pallet (with its calls,
// events, errors, storage and constants), three SubtensorModule errors, eight
// SubtensorModule storage items (the basket sell allowance, the automatic miner
// burn and recycle, the cumulative TAO emission) and Crowdloan.PreimageOwned;
// none of them is consumed here.
func TestRuntime506SchemaAddsOnlyUnconsumedItemsToRuntime502(t *testing.T) {
	schema502, schema506 := runtime498TestSchema(t, runtime502TestRuntimes[1].metadata(t)), runtime498TestSchema(t, runtime506TestRuntime.metadata(t))
	if len(schema502) < 1900 {
		t.Fatalf("schema census is too small to be whole: %d items", len(schema502))
	}
	added, removed, changed := []string{}, []string{}, []string{}
	for key, value := range schema506 {
		if before, exists := schema502[key]; !exists {
			if !strings.HasSuffix(key, "/Lending") && !strings.Contains(key, "/Lending.") {
				added = append(added, key)
			}
		} else if before != value {
			changed = append(changed, key)
		}
	}
	for key := range schema502 {
		if _, exists := schema506[key]; !exists {
			removed = append(removed, key)
		}
	}
	slices.Sort(added)
	if len(removed) != 0 || !slices.Equal(changed, []string{"constant/System.Version"}) || !slices.Equal(added, []string{
		"error/SubtensorModule.BasketSellAllowanceExceeded", "error/SubtensorModule.ColdkeySwapDestinationHasLendingPositions", "error/SubtensorModule.LendingSwapNotFilled",
		"storage/Crowdloan.PreimageOwned", "storage/SubtensorModule.BasketLiveAlpha", "storage/SubtensorModule.BasketSellAllowance", "storage/SubtensorModule.BasketSellRateLast",
		"storage/SubtensorModule.MinerBurnedAutoBurn", "storage/SubtensorModule.MinerBurnedAutoRecycle", "storage/SubtensorModule.SubnetBasketLiveAlpha",
		"storage/SubtensorModule.SubnetBasketSellRate", "storage/SubtensorModule.SubnetCumulativeTaoEmission",
	}) {
		t.Fatalf("runtime506 adds %v outside Lending, changes %v and removes %v", added, changed, removed)
	}
	if _, exists := schema506["pallet/Lending"]; !exists {
		t.Fatal("the Lending pallet is absent")
	}
}

// The calls the producer and fleets sign keep runtime502's indices, and the
// signed-extension list is runtime502's, CheckPqBinding before
// CheckMetadataHash.
func TestRuntime506ConsumedCallsAndSignedExtensionsMatchRuntime502(t *testing.T) {
	names := func(metadata *types.Metadata) []string {
		out := []string{}
		for _, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
			out = append(out, string(extension.Identifier))
		}
		return out
	}
	metadata502, metadata := runtime502TestRuntimes[1].metadata(t), runtime506TestRuntime.metadata(t)
	for _, call := range []string{"Utility.batch_all", "Commitments.set_commitment", "SubtensorModule.commit_timelocked_weights", "SubtensorModule.commit_timelocked_mechanism_weights", "SubtensorModule.register_limit", "System.remark"} {
		before, err502 := metadata502.FindCallIndex(call)
		after, err := metadata.FindCallIndex(call)
		if err502 != nil || err != nil || before != after {
			t.Fatalf("%s index differs: 502 %+v, 506 %+v (%v %v)", call, before, after, err502, err)
		}
	}
	if before, after := names(metadata502), names(metadata); len(after) != 14 || !slices.Equal(after, before) || after[12] != "CheckPqBinding" || after[13] != "CheckMetadataHash" {
		t.Fatalf("signed extensions %v are not runtime502's %v", after, before)
	}
}

// Exact synthetic artifact authentication reaches the producer staging
// capability, and the bound signing view carries 506 and transaction version 3.
func TestRuntime506ValidatorProducerCapability(t *testing.T) {
	fixture, artifact := runtime502TestSourceFixture(t, runtime506TestRuntime)
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err == nil {
		t.Fatal("read-only artifact authentication granted producer signing capability")
	}
	if err := ValidateValidatorProducerRuntimeArtifactContext(t.Context(), fixture.chain, artifact); err != nil {
		t.Fatalf("staging capability refused the exact authenticated artifact: %v", err)
	}
	if err := fixture.chain.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("producer capability could not bind: %v", err)
	}
	if err := fixture.chain.ValidateValidatorProducerRuntime(fixture.identity); err != nil {
		t.Fatalf("signing view lost its exact purpose proof: %v", err)
	}
	if uint32(fixture.chain.Runtime.SpecVersion) != 506 || fixture.chain.Runtime.TransactionVersion != 3 {
		t.Fatalf("signing view binds %d/%d", fixture.chain.Runtime.SpecVersion, fixture.chain.Runtime.TransactionVersion)
	}
}

// The production source write on the 506 schema: the metadata builds the
// atomic batch, the real signer signs it with the bound runtime's versions,
// and the independent fixed encoding reproduces the payload and verifies the
// signature. The payload differs from a reviewed transaction-version-1 payload
// of the same attempt only in its signed spec and transaction version u32s,
// and no other spec or transaction version verifies.
func TestRuntime506SourceSubmissionSignsTransactionVersion3(t *testing.T) {
	for _, mecid := range []*uint8{nil, new(uint8)} {
		fixture, _ := runtime502TestSourceFixture(t, runtime506TestRuntime)
		prepared, key := sourcePreparedTest(t)
		prepared.Mecid = mecid
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = 506, 3
		prepared.SourceCommitment.GenesisHash = fixture.chain.GenesisHash.Hex()
		ciphertext, err := codec.HexDecodeString(prepared.CiphertextHex)
		if err != nil {
			t.Fatal(err)
		}
		call, err := fixture.chain.newSourceCommitmentBatchCall(prepared.Netuid, mecid, types.Hash{9}, ciphertext, prepared.RevealRound, prepared.CommitRevealVersion)
		if err != nil {
			t.Fatalf("source capability refused the exact authenticated view: %v", err)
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
			t.Fatalf("metadata changes the fixed source encoding: %v", err)
		}
		if _, err := prepared.Validate(); err != nil {
			t.Fatalf("signer did not sign the transaction-version-3 payload: %v", err)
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
			!bytes.Equal(payload[versions:versions+8], []byte{0xfa, 0x01, 0, 0, 3, 0, 0, 0}) || !bytes.Equal(payload[versions+8:], oldPayload[versions+8:]) {
			t.Fatalf("payload changes more than its signed versions: %x", payload[versions:versions+8])
		}
		for _, stale := range []types.U32{2, 1} {
			sign(stale)
			if _, err := prepared.Validate(); err == nil {
				t.Fatalf("a transaction-version-%d signature verified as a runtime506 submission", stale)
			}
		}
		sign(3)
		for _, relabel := range []struct{ spec, transaction uint32 }{{506, 1}, {506, 2}, {506, 4}, {507, 3}, {502, 3}, {503, 3}, {504, 3}, {505, 3}} {
			changed := *prepared
			source := *prepared.SourceCommitment
			source.RuntimeSpec, source.TransactionVersion = relabel.spec, relabel.transaction
			changed.SourceCommitment = &source
			if _, err := changed.Validate(); err == nil {
				t.Fatalf("runtime506 submission was accepted as %d/%d", relabel.spec, relabel.transaction)
			}
		}
	}
}

// The 506 tuple is exact: 506/3/1 joins the raised transaction versions, the
// source encoding and the version4 declaration; its neighbours do not.
func TestRuntime506TupleIsExact(t *testing.T) {
	if !reviewedRaisedTransactionVersion(runtime506TestIdentity) {
		t.Fatalf("%+v is not in the raised transaction versions", runtime506TestIdentity)
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("%+v joined the producer encoding family", foreign)
		}
	}
	for _, version := range []float64{3, 5} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, runtime506TestVersionReply, version)); err == nil {
			t.Fatalf("runtime506 at SubnetInfoRuntimeApi version%v accepted", version)
		}
	}
	for _, test := range []struct {
		spec, transaction uint32
		ok                bool
	}{{506, 3, true}, {505, 3, true}, {502, 3, true}, {506, 2, false}, {506, 4, false}, {507, 3, false}, {507, 2, false}} {
		prepared, _ := sourcePreparedTest(t)
		prepared.SourceCommitment.RuntimeSpec, prepared.SourceCommitment.TransactionVersion = test.spec, test.transaction
		if _, _, _, err := preparedSourceEncoding(prepared); (err == nil) != test.ok {
			t.Fatalf("source encoding %d/%d: %v", test.spec, test.transaction, err)
		}
	}
}

// The 473 anchor admits the enacted runtime506 at its exact tuple and binds
// the producer signing view at 506 and transaction version 3; before this
// review it refused it as not a successor, which held steering on Finney from
// block 9729425.
func TestRuntime506IsAnAdmittedSuccessor(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime506TestIdentity, CodeHash: runtime506TestCodeHash, MetadataHash: runtime506TestMetadataHash}
	fixture := newRuntimeSuccessionTestFixture(t)
	fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(successor, 4), code: successor.CodeHash,
		metadata: fmt.Sprintf("0x%x", runtime506TestRuntime.metadataBytes(t))}
	fixture.enable(t, runtimeSuccession473)
	artifact, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
	if err != nil {
		t.Fatalf("runtime506 is not an admitted successor of the approved anchor: %v", err)
	}
	approved, ok := artifact.RuntimeSuccessorOf()
	if !ok || approved != runtimeSuccession473 || (RuntimeArtifactIdentity{Version: artifact.Version, CodeHash: artifact.CodeHash, MetadataHash: artifact.MetadataHash}) != successor ||
		len(fixture.admitted) != 1 || fixture.admitted[0].Artifact != successor {
		t.Fatalf("successor lost its exact identity or anchor: %+v", artifact)
	}
	view := *fixture.chain
	if err := view.BindValidatorProducerRuntimeArtifactContext(t.Context(), artifact); err != nil {
		t.Fatalf("successor could not bind the producer signing view: %v", err)
	}
	if err := view.ValidateValidatorProducerRuntimeSuccessor(runtimeSuccession473); err != nil {
		t.Fatal(err)
	}
	if uint32(view.Runtime.SpecVersion) != 506 || view.Runtime.TransactionVersion != 3 {
		t.Fatalf("successor view signs %d/%d", view.Runtime.SpecVersion, view.Runtime.TransactionVersion)
	}
}

// The tuple only opens the check of the enacted block's own metadata: 507,
// 506 at another transaction or state version or API declaration, and a 506
// whose consumed metadata differs stay refused.
func TestRuntime506NeighboursAndChangedInterfacesAreRefused(t *testing.T) {
	successor := RuntimeArtifactIdentity{Version: runtime506TestIdentity, CodeHash: runtime506TestCodeHash, MetadataHash: runtime506TestMetadataHash}
	wire := fmt.Sprintf("0x%x", runtime506TestRuntime.metadataBytes(t))
	for _, test := range []struct {
		name     string
		version  RuntimeVersionIdentity
		api      int
		metadata string
		want     string
	}{
		{name: "spec507", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "transaction4", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "not a successor"},
		{name: "state2", version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 2}, api: 4, want: "not a successor"},
		{name: "api3", version: runtime506TestIdentity, api: 3, want: "is not an admitted successor"},
		{name: "api5", version: runtime506TestIdentity, api: 5, want: "is not an admitted successor"},
		{name: "producer-storage", version: runtime506TestIdentity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime506TestRuntime, "producer-storage"), want: "is not an admitted successor"},
		{name: "commitments-storage", version: runtime506TestIdentity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime506TestRuntime, "commitments-storage"), want: "is not an admitted successor"},
		{name: "commit-call", version: runtime506TestIdentity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime506TestRuntime, "commit-call"), want: "is not an admitted successor"},
		{name: "pallet-index", version: runtime506TestIdentity, api: 4, metadata: runtime505TestChangedMetadata(t, runtime506TestRuntime, "pallet-index"), want: "is not an admitted successor"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newRuntimeSuccessionTestFixture(t)
			identity := successor
			identity.Version = test.version
			metadata := wire
			if test.metadata != "" {
				metadata = test.metadata
			}
			fixture.blocks[runtimeSuccessionNewBlock] = &runtimeSuccessionTestBlock{version: runtimeSuccessionTestVersion(identity, test.api), code: successor.CodeHash, metadata: metadata}
			fixture.enable(t, runtimeSuccession473)
			_, err := AuthenticateRuntimeArtifactAtContext(t.Context(), fixture.chain, runtimeSuccessionNewBlock, runtimeSuccession473)
			if err == nil || !strings.Contains(err.Error(), test.want) || len(fixture.admitted) != 0 {
				t.Fatalf("%s was not refused with %q: %v", test.name, test.want, err)
			}
		})
	}
}

// The stake and schedule readers accept 506 with its version4 declaration and
// nothing next to it.
func TestRuntime506StakeReadAdmitsOnlyTheReviewedTransactionVersion(t *testing.T) {
	for _, test := range []struct {
		version RuntimeVersionIdentity
		api     int
		want    string
	}{
		{version: runtime506TestIdentity, api: 4},
		{version: runtime505TestIdentity, api: 4},
		{version: runtime502TestIdentity, api: 4},
		{version: runtime506TestIdentity, api: 3, want: "version3 requires the reviewed"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 2, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 4, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
		{version: RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1}, api: 4, want: "encoding versions are unsupported"},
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
