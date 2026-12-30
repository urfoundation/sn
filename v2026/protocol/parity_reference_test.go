package protocol

// The reference side of the parity tests. Every encoding is restated here from
// its specification: packed fields go through encoding/binary, and JSON is
// written field by field without encoding/json. Hashes and signatures come from
// a library other than the one the product calls for the same step:
//
//	keccak256   x/crypto for sn (go-ethereum), go-ethereum for the sdk (x/crypto)
//	ed25519     curve25519-voi (crypto/ed25519)
//	sr25519     curve25519-voi (go-schnorrkel)
//	secp256k1   decred (libsecp256k1 through go-ethereum)
//
// All keys are generated here from the test's seed.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	decredecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	voied25519 "github.com/oasisprotocol/curve25519-voi/primitives/ed25519"
	"github.com/oasisprotocol/curve25519-voi/primitives/sr25519"
	"golang.org/x/crypto/sha3"

	"github.com/urnetwork/connect/v2026"
)

// Replays a randomized parity test from the seed it logged.
const paritySeedEnv = "SN_PARITY_SEED"

// A seeded generator, so a failing run reproduces from the seed it logs.
type parityRandom struct {
	source *rand.ChaCha8
}

func parityRandomForTest(t *testing.T) *parityRandom {
	t.Helper()
	seed := strconv.FormatUint(rand.Uint64(), 10)
	if value := os.Getenv(paritySeedEnv); value != "" {
		seed = value
	}
	t.Logf("replay with %s=%s", paritySeedEnv, seed)
	return newParityRandom(t.Name() + "|" + seed)
}

func newParityRandom(label string) *parityRandom {
	return &parityRandom{source: rand.NewChaCha8([32]byte(crypto.Keccak256([]byte(label))))}
}

func (self *parityRandom) intn(n int) int {
	return int(self.source.Uint64() % uint64(n))
}

func (self *parityRandom) bytes(n int) []byte {
	out := make([]byte, 0, n+8)
	for len(out) < n {
		out = binary.BigEndian.AppendUint64(out, self.source.Uint64())
	}
	return out[:n]
}

func (self *parityRandom) hash() [32]byte {
	return [32]byte(self.bytes(32))
}

func (self *parityRandom) id() [16]byte {
	return [16]byte(self.bytes(16))
}

func (self *parityRandom) address() common.Address {
	return common.Address(self.bytes(20))
}

// A positive value below 2^bits: one draw in four is 1 or the largest value,
// and the others have a random width.
func (self *parityRandom) uint(bits int) uint64 {
	largest := ^uint64(0) >> (64 - bits)
	switch self.intn(8) {
	case 0:
		return 1
	case 1:
		return largest
	}
	return max(1, self.source.Uint64()>>(64-bits)>>self.intn(bits))
}

// The fields one after another in network byte order with no padding, as
// Solidity's abi.encodePacked lays out fixed-width values.
func parityPacked(values ...any) []byte {
	var out bytes.Buffer
	for _, value := range values {
		if text, ok := value.(string); ok {
			out.WriteString(text)
			continue
		}
		if err := binary.Write(&out, binary.BigEndian, value); err != nil {
			panic(err)
		}
	}
	return out.Bytes()
}

// JSON text that is already encoded.
type parityRaw string

// Compact JSON of one value, in the forms Go's encoder gives the statement
// field types: byte arrays are number lists, byte slices are base64, addresses
// are lowercase hex and connect ids are uuids.
func parityJson(value any) string {
	switch value := value.(type) {
	case parityRaw:
		return string(value)
	case string:
		for _, c := range []byte(value) {
			if c != 0 && c != '\n' && (c < 0x20 || c > 0x7e) || strings.IndexByte(`"\<>&`, c) >= 0 {
				panic("parity string needs escaping")
			}
		}
		return `"` + strings.NewReplacer("\x00", `\u0000`, "\n", `\n`).Replace(value) + `"`
	case common.Address:
		return fmt.Sprintf(`"0x%x"`, value[:])
	case connect.Id:
		return `"` + parityUuid(value) + `"`
	case []byte:
		if value == nil {
			return "null"
		}
		return `"` + base64.StdEncoding.EncodeToString(value) + `"`
	case bool:
		return strconv.FormatBool(value)
	}
	list := reflect.ValueOf(value)
	if kind := list.Kind(); kind != reflect.Array && kind != reflect.Slice {
		return fmt.Sprintf("%d", value)
	}
	items := make([]string, list.Len())
	for i := range items {
		items[i] = parityJson(list.Index(i).Interface())
	}
	return "[" + strings.Join(items, ",") + "]"
}

