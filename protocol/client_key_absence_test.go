// Client-key absence and unserved statements: the operator's request-bound
// signatures for a client without a served history, and the batch member forms.
package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// The golden absence below: the golden signer and client of the v2 vectors,
// at a fixed request.
const (
	clientKeyAbsenceGolden       = `{"schema":"urnetwork-operator-client-key-absence-v1","domain":{"chain_id":945,"genesis_hash":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32],"netuid":521,"coordinator":"0x00112233445566778899aabbccddeeff00112233","settlement_vault":"0x445566778899aabbccddeeff0011223344556677","deployment_id_hash":[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33],"policy_hash":[3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34],"no_id":7},"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"reason":"no-current-key","observed_at":1766300600,"request":{"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"validator_hotkey":[11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11],"native_block":1100,"native_hash":[12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12],"native_epoch":30,"decision_boundary":{"epoch":5,"block":1010,"hash":[13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13]},"nonce":[14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14]},"signer":"0xf2fdd092e615e638930d31467ededb0fd15696b0","signature":[99,104,241,111,140,96,52,192,39,170,129,252,73,245,151,208,10,29,108,3,122,86,200,157,130,145,97,15,10,225,150,129,68,48,18,42,88,89,52,191,172,128,30,171,80,154,101,132,43,196,45,96,45,60,118,134,161,184,50,168,28,138,68,84,0]}`
	clientKeyAbsenceGoldenDigest = "a0e0b1912e25692049cc3f70757329756b0a21e4e165346326c1e642e9415675"
)

// The golden statement's unsigned fields.
func newClientKeyAbsenceGoldenFields(t *testing.T) ClientKeyAbsenceObservation {
	t.Helper()
	g4, err := DecodeClientKeyHistoryRegistration([]byte(clientKeyV2GoldenG4))
	if err != nil {
		t.Fatal(err)
	}
	fill := func(value byte) (out [32]byte) {
		for index := range out {
			out[index] = value
		}
		return out
	}
	request := ClientKeyObservationRequest{ClientID: g4.ClientID(), ValidatorHotkey: fill(11), NativeBlock: 1100, NativeHash: fill(12), NativeEpoch: 30, DecisionBoundary: ClientKeyEffectiveBoundary{Epoch: 5, Block: 1010, Hash: fill(13)}, Nonce: fill(14)}
	return ClientKeyAbsenceObservation{Domain: g4.Domain(), ClientID: g4.ClientID(), Reason: ClientKeyAbsenceNoCurrentKey, ObservedAt: 1766300600, Request: request}
}

// The signing digest, assembled here field by field from its definition with
// crypto/sha256 only, not through Digest.
func independentClientKeyAbsenceDigest(absence ClientKeyAbsenceObservation) [32]byte {
	return independentClientKeyStatementDigest("urnetwork-operator-client-key-absence-v1", map[string]byte{"no-current-key": 1, "superseded": 2}[absence.Reason], absence)
}

// An unserved statement signs the same fields under its own schema.
func independentClientKeyStatementDigest(schema string, reasonCode byte, absence ClientKeyAbsenceObservation) [32]byte {
	data := append([]byte(schema), 0)
	data = binary.BigEndian.AppendUint64(data, absence.Domain.ChainID)
	data = append(data, absence.Domain.GenesisHash[:]...)
	data = binary.BigEndian.AppendUint16(data, absence.Domain.Netuid)
	data = append(data, absence.Domain.Coordinator[:]...)
	data = append(data, absence.Domain.SettlementVault[:]...)
	data = append(data, absence.Domain.DeploymentIDHash[:]...)
	data = append(data, absence.Domain.PolicyHash[:]...)
	data = binary.BigEndian.AppendUint64(data, absence.Domain.NoID)
	data = append(data, absence.ClientID[:]...)
	data = append(data, reasonCode)
	data = binary.BigEndian.AppendUint64(data, absence.ObservedAt)
	request := absence.Request
	data = append(data, request.ClientID[:]...)
	data = append(data, request.ValidatorHotkey[:]...)
	data = binary.BigEndian.AppendUint64(data, request.NativeBlock)
	data = append(data, request.NativeHash[:]...)
	data = binary.BigEndian.AppendUint64(data, request.NativeEpoch)
	data = binary.BigEndian.AppendUint64(data, request.DecisionBoundary.Epoch)
	data = binary.BigEndian.AppendUint64(data, request.DecisionBoundary.Block)
	data = append(data, request.DecisionBoundary.Hash[:]...)
	data = append(data, request.Nonce[:]...)
	data = append(data, absence.Signer[:]...)
	return sha256.Sum256(data)
}

