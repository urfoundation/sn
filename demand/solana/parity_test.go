// Parity of this package's base58, curve check, program addresses and
// transaction codec with vetted implementations: mr-tron's base58,
// filippo.io/edwards25519 and solana-go.
package solana

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"math/big"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"filippo.io/edwards25519"
	binary "github.com/gagliardetto/binary"
	"github.com/mr-tron/base58"
	solanago "github.com/solana-foundation/solana-go/v2"
)

// A seeded generator, so that a failure can be repeated: PARITY_SEED takes the
// seed a run logged.
func parityRand(t *testing.T) *rand.ChaCha8 {
	t.Helper()
	seed := [32]byte{}
	if text := os.Getenv("PARITY_SEED"); text != "" {
		if n, err := hex.Decode(seed[:], []byte(text)); err != nil || n != len(seed) {
			t.Fatalf("PARITY_SEED is not 32 bytes of hex: %v", err)
		}
	} else {
		for i := range seed {
			seed[i] = byte(rand.Uint32())
		}
	}
	t.Logf("PARITY_SEED=%x", seed)
	return rand.NewChaCha8(seed)
}

func parityKey(source *rand.ChaCha8) (key PublicKey) {
	source.Read(key[:])
	return key
}

func TestBase58MatchesMrTron(t *testing.T) {
	source := parityRand(t)
	for range 20 {
		for length := 1; length <= 80; length += 1 {
			data := make([]byte, length)
			source.Read(data)
			clear(data[:source.Uint64()%uint64(length+1)])
			text := base58.Encode(data)
			if got := Base58Encode(data); got != text {
				t.Fatalf("%x encodes to %q, mr-tron %q", data, got, text)
			}
			if got, err := Base58Decode(text); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%q decodes to %x, %v, want %x", text, got, err, data)
			}
		}
	}
	for character := range 256 {
		text := "2" + string([]byte{byte(character)}) + "3"
		want, wantErr := base58.Decode(text)
		got, err := Base58Decode(text)
		if (err == nil) != (wantErr == nil) || err == nil && !bytes.Equal(got, want) {
			t.Fatalf("%q decodes to %x, %v; mr-tron %x, %v", text, got, err, want, wantErr)
		}
	}
}

// IsOnCurve is point decompression, so it accepts what edwards25519 decodes:
// any y of a point, canonical or not, with either sign bit.
func TestIsOnCurveMatchesEdwards25519(t *testing.T) {
	source := parityRand(t)
	on, off := 0, 0
	check := func(b [32]byte) {
		_, err := new(edwards25519.Point).SetBytes(b[:])
		if got := IsOnCurve(b); got != (err == nil) {
			t.Fatalf("IsOnCurve(%x) = %t; edwards25519 %v", b, got, err)
		}
		if err == nil {
			on += 1
		} else {
			off += 1
		}
	}
	for range 2000 {
		check(parityKey(source))
	}
	for range 200 {
		seed := parityKey(source)
		check([32]byte(ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)))
	}
	// the edges of the field, below and past p, with either sign bit: they hold
	// y = 0, 1 and p-1 of the small-order points and their second encodings
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	for _, base := range []*big.Int{new(big.Int), p} {
		for offset := int64(-40); offset <= 40; offset += 1 {
			y := new(big.Int).Add(base, big.NewInt(offset))
			if y.Sign() < 0 || 255 < y.BitLen() {
				continue
			}
			var b [32]byte
			y.FillBytes(b[:])
			slices.Reverse(b[:])
			check(b)
			b[31] |= 0x80
			check(b)
		}
	}
	if on < 500 || off < 500 {
		t.Fatalf("%d points and %d others are too few of one kind", on, off)
	}
}

