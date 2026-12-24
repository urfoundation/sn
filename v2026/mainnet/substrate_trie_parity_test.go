// The extrinsics root, the storage proof reader, the header hash and the
// compact integers under them, in parity with the recorded roots of the pinned
// Rust sdk, with a reference trie written apart from this package, and with
// go-substrate-rpc-client's SCALE codec.
package main

import (
	"bytes"
	"encoding/hex"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/scale"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"github.com/ethereum/go-ethereum/common"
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

func parityReferenceTrie(valueKVs map[string][]byte, layout uint8) *triereference.Trie {
	trie := triereference.New(layout)
	for key, value := range valueKVs {
		trie.Insert([]byte(key), value)
	}
	return trie
}

// parityRootNode is this package's root node encoding of a map.
func parityRootNode(valueKVs map[string][]byte, layout uint8) []byte {
	entries := make([]rootTrieEntry, 0, len(valueKVs))
	for key, value := range valueKVs {
		entries = append(entries, rootTrieEntry{key: safeCurrentStorageNibbles([]byte(key)), value: value})
	}
	slices.SortFunc(entries, func(a, b rootTrieEntry) int { return bytes.Compare(a.key, b.key) })
	return rootTrieNode(entries, 0, layout)
}

// Both encoders reproduce every root the pinned Rust sdk recorded, so the
// reference the other tests compare with is sp-trie's on inline and hashed
// values, branches with values, long partials and empty keys. Three small tries
// match encodings written by hand from the node grammar.
func TestTrieNodesMatchSdkOracle(t *testing.T) {
	for _, vector := range safeCurrentStorageOracle(t) {
		layout := uint8(0)
		if vector.Layout == "layout1" {
			layout = 1
		}
		valueKVs := map[string][]byte{}
		for _, entry := range vector.Entries {
			valueKVs[string(common.FromHex(entry.Key))] = common.FromHex(*entry.Value)
		}
		root := [32]byte(common.HexToHash(vector.Root))
		if reference := parityReferenceTrie(valueKVs, layout).Root(); reference != root {
			t.Errorf("%s: reference root %x, sdk %x", vector.Name, reference, root)
		}
		if digest := blake2b.Sum256(parityRootNode(valueKVs, layout)); digest != root {
			t.Errorf("%s: root %x, sdk %x", vector.Name, digest, root)
		}
	}
	for _, vector := range []struct {
		name     string
		valueKVs map[string][]byte
		node     string
	}{
		{name: "empty", node: "00"},
		{name: "one leaf", valueKVs: map[string][]byte{"\xaa": {0xbb}}, node: "42aa04bb"},
		{name: "two leaves", valueKVs: map[string][]byte{"\x48\x19": {0xfe}, "\x13\x14": {0xff}}, node: "801200" + "1443031404ff" + "1443081904fe"},
	} {
		if node := hex.EncodeToString(parityRootNode(vector.valueKVs, 0)); node != vector.node {
			t.Errorf("%s: node %s, by hand %s", vector.name, node, vector.node)
		}
	}
}

// The ordered root equals the reference's around every mode of the compact
// index, with lengths on both sides of a hashed value, a 32-byte child and the
// compact length's modes, alone, repeated and at random.
func TestRootExtrinsicsRootMatchesReference(t *testing.T) {
	random := parityRand(t)
	lengths := []int{1, 2, 26, 27, 28, 29, 30, 31, 32, 33, 34, 63, 64, 65, 255, 256, 16383, 16384, 16385}
	check := func(values [][]byte) {
		t.Helper()
		for layout := range uint8(2) {
			root, err := rootExtrinsicsRoot(values, layout)
			if err != nil {
				t.Fatal(err)
			}
			reference := triereference.Ordered(layout, values).Root()
			if root != "0x"+hex.EncodeToString(reference[:]) {
				t.Fatalf("%d extrinsics, layout %d: root %s, reference %x", len(values), layout, root, reference)
			}
		}
	}
	for _, count := range []int{0, 1, 2, 3, 15, 16, 17, 63, 64, 65, 66, 255, 256, 257, 1023, 1025, 16383, 16384, 16385} {
		values := make([][]byte, count)
		for i := range values {
			values[i] = parityBytes(random, 1+random.IntN(40))
		}
		check(values)
		for i := range values {
			values[i] = values[0]
		}
		check(values)
	}
	for _, length := range lengths {
		for _, count := range []int{1, 2, 17, 65} {
			values := make([][]byte, count)
			for i := range values {
				values[i] = parityBytes(random, length)
			}
			check(values)
		}
	}
	for range 100 {
		values := make([][]byte, random.IntN(300))
		for i := range values {
			values[i] = parityBytes(random, lengths[random.IntN(16)])
		}
		check(values)
	}
}

// parityStorage returns a map whose keys collide often, so that its trie has
// nested branches, values in branches and keys that start others. Values lie
// on both sides of the layouts' 33 bytes, and may be empty or equal.
func parityStorage(random *rand.Rand, count int) map[string][]byte {
	valueKVs := map[string][]byte{}
	alphabet := parityBytes(random, 1+random.IntN(5))
	for range count {
		key := make([]byte, random.IntN(7))
		for i := range key {
			key[i] = alphabet[random.IntN(len(alphabet))]
		}
		if random.IntN(8) == 0 {
			key = append(key, parityBytes(random, random.IntN(200))...)
		}
		valueKVs[string(key)] = parityBytes(random, []int{0, 1, 4, 31, 32, 33, 34, 70, 300}[random.IntN(9)])
	}
	return valueKVs
}

// parityProof is a proof as state_getReadProof returns it, in random order.
func parityProof(random *rand.Rand, blobs [][]byte) []string {
	nodes := make([]string, len(blobs))
	for i, at := range random.Perm(len(blobs)) {
		nodes[i] = "0x" + hex.EncodeToString(blobs[at])
	}
	return nodes
}

// Against a reference proof of a whole trie, every key reads its value and
// value hash, every other key is proven absent, and every prefix lists exactly
// its keys.
func TestStorageProofReadsMatchReference(t *testing.T) {
	random := parityRand(t)
	for i := range 300 {
		layout := uint8(i % 2)
		valueKVs := parityStorage(random, i%90)
		reference := parityReferenceTrie(valueKVs, layout)
		trie, err := newSafeCurrentStorageTrie(t.Context(), parityProof(random, reference.Proof()))
		if err != nil {
			t.Fatal(err)
		}
		root := reference.Root()
		keys := [][]byte{nil, {0}, {0xff}}
		for key := range valueKVs {
			keys = append(keys, []byte(key), []byte(key+"\x00"), []byte(key[:len(key)/2]))
			if key != "" {
				other := []byte(key)
				other[random.IntN(len(other))] ^= 1 << random.IntN(8)
				keys = append(keys, other)
			}
		}
		for _, key := range keys {
			trie.work = 0
			expected, exists := valueKVs[string(key)]
			value, present, err := trie.read(t.Context(), root, key)
			if err != nil || present != exists || !bytes.Equal(value, expected) {
				t.Fatalf("layout %d, %x: key %x read %x, %t, %v, want %x, %t", layout, valueKVs, key, value, present, err, expected, exists)
			}
			commitment, present, err := trie.commitment(t.Context(), root, key)
			if err != nil || present != exists || exists && commitment != blake2b.Sum256(expected) {
				t.Fatalf("layout %d, %x: key %x commits to %x, %t, %v", layout, valueKVs, key, commitment, present, err)
			}
			under := map[string][]byte{}
			for other, value := range valueKVs {
				if strings.HasPrefix(other, string(key)) {
					under[other] = value
				}
			}
			values, err := trie.prefix(t.Context(), root, key)
			if len(under) > maximumSafeCurrentPrefixEntries {
				if err == nil {
					t.Fatalf("prefix %x listed %d keys", key, len(under))
				}
				continue
			}
			if err != nil || len(values) != len(under) {
				t.Fatalf("layout %d, %x: prefix %x lists %x, %v", layout, valueKVs, key, values, err)
			}
			for other, value := range under {
				if listed, ok := values[other]; !ok || !bytes.Equal(listed, value) {
					t.Fatalf("layout %d, %x: prefix %x lists %x for %x", layout, valueKVs, key, listed, other)
				}
			}
		}
	}
}

// A proof without one of its blobs, or with one changed, cut or extended, still
// reads the reference's values or fails: it never gives another value, another
// hash, an absence or a shorter prefix list.
func TestStorageProofNeverMisreadsWithoutOrWithChangedBlobs(t *testing.T) {
	random := parityRand(t)
	refused, read := 0, 0
	for i := range 60 {
		layout := uint8(i % 2)
		valueKVs := parityStorage(random, 1+random.IntN(25))
		reference := parityReferenceTrie(valueKVs, layout)
		root, blobs := reference.Root(), reference.Proof()
		for at := range blobs {
			changed := bytes.Clone(blobs[at])
			proofs := [][][]byte{slices.Delete(slices.Clone(blobs), at, at+1)}
			if len(changed) > 0 {
				changed[random.IntN(len(changed))] ^= 1 << random.IntN(8)
				proofs = append(proofs, slices.Replace(slices.Clone(blobs), at, at+1, changed), slices.Replace(slices.Clone(blobs), at, at+1, blobs[at][:len(changed)-1]))
			}
			proofs = append(proofs, slices.Replace(slices.Clone(blobs), at, at+1, append(bytes.Clone(blobs[at]), 0)))
			for _, proof := range proofs {
				trie, err := newSafeCurrentStorageTrie(t.Context(), parityProof(random, proof))
				if err != nil {
					// The changed blob equals another.
					continue
				}
				for key := range valueKVs {
					for _, wanted := range []string{key, key + "\x00"} {
						trie.work = 0
						expected, exists := valueKVs[wanted]
						value, present, err := trie.read(t.Context(), root, []byte(wanted))
						if err != nil {
							refused++
						} else if read++; present != exists || !bytes.Equal(value, expected) {
							t.Fatalf("layout %d, %x, proof %x: key %x read %x, %t", layout, valueKVs, proof, wanted, value, present)
						}
						commitment, present, err := trie.commitment(t.Context(), root, []byte(wanted))
						if err == nil && (present != exists || exists && commitment != blake2b.Sum256(expected)) {
							t.Fatalf("layout %d, %x, proof %x: key %x commits to %x, %t", layout, valueKVs, proof, wanted, commitment, present)
						}
					}
				}
				trie.work = 0
				if values, err := trie.prefix(t.Context(), root, nil); err == nil && !maps.EqualFunc(values, valueKVs, bytes.Equal) {
					t.Fatalf("layout %d, %x, proof %x: the whole prefix lists %x", layout, valueKVs, proof, values)
				}
			}
		}
	}
	if refused == 0 || read == 0 {
		t.Fatalf("%d refused, %d read", refused, read)
	}
}

// A node is accepted only in the encoding the reference writes for it: what a
// changed node decodes to, written out again, gives the same bytes.
func TestStorageNodeDecodingIsCanonical(t *testing.T) {
	random := parityRand(t)
	accepted := 0
	check := func(raw []byte) {
		t.Helper()
		node, err := decodeSafeCurrentStorageNode(raw)
		if err != nil {
			return
		}
		accepted++
		if encoded := parityEncodeNode(node); !bytes.Equal(encoded, raw) {
			t.Fatalf("node %x decodes to the node of %x", raw, encoded)
		}
	}
	for i := range 200 {
		for _, blob := range parityReferenceTrie(parityStorage(random, random.IntN(30)), uint8(i%2)).Proof() {
			check(blob)
			for range 8 {
				if len(blob) == 0 {
					continue
				}
				changed := bytes.Clone(blob)
				changed[random.IntN(min(len(changed), 8))] = byte(random.Uint32())
				check(changed)
				check(changed[:random.IntN(len(changed))])
			}
		}
	}
	if accepted < 1000 {
		t.Fatalf("%d nodes accepted", accepted)
	}
}

// parityEncodeNode writes a decoded node by the node codec's grammar, with the
// compact lengths of go-substrate-rpc-client.
func parityEncodeNode(node *safeCurrentStorageNode) []byte {
	if node.empty {
		return []byte{0}
	}
	kinds := map[[3]bool][2]int{
		// leaf, has a value, the value is hashed: first byte, largest length.
		{true, true, false}:   {0x40, 63},
		{false, false, false}: {0x80, 63},
		{false, true, false}:  {0xc0, 63},
		{true, true, true}:    {0x20, 31},
		{false, true, true}:   {0x10, 15},
	}
	kind := kinds[[3]bool{node.leaf, node.hasValue, node.valueHashed}]
	out := []byte{byte(kind[0] + min(node.nibbles, kind[1]))}
	if rest := node.nibbles - kind[1]; rest >= 0 {
		out = append(append(out, bytes.Repeat([]byte{255}, rest/255)...), byte(rest%255))
	}
	// an odd partial's padding nibble is zero
	partial := bytes.Clone(node.partial)
	if node.nibbles%2 != 0 && len(partial) > 0 {
		partial[0] &= 0x0f
	}
	out = append(out, partial...)
	bitmap := 0
	for i, child := range node.children {
		if len(child) > 0 {
			bitmap |= 1 << i
		}
	}
	if !node.leaf {
		out = append(out, byte(bitmap), byte(bitmap>>8))
	}
	if node.valueHashed {
		out = append(out, node.value...)
	} else if node.hasValue {
		out = append(append(out, rootCompact(uint64(len(node.value)))...), node.value...)
	}
	for _, child := range node.children {
		if len(child) > 0 {
			out = append(append(out, rootCompact(uint64(len(child)))...), child...)
		}
	}
	return out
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

// The compact reader takes exactly what go-substrate-rpc-client writes for a
// u64: the published encodings, each mode's edges and random values, and no
// wide, cut or larger encoding.
func TestRootCompactMatchesSubstrateClient(t *testing.T) {
	random := parityRand(t)
	read := func(raw []byte) (uint64, int, error) {
		reader := &rootScaleReader{data: raw}
		value, err := reader.compact()
		return value, reader.offset, err
	}
	for value, known := range parityPublishedCompacts {
		if decoded, _, err := read(common.FromHex(known)); err != nil || decoded != value || hex.EncodeToString(rootCompact(value)) != known {
			t.Errorf("compact %s: %d, %v, want %d", known, decoded, err, value)
		}
	}
	values := []uint64{0, 63, 64, 1<<14 - 1, 1 << 14, 1<<30 - 1, 1 << 30, 1<<32 - 1, 1 << 32, 1<<56 - 1, 1 << 56, math.MaxUint64}
	for range 2000 {
		values = append(values, random.Uint64()>>random.IntN(64))
	}
	for _, value := range values {
		encoded := triereference.Compact(value)
		if !bytes.Equal(rootCompact(value), encoded) {
			t.Fatalf("compact %d: %x, reference %x", value, rootCompact(value), encoded)
		}
		if decoded, width, err := read(append(bytes.Clone(encoded), 0xff)); err != nil || decoded != value || width != len(encoded) {
			t.Fatalf("compact %x: %d over %d bytes, %v", encoded, decoded, width, err)
		}
		for short := range len(encoded) {
			if _, _, err := read(encoded[:short]); err == nil {
				t.Fatalf("compact %x cut to %d bytes was accepted", encoded, short)
			}
		}
	}
	accepted := 0
	for i := range 40_000 {
		raw := parityBytes(random, 1+random.IntN(10))
		if i%2 == 0 && len(raw) > 2 {
			// Leading zeros make the wide encodings of small values common.
			clear(raw[1+random.IntN(len(raw)-1):])
		}
		reference, referenceErr := scale.NewDecoder(bytes.NewReader(raw)).DecodeUintCompact()
		canonical := referenceErr == nil && reference.IsUint64() && bytes.HasPrefix(raw, triereference.Compact(reference.Uint64()))
		decoded, _, err := read(raw)
		if canonical != (err == nil) || canonical && decoded != reference.Uint64() {
			t.Fatalf("compact %x: %d, %v; client %v, canonical u64 %t", raw, decoded, err, reference, canonical)
		}
		if canonical {
			accepted++
		}
	}
	if accepted < 1000 {
		t.Fatalf("%d random compacts accepted", accepted)
	}
}

// A header authenticates against the blake2-256 of the encoding
// go-substrate-rpc-client gives it and no other hash, and the capture's
// re-encoding is that encoding, byte for byte.
func TestRootHeaderHashMatchesSubstrateClient(t *testing.T) {
	random := parityRand(t)
	numbers := []uint32{1, 63, 64, 1<<14 - 1, 1 << 14, 1<<30 - 1, 1 << 30, math.MaxUint32}
	for range 300 {
		numbers = append(numbers, random.Uint32()>>random.IntN(32)|1)
	}
	for i, number := range numbers {
		header := types.Header{Number: types.BlockNumber(number), Digest: types.Digest{}}
		for _, hash := range []*types.Hash{&header.ParentHash, &header.StateRoot, &header.ExtrinsicsRoot} {
			copy(hash[:], parityBytes(random, 32))
		}
		for range i % 9 {
			payload := types.Bytes(parityBytes(random, []int{0, 1, 63, 64, 65, 200}[random.IntN(6)]))
			engine := types.ConsensusEngineID(random.Uint32())
			header.Digest = append(header.Digest, []types.DigestItem{
				{IsOther: true, AsOther: payload},
				{IsConsensus: true, AsConsensus: types.Consensus{ConsensusEngineID: engine, Bytes: payload}},
				{IsSeal: true, AsSeal: types.Seal{ConsensusEngineID: engine, Bytes: payload}},
				{IsPreRuntime: true, AsPreRuntime: types.PreRuntime{ConsensusEngineID: engine, Bytes: payload}},
			}[random.IntN(4)])
		}
		encoded, err := codec.Encode(header)
		if err != nil {
			t.Fatal(err)
		}
		received := rootReceiptHeader{ParentHash: header.ParentHash.Hex(), Number: "0x" + strconv.FormatUint(uint64(number), 16), StateRoot: header.StateRoot.Hex(), ExtrinsicsRoot: header.ExtrinsicsRoot.Hex()}
		received.Digest.Logs = []string{}
		for _, item := range header.Digest {
			log, err := codec.EncodeToHex(item)
			if err != nil {
				t.Fatal(err)
			}
			received.Digest.Logs = append(received.Digest.Logs, log)
		}
		digest := blake2b.Sum256(encoded)
		expected := "0x" + hex.EncodeToString(digest[:])
		if decoded, err := received.authenticate(expected); err != nil || decoded != uint64(number) {
			t.Fatalf("header %x: number %d, %v", encoded, decoded, err)
		}
		if captured, err := historicalCaptureHeaderHex(received, expected); err != nil || captured != "0x"+hex.EncodeToString(encoded) {
			t.Fatalf("header %x captured as %s: %v", encoded, captured, err)
		}
		digest[random.IntN(32)] ^= 1 << random.IntN(8)
		if _, err := received.authenticate("0x" + hex.EncodeToString(digest[:])); err == nil {
			t.Fatalf("header %x authenticated against %x", encoded, digest)
		}
	}
}
