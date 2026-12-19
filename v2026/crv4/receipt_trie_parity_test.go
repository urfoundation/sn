// The extrinsics root, the header hash and the compact integers under them, in
// parity with a reference trie written apart from this package, which
// mainnet's tests hold to the pinned Rust sdk's roots, and with
// go-substrate-rpc-client's SCALE codec.
package crv4

import (
	"bytes"
	"encoding/hex"
	"math"
	"math/big"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/scale"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"golang.org/x/crypto/blake2b"

	"github.com/urfoundation/sn/v2026/internal/triereference"
)

// parityRand returns a generator whose seed is new in every run and logged, so
// each run compares other inputs and a failure can be run again. It is seeded
// so that one number replays the test's inputs.
func parityRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := rand.Uint64()
	t.Logf("parity seed %#x", seed)
	return rand.New(rand.NewPCG(seed, 0))
}

func parityBytes(random *rand.Rand, length int) []byte {
	out := make([]byte, length)
	for i := range out {
		out[i] = byte(random.Uint32())
	}
	return out
}

// trieEntriesOf returns a map's sorted entries, as receiptExtrinsicsRoot
// builds them.
func trieEntriesOf(valueKVs map[string][]byte) []receiptTrieEntry {
	entries := make([]receiptTrieEntry, 0, len(valueKVs))
	for key, value := range valueKVs {
		nibbles := []byte{}
		for _, b := range []byte(key) {
			nibbles = append(nibbles, b>>4, b&15)
		}
		entries = append(entries, receiptTrieEntry{key: nibbles, value: value})
	}
	slices.SortFunc(entries, func(a, b receiptTrieEntry) int { return bytes.Compare(a.key, b.key) })
	return entries
}

func referenceTrieOf(valueKVs map[string][]byte, layout uint8) *triereference.Trie {
	trie := triereference.New(layout)
	for key, value := range valueKVs {
		trie.Insert([]byte(key), value)
	}
	return trie
}

// Three small tries whose encodings can be read off the node grammar by hand:
// the empty node; a leaf of two nibbles; and a branch with children 1 and 4,
// each a leaf of three nibbles, inline and five bytes long.
func TestReceiptTrieNodeMatchesHandWrittenEncodings(t *testing.T) {
	for _, vector := range []struct {
		name     string
		valueKVs map[string][]byte
		node     string
	}{
		{name: "empty", node: "00"},
		{name: "single tuple", valueKVs: map[string][]byte{"\xaa": {0xbb}}, node: "42aa04bb"},
		{name: "two tuples, disjoint keys", valueKVs: map[string][]byte{"\x48\x19": {0xfe}, "\x13\x14": {0xff}}, node: "801200" + "14430314" + "04ff" + "14430819" + "04fe"},
	} {
		for layout := range uint8(2) {
			if node := hex.EncodeToString(receiptTrieNode(trieEntriesOf(vector.valueKVs), 0, layout)); node != vector.node {
				t.Errorf("%s layout %d: node %s, by hand %s", vector.name, layout, node, vector.node)
			}
			if node := hex.EncodeToString(referenceTrieOf(vector.valueKVs, layout).RootNode()); node != vector.node {
				t.Errorf("%s layout %d: reference node %s, by hand %s", vector.name, layout, node, vector.node)
			}
		}
	}
}

// parityExtrinsicLengths sit on both sides of each length the codec treats
// differently: a compact length's modes (63/64, 16383/16384), a hashed value
// (32/33), and a child node of 32 bytes.
var parityExtrinsicLengths = []int{1, 2, 26, 27, 28, 29, 30, 31, 32, 33, 34, 63, 64, 65, 255, 256, 16383, 16384, 16385}

