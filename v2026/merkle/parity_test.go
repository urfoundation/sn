package merkle

// Parity of both trees with go-ethereum and the independent builders of
// parity_reference_test.go: hashes, ABI encodings, roots, proofs, paths, and
// every accept or reject decision. Each comparison also covers the SDK's port
// of this package, which the apps verify payout proofs with.

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	sdkmerkle "github.com/urnetwork/sdk/v2026/sn/merkle"
)

// Converts reference nodes to the product's types. Values above uint256 never
// reach it: the reference generators stay inside the word.
func parityUint(value *big.Int) uint256.Int {
	converted, overflow := uint256.FromBig(value)
	if overflow || value.Sign() < 0 {
		panic("parity value is not a uint256")
	}
	return *converted
}

func parityLedgerAccounts(accounts []parityAccount) []LedgerAccount {
	out := make([]LedgerAccount, len(accounts))
	for i, account := range accounts {
		out[i] = LedgerAccount{Coldkey: account.coldkey, Cumulative: parityUint(account.value)}
	}
	return out
}

func parityLedgerProof(proof []parityNode) []LedgerNode {
	out := make([]LedgerNode, len(proof))
	for i, node := range proof {
		out[i] = LedgerNode{Hash: node.hash, Sum: parityUint(node.sum)}
	}
	return out
}

func paritySdkLedgerProof(proof []parityNode) []sdkmerkle.LedgerNode {
	out := make([]sdkmerkle.LedgerNode, len(proof))
	for i, node := range proof {
		out[i] = sdkmerkle.LedgerNode{Hash: node.hash, Sum: node.sum}
	}
	return out
}

func parityLedgerPath(path []parityPathNode) []LedgerPathNode {
	out := make([]LedgerPathNode, len(path))
	for i, node := range path {
		out[i] = LedgerPathNode{
			LeftHash: node.left.hash, LeftSum: parityUint(node.left.sum),
			RightHash: node.right.hash, RightSum: parityUint(node.right.sum),
		}
	}
	return out
}

func parityHashes(proof []common.Hash) [][32]byte {
	out := make([][32]byte, len(proof))
	for i, hash := range proof {
		out[i] = hash
	}
	return out
}

// Accounts for a reference tree. Zero balances, the largest balance and
// repeated coldkeys and accounts all occur, since a ledger may hold them.
func parityAccounts(random *parityRandom, n int) []parityAccount {
	accounts := make([]parityAccount, n)
	for i := range accounts {
		accounts[i] = parityAccount{coldkey: random.hash(), value: random.value(128)}
		if i > 0 && random.intn(8) == 0 {
			accounts[i].coldkey = accounts[random.intn(i)].coldkey
		}
		if i > 0 && random.intn(8) == 0 {
			accounts[i] = accounts[random.intn(i)]
		}
	}
	return accounts
}

// Every length up to two sponge blocks and beyond crosses the padding cases of
// the 136-byte rate.
func TestParityKeccak(t *testing.T) {
	random := parityRandomForTest(t)
	for n := range 300 {
		data := random.bytes(n)
		want := crypto.Keccak256Hash(data)
		if got := keccak256(data); got != want {
			t.Fatalf("keccak256(%x) = %x, go-ethereum %x", data, got, want)
		}
		if got := keccak(data); got != want {
			t.Fatalf("ledger keccak(%x) = %x, go-ethereum %x", data, got, want)
		}
		split := random.intn(n + 1)
		if got := keccak256(data[:split], data[split:]); got != want {
			t.Fatalf("keccak256(%x) in two parts at %d = %x, go-ethereum %x", data, split, got, want)
		}
	}
}