// Signing the golden fields reproduces the golden bytes and digest; the
// digest matches an independent assembly, and go-ethereum's secp256k1
// recovery names the golden signer.
func TestClientKeyAbsenceGoldenVector(t *testing.T) {
	absence := newClientKeyAbsenceGoldenFields(t)
	key := clientKeyV2GoldenSigner(t)
	if err := SignClientKeyAbsenceObservation(&absence, key); err != nil {
		t.Fatal(err)
	}
	encoded, err := absence.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := absence.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != clientKeyAbsenceGolden || hex.EncodeToString(digest[:]) != clientKeyAbsenceGoldenDigest {
		t.Fatalf("golden absence differs\n got %s\n     %x\nwant %s\n     %s", encoded, digest, clientKeyAbsenceGolden, clientKeyAbsenceGoldenDigest)
	}
	if digest != independentClientKeyAbsenceDigest(absence) {
		t.Fatal("absence digest differs from its independent assembly")
	}
	recovered, err := crypto.SigToPub(digest[:], absence.Signature[:])
	if err != nil || crypto.PubkeyToAddress(*recovered) != common.HexToAddress("0xf2fdd092e615e638930d31467ededb0fd15696b0") {
		t.Fatalf("vetted recovery does not name the golden signer: %v", err)
	}
	if !crypto.VerifySignature(crypto.FromECDSAPub(&key.PublicKey), digest[:], absence.Signature[:64]) {
		t.Fatal("vetted verification refuses the absence signature")
	}
	decoded, err := DecodeClientKeyAbsenceObservation(encoded)
	if err != nil || decoded != absence {
		t.Fatalf("absence round trip differs: %+v, %v", decoded, err)
	}
	if err := decoded.Verify(absence.Domain, absence.Request, absence.Signer); err != nil {
		t.Fatal(err)
	}
}

// Each change to a signed field, the request, the domain or the expected
// signer is refused; so are incomplete statements, which no owner can sign.
func TestClientKeyAbsenceRefusesTamperAndIncompleteStatements(t *testing.T) {
	absence := newClientKeyAbsenceGoldenFields(t)
	key := clientKeyV2GoldenSigner(t)
	if err := SignClientKeyAbsenceObservation(&absence, key); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*ClientKeyAbsenceObservation){
		"reason":        func(value *ClientKeyAbsenceObservation) { value.Reason = ClientKeyAbsenceSuperseded },
		"observed":      func(value *ClientKeyAbsenceObservation) { value.ObservedAt++ },
		"nonce":         func(value *ClientKeyAbsenceObservation) { value.Request.Nonce[0]++ },
		"decision":      func(value *ClientKeyAbsenceObservation) { value.Request.DecisionBoundary.Block++ },
		"hotkey":        func(value *ClientKeyAbsenceObservation) { value.Request.ValidatorHotkey[0]++ },
		"domain":        func(value *ClientKeyAbsenceObservation) { value.Domain.NoID++ },
		"high-s":        flipClientKeyAbsenceSignatureS,
		"recovery byte": func(value *ClientKeyAbsenceObservation) { value.Signature[64] = 27 },
	} {
		candidate := absence
		mutate(&candidate)
		if err := candidate.VerifySignature(); err == nil {
			t.Errorf("%s change kept the operator signature", name)
		}
	}
	other := absence.Request
	other.Nonce[0]++
	if err := absence.Verify(absence.Domain, other, absence.Signer); err == nil {
		t.Error("an absence answered another request")
	}
	domain := absence.Domain
	domain.PolicyHash[0]++
	if err := absence.Verify(domain, absence.Request, absence.Signer); err == nil {
		t.Error("an absence answered another domain")
	}
	if err := absence.Verify(absence.Domain, absence.Request, common.Address{1}); err == nil {
		t.Error("an absence was accepted from a signer other than the operator's")
	}
	for name, mutate := range map[string]func(*ClientKeyAbsenceObservation){
		"unknown reason":      func(value *ClientKeyAbsenceObservation) { value.Reason = "lost" },
		"no observation time": func(value *ClientKeyAbsenceObservation) { value.ObservedAt = 0 },
		"other client":        func(value *ClientKeyAbsenceObservation) { value.ClientID[0]++ },
		"no nonce":            func(value *ClientKeyAbsenceObservation) { value.Request.Nonce = [32]byte{} },
	} {
		candidate := newClientKeyAbsenceGoldenFields(t)
		mutate(&candidate)
		unchanged := candidate
		if err := SignClientKeyAbsenceObservation(&candidate, key); err == nil || candidate != unchanged {
			t.Errorf("%s acquired an operator signature", name)
		}
	}
	// each reason signs a distinct statement, and only the first says that a
	// current key read finds no key
	digests := map[[32]byte]bool{}
	for _, reason := range []string{ClientKeyAbsenceNoCurrentKey, ClientKeyAbsenceSuperseded} {
		candidate := newClientKeyAbsenceGoldenFields(t)
		candidate.Reason = reason
		if err := SignClientKeyAbsenceObservation(&candidate, key); err != nil {
			t.Fatal(err)
		}
		if err := candidate.Verify(candidate.Domain, candidate.Request, candidate.Signer); err != nil {
			t.Fatal(err)
		}
		digest, err := candidate.Digest()
		if err != nil || digests[digest] || candidate.NoCurrentKey() != (reason == ClientKeyAbsenceNoCurrentKey) {
			t.Fatalf("reason %s shares a digest or misstates the current key: %v", reason, err)
		}
		digests[digest] = true
	}
}

