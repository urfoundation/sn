package solana

import (
	"bytes"
	"math/rand/v2"
	"testing"

	binary "github.com/gagliardetto/binary"
	solanago "github.com/solana-foundation/solana-go/v2"
)

// The shortest form of a compact-u16 reads; a longer form of the same value,
// which ends in a zero byte after the first, is refused, as Solana refuses it.
func TestCompactU16RefusesLongerForms(t *testing.T) {
	for _, c := range []struct {
		encoded []byte
		value   int
	}{
		{encoded: []byte{0x00}, value: 0},
		{encoded: []byte{0x01}, value: 1},
		{encoded: []byte{0x7f}, value: 127},
		{encoded: []byte{0x80, 0x01}, value: 128},
		{encoded: []byte{0xff, 0x7f}, value: 16383},
		{encoded: []byte{0x80, 0x80, 0x01}, value: 16384},
		{encoded: []byte{0xff, 0xff, 0x03}, value: 65535},
	} {
		r := &reader{b: c.encoded}
		if got := r.compactU16(); r.err != nil || got != c.value || r.i != len(c.encoded) {
			t.Errorf("%x read as %d from %d bytes, %v, want %d", c.encoded, got, r.i, r.err, c.value)
		}
	}
	for _, encoded := range [][]byte{
		{0x80, 0x00},
		{0x81, 0x00},
		{0xff, 0x00},
		{0x80, 0x80, 0x00},
		{0x81, 0x80, 0x00},
		{0xff, 0xff, 0x00},
	} {
		r := &reader{b: encoded}
		if got := r.compactU16(); r.err == nil {
			t.Errorf("%x, a longer form, read as %d", encoded, got)
		}
	}
}

// A transaction with any of its counts or lengths in a longer form is refused,
// here and by solana-go.
func TestParseTransactionRefusesLongerCompactU16(t *testing.T) {
	raw := legacyTx(MustPublicKey(cold))
	if _, err := ParseTransaction(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := solanago.TransactionFromBytes(raw); err != nil {
		t.Fatalf("CONTROL FAILED: solana-go refuses the transaction: %v", err)
	}
	// where legacyTx writes each compact-u16, and its value
	for _, c := range []struct {
		name  string
		at    int
		value byte
	}{
		{name: "signature count", at: 0, value: 1},
		{name: "key count", at: 1 + 64 + 3, value: 2},
		{name: "instruction count", at: 1 + 64 + 3 + 1 + 2*32 + 32, value: 1},
		{name: "account index count", at: 1 + 64 + 3 + 1 + 2*32 + 32 + 2, value: 1},
		{name: "data length", at: 1 + 64 + 3 + 1 + 2*32 + 32 + 4, value: 0},
	} {
		if raw[c.at] != c.value {
			t.Fatalf("CONTROL FAILED: the %s is not at %d", c.name, c.at)
		}
		longer := bytes.Join([][]byte{raw[:c.at], {c.value | 0x80, 0x00}, raw[c.at+1:]}, nil)
		if _, err := ParseTransaction(longer); err == nil {
			t.Errorf("the %s in a longer form was parsed: %x", c.name, longer)
		}
		if _, err := solanago.TransactionFromBytes(longer); err == nil {
			t.Errorf("CONTROL FAILED: solana-go parsed the %s in a longer form", c.name)
		}
	}
}

// The reader takes and refuses what solana-go's compact-u16 decoder
// (gagliardetto/binary, which solana-go decodes transactions with) takes and
// refuses, with the same value and length: every input of one and two bytes,
// and of three with the edge values and a random byte at the end.
func TestCompactU16MatchesSolanaGo(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	accepted, refused := 0, 0
	check := func(encoded []byte) {
		want, size, wantErr := binary.DecodeCompactU16(encoded)
		r := &reader{b: encoded}
		got := r.compactU16()
		if (r.err == nil) != (wantErr == nil) || r.err == nil && (got != want || r.i != size) {
			t.Fatalf("%x read as %d from %d bytes, %v; solana-go %d from %d, %v", encoded, got, r.i, r.err, want, size, wantErr)
		}
		if r.err == nil {
			accepted++
		} else {
			refused++
		}
	}
	check(nil)
	for first := range 256 {
		check([]byte{byte(first)})
		for second := range 256 {
			check([]byte{byte(first), byte(second)})
			for _, third := range []byte{0x00, 0x01, 0x03, 0x04, 0x7f, 0x80, 0x81, 0xff, byte(random.Uint32())} {
				check([]byte{byte(first), byte(second), third})
			}
		}
	}
	if accepted < 1<<16 || refused < 1<<16 {
		t.Errorf("%d accepted and %d refused", accepted, refused)
	}
}
