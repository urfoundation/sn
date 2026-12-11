// Runtime501 and runtime502 API capability is separate from exact artifact and
// owner authority.
package crv4

import (
	"encoding/json"
	"testing"
)

// These protocol declarations contain no participant or finalized-block
// identity: Finney's state_getRuntimeVersion replies at block 9693957, the
// first block of runtime501 (subtensor v501, :code hash 0x5d6b4485, the
// BLAKE2b-256 of the release's srtool Wasm), and at block 9695241, the first
// block of runtime502 (subtensor tag v502, :code hash 0x75c89480), as the
// archive node writes them. Finney never enacted runtime500.
const runtime501TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":501,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`
const runtime502TestVersionReply = `{"apis":[["0xdf6acb689907609b",5],["0x37e397fc7c91f5e4",2],["0x40fe3ad401f8959a",6],["0xfbc577b9d747efd6",1],["0xd2bc9897eed08f15",3],["0xf78b278be53f454c",2],["0xdd718d5cc53262d4",1],["0x2ee41c8336785a43",3],["0x2e4eab44c4b4caae",3],["0xab3c0572291feb8b",1],["0xed99c5acb25eedf5",3],["0xbc9d89904f5b923f",1],["0x37c8bb1350a9a2a8",4],["0xf3ff14d5ab527059",3],["0x582211f65bb14b89",6],["0xe65b00e46cedd0aa",2],["0x68b66ba122c93fa7",2],["0x42e62be4a39e5b60",1],["0x806df4ccaa9ed485",1],["0x8375104b299b74c5",4],["0x5d1fbfbe852f2807",1],["0xc6886e2f8e598b0a",2],["0x43580abff6baab45",5],["0x292808ec5d0c890b",3],["0xc0de4984d112f3b4",1],["0xcbca25e39f142387",2],["0xa8b093e6508d9e9c",1],["0x1c4585bd5c707202",1]],"authoringVersion":1,"implName":"node-subtensor","implVersion":1,"specName":"node-subtensor","specVersion":502,"stateVersion":1,"systemVersion":1,"transactionVersion":3}`

// Runtime501 and runtime502 keep the version4 SubnetInfoRuntimeApi
// declaration that the implementation before this review admitted for 498/2/1,
// 499/2/1 and 500/3/1 only.
func TestRuntime502SelectiveMetagraphApiAdmission(t *testing.T) {
	for name, reply := range map[string]string{"501": runtime501TestVersionReply, "502": runtime502TestVersionReply} {
		if err := validateValidatorProducerRuntimeApis(json.RawMessage(reply)); err != nil {
			t.Fatalf("runtime%s consumed API declaration refused: %v", name, err)
		}
	}
}

