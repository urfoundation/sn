// Runtime499 API capability is separate from exact artifact and owner authority.
package crv4

import (
	"encoding/json"
	"testing"
)

// This protocol declaration contains no participant or finalized-block identity:
// Finney's state_getRuntimeVersion at block 9679903, the first block whose
// state runs subtensor v499 (its :code is the release's srtool Wasm, BLAKE2b-256
// 0x394fd561).
const runtime499TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":499,"stateVersion":1,"systemVersion":1,"transactionVersion":2}`

// Runtime499 keeps the version4 SubnetInfoRuntimeApi declaration that the
// implementation before this review admitted for node-subtensor/498/2/1 only.
func TestRuntime499SelectiveMetagraphApiAdmission(t *testing.T) {
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime499TestVersionReply)); err != nil {
		t.Fatal("runtime499 consumed API declaration refused", err)
	}
}

// Every runtime API keeps runtime498's identity, order and version, and of the
// identity fields only the spec version moves: the transaction version stays 2.
func TestRuntime499KeepsEveryRuntimeApiOfRuntime498(t *testing.T) {
	var declared498, declared499 struct {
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
	if err := json.Unmarshal([]byte(runtime498TestVersionReply), &declared498); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runtime499TestVersionReply), &declared499); err != nil {
		t.Fatal(err)
	}
	if declared498.SpecVersion != 498 || declared499.SpecVersion != 499 || len(declared498.Apis) != 26 || len(declared498.Apis) != len(declared499.Apis) {
		t.Fatalf("runtime API census differs: %d %d", len(declared498.Apis), len(declared499.Apis))
	}
	if declared498.SpecName != declared499.SpecName || declared498.ImplName != declared499.ImplName || declared498.AuthoringVersion != declared499.AuthoringVersion ||
		declared498.ImplVersion != declared499.ImplVersion || declared498.SystemVersion != declared499.SystemVersion ||
		declared498.TransactionVersion != 2 || declared499.TransactionVersion != 2 || declared498.StateVersion != 1 || declared499.StateVersion != 1 {
		t.Fatalf("runtime499 identity fields differ from the review: impl %d then %d, tx %d then %d, state %d then %d",
			declared498.ImplVersion, declared499.ImplVersion, declared498.TransactionVersion, declared499.TransactionVersion, declared498.StateVersion, declared499.StateVersion)
	}
	for index := range declared498.Apis {
		if string(declared499.Apis[index][0]) != string(declared498.Apis[index][0]) || string(declared499.Apis[index][1]) != string(declared498.Apis[index][1]) {
			t.Fatalf("runtime API %d is %s at %s, not runtime498's %s at %s", index,
				declared499.Apis[index][0], declared499.Apis[index][1], declared498.Apis[index][0], declared498.Apis[index][1])
		}
	}
}

// The reviewed tuple cannot authorize a sibling or altered encoding: not
// runtime499 at transaction version 1 or 3 or state version 2, and not an
// earlier runtime or the next spec at the version4 declaration.
func TestRuntime499SelectiveMetagraphApiRejectsForeignIdentity(t *testing.T) {
	for _, test := range []struct {
		Field string
		Value any
	}{
		{Field: "specVersion", Value: 495}, {Field: "specVersion", Value: 496}, {Field: "specVersion", Value: 497}, {Field: "specVersion", Value: 500},
		{Field: "specName", Value: "synthetic-other-runtime"},
		{Field: "transactionVersion", Value: 1}, {Field: "transactionVersion", Value: 3}, {Field: "stateVersion", Value: 2},
	} {
		var value map[string]any
		if err := json.Unmarshal([]byte(runtime499TestVersionReply), &value); err != nil {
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
	// Runtime499 is reviewed at the version4 declaration only.
	for _, test := range []struct {
		name    string
		reply   string
		version float64
	}{
		{name: "runtime499 version3", reply: runtime499TestVersionReply, version: 3},
		{name: "runtime499 version5", reply: runtime499TestVersionReply, version: 5},
		{name: "runtime499 version1", reply: runtime499TestVersionReply, version: 1},
		{name: "runtime497 version4", reply: runtime497TestVersionReply, version: 4},
	} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, test.reply, test.version)); err == nil {
			t.Fatalf("%s accepted", test.name)
		}
	}
}

// The earlier reviews keep their own declarations: runtime498 at version4 and
// the reviewed version3 identities are still admitted as they were captured.
func TestRuntime499LeavesEarlierReviewedDeclarations(t *testing.T) {
	for name, reply := range map[string]string{"494": runtime494TestVersionReply, "495": runtime495TestVersionReply, "497": runtime497TestVersionReply, "498": runtime498TestVersionReply} {
		if err := validateValidatorProducerRuntimeApis(json.RawMessage(reply)); err != nil {
			t.Fatalf("runtime%s declaration refused: %v", name, err)
		}
	}
}

// The raised transaction version is reviewed for runtime494, runtime495,
// runtime497, runtime498 and runtime499 exactly, and for no identity next to
// them.
func TestRuntime499RaisedTransactionVersionIsExact(t *testing.T) {
	for _, reviewed := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 494, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 495, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 497, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1},
	} {
		if !reviewedRaisedTransactionVersion(reviewed) {
			t.Fatalf("raised transaction version of %+v is not reviewed", reviewed)
		}
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 496, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 2},
		{SpecName: "synthetic-other-runtime", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("unreviewed identity %+v joined the producer encoding family", foreign)
		}
	}
}

// Runtime499 is admitted for the consumed interfaces only: no owner-source
// capability, artifact catalog membership or historical source encoding is
// implied by the interface review.
func TestRuntime499InterfaceGrantsNoSourceOrCatalogAuthority(t *testing.T) {
	if _, ok := ReviewedNativeOwnerSpecSource(499); ok {
		t.Fatal("interface review silently granted runtime499 owner-source capability")
	}
	if _, ok := ReviewedRuntimeArtifact(RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1}); ok {
		t.Fatal("interface review silently became formal artifact qualification")
	}
	if reviewedSourceEncodingVersion(499, 2) {
		t.Fatal("interface review silently joined the historical source encodings")
	}
}
