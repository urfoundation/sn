// Registration v2: the canonical v2 type, the one v1 -> v2 step and the
// served history that starts at it. Golden vectors are shared with the
// server's and the apps' reproductions (server startifact and connect
// transfer_key_history tests): the same bytes must come out of all three.
package protocol

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// The golden signer (address 0xf2fdd092e615e638930d31467ededb0fd15696b0) and
// the v1 generation two it was used for in the apps' golden vectors.
const (
	clientKeyV2GoldenSignerHex = "4c0883a69102937d6231471b5dbb6204fe512961708279a2b0a19a7c0f6e1d9c"
	clientKeyV2GoldenV1G2      = `{"schema":"urnetwork-operator-client-key-registration-v1","domain":{"chain_id":945,"genesis_hash":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32],"netuid":521,"coordinator":"0x00112233445566778899aabbccddeeff00112233","settlement_vault":"0x445566778899aabbccddeeff0011223344556677","deployment_id_hash":[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33],"policy_hash":[3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34],"no_id":7},"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"network_id":[32,33,34,35,36,37,38,39,40,41,42,43,44,45,46,47],"generation":2,"present":true,"public_key":[96,97,98,99,100,101,102,103,104,105,106,107,108,109,110,111,112,113,114,115,116,117,118,119,120,121,122,123,124,125,126,127],"previous_hash":[3,83,91,248,27,22,106,89,243,149,106,33,187,232,160,200,58,175,114,154,91,93,246,219,60,31,148,107,232,199,143,201],"effective_boundary":{"epoch":4,"block":1002,"hash":[64,65,66,67,68,69,70,71,72,73,74,75,76,77,78,79,80,81,82,83,84,85,86,87,88,89,90,91,92,93,94,95]},"signer":"0xf2fdd092e615e638930d31467ededb0fd15696b0","signature":[70,195,152,151,59,23,87,127,80,129,47,132,53,110,42,47,62,0,128,236,23,108,63,106,68,238,143,99,68,194,98,70,114,218,44,167,75,188,88,98,148,98,88,77,116,165,57,11,77,20,87,69,204,87,77,105,116,205,224,239,236,104,52,88,0]}`
	clientKeyV2GoldenG3        = `{"schema":"urnetwork-client-key-registration-v2","domain":{"chain_id":945,"genesis_hash":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32],"netuid":521,"coordinator":"0x00112233445566778899aabbccddeeff00112233","settlement_vault":"0x445566778899aabbccddeeff0011223344556677","deployment_id_hash":[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33],"policy_hash":[3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34],"no_id":7},"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"generation":3,"present":true,"public_key":[96,97,98,99,100,101,102,103,104,105,106,107,108,109,110,111,112,113,114,115,116,117,118,119,120,121,122,123,124,125,126,127],"previous_hash":[67,145,233,39,131,4,186,176,131,112,36,210,184,215,103,172,251,227,46,175,230,194,233,43,73,131,248,200,124,172,216,125],"effective_boundary":{"epoch":4,"block":1003,"hash":[64,65,66,67,68,69,70,71,72,73,74,75,76,77,78,79,80,81,82,83,84,85,86,87,88,89,90,91,92,93,94,95]},"signer":"0xf2fdd092e615e638930d31467ededb0fd15696b0","signature":[158,129,147,22,77,94,222,233,142,197,251,3,66,209,128,194,54,192,237,88,158,38,136,48,148,178,78,119,178,11,249,186,60,224,45,42,86,188,20,72,187,23,37,89,191,217,141,174,142,93,179,19,236,112,100,83,235,236,156,73,19,88,138,113,0]}`
	clientKeyV2GoldenG4        = `{"schema":"urnetwork-client-key-registration-v2","domain":{"chain_id":945,"genesis_hash":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32],"netuid":521,"coordinator":"0x00112233445566778899aabbccddeeff00112233","settlement_vault":"0x445566778899aabbccddeeff0011223344556677","deployment_id_hash":[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33],"policy_hash":[3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34],"no_id":7},"client_id":[16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31],"generation":4,"present":true,"public_key":[128,129,130,131,132,133,134,135,136,137,138,139,140,141,142,143,144,145,146,147,148,149,150,151,152,153,154,155,156,157,158,159],"previous_hash":[11,117,143,111,211,198,193,199,125,109,255,145,55,67,207,8,168,76,216,161,52,28,140,15,174,122,161,85,183,24,4,87],"effective_boundary":{"epoch":5,"block":1004,"hash":[64,65,66,67,68,69,70,71,72,73,74,75,76,77,78,79,80,81,82,83,84,85,86,87,88,89,90,91,92,93,94,95]},"signer":"0xf2fdd092e615e638930d31467ededb0fd15696b0","signature":[184,36,22,232,9,163,135,51,70,195,17,114,250,82,54,153,250,17,36,148,48,64,144,253,97,172,13,54,220,58,70,96,67,89,13,188,133,227,103,34,101,4,203,202,164,152,170,240,47,24,217,0,211,78,210,145,201,71,73,180,81,10,20,58,0]}`
	clientKeyV2GoldenN1        = `{"schema":"urnetwork-client-key-registration-v2","domain":{"chain_id":945,"genesis_hash":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32],"netuid":521,"coordinator":"0x00112233445566778899aabbccddeeff00112233","settlement_vault":"0x445566778899aabbccddeeff0011223344556677","deployment_id_hash":[2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33],"policy_hash":[3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34],"no_id":7},"client_id":[48,49,50,51,52,53,54,55,56,57,58,59,60,61,62,63],"generation":1,"present":true,"public_key":[160,161,162,163,164,165,166,167,168,169,170,171,172,173,174,175,176,177,178,179,180,181,182,183,184,185,186,187,188,189,190,191],"previous_hash":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0],"effective_boundary":{"epoch":5,"block":1004,"hash":[64,65,66,67,68,69,70,71,72,73,74,75,76,77,78,79,80,81,82,83,84,85,86,87,88,89,90,91,92,93,94,95]},"signer":"0xf2fdd092e615e638930d31467ededb0fd15696b0","signature":[234,55,103,141,144,57,168,209,242,207,31,241,46,173,76,172,12,195,233,143,159,70,148,151,62,186,178,163,213,27,64,80,26,114,13,73,101,246,24,219,152,112,36,11,180,71,54,46,61,246,58,254,233,197,211,217,164,157,247,76,116,44,62,254,0]}`
	clientKeyV2GoldenG3Digest  = "0d8df4efdcfe9d0faa5d7199d23d50505150b59312dc18dd6baba3fc0d33c60a"
	clientKeyV2GoldenG3Content = "0b758f6fd3c6c1c77d6dff913743cf08a84cd8a1341c8c0fae7aa155b7180457"
	clientKeyV2GoldenG4Content = "f0dfee7cb89c130b7b4662ebae8d801e5455117e44362b68fadae903f48bec69"
	clientKeyV2GoldenN1Content = "e9886ddbfc64f51a87425b1f0fe22eb558af747e710b349e813d7c8a4b4e3a76"
)

