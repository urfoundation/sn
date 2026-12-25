// The hashes and proof checks of the contracts against vetted implementations,
// in the bytecode that is deployed: the reviewed catalog's creation code
// (sim-testnet/contracts_gen.go), run by go-ethereum's EVM.
//
// The corpora are merkle/testdata/ledger_parity_corpus.json and
// merkle_parity_corpus.json, which go-ethereum's keccak256 and ABI encoder
// give. Fresh trees compare the bytecode with package merkle, which the same
// corpora hold. The contracts' digests are compared with go-ethereum's
// keccak256 and crypto/sha256 over bytes packed here.
//
// The forge tests (evm/test/V2LedgerTreeVectors.t.sol, ParityCorpus.t.sol)
// replay the corpora against the Solidity source. This file needs no forge, and
// says nothing about source that the catalog does not hold yet.
package stabi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"math/big"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind/v2"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/core/vm/runtime"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
	"github.com/urfoundation/sn/v2026/merkle"
	"github.com/vedhavyas/go-subkey/v2/sr25519"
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

func parityWord(source *rand.ChaCha8) (word [32]byte) {
	source.Read(word[:])
	return word
}

// A contract of the catalog, deployed in an EVM of its own.
type parityContract struct {
	t       *testing.T
	abi     *abi.ABI
	address common.Address
	config  *runtime.Config
	// what stands at an address beside the contract: the runtime's signature
	// precompiles, and a coordinator
	precompiles vm.PrecompiledContracts
}

// A precompile made of a function.
type parityPrecompile func(input []byte) ([]byte, error)

func (self parityPrecompile) RequiredGas([]byte) uint64 { return 0 }

func (self parityPrecompile) Run(input []byte) ([]byte, error) { return self(input) }

func (self parityPrecompile) Name() string { return "parity" }

const parityChainId = 945

// Deploys the catalog's creation code of `name` with its constructor's words.
func newParityContract(t *testing.T, name string, metaData *bind.MetaData, constructorArgs []byte, precompiles vm.PrecompiledContracts) *parityContract {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../sim-testnet/contracts_gen.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var creation []byte
	ast.Inspect(file, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok && spec.Names[0].Name == name+"CreationBytecode" {
			text, unquoteErr := strconv.Unquote(spec.Values[0].(*ast.BasicLit).Value)
			if unquoteErr != nil {
				t.Fatal(unquoteErr)
			}
			creation = common.FromHex(text)
		}
		return true
	})
	if len(creation) == 0 {
		t.Fatalf("the catalog holds no creation code of %s", name)
	}
	parsed, err := metaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	stateDb, err := state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	if err != nil {
		t.Fatal(err)
	}
	// cancun is the fork foundry.toml compiles for
	chainConfig := *params.MergedTestChainConfig
	chainConfig.ChainID = big.NewInt(parityChainId)
	chainConfig.PragueTime, chainConfig.OsakaTime = nil, nil
	self := &parityContract{t: t, abi: parsed, precompiles: precompiles, config: &runtime.Config{
		ChainConfig: &chainConfig, State: stateDb, GasLimit: 1_000_000_000, BlockNumber: big.NewInt(1),
		Difficulty: new(big.Int), GasPrice: new(big.Int), Value: new(big.Int), BaseFee: new(big.Int), BlobBaseFee: new(big.Int),
		Random: &common.Hash{}, GetHashFn: func(uint64) common.Hash { return common.Hash{} },
	}}
	for address := range precompiles {
		// a high-level call first asks whether there is code
		self.state().SetCode(address, []byte{0}, 0)
	}
	evm := self.newEvm()
	_, address, _, err := evm.Create(common.Address{1}, slices.Concat(creation, constructorArgs), self.config.GasLimit, new(uint256.Int))
	if err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}
	self.address = address
	return self
}

func (self *parityContract) state() *state.StateDB { return self.config.State }

func (self *parityContract) newEvm() *vm.EVM {
	evm := runtime.NewEnv(self.config)
	rules := self.config.ChainConfig.Rules(self.config.BlockNumber, true, self.config.Time)
	self.state().Prepare(rules, common.Address{1}, common.Address{}, nil, vm.ActivePrecompiles(rules), nil)
	if self.precompiles != nil {
		all := vm.ActivePrecompiledContracts(rules)
		for address, precompile := range self.precompiles {
			all[address] = precompile
		}
		evm.SetPrecompiles(all)
	}
	return evm
}

// One call and the logs it left. A revert is returned as its data and
// vm.ErrExecutionReverted; nothing a call writes is kept unless `keep` is set.
func (self *parityContract) call(input []byte, keep bool) (output []byte, logs []*types.Log, err error) {
	self.t.Helper()
	evm := self.newEvm()
	snapshot := self.state().Snapshot()
	logCount := len(self.state().Logs())
	output, _, err = evm.Call(common.Address{1}, self.address, input, self.config.GasLimit, new(uint256.Int))
	if err != nil && err != vm.ErrExecutionReverted {
		self.t.Fatalf("the call did not run: %v", err)
	}
	logs = self.state().Logs()[logCount:]
	if !keep {
		self.state().RevertToSnapshot(snapshot)
	}
	return output, logs, err
}