// An unserved statement says that the client has a key, so it must never pass
// for an absence, nor an absence for it: each signs under its own schema, and
// neither takes the other's reasons.
func TestClientKeyUnservedIsNoAbsence(t *testing.T) {
	fields := newClientKeyAbsenceGoldenFields(t)
	key := clientKeyV2GoldenSigner(t)
	for code, reason := range map[byte]string{1: ClientKeyUnservedHistoryTooLarge, 2: ClientKeyUnservedNoServedHistory} {
		unserved := ClientKeyUnservedObservation(fields)
		unserved.Reason = reason
		if err := SignClientKeyUnservedObservation(&unserved, key); err != nil {
			t.Fatal(err)
		}
		encoded, err := unserved.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := DecodeClientKeyUnservedObservation(encoded)
		if err != nil || decoded != unserved {
			t.Fatalf("unserved round trip differs: %+v, %v", decoded, err)
		}
		if err := decoded.Verify(unserved.Domain, unserved.Request, unserved.Signer); err != nil {
			t.Fatal(err)
		}
		digest, err := unserved.Digest()
		if err != nil || digest != independentClientKeyStatementDigest("urnetwork-operator-client-key-unserved-v1", code, ClientKeyAbsenceObservation(unserved)) {
			t.Fatalf("unserved digest differs from its independent assembly: %v", err)
		}
		other := unserved.Request
		other.Nonce[0]++
		if err := unserved.Verify(unserved.Domain, other, unserved.Signer); err == nil {
			t.Error("an unserved statement answered another request")
		}
		if err := unserved.Verify(unserved.Domain, unserved.Request, common.Address{1}); err == nil {
			t.Error("an unserved statement was accepted from a signer other than the operator's")
		}
		if _, err := DecodeClientKeyAbsenceObservation(encoded); err == nil {
			t.Error("an unserved statement was read as an absence")
		}
		relabeled := ClientKeyAbsenceObservation(unserved)
		relabeled.Schema, relabeled.Reason = ClientKeyAbsenceObservationSchema, ClientKeyAbsenceNoCurrentKey
		if err := relabeled.VerifySignature(); err == nil {
			t.Error("an unserved signature verified as an absence")
		}
		absence := fields
		absence.Reason = reason
		if err := SignClientKeyAbsenceObservation(&absence, key); err == nil {
			t.Errorf("an absence was signed with the reason %s", reason)
		}
	}
	for _, reason := range []string{ClientKeyAbsenceNoCurrentKey, ClientKeyAbsenceSuperseded} {
		unserved := ClientKeyUnservedObservation(fields)
		unserved.Reason = reason
		if err := SignClientKeyUnservedObservation(&unserved, key); err == nil {
			t.Errorf("an unserved statement was signed with the reason %s", reason)
		}
	}
}

