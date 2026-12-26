package merkle

// The reference side of the parity tests: go-ethereum's keccak256 and contract
// ABI encoder, math/big sums, and tree builders written from the specification
// by recursion instead of the product's bottom-up level arrays. Nothing here
// calls a function of this package, so a defect in the product cannot repeat
// itself in the expected value.

import (
	"encoding/binary"
	"math/big"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Replays a randomized parity test from the seed it logged.
const paritySeedEnv = "SN_PARITY_SEED"

// A seeded generator: the seed a failing run logs must reproduce its inputs,
// and the committed corpus must regenerate byte for byte. Only raw Uint64
// values are used, so no library distribution can change a corpus.
type parityRandom struct {
	source *rand.ChaCha8
}

func newParityRandom(label string) *parityRandom {
	return &parityRandom{source: rand.NewChaCha8([32]byte(crypto.Keccak256([]byte(label))))}
}

// Seeds a randomized test afresh on every run and logs the seed.
func parityRandomForTest(t *testing.T) *parityRandom {
	t.Helper()
	seed := strconv.FormatUint(rand.Uint64(), 10)
	if value := os.Getenv(paritySeedEnv); value != "" {
		seed = value
	}
	t.Logf("replay with %s=%s", paritySeedEnv, seed)
	return newParityRandom(t.Name() + "|" + seed)
}

func (self *parityRandom) intn(n int) int {
	return int(self.source.Uint64() % uint64(n))
}

func (self *parityRandom) hash() (h common.Hash) {
	for i := range 4 {
		binary.BigEndian.PutUint64(h[8*i:], self.source.Uint64())
	}
	return h
}

func (self *parityRandom) bytes(n int) []byte {
	out := make([]byte, 0, n+32)
	for len(out) < n {
		h := self.hash()
		out = append(out, h[:]...)
	}
	return out[:n]
}

// An unsigned value below 2^bits. One draw in four is an extreme: zero, one or
// the largest value; the others have a random width, so short values with
// leading zero bytes are common.
func (self *parityRandom) value(bits int) *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), uint(bits))
	switch self.intn(12) {
	case 0:
		return new(big.Int)
	case 1:
		return big.NewInt(1)
	case 2:
		return limit.Sub(limit, big.NewInt(1))
	}
	h := self.hash()
	width := uint(1 + self.intn(bits))
	return new(big.Int).Mod(h.Big(), limit.Lsh(big.NewInt(1), width))
}

// go-ethereum's abi.encode of values as a tuple of the named Solidity types.
func parityAbiEncode(typeNames []string, values ...any) []byte {
	arguments := abi.Arguments{}
	for _, typeName := range typeNames {
		argumentType, err := abi.NewType(typeName, "", nil)
		if err != nil {
			panic(err)
		}
		arguments = append(arguments, abi.Argument{Type: argumentType})
	}
	encoded, err := arguments.Pack(values...)
	if err != nil {
		panic(err)
	}
	return encoded
}

// OpenZeppelin's StandardMerkleTree leaf: the double keccak256 of abi.encode.
func parityMerkleLeaf(payload []byte) common.Hash {
	return crypto.Keccak256Hash(crypto.Keccak256(payload))
}

func parityKeyedLeaf(key common.Hash, value *big.Int) common.Hash {
	return parityMerkleLeaf(parityAbiEncode([]string{"bytes32", "uint256"}, key, value))
}

// OpenZeppelin's commutative keccak256 of two nodes.
func parityPairHash(a, b common.Hash) common.Hash {
	if a.Cmp(b) > 0 {
		a, b = b, a
	}
	return crypto.Keccak256Hash(a.Bytes(), b.Bytes())
}

// The left subtree of n > 1 nodes holds the largest power of two below n, as
// in RFC 6962. Promoting a trailing unpaired node gives exactly this shape.
func parityMerkleSplit(n int) int {
	split := 1
	for 2*split < n {
		split *= 2
	}
	return split
}