// The name of the custom error, "Panic(n)", or "" for a revert without data.
func (self *parityContract) revertName(output []byte) string {
	self.t.Helper()
	if len(output) == 0 {
		return ""
	}
	if panicCode, err := abi.UnpackRevert(output); err == nil {
		return panicCode
	}
	for name, abiError := range self.abi.Errors {
		if bytes.Equal(abiError.ID[:4], output) {
			return name
		}
	}
	self.t.Fatalf("unknown revert %x", output)
	return ""
}

// The storage slot of mapping[key], for a mapping at `slot`.
func parityMappingSlot(key uint64, slot common.Hash) common.Hash {
	return crypto.Keccak256Hash(common.BigToHash(new(big.Int).SetUint64(key)).Bytes(), slot.Bytes())
}

func paritySlot(base common.Hash, offset uint64) common.Hash {
	return common.BigToHash(new(big.Int).Add(base.Big(), new(big.Int).SetUint64(offset)))
}

const parityPoolId = 2

// STSettlementVault2 with one pool, whose roots the tests write into storage as
// commitPending and finalizePending leave them.
func newParityVault2(t *testing.T) *parityContract {
	t.Helper()
	return newParityContract(t, "SettlementVault2", &STSettlementVault2MetaData,
		NewSTSettlementVault2().PackConstructor(521, [32]byte{1}, [32]byte{2}, common.Address{3}, big.NewInt(1_000_000_000)), nil)
}

type parityLedgerRoot struct {
	root      [32]byte
	total     *uint256.Int
	leafCount uint64
}

// Writes the finalized roots, then the pending one, and reads each back through
// the vault's own getters, which fixes the storage layout assumed here.
func (self *parityContract) setVault2Roots(finalized parityLedgerRoot, pending *parityLedgerRoot) {
	self.t.Helper()
	const poolsSlot, rootsSlot = 2, 4
	pool := parityMappingSlot(parityPoolId, common.BigToHash(big.NewInt(poolsSlot)))
	// claimedTotal (16 bytes), rootCount (8)
	self.state().SetState(self.address, paritySlot(pool, 1), common.BigToHash(new(big.Int).Lsh(big.NewInt(1), 128)))
	records := []parityLedgerRoot{finalized}
	pendingSeq := big.NewInt(0)
	if pending != nil {
		records = append(records, *pending)
		// commitSeq, lastCommitBlock, pendingSeq, openDemands (8 each)
		pendingSeq.Lsh(big.NewInt(1), 128)
	}
	self.state().SetState(self.address, paritySlot(pool, 3), common.BigToHash(pendingSeq))
	for i, record := range records {
		slot := parityMappingSlot(uint64(i), parityMappingSlot(parityPoolId, common.BigToHash(big.NewInt(rootsSlot))))
		self.state().SetState(self.address, slot, record.root)
		// total (16 bytes), leafCount (8), epoch (8)
		packed := new(big.Int).Or(record.total.ToBig(), new(big.Int).Lsh(new(big.Int).SetUint64(record.leafCount), 128))
		self.state().SetState(self.address, paritySlot(slot, 1), common.BigToHash(packed))
	}
	vault := NewSTSettlementVault2()
	output, _, err := self.call(vault.PackRoots(big.NewInt(parityPoolId), new(big.Int)), false)
	if err != nil {
		self.t.Fatal(err)
	}
	root, err := vault.UnpackRoots(output)
	if err != nil || root.Root != finalized.root || root.Total.Cmp(finalized.total.ToBig()) != 0 || root.LeafCount != finalized.leafCount {
		self.t.Fatalf("the finalized root reads back as %+v, %v", root, err)
	}
	if pending != nil {
		output, _, err = self.call(vault.PackPending(big.NewInt(parityPoolId)), false)
		if err != nil {
			self.t.Fatal(err)
		}
		next, err := vault.UnpackPending(output)
		if err != nil || next.Root != pending.root || next.Total.Cmp(pending.total.ToBig()) != 0 || next.LeafCount != pending.leafCount {
			self.t.Fatalf("the pending root reads back as %+v, %v", next, err)
		}
	}
}

// LedgerTree.verifyLeaf through claim: "valid", or the revert of a refusal. The
// staking precompile is absent here, so a claim past its proof stops at the
// payment, or before it when there is nothing to pay or too much.
func (self *parityContract) claimVerdict(tree parityLedgerRoot, account LedgerTreeAccount, proof []LedgerTreeProofNode) string {
	self.t.Helper()
	self.setVault2Roots(tree, nil)
	output, _, err := self.call(NewSTSettlementVault2().PackClaim(big.NewInt(parityPoolId), new(big.Int), account, proof), false)
	if err == nil {
		self.t.Fatal("a claim was paid without a staking precompile")
	}
	name := self.revertName(output)
	if slices.Contains([]string{"", "NothingToClaim", "AmountTooLarge"}, name) {
		return "valid"
	}
	return name
}

