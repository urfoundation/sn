package merkle

// Committed corpora for the implementations that cannot link go-ethereum:
// LedgerTree.sol, the payout proof checks in STSubnet.sol, and the SDK's port.
// Every value is computed by parity_reference_test.go and none by this
// package, so each implementation is checked against go-ethereum's keccak256
// and ABI encoder and not against another of ours.
//
//	testdata/ledger_parity_corpus.json  the layout ledger_v2_vectors_test.go
//	                                    documents, so its decoders read it
//	testdata/merkle_parity_corpus.json  {proofCases, trailLeaves, trees}:
//	                                    trees is an array in the layout of
//	                                    merkle_vectors.json (payout leaves);
//	                                    proofCases is [{leaf, name, proof,
//	                                    root, valid}] for MerkleProof.verify;
//	                                    trailLeaves is STSubnet.TrailLeaf with
//	                                    its trailLeafHash. Uint256 fields are
//	                                    decimal strings.
//
// Run `go test ./merkle -run TestParityCorpus -update` to rewrite them, then
// copy both to the SDK's sn/merkle/testdata.

import (
	"bytes"
	"encoding/json"
	"math/big"
	"os"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

const (
	ledgerParityCorpusPath = "testdata/ledger_parity_corpus.json"
	merkleParityCorpusPath = "testdata/merkle_parity_corpus.json"

	// The corpora come from this fixed label, so they regenerate byte for byte.
	parityCorpusSeed = "urnetwork/sn/merkle parity corpus v1"
)

type merkleParityCorpus struct {
	ProofCases  []merkleParityProof `json:"proofCases"`
	TrailLeaves []merkleParityTrail `json:"trailLeaves"`
	Trees       []vectorCase        `json:"trees"`
}

type merkleParityProof struct {
	Leaf  string   `json:"leaf"`
	Name  string   `json:"name"`
	Proof []string `json:"proof"`
	Root  string   `json:"root"`
	Valid bool     `json:"valid"`
}

type merkleParityTrail struct {
	Coverage    string `json:"coverage"`
	FinalDigest string `json:"finalDigest"`
	Hash        string `json:"hash"`
	Index       string `json:"index"`
	PathId      string `json:"pathId"`
	ServerKeyId string `json:"serverKeyId"`
	ServerSigR  string `json:"serverSigR"`
	ServerSigS  string `json:"serverSigS"`
	VpkSigR     string `json:"vpkSigR"`
	VpkSigS     string `json:"vpkSigS"`
}

func parityCorpusAccount(index uint64, account parityAccount) ledgerVectorAccount {
	return ledgerVectorAccount{Coldkey: account.coldkey.Hex(), Cumulative: account.value.String(), Index: strconv.FormatUint(index, 10)}
}

func parityCorpusProof(proof []parityNode) []ledgerVectorNode {
	out := make([]ledgerVectorNode, len(proof))
	for i, node := range proof {
		out[i] = ledgerVectorNode{Hash: node.hash.Hex(), Sum: node.sum.String()}
	}
	return out
}

func parityCorpusPath(path []parityPathNode) []ledgerVectorPathNode {
	out := make([]ledgerVectorPathNode, len(path))
	for i, node := range path {
		out[i] = ledgerVectorPathNode{
			LeftHash: node.left.hash.Hex(), LeftSum: node.left.sum.String(),
			RightHash: node.right.hash.Hex(), RightSum: node.right.sum.String(),
		}
	}
	return out
}

func parityHexes(hashes []common.Hash) []string {
	out := make([]string, len(hashes))
	for i, hash := range hashes {
		out[i] = hash.Hex()
	}
	return out
}

func buildLedgerParityCorpus() ledgerVectorFile {
	random := newParityRandom(parityCorpusSeed + "|ledger")
	file := ledgerVectorFile{
		Scheme:            "urnetwork-ledger-sum-tree-v1",
		InvalidLeafCounts: []uint64{0, 536870913, 1073741823},
	}
	for _, leafCount := range []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 1023, 1024, 1025, 65535, 65536, 65537, 268435456, 268435457, 536870911, 536870912} {
		file.Depths = append(file.Depths, ledgerVectorDepth{Depth: paritySumDepth(leafCount), LeafCount: leafCount})
	}
	for range 24 {
		account := parityAccount{coldkey: random.hash(), value: random.value(256)}
		file.LeafHashes = append(file.LeafHashes, ledgerVectorLeafHash{
			Coldkey: account.coldkey.Hex(), Hash: paritySumLeafHash(account.coldkey, account.value).Hex(), Value: account.value.String(),
		})
		left := parityNode{hash: random.hash(), sum: random.value(256)}
		right := parityNode{hash: random.hash(), sum: random.value(256)}
		file.NodeHashes = append(file.NodeHashes, ledgerVectorNodeHash{
			Hash: paritySumNodeHash(left, right).Hex(), LeftHash: left.hash.Hex(), LeftSum: left.sum.String(),
			RightHash: right.hash.Hex(), RightSum: right.sum.String(),
		})
	}
	for _, n := range []int{1, 2, 3, 6, 7, 11, 16, 33} {
		accounts := parityAccounts(random, n)
		switch n {
		case 3:
			// An epoch that pays nobody.
			for i := range accounts {
				accounts[i].value = new(big.Int)
			}
		case 7:
			// The largest total of seven accounts, all the same account.
			for i := range accounts {
				accounts[i] = parityAccount{coldkey: accounts[0].coldkey, value: new(big.Int).Rsh(parityMaxUint256, 128)}
			}
		}
		tree := newParitySumTree(accounts)
		vector := ledgerVectorTree{
			Depth: tree.depth, LeafCount: uint64(n), Name: "parity_n" + strconv.Itoa(n),
			Root: tree.root().hash.Hex(), Total: tree.root().sum.String(),
		}
		for i, account := range accounts {
			vector.Accounts = append(vector.Accounts, parityCorpusAccount(uint64(i), account))
			vector.Proofs = append(vector.Proofs, parityCorpusProof(tree.proof(i)))
			vector.Paths = append(vector.Paths, parityCorpusPath(tree.path(i)))
		}
		file.Trees = append(file.Trees, vector)
	}
	for i := range 5 * parityClaimChanges {
		claim := parityRandomClaim(random, i%parityClaimChanges)
		valid, revert := claim.verify()
		file.ProofCases = append(file.ProofCases, ledgerVectorProof{
			Account: parityCorpusAccount(claim.index, claim.account), Error: revert, LeafCount: claim.leafCount,
			Name: "parity_claim_" + strconv.Itoa(i), Proof: parityCorpusProof(claim.proof), Root: claim.root.Hex(),
			Total: claim.total.String(), Valid: valid,
		})
	}
	for i := range 6 * parityOpeningChanges {
		opening := parityRandomOpening(random, i%parityOpeningChanges)
		fault, level, revert := opening.walk()
		file.FaultCases = append(file.FaultCases, ledgerVectorFault{
			Account: parityCorpusAccount(opening.index, opening.account), Error: revert, Fault: fault,
			LeafCount: opening.leafCount, Level: level, Name: "parity_path_" + strconv.Itoa(i),
			Path: parityCorpusPath(opening.path), Root: opening.root.Hex(), Total: opening.total.String(),
		})
	}
	return file
}