// The payout and effort leaves are (bytes32, uint256) tuples.
func TestParityMerkleKeyedLeaves(t *testing.T) {
	random := parityRandomForTest(t)
	values := []*big.Int{new(big.Int), big.NewInt(1), big.NewInt(10000), new(big.Int).Lsh(big.NewInt(1), 64), parityMaxUint256}
	for range 200 {
		values = append(values, random.value(256))
	}
	keys := []common.Hash{{}, common.MaxHash}
	for _, value := range values {
		for _, key := range append(keys, random.hash()) {
			want := parityKeyedLeaf(key, value)
			if got := PayoutLeaf(key, value); got != Leaf(want) {
				t.Fatalf("PayoutLeaf(%x, %s) = %x, reference %x", key, value, got, want)
			}
			if got := EffortLeaf(key, value); got != Leaf(want) {
				t.Fatalf("EffortLeaf(%x, %s) = %x, reference %x", key, value, got, want)
			}
			if got := sdkmerkle.PayoutLeaf(key, value); got != sdkmerkle.Leaf(want) {
				t.Fatalf("sdk PayoutLeaf(%x, %s) = %x, reference %x", key, value, got, want)
			}
			if got := sdkmerkle.EffortLeaf(key, value); got != sdkmerkle.Leaf(want) {
				t.Fatalf("sdk EffortLeaf(%x, %s) = %x, reference %x", key, value, got, want)
			}
		}
	}
}

// The validator trail leaf is the nine-word tuple of STSubnet.trailLeafHash.
func TestParityTrailLeaf(t *testing.T) {
	random := parityRandomForTest(t)
	for i := range 200 {
		index, serverKeyId := random.source.Uint64(), random.source.Uint64()
		switch i {
		case 0:
			index, serverKeyId = 0, 0
		case 1:
			index, serverKeyId = ^uint64(0), ^uint64(0)
		}
		coverage := random.value(256)
		words := [6]common.Hash{}
		for j := range words {
			words[j] = random.hash()
		}
		want := parityTrailLeaf(index, words[0], coverage, serverKeyId, words[1], words[2], words[3], words[4], words[5])
		if got := TrailLeaf(index, words[0], coverage, serverKeyId, words[1], words[2], words[3], words[4], words[5]); got != Leaf(want) {
			t.Fatalf("TrailLeaf(%d, %x, %s, %d) = %x, reference %x", index, words[0], coverage, serverKeyId, got, want)
		}
		if got := sdkmerkle.TrailLeaf(index, words[0], coverage, serverKeyId, words[1], words[2], words[3], words[4], words[5]); got != sdkmerkle.Leaf(want) {
			t.Fatalf("sdk TrailLeaf(%d, %x, %s, %d) = %x, reference %x", index, words[0], coverage, serverKeyId, got, want)
		}
	}
}

func parityTrailLeaf(index uint64, pathId common.Hash, coverage *big.Int, serverKeyId uint64, finalDigest, serverSigR, serverSigS, vpkSigR, vpkSigS common.Hash) common.Hash {
	return parityMerkleLeaf(parityAbiEncode(
		[]string{"uint256", "bytes32", "uint256", "uint64", "bytes32", "bytes32", "bytes32", "bytes32", "bytes32"},
		new(big.Int).SetUint64(index), pathId, coverage, serverKeyId, finalDigest, serverSigR, serverSigS, vpkSigR, vpkSigS))
}