// LedgerTree.walkPath through checkPath: the fault and level of a deletion,
// NoFault, or the revert of a refusal. The account is first made an account of
// the finalized root: a path of zero sums leads to it.
func (self *parityContract) pathVerdict(source *rand.ChaCha8, tree parityLedgerRoot, account LedgerTreeAccount, path []LedgerTreePathNode) (name string, fault uint8, level int) {
	self.t.Helper()
	index, value := account.Index.Uint64(), uint256.MustFromBig(account.Cumulative)
	depth, err := merkle.LedgerTreeDepth(index + 1)
	if err != nil {
		self.t.Fatal(err)
	}
	hash := merkle.LedgerLeafHash(account.Coldkey, value)
	proof := []LedgerTreeProofNode{}
	for k := range depth {
		sibling := LedgerTreeProofNode{Hash: parityWord(source), Sum: new(big.Int)}
		proof = append(proof, sibling)
		if index>>k&1 == 1 {
			hash = merkle.LedgerNodeHash(sibling.Hash, new(uint256.Int), hash, value)
		} else {
			hash = merkle.LedgerNodeHash(hash, value, sibling.Hash, new(uint256.Int))
		}
	}
	self.setVault2Roots(parityLedgerRoot{root: hash, total: value, leafCount: index + 1}, &tree)
	vault := NewSTSettlementVault2()
	output, logs, err := self.call(vault.PackCheckPath(big.NewInt(parityPoolId), new(big.Int), account, proof, path), false)
	if err != nil {
		return self.revertName(output), 0, 0
	}
	if len(logs) != 1 {
		self.t.Fatalf("%d logs from a path check", len(logs))
	}
	deleted, err := vault.UnpackDistributionDeletedEvent(logs[0])
	if err != nil {
		self.t.Fatal(err)
	}
	if returned := new(big.Int).SetBytes(output); returned.Uint64() != uint64(deleted.Fault) {
		self.t.Fatalf("checkPath returned %s and logged %d", returned, deleted.Fault)
	}
	return "fault", deleted.Fault, int(deleted.Level.Int64())
}

type parityLedgerAccount struct {
	Coldkey    string `json:"coldkey"`
	Cumulative string `json:"cumulative"`
	Index      string `json:"index"`
}

type parityLedgerCase struct {
	Account   parityLedgerAccount `json:"account"`
	Error     string              `json:"error"`
	Fault     uint8               `json:"fault"`
	LeafCount uint64              `json:"leafCount"`
	Level     int                 `json:"level"`
	Name      string              `json:"name"`
	Path      []map[string]string `json:"path"`
	Proof     []map[string]string `json:"proof"`
	Root      string              `json:"root"`
	Total     string              `json:"total"`
	Valid     bool                `json:"valid"`
}

type parityLedgerTree struct {
	Accounts  []parityLedgerAccount `json:"accounts"`
	LeafCount uint64                `json:"leafCount"`
	Name      string                `json:"name"`
	Paths     [][]map[string]string `json:"paths"`
	Proofs    [][]map[string]string `json:"proofs"`
	Root      string                `json:"root"`
	Total     string                `json:"total"`
}

func parityNumber(t *testing.T, text string) *big.Int {
	t.Helper()
	number, ok := new(big.Int).SetString(text, 10)
	if !ok {
		t.Fatalf("%q is not a number", text)
	}
	return number
}

func readParityCorpus(t *testing.T, name string, corpus any) {
	t.Helper()
	data, err := os.ReadFile("../merkle/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, corpus); err != nil {
		t.Fatal(err)
	}
}

// The corpus's cases, and each account of its trees as one that holds.
func parityLedgerCases(t *testing.T) (proofCases []parityLedgerCase, pathCases []parityLedgerCase) {
	t.Helper()
	corpus := struct {
		FaultCases []parityLedgerCase `json:"faultCases"`
		ProofCases []parityLedgerCase `json:"proofCases"`
		Trees      []parityLedgerTree `json:"trees"`
	}{}
	readParityCorpus(t, "ledger_parity_corpus.json", &corpus)
	for _, tree := range corpus.Trees {
		for i, account := range tree.Accounts {
			treeCase := parityLedgerCase{Account: account, LeafCount: tree.LeafCount, Name: tree.Name, Root: tree.Root, Total: tree.Total, Valid: true}
			treeCase.Proof, treeCase.Path = tree.Proofs[i], tree.Paths[i]
			corpus.ProofCases = append(corpus.ProofCases, treeCase)
			corpus.FaultCases = append(corpus.FaultCases, treeCase)
		}
	}
	return corpus.ProofCases, corpus.FaultCases
}

// The vault packs a root's total into 128 bits. A wider one, which the library
// takes and the forge tests cover, cannot be a vault's root.
func (self parityLedgerCase) vaultRoot(t *testing.T) (tree parityLedgerRoot, fits bool) {
	t.Helper()
	total := parityNumber(t, self.Total)
	if 128 < total.BitLen() {
		return parityLedgerRoot{}, false
	}
	return parityLedgerRoot{root: common.HexToHash(self.Root), total: uint256.MustFromBig(total), leafCount: self.LeafCount}, true
}

