// Parity of the sdk's own Ethereum code (sdk/sn/evm: keys, EIP-55, RLP,
// transaction signing, recovery and ABI) with go-ethereum, which the sdk does
// not depend on. This repository holds the live comparison, over random cases,
// and makes the vectors the sdk's own tests replay
// (sdk/sn/evm/testdata/geth_vectors.json).
package onchain

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/urnetwork/sdk/v2026/sn/evm"
	"github.com/urnetwork/sdk/v2026/sn/merkle"
)

// One case: a kind, its inputs and what go-ethereum gives for them. Numbers
// are decimal, bytes are hex.
type gethVector struct {
	Kind string   `json:"kind"`
	In   []string `json:"in"`
	Out  []string `json:"out"`
}

// The sdk's answer to one case, in the form the vector holds.
func replayGethVector(vector gethVector) (out []string, err error) {
	number := func(text string) *big.Int {
		value, ok := new(big.Int).SetString(text, 10)
		if !ok {
			err = errors.Join(err, fmt.Errorf("%q is not a number", text))
			return new(big.Int)
		}
		return value
	}
	small := func(text string) uint64 {
		value := number(text)
		if !value.IsUint64() {
			err = errors.Join(err, fmt.Errorf("%q is not a uint64", text))
		}
		return value.Uint64()
	}
	data := func(text string) []byte {
		value, dataErr := hex.DecodeString(text)
		err = errors.Join(err, dataErr)
		return value
	}
	word := func(text string) (value [32]byte) {
		if copy(value[:], data(text)) != len(value) {
			err = errors.Join(err, fmt.Errorf("%q is not 32 bytes", text))
		}
		return value
	}
	address := func(text string) (value [20]byte) {
		if copy(value[:], data(text)) != len(value) {
			err = errors.Join(err, fmt.Errorf("%q is not 20 bytes", text))
		}
		return value
	}
	words := func(text string) (values [][32]byte) {
		for _, item := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' }) {
			values = append(values, word(item))
		}
		return values
	}
	nodes := func(text string) (values []merkle.LedgerNode) {
		for _, item := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' }) {
			hash, sum, _ := strings.Cut(item, ":")
			values = append(values, merkle.LedgerNode{Hash: word(hash), Sum: number(sum)})
		}
		return values
	}
	give := func(value []byte, giveErr error) []string {
		err = errors.Join(err, giveErr)
		return []string{hex.EncodeToString(value)}
	}
	signed := func(hash [32]byte, raw []byte, txHash [32]byte, signErr error) []string {
		err = errors.Join(err, signErr)
		return []string{hex.EncodeToString(hash[:]), hex.EncodeToString(raw), hex.EncodeToString(txHash[:])}
	}

	in := vector.In
	switch vector.Kind {
	case "address":
		key, keyErr := evm.PrivateKeyFromBytes(data(in[0]))
		if keyErr != nil {
			return nil, keyErr
		}
		out = []string{evm.AddressHex(evm.AddressOf(key))}
	case "legacy":
		key, keyErr := evm.PrivateKeyFromBytes(data(in[0]))
		if keyErr != nil {
			return nil, keyErr
		}
		chainId := number(in[1])
		tx := &evm.LegacyTx{Nonce: small(in[2]), GasPrice: number(in[3]), Gas: small(in[4]), To: address(in[5]), Value: number(in[6]), Data: data(in[7])}
		raw, txHash, signErr := tx.Signed(chainId, key)
		out = signed(tx.SigningHash(chainId), raw, txHash, signErr)
	case "dynamic":
		key, keyErr := evm.PrivateKeyFromBytes(data(in[0]))
		if keyErr != nil {
			return nil, keyErr
		}
		chainId := number(in[1])
		tx := &evm.DynamicFeeTx{Nonce: small(in[2]), MaxPriorityFeePerGas: number(in[3]), MaxFeePerGas: number(in[4]), Gas: small(in[5]), To: address(in[6]), Value: number(in[7]), Data: data(in[8])}
		raw, txHash, signErr := tx.Signed(chainId, key)
		out = signed(tx.SigningHash(chainId), raw, txHash, signErr)
	case "recover":
		signer, recoverErr := evm.Recover(word(in[0]), &evm.Signature{R: number(in[1]), S: number(in[2]), RecId: byte(small(in[3]))})
		if recoverErr != nil {
			return []string{"refused"}, err
		}
		out = []string{hex.EncodeToString(signer[:])}
	case "claim":
		out = give(evm.PackClaim(number(in[0]), number(in[1]), word(in[2]), number(in[3]), words(in[4])))
	case "entitlement":
		out = give(evm.PackEntitlement(number(in[0]), number(in[1])))
	case "rootCommitments":
		out = give(evm.PackRootCommitments(number(in[0]), number(in[1])))
	case "leafClaimed":
		out = give(evm.PackLeafClaimed(number(in[0]), word(in[1])))
	case "currentEpoch":
		out = give(evm.PackCurrentEpoch(), nil)
	case "epochStartBlock":
		out = give(evm.PackEpochStartBlock(number(in[0])))
	case "policyAt":
		out = give(evm.PackPolicyAt(number(in[0])))
	case "claimKey":
		key, keyErr := evm.ClaimKey(number(in[0]), word(in[1]))
		out = give(key[:], keyErr)
	case "payoutLeaf":
		leaf, leafErr := evm.PayoutLeaf(word(in[0]), number(in[1]))
		out = give(leaf[:], leafErr)
	case "ledgerClaim":
		out = give(evm.PackLedgerClaim(small(in[0]), small(in[1]), small(in[2]), word(in[3]), number(in[4]), nodes(in[5])))
	case "ledgerRoots":
		out = give(evm.PackLedgerRoots(small(in[0]), small(in[1])), nil)
	case "ledgerClaimed":
		out = give(evm.PackLedgerClaimed(small(in[0]), small(in[1])), nil)
	case "escrowHotkey":
		out = give(evm.PackEscrowHotkey(), nil)
	case "vault2Pools":
		out = give(evm.PackVault2Pools(small(in[0])), nil)
	case "transferStake":
		out = give(evm.PackTransferStake(word(in[0]), word(in[1]), small(in[2]), small(in[3])), nil)
	case "claimMany":
		claims := []*evm.LedgerClaim{}
		for _, item := range in[2:] {
			fields := strings.Split(item, "/")
			claims = append(claims, &evm.LedgerClaim{NoId: small(fields[0]), RootIndex: small(fields[1]), Index: small(fields[2]), Coldkey: word(fields[3]), Cumulative: number(fields[4]), Proof: nodes(fields[5])})
		}
		out = give(evm.PackClaimMany(address(in[0]), claims, small(in[1])))
	default:
		return nil, fmt.Errorf("unknown kind %q", vector.Kind)
	}
	return out, err
}