// Builds one set of leaves with the product, its SDK port and the reference,
// and compares the root and every proof by input order.
func checkMerkleTreeParity(t *testing.T, leafHashes []common.Hash) {
	t.Helper()
	leaves := make([]Leaf, len(leafHashes))
	sdkLeaves := make([]sdkmerkle.Leaf, len(leafHashes))
	for i, leaf := range leafHashes {
		leaves[i], sdkLeaves[i] = Leaf(leaf), sdkmerkle.Leaf(leaf)
	}
	tree, err := NewTree(leaves)
	if err != nil {
		t.Fatalf("NewTree(%d leaves): %v", len(leaves), err)
	}
	sdkTree, err := sdkmerkle.NewTree(sdkLeaves)
	if err != nil {
		t.Fatalf("sdk NewTree(%d leaves): %v", len(leaves), err)
	}
	sorted := paritySortedLeaves(leafHashes)
	root := parityMerkleRoot(sorted)
	if tree.Root() != root || sdkTree.Root() != root {
		t.Fatalf("%d leaves %x: root %x, sdk %x, reference %x", len(leaves), leafHashes, tree.Root(), sdkTree.Root(), root)
	}
	if tree.Len() != len(leafHashes) {
		t.Fatalf("Len() = %d of %d leaves", tree.Len(), len(leafHashes))
	}
	step := 1 + len(leafHashes)/128
	for i := 0; i < len(leafHashes); i += step {
		position, _ := slices.BinarySearchFunc(sorted, leafHashes[i], common.Hash.Cmp)
		reference := parityMerkleProof(sorted, position)
		want := parityHashes(reference)
		byIndex, err := tree.ProofAt(i)
		if err != nil || !slices.Equal(byIndex, want) {
			t.Fatalf("%d leaves: ProofAt(%d) = %x, %v; reference %x", len(leaves), i, byIndex, err, want)
		}
		byLeaf, err := tree.Proof(leaves[i])
		if err != nil || !slices.Equal(byLeaf, want) {
			t.Fatalf("%d leaves: Proof(%x) = %x, %v; reference %x", len(leaves), leaves[i], byLeaf, err, want)
		}
		sdkProof, err := sdkTree.ProofAt(i)
		if err != nil || !slices.Equal(sdkProof, want) {
			t.Fatalf("%d leaves: sdk ProofAt(%d) = %x, %v; reference %x", len(leaves), i, sdkProof, err, want)
		}
		if !parityMerkleVerify(root, leafHashes[i], reference) || !Verify(root, leaves[i], want) || !sdkmerkle.Verify(root, sdkLeaves[i], want) {
			t.Fatalf("%d leaves: the reference proof of leaf %d does not verify", len(leaves), i)
		}
	}
}

func TestParityMerkleTree(t *testing.T) {
	random := parityRandomForTest(t)
	counts := []int{127, 128, 129, 255, 256, 257, 1023, 1024, 1025}
	for n := 1; n <= 66; n++ {
		counts = append(counts, n)
	}
	for range 8 {
		counts = append(counts, 1+random.intn(1500))
	}
	for _, n := range counts {
		leaves := make([]common.Hash, n)
		for i := range leaves {
			leaves[i] = random.hash()
		}
		checkMerkleTreeParity(t, leaves)
	}
	// Extreme node values sort first and last.
	checkMerkleTreeParity(t, []common.Hash{common.MaxHash, {}, random.hash()})
}

// OpenZeppelin leaves a leaf set's uniqueness to the caller; this package
// refuses an empty set and any repeated leaf, wherever the two copies stand.
func TestParityMerkleTreeRefusesEmptyAndRepeatedLeaves(t *testing.T) {
	random := parityRandomForTest(t)
	if _, err := NewTree(nil); !errors.Is(err, ErrEmptyTree) {
		t.Fatalf("empty tree: %v", err)
	}
	if _, err := sdkmerkle.NewTree(nil); !errors.Is(err, sdkmerkle.ErrEmptyTree) {
		t.Fatalf("sdk empty tree: %v", err)
	}
	for n := 2; n <= 40; n++ {
		leaves := make([]Leaf, n)
		for i := range leaves {
			leaves[i] = Leaf(random.hash())
		}
		from, to := random.intn(n), random.intn(n)
		if from == to {
			continue
		}
		leaves[to] = leaves[from]
		sdkLeaves := make([]sdkmerkle.Leaf, n)
		for i := range leaves {
			sdkLeaves[i] = sdkmerkle.Leaf(leaves[i])
		}
		if _, err := NewTree(leaves); !errors.Is(err, ErrDuplicateLeaf) {
			t.Fatalf("leaf %x at %d and %d of %d: %v", leaves[from], from, to, n, err)
		}
		if _, err := sdkmerkle.NewTree(sdkLeaves); !errors.Is(err, sdkmerkle.ErrDuplicateLeaf) {
			t.Fatalf("sdk leaf %x at %d and %d of %d: %v", leaves[from], from, to, n, err)
		}
	}
}

