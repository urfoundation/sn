// Runtime498 API capability is separate from exact artifact and owner authority.
package crv4

import (
	"encoding/json"
	"testing"
)

// This protocol declaration contains no participant or finalized-block identity:
// the Core_version of subtensor v498's released srtool Wasm (SHA-256 7521dae3),
// in state_getRuntimeVersion's form. The same decoding of v497's released Wasm
// equals Finney's reply at block 9587045.
const runtime498TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":498,"stateVersion":1,"systemVersion":1,"transactionVersion":2}`

// The declared SubnetInfoRuntimeApi goes to version4 in runtime498, which the
// pre-498 implementation refuses for every identity.
func TestRuntime498SelectiveMetagraphApiAdmission(t *testing.T) {
	if err := validateValidatorProducerRuntimeApis(json.RawMessage(runtime498TestVersionReply)); err != nil {
		t.Fatal("runtime498 consumed API declaration refused", err)
	}
}

// Every runtime API keeps runtime497's identity and order. Two versions rise:
// the consumed SubnetInfoRuntimeApi from 3 to 4 and the unrelated
// GammaRuntimeApi from 2 to 3. Of the identity fields only the spec version
// moves; the transaction version stays 2.
func TestRuntime498RaisesOnlyTheSubnetInfoAndGammaApis(t *testing.T) {
	var declared497, declared498 struct {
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
	if err := json.Unmarshal([]byte(runtime497TestVersionReply), &declared497); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runtime498TestVersionReply), &declared498); err != nil {
		t.Fatal(err)
	}
	if declared497.SpecVersion != 497 || declared498.SpecVersion != 498 || len(declared497.Apis) != 26 || len(declared497.Apis) != len(declared498.Apis) {
		t.Fatalf("runtime API census differs: %d %d", len(declared497.Apis), len(declared498.Apis))
	}
	if declared497.SpecName != declared498.SpecName || declared497.ImplName != declared498.ImplName || declared497.AuthoringVersion != declared498.AuthoringVersion ||
		declared497.ImplVersion != declared498.ImplVersion || declared497.SystemVersion != declared498.SystemVersion ||
		declared497.TransactionVersion != 2 || declared498.TransactionVersion != 2 || declared497.StateVersion != 1 || declared498.StateVersion != 1 {
		t.Fatalf("runtime498 identity fields differ from the review: impl %d then %d, tx %d then %d, state %d then %d",
			declared497.ImplVersion, declared498.ImplVersion, declared497.TransactionVersion, declared498.TransactionVersion, declared497.StateVersion, declared498.StateVersion)
	}
	raised := map[string][2]string{
		`"0x8375104b299b74c5"`: {"3", "4"}, // SubnetInfoRuntimeApi
		`"0x292808ec5d0c890b"`: {"2", "3"}, // GammaRuntimeApi
	}
	seen := 0
	for index := range declared497.Apis {
		id, before, after := string(declared497.Apis[index][0]), string(declared497.Apis[index][1]), string(declared498.Apis[index][1])
		if string(declared498.Apis[index][0]) != id {
			t.Fatalf("runtime API %d is %s, not runtime497's %s", index, declared498.Apis[index][0], id)
		}
		if want, ok := raised[id]; ok {
			seen++
			if before != want[0] || after != want[1] {
				t.Fatalf("runtime API %s went from %s to %s, not %s to %s", id, before, after, want[0], want[1])
			}
		} else if before != after {
			t.Fatalf("runtime API %s went from version %s to %s without a review", id, before, after)
		}
	}
	if seen != len(raised) {
		t.Fatalf("runtime API census lacks a reviewed raise: %d of %d", seen, len(raised))
	}
}