func (self parityLedgerCase) account(t *testing.T) LedgerTreeAccount {
	t.Helper()
	return LedgerTreeAccount{
		Index: parityNumber(t, self.Account.Index), Coldkey: common.HexToHash(self.Account.Coldkey), Cumulative: parityNumber(t, self.Account.Cumulative),
	}
}

func TestVault2BytecodeClaimsMatchCorpus(t *testing.T) {
	proofCases, _ := parityLedgerCases(t)
	contract := newParityVault2(t)
	counts := map[string]int{}
	for _, c := range proofCases {
		tree, fits := c.vaultRoot(t)
		if !fits {
			counts["too wide"] += 1
			continue
		}
		proof := []LedgerTreeProofNode{}
		for _, node := range c.Proof {
			proof = append(proof, LedgerTreeProofNode{Hash: common.HexToHash(node["hash"]), Sum: parityNumber(t, node["sum"])})
		}
		want := "InvalidProof"
		switch {
		case c.Error == "ArithmeticOverflow":
			want = "arithmetic underflow or overflow"
		case c.Error != "":
			want = c.Error
		case c.Valid:
			want = "valid"
		}
		if got := contract.claimVerdict(tree, c.account(t), proof); got != want {
			t.Errorf("%s: the vault answers %q, want %q", c.Name, got, want)
		}
		counts[want] += 1
	}
	t.Logf("cases by verdict: %v", counts)
	if counts["valid"] < 15 || counts["InvalidProof"] < 20 {
		t.Errorf("too few cases: %v", counts)
	}
}

func TestVault2BytecodePathsMatchCorpus(t *testing.T) {
	_, pathCases := parityLedgerCases(t)
	contract := newParityVault2(t)
	source := parityRand(t)
	counts := map[string]int{}
	for _, c := range pathCases {
		tree, fits := c.vaultRoot(t)
		account := c.account(t)
		// the finalized root has to hold the account first
		if !fits || 128 < account.Cumulative.BitLen() || 29 < account.Index.BitLen() {
			counts["too wide"] += 1
			continue
		}
		path := []LedgerTreePathNode{}
		for _, node := range c.Path {
			path = append(path, LedgerTreePathNode{
				LeftHash: common.HexToHash(node["leftHash"]), LeftSum: parityNumber(t, node["leftSum"]),
				RightHash: common.HexToHash(node["rightHash"]), RightSum: parityNumber(t, node["rightSum"]),
			})
		}
		want := c.Error
		if want == "" {
			want = map[bool]string{true: "NoFault", false: "fault"}[c.Fault == 0]
		}
		name, fault, level := contract.pathVerdict(source, tree, account, path)
		if name != want || fault != c.Fault || level != c.Level {
			t.Errorf("%s: the vault answers %s %d at level %d, want %s %d at %d", c.Name, name, fault, level, want, c.Fault, c.Level)
		}
		counts[want] += 1
	}
	t.Logf("cases by verdict: %v", counts)
	if counts["NoFault"] < 15 || counts["fault"] < 10 || counts["MalformedPath"] < 15 {
		t.Errorf("too few cases: %v", counts)
	}
}