// Verify gives the reference verdict on honest proofs and on proofs with one
// change, in either direction: some changes keep a proof valid, such as the
// order of a pair's halves, and none may be called wrong by assumption.
func TestParityMerkleVerify(t *testing.T) {
	random := parityRandomForTest(t)
	accepted, rejected := 0, 0
	for range 1500 {
		n := 1 + random.intn(40)
		leaves := make([]common.Hash, n)
		for i := range leaves {
			leaves[i] = random.hash()
		}
		sorted := paritySortedLeaves(leaves)
		position := random.intn(n)
		root, leaf, proof := parityMerkleRoot(sorted), sorted[position], parityMerkleProof(sorted, position)
		switch random.intn(9) {
		case 0, 1:
		case 2:
			root[random.intn(32)] ^= 1 << random.intn(8)
		case 3:
			leaf[random.intn(32)] ^= 1 << random.intn(8)
		case 4:
			if len(proof) > 0 {
				proof[random.intn(len(proof))][random.intn(32)] ^= 1 << random.intn(8)
			}
		case 5:
			if len(proof) > 0 {
				proof = proof[:len(proof)-1]
			}
		case 6:
			proof = append(proof, random.hash())
		case 7:
			if len(proof) > 1 {
				proof[0], proof[1] = proof[1], proof[0]
			}
		case 8:
			// A proof from an inner node is a valid proof of that node.
			if len(proof) > 0 {
				leaf, proof = parityPairHash(leaf, proof[0]), proof[1:]
			}
		}
		want := parityMerkleVerify(root, leaf, proof)
		if want {
			accepted++
		} else {
			rejected++
		}
		if got := Verify(root, Leaf(leaf), parityHashes(proof)); got != want {
			t.Fatalf("Verify(%x, %x, %x) = %v, reference %v", root, leaf, proof, got, want)
		}
		if got := sdkmerkle.Verify(root, sdkmerkle.Leaf(leaf), parityHashes(proof)); got != want {
			t.Fatalf("sdk Verify(%x, %x, %x) = %v, reference %v", root, leaf, proof, got, want)
		}
	}
	if accepted < 100 || rejected < 100 {
		t.Fatalf("%d accepted and %d rejected cases do not cover both verdicts", accepted, rejected)
	}
}

// The published root of the @openzeppelin/merkle-tree README example, two
// (address, uint256) leaves.
func TestParityOpenZeppelinReadmeRoot(t *testing.T) {
	leaves := []Leaf{}
	for _, c := range []struct {
		address string
		amount  string
	}{
		{address: "0x1111111111111111111111111111111111111111", amount: "5000000000000000000"},
		{address: "0x2222222222222222222222222222222222222222", amount: "2500000000000000000"},
	} {
		amount, _ := new(big.Int).SetString(c.amount, 10)
		leaves = append(leaves, LeafFromPayload(parityAbiEncode([]string{"address", "uint256"}, common.HexToAddress(c.address), amount)))
	}
	tree, err := NewTree(leaves)
	if err != nil {
		t.Fatal(err)
	}
	if got := common.Hash(tree.Root()).Hex(); got != "0xd4dee0beab2d53f2cc83e567171bd2820e49898130a22622b10ead383e90bd77" {
		t.Fatalf("root %s is not the published one", got)
	}
}

