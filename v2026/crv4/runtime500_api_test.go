// Runtime500 API capability is separate from exact artifact and owner authority.
package crv4

import (
	"encoding/json"
	"testing"
)

// This protocol declaration contains no participant or finalized-block identity:
// the Core_version of subtensor v500's released srtool Wasm (SHA-256 77f2aa32,
// BLAKE2b-256 0x31d3fbe9, the :code the proposal at Finney block 9687346 sets),
// in state_getRuntimeVersion's form. The same reading of v499's release Wasm
// equals runtime499TestVersionReply, Finney's own reply, byte for byte.
const runtime500TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":500,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

// Runtime500 keeps the version4 SubnetInfoRuntimeApi declaration that the
// implementation before this review admitted for 498/2/1 and 499/2/1 only.
func TestRuntime500SelectiveMetagraphApiAdmission(t *testing.T) {
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime500TestVersionReply)); err != nil {
		t.Fatal("runtime500 consumed API declaration refused", err)
	}
}

// Every runtime API of runtime499 keeps its identity, relative order and
// version; runtime500 adds exactly PqConsensusApi and PqGrandpaConsensusApi,
// both at version3, after AuraApi. Of the identity fields only the spec
// version and the transaction version move, 499 to 500 and 2 to 3.
func TestRuntime500KeepsEveryRuntimeApiOfRuntime499(t *testing.T) {
	var declared499, declared500 struct {
		Apis               [][2]json.RawMessage `json:"apis"`
		SpecName           string               `json:"specName"`
		ImplName           string               `json:"implName"`
		AuthoringVersion   uint32               `json:"authoringVersion"`
		ImplVersion        uint32               `json:"implVersion"`
		SpecVersion        uint32               `json:"specVersion"`
		TransactionVersion uint32               `json:"transactionVersion"`
		StateVersion       uint32               `json:"stateVersion"`
		SystemVersion      uint32               `json:"systemVersion"`
	}
	if err := json.Unmarshal([]byte(runtime499TestVersionReply), &declared499); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runtime500TestVersionReply), &declared500); err != nil {
		t.Fatal(err)
	}
	if declared499.SpecVersion != 499 || declared500.SpecVersion != 500 || len(declared499.Apis) != 26 || len(declared500.Apis) != 28 {
		t.Fatalf("runtime API census differs: %d %d", len(declared499.Apis), len(declared500.Apis))
	}
	if declared499.SpecName != declared500.SpecName || declared499.ImplName != declared500.ImplName || declared499.AuthoringVersion != declared500.AuthoringVersion ||
		declared499.ImplVersion != declared500.ImplVersion || declared499.SystemVersion != declared500.SystemVersion ||
		declared499.TransactionVersion != 2 || declared500.TransactionVersion != 3 || declared499.StateVersion != 1 || declared500.StateVersion != 1 {
		t.Fatalf("runtime500 identity fields differ from the review: impl %d then %d, tx %d then %d, state %d then %d",
			declared499.ImplVersion, declared500.ImplVersion, declared499.TransactionVersion, declared500.TransactionVersion, declared499.StateVersion, declared500.StateVersion)
	}
	// PqConsensusApi and PqGrandpaConsensusApi: the BLAKE2b-64 of their names.
	added := map[string]string{`"0x2ee41c8336785a43"`: "3", `"0x2e4eab44c4b4caae"`: "3"}
	kept := 0
	for _, api := range declared500.Apis {
		if version, ok := added[string(api[0])]; ok {
			if string(api[1]) != version {
				t.Fatalf("added runtime API %s is at %s, not version%s", api[0], api[1], version)
			}
			delete(added, string(api[0]))
			continue
		}
		if kept >= len(declared499.Apis) || string(api[0]) != string(declared499.Apis[kept][0]) || string(api[1]) != string(declared499.Apis[kept][1]) {
			t.Fatalf("runtime API %s at %s is not runtime499's API %d", api[0], api[1], kept)
		}
		kept++
	}
	if kept != len(declared499.Apis) || len(added) != 0 {
		t.Fatalf("runtime500 keeps %d of runtime499's APIs and misses the added %v", kept, added)
	}
}