// Fresh trees of up to 40 accounts, whole and with one thing changed, against
// package merkle.
func TestVault2BytecodeMatchesGoOnFreshTrees(t *testing.T) {
	source := parityRand(t)
	random := rand.New(source)
	contract := newParityVault2(t)
	counts := map[string]int{}
	for round := range 240 {
		accounts := make([]merkle.LedgerAccount, 1+random.IntN(40))
		for i := range accounts {
			accounts[i].Coldkey = parityWord(source)
			// up to 122 bits each, so that the total fits the vault's 128
			accounts[i].Cumulative.SetBytes(parityBytes(source, 16))
			accounts[i].Cumulative.Rsh(&accounts[i].Cumulative, 6+random.UintN(123))
		}
		built, err := merkle.BuildLedgerSumTree(context.Background(), accounts)
		if err != nil {
			t.Fatal(err)
		}
		index := random.Uint64N(uint64(len(accounts)))
		account := accounts[index]
		leafCount := built.LeafCount()
		proof, err := built.Proof(index)
		if err != nil {
			t.Fatal(err)
		}
		path, err := built.Path(index)
		if err != nil {
			t.Fatal(err)
		}
		if at := random.IntN(len(proof) + 1); at < len(proof) {
			bit := random.UintN(256)
			switch round % 8 {
			case 1:
				proof[at].Hash[bit/8] ^= 1 << (bit % 8)
				path[at].LeftHash[bit/8] ^= 1 << (bit % 8)
			case 2:
				proof[at].Sum.Xor(&proof[at].Sum, new(uint256.Int).Lsh(uint256.NewInt(1), bit))
				path[at].RightSum.Xor(&path[at].RightSum, new(uint256.Int).Lsh(uint256.NewInt(1), bit))
			case 3:
				proof, path = proof[:at], path[:at]
			case 4:
				proof, path = append(proof, proof[at]), append(path, path[at])
			}
		}
		switch round % 8 {
		case 5:
			account.Coldkey[random.IntN(32)] ^= 1 << random.IntN(8)
		case 6:
			account.Cumulative.AddUint64(&account.Cumulative, 1+random.Uint64N(1<<32))
		case 7:
			index = random.Uint64N(64)
		}
		rootHash, total := built.Root()
		tree := parityLedgerRoot{root: rootHash, total: &total, leafCount: leafCount}
		abiAccount := LedgerTreeAccount{Index: new(big.Int).SetUint64(index), Coldkey: account.Coldkey, Cumulative: account.Cumulative.ToBig()}

		abiProof := []LedgerTreeProofNode{}
		for _, node := range proof {
			abiProof = append(abiProof, LedgerTreeProofNode{Hash: node.Hash, Sum: node.Sum.ToBig()})
		}
		valid := merkle.VerifyLedgerProof(rootHash, &total, leafCount, index, account.Coldkey, &account.Cumulative, proof)
		got := contract.claimVerdict(tree, abiAccount, abiProof)
		if (got == "valid") != valid {
			t.Fatalf("round %d: the vault answers %q for account %d of %d, Go %t", round, got, index, leafCount, valid)
		}
		counts[got] += 1

		abiPath := []LedgerTreePathNode{}
		for _, node := range path {
			abiPath = append(abiPath, LedgerTreePathNode{LeftHash: node.LeftHash, LeftSum: node.LeftSum.ToBig(), RightHash: node.RightHash, RightSum: node.RightSum.ToBig()})
		}
		wantFault, wantLevel, walkErr := merkle.WalkLedgerPath(rootHash, &total, leafCount, index, account.Coldkey, &account.Cumulative, path)
		want := map[bool]string{true: "NoFault", false: "fault"}[wantFault == merkle.LedgerFaultNone]
		if walkErr != nil {
			want, wantFault, wantLevel = "MalformedPath", 0, 0
		}
		name, fault, level := contract.pathVerdict(source, tree, abiAccount, abiPath)
		if name != want || fault != uint8(wantFault) || level != wantLevel {
			t.Fatalf("round %d: the vault answers %s %d at level %d, Go %s %d at %d", round, name, fault, level, want, wantFault, wantLevel)
		}
		counts[name] += 1
	}
	t.Logf("verdicts: %v", counts)
	for _, name := range []string{"valid", "InvalidProof", "NoFault", "fault", "MalformedPath"} {
		if counts[name] == 0 {
			t.Errorf("no case gave %s: %v", name, counts)
		}
	}
}

// The v1 vault's payout leaf, and its proof check through claim.
func TestVaultBytecodePayoutsMatchCorpus(t *testing.T) {
	vault := NewSTSettlementVault()
	contract := newParityContract(t, "SettlementVault", &STSettlementVaultMetaData,
		vault.PackConstructor(521, [32]byte{1}, [32]byte{2}, 1, 1, common.Address{3}), nil)

	corpus := struct {
		Trees []struct {
			Name   string `json:"name"`
			Root   string `json:"root"`
			Leaves []struct {
				Coldkey string `json:"coldkey"`
				Value   string `json:"value"`
			} `json:"leaves"`
			Proofs [][]string `json:"proofs"`
		} `json:"trees"`
	}{}
	readParityCorpus(t, "merkle_parity_corpus.json", &corpus)
	leafCount := 0
	for _, tree := range corpus.Trees {
		for i, leaf := range tree.Leaves {
			node, _, err := contract.call(vault.PackPayoutLeaf(common.HexToHash(leaf.Coldkey), parityNumber(t, leaf.Value)), false)
			if err != nil {
				t.Fatal(err)
			}
			// the leaf is right when its proof leads to the corpus's root
			for _, sibling := range tree.Proofs[i] {
				pair := [][]byte{node, common.FromHex(sibling)}
				slices.SortFunc(pair, bytes.Compare)
				node = crypto.Keccak256(pair...)
			}
			if common.BytesToHash(node) != common.HexToHash(tree.Root) {
				t.Fatalf("%s: payoutLeaf(%s, %s) leads to %x, want the root %s", tree.Name, leaf.Coldkey, leaf.Value, node, tree.Root)
			}
			leafCount += 1
		}
	}
	if leafCount < 100 {
		t.Errorf("%d leaves in the corpus", leafCount)
	}

	source := parityRand(t)
	random := rand.New(source)
	const epoch, entitlementsSlot = 7, 4
	slot := parityMappingSlot(parityPoolId, parityMappingSlot(epoch, common.BigToHash(big.NewInt(entitlementsSlot))))
	counts := map[string]int{}
	for round := range 200 {
		coldkeys, shares, leaves := [][32]byte{}, []*big.Int{}, []merkle.Leaf{}
		for range 1 + random.IntN(40) {
			coldkeys = append(coldkeys, parityWord(source))
			shares = append(shares, big.NewInt(1+random.Int64N(10_000)))
			leaves = append(leaves, merkle.PayoutLeaf(coldkeys[len(coldkeys)-1], shares[len(shares)-1]))
		}
		tree, err := merkle.NewTree(leaves)
		if err != nil {
			t.Fatal(err)
		}
		at := random.IntN(len(leaves))
		proof, err := tree.ProofAt(at)
		if err != nil {
			t.Fatal(err)
		}
		coldkey, share := coldkeys[at], shares[at]
		switch round % 5 {
		case 1:
			coldkey[random.IntN(32)] ^= 1 << random.IntN(8)
		case 2:
			share = big.NewInt(share.Int64()%10_000 + 1)
		case 3:
			if 0 < len(proof) {
				proof[random.IntN(len(proof))][random.IntN(32)] ^= 1 << random.IntN(8)
			}
		case 4:
			proof = append(proof, parityWord(source))
		}
		root := tree.Root()
		contract.state().SetState(contract.address, slot, root)
		// funded and total stay zero, so a proven claim ends at its zero amount;
		// expiryBlock (8 bytes), status (1)
		contract.state().SetState(contract.address, paritySlot(slot, 5), common.BigToHash(new(big.Int).Or(
			big.NewInt(1_000_000), new(big.Int).Lsh(big.NewInt(int64(parityEntitlementFinalized)), 64))))
		output, _, err := contract.call(vault.PackClaim(big.NewInt(epoch), big.NewInt(parityPoolId), coldkey, share, proof), false)
		verdict := "valid"
		if err != nil && len(output) != 0 {
			verdict = contract.revertName(output)
		}
		want := "InvalidProof"
		if merkle.Verify(root, merkle.PayoutLeaf(coldkey, share), proof) {
			want = "valid"
		}
		if verdict != want {
			t.Fatalf("round %d: the vault answers %q, want %q", round, verdict, want)
		}
		counts[want] += 1
	}
	if counts["valid"] < 30 || counts["InvalidProof"] < 30 {
		t.Errorf("verdicts: %v", counts)
	}
}