// The functions the sdk encodes calls of. Vault 1 and vault 2 each have a
// claim, so each has its own ABI.
const (
	sdkEvmVault1Abi = `[
 {"type":"function","name":"claim","inputs":[{"name":"epoch","type":"uint256"},{"name":"noId","type":"uint256"},{"name":"coldkey","type":"bytes32"},{"name":"shareBps","type":"uint256"},{"name":"proof","type":"bytes32[]"}]},
 {"type":"function","name":"entitlement","inputs":[{"name":"epoch","type":"uint256"},{"name":"noId","type":"uint256"}]},
 {"type":"function","name":"rootCommitments","inputs":[{"name":"epoch","type":"uint256"},{"name":"noId","type":"uint256"}]},
 {"type":"function","name":"leafClaimed","inputs":[{"name":"epoch","type":"uint256"},{"name":"key","type":"bytes32"}]},
 {"type":"function","name":"currentEpoch","inputs":[]},
 {"type":"function","name":"epochStartBlock","inputs":[{"name":"epoch","type":"uint256"}]},
 {"type":"function","name":"policyAt","inputs":[{"name":"epoch","type":"uint256"}]}
]`
	sdkEvmVault2Abi = `[
 {"type":"function","name":"claim","inputs":[{"name":"noId","type":"uint256"},{"name":"rootIndex","type":"uint256"},
  {"name":"account","type":"tuple","components":[{"name":"index","type":"uint256"},{"name":"coldkey","type":"bytes32"},{"name":"cumulative","type":"uint256"}]},
  {"name":"proof","type":"tuple[]","components":[{"name":"hash","type":"bytes32"},{"name":"sum","type":"uint256"}]}]},
 {"type":"function","name":"roots","inputs":[{"name":"noId","type":"uint256"},{"name":"rootIndex","type":"uint256"}]},
 {"type":"function","name":"claimed","inputs":[{"name":"noId","type":"uint256"},{"name":"index","type":"uint256"}]},
 {"type":"function","name":"escrowHotkey","inputs":[]},
 {"type":"function","name":"pools","inputs":[{"name":"noId","type":"uint256"}]},
 {"type":"function","name":"transferStake","inputs":[{"name":"destination","type":"bytes32"},{"name":"hotkey","type":"bytes32"},{"name":"originNetuid","type":"uint256"},{"name":"destinationNetuid","type":"uint256"},{"name":"amount","type":"uint256"}]},
 {"type":"function","name":"claimMany","inputs":[{"name":"vault","type":"address"},
  {"name":"claims","type":"tuple[]","components":[{"name":"noId","type":"uint256"},{"name":"rootIndex","type":"uint256"},
   {"name":"account","type":"tuple","components":[{"name":"index","type":"uint256"},{"name":"coldkey","type":"bytes32"},{"name":"cumulative","type":"uint256"}]},
   {"name":"proof","type":"tuple[]","components":[{"name":"hash","type":"bytes32"},{"name":"sum","type":"uint256"}]}]},
  {"name":"gasPerClaim","type":"uint256"}]}
]`
)

