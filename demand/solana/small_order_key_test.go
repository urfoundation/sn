package solana

import (
	"crypto/ed25519"
	"testing"
)

// A fee payer of small order never signed: before
// connect/protocol.VerifyEd25519, SignedBy accepted the identity key with
// R = B, S = 1, which crypto/ed25519 verifies over any message.
func TestSignedByRefusesSmallOrderSigner(t *testing.T) {
	var feePayer PublicKey
	feePayer[0] = 0x01
	var signature [64]byte
	signature[0] = 0x58
	for i := 1; i < 32; i += 1 {
		signature[i] = 0x66
	}
	signature[32] = 0x01
	message := []byte("synthetic transaction message")
	if !ed25519.Verify(ed25519.PublicKey(feePayer[:]), message, signature[:]) {
		t.Fatalf("crypto/ed25519 no longer accepts the identity-key forgery")
	}
	transaction := &Transaction{
		Signatures:            [][64]byte{signature},
		Message:               message,
		Version:               0,
		NumRequiredSignatures: 1,
		StaticKeys:            []PublicKey{feePayer},
	}
	if transaction.SignedBy(transaction.FeePayer()) {
		t.Fatalf("a transaction forged under the identity fee payer is signed")
	}
}
