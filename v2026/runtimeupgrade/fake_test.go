package runtimeupgrade

// Test doubles: a fake chain that serves the read-only RPC methods the watch
// uses from recorded Finney state (testdata/finney-9700232.json, captured
// read-only at finalized block 9700232) and the reviewed runtime metadata
// fixtures in crv4/testdata, plus encoders for synthetic calls.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
)

type finneyFixture struct {
	Head struct {
		Hash        string `json:"hash"`
		Number      uint64 `json:"number"`
		SpecVersion uint64 `json:"spec_version"`
		SpecName    string `json:"spec_name"`
	} `json:"head"`
	Storage map[string]*string `json:"storage"`
	Blocks  map[string]struct {
		Hash        string `json:"hash"`
		SpecVersion uint64 `json:"spec_version"`
		Index       int    `json:"index"`
		Extrinsic   string `json:"extrinsic"`
	} `json:"blocks"`
}

func loadFinneyFixture(t *testing.T) finneyFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/finney-9700232.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture finneyFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// The reviewed metadata fixtures, checked against their review pins.
var metadataFixtures = map[uint64]struct {
	path   string
	size   int
	sha256 string
}{
	499: {"../crv4/testdata/runtime499-metadata.scale.gz.base64", 413082, "53a8711bef00dc0def175e936b1d75b6f6c17d33dfa15b454d24a0ac75598b22"},
	502: {"../crv4/testdata/runtime502-metadata.scale.gz.base64", 433277, "df0562612bef33d6f1351366781be4868cd01b9182cac785d218f0aefa16263a"},
}

var metadataWires = map[uint64]string{}