type sdkEvmAccount struct {
	Index      *big.Int
	Coldkey    [32]byte
	Cumulative *big.Int
}

type sdkEvmNode struct {
	Hash [32]byte
	Sum  *big.Int
}

type sdkEvmClaim struct {
	NoId      *big.Int
	RootIndex *big.Int
	Account   sdkEvmAccount
	Proof     []sdkEvmNode
}

// Draws the cases: random values, mixed with the edges of each type.
type sdkEvmCases struct {
	source *rand.ChaCha8
	// the calldata drawn so far
	dataCount int
}

func (self *sdkEvmCases) below(n int) int {
	return int(self.source.Uint64() % uint64(n))
}

func (self *sdkEvmCases) bytes(count int) []byte {
	data := make([]byte, count)
	self.source.Read(data)
	return data
}

// A uint256 of a random width: 0, 1, a full word and 2^256-1 among them.
func (self *sdkEvmCases) uint256() *big.Int {
	switch self.below(8) {
	case 0:
		return new(big.Int)
	case 1:
		return big.NewInt(1)
	case 2:
		return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	}
	return new(big.Int).Rsh(new(big.Int).SetBytes(self.bytes(32)), uint(self.below(256)))
}

func (self *sdkEvmCases) uint64() uint64 {
	switch self.below(8) {
	case 0:
		return 0
	case 1:
		return ^uint64(0)
	}
	return self.source.Uint64() >> self.below(64)
}

// A key in [1, n-1], its ends among them.
func (self *sdkEvmCases) key() []byte {
	n := crypto.S256().Params().N
	switch self.below(16) {
	case 0:
		return common.LeftPadBytes([]byte{1}, 32)
	case 1:
		return new(big.Int).Sub(n, big.NewInt(1)).Bytes()
	}
	value := new(big.Int).Mod(new(big.Int).SetBytes(self.bytes(32)), new(big.Int).Sub(n, big.NewInt(1)))
	return common.LeftPadBytes(value.Add(value, big.NewInt(1)).Bytes(), 32)
}

// Calldata: first each edge of its RLP, a single byte on either side of 0x80
// and the lengths where the prefix grows, then random bytes.
func (self *sdkEvmCases) data() []byte {
	edges := [][]byte{nil, {0}, {1}, {0x7f}, {0x80}, {0xff}, self.bytes(2), self.bytes(55), self.bytes(56), self.bytes(255), self.bytes(256), self.bytes(257)}
	self.dataCount += 1
	if self.dataCount <= len(edges) {
		return edges[self.dataCount-1]
	}
	return self.bytes(self.below(200))
}

func (self *sdkEvmCases) nodes() (nodes []sdkEvmNode, text string) {
	items := []string{}
	nodes = []sdkEvmNode{}
	for range self.below(6) {
		node := sdkEvmNode{Hash: [32]byte(self.bytes(32)), Sum: self.uint256()}
		nodes = append(nodes, node)
		items = append(items, hex.EncodeToString(node.Hash[:])+":"+node.Sum.String())
	}
	return nodes, strings.Join(items, ",")
}

