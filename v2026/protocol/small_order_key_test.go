package protocol

// A small-order ed25519 key never verifies where the key is the signer's own
// claim: a binding's or revocation's client key, a validator's VPK in a class
// or upload header, an evidence header or activation. Before
// connect/protocol.VerifyEd25519 each accepted the identity key with R = B,
// S = 1, which crypto/ed25519 verifies over any message, so anyone could sign
// for it.

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

// The identity key, and a signature crypto/ed25519 accepts under it over any
// message.
func smallOrderTestIdentityKeyForgery() ([32]byte, []byte) {
	publicKey := [32]byte{0x01}
	signature := make([]byte, ed25519.SignatureSize)
	signature[0] = 0x58
	for i := 1; i < 32; i += 1 {
		signature[i] = 0x66
	}
	signature[32] = 0x01
	return publicKey, signature
}

func TestFleetBindingAndRevokeRefuseSmallOrderClientKey(t *testing.T) {
	publicKey, signature := smallOrderTestIdentityKeyForgery()
	if !ed25519.Verify(ed25519.PublicKey(publicKey[:]), []byte("synthetic"), signature) {
		t.Fatalf("crypto/ed25519 no longer accepts the identity-key forgery")
	}
	binding := FleetBinding{ChainID: 945, Netuid: 17, Generation: 1, ValidFromEpoch: 1, ValidToEpoch: 2, ClientKey: publicKey}
	binding.Coordinator[0], binding.FleetID[0], binding.Hotkey[0], binding.ClientID[0], binding.CommitmentHash[0] = 0x0a, 0x0b, 0x0c, 0x0d, 0x0e
	if _, err := binding.Digest(); err != nil {
		t.Fatal(err)
	}
	if binding.VerifyClient(signature) {
		t.Errorf("a binding forged under the identity client key verifies")
	}
	revoke := FleetRevoke{ChainID: 945, Netuid: 17, Generation: 1, EffectiveEpoch: 2}
	revoke.Coordinator[0], revoke.ClientID[0] = 0x0a, 0x0d
	if _, err := revoke.Digest(); err != nil {
		t.Fatal(err)
	}
	if revoke.VerifyClient(publicKey[:], signature) {
		t.Errorf("a revocation forged under the identity client key verifies")
	}
}

func TestValidatorHeadersRefuseSmallOrderVpk(t *testing.T) {
	publicKey, signature := smallOrderTestIdentityKeyForgery()
	forgedHeader := func(payload []byte) string {
		return base64.RawURLEncoding.EncodeToString(append(payload, signature...))
	}

	class, _ := validatorClassTestIntent(t)
	class.VPK = publicKey
	classPayload, err := class.Payload()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyValidatorClassHeader(forgedHeader(classPayload)); err == nil {
		t.Errorf("a class header forged under the identity VPK verifies")
	}

	upload, _ := validatorAttemptUploadIntentFixture()
	upload.VPK = publicKey
	uploadPayload, err := upload.Payload()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyValidatorAttemptUploadHeader(forgedHeader(uploadPayload)); err == nil {
		t.Errorf("an upload header forged under the identity VPK verifies")
	}

	header, _, _ := validatorEvidenceFixture(t)
	header.VPK = publicKey
	if _, err := header.Digest(); err != nil {
		t.Fatal(err)
	}
	if header.VerifyVPK(signature) {
		t.Errorf("an evidence header forged under the identity VPK verifies")
	}

	activation, _, _ := validatorEvidenceActivationFixture(t)
	activation.VPK = publicKey
	if _, err := activation.Digest(); err != nil {
		t.Fatal(err)
	}
	if activation.VerifyVPK(signature) {
		t.Errorf("an evidence activation forged under the identity VPK verifies")
	}
}
