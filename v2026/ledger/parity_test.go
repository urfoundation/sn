package ledger

// Parity of the payout ledger's codec with the standard library over layouts
// restated here: encoding/binary for the rows, encoding/json for the header,
// and sha256 over both. The hashes and codecs of this package decide which
// file a committed root stands for.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/holiman/uint256"

	"github.com/urfoundation/sn/v2026/merkle"
	"github.com/urfoundation/sn/v2026/protocol"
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
	return &parityRandom{source: rand.NewChaCha8(sha256.Sum256([]byte(t.Name() + "|" + seed)))}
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

// Any uint64, often zero, the largest, or short.
func (self *parityRandom) uint64() uint64 {
	return [...]uint64{0, ^uint64(0), self.source.Uint64() >> self.intn(64), self.source.Uint64()}[self.intn(4)]
}

func (self *parityRandom) refs() []Ref {
	refs := make([]Ref, self.intn(4))
	for i := range refs {
		refs[i] = Ref(self.bytes(32))
	}
	return refs
}

// The row layouts, as fixed-width big-endian structs.
type parityProviderRow struct {
	ClientId     [16]byte
	Coldkey      [32]byte
	UsageBytes   uint64
	HeadExcluded bool
}

type parityAccountRow struct {
	Coldkey        [32]byte
	CumulativeHigh uint64
	CumulativeLow  uint64
}

type parityCensusRow struct {
	ExtenderId [16]byte
	ClientId   [16]byte
	Coldkey    [32]byte
	Unit       [32]byte
	Family     uint8
	Flags      uint8
}

type parityRelayRow struct {
	ClientId   [16]byte
	RelayBytes uint64
}

func parityBinary(t *testing.T, value any) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := binary.Write(&out, binary.BigEndian, value); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestParityLedgerRows(t *testing.T) {
	random := parityRandomForTest(t)
	for _, n := range []int{0, 1, 2, 3, 1 + random.intn(500)} {
		providers, referenceProviders := make([]protocol.LedgerUsageRow, n), make([]parityProviderRow, n)
		accounts, referenceAccounts := make([]merkle.LedgerAccount, n), make([]parityAccountRow, n)
		census, referenceCensus := make([]CensusRow, n), make([]parityCensusRow, n)
		relays, referenceRelays := make([]RelayRow, n), make([]parityRelayRow, n)
		for i := range n {
			provider := parityProviderRow{ClientId: [16]byte(random.bytes(16)), Coldkey: [32]byte(random.bytes(32)), UsageBytes: random.uint64(), HeadExcluded: random.intn(2) == 0}
			referenceProviders[i] = provider
			providers[i] = protocol.LedgerUsageRow{ClientID: provider.ClientId, Coldkey: provider.Coldkey, UsageBytes: provider.UsageBytes, HeadExcluded: provider.HeadExcluded}
			account := parityAccountRow{Coldkey: [32]byte(random.bytes(32)), CumulativeHigh: random.uint64(), CumulativeLow: random.uint64()}
			referenceAccounts[i] = account
			// The four words of the value, least significant first.
			accounts[i] = merkle.LedgerAccount{Coldkey: account.Coldkey, Cumulative: uint256.Int{account.CumulativeLow, account.CumulativeHigh}}
			extender := parityCensusRow{ExtenderId: [16]byte(random.bytes(16)), ClientId: [16]byte(random.bytes(16)), Coldkey: [32]byte(random.bytes(32)), Unit: [32]byte(random.bytes(32)), Family: byte(random.intn(256)), Flags: byte(random.intn(256))}
			referenceCensus[i] = extender
			census[i] = CensusRow{ExtenderID: extender.ExtenderId, ClientID: extender.ClientId, Coldkey: extender.Coldkey, Unit: extender.Unit, Family: extender.Family, Flags: CensusFlags(extender.Flags)}
			relay := parityRelayRow{ClientId: [16]byte(random.bytes(16)), RelayBytes: random.uint64()}
			referenceRelays[i] = relay
			relays[i] = RelayRow{ClientID: relay.ClientId, RelayBytes: relay.RelayBytes}
		}
		accountChunks, err := EncodeAccountChunks(accounts)
		if err != nil {
			t.Fatal(err)
		}
		checkChunkParity(t, "provider", EncodeProviderChunks(providers), parityBinary(t, referenceProviders), providers, DecodeProviderChunks)
		checkChunkParity(t, "account", accountChunks, parityBinary(t, referenceAccounts), accounts, DecodeAccountChunks)
		checkChunkParity(t, "census", EncodeCensusChunks(census), parityBinary(t, referenceCensus), census, DecodeCensusChunks)
		checkChunkParity(t, "relay", EncodeRelayChunks(relays), parityBinary(t, referenceRelays), relays, DecodeRelayChunks)
	}
	tooLarge := []merkle.LedgerAccount{{Cumulative: uint256.Int{0, 0, 1}}}
	if _, err := EncodeAccountChunks(tooLarge); !errors.Is(err, merkle.ErrLedgerValueRange) {
		t.Fatalf("an account of 2^128: %v", err)
	}
}