// One case of every kind, with go-ethereum's answers.
func (self *sdkEvmCases) draw(t *testing.T) (vectors []gethVector) {
	t.Helper()
	vault1, err := abi.JSON(strings.NewReader(sdkEvmVault1Abi))
	if err != nil {
		t.Fatal(err)
	}
	vault2, err := abi.JSON(strings.NewReader(sdkEvmVault2Abi))
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind string, out []string, in ...string) {
		vectors = append(vectors, gethVector{Kind: kind, In: append([]string{}, in...), Out: out})
	}
	call := func(kind string, contract abi.ABI, function string, arguments []any, in ...string) {
		t.Helper()
		packed, err := contract.Pack(function, arguments...)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		add(kind, []string{hex.EncodeToString(packed)}, in...)
	}
	u64 := func(value uint64) *big.Int { return new(big.Int).SetUint64(value) }

	secret := self.key()
	key, err := crypto.ToECDSA(secret)
	if err != nil {
		t.Fatal(err)
	}
	secretHex := hex.EncodeToString(secret)
	add("address", []string{crypto.PubkeyToAddress(key.PublicKey).Hex()}, secretHex)

	// chain id 0 is no EIP-155 chain: go-ethereum signs it without replay
	// protection
	chainId := new(big.Int).Add(new(big.Int).Rsh(self.uint256(), 130), big.NewInt(1))
	to, value, data := common.Address(self.bytes(20)), self.uint256(), self.data()
	nonce, gas := self.uint64(), self.uint64()
	sign := func(kind string, signer types.Signer, inner types.TxData, in ...string) {
		t.Helper()
		unsigned := types.NewTx(inner)
		transaction, err := types.SignTx(unsigned, signer, key)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := transaction.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		hash, txHash := signer.Hash(unsigned), transaction.Hash()
		add(kind, []string{hex.EncodeToString(hash[:]), hex.EncodeToString(raw), hex.EncodeToString(txHash[:])}, in...)
	}
	gasPrice := self.uint256()
	sign("legacy", types.NewEIP155Signer(chainId), &types.LegacyTx{Nonce: nonce, GasPrice: gasPrice, Gas: gas, To: &to, Value: value, Data: data},
		secretHex, chainId.String(), fmt.Sprint(nonce), gasPrice.String(), fmt.Sprint(gas), hex.EncodeToString(to[:]), value.String(), hex.EncodeToString(data))
	tip := self.uint256()
	sign("dynamic", types.NewLondonSigner(chainId), &types.DynamicFeeTx{ChainID: chainId, Nonce: nonce, GasTipCap: tip, GasFeeCap: gasPrice, Gas: gas, To: &to, Value: value, Data: data},
		secretHex, chainId.String(), fmt.Sprint(nonce), tip.String(), gasPrice.String(), fmt.Sprint(gas), hex.EncodeToString(to[:]), value.String(), hex.EncodeToString(data))

	// recovery: a signature, and one changed to an edge value
	digest := self.bytes(32)
	signature, err := crypto.Sign(digest, key)
	if err != nil {
		t.Fatal(err)
	}
	n := crypto.S256().Params().N
	for i := range 2 {
		if i == 1 {
			field := signature[32*self.below(2):][:32]
			edges := []*big.Int{new(big.Int), big.NewInt(1), new(big.Int).Sub(n, big.NewInt(1)), n, new(big.Int).Add(n, big.NewInt(1)),
				new(big.Int).Sub(n, new(big.Int).SetBytes(signature[32:64])), new(big.Int).SetBytes(self.bytes(32))}
			edges[self.below(len(edges))].FillBytes(field)
			signature[64] = byte(self.below(4))
		}
		want := "refused"
		if public, err := crypto.SigToPub(digest, signature); err == nil {
			want = hex.EncodeToString(crypto.PubkeyToAddress(*public).Bytes())
		}
		add("recover", []string{want}, hex.EncodeToString(digest), new(big.Int).SetBytes(signature[:32]).String(), new(big.Int).SetBytes(signature[32:64]).String(), fmt.Sprint(signature[64]))
	}

	epoch, noId, share := self.uint256(), self.uint256(), self.uint256()
	coldkey := [32]byte(self.bytes(32))
	coldkeyHex := hex.EncodeToString(coldkey[:])
	proof, proofHex := [][32]byte{}, []string{}
	for range self.below(6) {
		proof = append(proof, [32]byte(self.bytes(32)))
		proofHex = append(proofHex, hex.EncodeToString(proof[len(proof)-1][:]))
	}
	call("claim", vault1, "claim", []any{epoch, noId, coldkey, share, proof}, epoch.String(), noId.String(), coldkeyHex, share.String(), strings.Join(proofHex, ","))
	call("entitlement", vault1, "entitlement", []any{epoch, noId}, epoch.String(), noId.String())
	call("rootCommitments", vault1, "rootCommitments", []any{epoch, noId}, epoch.String(), noId.String())
	call("leafClaimed", vault1, "leafClaimed", []any{epoch, coldkey}, epoch.String(), coldkeyHex)
	call("currentEpoch", vault1, "currentEpoch", nil)
	call("epochStartBlock", vault1, "epochStartBlock", []any{epoch}, epoch.String())
	call("policyAt", vault1, "policyAt", []any{epoch}, epoch.String())
	// the vault's hashes of two ABI words, packed here without the selector
	words := func(arguments ...any) []byte {
		function := "leafClaimed"
		packed, err := vault1.Pack(function, arguments...)
		if err != nil {
			t.Fatal(err)
		}
		return packed[4:]
	}
	add("claimKey", []string{hex.EncodeToString(crypto.Keccak256(words(noId, coldkey)))}, noId.String(), coldkeyHex)
	swapped := words(share, coldkey)
	add("payoutLeaf", []string{hex.EncodeToString(crypto.Keccak256(crypto.Keccak256(append(bytes.Clone(swapped[32:]), swapped[:32]...))))}, coldkeyHex, share.String())

	claims, claimTexts := []sdkEvmClaim{}, []string{}
	for range 1 + self.below(4) {
		claimNoId, rootIndex, index, cumulative, claimColdkey := self.uint64(), self.uint64(), self.uint64(), self.uint256(), [32]byte(self.bytes(32))
		nodes, nodesText := self.nodes()
		account := sdkEvmAccount{Index: u64(index), Coldkey: claimColdkey, Cumulative: cumulative}
		call("ledgerClaim", vault2, "claim", []any{u64(claimNoId), u64(rootIndex), account, nodes},
			fmt.Sprint(claimNoId), fmt.Sprint(rootIndex), fmt.Sprint(index), hex.EncodeToString(claimColdkey[:]), cumulative.String(), nodesText)
		claims = append(claims, sdkEvmClaim{NoId: u64(claimNoId), RootIndex: u64(rootIndex), Account: account, Proof: nodes})
		claimTexts = append(claimTexts, fmt.Sprintf("%d/%d/%d/%x/%s/%s", claimNoId, rootIndex, index, claimColdkey, cumulative, nodesText))
	}
	call("claimMany", vault2, "claimMany", []any{to, claims, u64(gas)}, append([]string{hex.EncodeToString(to[:]), fmt.Sprint(gas)}, claimTexts...)...)
	call("ledgerRoots", vault2, "roots", []any{u64(nonce), u64(gas)}, fmt.Sprint(nonce), fmt.Sprint(gas))
	call("ledgerClaimed", vault2, "claimed", []any{u64(nonce), u64(gas)}, fmt.Sprint(nonce), fmt.Sprint(gas))
	call("escrowHotkey", vault2, "escrowHotkey", nil)
	call("vault2Pools", vault2, "pools", []any{u64(nonce)}, fmt.Sprint(nonce))
	call("transferStake", vault2, "transferStake", []any{coldkey, [32]byte(digest), u64(nonce), u64(nonce), u64(gas)}, coldkeyHex, hex.EncodeToString(digest), fmt.Sprint(nonce), fmt.Sprint(gas))
	return vectors
}

