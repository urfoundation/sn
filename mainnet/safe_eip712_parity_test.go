// Parity of this package's two EIP-712 Safe transaction hashes, the typed data
// it prints for signers, and its owner recovery with go-ethereum's typed data
// (signer/core/apitypes), message hash and signatures.
package main

import (
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"
)

// Draws Safe transactions: random fields with the edges of each width.
type safeParityCases struct {
	source *rand.ChaCha8
}

// The seed is logged, and PARITY_SEED repeats a run.
func newSafeParityCases(t *testing.T) *safeParityCases {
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
	return &safeParityCases{source: rand.NewChaCha8(seed)}
}

func (self *safeParityCases) bytes(count int) []byte {
	data := make([]byte, count)
	self.source.Read(data)
	return data
}

func (self *safeParityCases) uint256() *big.Int {
	switch self.source.Uint64() % 6 {
	case 0:
		return new(big.Int)
	case 1:
		return new(big.Int).Set(math.MaxBig256)
	}
	return new(big.Int).Rsh(new(big.Int).SetBytes(self.bytes(32)), uint(self.source.Uint64()%256))
}

func (self *safeParityCases) transaction() (chainId uint64, safe common.Address, tx safeTransaction) {
	tx = safeTransaction{
		To: common.Address(self.bytes(20)), Value: self.uint256(), Data: self.bytes(int(self.source.Uint64() % 200)), Operation: uint8(self.source.Uint64() % 2),
		SafeTxGas: self.uint256(), BaseGas: self.uint256(), GasPrice: self.uint256(),
		GasToken: common.Address(self.bytes(20)), RefundReceiver: common.Address(self.bytes(20)), Nonce: self.uint256(),
	}
	return self.source.Uint64() >> (self.source.Uint64() % 64), common.Address(self.bytes(20)), tx
}