// STSettlementVault.EpochStatus.Finalized.
const parityEntitlementFinalized = 2

// Bytes as Solidity's abi.encodePacked lays them out.
func parityPacked(t *testing.T, values ...any) []byte {
	t.Helper()
	out := []byte{}
	for _, value := range values {
		switch value := value.(type) {
		case string:
			out = append(out, value...)
		case uint8:
			out = append(out, value)
		case uint16:
			out = binary.BigEndian.AppendUint16(out, value)
		case uint64:
			out = binary.BigEndian.AppendUint64(out, value)
		case [16]byte:
			out = append(out, value[:]...)
		case [32]byte:
			out = append(out, value[:]...)
		case common.Address:
			out = append(out, value[:]...)
		default:
			t.Fatalf("no packing of %T", value)
		}
	}
	return out
}

func TestCoordinatorBytecodeDigestsMatchKeccak256(t *testing.T) {
	source := parityRand(t)
	coordinator := NewSTCoordinator()
	contract := newParityContract(t, "Coordinator", &STCoordinatorMetaData, nil, nil)
	for round := range 200 {
		binding := STCoordinatorFleetBinding{
			ChainId: source.Uint64(), Netuid: uint16(source.Uint64()), FleetId: parityWord(source), Hotkey: parityWord(source),
			ClientKey: parityWord(source), Generation: source.Uint64(), ValidFromEpoch: source.Uint64(), ValidToEpoch: source.Uint64(),
			CommitmentHash: parityWord(source),
		}
		source.Read(binding.Coordinator[:])
		source.Read(binding.ClientId[:])
		if round == 0 {
			binding = STCoordinatorFleetBinding{}
		}
		want := crypto.Keccak256(parityPacked(t, "urnetwork/fleet-binding/v1", binding.ChainId, binding.Netuid, binding.Coordinator,
			binding.FleetId, binding.Hotkey, binding.ClientId, binding.ClientKey, binding.Generation, binding.ValidFromEpoch,
			binding.ValidToEpoch, binding.CommitmentHash))
		if got, _, err := contract.call(coordinator.PackFleetBindingDigest(binding), false); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("fleetBindingDigest(%+v) is %x, %v, want %x", binding, got, err, want)
		}

		contract.state().SetState(contract.address, common.Hash{}, common.BigToHash(new(big.Int).SetUint64(uint64(binding.Netuid))))
		netuid, _, err := contract.call(coordinator.PackNetuid(), false)
		if err != nil || new(big.Int).SetBytes(netuid).Uint64() != uint64(binding.Netuid) {
			t.Fatalf("netuid reads back as %x, %v", netuid, err)
		}
		want = crypto.Keccak256(parityPacked(t, "urnetwork/fleet-revoke/v1", uint64(parityChainId), binding.Netuid, contract.address,
			binding.ClientId, binding.Generation, binding.ValidToEpoch))
		if got, _, err := contract.call(coordinator.PackFleetRevokeDigest(binding.ClientId, binding.Generation, binding.ValidToEpoch), false); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("fleetRevokeDigest of %+v is %x, %v, want %x", binding, got, err, want)
		}
	}
}