type runtime502TestDeclared struct {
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

// Runtime501 and runtime502 declare runtime500's reviewed 28 runtime APIs, in
// order, at their versions. Of the identity fields only the spec version moves.
func TestRuntime502KeepsEveryRuntimeApiOfRuntime500(t *testing.T) {
	var declared500 runtime502TestDeclared
	if err := json.Unmarshal([]byte(runtime500TestVersionReply), &declared500); err != nil {
		t.Fatal(err)
	}
	for spec, reply := range map[uint32]string{501: runtime501TestVersionReply, 502: runtime502TestVersionReply} {
		var declared runtime502TestDeclared
		if err := json.Unmarshal([]byte(reply), &declared); err != nil {
			t.Fatal(err)
		}
		if declared.SpecVersion != spec || len(declared.Apis) != 28 || len(declared500.Apis) != 28 {
			t.Fatalf("runtime%d API census differs: spec %d, %d APIs", spec, declared.SpecVersion, len(declared.Apis))
		}
		if declared.SpecName != declared500.SpecName || declared.ImplName != declared500.ImplName || declared.AuthoringVersion != declared500.AuthoringVersion ||
			declared.ImplVersion != declared500.ImplVersion || declared.SystemVersion != declared500.SystemVersion ||
			declared.TransactionVersion != 3 || declared.StateVersion != 1 {
			t.Fatalf("runtime%d identity fields differ from runtime500's: impl %d, tx %d, state %d", spec, declared.ImplVersion, declared.TransactionVersion, declared.StateVersion)
		}
		for index, api := range declared.Apis {
			if string(api[0]) != string(declared500.Apis[index][0]) || string(api[1]) != string(declared500.Apis[index][1]) {
				t.Fatalf("runtime%d API %d is %s at %s, not runtime500's %s at %s", spec, index, api[0], api[1], declared500.Apis[index][0], declared500.Apis[index][1])
			}
		}
	}
}

// The reviewed tuples cannot authorize a sibling or altered encoding: not
// runtime501 or runtime502 at transaction version 1, 2 or 4 or state version 2,
// and not the unreviewed spec 503 at the version4 declaration.
func TestRuntime502SelectiveMetagraphApiRejectsForeignIdentity(t *testing.T) {
	for name, reply := range map[string]string{"501": runtime501TestVersionReply, "502": runtime502TestVersionReply} {
		for _, test := range []struct {
			Field string
			Value any
		}{
			{Field: "specVersion", Value: 497}, {Field: "specVersion", Value: 503}, {Field: "specVersion", Value: 504},
			{Field: "specName", Value: "synthetic-other-runtime"},
			{Field: "transactionVersion", Value: 1}, {Field: "transactionVersion", Value: 2}, {Field: "transactionVersion", Value: 4}, {Field: "stateVersion", Value: 2},
		} {
			var value map[string]any
			if err := json.Unmarshal([]byte(reply), &value); err != nil {
				t.Fatal(err)
			}
			value[test.Field] = test.Value
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateValidatorProducerRuntimeApis(raw); err == nil {
				t.Fatalf("runtime%s with foreign %s=%v accepted", name, test.Field, test.Value)
			}
		}
		// Runtime501 and runtime502 are reviewed at the version4 declaration only.
		for _, version := range []float64{1, 3, 5} {
			if err := validateValidatorProducerRuntimeApis(runtime498TestDeclaration(t, reply, version)); err == nil {
				t.Fatalf("runtime%s at SubnetInfoRuntimeApi version%v accepted", name, version)
			}
		}
	}
}

// Every earlier reviewed declaration is still admitted as it was captured.
func TestRuntime502LeavesEarlierReviewedDeclarations(t *testing.T) {
	for name, reply := range map[string]string{"494": runtime494TestVersionReply, "495": runtime495TestVersionReply, "497": runtime497TestVersionReply, "498": runtime498TestVersionReply, "499": runtime499TestVersionReply, "500": runtime500TestVersionReply} {
		if err := validateValidatorProducerRuntimeApis(json.RawMessage(reply)); err != nil {
			t.Fatalf("runtime%s declaration refused: %v", name, err)
		}
	}
}

// The raised transaction version is reviewed for runtime501 and runtime502 at
// version 3 exactly, beside the earlier reviewed identities, and for no
// identity next to them.
func TestRuntime502RaisedTransactionVersionIsExact(t *testing.T) {
	for _, reviewed := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 494, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 495, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 497, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 3, StateVersion: 1},
	} {
		if !reviewedRaisedTransactionVersion(reviewed) {
			t.Fatalf("raised transaction version of %+v is not reviewed", reviewed)
		}
	}
	for _, foreign := range []RuntimeVersionIdentity{
		{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 1, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 2, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 4, StateVersion: 1},
		{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 3, StateVersion: 2},
		{SpecName: "node-subtensor", SpecVersion: 503, TransactionVersion: 3, StateVersion: 1},
		{SpecName: "synthetic-other-runtime", SpecVersion: 502, TransactionVersion: 3, StateVersion: 1},
	} {
		if reviewedRaisedTransactionVersion(foreign) {
			t.Fatalf("unreviewed identity %+v joined the producer encoding family", foreign)
		}
	}
}

// Runtime501 and runtime502 are admitted for the consumed interfaces only: no
// owner-source capability, artifact catalog membership or historical source
// encoding is implied by the interface review.
func TestRuntime502InterfaceGrantsNoSourceOrCatalogAuthority(t *testing.T) {
	for _, identity := range []RuntimeVersionIdentity{runtime501TestIdentity, runtime502TestIdentity} {
		if _, ok := ReviewedNativeOwnerSpecSource(identity.SpecVersion); ok {
			t.Fatalf("interface review silently granted runtime%d owner-source capability", identity.SpecVersion)
		}
		if _, ok := ReviewedRuntimeArtifact(identity); ok {
			t.Fatalf("interface review silently made runtime%d a formal artifact", identity.SpecVersion)
		}
		if reviewedSourceEncodingVersion(identity.SpecVersion, identity.TransactionVersion) {
			t.Fatalf("interface review silently joined runtime%d to the historical source encodings", identity.SpecVersion)
		}
	}
}