// The root over leaves in ascending order, by recursion on the split.
func parityMerkleRoot(sortedLeaves []common.Hash) common.Hash {
	if len(sortedLeaves) == 1 {
		return sortedLeaves[0]
	}
	split := parityMerkleSplit(len(sortedLeaves))
	return parityPairHash(parityMerkleRoot(sortedLeaves[:split]), parityMerkleRoot(sortedLeaves[split:]))
}

// The audit path of one position over leaves in ascending order, leaf to root.
func parityMerkleProof(sortedLeaves []common.Hash, position int) []common.Hash {
	if len(sortedLeaves) == 1 {
		return []common.Hash{}
	}
	split := parityMerkleSplit(len(sortedLeaves))
	if position < split {
		return append(parityMerkleProof(sortedLeaves[:split], position), parityMerkleRoot(sortedLeaves[split:]))
	}
	return append(parityMerkleProof(sortedLeaves[split:], position-split), parityMerkleRoot(sortedLeaves[:split]))
}

func parityMerkleVerify(root common.Hash, leaf common.Hash, proof []common.Hash) bool {
	if len(proof) == 0 {
		return leaf == root
	}
	return parityMerkleVerify(root, parityPairHash(leaf, proof[0]), proof[1:])
}

func paritySortedLeaves(leaves []common.Hash) []common.Hash {
	sorted := slices.Clone(leaves)
	slices.SortFunc(sorted, common.Hash.Cmp)
	return sorted
}

// One account of a reference sum tree.
type parityAccount struct {
	coldkey common.Hash
	value   *big.Int
}

// A node of a reference sum tree: its hash and its stated sum.
type parityNode struct {
	hash common.Hash
	sum  *big.Int
}

// The stated children of one internal node on a path.
type parityPathNode struct {
	left  parityNode
	right parityNode
}

// keccak256(0x00 ‖ coldkey ‖ uint256(value)). A tuple of static words has the
// same bytes under abi.encode and abi.encodePacked.
func paritySumLeafHash(coldkey common.Hash, value *big.Int) common.Hash {
	return crypto.Keccak256Hash([]byte{0}, parityAbiEncode([]string{"bytes32", "uint256"}, coldkey, value))
}

// keccak256(0x01 ‖ hL ‖ uint256(sL) ‖ hR ‖ uint256(sR)).
func paritySumNodeHash(left, right parityNode) common.Hash {
	return crypto.Keccak256Hash([]byte{1}, parityAbiEncode(
		[]string{"bytes32", "uint256", "bytes32", "uint256"}, left.hash, left.sum, right.hash, right.sum))
}

// The ledger sum tree of accounts, evaluated from the recurrence of
// VERSION2-FINAL.md §6.5 with every padding position present. Nodes are
// remembered, as a proof of every account visits them all.
type paritySumTree struct {
	accounts []parityAccount
	depth    int
	nodes    map[[2]int]parityNode
}

func newParitySumTree(accounts []parityAccount) *paritySumTree {
	return &paritySumTree{accounts: accounts, depth: paritySumDepth(uint64(len(accounts))), nodes: map[[2]int]parityNode{}}
}

// ceil(log2 n), as the bit length of n − 1.
func paritySumDepth(leafCount uint64) int {
	return new(big.Int).SetUint64(leafCount - 1).BitLen()
}

func (self *paritySumTree) node(level int, position int) parityNode {
	key := [2]int{level, position}
	if node, ok := self.nodes[key]; ok {
		return node
	}
	node := parityNode{sum: new(big.Int)}
	if level > 0 {
		left, right := self.node(level-1, 2*position), self.node(level-1, 2*position+1)
		node = parityNode{hash: paritySumNodeHash(left, right), sum: new(big.Int).Add(left.sum, right.sum)}
	} else if position < len(self.accounts) {
		account := self.accounts[position]
		node = parityNode{hash: paritySumLeafHash(account.coldkey, account.value), sum: account.value}
	}
	self.nodes[key] = node
	return node
}

