package runtimeupgrade

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"
)

// The capture's sudo key, its two SudoUncheckedSetCode delegates (the
// deployment multisig 5CzMP6ti... and the older 5HU9HB7A...) and their
// abandoned operations: 13, 7 and 4, the newest first approved at 9684479,
// 9687346 and 8528139.
const captureSudo = "0x4471816662ea3cfadc9868e5f083e26a3be6706b8d8dad7fbef565983afb3556"
const captureDeployment = "0x28ea536dac314ec4822b416a500f3f1a4e905b6623491175c7a6ea6fafbf4de8"

func watchSettings(window uint64) Settings {
	settings := DefaultSettings()
	settings.WindowBlocks = window
	return settings
}

func TestStorageKeysMatchFinneyCapture(t *testing.T) {
	fixture := loadFinneyFixture(t)
	runtime := testRegistry(t, 502)
	key := func(pallet string, item string, parts ...[]byte) string {
		entry, err := runtime.entry(pallet, item)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := storageKey(entry, parts...)
		if err != nil {
			t.Fatal(err)
		}
		return encodeHex(raw)
	}
	for _, expected := range []string{
		key("Timestamp", "Now"), key("System", "AuthorizedUpgrade"), key("Sudo", "Key"),
		key("Proxy", "Proxies", hexBytes(t, captureSudo)),
	} {
		if _, ok := fixture.Storage[expected]; !ok {
			t.Fatalf("key %s is not in the capture", expected)
		}
	}
	prefix := key("Multisig", "Multisigs", hexBytes(t, captureDeployment))
	found := 0
	for stored := range fixture.Storage {
		if strings.HasPrefix(stored, prefix) {
			found += 1
		}
	}
	if found != 7 {
		t.Fatalf("deployment multisig prefix lists %d operations, want 7", found)
	}
}

func TestFinneyCaptureHasNothingPending(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.block != 9700232 || observed.specVersion != 502 || observed.watched != 3 {
		t.Fatalf("observed %+v", observed)
	}
	if observed.pending() != 0 || observed.opaque != 0 || observed.pendingSpec != 0 || len(observed.details) != 0 {
		t.Fatalf("the capture's abandoned operations and old agenda item must not count: %+v", observed)
	}
	if chain.count("chain_getBlock") != 0 {
		t.Fatal("operations outside the window must not be fetched")
	}
}