func metadataWire(t *testing.T, spec uint64) string {
	t.Helper()
	if wire, ok := metadataWires[spec]; ok {
		return wire
	}
	fixture, ok := metadataFixtures[spec]
	if !ok {
		t.Fatalf("no metadata fixture for spec %d", spec)
	}
	encoded, err := os.ReadFile(fixture.path)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(io.LimitReader(reader, int64(fixture.size)+1))
	if err != nil || len(raw) != fixture.size {
		t.Fatalf("metadata %d size %d: %v", spec, len(raw), err)
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != fixture.sha256 {
		t.Fatalf("metadata %d differs from its review pin", spec)
	}
	wire := "0x" + hex.EncodeToString(raw)
	metadataWires[spec] = wire
	return wire
}

func testRegistry(t *testing.T, spec uint64) *registry {
	t.Helper()
	var metadata types.Metadata
	if err := codec.DecodeFromHex(metadataWire(t, spec), &metadata); err != nil {
		t.Fatal(err)
	}
	decoded, err := newRegistry(&metadata)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

type fakeBlock struct {
	hash       string
	spec       uint64
	extrinsics []string
	pruned     bool
}

// Nodes of release v604 and later refuse a state_queryStorageAt with more keys.
const maxStorageKeys = 1000

type fakeChain struct {
	t         *testing.T
	head      string
	number    uint64
	spec      uint64
	specName  string
	storage   map[string]string
	blocks    map[uint64]*fakeBlock
	failing   error
	requested []string
}

func newFakeChain(t *testing.T, fixture finneyFixture) *fakeChain {
	chain := &fakeChain{t: t, head: fixture.Head.Hash, number: fixture.Head.Number, spec: fixture.Head.SpecVersion, specName: fixture.Head.SpecName,
		storage: map[string]string{}, blocks: map[uint64]*fakeBlock{}}
	for key, value := range fixture.Storage {
		if value != nil {
			chain.storage[strings.ToLower(key)] = *value
		}
	}
	return chain
}

// Serves a block of the fixture at another height, so its extrinsic sits at
// a timepoint inside the recency window.
func (self *fakeChain) placeFixtureBlock(fixture finneyFixture, source string, height uint64, pruned bool) uint64 {
	block := fixture.Blocks[source]
	extrinsics := make([]string, block.Index+1)
	for index := range extrinsics {
		extrinsics[index] = "0x00"
	}
	extrinsics[block.Index] = block.Extrinsic
	self.blocks[height] = &fakeBlock{hash: fmt.Sprintf("0x%064x", height), spec: block.SpecVersion, extrinsics: extrinsics, pruned: pruned}
	return uint64(block.Index)
}

func (self *fakeChain) placeExtrinsic(height uint64, spec uint64, index int, extrinsic []byte, pruned bool) {
	extrinsics := make([]string, index+1)
	for position := range extrinsics {
		extrinsics[position] = "0x00"
	}
	extrinsics[index] = encodeHex(extrinsic)
	self.blocks[height] = &fakeBlock{hash: fmt.Sprintf("0x%064x", height), spec: spec, extrinsics: extrinsics, pruned: pruned}
}

func (self *fakeChain) blockByHash(hash string) *fakeBlock {
	for _, block := range self.blocks {
		if block.hash == hash {
			return block
		}
	}
	return nil
}

func (self *fakeChain) set(key []byte, value []byte) {
	self.storage[strings.ToLower(encodeHex(key))] = encodeHex(value)
}

func reply(result any, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func (self *fakeChain) call(ctx context.Context, result any, method string, params ...any) error {
	self.requested = append(self.requested, method)
	if self.failing != nil {
		return self.failing
	}
	at := func(index int) string {
		if index < len(params) {
			if text, ok := params[index].(string); ok {
				return text
			}
		}
		return ""
	}
	switch method {
	case "chain_getFinalizedHead":
		return reply(result, self.head)
	case "chain_getHeader":
		if at(0) != self.head {
			return errors.New("unknown header")
		}
		return reply(result, map[string]any{"number": fmt.Sprintf("0x%x", self.number)})
	case "state_getRuntimeVersion":
		if at(0) == self.head {
			return reply(result, map[string]any{"specName": self.specName, "specVersion": self.spec})
		}
		if block := self.blockByHash(at(0)); block != nil {
			return reply(result, map[string]any{"specName": self.specName, "specVersion": block.spec})
		}
		return errors.New("unknown block")
	case "state_getMetadata":
		if at(0) == self.head {
			return reply(result, metadataWire(self.t, self.spec))
		}
		if block := self.blockByHash(at(0)); block != nil && !block.pruned {
			return reply(result, metadataWire(self.t, block.spec))
		}
		return errors.New("rpc error 4003: State already discarded")
	case "state_getStorage":
		if at(1) != self.head {
			return errors.New("storage read away from the head")
		}
		if value, ok := self.storage[strings.ToLower(at(0))]; ok {
			return reply(result, value)
		}
		return reply(result, nil)
	case "state_queryStorageAt":
		keys, _ := params[0].([]string)
		if at(1) != self.head {
			return errors.New("storage read away from the head")
		}
		if len(keys) > maxStorageKeys {
			return fmt.Errorf("too many keys: %d, at most %d", len(keys), maxStorageKeys)
		}
		changes := [][2]*string{}
		for _, key := range keys {
			pair := [2]*string{new(string), nil}
			*pair[0] = key
			if value, ok := self.storage[strings.ToLower(key)]; ok {
				pair[1] = &value
			}
			changes = append(changes, pair)
		}
		return reply(result, []map[string]any{{"block": self.head, "changes": changes}})
	case "state_getKeysPaged":
		if at(3) != self.head {
			return errors.New("keys read away from the head")
		}
		prefix := strings.ToLower(at(0))
		var keys []string
		for key := range self.storage {
			if strings.HasPrefix(key, prefix) && (at(2) == "" || key > strings.ToLower(at(2))) {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		if len(keys) > keysPerPage {
			keys = keys[:keysPerPage]
		}
		if keys == nil {
			keys = []string{}
		}
		return reply(result, keys)
	case "chain_getBlockHash":
		height, _ := params[0].(uint64)
		if block := self.blocks[height]; block != nil {
			return reply(result, block.hash)
		}
		return reply(result, nil)
	case "chain_getBlock":
		if block := self.blockByHash(at(0)); block != nil {
			return reply(result, map[string]any{"block": map[string]any{"extrinsics": block.extrinsics}})
		}
		return errors.New("unknown block")
	}
	return fmt.Errorf("fake chain does not serve %s", method)
}

func (self *fakeChain) count(method string) int {
	count := 0
	for _, requested := range self.requested {
		if requested == method {
			count += 1
		}
	}
	return count
}

func hexBytes(t *testing.T, text string) []byte {
	t.Helper()
	raw, err := decodeHex(text)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The pallet and call index of a call, by name, from the runtime's metadata.
func callPrefix(t *testing.T, runtime *registry, pallet string, name string) []byte {
	t.Helper()
	for _, candidate := range runtime.types[runtime.call].Def.Variant.Variants {
		if string(candidate.Name) != pallet {
			continue
		}
		calls := runtime.types[typeID(candidate.Fields[0].Type)]
		for _, selected := range calls.Def.Variant.Variants {
			if string(selected.Name) == name {
				return []byte{uint8(candidate.Index), uint8(selected.Index)}
			}
		}
	}
	t.Fatalf("runtime has no call %s.%s", pallet, name)
	return nil
}

func compactBytes(length int) []byte {
	switch {
	case length < 1<<6:
		return []byte{uint8(length << 2)}
	case length < 1<<14:
		return binary.LittleEndian.AppendUint16(nil, uint16(length<<2|1))
	default:
		return binary.LittleEndian.AppendUint32(nil, uint32(length<<2|2))
	}
}

func concat(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

func setCodeCall(t *testing.T, runtime *registry, code []byte) []byte {
	return concat(callPrefix(t, runtime, "System", "set_code"), compactBytes(len(code)), code)
}

func sudoCall(t *testing.T, runtime *registry, inner []byte) []byte {
	return concat(callPrefix(t, runtime, "Sudo", "sudo"), inner)
}

// Multisig.as_multi(threshold 2, [one other], None, inner, Weight zero).
func asMultiCall(t *testing.T, runtime *registry, inner []byte) []byte {
	threshold := binary.LittleEndian.AppendUint16(nil, 2)
	others := concat(compactBytes(1), bytes.Repeat([]byte{0x11}, 32))
	return concat(callPrefix(t, runtime, "Multisig", "as_multi"), threshold, others, []byte{0}, inner, []byte{0, 0})
}

// A Wasm module with only a runtime_version custom section, zstd-compressed
// behind Substrate's magic, as set_code carries runtime code.
func runtimeCode(t *testing.T, spec uint32) []byte {
	t.Helper()
	name := []byte("node-subtensor")
	version := concat(compactBytes(len(name)), name, compactBytes(len(name)), name,
		binary.LittleEndian.AppendUint32(nil, 1), binary.LittleEndian.AppendUint32(nil, spec), binary.LittleEndian.AppendUint32(nil, 1),
		compactBytes(0), binary.LittleEndian.AppendUint32(nil, 3), []byte{1})
	section := concat([]byte{byte(len("runtime_version"))}, []byte("runtime_version"), version)
	wasm := concat(wasmMagic, []byte{1, 0, 0, 0}, []byte{0, byte(len(section))}, section)
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	return concat(zstdRuntimeMagic, encoder.EncodeAll(wasm, nil))
}

// Replaces a signed extrinsic's call: the fixture's signed header (address,
// signature, extensions) with another call. The signature no longer verifies;
// nothing here checks signatures.
func withCall(t *testing.T, runtime *registry, extrinsic []byte, newCall []byte) []byte {
	t.Helper()
	reader := &decoder{registry: runtime, data: extrinsic}
	if _, err := reader.compactLength(); err != nil {
		t.Fatal(err)
	}
	start := reader.position
	if version, err := reader.byte(); err != nil || version != 0x84 {
		t.Fatal("fixture extrinsic is not signed", err)
	}
	for _, id := range []int64{runtime.address, runtime.signature, runtime.extra} {
		if _, err := reader.value(id); err != nil {
			t.Fatal(err)
		}
	}
	body := concat(extrinsic[start:reader.position], newCall)
	return concat(compactBytes(len(body)), body)
}

func headTime(t *testing.T, chain *fakeChain) time.Time {
	t.Helper()
	raw := hexBytes(t, chain.storage[strings.ToLower(encodeHex(concat(twox128([]byte("Timestamp")), twox128([]byte("Now")))))])
	return time.UnixMilli(int64(binary.LittleEndian.Uint64(raw))).UTC()
}

func testWatcher(t *testing.T, chain *fakeChain, settings Settings) *watcher {
	t.Helper()
	at := headTime(t, chain).Add(time.Minute)
	settings.Endpoints = []string{"fake"}
	return newWatcher(settings, []caller{chain}, func() time.Time { return at })
}
