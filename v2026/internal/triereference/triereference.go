// Package triereference is the reference side of the Substrate trie parity
// tests of crv4 and mainnet, and no shipped code imports it. No vetted
// Substrate trie exists for Go, so it is written from the Polkadot
// specification and sp-trie's node codec, apart from the trie code under test:
// keys are inserted one by one into a mutable trie, as trie-db's TrieDBMut does,
// where the code under test recurses over sorted ranges. The parity tests hold
// it to the roots the pinned Rust sdk recorded.
package triereference

import (
	"fmt"
	"math/big"
	"slices"

	"golang.org/x/crypto/blake2b"
)

// Trie is a Substrate trie without extension nodes, in state version 0
// (Layout 0, values inline) or 1 (Layout 1, values of 33 bytes and more
// replaced by their hash).
type Trie struct {
	layout uint8
	root   *node
}

// node is a leaf when it has no children.
type node struct {
	partial  []byte
	hasValue bool
	value    []byte
	children map[byte]*node
}

// New returns an empty trie of layout 0 or 1.
func New(layout uint8) *Trie {
	if layout > 1 {
		panic(fmt.Sprintf("triereference: layout %d", layout))
	}
	return &Trie{layout: layout}
}

// Ordered returns the trie of a list, as sp-trie's ordered_trie_root builds
// it: each value under the compact SCALE encoding of its index.
func Ordered(layout uint8, values [][]byte) *Trie {
	trie := New(layout)
	for index, value := range values {
		trie.Insert(Compact(uint64(index)), value)
	}
	return trie
}

// Insert sets key to value, replacing an earlier value.
func (self *Trie) Insert(key, value []byte) {
	nibbles := make([]byte, 0, 2*len(key))
	for _, b := range key {
		nibbles = append(nibbles, b/16, b%16)
	}
	self.root = insert(self.root, nibbles, slices.Clone(value))
}

func insert(at *node, nibbles, value []byte) *node {
	if at == nil {
		return &node{partial: nibbles, hasValue: true, value: value}
	}
	common := 0
	for common < len(nibbles) && common < len(at.partial) && nibbles[common] == at.partial[common] {
		common++
	}
	if common < len(at.partial) {
		// The key leaves the node's partial: a new branch takes the shared part.
		lower := &node{partial: at.partial[common+1:], hasValue: at.hasValue, value: at.value, children: at.children}
		at = &node{partial: at.partial[:common], children: map[byte]*node{at.partial[common]: lower}}
	}
	if common == len(nibbles) {
		at.hasValue, at.value = true, value
		return at
	}
	if at.children == nil {
		at.children = map[byte]*node{}
	}
	at.children[nibbles[common]] = insert(at.children[nibbles[common]], nibbles[common+1:], value)
	return at
}

// Root returns the trie's root hash.
func (self *Trie) Root() [32]byte {
	return blake2b.Sum256(self.RootNode())
}

// RootNode returns the root node's encoding.
func (self *Trie) RootNode() []byte {
	return self.encode(self.root, nil)
}

// Proof returns the blobs a raw storage proof of every key holds: the root
// node, every node its parent names by hash, and every value outside its node.
// Equal blobs are listed once.
func (self *Trie) Proof() [][]byte {
	seen := map[[32]byte]bool{}
	blobs := [][]byte{}
	record := func(blob []byte) {
		if hash := blake2b.Sum256(blob); !seen[hash] {
			seen[hash] = true
			blobs = append(blobs, blob)
		}
	}
	record(self.encode(self.root, record))
	return blobs
}

// encode returns the node's encoding; record, when set, is called with each
// blob under it that is named by hash.
func (self *Trie) encode(at *node, record func([]byte)) []byte {
	if at == nil {
		return []byte{0}
	}
	hashed := at.hasValue && self.layout == 1 && len(at.value) > 32
	// The node's kind is the header's leading bits and the rest is its length.
	var kind byte
	var kindBits int
	switch {
	case len(at.children) == 0 && hashed:
		kind, kindBits = 0b001, 3
	case len(at.children) == 0:
		kind, kindBits = 0b01, 2
	case hashed:
		kind, kindBits = 0b0001, 4
	case at.hasValue:
		kind, kindBits = 0b11, 2
	default:
		kind, kindBits = 0b10, 2
	}
	out := header(kind<<(8-kindBits), 1<<(8-kindBits)-1, len(at.partial))
	padded := at.partial
	if len(padded)%2 == 1 {
		padded = append([]byte{0}, padded...)
	}
	for pair := range slices.Chunk(padded, 2) {
		out = append(out, pair[0]*16+pair[1])
	}
	if len(at.children) > 0 {
		bitmap := 0
		for nibble := range at.children {
			bitmap += 1 << nibble
		}
		out = append(out, byte(bitmap%256), byte(bitmap/256))
	}
	if hashed {
		digest := blake2b.Sum256(at.value)
		out = append(out, digest[:]...)
		if record != nil {
			record(at.value)
		}
	} else if at.hasValue {
		out = append(append(out, Compact(uint64(len(at.value)))...), at.value...)
	}
	for nibble := range byte(16) {
		child, ok := at.children[nibble]
		if !ok {
			continue
		}
		encoded := self.encode(child, record)
		if len(encoded) > 31 {
			if record != nil {
				record(encoded)
			}
			digest := blake2b.Sum256(encoded)
			encoded = digest[:]
		}
		out = append(append(out, Compact(uint64(len(encoded)))...), encoded...)
	}
	return out
}

// header is sp-trie's size_and_prefix_iterator: a size below the mask sits in
// the first byte; otherwise the bytes after it add up to the rest, the last of
// them below 255.
func header(kind byte, mask int, size int) []byte {
	if size < mask {
		return []byte{kind + byte(size)}
	}
	out := []byte{kind + byte(mask)}
	rest := size - mask + 1
	for rest > 0 {
		if rest < 256 {
			out = append(out, byte(rest-1))
			rest = 0
		} else {
			out = append(out, 255)
			rest -= 255
		}
	}
	return out
}

// Compact is the compact SCALE encoding of value, from its definition: the low
// two bits are the mode, and the value follows in little-endian order.
func Compact(value uint64) []byte {
	n := new(big.Int).SetUint64(value)
	mode, width := int64(0), 1
	switch {
	case n.BitLen() <= 6:
	case n.BitLen() <= 14:
		mode, width = 1, 2
	case n.BitLen() <= 30:
		mode, width = 2, 4
	default:
		out := n.Bytes()
		slices.Reverse(out)
		return append([]byte{byte(4*(len(out)-4) + 3)}, out...)
	}
	n.Add(n.Lsh(n, 2), big.NewInt(mode))
	out := n.FillBytes(make([]byte, width))
	slices.Reverse(out)
	return out
}