func TestParityLedgerHashes(t *testing.T) {
	random := parityRandomForTest(t)
	for i := range 400 {
		left := parityNode{hash: random.hash(), sum: random.value(256)}
		right := parityNode{hash: random.hash(), sum: random.value(256)}
		if i == 0 {
			left, right = parityNode{sum: new(big.Int)}, parityNode{sum: new(big.Int)}
		}
		leftSum, rightSum := parityUint(left.sum), parityUint(right.sum)
		leaf := paritySumLeafHash(left.hash, left.sum)
		if got := LedgerLeafHash(left.hash, &leftSum); got != leaf {
			t.Fatalf("LedgerLeafHash(%x, %s) = %x, reference %x", left.hash, left.sum, got, leaf)
		}
		if got := sdkmerkle.LedgerLeafHash(left.hash, left.sum); got != leaf {
			t.Fatalf("sdk LedgerLeafHash(%x, %s) = %x, reference %x", left.hash, left.sum, got, leaf)
		}
		node := paritySumNodeHash(left, right)
		if got := LedgerNodeHash(left.hash, &leftSum, right.hash, &rightSum); got != node {
			t.Fatalf("LedgerNodeHash(%x, %s, %x, %s) = %x, reference %x", left.hash, left.sum, right.hash, right.sum, got, node)
		}
		if got := sdkmerkle.LedgerNodeHash(left.hash, left.sum, right.hash, right.sum); got != node {
			t.Fatalf("sdk LedgerNodeHash(%x, %s, %x, %s) = %x, reference %x", left.hash, left.sum, right.hash, right.sum, got, node)
		}
	}
}

func TestParityLedgerDepth(t *testing.T) {
	random := parityRandomForTest(t)
	leafCounts := []uint64{0, ^uint64(0)}
	for bit := range 32 {
		power := uint64(1) << bit
		leafCounts = append(leafCounts, power-1, power, power+1)
	}
	for range 1000 {
		leafCounts = append(leafCounts, random.source.Uint64()>>random.intn(64))
	}
	for _, leafCount := range leafCounts {
		depth, err := LedgerTreeDepth(leafCount)
		sdkDepth, sdkErr := sdkmerkle.LedgerTreeDepth(leafCount)
		if !parityLeafCountIsValid(leafCount) {
			if !errors.Is(err, ErrLedgerLeafCount) || !errors.Is(sdkErr, sdkmerkle.ErrLedgerLeafCount) {
				t.Fatalf("LedgerTreeDepth(%d): %v, sdk %v", leafCount, err, sdkErr)
			}
			continue
		}
		if want := paritySumDepth(leafCount); err != nil || sdkErr != nil || depth != want || sdkDepth != want {
			t.Fatalf("LedgerTreeDepth(%d) = %d, %v; sdk %d, %v; reference %d", leafCount, depth, err, sdkDepth, sdkErr, want)
		}
	}
}

func TestParityLedgerTree(t *testing.T) {
	random := parityRandomForTest(t)
	counts := []int{63, 64, 65, 127, 128, 129, 1 + random.intn(700)}
	for n := 1; n <= 34; n++ {
		counts = append(counts, n)
	}
	for _, n := range counts {
		accounts := parityAccounts(random, n)
		if n == 17 {
			// The largest total a tree of n accounts can have.
			for i := range accounts {
				accounts[i].value = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
			}
		}
		tree, err := BuildLedgerSumTree(context.Background(), parityLedgerAccounts(accounts))
		if err != nil {
			t.Fatalf("BuildLedgerSumTree(%d accounts): %v", n, err)
		}
		reference := newParitySumTree(accounts)
		want := reference.root()
		root, total := tree.Root()
		if root != want.hash || total.ToBig().Cmp(want.sum) != 0 || tree.Depth() != reference.depth || tree.LeafCount() != uint64(n) {
			t.Fatalf("%d accounts %v: root %x total %s depth %d, reference %x %s %d", n, accounts, root, total.Dec(), tree.Depth(), want.hash, want.sum, reference.depth)
		}
		for i := range accounts {
			proof, err := tree.Proof(uint64(i))
			if wantProof := parityLedgerProof(reference.proof(i)); err != nil || !slices.Equal(proof, wantProof) {
				t.Fatalf("%d accounts: proof of %d = %v, %v; reference %v", n, i, proof, err, wantProof)
			}
			path, err := tree.Path(uint64(i))
			if wantPath := parityLedgerPath(reference.path(i)); err != nil || !slices.Equal(path, wantPath) {
				t.Fatalf("%d accounts: path of %d = %v, %v; reference %v", n, i, path, err, wantPath)
			}
		}
		if _, err := tree.Proof(uint64(n)); !errors.Is(err, ErrLedgerIndex) {
			t.Fatalf("%d accounts: proof of index %d: %v", n, n, err)
		}
		if _, err := tree.Path(uint64(n)); !errors.Is(err, ErrLedgerIndex) {
			t.Fatalf("%d accounts: path of index %d: %v", n, n, err)
		}
	}
}