// The activation and evidence digests the journal returns and logs, each signed
// by a fresh Ed25519 key and a fresh sr25519 key over the digest computed here.
// crypto/ed25519 and go-schnorrkel stand in for the runtime's two precompiles.
func TestValidatorEvidenceBytecodeDigestsMatchSha256(t *testing.T) {
	source := parityRand(t)
	random := rand.New(source)
	const netuid = 521
	const publishBlock, commitBlock = 1 << 40, 1 << 62
	coordinatorAddress, vaultAddress := common.Address{0xc0}, common.Address{0xc1}
	policyHash := parityWord(source)
	genesisHash, deploymentIdHash := parityWord(source), parityWord(source)

	var journal *parityContract
	coordinatorAbi, err := STCoordinatorMetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	startBlock := func(epoch *big.Int) *big.Int { return new(big.Int).Lsh(epoch, 3) }
	verifier := func(verify func(publicKey, message, signature []byte) bool) parityPrecompile {
		return func(input []byte) ([]byte, error) {
			// verify(message, publicKey, r, s)
			ok := len(input) == 132 && verify(input[36:68], input[4:36], input[68:132])
			return common.BigToHash(new(big.Int).SetUint64(map[bool]uint64{true: 1}[ok])).Bytes(), nil
		}
	}
	precompiles := vm.PrecompiledContracts{
		vaultAddress: parityPrecompile(func([]byte) ([]byte, error) { return nil, vm.ErrExecutionReverted }),
		common.HexToAddress("0x402"): verifier(func(publicKey, message, signature []byte) bool {
			return ed25519.Verify(publicKey, message, signature)
		}),
		common.HexToAddress("0x403"): verifier(func(publicKey, message, signature []byte) bool {
			key, keyErr := (sr25519.Scheme{}).FromPublicKey(publicKey)
			return keyErr == nil && key.Verify(message, signature)
		}),
		coordinatorAddress: parityPrecompile(func(input []byte) ([]byte, error) {
			method, methodErr := coordinatorAbi.MethodById(input)
			if methodErr != nil {
				return nil, methodErr
			}
			args, argsErr := method.Inputs.Unpack(input[4:])
			if argsErr != nil {
				return nil, argsErr
			}
			switch method.Name {
			case "settlementVault":
				return method.Outputs.Pack(vaultAddress)
			case "netuid":
				return method.Outputs.Pack(uint16(netuid))
			case "validatorEvidence":
				return method.Outputs.Pack(journal.address)
			case "currentEpoch":
				return method.Outputs.Pack(big.NewInt(publishBlock / 8))
			case "policyAt":
				return method.Outputs.Pack(STCoordinatorPolicySnapshot{PolicyHash: policyHash, EpochDepositCapRao: new(big.Int), CampaignDepositCapRao: new(big.Int)})
			case "operatorAt":
				return method.Outputs.Pack(STCoordinatorOperatorVersion{Active: true})
			case "epochStartBlock":
				return method.Outputs.Pack(startBlock(args[0].(*big.Int)))
			case "epochEndBlock":
				return method.Outputs.Pack(new(big.Int).Add(startBlock(args[0].(*big.Int)), big.NewInt(8)))
			}
			t.Errorf("the journal asked the coordinator for %s", method.Name)
			return nil, vm.ErrExecutionReverted
		}),
	}
	evidence := NewSTValidatorEvidence()
	journal = newParityContract(t, "ValidatorEvidence", &STValidatorEvidenceMetaData,
		evidence.PackConstructor(coordinatorAddress, genesisHash, deploymentIdHash), precompiles)

	nonzero := func() uint64 { return 1 + random.Uint64N(1<<63) }
	epochFrom := func(least uint64) uint64 { return least + 1 + random.Uint64N(1<<57) }
	for round := range 60 {
		vpkKey := ed25519.NewKeyFromSeed(parityBytes(source, 32))
		hotkeyKey, err := (sr25519.Scheme{}).FromSeed(parityBytes(source, 32))
		if err != nil {
			t.Fatal(err)
		}
		sign := func(digest []byte) (vpkSignature []byte, hotkeySignature []byte) {
			hotkeySignature, err := hotkeyKey.Sign(digest)
			if err != nil {
				t.Fatal(err)
			}
			return ed25519.Sign(vpkKey, digest), hotkeySignature
		}
		record := ValidatorEvidenceActivationRecord{
			Domain: ValidatorEvidenceActivationDomain{
				ChainId: parityChainId, GenesisHash: genesisHash, Netuid: netuid, Coordinator: coordinatorAddress, SettlementVault: vaultAddress,
				DeploymentIdHash: deploymentIdHash, PolicyHash: policyHash, Epoch: epochFrom(publishBlock / 8),
			},
			Hotkey: [32]byte(hotkeyKey.Public()), NoId: nonzero(), Vpk: [32]byte(vpkKey.Public().(ed25519.PublicKey)),
			FirstSequence: 1 + nonzero(), PriorRoot: parityWord(source), NativeBlock: nonzero(), NativeHash: parityWord(source),
			EvmBlock: 1 + random.Uint64N(publishBlock-1), EvmHash: parityWord(source),
		}
		if round%3 == 0 {
			record.FirstSequence, record.PriorRoot = 1, [32]byte{}
		}
		domain := record.Domain
		digest := sha256.Sum256(parityPacked(t, "urnetwork/validator-evidence-activation/v1", uint8(0),
			domain.ChainId, domain.GenesisHash, domain.Netuid, domain.Coordinator, domain.SettlementVault, domain.DeploymentIdHash, domain.PolicyHash, domain.Epoch,
			record.Hotkey, record.NoId, record.Vpk, record.FirstSequence, record.PriorRoot,
			record.NativeBlock, record.NativeHash, record.EvmBlock, record.EvmHash))
		vpkSignature, hotkeySignature := sign(digest[:])
		journal.config.BlockNumber = big.NewInt(publishBlock)
		// a changed signature of either key is refused
		changed := slices.Clone([][]byte{vpkSignature, hotkeySignature}[round%2])
		changed[random.IntN(64)] ^= 1 << random.IntN(7)
		signatures := [][]byte{vpkSignature, hotkeySignature}
		signatures[round%2] = changed
		output, _, err := journal.call(evidence.PackPublishActivation(record, signatures[0], signatures[1]), false)
		if err == nil || journal.revertName(output) != "InvalidActivation" {
			t.Fatalf("a changed signature gave %x, %v", output, err)
		}
		output, _, err = journal.call(evidence.PackPublishActivation(record, vpkSignature, hotkeySignature), true)
		if err != nil || !bytes.Equal(output, digest[:]) {
			t.Fatalf("publishActivation(%+v) gave %x, %v, want %x", record, output, err, digest)
		}

		header := ValidatorEvidenceHeader{
			Domain: ValidatorEvidenceDomain{
				ChainId: domain.ChainId, GenesisHash: domain.GenesisHash, Netuid: domain.Netuid, Coordinator: domain.Coordinator, SettlementVault: domain.SettlementVault,
				DeploymentIdHash: domain.DeploymentIdHash, PolicyHash: domain.PolicyHash, ActivationEpoch: domain.Epoch, ActivationHash: digest,
			},
			Hotkey: record.Hotkey, NoId: record.NoId, Epoch: epochFrom(domain.Epoch), Vpk: record.Vpk, BoundaryHash: parityWord(source),
			CensusHash: parityWord(source), PayloadHash: parityWord(source), PayloadBytes: nonzero(),
		}
		subjectHash := [32]byte{}
		if round%2 == 0 {
			// a closed census ends with its epoch
			header.Kind = 1
			header.BoundaryBlock = header.Epoch*8 + 7
		} else {
			header.Kind = 2
			header.Subject = ValidatorEvidenceSubject{ObservationEpoch: epochFrom(header.Epoch), NativeEpoch: random.Uint64()}
			header.BoundaryBlock = header.Subject.ObservationEpoch*8 + random.Uint64N(8)
			subjectHash = sha256.Sum256(parityPacked(t, "urnetwork/validator-evidence-audit-subject/v1", uint8(0), header.Subject.ObservationEpoch, header.Subject.NativeEpoch))
		}
		headerHash := sha256.Sum256(parityPacked(t, "urnetwork/validator-evidence-header/v1", uint8(0),
			domain.ChainId, domain.GenesisHash, domain.Netuid, domain.Coordinator, domain.SettlementVault, domain.DeploymentIdHash, domain.PolicyHash, domain.Epoch, digest,
			header.Hotkey, header.NoId, header.Epoch, header.Kind, subjectHash, header.Vpk, header.BoundaryBlock, header.BoundaryHash,
			header.CensusHash, header.PayloadHash, header.PayloadBytes))
		slot := sha256.Sum256(parityPacked(t, "urnetwork/validator-evidence-slot/v1", uint8(0),
			domain.ChainId, domain.GenesisHash, domain.Netuid, domain.Coordinator, domain.SettlementVault, domain.DeploymentIdHash,
			header.Hotkey, header.NoId, header.Epoch, header.Kind, subjectHash))
		vpkSignature, hotkeySignature = sign(headerHash[:])
		journal.config.BlockNumber = big.NewInt(commitBlock)
		output, logs, err := journal.call(evidence.PackCommitEvidence(header, vpkSignature, hotkeySignature), true)
		if err != nil || !bytes.Equal(output, slot[:]) {
			t.Fatalf("commitEvidence(%+v) gave %x %s, %v, want the slot %x", header, output, journal.revertName(output), err, slot)
		}
		committed, err := evidence.UnpackEvidenceCommittedEvent(logs[0])
		if err != nil || committed.HeaderHash != headerHash || committed.Slot != slot {
			t.Fatalf("commitEvidence logged %+v, %v, want %x", committed, err, headerHash)
		}
	}
}

func parityBytes(source *rand.ChaCha8, length int) []byte {
	out := make([]byte, length)
	source.Read(out)
	return out
}
