// Parity of this package, and of the sdk's copy of it, with vetted
// implementations: go-subkey's SS58 and mr-tron's base58.
package ss58

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/mr-tron/base58"
	"github.com/vedhavyas/go-subkey/v2"

	sdkss58 "github.com/urnetwork/sdk/v2026/sn/ss58"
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

var ss58Implementations = []struct {
	name   string
	encode func([32]byte, uint16) (string, error)
	decode func(string) ([32]byte, uint16, error)
}{
	{"sn", Encode, Decode},
	{"sdk", sdkss58.Encode, sdkss58.Decode},
}

// The key and prefix go-subkey reads from an address, when it is a 32-byte
// account. go-subkey 2.0.0 refuses the lead byte 127, which Substrate's
// from_ss58check takes (64..=127); that byte is decided here. It panics on a
// valid checksum over less than its prefix, so shorter data does not reach it.
func subkeyDecode(address string) (key [32]byte, prefix uint16, ok bool) {
	raw, err := base58.Decode(address)
	if err != nil || len(raw) < 4 {
		return key, 0, false
	}
	if len(raw) == 36 && raw[0] == 127 {
		// the same payload under lead byte 126, with its own checksum
		payload := append([]byte{126}, raw[1:34]...)
		sum := checksum(raw[:34])
		if !bytes.Equal(sum[:2], raw[34:]) {
			return key, 0, false
		}
		sum = checksum(payload)
		key, prefix, ok = subkeyDecode(base58.Encode(append(payload, sum[:2]...)))
		return key, prefix + 4, ok
	}
	prefix, data, err := subkey.SS58Decode(address)
	if err != nil || len(data) != 32 {
		return key, 0, false
	}
	return [32]byte(data), prefix, true
}

// What an address must decode to: go-subkey's answer, except that a prefix
// below 64 written in two bytes is refused. Substrate and go-subkey read that
// second spelling; Decode takes one address for an account and network.
func wantSs58Decode(address string) (key [32]byte, prefix uint16, ok bool) {
	key, prefix, ok = subkeyDecode(address)
	if raw, err := base58.Decode(address); ok && err == nil && len(raw) == 36 && prefix < 64 {
		return [32]byte{}, 0, false
	}
	return key, prefix, ok
}

func requireSs58DecodeParity(t *testing.T, address string) (accepted bool) {
	t.Helper()
	key, prefix, ok := wantSs58Decode(address)
	for _, implementation := range ss58Implementations {
		gotKey, gotPrefix, err := implementation.decode(address)
		if (err == nil) != ok || ok && (gotKey != key || gotPrefix != prefix) {
			t.Fatalf("%s: %q decodes to %x prefix %d, %v; want %x prefix %d, accepted %t",
				implementation.name, address, gotKey, gotPrefix, err, key, prefix, ok)
		}
	}
	return ok
}

// Every network prefix encodes to go-subkey's address and decodes to its key.
func TestSs58EveryPrefixMatchesSubkey(t *testing.T) {
	source := parityRand(t)
	for prefix := range uint16(16384) {
		var key [32]byte
		source.Read(key[:])
		want := subkey.SS58Encode(key[:], prefix)
		for _, implementation := range ss58Implementations {
			if got, err := implementation.encode(key, prefix); err != nil || got != want {
				t.Fatalf("%s: %x under prefix %d is %q, %v; go-subkey %q", implementation.name, key, prefix, got, err, want)
			}
		}
		if !requireSs58DecodeParity(t, want) {
			t.Fatalf("go-subkey does not read its own %q", want)
		}
	}
	for _, implementation := range ss58Implementations {
		for _, prefix := range []uint16{16384, 65535} {
			if got, err := implementation.encode([32]byte{1}, prefix); err == nil {
				t.Errorf("%s: prefix %d, past the format, gave %q", implementation.name, prefix, got)
			}
		}
	}
}