// Abandoned operations count only inside the window: every one with a window
// reaching genesis, the v500 proposal (9687346, 12886 blocks back) alone at
// 12886, and none at 12885.
func TestRecencyWindowBoundsCountedOperations(t *testing.T) {
	fixture := loadFinneyFixture(t)
	for _, test := range []struct {
		window   uint64
		multisig uint64
		opaque   uint64
	}{
		{window: 9700232, multisig: 11, opaque: 13},
		{window: 12886, multisig: 1, opaque: 0},
		{window: 12885, multisig: 0, opaque: 0},
	} {
		chain := newFakeChain(t, fixture)
		observed, err := testWatcher(t, chain, watchSettings(test.window)).pass(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if observed.multisig != test.multisig || observed.opaque != test.opaque {
			t.Fatalf("window %d: multisig %d opaque %d, want %d and %d", test.window, observed.multisig, observed.opaque, test.multisig, test.opaque)
		}
	}
}

// Multisig.Multisigs(account, call hash) = Multisig{when, deposit, depositor,
// approvals}.
func addOperation(t *testing.T, chain *fakeChain, account string, callHash byte, height uint64, index uint64) {
	t.Helper()
	runtime := testRegistry(t, chain.spec)
	entry, err := runtime.entry("Multisig", "Multisigs")
	if err != nil {
		t.Fatal(err)
	}
	key, err := storageKey(entry, hexBytes(t, account), bytes.Repeat([]byte{callHash}, 32))
	if err != nil {
		t.Fatal(err)
	}
	depositor := bytes.Repeat([]byte{0x22}, 32)
	value := concat(binary.LittleEndian.AppendUint32(nil, uint32(height)), binary.LittleEndian.AppendUint32(nil, uint32(index)),
		binary.LittleEndian.AppendUint64(nil, 1000), depositor, compactBytes(1), depositor)
	chain.set(key, value)
}

// More open operations on one account than a node answers for in one request
// are all read, in several requests.
func TestOperationsBeyondOneStorageRequestAreAllRead(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	entry, err := testRegistry(t, chain.spec).entry("Multisig", "Multisigs")
	if err != nil {
		t.Fatal(err)
	}
	depositor := bytes.Repeat([]byte{0x22}, 32)
	const operations = 2*maxStorageKeys + 1
	keys, want := make([][]byte, operations), make([][]byte, operations)
	for index := range operations {
		callHash := binary.BigEndian.AppendUint32(bytes.Repeat([]byte{0xb1}, 28), uint32(index))
		key, err := storageKey(entry, hexBytes(t, captureDeployment), callHash)
		if err != nil {
			t.Fatal(err)
		}
		keys[index] = key
		if index%maxStorageKeys == 7 {
			continue // an absent key stays nil in its place
		}
		want[index] = concat(binary.LittleEndian.AppendUint32(nil, uint32(index)), depositor)
		chain.set(key, want[index])
	}
	reader := &chainReader{caller: chain, head: chain.head}
	values, err := reader.raws(context.Background(), keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != operations {
		t.Fatalf("%d values, want %d", len(values), operations)
	}
	for index := range values {
		if !bytes.Equal(values[index], want[index]) || (values[index] == nil) != (want[index] == nil) {
			t.Fatalf("key %d: value %x, want %x", index, values[index], want[index])
		}
	}
}

// Runtime 501's first on-chain signal: CI's hash-only approve_as_multi on the
// deployment multisig (9693847/10, under runtime 499), 22 minutes before
// enactment. Hash-only on a SudoUncheckedSetCode delegate counts.
func TestReleaseTrainApprovalOnDeploymentMultisigIsPending(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	height := chain.number - 100
	index := chain.placeFixtureBlock(fixture, "9693847", height, false)
	addOperation(t, chain, captureDeployment, 0xa1, height, index)
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.multisig != 1 || observed.opaque != 0 || observed.pending() != 1 {
		t.Fatalf("observed %+v", observed)
	}
	if len(observed.details) != 1 || !strings.Contains(observed.details[0], "hash-only on a SudoUncheckedSetCode delegate (approve_as_multi)") {
		t.Fatalf("details %q", observed.details)
	}
}

// Runtime 502's path: the triumvirate's first approval on the sudo multisig
// carried the whole call, 40 minutes before enactment. The pending runtime's
// spec is read from the code it carries: with the metadata of the approval's
// own block (runtime 499), with the current runtime's when that block's state
// is pruned (499's extensions and these calls read the same under 502), and
// an extrinsic no metadata reads still counts by the runtime code inside it.
func TestFirstApprovalCarryingSetCodeIsPendingWithItsSpec(t *testing.T) {
	fixture := loadFinneyFixture(t)
	for _, test := range []struct {
		name     string
		pruned   bool
		corrupt  bool
		spec     uint64
		metadata int
	}{
		{name: "its block's metadata", spec: 505, metadata: 2},
		{name: "pruned block state", pruned: true, spec: 505, metadata: 2},
		{name: "undecodable extrinsic", corrupt: true, spec: 0, metadata: 2},
	} {
		chain := newFakeChain(t, fixture)
		runtime := testRegistry(t, 499)
		code := runtimeCode(t, 505)
		inner := asMultiCall(t, runtime, sudoCall(t, runtime, setCodeCall(t, runtime, code)))
		extrinsic := withCall(t, runtime, hexBytes(t, fixture.Blocks["9693915"].Extrinsic), inner)
		if test.corrupt {
			reader := &decoder{data: extrinsic}
			if _, err := reader.compactLength(); err != nil || extrinsic[reader.position] != 0x84 {
				t.Fatal("extrinsic is not signed", err)
			}
			extrinsic[reader.position] = 0x99
		}
		height := chain.number - 50
		chain.placeExtrinsic(height, 499, 6, extrinsic, test.pruned)
		addOperation(t, chain, captureSudo, 0xb2, height, 6)
		observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if observed.multisig != 1 || observed.opaque != 0 || observed.pendingSpec != test.spec {
			t.Fatalf("%s: observed %+v", test.name, observed)
		}
		if !strings.Contains(strings.Join(observed.details, "\n"), "carries an upgrade call") {
			t.Fatalf("%s: details %q", test.name, observed.details)
		}
		if chain.count("state_getMetadata") != test.metadata {
			t.Fatalf("%s: state_getMetadata %d", test.name, chain.count("state_getMetadata"))
		}
	}
}

// A hash-only approval on the sudo multisig itself names no call yet: it is
// reported as opaque, not as pending.
func TestHashOnlyOperationOnSudoIsOpaque(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	height := chain.number - 10
	index := chain.placeFixtureBlock(fixture, "9693915", height, false)
	addOperation(t, chain, captureSudo, 0xc3, height, index)
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.pending() != 0 || observed.opaque != 1 {
		t.Fatalf("observed %+v", observed)
	}
}

// A first approval whose call is not an upgrade (here a remark) counts nowhere.
func TestOtherSudoOperationIsNotCounted(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	runtime := testRegistry(t, 502)
	remark := concat(callPrefix(t, runtime, "System", "remark"), compactBytes(2), []byte("hi"))
	extrinsic := withCall(t, testRegistry(t, 499), hexBytes(t, fixture.Blocks["9693915"].Extrinsic), asMultiCall(t, testRegistry(t, 499), remark))
	height := chain.number - 10
	chain.placeExtrinsic(height, 499, 3, extrinsic, false)
	addOperation(t, chain, captureSudo, 0xd4, height, 3)
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.pending() != 0 || observed.opaque != 0 {
		t.Fatalf("observed %+v", observed)
	}
}

func TestAuthorizedUpgradeIsPending(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	runtime := testRegistry(t, 502)
	entry, err := runtime.entry("System", "AuthorizedUpgrade")
	if err != nil {
		t.Fatal(err)
	}
	key, err := storageKey(entry)
	if err != nil {
		t.Fatal(err)
	}
	chain.set(key, concat(bytes.Repeat([]byte{0x5d}, 32), []byte{1}))
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.authorizedUpgrade != 1 || observed.pending() != 1 {
		t.Fatalf("observed %+v", observed)
	}
}

// The capture's one agenda item (block 4941251) with its inline call replaced.
func agendaWithCall(t *testing.T, chain *fakeChain, bounded []byte) {
	t.Helper()
	runtime := testRegistry(t, 502)
	entry, err := runtime.entry("Scheduler", "Agenda")
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := storageKey(entry)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range chain.storage {
		if !strings.HasPrefix(key, strings.ToLower(encodeHex(prefix))) {
			continue
		}
		raw := hexBytes(t, value)
		// compact(1), Some, maybe_id None, priority, Bounded::Inline, compact(66), the call, then the tail.
		if !bytes.Equal(raw[:5], []byte{0x04, 0x01, 0x00, 0x3f, 0x01}) || raw[5] != 0x09 || raw[6] != 0x01 {
			t.Fatalf("captured agenda item changed shape: %x", raw[:8])
		}
		chain.storage[key] = encodeHex(concat(raw[:4], bounded, raw[7+66:]))
		return
	}
	t.Fatal("capture has no agenda item")
}

func variantIndex(t *testing.T, runtime *registry, id int64, name string) byte {
	t.Helper()
	for _, candidate := range runtime.types[id].Def.Variant.Variants {
		if string(candidate.Name) == name {
			return uint8(candidate.Index)
		}
	}
	t.Fatalf("type %d has no variant %s", id, name)
	return 0
}

func boundedType(t *testing.T, runtime *registry) int64 {
	t.Helper()
	entry, _ := runtime.entry("Scheduler", "Agenda")
	// BoundedVec<Option<Scheduled>> -> Option -> Scheduled.call
	sequence := runtime.types[entry.value]
	for sequence.Def.IsComposite {
		sequence = runtime.types[typeID(sequence.Def.Composite.Fields[0].Type)]
	}
	option := runtime.types[typeID(sequence.Def.Sequence.Type)]
	scheduled := runtime.types[typeID(option.Def.Variant.Variants[1].Fields[0].Type)]
	for _, item := range scheduled.Def.Composite.Fields {
		if string(item.Name) == "call" {
			return typeID(item.Type)
		}
	}
	t.Fatal("Scheduled has no call field")
	return 0
}

func TestScheduledInlineUpgradeIsPending(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	runtime := testRegistry(t, 502)
	authorize := concat(callPrefix(t, runtime, "System", "authorize_upgrade"), bytes.Repeat([]byte{0x6e}, 32))
	inline := concat([]byte{variantIndex(t, runtime, boundedType(t, runtime), "Inline")}, compactBytes(len(authorize)), authorize)
	agendaWithCall(t, chain, inline)
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.scheduled != 1 || observed.pending() != 1 || observed.pendingSpec != 0 {
		t.Fatalf("observed %+v", observed)
	}
}

// A scheduled lookup of a noted preimage holding sudo(set_code): the agenda
// item and the preimage both count, and the code's spec is read.
func TestScheduledLookupAndItsPreimageArePending(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	runtime := testRegistry(t, 502)
	preimage := sudoCall(t, runtime, setCodeCall(t, runtime, runtimeCode(t, 506)))
	hash := bytes.Repeat([]byte{0x7f}, 32)
	length := binary.LittleEndian.AppendUint32(nil, uint32(len(preimage)))
	lookup := concat([]byte{variantIndex(t, runtime, boundedType(t, runtime), "Lookup")}, hash, length)
	agendaWithCall(t, chain, lookup)
	notePreimage(t, chain, runtime, hash, preimage)
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.scheduled != 1 || observed.preimage != 1 || observed.pendingSpec != 506 {
		t.Fatalf("observed %+v", observed)
	}
}

// Preimage.RequestStatusFor(hash) = Requested{None, 1, Some(len)} and
// Preimage.PreimageFor((hash, len)) = the bytes.
func notePreimage(t *testing.T, chain *fakeChain, runtime *registry, hash []byte, preimage []byte) {
	t.Helper()
	status, err := runtime.entry("Preimage", "RequestStatusFor")
	if err != nil {
		t.Fatal(err)
	}
	statusKey, err := storageKey(status, hash)
	if err != nil {
		t.Fatal(err)
	}
	length := binary.LittleEndian.AppendUint32(nil, uint32(len(preimage)))
	chain.set(statusKey, concat([]byte{variantIndex(t, runtime, status.value, "Requested"), 0}, binary.LittleEndian.AppendUint32(nil, 1), []byte{1}, length))
	bytesEntry, err := runtime.entry("Preimage", "PreimageFor")
	if err != nil {
		t.Fatal(err)
	}
	bytesKey, err := storageKey(bytesEntry, concat(hash, length))
	if err != nil {
		t.Fatal(err)
	}
	chain.set(bytesKey, concat(compactBytes(len(preimage)), preimage))
}

func TestNotedRuntimeCodeIsPending(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	runtime := testRegistry(t, 502)
	notePreimage(t, chain, runtime, bytes.Repeat([]byte{0x80}, 32), runtimeCode(t, 507))
	notePreimage(t, chain, runtime, bytes.Repeat([]byte{0x81}, 32), concat(callPrefix(t, runtime, "System", "remark"), compactBytes(1), []byte("x")))
	observed, err := testWatcher(t, chain, watchSettings(7200)).pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if observed.preimage != 1 || observed.pending() != 1 || observed.pendingSpec != 507 {
		t.Fatalf("observed %+v", observed)
	}
}

// A lagging endpoint cannot report "nothing pending": the pass moves to the
// next endpoint, and fails when every head is stale.
func TestStaleHeadMovesToTheNextEndpoint(t *testing.T) {
	fixture := loadFinneyFixture(t)
	lagging := newFakeChain(t, fixture)
	fresh := newFakeChain(t, fixture)
	at := headTime(t, fresh).Add(9 * time.Minute)
	settings := watchSettings(7200)
	settings.Endpoints = []string{"lagging", "fresh"}
	watch := newWatcher(settings, []caller{lagging, fresh}, func() time.Time { return at })
	// The lagging endpoint serves the same state; make its clock reading stale by moving its head time back.
	key := strings.ToLower(encodeHex(concat(twox128([]byte("Timestamp")), twox128([]byte("Now")))))
	old := binary.LittleEndian.AppendUint64(nil, uint64(headTime(t, lagging).Add(-time.Hour).UnixMilli()))
	lagging.storage[key] = encodeHex(old)
	observed, err := watch.pass(context.Background())
	if err != nil || observed.endpoint != "fresh" {
		t.Fatalf("endpoint %q: %v", observed.endpoint, err)
	}
	fresh.storage[key] = encodeHex(old)
	if _, err := watch.pass(context.Background()); err == nil || !strings.Contains(err.Error(), "old") {
		t.Fatalf("every stale head must fail the pass: %v", err)
	}
	broken := newFakeChain(t, fixture)
	broken.failing = errors.New("connection refused")
	watch = newWatcher(Settings{Endpoints: []string{"broken"}, WindowBlocks: 7200, MaxHeadAge: time.Hour}, []caller{broken}, func() time.Time { return at })
	if _, err := watch.pass(context.Background()); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("pass error %v", err)
	}
}

// A timepoint's result is cached: a second pass fetches no block again.
func TestOperationResultsAreCached(t *testing.T) {
	fixture := loadFinneyFixture(t)
	chain := newFakeChain(t, fixture)
	height := chain.number - 100
	index := chain.placeFixtureBlock(fixture, "9693847", height, false)
	addOperation(t, chain, captureDeployment, 0xa1, height, index)
	watch := testWatcher(t, chain, watchSettings(7200))
	for range 3 {
		observed, err := watch.pass(context.Background())
		if err != nil || observed.multisig != 1 {
			t.Fatalf("observed %+v: %v", observed, err)
		}
	}
	if chain.count("chain_getBlock") != 1 || chain.count("state_getMetadata") != 2 {
		t.Fatalf("chain_getBlock %d state_getMetadata %d", chain.count("chain_getBlock"), chain.count("state_getMetadata"))
	}
}