// The ordered root equals the reference's for every count around the compact
// index's modes, for each length alone and repeated, and for random bodies.
func TestReceiptExtrinsicsRootMatchesReference(t *testing.T) {
	random := parityRand(t)
	check := func(name string, values [][]byte) {
		t.Helper()
		for layout := range uint8(2) {
			root, err := receiptExtrinsicsRoot(values, layout)
			if err != nil {
				t.Fatalf("%s layout %d: %v", name, layout, err)
			}
			if reference := triereference.Ordered(layout, values).Root(); root != types.Hash(reference) {
				t.Fatalf("%s: %d extrinsics, layout %d: root %x, reference %x", name, len(values), layout, root, reference)
			}
		}
	}
	for _, count := range []int{0, 1, 2, 3, 15, 16, 17, 63, 64, 65, 66, 255, 256, 257, 1023, 1025, 16383, 16384, 16385, receiptBodyCountLimit} {
		values := make([][]byte, count)
		for i := range values {
			values[i] = parityBytes(random, 1+random.IntN(40))
		}
		check("random", values)
		if count > 1<<14 {
			continue
		}
		same := parityBytes(random, 1+random.IntN(40))
		for i := range values {
			values[i] = same
		}
		check("repeated", values)
	}
	for _, length := range parityExtrinsicLengths {
		for _, count := range []int{1, 2, 17, 65} {
			values := make([][]byte, count)
			for i := range values {
				values[i] = parityBytes(random, length)
			}
			check("one length", values)
		}
	}
	for range 100 {
		values := make([][]byte, random.IntN(300))
		for i := range values {
			values[i] = parityBytes(random, parityExtrinsicLengths[random.IntN(16)])
		}
		check("mixed lengths", values)
	}
}

// The node codec under the root equals the reference's for arbitrary keys:
// partials of both parities, past a header's one length byte and past its
// first extension byte, branches with and without a value, and empty values.
func TestReceiptTrieNodeMatchesReferenceForArbitraryKeys(t *testing.T) {
	random := parityRand(t)
	check := func(valueKVs map[string][]byte) {
		t.Helper()
		for layout := range uint8(2) {
			node := receiptTrieNode(trieEntriesOf(valueKVs), 0, layout)
			if reference := referenceTrieOf(valueKVs, layout).RootNode(); !bytes.Equal(node, reference) {
				t.Fatalf("layout %d, entries %x:\n node %x\n want %x", layout, valueKVs, node, reference)
			}
		}
	}
	for length := range 180 {
		// 2·length nibbles, then one less under a branch of two keys. The mask
		// is 63, 31 or 15 nibbles by the node's kind, and 63+255 is 159 bytes.
		key := parityBytes(random, length)
		for _, value := range [][]byte{{}, parityBytes(random, 5), parityBytes(random, 33)} {
			check(map[string][]byte{string(key): value})
			check(map[string][]byte{string(key) + "\x10": value, string(key) + "\x20": value})
			check(map[string][]byte{string(key): value, string(key) + "\x10" + string(key): value, string(key) + "\x20": value})
		}
	}
	for range 500 {
		// Keys of few nibbles collide often, so branches nest.
		valueKVs := map[string][]byte{}
		alphabet := parityBytes(random, 1+random.IntN(4))
		for range random.IntN(40) {
			key := make([]byte, random.IntN(6))
			for i := range key {
				key[i] = alphabet[random.IntN(len(alphabet))]
			}
			valueKVs[string(key)] = parityBytes(random, random.IntN(70))
		}
		check(valueKVs)
	}
}

// The compact integers go-substrate-rpc-client's own codec tests publish for what
// parity-scale-codec writes (scale/codec_test.go,
// TestCompactIntegersEncodedAsExpected, in the module cache).
var parityPublishedCompacts = map[uint64]string{
	0:              "00",
	63:             "fc",
	64:             "0101",
	16383:          "fdff",
	16384:          "02000100",
	1073741823:     "feffffff",
	1073741824:     "0300000040",
	1<<32 - 1:      "03ffffffff",
	1 << 32:        "070000000001",
	1 << 40:        "0b000000000001",
	1 << 48:        "0f00000000000001",
	1<<56 - 1:      "0fffffffffffffff",
	1 << 56:        "130000000000000001",
	math.MaxUint64: "13ffffffffffffffff",
}

