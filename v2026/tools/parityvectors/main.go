// Writes the vectors that hold this repository's Python, and the BLAKE2b of its
// contracts, to vetted implementations. sim-testnet/peerreview/verify has a
// keccak, an xxhash and a secp256k1 recovery of its own;
// mainnet/guardian_associate.py composes library hashes into storage keys and
// swap commitments; evm/src/lib/Blake2b.sol drives the EIP-152 precompile.
//
// The Python files are arrays of {kind, in, out}, a vector a line. Bytes are
// hex, numbers decimal, and "refused" is the answer to a malformed input.
//
//	sim-testnet/peerreview/verify/crypto_parity_vectors.json
//	  keccak256  length n -> go-ethereum's keccak256 of the bytes 0, 1, 2, ... mod 251
//	  keccak256data  bytes -> the same of them
//	  twox128    length n -> pierrec's xxhash64 of those bytes under the seeds 0 and 1
//	  recover    hash, signature (r, s, v) -> the address of the EVM's ecrecover
//	mainnet/testdata/guardian_associate_vectors.json
//	  mapkey     pallet, item, account, hasher -> the storage key
//	  valuekey   pallet, item -> the storage key
//	  swap       account -> BlakeTwo256 of it
//	  swapv2     account, whether policies are imported -> the v2 commitment
//	  compact    SCALE compact bytes -> the number
//	  ss58       account -> go-subkey's address under prefix 42
//	merkle/testdata/blake2b_parity_corpus.json, for forge (evm/test/ParityCorpus.t.sol)
//	  blake2b256  the hash of the bytes 0, 1, 2, ... of each length from 0 to 128
//	  accounts, mirrors  addresses, and the BLAKE2b-256 of "evm:" and each
//
// The bytes come from SHAKE256 of a fixed label, so the output never changes.
// Run `go run ./tools/parityvectors` from the repository root to write the
// files again; this package's test fails while they are stale, and runs the
// Python tests that read them.
package main

import (
	"bytes"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"github.com/centrifuge/go-substrate-rpc-client/v4/xxhash"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/vedhavyas/go-subkey/v2"
	"golang.org/x/crypto/blake2b"
)

const (
	peerReviewVectorsPath = "sim-testnet/peerreview/verify/crypto_parity_vectors.json"
	guardianVectorsPath   = "mainnet/testdata/guardian_associate_vectors.json"
	blake2bCorpusPath     = "merkle/testdata/blake2b_parity_corpus.json"
)

type vector struct {
	Kind string   `json:"kind"`
	In   []string `json:"in"`
	Out  []string `json:"out"`
	Note string   `json:"note,omitempty"`
}