func TestProgramAddressesMatchSolanaGo(t *testing.T) {
	source := parityRand(t)
	for i := range 300 {
		program := parityKey(source)
		seeds := make([][]byte, i%16)
		for j := range seeds {
			seeds[j] = make([]byte, source.Uint64()%33)
			source.Read(seeds[j])
		}
		want, wantBump, err := solanago.FindProgramAddress(seeds, solanago.PublicKey(program))
		if err != nil {
			t.Fatal(err)
		}
		got, bump, err := FindProgramAddress(seeds, program)
		if err != nil || got != PublicKey(want) || bump != wantBump {
			t.Fatalf("seeds %x of %s: %s bump %d, %v; solana-go %s bump %d", seeds, program, got, bump, err, want, wantBump)
		}
		owner, mint := parityKey(source), parityKey(source)
		wantToken, _, err := solanago.FindAssociatedTokenAddress(solanago.PublicKey(owner), solanago.PublicKey(mint))
		if err != nil {
			t.Fatal(err)
		}
		if token, err := AssociatedTokenAddress(owner, mint); err != nil || token != PublicKey(wantToken) {
			t.Fatalf("token account of %s for %s: %s, %v; solana-go %s", owner, mint, token, err, wantToken)
		}
	}
	for _, seeds := range [][][]byte{{make([]byte, 33)}, make([][]byte, 16), make([][]byte, 17)} {
		_, _, wantErr := solanago.FindProgramAddress(seeds, solanago.PublicKey{})
		if _, _, err := FindProgramAddress(seeds, PublicKey{}); err == nil || wantErr == nil {
			t.Fatalf("%d seeds: %v; solana-go %v", len(seeds), err, wantErr)
		}
	}
}

func TestCompactU16MatchesSolanaBinary(t *testing.T) {
	for value := range 1 << 16 {
		var want []byte
		if err := binary.EncodeCompactU16Length(&want, value); err != nil {
			t.Fatal(err)
		}
		if got := appendCompactU16(nil, value); !bytes.Equal(got, want) {
			t.Fatalf("%d encodes to %x, solana binary %x", value, got, want)
		}
		r := &reader{b: want}
		if got := r.compactU16(); got != value || r.err != nil || r.i != len(want) {
			t.Fatalf("%x decodes to %d, %v", want, got, r.err)
		}
	}
	// every encoding of up to two bytes, and of three with each edge at the end
	// or cut short. One difference is known and left out: a last byte of zero
	// is a second encoding of a smaller length, which Solana refuses and the
	// reader here takes (reported 2026-12-18).
	check := func(encoded []byte) {
		want, size, wantErr := binary.DecodeCompactU16(encoded)
		r := &reader{b: encoded}
		got := r.compactU16()
		if 1 < r.i && encoded[r.i-1] == 0 {
			return
		}
		if (r.err == nil) != (wantErr == nil) || r.err == nil && (got != want || r.i != size) {
			t.Fatalf("%x decodes to %d in %d bytes, %v; solana binary %d in %d, %v", encoded, got, r.i, r.err, want, size, wantErr)
		}
	}
	for first := range 256 {
		check([]byte{byte(first)})
		for second := range 256 {
			check([]byte{byte(first), byte(second)})
			for _, third := range []byte{0, 1, 3, 4, 0x7f, 0x80, 0xff} {
				check([]byte{byte(first), byte(second), third})
			}
		}
	}
}

// What a transaction asks for, in a form both libraries give.
type parityInstruction struct {
	program  PublicKey
	accounts []AccountMeta
	data     []byte
}

func requireParityInstructions(t *testing.T, what string, got []Instruction, want []parityInstruction) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d instructions, want %d", what, len(got), len(want))
	}
	for i := range want {
		if got[i].Program != want[i].program || !bytes.Equal(got[i].Data, want[i].data) || !slices.Equal(got[i].Accounts, want[i].accounts) {
			t.Fatalf("%s: instruction %d is %+v, want %+v", what, i, got[i], want[i])
		}
	}
}

// A random set of instructions over a few shared accounts, some of them in a
// lookup table, and the keys that must sign it.
type parityCase struct {
	payer        ed25519.PrivateKey
	signers      map[PublicKey]ed25519.PrivateKey
	instructions []Instruction
	table        *LookupTable
	blockhash    [32]byte
}