// The published compact encodings, the edges of each mode and random values:
// this package's encoder equals go-substrate-rpc-client's, and its decoder
// accepts exactly the encodings that codec would write for the value it reads.
func TestCompactMatchesSubstrateClient(t *testing.T) {
	for value, known := range parityPublishedCompacts {
		if encoded := hex.EncodeToString(appendCompact(nil, value)); encoded != known {
			t.Errorf("compact %d: %s, known %s", value, encoded, known)
		}
	}
	random := parityRand(t)
	values := []uint64{0, 1, 63, 64, 1<<14 - 1, 1 << 14, 1<<30 - 1, 1 << 30, 1<<32 - 1, 1 << 32, 1<<40 - 1, 1 << 40, 1<<48 - 1, 1 << 48, 1<<56 - 1, 1 << 56, math.MaxUint64 - 1, math.MaxUint64}
	for range 2000 {
		values = append(values, random.Uint64()>>random.IntN(64))
	}
	for _, value := range values {
		reference, err := codec.Encode(types.NewUCompact(new(big.Int).SetUint64(value)))
		if err != nil {
			t.Fatal(err)
		}
		if encoded := appendCompact(nil, value); !bytes.Equal(encoded, reference) || !bytes.Equal(triereference.Compact(value), reference) {
			t.Fatalf("compact %d: %x, trie reference %x, client %x", value, encoded, triereference.Compact(value), reference)
		}
		decoded, width, err := decodeValidatorStakeCompact(append(slices.Clone(reference), 0xff))
		if err != nil || decoded != value || width != len(reference) {
			t.Fatalf("compact %x: decoded %d over %d bytes: %v", reference, decoded, width, err)
		}
		for short := range len(reference) {
			if _, _, err := decodeValidatorStakeCompact(reference[:short]); err == nil {
				t.Fatalf("compact %x cut to %d bytes was accepted", reference, short)
			}
		}
	}
	accepted, rejected := 0, 0
	for i := range 40_000 {
		raw := parityBytes(random, 1+random.IntN(10))
		if i%2 == 0 && len(raw) > 2 {
			// Leading zeros make the wide encodings of small values common.
			clear(raw[1+random.IntN(len(raw)-1):])
		}
		decoded, width, err := decodeValidatorStakeCompact(raw)
		reference, ok := clientCompact(raw)
		if ok != (err == nil) || ok && (decoded != reference || !bytes.Equal(raw[:width], appendCompact(nil, reference))) {
			t.Fatalf("compact %x: %d over %d bytes, %v; client %d, canonical u64 %t", raw, decoded, width, err, reference, ok)
		}
		if ok {
			accepted++
		} else {
			rejected++
		}
	}
	if accepted < 1000 || rejected < 1000 {
		t.Fatalf("random compacts: %d accepted, %d rejected", accepted, rejected)
	}
}

// clientCompact reads a compact integer with go-substrate-rpc-client, which
// takes wide encodings too, and reports whether raw starts with the encoding
// the same client writes for a u64.
func clientCompact(raw []byte) (uint64, bool) {
	value, err := scale.NewDecoder(bytes.NewReader(raw)).DecodeUintCompact()
	if err != nil || !value.IsUint64() {
		return 0, false
	}
	encoded, err := codec.Encode(types.NewUCompact(value))
	return value.Uint64(), err == nil && bytes.HasPrefix(raw, encoded)
}

// The weights payload under the timelock is, field by field, the SCALE encoding
// the client gives the runtime's struct, for no weight, the compact count's
// edges and random lengths.
func TestPayloadMatchesSubstrateClient(t *testing.T) {
	random := parityRand(t)
	for _, count := range []int{0, 1, 63, 64, 256, random.IntN(300), random.IntN(300), 16384} {
		payload := &Payload{VersionKey: random.Uint64()}
		copy(payload.Hotkey[:], parityBytes(random, 32))
		reference := struct {
			Hotkey     types.Bytes
			Uids       []types.U16
			Values     []types.U16
			VersionKey types.U64
		}{Hotkey: payload.Hotkey[:], VersionKey: types.U64(payload.VersionKey)}
		for range count {
			uid, value := uint16(random.Uint32()), uint16(random.Uint32())
			payload.Uids, payload.Values = append(payload.Uids, uid), append(payload.Values, value)
			reference.Uids, reference.Values = append(reference.Uids, types.U16(uid)), append(reference.Values, types.U16(value))
		}
		expected, err := codec.Encode(reference)
		if err != nil {
			t.Fatal(err)
		}
		if encoded, err := payload.Encode(); err != nil || !bytes.Equal(encoded, expected) {
			t.Fatalf("%d weights:\n got  %x, %v\n want %x", count, encoded, err, expected)
		}
	}
}