func (self *safeParityCases) key(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := crypto.ToECDSA(self.bytes(32))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// The Safe's typed data as go-ethereum states it, apart from this package's.
func safeParityTypedData(chainId uint64, safe common.Address, tx safeTransaction) apitypes.TypedData {
	decimal := func(value *big.Int) *math.HexOrDecimal256 { return (*math.HexOrDecimal256)(value) }
	return apitypes.TypedData{
		Types: apitypes.Types{
			"EIP712Domain": {{Name: "chainId", Type: "uint256"}, {Name: "verifyingContract", Type: "address"}},
			"SafeTx": {
				{Name: "to", Type: "address"}, {Name: "value", Type: "uint256"}, {Name: "data", Type: "bytes"}, {Name: "operation", Type: "uint8"},
				{Name: "safeTxGas", Type: "uint256"}, {Name: "baseGas", Type: "uint256"}, {Name: "gasPrice", Type: "uint256"},
				{Name: "gasToken", Type: "address"}, {Name: "refundReceiver", Type: "address"}, {Name: "nonce", Type: "uint256"},
			},
		},
		PrimaryType: "SafeTx",
		Domain:      apitypes.TypedDataDomain{ChainId: decimal(new(big.Int).SetUint64(chainId)), VerifyingContract: safe.Hex()},
		Message: apitypes.TypedDataMessage{
			"to": tx.To.Hex(), "value": decimal(tx.Value), "data": tx.Data, "operation": decimal(big.NewInt(int64(tx.Operation))),
			"safeTxGas": decimal(tx.SafeTxGas), "baseGas": decimal(tx.BaseGas), "gasPrice": decimal(tx.GasPrice),
			"gasToken": tx.GasToken.Hex(), "refundReceiver": tx.RefundReceiver.Hex(), "nonce": decimal(tx.Nonce),
		},
	}
}

// Both hashes here, and the printed typed data, hash as go-ethereum hashes the
// same Safe transaction.
func TestSafeTransactionHashesMatchGoEthereumTypedData(t *testing.T) {
	cases := newSafeParityCases(t)
	profiles := []*safeExecutionProfile{}
	for _, c := range safeExecutionTestProfiles {
		profiles = append(profiles, newSafeExecutionFixture(t, c.version, c.variant).profile)
	}
	for range 400 {
		chainId, safe, tx := cases.transaction()
		typed := safeParityTypedData(chainId, safe, tx)
		wantDomain, err := typed.HashStruct("EIP712Domain", typed.Domain.Map())
		if err != nil {
			t.Fatal(err)
		}
		wantMessage, err := typed.HashStruct(typed.PrimaryType, typed.Message)
		if err != nil {
			t.Fatal(err)
		}
		wantHash, _, err := apitypes.TypedDataAndHash(typed)
		if err != nil {
			t.Fatal(err)
		}
		domain, message, hash := safeTransactionHash(chainId, safe, tx)
		if domain != common.Hash(wantDomain) || message != common.Hash(wantMessage) || hash != common.Hash(wantHash) {
			t.Fatalf("chain %d safe %s %+v: %s %s %s; go-ethereum %s %s %x", chainId, safe, tx, domain, message, hash, wantDomain, wantMessage, wantHash)
		}
		printed, err := json.Marshal(settlement2SafeTypedDataOf(chainId, safe, tx))
		if err != nil {
			t.Fatal(err)
		}
		if got := safeTypedDataHash(t, printed); got != hash {
			t.Fatalf("the printed typed data %s hashes to %s, want %s", printed, got, hash)
		}
		for _, profile := range profiles {
			digest, err := profile.transactionDigest(safeExecutionTransaction{
				ChainId: new(big.Int).SetUint64(chainId), Safe: safe, To: tx.To, Value: tx.Value, Data: tx.Data, Operation: tx.Operation,
				SafeTxGas: tx.SafeTxGas, BaseGas: tx.BaseGas, GasPrice: tx.GasPrice, GasToken: tx.GasToken, RefundReceiver: tx.RefundReceiver, Nonce: tx.Nonce,
			})
			if err != nil || digest.DomainSeparator != domain || digest.StructHash != message || digest.Hash != hash {
				t.Fatalf("the execution profile's digest is %+v, %v, want %s %s %s", digest, err, domain, message, hash)
			}
		}
	}
	// a field that is no uint256 is refused rather than cut
	_, safe, tx := cases.transaction()
	for _, value := range []*big.Int{nil, big.NewInt(-1), new(big.Int).Add(math.MaxBig256, big.NewInt(1))} {
		if _, err := profiles[0].transactionDigest(safeExecutionTransaction{
			ChainId: big.NewInt(1), Safe: safe, To: tx.To, Value: value, Data: tx.Data, SafeTxGas: tx.SafeTxGas, BaseGas: tx.BaseGas, GasPrice: tx.GasPrice, Nonce: tx.Nonce,
		}); err == nil {
			t.Fatalf("the value %v is hashed", value)
		}
	}
}

// Owner recovery agrees with go-ethereum's over signatures, altered
// signatures and edge values, under this package's stricter form: 65 bytes, v
// 27 or 28, and the low s.
func TestSafeSignatureOwnerMatchesGoEthereum(t *testing.T) {
	cases := newSafeParityCases(t)
	n := crypto.S256().Params().N
	halfN := new(big.Int).Rsh(n, 1)
	accepted, refused := 0, 0
	check := func(hash common.Hash, signature []byte) {
		t.Helper()
		want, ok := common.Address{}, false
		if len(signature) == 65 && (signature[64] == 27 || signature[64] == 28) && new(big.Int).SetBytes(signature[32:64]).Cmp(halfN) <= 0 {
			recoverable := append([]byte(nil), signature...)
			recoverable[64] -= 27
			if key, err := crypto.SigToPub(hash[:], recoverable); err == nil {
				want, ok = crypto.PubkeyToAddress(*key), true
			}
		}
		got, err := settlement2SafeSignatureOwner(hash, signature)
		if (err == nil) != ok || got != want {
			t.Fatalf("owner of %s over %s: %s, %v; go-ethereum %s, accepted %t", hexutil.Encode(signature), hash, got, err, want, ok)
		}
		if ok {
			accepted += 1
		} else {
			refused += 1
		}
	}
	for range 500 {
		key := cases.key(t)
		hash := common.Hash(cases.bytes(32))
		signature, err := crypto.Sign(hash[:], key)
		if err != nil {
			t.Fatal(err)
		}
		signature[64] += 27
		check(hash, signature)
		if got, err := settlement2SafeSignatureOwner(hash, signature); err != nil || got != crypto.PubkeyToAddress(key.PublicKey) {
			t.Fatalf("the signer %s recovers to %s, %v", crypto.PubkeyToAddress(key.PublicKey), got, err)
		}
		changed := func(edit func([]byte)) []byte {
			copied := append([]byte(nil), signature...)
			edit(copied)
			return copied
		}
		check(hash, changed(func(b []byte) { b[cases.source.Uint64()%65] ^= byte(1 << (cases.source.Uint64() % 8)) }))
		check(hash, changed(func(b []byte) { b[64] = byte(cases.source.Uint64()) }))
		// the high-s twin, which go-ethereum's recovery takes
		check(hash, changed(func(b []byte) {
			new(big.Int).Sub(n, new(big.Int).SetBytes(b[32:64])).FillBytes(b[32:64])
			b[64] ^= 27 ^ 28
		}))
		edges := []*big.Int{new(big.Int), big.NewInt(1), halfN, new(big.Int).Add(halfN, big.NewInt(1)), new(big.Int).Sub(n, big.NewInt(1)), n, math.MaxBig256}
		for _, start := range []int{0, 32} {
			check(hash, changed(func(b []byte) { edges[cases.source.Uint64()%uint64(len(edges))].FillBytes(b[start:][:32]) }))
		}
		check(hash, signature[:64])
		check(hash, append(changed(func([]byte) {}), 0))
	}
	if accepted < 500 || refused < 500 {
		t.Fatalf("%d accepted and %d refused are too few of one kind", accepted, refused)
	}
}

// The execution evidence recovers a typed data signature and an eth_sign one,
// whose message hash is go-ethereum's, to their signer.
func TestSafeExecutionRecoveryMatchesGoEthereum(t *testing.T) {
	cases := newSafeParityCases(t)
	profile := newSafeExecutionFixture(t, safeExecutionTestProfiles[0].version, safeExecutionTestProfiles[0].variant).profile
	for i := range 200 {
		chainId, safe, tx := cases.transaction()
		transaction := safeExecutionTransaction{
			ChainId: new(big.Int).SetUint64(chainId), Safe: safe, To: tx.To, Value: tx.Value, Data: tx.Data, Operation: tx.Operation,
			SafeTxGas: tx.SafeTxGas, BaseGas: tx.BaseGas, GasPrice: tx.GasPrice, GasToken: tx.GasToken, RefundReceiver: tx.RefundReceiver, Nonce: tx.Nonce,
		}
		hash, _, err := apitypes.TypedDataAndHash(safeParityTypedData(chainId, safe, tx))
		if err != nil {
			t.Fatal(err)
		}
		kind, v := "eip712-ecdsa", byte(27)
		if i%2 == 1 {
			kind, v, hash = "eth-sign-ecdsa", 31, accounts.TextHash(hash)
		}
		key := cases.key(t)
		signature, err := crypto.Sign(hash, key)
		if err != nil {
			t.Fatal(err)
		}
		signature[64] += v
		result, err := profile.inspectSignatures(transaction, signature, 1)
		if err != nil || len(result.Prefix) != 1 || result.Prefix[0].Kind != kind || result.Prefix[0].Signer != crypto.PubkeyToAddress(key.PublicKey) {
			t.Fatalf("%s by %s: %+v, %v", kind, crypto.PubkeyToAddress(key.PublicKey), result, err)
		}
		// under another transaction the signature is some other account's
		transaction.Nonce = new(big.Int).Xor(transaction.Nonce, big.NewInt(1))
		if other, err := profile.inspectSignatures(transaction, signature, 1); err == nil && other.Prefix[0].Signer == crypto.PubkeyToAddress(key.PublicKey) {
			t.Fatal("a signature recovers to its signer over another nonce")
		}
	}
}