func buildMerkleParityCorpus() merkleParityCorpus {
	random := newParityRandom(parityCorpusSeed + "|merkle")
	corpus := merkleParityCorpus{}
	for _, n := range []int{1, 2, 3, 4, 6, 7, 9, 12, 15, 16, 17, 31} {
		c := vectorCase{Name: "parity_payout_" + strconv.Itoa(n), LeafType: leafTypePayout}
		leaves := []common.Hash{}
		for i := range n {
			key, value := random.hash(), random.value(256)
			if i == 2 {
				// The same coldkey at another value is another leaf.
				key = common.HexToHash(c.Leaves[1].Coldkey)
			}
			c.Leaves = append(c.Leaves, vectorLeaf{Coldkey: key.Hex(), Value: value.String()})
			leaves = append(leaves, parityKeyedLeaf(key, value))
		}
		sorted := paritySortedLeaves(leaves)
		root := parityMerkleRoot(sorted)
		c.Root = root.Hex()
		for i, leaf := range leaves {
			position := 0
			for sorted[position] != leaf {
				position++
			}
			proof := parityMerkleProof(sorted, position)
			c.Proofs = append(c.Proofs, parityHexes(proof))
			if i%4 != 0 {
				continue
			}
			flipped := random.hash()
			for _, change := range []struct {
				name  string
				root  common.Hash
				leaf  common.Hash
				proof []common.Hash
			}{
				{name: "honest", root: root, leaf: leaf, proof: proof},
				{name: "leaf", root: root, leaf: flipped, proof: proof},
				{name: "root", root: flipped, leaf: leaf, proof: proof},
				{name: "extended", root: root, leaf: leaf, proof: append(proof[:len(proof):len(proof)], flipped)},
				{name: "truncated", root: root, leaf: leaf, proof: proof[:max(0, len(proof)-1)]},
			} {
				corpus.ProofCases = append(corpus.ProofCases, merkleParityProof{
					Leaf: change.leaf.Hex(), Name: c.Name + "_" + strconv.Itoa(i) + "_" + change.name, Proof: parityHexes(change.proof),
					Root: change.root.Hex(), Valid: parityMerkleVerify(change.root, change.leaf, change.proof),
				})
			}
		}
		corpus.Trees = append(corpus.Trees, c)
	}
	for i := range 16 {
		index, serverKeyId, coverage := random.source.Uint64(), random.source.Uint64(), random.value(256)
		if i == 0 {
			index, serverKeyId, coverage = ^uint64(0), ^uint64(0), parityMaxUint256
		}
		words := [6]common.Hash{}
		for j := range words {
			words[j] = random.hash()
		}
		corpus.TrailLeaves = append(corpus.TrailLeaves, merkleParityTrail{
			Coverage: coverage.String(), FinalDigest: words[1].Hex(),
			Hash:  parityTrailLeaf(index, words[0], coverage, serverKeyId, words[1], words[2], words[3], words[4], words[5]).Hex(),
			Index: strconv.FormatUint(index, 10), PathId: words[0].Hex(), ServerKeyId: strconv.FormatUint(serverKeyId, 10),
			ServerSigR: words[2].Hex(), ServerSigS: words[3].Hex(), VpkSigR: words[4].Hex(), VpkSigS: words[5].Hex(),
		})
	}
	return corpus
}