func TestParityLedgerTreeRefusesEmptyAndOversizedValues(t *testing.T) {
	random := parityRandomForTest(t)
	if _, err := BuildLedgerSumTree(context.Background(), nil); !errors.Is(err, ErrLedgerLeafCount) {
		t.Fatalf("empty tree: %v", err)
	}
	for range 100 {
		n := 1 + random.intn(20)
		accounts := parityAccounts(random, n)
		value := new(big.Int).Lsh(big.NewInt(1), 128)
		accounts[random.intn(n)].value = value.Or(value, random.value(256))
		if _, err := BuildLedgerSumTree(context.Background(), parityLedgerAccounts(accounts)); !errors.Is(err, ErrLedgerValueRange) {
			t.Fatalf("%v: %v", accounts, err)
		}
	}
}

// The product, and its SDK port, give the reference verdict. They answer false
// where LedgerTree.verifyLeaf reverts.
func checkLedgerClaimParity(t *testing.T, claim parityClaim) (bool, string) {
	t.Helper()
	want, revert := claim.verify()
	total, value := parityUint(claim.total), parityUint(claim.account.value)
	if got := VerifyLedgerProof(claim.root, &total, claim.leafCount, claim.index, claim.account.coldkey, &value, parityLedgerProof(claim.proof)); got != want {
		t.Fatalf("VerifyLedgerProof(%+v) = %v, reference %v %s", claim, got, want, revert)
	}
	if got := sdkmerkle.VerifyLedgerProof(claim.root, claim.total, claim.leafCount, claim.index, claim.account.coldkey, claim.account.value, paritySdkLedgerProof(claim.proof)); got != want {
		t.Fatalf("sdk VerifyLedgerProof(%+v) = %v, reference %v %s", claim, got, want, revert)
	}
	return want, revert
}

// An honest claim, or one with a single change.
func parityRandomClaim(random *parityRandom, change int) parityClaim {
	n := 1 + random.intn(24)
	accounts := parityAccounts(random, n)
	tree := newParitySumTree(accounts)
	index := random.intn(n)
	claim := parityClaim{
		root: tree.root().hash, total: tree.root().sum, leafCount: uint64(n), index: uint64(index),
		account: accounts[index], proof: tree.proof(index),
	}
	switch level := random.intn(len(claim.proof) + 1); change {
	case 0:
	case 1:
		claim.root[random.intn(32)] ^= 1 << random.intn(8)
	case 2:
		claim.total = new(big.Int).Add(claim.total, big.NewInt(1))
	case 3:
		claim.account.coldkey[random.intn(32)] ^= 1 << random.intn(8)
	case 4:
		claim.account.value = new(big.Int).Add(claim.account.value, big.NewInt(1))
	case 5:
		claim.index ^= 1 << random.intn(6)
	case 6:
		// The leaf count sets only the depth and the index bound.
		claim.leafCount = uint64(1 + random.intn(40))
	case 7:
		claim.leafCount = [...]uint64{0, MaxLedgerLeafCount, MaxLedgerLeafCount + 1, ^uint64(0)}[random.intn(4)]
	case 8:
		claim.proof = append(claim.proof, parityNode{hash: random.hash(), sum: random.value(256)})
	case 9:
		if level < len(claim.proof) {
			claim.proof = slices.Delete(claim.proof, level, level+1)
		}
	case 10:
		if level < len(claim.proof) {
			claim.proof[level].hash[random.intn(32)] ^= 1 << random.intn(8)
		}
	case 11:
		if level < len(claim.proof) {
			claim.proof[level].sum = random.value(256)
		}
	case 12:
		if len(claim.proof) > 1 {
			claim.proof[0], claim.proof[1] = claim.proof[1], claim.proof[0]
		}
	case 13:
		claim = parityFoldedClaim(random, 1+random.intn(29), 256)
	case 14:
		claim = parityFoldedClaim(random, 1+random.intn(29), 250)
	}
	return claim
}