// The reviewed tuple cannot authorize a sibling or altered encoding: not
// runtime500 at transaction version 1, 2 or 4 or state version 2, and not an
// earlier runtime or an unreviewed later spec at the version4 declaration.
func TestRuntime500SelectiveMetagraphApiRejectsForeignIdentity(t *testing.T) {
	for _, test := range []struct {
		Field string
		Value any
	}{
		{Field: "specVersion", Value: 497}, {Field: "specVersion", Value: 498}, {Field: "specVersion", Value: 499}, {Field: "specVersion", Value: 506},
		{Field: "specName", Value: "synthetic-other-runtime"},
		{Field: "transactionVersion", Value: 1}, {Field: "transactionVersion", Value: 2}, {Field: "transactionVersion", Value: 4}, {Field: "stateVersion", Value: 2},
	} {
		var value map[string]any
		if err := json.Unmarshal([]byte(runtime500TestVersionReply), &value); err != nil {
			t.Fatal(err)
		}
		value[test.Field] = test.Value
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateValidatorProducerRuntimeApis(raw); err == nil {
			t.Fatalf("foreign %s=%v accepted", test.Field, test.Value)
		}
	}
	// Runtime500 is reviewed at the version4 declaration only.
	for _, test := range []struct {
		name    string
		reply   string
		version float64
	}{
		{name: "runtime500 version3", reply: runtime500TestVersionReply, version: 3},
		{name: "runtime500 version5", reply: runtime500TestVersionReply, version: 5},
		{name: "runtime500 version1", reply: runtime500TestVersionReply, version: 1},
		{name: "runtime497 version4", reply: runtime497TestVersionReply, version: 4},
	} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, test.reply, test.version)); err == nil {
			t.Fatalf("%s accepted", test.name)
		}
	}
}

// The switch keeps the running runtime: runtime499 and runtime498 at version4
// and the reviewed version3 identities are still admitted as they were captured.
func TestRuntime500LeavesEarlierReviewedDeclarations(t *testing.T) {
	for name, reply := range map[string]string{"494": runtime494TestVersionReply, "495": runtime495TestVersionReply, "497": runtime497TestVersionReply, "498": runtime498TestVersionReply, "499": runtime499TestVersionReply} {
		if err := validateValidatorProducerRuntimeApis(json.RawMessage(reply)); err != nil {
			t.Fatalf("runtime%s declaration refused: %v", name, err)
		}
	}
}

// The raised transaction version is reviewed for runtime494, 495, 497, 498 and
// 499 at version 2 and for runtime500 at version 3 exactly, and for no identity
// next to them.
func TestRuntime500RaisedTransactionVersionIsExact(t *testing.T) {
	for _, reviewed := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 494, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 495, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 497, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 1},
	} {
		if !reviewedRaisedTransactionVersion(reviewed) {
			t.Fatalf("raised transaction version of %+v is not reviewed", reviewed)
		}
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "synthetic-other-runtime", SpecVersion: 500, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("unreviewed identity %+v joined the producer encoding family", foreign)
		}
	}
}

// Runtime500 is admitted for the consumed interfaces only: no owner-source
// capability, artifact catalog membership or historical source encoding is
// implied by the interface review.
func TestRuntime500InterfaceGrantsNoSourceOrCatalogAuthority(t *testing.T) {
	if _, ok := ReviewedNativeOwnerSpecSource(500); ok {
		t.Fatal("interface review silently granted runtime500 owner-source capability")
	}
	if _, ok := ReviewedRuntimeArtifact(runtime500TestIdentity); ok {
		t.Fatal("interface review silently became formal artifact qualification")
	}
	if reviewedSourceEncodingVersion(500, 3) {
		t.Fatal("interface review silently joined the historical source encodings")
	}
}
