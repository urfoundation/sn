// Client-key absence statements: the operator's request-bound signature that
// a client has no current key, and the batch member forms that carry them.
package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// The golden absence below: the golden signer of the v2 vectors, removed
// generation four of the v2 golden client, at a fixed request.
const (
	clientKeyAbsenceGolden       = `{"schema":"urnetwork-operator-client-key-absence-v1","domain":{"chain_id":945,"genesis_hash":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32],"netuid":521,"coordinator":"0x00112233445566778899aabbccddeeff00112233","settlement_vault":"0x445566778899aabbccddeeff0011223344556677","deployment_id_hash":[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33],"policy_hash":[3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34],"no_id":7},"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"reason":"removed","last_generation":4,"last_registration_hash":[240,223,238,124,184,156,19,11,123,70,98,235,174,141,128,30,84,85,17,126,68,54,43,104,250,218,233,3,244,139,236,105],"removed_at":1766300000,"observed_at":1766300600,"request":{"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"validator_hotkey":[11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11,11],"native_block":1100,"native_hash":[12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12],"native_epoch":30,"decision_boundary":{"epoch":5,"block":1010,"hash":[13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13,13]},"nonce":[14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14,14]},"signer":"0xf2fdd092e615e638930d31467ededb0fd15696b0","signature":[178,95,243,41,165,244,239,27,115,26,27,130,121,47,23,100,70,83,252,173,76,78,5,198,69,204,38,28,223,20,45,130,53,158,111,57,81,168,156,105,119,173,202,60,98,6,191,52,43,149,65,73,8,94,252,3,185,138,109,241,252,64,206,162,1]}`
	clientKeyAbsenceGoldenDigest = "f1a71a63086a72fc52d3a72b5b00f138b075360d43a87c3fcec1bbc1bc21ebb5"
)

// The golden statement's unsigned fields.
func newClientKeyAbsenceGoldenFields(t *testing.T) ClientKeyAbsenceObservation {
	t.Helper()
	g4, err := DecodeClientKeyHistoryRegistration([]byte(clientKeyV2GoldenG4))
	if err != nil {
		t.Fatal(err)
	}
	g4Hash, err := g4.ContentHash()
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
	return ClientKeyAbsenceObservation{Domain: g4.Domain(), ClientID: g4.ClientID(), Reason: ClientKeyAbsenceRemoved, LastGeneration: g4.Generation(), LastRegistrationHash: g4Hash, RemovedAt: 1766300000, ObservedAt: 1766300600, Request: request}
}

// The signing digest, assembled here field by field from its definition with
// crypto/sha256 only, not through Digest.
func independentClientKeyAbsenceDigest(absence ClientKeyAbsenceObservation) [32]byte {
	data := []byte("urnetwork-operator-client-key-absence-v1\x00")
	data = binary.BigEndian.AppendUint64(data, absence.Domain.ChainID)
	data = append(data, absence.Domain.GenesisHash[:]...)
	data = binary.BigEndian.AppendUint16(data, absence.Domain.Netuid)
	data = append(data, absence.Domain.Coordinator[:]...)
	data = append(data, absence.Domain.SettlementVault[:]...)
	data = append(data, absence.Domain.DeploymentIDHash[:]...)
	data = append(data, absence.Domain.PolicyHash[:]...)
	data = binary.BigEndian.AppendUint64(data, absence.Domain.NoID)
	data = append(data, absence.ClientID[:]...)
	data = append(data, map[string]byte{"removed": 1, "retired": 2}[absence.Reason])
	data = binary.BigEndian.AppendUint64(data, absence.LastGeneration)
	data = append(data, absence.LastRegistrationHash[:]...)
	data = binary.BigEndian.AppendUint64(data, absence.RemovedAt)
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
		"reason":        func(value *ClientKeyAbsenceObservation) { value.Reason = ClientKeyAbsenceRetired },
		"generation":    func(value *ClientKeyAbsenceObservation) { value.LastGeneration++ },
		"hash":          func(value *ClientKeyAbsenceObservation) { value.LastRegistrationHash[0]++ },
		"removed":       func(value *ClientKeyAbsenceObservation) { value.RemovedAt-- },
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
		"unknown reason":          func(value *ClientKeyAbsenceObservation) { value.Reason = "lost" },
		"generation without hash": func(value *ClientKeyAbsenceObservation) { value.LastRegistrationHash = [32]byte{} },
		"hash without generation": func(value *ClientKeyAbsenceObservation) { value.LastGeneration = 0 },
		"removal after observation": func(value *ClientKeyAbsenceObservation) {
			value.RemovedAt = value.ObservedAt + 1
		},
		"no observation time": func(value *ClientKeyAbsenceObservation) { value.ObservedAt, value.RemovedAt = 0, 0 },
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
	// a removed client with no signed history, and an unknown removal time
	bare := newClientKeyAbsenceGoldenFields(t)
	bare.LastGeneration, bare.LastRegistrationHash, bare.RemovedAt = 0, [32]byte{}, 0
	if err := SignClientKeyAbsenceObservation(&bare, key); err != nil {
		t.Fatal(err)
	}
	if err := bare.Verify(bare.Domain, bare.Request, bare.Signer); err != nil {
		t.Fatal(err)
	}
}