// The reviewed tuple cannot authorize a sibling or altered encoding: not
// runtime498 at transaction version 1 or 3, not an earlier runtime or the next
// spec at the version4 declaration, neither of which has a review.
func TestRuntime498SelectiveMetagraphApiRejectsForeignIdentity(t *testing.T) {
	for _, test := range []struct {
		Field string
		Value any
	}{
		{Field: "specVersion", Value: 495}, {Field: "specVersion", Value: 496}, {Field: "specVersion", Value: 497}, {Field: "specVersion", Value: 499},
		{Field: "specName", Value: "synthetic-other-runtime"},
		{Field: "transactionVersion", Value: 1}, {Field: "transactionVersion", Value: 3}, {Field: "stateVersion", Value: 2},
	} {
		var value map[string]any
		if err := json.Unmarshal([]byte(runtime498TestVersionReply), &value); err != nil {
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
	// Runtime498 is reviewed at the version4 declaration only, and the reviewed
	// runtimes before it at version3 only.
	for _, test := range []struct {
		name    string
		reply   string
		version float64
	}{
		{name: "runtime498 version3", reply: runtime498TestVersionReply, version: 3},
		{name: "runtime498 version5", reply: runtime498TestVersionReply, version: 5},
		{name: "runtime498 version1", reply: runtime498TestVersionReply, version: 1},
		{name: "runtime497 version4", reply: runtime497TestVersionReply, version: 4},
		{name: "runtime495 version4", reply: runtime495TestVersionReply, version: 4},
	} {
		if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, test.reply, test.version)); err == nil {
			t.Fatalf("%s accepted", test.name)
		}
	}
	for _, fault := range []string{"missing", "duplicate"} {
		var value map[string]any
		if err := json.Unmarshal([]byte(runtime498TestVersionReply), &value); err != nil {
			t.Fatal(err)
		}
		apis := value["apis"].([]any)
		switch fault {
		case "missing":
			value["apis"] = []any{}
		case "duplicate":
			for _, raw := range apis {
				pair := raw.([]any)
				if pair[0] == "0x8375104b299b74c5" {
					value["apis"] = append(apis, pair)
					break
				}
			}
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateValidatorProducerRuntimeApis(raw); err == nil {
			t.Fatalf("%s API declaration accepted", fault)
		}
	}
}

// One declaration with its SubnetInfoRuntimeApi version replaced.
func runtime498TestDeclaration(t *testing.T, reply string, version float64) json.RawMessage {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(reply), &value); err != nil {
		t.Fatal(err)
	}
	replaced := false
	for _, raw := range value["apis"].([]any) {
		pair := raw.([]any)
		if pair[0] == "0x8375104b299b74c5" {
			pair[1], replaced = version, true
		}
	}
	if !replaced {
		t.Fatal("declaration lacks SubnetInfoRuntimeApi")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The earlier reviews keep their own declarations: each reviewed version3
// identity is still admitted as it was captured, unaffected by the version4 one.
func TestRuntime498LeavesEarlierReviewedDeclarations(t *testing.T) {
	for name, reply := range map[string]string{"494": runtime494TestVersionReply, "495": runtime495TestVersionReply, "497": runtime497TestVersionReply} {
		if err := validateValidatorProducerRuntimeApis(json.RawMessage(reply)); err != nil {
			t.Fatalf("runtime%s declaration refused: %v", name, err)
		}
	}
}

// The raised transaction version is reviewed for runtime494, runtime495,
// runtime497 and runtime498 exactly, and for no identity next to them.
func TestRuntime498RaisedTransactionVersionIsExact(t *testing.T) {
	for _, reviewed := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 494, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 495, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 497, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1},
	} {
		if !reviewedRaisedTransactionVersion(reviewed) {
			t.Fatalf("raised transaction version of %+v is not reviewed", reviewed)
		}
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 496, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 2},
		{SpecName: "synthetic-other-runtime", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("unreviewed identity %+v joined the producer encoding family", foreign)
		}
	}
}

// Runtime498 is admitted for the consumed interfaces only: no owner-source
// capability, artifact catalog membership or historical source encoding is
// implied by the interface review.
func TestRuntime498InterfaceGrantsNoSourceOrCatalogAuthority(t *testing.T) {
	if _, ok := ReviewedNativeOwnerSpecSource(498); ok {
		t.Fatal("interface review silently granted runtime498 owner-source capability")
	}
	if _, ok := ReviewedRuntimeArtifact(RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1}); ok {
		t.Fatal("interface review silently became formal artifact qualification")
	}
	if reviewedSourceEncodingVersion(498, 2) {
		t.Fatal("interface review silently joined the historical source encodings")
	}
}