// The signed statement has exactly these fields: nothing a public read of the
// client does not already answer, so no removal or rotation time and no
// earlier generation or registration hash.
func TestClientKeyAbsenceDisclosesNoRemovalDetail(t *testing.T) {
	absence := newClientKeyAbsenceGoldenFields(t)
	if err := SignClientKeyAbsenceObservation(&absence, clientKeyV2GoldenSigner(t)); err != nil {
		t.Fatal(err)
	}
	encoded, err := absence.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	names := slices.Sorted(maps.Keys(fields))
	if !slices.Equal(names, []string{"client_id", "domain", "observed_at", "reason", "request", "schema", "signature", "signer"}) {
		t.Fatalf("the absence statement's fields differ: %v", names)
	}
}

func flipClientKeyAbsenceSignatureS(value *ClientKeyAbsenceObservation) {
	s := new(big.Int).SetBytes(value.Signature[32:64])
	s.Sub(crypto.S256().Params().N, s).FillBytes(value.Signature[32:64])
	value.Signature[64] ^= 1
}

// A batch response carries each client's own result. A reader of the earlier
// member form, which requires a history, refuses every other one; a member of
// no known form is refused.
func TestClientKeyObservationBatchMembersCarryEachClientsResult(t *testing.T) {
	history, err := json.Marshal(ClientKeyHistoryResponse{History: [][]byte{[]byte("retained-wrapper")}, Observation: []byte("retained-observation")})
	if err != nil {
		t.Fatal(err)
	}
	absence, err := json.Marshal(ClientKeyAbsenceResponse{Absence: []byte("retained-absence")})
	if err != nil {
		t.Fatal(err)
	}
	unserved, err := json.Marshal(ClientKeyUnservedResponse{Unserved: []byte("retained-unserved")})
	if err != nil {
		t.Fatal(err)
	}
	crowded := json.RawMessage(ClientKeyObservationCrowdedMember)
	encoded, err := json.Marshal(ClientKeyObservationBatchResponse{Responses: []json.RawMessage{history, absence, unserved, crowded}})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeClientKeyObservationBatchResponse(encoded, uint64(len(encoded)), 4)
	if err != nil {
		t.Fatal(err)
	}
	forms := make([]ClientKeyObservationMember, len(decoded.Responses))
	for index, body := range decoded.Responses {
		if forms[index], err = DecodeClientKeyObservationMember(body, uint64(len(body))); err != nil {
			t.Fatal(err)
		}
	}
	for index, form := range forms {
		if (form.History != nil) != (index == 0) || (form.Absence != nil) != (index == 1) || (form.Unserved != nil) != (index == 2) || form.Crowded != (index == 3) {
			t.Fatalf("member %d has another form: %+v", index, form)
		}
	}
	if string(forms[1].Absence.Absence) != "retained-absence" || string(forms[2].Unserved.Unserved) != "retained-unserved" {
		t.Fatalf("member statements differ: %+v", forms)
	}
	for _, body := range []json.RawMessage{absence, unserved, crowded} {
		if _, err := DecodeClientKeyHistoryResponse(body, uint64(len(body))); err == nil {
			t.Fatalf("the history decoder read %s as a history", body)
		}
	}
	for _, body := range []string{`{"refused":"later"}`, `{"absence":""}`, `{"absence":"AA==","history":null}`, `{"unserved":""}`, `{"unserved":"AA==","absence":"AA=="}`, `{"crowded":false}`, `{"crowded":true,"history":null}`, `{"other":1}`, `[]`} {
		if _, err := DecodeClientKeyObservationMember([]byte(body), uint64(len(body))); err == nil {
			t.Errorf("member %s was admitted", body)
		}
		wrapped := `{"responses":[` + body + `]}`
		if _, err := DecodeClientKeyObservationBatchResponse([]byte(wrapped), uint64(len(wrapped)), 1); err == nil {
			t.Errorf("batch with member %s was admitted", body)
		}
	}
}