// The sdk gives go-ethereum's answer for every random case.
func TestSdkEvmMatchesGoEthereum(t *testing.T) {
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
	// logged, so that a failure can be repeated
	t.Logf("PARITY_SEED=%x", seed)
	cases := &sdkEvmCases{source: rand.NewChaCha8(seed)}
	refused := 0
	for range 300 {
		for _, vector := range cases.draw(t) {
			got, err := replayGethVector(vector)
			if err != nil || !reflect.DeepEqual(got, vector.Out) {
				t.Fatalf("%s(%s):\n  the sdk gives %s, %v\n  go-ethereum   %s", vector.Kind, strings.Join(vector.In, ", "), got, err, vector.Out)
			}
			if vector.Out[0] == "refused" {
				refused += 1
			}
		}
	}
	if refused == 0 {
		t.Fatal("no signature was refused, so recovery's refusals were not compared")
	}
}

// The vectors the sdk replays are go-ethereum's. SDK_EVM_VECTORS names a file
// to write them to, after a change here.
func TestSdkEvmVectorsAreGoEthereums(t *testing.T) {
	// a fixed seed: the file must come out the same on every run
	cases := &sdkEvmCases{source: rand.NewChaCha8([32]byte([]byte("urnetwork sdk evm vectors, v1   ")))}
	vectors := []gethVector{}
	for range 12 {
		vectors = append(vectors, cases.draw(t)...)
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
	if path := os.Getenv("SDK_EVM_VECTORS"); path != "" {
		if err := os.WriteFile(path, []byte(want), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// go.mod replaces the sdk with this sibling
	path := filepath.Join("..", "..", "..", "sdk", "sn", "evm", "testdata", "geth_vectors.json")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s is not what go-ethereum gives; rewrite it with SDK_EVM_VECTORS", path)
	}
}

// What the vaults return, packed by go-ethereum, decodes to the same values,
// and a revert reason to go-ethereum's text.
func TestSdkEvmDecodersMatchGoEthereum(t *testing.T) {
	seed := [32]byte{}
	for i := range seed {
		seed[i] = byte(rand.Uint32())
	}
	t.Logf("seed %x", seed)
	cases := &sdkEvmCases{source: rand.NewChaCha8(seed)}
	pack := func(kinds string, values ...any) []byte {
		t.Helper()
		arguments := abi.Arguments{}
		for _, kind := range strings.Fields(kinds) {
			argumentType, err := abi.NewType(kind, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			arguments = append(arguments, abi.Argument{Type: argumentType})
		}
		packed, err := arguments.Pack(values...)
		if err != nil {
			t.Fatal(err)
		}
		return packed
	}
	require := func(what string, got any, err error, want any) {
		t.Helper()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v, %v, want %+v", what, got, err, want)
		}
	}
	// big.Int keeps a nil slice for zero in one construction and not another
	number := func(value *big.Int) *big.Int { return new(big.Int).SetBytes(common.LeftPadBytes(value.Bytes(), 32)) }
	for range 300 {
		a, b := [32]byte(cases.bytes(32)), [32]byte(cases.bytes(32))
		x, y, z := cases.uint256(), cases.uint256(), cases.uint256()
		p, q := cases.uint64(), cases.uint64()
		who := common.Address(cases.bytes(20))
		status := uint8(cases.below(256))
		entitlement, err := evm.DecodeEntitlement(pack("bytes32 bytes32 uint256 uint256 uint256 uint64 uint8", a, b, x, y, z, p, status))
		require("entitlement", entitlement, err, &evm.Entitlement{PayoutRoot: a, ArtifactHash: b, Funded: number(x), Total: number(y), Claimed: number(z), ExpiryBlock: p, Status: evm.EpochStatus(status)})
		commitment, err := evm.DecodeRootCommitment(pack("bytes32 bytes32 address uint64", a, b, who, p))
		require("root commitment", commitment, err, &evm.RootCommitment{PayoutRoot: a, ArtifactHash: b, Committer: who, CommitBlock: p})
		root, err := evm.DecodeLedgerRoot(pack("bytes32 uint256 uint64 uint64 bytes32", a, x, p, q, b))
		require("ledger root", root, err, &evm.LedgerRoot{Root: a, Total: number(x), LeafCount: p, Epoch: q, LedgerHash: b})
		pool, err := evm.DecodeVault2Pool(pack("bytes32 uint64 bool", a, p, q%2 == 0))
		require("pool", pool, err, &evm.Vault2Pool{Hotkey: a, FirstEpoch: p, Registered: q%2 == 0})
		flag, err := evm.DecodeBool(pack("bool", q%2 == 0))
		require("bool", flag, err, q%2 == 0)
		value, err := evm.DecodeUint(pack("uint256", x))
		require("uint", value, err, number(x))
		event, ok := evm.DecodeLedgerClaimed(&evm.Log{
			Topics: [][32]byte{crypto.Keccak256Hash([]byte("Claimed(uint256,uint256,uint256,bytes32,uint256,uint256,address)")), [32]byte(pack("uint256", x)), [32]byte(pack("uint256", y)), a},
			Data:   pack("uint256 uint256 uint256 address", z, y, x, who),
		})
		if !ok {
			t.Fatal("a Claimed event does not decode")
		}
		require("claimed event", event, nil, &evm.LedgerClaimed{NoId: number(x), Index: number(y), RootIndex: number(z), Coldkey: a, Cumulative: number(y), Amount: number(x), Caller: who})
		revert := append(crypto.Keccak256([]byte("Error(string)"))[:4], pack("string", string(cases.data()))...)
		reason, err := abi.UnpackRevert(revert)
		require("revert", evm.DecodeRevert(revert), err, reason)
	}
}