func main() {
	files, err := generate()
	if err == nil {
		for path, content := range files {
			if err = os.MkdirAll(filepath.Dir(path), 0755); err == nil {
				err = os.WriteFile(path, content, 0644)
			}
			if err != nil {
				break
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// The files by their path from the repository root.
func generate() (map[string][]byte, error) {
	peerReview, err := peerReviewVectors()
	if err != nil {
		return nil, err
	}
	guardian, err := guardianVectors()
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for path, vectors := range map[string][]vector{peerReviewVectorsPath: peerReview, guardianVectorsPath: guardian} {
		lines := [][]byte{}
		for _, v := range vectors {
			line, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			lines = append(lines, line)
		}
		files[path] = slices.Concat([]byte("[\n"), bytes.Join(lines, []byte(",\n")), []byte("\n]\n"))
	}
	corpus, err := json.MarshalIndent(blake2bCorpus(), "", " ")
	if err != nil {
		return nil, err
	}
	files[blake2bCorpusPath] = append(corpus, '\n')
	return files, nil
}

// The keys are in alphabetical order, as Foundry's JSON cheatcodes decode them.
func blake2bCorpus() any {
	corpus := struct {
		Accounts   []common.Address `json:"accounts"`
		Blake2b256 []common.Hash    `json:"blake2b256"`
		Mirrors    []common.Hash    `json:"mirrors"`
	}{}
	next := byteSource("blake2b corpus")
	for length := range 129 {
		corpus.Blake2b256 = append(corpus.Blake2b256, blake2b.Sum256(countingBytes(length)))
	}
	for i := range 32 {
		account := common.BytesToAddress(next(20))
		switch i {
		case 0:
			account = common.Address{}
		case 1:
			account = common.BytesToAddress(bytes.Repeat([]byte{0xff}, 20))
		}
		corpus.Accounts = append(corpus.Accounts, account)
		corpus.Mirrors = append(corpus.Mirrors, blake2b.Sum256(append([]byte("evm:"), account[:]...)))
	}
	return corpus
}

// A source of fixed bytes, which a label names.
func byteSource(label string) func(n int) []byte {
	source := sha3.NewSHAKE256()
	source.Write([]byte("urnetwork sn python parity v1: " + label))
	return func(n int) []byte {
		out := make([]byte, n)
		source.Read(out)
		return out
	}
}

func countingBytes(length int) []byte {
	out := make([]byte, length)
	for i := range out {
		out[i] = byte(i % 251)
	}
	return out
}

func peerReviewVectors() ([]vector, error) {
	next := byteSource("peer review")
	vectors := []vector{}
	// every length across three blocks of 136 bytes, and more than one stripe
	for length := range 420 {
		sum := crypto.Keccak256(countingBytes(length))
		vectors = append(vectors, vector{Kind: "keccak256", In: []string{strconv.Itoa(length)}, Out: []string{hex.EncodeToString(sum)}})
	}
	for length := range 140 {
		sum := xxhash.New128(countingBytes(length)).Sum(nil)
		vectors = append(vectors, vector{Kind: "twox128", In: []string{strconv.Itoa(length)}, Out: []string{hex.EncodeToString(sum)}})
	}
	for _, published := range []struct {
		note string
		data string
		out  string
	}{
		{"keccak256 of nothing", "", "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470"},
		{"keccak256 of abc", "abc", "4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45"},
		{"ERC-20's Transfer topic", "Transfer(address,address,uint256)", "ddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"},
	} {
		got := hex.EncodeToString(crypto.Keccak256([]byte(published.data)))
		if got != published.out {
			return nil, fmt.Errorf("%s is %s", published.note, got)
		}
		vectors = append(vectors, vector{Kind: "keccak256data", In: []string{hex.EncodeToString([]byte(published.data))}, Out: []string{got}, Note: published.note})
	}
	for range 40 {
		data := next(1 + int(next(1)[0]))
		vectors = append(vectors, vector{Kind: "keccak256data", In: []string{hex.EncodeToString(data)}, Out: []string{hex.EncodeToString(crypto.Keccak256(data))}})
	}

	addRecover := func(note string, hash []byte, r *big.Int, s *big.Int, v byte) (address string, err error) {
		signature := slices.Concat(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32)), []byte{v})
		// the precompile at address 1 (go-ethereum core/vm/contracts.go), which
		// takes a v of 27 and 28 alone; the scripts take 0 and 1 for them too
		recoveryId := v
		if 27 <= recoveryId {
			recoveryId -= 27
		}
		address = "refused"
		if crypto.ValidateSignatureValues(recoveryId, r, s, false) {
			publicKey, recoverErr := crypto.Ecrecover(hash, append(slices.Clone(signature[:64]), recoveryId))
			if recoverErr == nil {
				address = hex.EncodeToString(crypto.Keccak256(publicKey[1:])[12:])
			}
		}
		vectors = append(vectors, vector{Kind: "recover", In: []string{hex.EncodeToString(hash), hex.EncodeToString(signature)}, Out: []string{address}, Note: note})
		return address, nil
	}
	order := crypto.S256().Params().N
	number := func(data []byte) *big.Int { return new(big.Int).SetBytes(data) }
	// go-ethereum's own test signature
	published, err := addRecover("go-ethereum signature_test.go",
		common.FromHex("ce0677bb30baa8cf067c88db9811f4333d131bf8bcf12fe7065d211dce971008"),
		number(common.FromHex("90f27b8b488db00b00606796d2987f6a5f59ae62ea05effe84fef5b8b0e54998")),
		number(common.FromHex("4a691139ad57a3f0b906637673aa2f63d1f55cb1a69199d4009eea23ceaddc93")), 1)
	if err != nil {
		return nil, err
	}
	publicKey := common.FromHex("04e32df42865e97135acfb65f3bae71bdc86f4d49150ad6a440b6f15878109880a0a2b2667f7e725ceea70c673093bf67663e0312623c8e091b13cf2c0f11ef652")
	if want := hex.EncodeToString(crypto.Keccak256(publicKey[1:])[12:]); published != want {
		return nil, fmt.Errorf("go-ethereum's test signature recovers to %s, want %s", published, want)
	}
	// few keys: a recovery takes the script a third of a second
	for i := range 5 {
		key, err := crypto.ToECDSA(next(32))
		if err != nil {
			return nil, err
		}
		hash := next(32)
		if i == 1 {
			// a hash past the order
			hash = bytes.Repeat([]byte{0xff}, 32)
		}
		signature, err := crypto.Sign(hash, key)
		if err != nil {
			return nil, err
		}
		r, s, v := number(signature[:32]), number(signature[32:64]), signature[64]
		address, err := addRecover("signed", hash, r, s, v)
		if err != nil {
			return nil, err
		}
		if want := hex.EncodeToString(crypto.PubkeyToAddress(key.PublicKey).Bytes()); address != want {
			return nil, fmt.Errorf("a signature by %s recovers to %s", want, address)
		}
		flipped := new(big.Int).Sub(order, s)
		for _, c := range []struct {
			note string
			hash []byte
			r    *big.Int
			s    *big.Int
			v    byte
		}{
			{"signed, v from 27", hash, r, s, v + 27},
			{"the other v", hash, r, s, 1 - v},
			{"high S", hash, r, flipped, 1 - v},
			{"another hash", next(32), r, s, v},
			{"r that is often no x", hash, number(next(32)), s, v + 27},
		} {
			if _, err := addRecover(c.note, c.hash, c.r, c.s, c.v); err != nil {
				return nil, err
			}
		}
		if i != 0 {
			continue
		}
		one, top := big.NewInt(1), number(bytes.Repeat([]byte{0xff}, 32))
		for _, c := range []struct {
			note string
			hash []byte
			r    *big.Int
			s    *big.Int
			v    byte
		}{
			{"r = 0", hash, new(big.Int), s, v},
			{"s = 0", hash, r, new(big.Int), v},
			{"r = 1", hash, one, s, v},
			{"s = 1", hash, r, one, v},
			{"r = N - 1", hash, new(big.Int).Sub(order, one), s, v},
			{"s = N - 1", hash, r, new(big.Int).Sub(order, one), v},
			{"r = N", hash, order, s, v},
			{"s = N", hash, r, order, v},
			{"r past N", hash, top, s, v},
			{"s past N", hash, r, top, v},
			{"r = N + 1", hash, new(big.Int).Add(order, one), s, v},
			{"s = N + 1", hash, r, new(big.Int).Add(order, one), v},
			{"v = 2", hash, r, s, 2},
			{"v = 3", hash, r, s, 3},
			{"v = 26", hash, r, s, 26},
			{"v = 29", hash, r, s, 29},
			{"v = 255", hash, r, s, 255},
			{"a zero hash", make([]byte, 32), r, s, v},
			{"a hash of N", order.Bytes(), r, s, v},
		} {
			if _, err := addRecover(c.note, c.hash, c.r, c.s, c.v); err != nil {
				return nil, err
			}
		}
		// s R = h G: the recovered point is the point at infinity
		x, _ := crypto.S256().ScalarBaseMult(one.Bytes())
		hashOfOne := one.FillBytes(make([]byte, 32))
		for v := range byte(2) {
			if _, err := addRecover("the recovered key is the point at infinity, for one v", hashOfOne, x, one, v); err != nil {
				return nil, err
			}
		}
	}
	return vectors, nil
}

func guardianVectors() ([]vector, error) {
	next := byteSource("guardian associate")
	vectors := []vector{}
	add := func(kind string, out string, in ...string) {
		vectors = append(vectors, vector{Kind: kind, In: in, Out: []string{out}})
	}
	twox128 := func(text string) []byte { return xxhash.New128([]byte(text)).Sum(nil) }
	accounts := [][]byte{make([]byte, 32), bytes.Repeat([]byte{0xff}, 32)}
	for range 12 {
		accounts = append(accounts, next(32))
	}
	for _, names := range [][2]string{
		{"SubtensorModule", "Owner"}, {"SubtensorModule", "OwnedHotkeys"}, {"SubtensorModule", "ColdkeySwapAnnouncements"},
		{"System", "Account"}, {"Timestamp", "Now"}, {"MevShield", "NextKey"}, {"", ""},
	} {
		prefix := slices.Concat(twox128(names[0]), twox128(names[1]))
		add("valuekey", hex.EncodeToString(prefix), names[0], names[1])
		for _, account := range accounts[:4] {
			blake, err := blake2b.New(16, nil)
			if err != nil {
				return nil, err
			}
			blake.Write(account)
			add("mapkey", hex.EncodeToString(slices.Concat(prefix, blake.Sum(nil), account)), names[0], names[1], hex.EncodeToString(account), "blake2_128_concat")
			add("mapkey", hex.EncodeToString(slices.Concat(prefix, xxhash.New64Concat(account).Sum(nil))), names[0], names[1], hex.EncodeToString(account), "twox64_concat")
		}
	}
	for _, account := range accounts {
		text := hex.EncodeToString(account)
		legacy := blake2b.Sum256(account)
		add("swap", hex.EncodeToString(legacy[:]), text)
		// coldkey_swap_v2_announcement_hash: the SCALE bytes of (tag, account, bool)
		for flag, name := range []string{"false", "true"} {
			v2 := blake2b.Sum256(slices.Concat([]byte("coldkey-swap-v2-policy"), account, []byte{byte(flag)}))
			add("swapv2", hex.EncodeToString(v2[:]), text, name)
		}
		add("ss58", subkey.SS58Encode(account, 42), text)
	}
	for _, n := range []uint64{0, 1, 63, 64, 65, 255, 16383, 16384, 65535, 1<<30 - 1} {
		encoded, err := codec.Encode(types.NewUCompactFromUInt(n))
		if err != nil {
			return nil, err
		}
		add("compact", strconv.FormatUint(n, 10), hex.EncodeToString(encoded))
	}
	encoded, err := codec.Encode(types.NewUCompactFromUInt(1 << 30))
	if err != nil {
		return nil, err
	}
	// the script takes no length past four bytes
	add("compact", "refused", hex.EncodeToString(encoded))
	return vectors, nil
}