func (self *paritySumTree) root() parityNode {
	return self.node(self.depth, 0)
}

// The siblings of an account, leaf to root.
func (self *paritySumTree) proof(index int) []parityNode {
	proof := []parityNode{}
	for level, position := 0, index; level < self.depth; level, position = level+1, position/2 {
		if position%2 == 0 {
			proof = append(proof, self.node(level, position+1))
		} else {
			proof = append(proof, self.node(level, position-1))
		}
	}
	return proof
}

// The stated children of every node above an account, root first.
func (self *paritySumTree) path(index int) []parityPathNode {
	path := []parityPathNode{}
	for level := self.depth; level > 0; level-- {
		position := index / (1 << level)
		path = append(path, parityPathNode{left: self.node(level-1, 2*position), right: self.node(level-1, 2*position+1)})
	}
	return path
}

// The outcomes LedgerTree.sol gives besides a value: the name of its revert.
const (
	parityInvalidLeafCount   = "InvalidLeafCount"
	parityMalformedPath      = "MalformedPath"
	parityArithmeticOverflow = "ArithmeticOverflow"
)

var parityMaxUint256 = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))

func parityLeafCountIsValid(leafCount uint64) bool {
	return 1 <= leafCount && leafCount <= 536870912
}

// A claim as LedgerTree.verifyLeaf receives it.
type parityClaim struct {
	root      common.Hash
	total     *big.Int
	leafCount uint64
	index     uint64
	account   parityAccount
	proof     []parityNode
}

// LedgerTree.verifyLeaf over math/big: the verdict, or the name of its revert.
func (self parityClaim) verify() (bool, string) {
	if !parityLeafCountIsValid(self.leafCount) {
		return false, parityInvalidLeafCount
	}
	if self.index >= self.leafCount || len(self.proof) != paritySumDepth(self.leafCount) {
		return false, ""
	}
	node := parityNode{hash: paritySumLeafHash(self.account.coldkey, self.account.value), sum: self.account.value}
	position := self.index
	for _, sibling := range self.proof {
		left, right := node, sibling
		if position%2 == 1 {
			left, right = sibling, node
		}
		node = parityNode{hash: paritySumNodeHash(left, right), sum: new(big.Int).Add(left.sum, right.sum)}
		if node.sum.Cmp(parityMaxUint256) > 0 {
			return false, parityArithmeticOverflow
		}
		position /= 2
	}
	return node.hash == self.root && node.sum.Cmp(self.total) == 0, ""
}

// An opened path as LedgerTree.walkPath receives it.
type parityOpening struct {
	root      common.Hash
	total     *big.Int
	leafCount uint64
	index     uint64
	account   parityAccount
	path      []parityPathNode
}

// LedgerTree.walkPath over math/big: the fault ordinal and its level, or the
// name of its revert.
func (self parityOpening) walk() (uint8, int, string) {
	if !parityLeafCountIsValid(self.leafCount) {
		return 0, 0, parityInvalidLeafCount
	}
	depth := paritySumDepth(self.leafCount)
	if self.index >= self.leafCount || len(self.path) != depth {
		return 0, 0, parityMalformedPath
	}
	node := parityNode{hash: self.root, sum: self.total}
	for i, children := range self.path {
		if paritySumNodeHash(children.left, children.right) != node.hash {
			return 0, 0, parityMalformedPath
		}
		if new(big.Int).Add(children.left.sum, children.right.sum).Cmp(node.sum) != 0 {
			return 1, depth - i, ""
		}
		node = children.left
		if self.index/(1<<(depth-i-1))%2 == 1 {
			node = children.right
		}
	}
	if node.sum.Cmp(self.account.value) < 0 {
		return 2, 0, ""
	}
	if node.hash != paritySumLeafHash(self.account.coldkey, node.sum) {
		return 3, 0, ""
	}
	return 0, 0, ""
}