// parityDigests returns a digest item of each kind the client encodes, with
// payload lengths on both sides of the compact modes.
func parityDigests(random *rand.Rand, count int) types.Digest {
	digest := types.Digest{}
	for range count {
		payload := types.Bytes(parityBytes(random, []int{0, 1, 63, 64, 65, 200}[random.IntN(6)]))
		engine := types.ConsensusEngineID(random.Uint32())
		switch random.IntN(4) {
		case 0:
			digest = append(digest, types.DigestItem{IsOther: true, AsOther: payload})
		case 1:
			digest = append(digest, types.DigestItem{IsConsensus: true, AsConsensus: types.Consensus{ConsensusEngineID: engine, Bytes: payload}})
		case 2:
			digest = append(digest, types.DigestItem{IsSeal: true, AsSeal: types.Seal{ConsensusEngineID: engine, Bytes: payload}})
		case 3:
			digest = append(digest, types.DigestItem{IsPreRuntime: true, AsPreRuntime: types.PreRuntime{ConsensusEngineID: engine, Bytes: payload}})
		}
	}
	return digest
}

// receiptHeaderOf is the header as chain_getHeader returns it.
func receiptHeaderOf(t *testing.T, header types.Header) receiptHeader {
	t.Helper()
	out := receiptHeader{ParentHash: header.ParentHash.Hex(), Number: "0x" + big.NewInt(int64(header.Number)).Text(16), StateRoot: header.StateRoot.Hex(), ExtrinsicsRoot: header.ExtrinsicsRoot.Hex()}
	out.Digest.Logs = []string{}
	for _, item := range header.Digest {
		encoded, err := codec.EncodeToHex(item)
		if err != nil {
			t.Fatal(err)
		}
		out.Digest.Logs = append(out.Digest.Logs, encoded)
	}
	return out
}

// A header authenticates against blake2-256 of the encoding the client gives
// it, and against no other hash, for block numbers at each compact edge.
func TestReceiptHeaderHashMatchesSubstrateClient(t *testing.T) {
	random := parityRand(t)
	numbers := []uint32{1, 63, 64, 1<<14 - 1, 1 << 14, 1<<30 - 1, 1 << 30, math.MaxUint32}
	for range 300 {
		numbers = append(numbers, random.Uint32()>>random.IntN(32)|1)
	}
	for i, number := range numbers {
		header := types.Header{Number: types.BlockNumber(number), Digest: parityDigests(random, i%9)}
		for _, hash := range []*types.Hash{&header.ParentHash, &header.StateRoot, &header.ExtrinsicsRoot} {
			copy(hash[:], parityBytes(random, 32))
		}
		encoded, err := codec.Encode(header)
		if err != nil {
			t.Fatal(err)
		}
		expected := types.Hash(blake2b.Sum256(encoded))
		received := receiptHeaderOf(t, header)
		if decoded, err := received.authenticate(expected); err != nil || decoded != uint64(number) {
			t.Fatalf("header %x: number %d, %v", encoded, decoded, err)
		}
		changed := expected
		changed[random.IntN(32)] ^= 1 << random.IntN(8)
		if _, err := received.authenticate(changed); err == nil {
			t.Fatalf("header %x authenticated against %x", encoded, changed)
		}
		other := header
		other.StateRoot[random.IntN(32)] ^= 1 << random.IntN(8)
		if _, err := receiptHeaderOf(t, other).authenticate(expected); err == nil {
			t.Fatalf("header %x authenticated with another state root", encoded)
		}
		// The client does not know RuntimeEnvironmentUpdated, the one item
		// without a payload: its byte is 8, after the client's own items.
		updated := types.Header{ParentHash: header.ParentHash, Number: header.Number, StateRoot: header.StateRoot, ExtrinsicsRoot: header.ExtrinsicsRoot}
		raw, err := codec.Encode(updated)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw[:len(raw)-1], triereference.Compact(uint64(len(header.Digest)+1))...)
		for _, item := range header.Digest {
			encodedItem, err := codec.Encode(item)
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw, encodedItem...)
		}
		received.Digest.Logs = append(received.Digest.Logs, "0x08")
		if _, err := received.authenticate(blake2b.Sum256(append(raw, 8))); err != nil {
			t.Fatalf("header %x with RuntimeEnvironmentUpdated: %v", raw, err)
		}
	}
}