// Refusals: every lead byte and length under a valid checksum, and addresses
// with changed, dropped and added characters.
func TestSs58RefusalsMatchSubkey(t *testing.T) {
	source := parityRand(t)
	accepted := 0
	count := func(ok bool) {
		if ok {
			accepted += 1
		}
	}
	for length := range 48 {
		for lead := range 256 {
			payload := make([]byte, length)
			source.Read(payload)
			if 0 < length {
				payload[0] = byte(lead)
			}
			sum := checksum(payload)
			count(requireSs58DecodeParity(t, base58.Encode(append(payload, sum[:2]...))))
		}
	}
	const characters = base58Alphabet + "0OIl +/=\x00\xff"
	for range 5000 {
		var key [32]byte
		source.Read(key[:])
		prefix := uint16(source.Uint64() % 16384)
		if source.Uint64()%2 == 0 {
			prefix = BittensorPrefix
		}
		address := []byte(subkey.SS58Encode(key[:], prefix))
		at := int(source.Uint64() % uint64(len(address)))
		character := characters[source.Uint64()%uint64(len(characters))]
		switch source.Uint64() % 3 {
		case 0:
			address[at] = character
		case 1:
			address = append(address[:at], address[at+1:]...)
		case 2:
			address = append(address[:at], append([]byte{character}, address[at:]...)...)
		}
		count(requireSs58DecodeParity(t, string(address)))
	}
	if accepted == 0 {
		t.Fatal("no case was accepted, so nothing compared the keys")
	}
	for _, address := range []string{"", "1", strings.Repeat("1", 48), strings.Repeat("z", 48)} {
		requireSs58DecodeParity(t, address)
	}
}

// The base58 under the addresses, for every length with leading zero bytes.
func TestSs58Base58MatchesMrTron(t *testing.T) {
	source := parityRand(t)
	for range 20 {
		for length := 1; length <= 80; length += 1 {
			data := make([]byte, length)
			source.Read(data)
			clear(data[:source.Uint64()%uint64(length+1)])
			text := base58.Encode(data)
			if got := base58Encode(data); got != text {
				t.Fatalf("%x encodes to %q, mr-tron %q", data, got, text)
			}
			if got, err := base58Decode(text); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%q decodes to %x, %v, want %x", text, got, err, data)
			}
		}
	}
	for character := range 256 {
		text := "2" + string([]byte{byte(character)}) + "3"
		want, wantErr := base58.Decode(text)
		got, err := base58Decode(text)
		if (err == nil) != (wantErr == nil) || err == nil && !bytes.Equal(got, want) {
			t.Fatalf("%q decodes to %x, %v; mr-tron %x, %v", text, got, err, want, wantErr)
		}
	}
}

// One case of the shared vectors: a kind, its inputs and the vetted answer.
type addressVector struct {
	Kind string   `json:"kind"`
	In   []string `json:"in"`
	Out  []string `json:"out"`
	Note string   `json:"note,omitempty"`
}