func clientKeyV2GoldenSigner(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := crypto.HexToECDSA(clientKeyV2GoldenSignerHex)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// Signing the golden fields reproduces the golden bytes, digest and content
// hash, and the decoders read them back exactly.
func TestClientKeyRegistrationV2GoldenVector(t *testing.T) {
	v1, err := DecodeClientKeyRegistration([]byte(clientKeyV2GoldenV1G2))
	if err != nil {
		t.Fatal(err)
	}
	golden, err := DecodeClientKeyRegistrationV2([]byte(clientKeyV2GoldenG3))
	if err != nil {
		t.Fatal(err)
	}
	signed := ClientKeyRegistrationV2{Domain: v1.Domain, ClientID: v1.ClientID, Generation: 3, Present: true, PublicKey: v1.PublicKey, EffectiveBoundary: ClientKeyEffectiveBoundary{Epoch: 4, Block: 1003, Hash: v1.EffectiveBoundary.Hash}}
	signed.PreviousHash, err = v1.ContentHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := SignClientKeyRegistrationV2(&signed, clientKeyV2GoldenSigner(t)); err != nil {
		t.Fatal(err)
	}
	if signed != golden {
		t.Fatalf("signing the golden fields differs from the golden registration\n got %+v\nwant %+v", signed, golden)
	}
	encoded, err := signed.Bytes()
	if err != nil || string(encoded) != clientKeyV2GoldenG3 {
		t.Fatalf("canonical bytes differ: %v\n got %s\nwant %s", err, encoded, clientKeyV2GoldenG3)
	}
	digest, err := signed.Digest()
	if err != nil || hex.EncodeToString(digest[:]) != clientKeyV2GoldenG3Digest {
		t.Fatalf("signing digest differs: %v %x", err, digest)
	}
	for _, golden := range []struct{ encoded, content string }{{clientKeyV2GoldenG3, clientKeyV2GoldenG3Content}, {clientKeyV2GoldenG4, clientKeyV2GoldenG4Content}, {clientKeyV2GoldenN1, clientKeyV2GoldenN1Content}} {
		registration, err := DecodeClientKeyHistoryRegistration([]byte(golden.encoded))
		if err != nil || registration.Version() != 2 {
			t.Fatalf("golden v2 registration does not decode: %v", err)
		}
		hash, err := registration.ContentHash()
		if err != nil || hex.EncodeToString(hash[:]) != golden.content || sha256.Sum256([]byte(golden.encoded)) != hash {
			t.Fatalf("content hash differs: %v %x", err, hash)
		}
		if bytes.Contains([]byte(golden.encoded), []byte("network_id")) {
			t.Fatal("a v2 registration names an account field")
		}
	}
	// generation two (v1) -> three (the step) -> four (a v2 rotation)
	history := []string{clientKeyV2GoldenV1G2, clientKeyV2GoldenG3, clientKeyV2GoldenG4}
	var prior *ClientKeyHistoryRegistration
	for index, encoded := range history {
		registration, err := DecodeClientKeyHistoryRegistration([]byte(encoded))
		if err != nil {
			t.Fatal(err)
		}
		if prior != nil {
			if err := registration.Follows(prior); err != nil {
				t.Fatalf("golden generation %d does not follow: %v", index, err)
			}
		}
		prior = &registration
	}
	// the v1 generation two was not a served start; generation three is
	n1, err := DecodeClientKeyHistoryRegistration([]byte(clientKeyV2GoldenN1))
	if err != nil || n1.StartsServedHistory() != nil || n1.Generation() != 1 {
		t.Fatalf("a client first registered under v2 starts its history: %v", err)
	}
}

// Each decoder reads only its own schema. payoutartifact reads close reports'
// registrations with the v1 decoder, so a v2 registration never satisfies a
// v1-epoch network check.
func TestClientKeyRegistrationV2DecodersKeepSchemasApart(t *testing.T) {
	if _, err := DecodeClientKeyRegistration([]byte(clientKeyV2GoldenG3)); err == nil {
		t.Fatal("the v1 decoder read a v2 registration")
	}
	if _, err := DecodeClientKeyRegistrationV2([]byte(clientKeyV2GoldenV1G2)); err == nil {
		t.Fatal("the v2 decoder read a v1 registration")
	}
	renamed := strings.Replace(clientKeyV2GoldenG3, ClientKeyRegistrationV2Schema, ClientKeyRegistrationSchema, 1)
	if _, err := DecodeClientKeyHistoryRegistration([]byte(renamed)); err == nil {
		t.Fatal("a v2 body under the v1 schema decoded")
	}
	withNetwork := strings.Replace(clientKeyV2GoldenG3, `"generation":`, `"network_id":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16],"generation":`, 1)
	if _, err := DecodeClientKeyHistoryRegistration([]byte(withNetwork)); err == nil {
		t.Fatal("a v2 registration with an account field decoded")
	}
	for _, encoded := range []string{"", "{}", `{"schema":"urnetwork-client-key-registration-v3"}`, clientKeyV2GoldenG3 + " "} {
		if registration, err := DecodeClientKeyHistoryRegistration([]byte(encoded)); err == nil || registration != (ClientKeyHistoryRegistration{}) {
			t.Fatalf("%q decoded", encoded)
		}
	}
}

// The step re-states the v1 head; v2 then changes keys as v1 did, and nothing
// returns to v1.
func TestClientKeyRegistrationV2StepRestatesItsV1Head(t *testing.T) {
	v1, key := newClientKeyHistoryTestRegistration(t)
	v1Hash, err := v1.ContentHash()
	if err != nil {
		t.Fatal(err)
	}
	step := ClientKeyRegistrationV2{Domain: v1.Domain, ClientID: v1.ClientID, Generation: 2, Present: true, PublicKey: v1.PublicKey, PreviousHash: v1Hash, EffectiveBoundary: v1.EffectiveBoundary}
	if err := SignClientKeyRegistrationV2(&step, key); err != nil {
		t.Fatal(err)
	}
	if err := step.Continues(v1); err != nil {
		t.Fatal(err)
	}
	prior := v1.AsHistory()
	if err := step.AsHistory().Follows(&prior); err != nil {
		t.Fatal(err)
	}
	mutations := map[string]func(*ClientKeyRegistrationV2){
		"changed key":      func(next *ClientKeyRegistrationV2) { next.PublicKey[0] ^= 1 },
		"withdrawn key":    func(next *ClientKeyRegistrationV2) { next.Present, next.PublicKey = false, [32]byte{} },
		"skipped":          func(next *ClientKeyRegistrationV2) { next.Generation = 3 },
		"relinked":         func(next *ClientKeyRegistrationV2) { next.PreviousHash[0] ^= 1 },
		"other client":     func(next *ClientKeyRegistrationV2) { next.ClientID[1] = 1 },
		"other domain":     func(next *ClientKeyRegistrationV2) { next.Domain.PolicyHash[1] = 1 },
		"rolled back":      func(next *ClientKeyRegistrationV2) { next.EffectiveBoundary.Block-- },
		"same block moved": func(next *ClientKeyRegistrationV2) { next.EffectiveBoundary.Hash[1] = 1 },
	}
	for name, mutate := range mutations {
		next := step
		mutate(&next)
		if err := SignClientKeyRegistrationV2(&next, key); err != nil {
			t.Fatal(err)
		}
		if err := next.Continues(v1); err == nil {
			t.Fatalf("%s step continued its v1 head", name)
		}
	}
	// a v2 rotation follows the step; re-stating the same key does not
	rotation := ClientKeyRegistrationV2{Domain: step.Domain, ClientID: step.ClientID, Generation: 3, Present: true, PublicKey: [32]byte{0x55}, EffectiveBoundary: ClientKeyEffectiveBoundary{Epoch: 1, Block: 71, Hash: [32]byte{10}}}
	rotation.PreviousHash, err = step.ContentHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := SignClientKeyRegistrationV2(&rotation, key); err != nil {
		t.Fatal(err)
	}
	if err := rotation.Follows(&step); err != nil {
		t.Fatal(err)
	}
	repeated := rotation
	repeated.PublicKey = step.PublicKey
	if err := SignClientKeyRegistrationV2(&repeated, key); err != nil {
		t.Fatal(err)
	}
	if err := repeated.Follows(&step); err == nil {
		t.Fatal("a v2 generation repeated its predecessor's key")
	}
	// a second v1 -> v2 step from v2 is a v1 continuation of v2: refused
	back := v1
	back.Generation, back.PublicKey = 3, [32]byte{0x66}
	back.PreviousHash, err = step.ContentHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := SignClientKeyRegistration(&back, key); err != nil {
		t.Fatal(err)
	}
	stepHistory := step.AsHistory()
	if err := back.AsHistory().Follows(&stepHistory); err == nil {
		t.Fatal("a history returned from v2 to v1")
	}
}

// A served history starts at generation one or at a v2 generation whose v1
// predecessor is withheld; a v1 history cannot start past generation one.
func TestClientKeyHistoryServedStarts(t *testing.T) {
	v1, key := newClientKeyHistoryTestRegistration(t)
	if err := v1.AsHistory().StartsServedHistory(); err != nil {
		t.Fatal(err)
	}
	second := v1
	second.Generation, second.PublicKey = 2, [32]byte{0x44}
	second.PreviousHash, _ = v1.ContentHash()
	if err := SignClientKeyRegistration(&second, key); err != nil {
		t.Fatal(err)
	}
	if err := second.AsHistory().StartsServedHistory(); err == nil {
		t.Fatal("a v1 history was served without its first generation")
	}
	step := ClientKeyRegistrationV2{Domain: second.Domain, ClientID: second.ClientID, Generation: 3, Present: true, PublicKey: second.PublicKey, EffectiveBoundary: second.EffectiveBoundary}
	step.PreviousHash, _ = second.ContentHash()
	if err := SignClientKeyRegistrationV2(&step, key); err != nil {
		t.Fatal(err)
	}
	if err := step.AsHistory().StartsServedHistory(); err != nil {
		t.Fatal(err)
	}
	step.Signature[0] ^= 1
	if err := step.AsHistory().StartsServedHistory(); err == nil {
		t.Fatal("an unsigned v2 start was served")
	}
	if err := (ClientKeyHistoryRegistration{}).StartsServedHistory(); err == nil {
		t.Fatal("an empty generation started a history")
	}
}

// One observation schema names a v1 or a v2 head.
func TestClientKeyObservationVerifiesAV2Head(t *testing.T) {
	v1, key := newClientKeyHistoryTestRegistration(t)
	step := ClientKeyRegistrationV2{Domain: v1.Domain, ClientID: v1.ClientID, Generation: 2, Present: true, PublicKey: v1.PublicKey, EffectiveBoundary: v1.EffectiveBoundary}
	step.PreviousHash, _ = v1.ContentHash()
	if err := SignClientKeyRegistrationV2(&step, key); err != nil {
		t.Fatal(err)
	}
	hash, err := step.ContentHash()
	if err != nil {
		t.Fatal(err)
	}
	observation := ClientKeyObservation{
		Domain: step.Domain, ClientID: step.ClientID, Generation: step.Generation, RegistrationHash: hash,
		Request: ClientKeyObservationRequest{ClientID: step.ClientID, ValidatorHotkey: [32]byte{11}, NativeBlock: 80, NativeHash: [32]byte{12}, NativeEpoch: 3, DecisionBoundary: ClientKeyEffectiveBoundary{Epoch: 1, Block: 79, Hash: [32]byte{13}}, Nonce: [32]byte{14}},
	}
	if err := SignClientKeyObservation(&observation, key); err != nil {
		t.Fatal(err)
	}
	if err := observation.VerifyHistoryRegistration(step.AsHistory(), step.Domain, observation.Request, step.Signer, observation.Signer); err != nil {
		t.Fatal(err)
	}
	if err := observation.VerifyHistoryRegistration(v1.AsHistory(), v1.Domain, observation.Request, v1.Signer, observation.Signer); err == nil {
		t.Fatal("an observation of the v2 head verified the v1 generation before it")
	}
	if err := observation.VerifyHistoryRegistration(step.AsHistory(), step.Domain, observation.Request, common.Address{66}, observation.Signer); err == nil {
		t.Fatal("an observation verified under another registration signer")
	}
}

// A registration wrapper's kind names its payload's schema.
func TestClientKeyRegistrationEvidenceKindMatchesSchema(t *testing.T) {
	v1, key := newClientKeyHistoryTestRegistration(t)
	// a wrapper names its deployment, which the domain hashes
	deployment := "client-key-v2-test"
	v1.Domain.DeploymentIDHash = sha256.Sum256([]byte(deployment))
	domain := v1.Domain
	if err := SignClientKeyRegistration(&v1, key); err != nil {
		t.Fatal(err)
	}
	step := ClientKeyRegistrationV2{Domain: domain, ClientID: v1.ClientID, Generation: 2, Present: true, PublicKey: v1.PublicKey, EffectiveBoundary: v1.EffectiveBoundary}
	step.PreviousHash, _ = v1.ContentHash()
	if err := SignClientKeyRegistrationV2(&step, key); err != nil {
		t.Fatal(err)
	}
	v1Bytes, err := v1.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	v2Bytes, err := step.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		kind    string
		payload []byte
		ok      bool
		version int
	}{
		{ClientKeyRegistrationEvidenceKind, v1Bytes, true, 1},
		{ClientKeyRegistrationV2EvidenceKind, v2Bytes, true, 2},
		{ClientKeyRegistrationEvidenceKind, v2Bytes, false, 0},
		{ClientKeyRegistrationV2EvidenceKind, v1Bytes, false, 0},
		{ClientKeyObservationEvidenceKind, v2Bytes, false, 0},
	} {
		encoded := clientKeyTestEvidence(t, domain, deployment, test.kind, test.payload)
		_, registration, err := DecodeClientKeyRegistrationEvidence(encoded, domain)
		if (err == nil) != test.ok || registration.Version() != test.version {
			t.Fatalf("kind %s with a v%d payload: err=%v version=%d", test.kind, test.version, err, registration.Version())
		}
	}
}

// The public evidence wrapper as server/startifact writes it.
func clientKeyTestEvidence(t *testing.T, domain ClientKeyHistoryDomain, deployment, kind string, payload []byte) []byte {
	t.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("13", 32))
	if err != nil {
		t.Fatal(err)
	}
	envelope := ClientKeyEvidenceEnvelope{Schema: "urnetwork-release-evidence-v1", DeploymentID: deployment, ChainID: domain.ChainID, GenesisHash: "0x" + hex.EncodeToString(domain.GenesisHash[:]), Netuid: domain.Netuid, Kind: kind, CreatedAt: "2026-12-12T00:00:00Z", Payload: payload, Signer: crypto.PubkeyToAddress(key.PublicKey)}
	unsigned, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(unsigned)
	signature, err := crypto.Sign(hash[:], key)
	if err != nil {
		t.Fatal(err)
	}
	envelope.ContentHash, envelope.Signature = "sha256:"+hex.EncodeToString(hash[:]), "0x"+hex.EncodeToString(signature)
	encoded, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