// The single chunk of a short list is the reference bytes, decodes to the same
// rows, and no chunk cut short or extended by a byte decodes.
func checkChunkParity[T any](t *testing.T, name string, chunks [][]byte, want []byte, rows []T, decode func(chunks [][]byte) ([]T, error)) {
	t.Helper()
	if got := bytes.Join(chunks, nil); !bytes.Equal(got, want) || len(chunks) != min(1, len(rows)) {
		t.Fatalf("%d %s rows in %d chunks: %x, reference %x", len(rows), name, len(chunks), got, want)
	}
	decoded, err := decode(chunks)
	if err != nil || len(decoded) != len(rows) || len(rows) > 0 && !reflect.DeepEqual(decoded, rows) {
		t.Fatalf("%s rows decode to %+v, %v; want %+v", name, decoded, err, rows)
	}
	if len(rows) == 0 {
		return
	}
	for _, changed := range [][]byte{want[:len(want)-1], append(bytes.Clone(want), 0)} {
		if _, err := decode([][]byte{changed}); !errors.Is(err, ErrChunkLength) {
			t.Fatalf("%s chunk of %d bytes: %v", name, len(changed), err)
		}
	}
}

// A list one row past a chunk splits there.
func TestParityLedgerChunkSplit(t *testing.T) {
	random := parityRandomForTest(t)
	rows, reference := make([]RelayRow, ChunkRows+1), make([]parityRelayRow, ChunkRows+1)
	for i := range rows {
		reference[i] = parityRelayRow{ClientId: [16]byte(random.bytes(16)), RelayBytes: random.source.Uint64()}
		rows[i] = RelayRow{ClientID: reference[i].ClientId, RelayBytes: reference[i].RelayBytes}
	}
	chunks, want := EncodeRelayChunks(rows), parityBinary(t, reference)
	if len(chunks) != 2 || !bytes.Equal(chunks[0], want[:131072*24]) || !bytes.Equal(chunks[1], want[131072*24:]) {
		t.Fatalf("%d rows are %d chunks or other bytes", len(rows), len(chunks))
	}
}

// The header as encoding/json writes it. Recovery and extenders are left out
// when absent, while an empty or null list is written.
type parityHeader struct {
	Schema   string              `json:"schema"`
	NoId     uint64              `json:"no_id"`
	Epoch    uint64              `json:"epoch"`
	Epochs   []parityHeaderEpoch `json:"epochs"`
	Accounts []string            `json:"accounts"`
}

type parityHeaderEpoch struct {
	Epoch     uint64                 `json:"epoch"`
	Providers []string               `json:"providers"`
	Recovery  []parityHeaderRecovery `json:"recovery,omitempty"`
	Extenders *parityHeaderExtenders `json:"extenders,omitempty"`
}

type parityHeaderRecovery struct {
	Epoch     uint64   `json:"epoch"`
	Amount    uint64   `json:"amount"`
	Providers []string `json:"providers"`
}

type parityHeaderExtenders struct {
	Bytes  uint64   `json:"bytes"`
	Census []string `json:"census"`
	Relay  []string `json:"relay"`
	Rows   []string `json:"rows"`
}

func parityRefs(refs []Ref) []string {
	texts := make([]string, len(refs))
	for i, ref := range refs {
		texts[i] = fmt.Sprintf("sha256:%064x", ref[:])
	}
	return texts
}