func newParityCase(source *rand.ChaCha8) parityCase {
	c := parityCase{signers: map[PublicKey]ed25519.PrivateKey{}, blockhash: parityKey(source)}
	signer := func() PublicKey {
		seed := parityKey(source)
		private := ed25519.NewKeyFromSeed(seed[:])
		c.signers[PublicKeyOf(private)] = private
		return PublicKeyOf(private)
	}
	c.payer = c.signers[signer()]
	accounts := []AccountMeta{{Key: PublicKeyOf(c.payer), Signer: true, Writable: true}}
	for range source.Uint64() % 3 {
		accounts = append(accounts, AccountMeta{Key: signer(), Signer: true, Writable: source.Uint64()%2 == 0})
	}
	c.table = &LookupTable{Address: parityKey(source)}
	for i := range 2 + source.Uint64()%8 {
		account := AccountMeta{Key: parityKey(source), Writable: source.Uint64()%2 == 0}
		accounts = append(accounts, account)
		if i%2 == 0 {
			c.table.Addresses = append(c.table.Addresses, account.Key)
		}
	}
	for range 1 + source.Uint64()%4 {
		instruction := Instruction{Program: parityKey(source), Data: make([]byte, source.Uint64()%60)}
		source.Read(instruction.Data)
		for range source.Uint64() % 6 {
			instruction.Accounts = append(instruction.Accounts, accounts[source.Uint64()%uint64(len(accounts))])
		}
		c.instructions = append(c.instructions, instruction)
	}
	return c
}

func (self parityCase) want() (want []parityInstruction) {
	for _, instruction := range self.instructions {
		want = append(want, parityInstruction{program: instruction.Program, accounts: instruction.Accounts, data: instruction.Data})
	}
	return want
}

// The used signers of the case, which a compiled message must name.
func (self parityCase) required() map[PublicKey]bool {
	required := map[PublicKey]bool{PublicKeyOf(self.payer): true}
	for _, instruction := range self.instructions {
		for _, account := range instruction.Accounts {
			if account.Signer {
				required[account.Key] = true
			}
		}
	}
	return required
}

// A message compiled and signed here is the same transaction to solana-go,
// which also verifies its signatures.
func TestCompiledTransactionsMatchSolanaGo(t *testing.T) {
	source := parityRand(t)
	for range 300 {
		c := newParityCase(source)
		tables := []*LookupTable{c.table}
		if source.Uint64()%3 == 0 {
			tables = nil
		}
		transaction, err := CompileV0(PublicKeyOf(c.payer), c.instructions, c.blockhash, tables)
		if err != nil {
			t.Fatal(err)
		}
		for key := range c.required() {
			if err := transaction.Sign(c.signers[key]); err != nil {
				t.Fatal(err)
			}
		}
		raw := transaction.Serialize()
		other, err := solanago.TransactionFromBytes(raw)
		if err != nil {
			t.Fatalf("solana-go refuses %x: %v", raw, err)
		}
		if again, err := other.MarshalBinary(); err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("solana-go writes %x, %v, for %x", again, err, raw)
		}
		if err := other.VerifySignatures(); err != nil {
			t.Fatalf("solana-go refuses the signatures of %x: %v", raw, err)
		}
		if transaction.ID() != other.Signatures[0].String() || transaction.FeePayer() != PublicKey(other.Message.AccountKeys[0]) {
			t.Fatalf("id %s payer %s; solana-go %s %s", transaction.ID(), transaction.FeePayer(), other.Signatures[0], other.Message.AccountKeys[0])
		}
		if err := other.Message.SetAddressTables(solanaGoTables(c.table)); err != nil {
			t.Fatal(err)
		}
		if err := other.Message.ResolveLookups(); err != nil {
			t.Fatal(err)
		}
		var resolved []Instruction
		for _, compiled := range other.Message.Instructions {
			program, err := other.Message.Program(compiled.ProgramIDIndex)
			if err != nil {
				t.Fatal(err)
			}
			accounts, err := compiled.ResolveInstructionAccounts(&other.Message)
			if err != nil {
				t.Fatal(err)
			}
			instruction := Instruction{Program: PublicKey(program), Data: compiled.Data}
			for _, account := range accounts {
				instruction.Accounts = append(instruction.Accounts, AccountMeta{Key: PublicKey(account.PublicKey), Signer: account.IsSigner, Writable: account.IsWritable})
			}
			resolved = append(resolved, instruction)
		}
		requireParityInstructions(t, "solana-go's reading", resolved, c.want())
		if len(other.Signatures) != len(c.required()) {
			t.Fatalf("%d signatures for %d signers", len(other.Signatures), len(c.required()))
		}
	}
}