const parityClaimChanges = 15

// A claim whose root and total are the fold of random siblings, at any depth
// up to the deepest tree. With wide sums the fold may pass 2^256, where the
// stated total wraps as an attacker would state it.
func parityFoldedClaim(random *parityRandom, depth int, bits int) parityClaim {
	leafCount := uint64(1)<<(depth-1) + 1 + random.source.Uint64()%(uint64(1)<<(depth-1))
	claim := parityClaim{
		leafCount: leafCount, index: random.source.Uint64() % leafCount,
		account: parityAccount{coldkey: random.hash(), value: random.value(bits)},
	}
	node := parityNode{hash: paritySumLeafHash(claim.account.coldkey, claim.account.value), sum: claim.account.value}
	position := claim.index
	for range depth {
		sibling := parityNode{hash: random.hash(), sum: random.value(bits)}
		claim.proof = append(claim.proof, sibling)
		left, right := node, sibling
		if position%2 == 1 {
			left, right = sibling, node
		}
		sum := new(big.Int).Add(left.sum, right.sum)
		node = parityNode{hash: paritySumNodeHash(left, right), sum: sum.And(sum, parityMaxUint256)}
		position /= 2
	}
	claim.root, claim.total = node.hash, node.sum
	return claim
}

func TestParityLedgerClaims(t *testing.T) {
	random := parityRandomForTest(t)
	outcomes := map[string]int{}
	for i := range 3000 {
		valid, revert := checkLedgerClaimParity(t, parityRandomClaim(random, i%parityClaimChanges))
		if valid {
			revert = "valid"
		}
		outcomes[revert]++
	}
	for _, outcome := range []string{"valid", "", parityInvalidLeafCount, parityArithmeticOverflow} {
		if outcomes[outcome] < 50 {
			t.Fatalf("outcome %q occurs %d times: %v", outcome, outcomes[outcome], outcomes)
		}
	}
}

// The largest total is accepted and one more overflows.
func TestParityLedgerClaimAtUint256Limit(t *testing.T) {
	for _, over := range []int64{0, 1} {
		account := parityAccount{coldkey: common.Hash{1}, value: new(big.Int).Sub(parityMaxUint256, big.NewInt(7))}
		sibling := parityNode{hash: common.Hash{2}, sum: big.NewInt(7 + over)}
		leaf := parityNode{hash: paritySumLeafHash(account.coldkey, account.value), sum: account.value}
		sum := new(big.Int).Add(leaf.sum, sibling.sum)
		claim := parityClaim{
			root: paritySumNodeHash(leaf, sibling), total: sum.And(sum, parityMaxUint256), leafCount: 2,
			account: account, proof: []parityNode{sibling},
		}
		valid, revert := checkLedgerClaimParity(t, claim)
		if valid != (over == 0) || (revert == parityArithmeticOverflow) != (over == 1) {
			t.Fatalf("a sum %d above the limit: %v %q", over, valid, revert)
		}
	}
}