func TestParityLedgerHeader(t *testing.T) {
	random := parityRandomForTest(t)
	for i := range 400 {
		header := &Header{NoID: random.uint64(), Epoch: random.uint64(), Epochs: []HeaderEpoch{}, Accounts: random.refs()}
		reference := parityHeader{Schema: "urnetwork-payout-ledger-v2", NoId: header.NoID, Epoch: header.Epoch, Epochs: []parityHeaderEpoch{}, Accounts: parityRefs(header.Accounts)}
		for range []int{0, 1, 1 + random.intn(6)}[i%3] {
			epoch := HeaderEpoch{Epoch: random.uint64(), Null: random.intn(4) == 0, Providers: []Ref{}}
			referenceEpoch := parityHeaderEpoch{Epoch: epoch.Epoch}
			if !epoch.Null {
				epoch.Providers = random.refs()
				referenceEpoch.Providers = parityRefs(epoch.Providers)
			}
			for range random.intn(3) {
				recovery := HeaderRecovery{Epoch: random.uint64(), Amount: random.uint64(), Null: random.intn(2) == 0, Providers: []Ref{}}
				referenceRecovery := parityHeaderRecovery{Epoch: recovery.Epoch, Amount: recovery.Amount}
				if !recovery.Null {
					recovery.Providers = random.refs()
					referenceRecovery.Providers = parityRefs(recovery.Providers)
				}
				epoch.Recovery = append(epoch.Recovery, recovery)
				referenceEpoch.Recovery = append(referenceEpoch.Recovery, referenceRecovery)
			}
			if !epoch.Null && random.intn(3) == 0 {
				extenders := &HeaderExtenders{Bytes: random.uint64(), Census: random.refs(), Relay: random.refs(), Rows: random.refs()}
				epoch.Extenders = extenders
				referenceEpoch.Extenders = &parityHeaderExtenders{Bytes: extenders.Bytes, Census: parityRefs(extenders.Census), Relay: parityRefs(extenders.Relay), Rows: parityRefs(extenders.Rows)}
				reference.Schema = "urnetwork-payout-ledger-v3"
			}
			header.Epochs = append(header.Epochs, epoch)
			reference.Epochs = append(reference.Epochs, referenceEpoch)
		}
		want, err := json.Marshal(reference)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := EncodeHeader(header); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("header %s, %v; encoding/json %s", got, err, want)
		}
		if decoded, err := DecodeHeader(want); err != nil || !reflect.DeepEqual(decoded, header) {
			t.Fatalf("header %s decodes to %+v, %v; want %+v", want, decoded, err, header)
		}
		if got, want := RefOf(want).String(), fmt.Sprintf("sha256:%x", sha256.Sum256(want)); got != want {
			t.Fatalf("reference %s, sha256 %s", got, want)
		}
		// A changed byte is refused or names another header: never the same one.
		changed := bytes.Clone(want)
		changed[random.intn(len(changed))] ^= 1 << random.intn(7)
		if decoded, err := DecodeHeader(changed); err == nil && reflect.DeepEqual(decoded, header) {
			t.Fatalf("%s and %s decode to one header", want, changed)
		}
	}
}

func TestParityLedgerRowIds(t *testing.T) {
	random := parityRandomForTest(t)
	for i := range 400 {
		epoch, salt, id := random.uint64(), [32]byte(random.bytes(32)), [16]byte(random.bytes(16))
		if i == 0 {
			epoch, salt, id = 0, [32]byte{}, [16]byte{}
		}
		for _, domain := range []string{"urnetwork/ledger-v4/provider", "urnetwork/ledger-v4/census-client", "urnetwork/ledger-v4/census-extender", "urnetwork/ctf-v4/member"} {
			want := sha256.Sum256(append([]byte(domain), parityBinary(t, struct {
				Epoch uint64
				Salt  [32]byte
				Id    [16]byte
			}{Epoch: epoch, Salt: salt, Id: id})...))
			if got := RowID(domain, epoch, salt, id); got != want {
				t.Fatalf("RowID(%s, %d, %x, %x) = %x, reference %x", domain, epoch, salt, id, got, want)
			}
			if got := ShortRowID(domain, epoch, salt, id); got != [16]byte(want[:16]) {
				t.Fatalf("ShortRowID(%s, %d, %x, %x) = %x, reference %x", domain, epoch, salt, id, got, want[:16])
			}
		}
	}
}