// A JSON object from alternating names and values, in order.
func parityObject(fields ...any) parityRaw {
	items := []string{}
	for i := 0; i < len(fields); i += 2 {
		items = append(items, `"`+fields[i].(string)+`":`+parityJson(fields[i+1]))
	}
	return parityRaw("{" + strings.Join(items, ",") + "}")
}

func parityUuid(id [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func parityKeccak(data []byte) [32]byte {
	hash := sha3.NewLegacyKeccak256()
	hash.Write(data)
	return [32]byte(hash.Sum(nil))
}

// One ed25519 key in both libraries.
type parityEd25519Key struct {
	product   ed25519.PrivateKey
	reference voied25519.PrivateKey
	public    [32]byte
}

func (self *parityRandom) ed25519Key(t *testing.T) parityEd25519Key {
	t.Helper()
	seed := self.bytes(32)
	key := parityEd25519Key{product: ed25519.NewKeyFromSeed(seed), reference: voied25519.NewKeyFromSeed(seed)}
	if !bytes.Equal(key.product, key.reference) {
		t.Fatalf("ed25519 seed %x: key %x, curve25519-voi %x", seed, key.product, key.reference)
	}
	key.public = [32]byte(key.product[32:])
	return key
}

// Checks an ed25519 consent in both directions and that a change to any part
// of it is refused. Ed25519 is deterministic, so the signatures are equal.
func checkEd25519Parity(t *testing.T, random *parityRandom, key parityEd25519Key, message []byte, signature []byte, verify func(signature []byte) bool) {
	t.Helper()
	want := voied25519.Sign(key.reference, message)
	if !bytes.Equal(signature, want) {
		t.Fatalf("key %x message %x: signature %x, curve25519-voi %x", key.public, message, signature, want)
	}
	if !verify(want) {
		t.Fatalf("key %x message %x: the curve25519-voi signature %x is refused", key.public, message, want)
	}
	if !voied25519.Verify(key.reference.Public().(voied25519.PublicKey), message, signature) {
		t.Fatalf("key %x message %x: curve25519-voi refuses signature %x", key.public, message, signature)
	}
	for _, changed := range [][]byte{
		parityFlipped(random, signature), signature[:63], append(bytes.Clone(signature), 0), nil, parityRaisedS(signature),
	} {
		if verify(changed) {
			t.Fatalf("key %x message %x: changed signature %x verifies", key.public, message, changed)
		}
	}
}

func parityFlipped(random *parityRandom, data []byte) []byte {
	changed := bytes.Clone(data)
	changed[random.intn(len(changed))] ^= 1 << random.intn(8)
	return changed
}

// The same S plus the group order, which RFC 8032 requires a verifier to refuse.
func parityRaisedS(signature []byte) []byte {
	order := [32]byte{
		0xed, 0xd3, 0xf5, 0x5c, 0x1a, 0x63, 0x12, 0x58, 0xd6, 0x9c, 0xf7, 0xa2, 0xde, 0xf9, 0xde, 0x14,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10,
	}
	raised := bytes.Clone(signature)
	carry := 0
	for i := range order {
		carry += int(raised[32+i]) + int(order[i])
		raised[32+i] = byte(carry)
		carry >>= 8
	}
	return raised
}

func (self *parityRandom) sr25519Key(t *testing.T) *sr25519.KeyPair {
	t.Helper()
	return parityKeyFromSeed(t, self.hash())
}

// The account subkey, btcli and wallets derive from a 32-byte seed.
func parityKeyFromSeed(t *testing.T, seed [32]byte) *sr25519.KeyPair {
	t.Helper()
	mini, err := sr25519.NewMiniSecretKeyFromBytes(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	return mini.ExpandEd25519().KeyPair()
}

func paritySr25519Public(t *testing.T, key *sr25519.KeyPair) [32]byte {
	t.Helper()
	public, err := key.PublicKey().MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return [32]byte(public)
}

// A curve25519-voi signature in the context every Substrate wallet uses. Its
// nonce is random, so it never repeats one of ours.
func paritySr25519Sign(t *testing.T, key *sr25519.KeyPair, message []byte) [64]byte {
	t.Helper()
	signature, err := key.Sign(nil, sr25519.NewSigningContext([]byte("substrate")).NewTranscriptBytes(message))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := signature.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return [64]byte(encoded)
}

func paritySr25519Verify(t *testing.T, public [32]byte, message []byte, signature [64]byte) bool {
	t.Helper()
	key, err := sr25519.NewPublicKeyFromBytes(public[:])
	if err != nil {
		return false
	}
	decoded, err := sr25519.NewSignatureFromBytes(signature[:])
	if err != nil {
		return false
	}
	return key.Verify(sr25519.NewSigningContext([]byte("substrate")).NewTranscriptBytes(message), decoded)
}

// One secp256k1 key in both libraries.
type paritySecp256k1Key struct {
	product   *ecdsa.PrivateKey
	reference *secp256k1.PrivateKey
	address   common.Address
}

func (self *parityRandom) secp256k1Key(t *testing.T) paritySecp256k1Key {
	t.Helper()
	scalar := self.bytes(32)
	// Below the group order, which is just under 2^256.
	scalar[0] &= 0x7f
	product, err := crypto.ToECDSA(scalar)
	if err != nil {
		t.Fatal(err)
	}
	reference := secp256k1.PrivKeyFromBytes(scalar)
	hash := parityKeccak(reference.PubKey().SerializeUncompressed()[1:])
	return paritySecp256k1Key{product: product, reference: reference, address: common.Address(hash[12:])}
}

// The decred signature as r ‖ s ‖ recovery id. Both libraries derive the nonce
// by RFC 6979, so the signatures are equal.
func (self paritySecp256k1Key) sign(digest [32]byte) [65]byte {
	compact := decredecdsa.SignCompact(self.reference, digest[:], false)
	var signature [65]byte
	copy(signature[:64], compact[1:])
	signature[64] = compact[0] - 27
	return signature
}

// The other signature of the same digest: the negated s with the other
// recovery id. Plain ECDSA accepts it, a canonical verifier must not.
func parityHighS(signature [65]byte) [65]byte {
	var s secp256k1.ModNScalar
	s.SetByteSlice(signature[32:64])
	negated := s.Negate().Bytes()
	copy(signature[32:64], negated[:])
	signature[64] ^= 1
	return signature
}

// Changed signatures and recovery ids that a canonical verifier refuses.
func parityChangedSecp256k1(random *parityRandom, signature [65]byte) [][65]byte {
	changed := [][65]byte{parityHighS(signature), {}}
	flipped := signature
	flipped[random.intn(64)] ^= 1 << random.intn(8)
	otherRecovery, legacyRecovery, zeroR, zeroS := signature, signature, signature, signature
	otherRecovery[64] ^= 1
	legacyRecovery[64] += 27
	clear(zeroR[:32])
	clear(zeroS[32:64])
	return append(changed, flipped, otherRecovery, legacyRecovery, zeroR, zeroS)
}

func (self *parityRandom) historyDomain() ClientKeyHistoryDomain {
	return ClientKeyHistoryDomain{
		ChainID: self.uint(64), GenesisHash: self.hash(), Netuid: uint16(self.uint(16)), Coordinator: self.address(),
		SettlementVault: self.address(), DeploymentIDHash: self.hash(), PolicyHash: self.hash(), NoID: self.uint(64),
	}
}

func parityDomainPacked(domain ClientKeyHistoryDomain) []byte {
	return parityPacked(domain.ChainID, domain.GenesisHash, domain.Netuid, domain.Coordinator, domain.SettlementVault,
		domain.DeploymentIDHash, domain.PolicyHash, domain.NoID)
}

func parityDomainObject(domain ClientKeyHistoryDomain) parityRaw {
	return parityObject(
		"chain_id", domain.ChainID, "genesis_hash", domain.GenesisHash, "netuid", domain.Netuid, "coordinator", domain.Coordinator,
		"settlement_vault", domain.SettlementVault, "deployment_id_hash", domain.DeploymentIDHash,
		"policy_hash", domain.PolicyHash, "no_id", domain.NoID)
}

func (self *parityRandom) boundary() ClientKeyEffectiveBoundary {
	return ClientKeyEffectiveBoundary{Epoch: self.uint(63) - 1, Block: self.uint(64), Hash: self.hash()}
}

func parityBoundaryObject(boundary ClientKeyEffectiveBoundary) parityRaw {
	return parityObject("epoch", boundary.Epoch, "block", boundary.Block, "hash", boundary.Hash)
}