// Opens a path through a tree whose node sums may be stated dishonestly. The
// hashes are always consistent, so a lie about a sum is the only fault above
// the leaf.
func parityRandomOpening(random *parityRandom, change int) parityOpening {
	depth := random.intn(9)
	if random.intn(10) == 0 {
		depth = 29
	}
	leafCount := uint64(1) << depth
	if depth > 0 {
		leafCount -= random.source.Uint64() % (leafCount / 2)
	}
	opening := parityOpening{
		leafCount: leafCount, index: random.source.Uint64() % leafCount,
		account: parityAccount{coldkey: random.hash(), value: random.value(128)},
	}
	stated := new(big.Int).Add(opening.account.value, random.value(64))
	node := parityNode{hash: paritySumLeafHash(opening.account.coldkey, stated), sum: stated}
	lie := -1
	if change == 1 && depth > 0 {
		lie = random.intn(depth)
	}
	position := opening.index
	for level := range depth {
		sibling := parityNode{hash: random.hash(), sum: random.value(128)}
		if lie == level && random.intn(2) == 0 {
			// Sums that agree only modulo 2^256.
			sibling.sum = new(big.Int).Sub(parityMaxUint256, random.value(64))
		}
		children := parityPathNode{left: node, right: sibling}
		if position%2 == 1 {
			children = parityPathNode{left: sibling, right: node}
		}
		sum := new(big.Int).Add(children.left.sum, children.right.sum)
		if lie == level && sum.Cmp(parityMaxUint256) <= 0 {
			sum = random.value(129)
		}
		node = parityNode{hash: paritySumNodeHash(children.left, children.right), sum: new(big.Int).And(sum, parityMaxUint256)}
		opening.path = append([]parityPathNode{children}, opening.path...)
		position /= 2
	}
	opening.root, opening.total = node.hash, node.sum
	switch change {
	case 2:
		opening.account.value = new(big.Int).Add(stated, big.NewInt(1))
	case 3:
		opening.account.coldkey[random.intn(32)] ^= 1 << random.intn(8)
	case 4:
		opening.root[random.intn(32)] ^= 1 << random.intn(8)
	case 5:
		opening.total = random.value(256)
	case 6:
		opening.index ^= 1 << random.intn(30)
	case 7:
		opening.leafCount = [...]uint64{0, MaxLedgerLeafCount, MaxLedgerLeafCount + 1, ^uint64(0)}[random.intn(4)]
	case 8:
		if len(opening.path) > 0 {
			opening.path = opening.path[:len(opening.path)-1]
		}
	case 9:
		opening.path = append(opening.path, parityPathNode{left: node, right: node})
	case 10:
		if len(opening.path) > 0 {
			level := random.intn(len(opening.path))
			opening.path[level].left, opening.path[level].right = opening.path[level].right, opening.path[level].left
		}
	}
	return opening
}

const parityOpeningChanges = 11

func checkLedgerOpeningParity(t *testing.T, opening parityOpening) (uint8, int, string) {
	t.Helper()
	wantFault, wantLevel, wantRevert := opening.walk()
	total, value := parityUint(opening.total), parityUint(opening.account.value)
	fault, level, err := WalkLedgerPath(opening.root, &total, opening.leafCount, opening.index, opening.account.coldkey, &value, parityLedgerPath(opening.path))
	if uint8(fault) != wantFault || level != wantLevel || ledgerVectorError(err) != wantRevert {
		t.Fatalf("WalkLedgerPath(%+v) = %v at %d, %v; reference %d at %d, %q", opening, fault, level, err, wantFault, wantLevel, wantRevert)
	}
	return wantFault, wantLevel, wantRevert
}

func TestParityLedgerPaths(t *testing.T) {
	random := parityRandomForTest(t)
	faults := [4]int{}
	reverts := map[string]int{}
	for i := range 3000 {
		fault, _, revert := checkLedgerOpeningParity(t, parityRandomOpening(random, i%parityOpeningChanges))
		if revert == "" {
			faults[fault]++
		}
		reverts[revert]++
	}
	if slices.Min(faults[:]) < 50 || reverts[parityMalformedPath] < 50 || reverts[parityInvalidLeafCount] < 50 {
		t.Fatalf("faults %v and reverts %v do not cover every outcome", faults, reverts)
	}
}