// Rewrites a corpus under -update, and otherwise requires the committed bytes.
func checkParityCorpusFile(t *testing.T, path string, corpus any) {
	t.Helper()
	got, err := json.MarshalIndent(corpus, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("rewrote %s (%d bytes)", path, len(got))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the reference no longer gives %s; rewrite it with -update only for an intentional scheme change", path)
	}
}

func TestParityCorpusLedger(t *testing.T) {
	checkParityCorpusFile(t, ledgerParityCorpusPath, buildLedgerParityCorpus())
	checkLedgerVectorsFile(t, ledgerParityCorpusPath)
}

func TestParityCorpusMerkle(t *testing.T) {
	checkParityCorpusFile(t, merkleParityCorpusPath, buildMerkleParityCorpus())
	raw, err := os.ReadFile(merkleParityCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	var corpus merkleParityCorpus
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, c := range corpus.Trees {
		leaves := []Leaf{}
		for _, leaf := range c.Leaves {
			leaves = append(leaves, PayoutLeaf(mustHex32(t, leaf.Coldkey), mustBig(t, leaf.Value)))
		}
		tree := mustTree(t, leaves)
		if hex32(tree.Root()) != c.Root {
			t.Fatalf("%s: root %s, corpus %s", c.Name, hex32(tree.Root()), c.Root)
		}
		for i := range leaves {
			proof, err := tree.ProofAt(i)
			if err != nil {
				t.Fatal(err)
			}
			if len(proof) != len(c.Proofs[i]) {
				t.Fatalf("%s: proof %d has %d elements, corpus %d", c.Name, i, len(proof), len(c.Proofs[i]))
			}
			for j := range proof {
				if hex32(proof[j]) != c.Proofs[i][j] {
					t.Fatalf("%s: proof %d element %d is %s, corpus %s", c.Name, i, j, hex32(proof[j]), c.Proofs[i][j])
				}
			}
		}
	}
	verdicts := map[bool]int{}
	for _, c := range corpus.ProofCases {
		proof := make([][32]byte, len(c.Proof))
		for i := range proof {
			proof[i] = mustHex32(t, c.Proof[i])
		}
		if got := Verify(mustHex32(t, c.Root), Leaf(mustHex32(t, c.Leaf)), proof); got != c.Valid {
			t.Fatalf("%s: Verify = %v, corpus %v", c.Name, got, c.Valid)
		}
		verdicts[c.Valid]++
	}
	if verdicts[true] == 0 || verdicts[false] == 0 {
		t.Fatalf("proof cases %v do not cover both verdicts", verdicts)
	}
	for i, c := range corpus.TrailLeaves {
		index, serverKeyId := mustBig(t, c.Index).Uint64(), mustBig(t, c.ServerKeyId).Uint64()
		leaf := TrailLeaf(index, mustHex32(t, c.PathId), mustBig(t, c.Coverage), serverKeyId, mustHex32(t, c.FinalDigest),
			mustHex32(t, c.ServerSigR), mustHex32(t, c.ServerSigS), mustHex32(t, c.VpkSigR), mustHex32(t, c.VpkSigS))
		if hex32(leaf) != c.Hash {
			t.Fatalf("trail leaf %d: %s, corpus %s", i, hex32(leaf), c.Hash)
		}
	}
}