// Writes testdata/address_vectors.json: go-subkey's addresses and mr-tron's
// base58, for the implementations in other languages and repositories. The
// kinds are ss58 (key, prefix to address), ss58decode (address to key and
// prefix), base58 (bytes to text) and base58decode; bytes are hex, and
// "refused" is the answer to a malformed input. Where the vetted answer is not
// the one wanted, a note says so.
func TestAddressVectorsAreTheVettedAnswers(t *testing.T) {
	// a fixed seed: the file must come out the same on every run
	source := rand.NewChaCha8([32]byte([]byte("urnetwork address vectors, v1   ")))
	vectors := []addressVector{}
	decode := func(address string) {
		vector := addressVector{Kind: "ss58decode", In: []string{address}, Out: []string{"refused"}}
		if key, prefix, ok := wantSs58Decode(address); ok {
			vector.Out = []string{hex.EncodeToString(key[:]), fmt.Sprint(prefix)}
		} else if _, prefix, ok := subkeyDecode(address); ok {
			vector.Note = fmt.Sprintf("go-subkey and Substrate accept this two-byte spelling of prefix %d", prefix)
		}
		vectors = append(vectors, vector)
	}
	for _, prefix := range []uint16{0, 1, 2, 42, 42, 42, 42, 42, 63, 64, 65, 66, 67, 252, 255, 256, 1284, 5234, 16320, 16383} {
		var key [32]byte
		source.Read(key[:])
		if source.Uint64()%4 == 0 {
			clear(key[:4])
		}
		address := subkey.SS58Encode(key[:], prefix)
		vectors = append(vectors, addressVector{Kind: "ss58", In: []string{hex.EncodeToString(key[:]), fmt.Sprint(prefix)}, Out: []string{address}})
		decode(address)
		// one changed, dropped, added and foreign character
		at := int(source.Uint64() % uint64(len(address)))
		decode(address[:at] + string(base58Alphabet[source.Uint64()%58]) + address[at+1:])
		decode(address[:at] + address[at+1:])
		decode(address[:at] + "z" + address[at:])
		decode(address[:at] + "0" + address[at+1:])
	}
	// a valid checksum over another length, or a lead byte outside the format
	for _, shape := range [][2]int{{33, 64}, {33, 127}, {33, 128}, {33, 255}, {34, 0}, {34, 10}, {34, 42}, {34, 63}, {34, 128}, {34, 138}, {34, 255}, {34, 64}, {34, 126}, {34, 127},
		{1, 42}, {2, 42}, {31, 42}, {32, 42}, {35, 42}, {35, 64}, {36, 64}} {
		payload := make([]byte, shape[0])
		source.Read(payload)
		payload[0] = byte(shape[1])
		sum := checksum(payload)
		decode(base58.Encode(append(payload, sum[:2]...)))
	}
	// the second spellings of one account (the Substrate development key
	// alice) on the Bittensor network: prefix 42 in two bytes, then under each
	// lead byte that differs in the top two bits
	alice, _, _ := subkeyDecode("5GrwvaEF5zXb26Fz9rcQpDWS57CtERHpNehXCPcNoHGKutQY")
	for _, lead := range []byte{0x4a, 0x0a, 0x8a, 0xca} {
		payload := append([]byte{lead, 0x80}, alice[:]...)
		sum := checksum(payload)
		decode(base58.Encode(append(payload, sum[:2]...)))
	}
	decode("")
	decode("1")

	text := func(value string) {
		out := []string{"refused"}
		if data, err := base58.Decode(value); err == nil {
			out = []string{hex.EncodeToString(data)}
		}
		vectors = append(vectors, addressVector{Kind: "base58decode", In: []string{value}, Out: out})
	}
	for _, length := range []int{1, 2, 3, 4, 5, 8, 16, 20, 25, 31, 32, 32, 32, 33, 35, 36, 64, 64, 80} {
		data := make([]byte, length)
		source.Read(data)
		clear(data[:source.Uint64()%uint64(min(length, 4)+1)])
		encoded := base58.Encode(data)
		vectors = append(vectors, addressVector{Kind: "base58", In: []string{hex.EncodeToString(data)}, Out: []string{encoded}})
		text(encoded)
	}
	for _, data := range [][]byte{make([]byte, 1), make([]byte, 32), bytes.Repeat([]byte{0xff}, 32), {0, 0, 1}, {57}, {58}} {
		encoded := base58.Encode(data)
		vectors = append(vectors, addressVector{Kind: "base58", In: []string{hex.EncodeToString(data)}, Out: []string{encoded}})
		text(encoded)
	}
	for _, value := range []string{"0", "O", "I", "l", "2 3", "2+3", "2/3", "2_3", "a\n", "é", "111l", "1", "z"} {
		text(value)
	}

	lines := []string{}
	for _, vector := range vectors {
		line, err := json.Marshal(vector)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(line))
	}
	want := "[\n" + strings.Join(lines, ",\n") + "\n]\n"
	const path = "testdata/address_vectors.json"
	if os.Getenv("WRITE_ADDRESS_VECTORS") != "" {
		if err := os.MkdirAll("testdata", 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(want), 0644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s is not what go-subkey and mr-tron give; rewrite it with WRITE_ADDRESS_VECTORS=1", path)
	}
}