func flipClientKeyAbsenceSignatureS(value *ClientKeyAbsenceObservation) {
	s := new(big.Int).SetBytes(value.Signature[32:64])
	s.Sub(crypto.S256().Params().N, s).FillBytes(value.Signature[32:64])
	value.Signature[64] ^= 1
}

// A batch response carries each client's own result. A reader of the
// earlier member form, which requires a history, refuses an absence; an
// unknown refusal code or a member of no known form is refused.
func TestClientKeyObservationBatchMembersCarryHistoryAbsenceOrRefusal(t *testing.T) {
	history, err := json.Marshal(ClientKeyHistoryResponse{History: [][]byte{[]byte("retained-wrapper")}, Observation: []byte("retained-observation")})
	if err != nil {
		t.Fatal(err)
	}
	absence, err := json.Marshal(ClientKeyAbsenceResponse{Absence: []byte("retained-absence")})
	if err != nil {
		t.Fatal(err)
	}
	refused, err := json.Marshal(ClientKeyObservationRefusal{Refused: ClientKeyRefusalFollowsDecision})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(ClientKeyObservationBatchResponse{Responses: []json.RawMessage{history, absence, refused}})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeClientKeyObservationBatchResponse(encoded, uint64(len(encoded)), 3)
	if err != nil {
		t.Fatal(err)
	}
	forms := make([]ClientKeyObservationMember, len(decoded.Responses))
	for index, body := range decoded.Responses {
		if forms[index], err = DecodeClientKeyObservationMember(body, uint64(len(body))); err != nil {
			t.Fatal(err)
		}
	}
	if forms[0].History == nil || forms[0].Absence != nil || forms[1].Absence == nil || string(forms[1].Absence.Absence) != "retained-absence" || forms[1].History != nil || forms[2].Refused != ClientKeyRefusalFollowsDecision || forms[2].History != nil || forms[2].Absence != nil {
		t.Fatalf("member forms differ: %+v", forms)
	}
	if _, err := DecodeClientKeyHistoryResponse(absence, uint64(len(absence))); err == nil {
		t.Fatal("the history decoder read an absence as a history")
	}
	for _, body := range []string{`{"refused":"later"}`, `{"refused":""}`, `{"absence":""}`, `{"absence":"AA==","history":null}`, `{"other":1}`, `[]`} {
		if _, err := DecodeClientKeyObservationMember([]byte(body), uint64(len(body))); err == nil {
			t.Errorf("member %s was admitted", body)
		}
		wrapped := `{"responses":[` + body + `]}`
		if _, err := DecodeClientKeyObservationBatchResponse([]byte(wrapped), uint64(len(wrapped)), 1); err == nil {
			t.Errorf("batch with member %s was admitted", body)
		}
	}
}