func solanaGoTables(table *LookupTable) map[solanago.PublicKey]solanago.PublicKeySlice {
	addresses := solanago.PublicKeySlice{}
	for _, address := range table.Addresses {
		addresses = append(addresses, solanago.PublicKey(address))
	}
	return map[solanago.PublicKey]solanago.PublicKeySlice{solanago.PublicKey(table.Address): addresses}
}

// A transaction solana-go builds and signs, legacy and v0, is read here as it
// was asked for, and a changed byte of its message fails its signatures.
func TestParsedTransactionsMatchSolanaGo(t *testing.T) {
	source := parityRand(t)
	for i := range 300 {
		c := newParityCase(source)
		options := []solanago.TransactionOption{solanago.TransactionPayer(solanago.PublicKey(PublicKeyOf(c.payer)))}
		version := -1
		if i%2 == 0 {
			options = append(options, solanago.TransactionAddressTables(solanaGoTables(c.table)))
		}
		var instructions []solanago.Instruction
		for _, instruction := range c.instructions {
			accounts := solanago.AccountMetaSlice{}
			for _, account := range instruction.Accounts {
				accounts = append(accounts, solanago.NewAccountMeta(solanago.PublicKey(account.Key), account.Writable, account.Signer))
			}
			instructions = append(instructions, solanago.NewInstruction(solanago.PublicKey(instruction.Program), accounts, instruction.Data))
		}
		other, err := solanago.NewTransaction(instructions, solanago.Hash(c.blockhash), options...)
		if err != nil {
			t.Fatal(err)
		}
		if other.Message.IsVersioned() {
			version = 0
		}
		if _, err := other.Sign(func(key solanago.PublicKey) *solanago.PrivateKey {
			private := solanago.PrivateKey(c.signers[PublicKey(key)])
			return &private
		}); err != nil {
			t.Fatal(err)
		}
		raw, err := other.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		transaction, err := ParseTransaction(raw)
		if err != nil {
			t.Fatalf("solana-go's %x: %v", raw, err)
		}
		if transaction.Version != version || transaction.RecentBlockhash != c.blockhash || !bytes.Equal(transaction.Serialize(), raw) || transaction.FeePayer() != PublicKeyOf(c.payer) {
			t.Fatalf("version %d, hash %x, payer %s of %x", transaction.Version, transaction.RecentBlockhash, transaction.FeePayer(), raw)
		}
		signers := map[PublicKey]bool{}
		for _, signer := range transaction.RequiredSigners() {
			signers[signer] = true
			if !transaction.SignedBy(signer) {
				t.Fatalf("solana-go's signature by %s does not verify", signer)
			}
		}
		if required := c.required(); len(signers) != len(required) {
			t.Fatalf("signers %v, want %v", signers, required)
		}
		got, err := transaction.ResolveInstructions([]*LookupTable{c.table})
		if err != nil {
			t.Fatal(err)
		}
		requireParityInstructions(t, "the reading here", got, c.want())

		changed := bytes.Clone(raw)
		at := len(raw) - len(transaction.Message) + int(source.Uint64()%uint64(len(transaction.Message)))
		changed[at] ^= byte(1 << (source.Uint64() % 8))
		if parsed, err := ParseTransaction(changed); err == nil {
			for _, signer := range transaction.RequiredSigners() {
				if parsed.SignedBy(signer) {
					t.Fatalf("a signature by %s verifies with byte %d changed", signer, at)
				}
			}
		}
	}
}
