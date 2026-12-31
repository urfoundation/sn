package runtimeupgrade

// One pass reads Finney's finalized head and counts the on-chain signals that
// a runtime upgrade is pending, before it is enacted:
//   - authorized_upgrade: System.AuthorizedUpgrade is set;
//   - scheduler: a Scheduler.Agenda entry whose call (inline, or a lookup whose
//     preimage is on chain) contains an upgrade call;
//   - multisig: a recent Multisig.Multisigs operation under the sudo key or
//     one of its proxy delegates whose first approval carries an upgrade call,
//     or that is hash-only on a delegate whose only proxy type is
//     SudoUncheckedSetCode (the release train's deployment multisig);
//   - preimage: a noted preimage that decodes to an upgrade call or is runtime
//     code itself.
// An upgrade call is System.set_code, set_code_without_checks,
// authorize_upgrade, authorize_upgrade_without_checks or
// apply_authorized_upgrade, at any nesting. Abandoned multisig proposals stay
// on chain for months, so an operation counts only while its first approval
// is within the recency window. Hash-only operations under the sudo key are
// reported apart (opaque_ops): their call is unknown until the approval that
// executes it.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/blake2b"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
)

var upgradeCalls = []string{"set_code", "set_code_without_checks", "authorize_upgrade", "authorize_upgrade_without_checks", "apply_authorized_upgrade"}

// Bounds on the blocks and preimages one pass fetches; the rest wait for the
// next pass (results are cached).
const maxOperationFetchesPerPass = 32
const maxPreimageFetchesPerPass = 16

type Settings struct {
	// RPC endpoints, tried in order until one completes a pass at a fresh head.
	Endpoints []string
	// A multisig operation counts while its first approval is at most this
	// many blocks behind the finalized head.
	WindowBlocks uint64
	// A pass fails when the head's Timestamp.Now is older than this.
	MaxHeadAge     time.Duration
	RequestTimeout time.Duration
}

func DefaultSettings() Settings {
	return Settings{
		Endpoints:      []string{"https://entrypoint-finney.opentensor.ai", "https://lite.chain.opentensor.ai", "https://archive.chain.opentensor.ai"},
		WindowBlocks:   7200,
		MaxHeadAge:     10 * time.Minute,
		RequestTimeout: 60 * time.Second,
	}
}

// What one pass saw. The detail lines name each counted item.
type observation struct {
	endpoint          string
	block             uint64
	blockHash         string
	headTime          time.Time
	specName          string
	specVersion       uint64
	watched           int
	authorizedUpgrade uint64
	scheduled         uint64
	multisig          uint64
	preimage          uint64
	opaque            uint64
	pendingSpec       uint64
	details           []string
}

func (self observation) pending() uint64 {
	return self.authorizedUpgrade + self.scheduled + self.multisig + self.preimage
}

type callFacts struct {
	upgrade  bool
	hashOnly bool
	codes    [][]byte
}

// The upgrade calls and hash-only approvals in a decoded value, at any depth.
func inspect(value any, facts *callFacts) {
	switch typed := value.(type) {
	case *call:
		if typed.pallet == "System" && slices.Contains(upgradeCalls, typed.name) {
			facts.upgrade = true
			if code, ok := fieldOf(typed, "code"); ok {
				if raw, ok := bytesOf(code); ok {
					facts.codes = append(facts.codes, raw)
				}
			}
		}
		if typed.pallet == "Multisig" && typed.name == "approve_as_multi" {
			facts.hashOnly = true
		}
		for _, item := range typed.args {
			inspect(item.value, facts)
		}
	case *composite:
		for _, item := range typed.fields {
			inspect(item.value, facts)
		}
	case *variant:
		for _, item := range typed.fields {
			inspect(item.value, facts)
		}
	case []any:
		for _, item := range typed {
			inspect(item, facts)
		}
	}
}

type operationClass int

const (
	operationOther operationClass = iota
	operationUpgrade
	operationOpaque
)

type operationResult struct {
	class  operationClass
	codes  [][]byte
	reason string
	// Not cached: read again next pass.
	retry bool
}

type pendingCode struct {
	hash string
	spec uint64
}

type watcher struct {
	settings Settings
	callers  []caller
	now      func() time.Time
	// Registries by spec version; operation and preimage results by their
	// immutable identity (a timepoint, a preimage hash), pruned to what the
	// last pass saw.
	registries map[uint64]*registry
	operations map[string]operationResult
	preimages  map[string]callFacts
	codes      map[string]pendingCode
}

func newWatcher(settings Settings, callers []caller, now func() time.Time) *watcher {
	return &watcher{settings: settings, callers: callers, now: now, registries: map[uint64]*registry{},
		operations: map[string]operationResult{}, preimages: map[string]callFacts{}, codes: map[string]pendingCode{}}
}

func (self *watcher) pass(ctx context.Context) (observation, error) {
	var failures []error
	for index, caller := range self.callers {
		endpoint := ""
		if index < len(self.settings.Endpoints) {
			endpoint = self.settings.Endpoints[index]
		}
		observed, err := self.passWith(ctx, caller)
		if err == nil {
			observed.endpoint = endpoint
			return observed, nil
		}
		if ctx.Err() != nil {
			return observation{}, ctx.Err()
		}
		failures = append(failures, fmt.Errorf("%s: %w", endpoint, err))
	}
	if len(failures) == 0 {
		return observation{}, errors.New("no endpoint")
	}
	return observation{}, errors.Join(failures...)
}

type chainReader struct {
	caller   caller
	head     string
	registry *registry
}

// The raw value of a storage key at the head, nil when absent.
func (self *chainReader) raw(ctx context.Context, key []byte) ([]byte, error) {
	var value *string
	if err := self.caller.call(ctx, &value, "state_getStorage", encodeHex(key), self.head); err != nil {
		return nil, err
	}
	if value == nil {
		return nil, nil
	}
	return decodeHex(*value)
}

func (self *chainReader) value(ctx context.Context, pallet string, item string, parts ...[]byte) (any, bool, error) {
	entry, err := self.registry.entry(pallet, item)
	if err != nil {
		return nil, false, err
	}
	key, err := storageKey(entry, parts...)
	if err != nil {
		return nil, false, err
	}
	raw, err := self.raw(ctx, key)
	if err != nil || raw == nil {
		return nil, false, err
	}
	value, err := self.registry.decode(entry.value, raw)
	if err != nil {
		return nil, false, fmt.Errorf("decode %s.%s: %w", pallet, item, err)
	}
	return value, true, nil
}

// The raw values of many keys at the head, nil when absent. At most
// keysPerPage keys go in one request: nodes refuse longer key lists.
func (self *chainReader) raws(ctx context.Context, keys [][]byte) ([][]byte, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	params := make([]string, len(keys))
	for index, key := range keys {
		params[index] = encodeHex(key)
	}
	values := map[string][]byte{}
	for batch := range slices.Chunk(params, keysPerPage) {
		var sets []struct {
			Changes [][2]*string `json:"changes"`
		}
		if err := self.caller.call(ctx, &sets, "state_queryStorageAt", batch, self.head); err != nil {
			return nil, err
		}
		for _, set := range sets {
			for _, change := range set.Changes {
				if change[0] == nil || change[1] == nil {
					continue
				}
				value, err := decodeHex(*change[1])
				if err != nil {
					return nil, err
				}
				values[strings.ToLower(*change[0])] = value
			}
		}
	}
	out := make([][]byte, len(keys))
	for index, key := range params {
		out[index] = values[strings.ToLower(key)]
	}
	return out, nil
}

// Every key under a prefix at the head, paged and bounded.
func (self *chainReader) keys(ctx context.Context, prefix []byte) ([][]byte, error) {
	var out [][]byte
	start := ""
	for range maxKeyPages {
		var page []string
		var err error
		if start == "" {
			err = self.caller.call(ctx, &page, "state_getKeysPaged", encodeHex(prefix), keysPerPage, nil, self.head)
		} else {
			err = self.caller.call(ctx, &page, "state_getKeysPaged", encodeHex(prefix), keysPerPage, start, self.head)
		}
		if err != nil {
			return nil, err
		}
		for _, text := range page {
			key, err := decodeHex(text)
			if err != nil {
				return nil, err
			}
			if !bytes.HasPrefix(key, prefix) {
				return nil, errors.New("state_getKeysPaged returned a key outside its prefix")
			}
			out = append(out, key)
		}
		if len(page) < keysPerPage {
			return out, nil
		}
		start = page[len(page)-1]
	}
	return nil, fmt.Errorf("more than %d keys under %s", keysPerPage*maxKeyPages, encodeHex(prefix))
}

type runtimeVersion struct {
	SpecName    string `json:"specName"`
	SpecVersion uint64 `json:"specVersion"`
}

func parseBlockNumber(text string) (uint64, error) {
	return strconv.ParseUint(strings.TrimPrefix(text, "0x"), 16, 64)
}

func (self *watcher) registryAt(ctx context.Context, caller caller, blockHash string, spec uint64) (*registry, error) {
	if cached := self.registries[spec]; cached != nil {
		return cached, nil
	}
	var wire string
	if err := caller.call(ctx, &wire, "state_getMetadata", blockHash); err != nil {
		return nil, err
	}
	var metadata types.Metadata
	if err := codec.DecodeFromHex(wire, &metadata); err != nil {
		return nil, fmt.Errorf("decode metadata of spec %d: %w", spec, err)
	}
	decoded, err := newRegistry(&metadata)
	if err != nil {
		return nil, err
	}
	if len(self.registries) >= 8 {
		clear(self.registries)
	}
	self.registries[spec] = decoded
	return decoded, nil
}

func (self *watcher) passWith(ctx context.Context, caller caller) (observation, error) {
	if self.settings.RequestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*largeReadTimeoutFactor*self.settings.RequestTimeout)
		defer cancel()
	}
	var head string
	if err := caller.call(ctx, &head, "chain_getFinalizedHead"); err != nil {
		return observation{}, err
	}
	var header struct {
		Number string `json:"number"`
	}
	if err := caller.call(ctx, &header, "chain_getHeader", head); err != nil {
		return observation{}, err
	}
	number, err := parseBlockNumber(header.Number)
	if err != nil {
		return observation{}, fmt.Errorf("finalized header number: %w", err)
	}
	var version runtimeVersion
	if err := caller.call(ctx, &version, "state_getRuntimeVersion", head); err != nil {
		return observation{}, err
	}
	current, err := self.registryAt(ctx, caller, head, version.SpecVersion)
	if err != nil {
		return observation{}, err
	}
	reader := &chainReader{caller: caller, head: head, registry: current}
	observed := observation{block: number, blockHash: head, specName: version.SpecName, specVersion: version.SpecVersion}

	now, ok, err := reader.value(ctx, "Timestamp", "Now")
	if err != nil || !ok {
		return observation{}, errors.Join(errors.New("read Timestamp.Now"), err)
	}
	millis, ok := uintOf(now)
	if !ok {
		return observation{}, errors.New("Timestamp.Now is not an integer")
	}
	observed.headTime = time.UnixMilli(int64(millis)).UTC()
	if age := self.now().Sub(observed.headTime); self.settings.MaxHeadAge > 0 && age > self.settings.MaxHeadAge {
		return observation{}, fmt.Errorf("finalized head %d is %s old", number, age.Round(time.Second))
	}

	if _, ok, err := reader.value(ctx, "System", "AuthorizedUpgrade"); err != nil {
		return observation{}, err
	} else if ok {
		observed.authorizedUpgrade = 1
		observed.details = append(observed.details, "System.AuthorizedUpgrade is set")
	}

	statusLengths, err := self.preimageLengths(ctx, reader)
	if err != nil {
		return observation{}, err
	}
	var codes [][]byte
	scheduled, scheduledCodes, err := self.scheduled(ctx, reader, statusLengths, &observed)
	if err != nil {
		return observation{}, err
	}
	observed.scheduled = scheduled
	codes = append(codes, scheduledCodes...)
	if err := self.multisigs(ctx, reader, &observed, &codes); err != nil {
		return observation{}, err
	}
	preimages, preimageCodes, err := self.noted(ctx, reader, statusLengths, &observed)
	if err != nil {
		return observation{}, err
	}
	observed.preimage = preimages
	codes = append(codes, preimageCodes...)

	seen := map[string]pendingCode{}
	for _, code := range codes {
		digest := blake2b.Sum256(code)
		key := encodeHex(digest[:])
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		known, ok := self.codes[key]
		if !ok {
			known = pendingCode{hash: key}
			if identity, err := runtimeIdentityOfCode(code); err == nil {
				known.spec = uint64(identity.specVersion)
			}
		}
		seen[key] = known
		observed.pendingSpec = max(observed.pendingSpec, known.spec)
		observed.details = append(observed.details, fmt.Sprintf("pending code %s spec %d (%d bytes)", key, known.spec, len(code)))
	}
	self.codes = seen
	return observed, nil
}

// The length of every noted or requested preimage, by its hash.
func (self *watcher) preimageLengths(ctx context.Context, reader *chainReader) (map[string]uint64, error) {
	lengths := map[string]uint64{}
	for _, item := range []string{"StatusFor", "RequestStatusFor"} {
		entry, err := reader.registry.entry("Preimage", item)
		if err != nil {
			continue
		}
		prefix, err := storageKey(entry)
		if err != nil {
			return nil, err
		}
		keys, err := reader.keys(ctx, prefix)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			if len(key) < len(prefix)+32 {
				continue
			}
			hash := encodeHex(key[len(key)-32:])
			raw, err := reader.raw(ctx, key)
			if err != nil {
				return nil, err
			}
			if raw == nil {
				continue
			}
			status, err := reader.registry.decode(entry.value, raw)
			if err != nil {
				return nil, fmt.Errorf("decode Preimage.%s: %w", item, err)
			}
			if length, ok := preimageLength(status); ok {
				lengths[hash] = length
			}
		}
	}
	return lengths, nil
}

func preimageLength(status any) (uint64, bool) {
	for _, name := range []string{"len", "maybe_len"} {
		value, ok := fieldOf(status, name)
		if !ok {
			continue
		}
		if inner, ok := someOf(value); ok {
			value = inner
		}
		if length, ok := uintOf(value); ok {
			return length, true
		}
	}
	return 0, false
}

func (self *watcher) preimageFacts(ctx context.Context, reader *chainReader, hash string, length uint64, fetched *int) (callFacts, bool, error) {
	if facts, ok := self.preimages[hash]; ok {
		return facts, true, nil
	}
	if *fetched >= maxPreimageFetchesPerPass {
		return callFacts{}, false, nil
	}
	*fetched += 1
	entry, err := reader.registry.entry("Preimage", "PreimageFor")
	if err != nil {
		return callFacts{}, false, err
	}
	raw, err := decodeHex(hash)
	if err != nil {
		return callFacts{}, false, err
	}
	part := binary.LittleEndian.AppendUint32(append([]byte{}, raw...), uint32(length))
	key, err := storageKey(entry, part)
	if err != nil {
		return callFacts{}, false, err
	}
	value, err := reader.raw(ctx, key)
	if err != nil {
		return callFacts{}, false, err
	}
	if value == nil {
		return callFacts{}, false, nil
	}
	decoded, err := reader.registry.decode(entry.value, value)
	if err != nil {
		return callFacts{}, false, fmt.Errorf("decode Preimage.PreimageFor: %w", err)
	}
	preimage, ok := bytesOf(decoded)
	if !ok {
		return callFacts{}, false, errors.New("Preimage.PreimageFor is not bytes")
	}
	facts := callFacts{}
	if isRuntimeCode(preimage) {
		facts = callFacts{upgrade: true, codes: [][]byte{preimage}}
	} else if found, err := reader.registry.decodeCall(preimage); err == nil {
		inspect(found, &facts)
	}
	self.preimages[hash] = facts
	return facts, true, nil
}

func (self *watcher) scheduled(ctx context.Context, reader *chainReader, lengths map[string]uint64, observed *observation) (uint64, [][]byte, error) {
	entry, err := reader.registry.entry("Scheduler", "Agenda")
	if err != nil {
		return 0, nil, nil
	}
	prefix, err := storageKey(entry)
	if err != nil {
		return 0, nil, err
	}
	keys, err := reader.keys(ctx, prefix)
	if err != nil {
		return 0, nil, err
	}
	count := uint64(0)
	var codes [][]byte
	fetched := 0
	for _, key := range keys {
		raw, err := reader.raw(ctx, key)
		if err != nil {
			return 0, nil, err
		}
		if raw == nil {
			continue
		}
		agenda, err := reader.registry.decode(entry.value, raw)
		if err != nil {
			return 0, nil, fmt.Errorf("decode Scheduler.Agenda: %w", err)
		}
		at := uint64(0)
		if len(key) >= 4 {
			at = uint64(binary.LittleEndian.Uint32(key[len(key)-4:]))
		}
		items, _ := listOf(agenda)
		for _, item := range items {
			scheduled, ok := someOf(item)
			if !ok {
				continue
			}
			bounded, ok := fieldOf(scheduled, "call")
			if !ok {
				continue
			}
			selected, ok := bounded.(*variant)
			if !ok {
				continue
			}
			facts := callFacts{}
			switch selected.name {
			case "Inline":
				if len(selected.fields) == 1 {
					if inline, ok := bytesOf(selected.fields[0].value); ok {
						if found, err := reader.registry.decodeCall(inline); err == nil {
							inspect(found, &facts)
						}
					}
				}
			case "Lookup", "Legacy":
				hashValue, _ := fieldOf(selected, "hash")
				hash, ok := bytesOf(hashValue)
				if !ok {
					continue
				}
				length, ok := lengths[encodeHex(hash)]
				if lengthValue, found := fieldOf(selected, "len"); found {
					length, ok = uintOf(lengthValue)
				}
				if !ok {
					continue
				}
				found, _, err := self.preimageFacts(ctx, reader, encodeHex(hash), length, &fetched)
				if err != nil {
					return 0, nil, err
				}
				facts = found
			}
			if facts.upgrade {
				count += 1
				codes = append(codes, facts.codes...)
				observed.details = append(observed.details, fmt.Sprintf("Scheduler.Agenda at block %d holds an upgrade call", at))
			}
		}
	}
	return count, codes, nil
}

func (self *watcher) noted(ctx context.Context, reader *chainReader, lengths map[string]uint64, observed *observation) (uint64, [][]byte, error) {
	hashes := make([]string, 0, len(lengths))
	for hash := range lengths {
		hashes = append(hashes, hash)
	}
	slices.Sort(hashes)
	count := uint64(0)
	var codes [][]byte
	fetched := 0
	seen := map[string]callFacts{}
	for _, hash := range hashes {
		facts, ok, err := self.preimageFacts(ctx, reader, hash, lengths[hash], &fetched)
		if err != nil {
			return 0, nil, err
		}
		if !ok {
			continue
		}
		seen[hash] = facts
		if facts.upgrade {
			count += 1
			codes = append(codes, facts.codes...)
			observed.details = append(observed.details, fmt.Sprintf("preimage %s (%d bytes) holds an upgrade call", hash, lengths[hash]))
		}
	}
	self.preimages = seen
	return count, codes, nil
}

type proxyDelegate struct {
	account []byte
	kinds   []string
}

// Sudo.Key, then each of its proxy delegates.
func (self *watcher) watchSet(ctx context.Context, reader *chainReader) ([]byte, []proxyDelegate, error) {
	key, ok, err := reader.value(ctx, "Sudo", "Key")
	if err != nil || !ok {
		return nil, nil, err
	}
	sudo, ok := bytesOf(key)
	if !ok || len(sudo) != 32 {
		return nil, nil, errors.New("Sudo.Key is not a 32-byte account")
	}
	proxies, ok, err := reader.value(ctx, "Proxy", "Proxies", sudo)
	if err != nil {
		return nil, nil, err
	}
	var delegates []proxyDelegate
	if ok {
		pair, isTuple := proxies.([]any)
		if !isTuple || len(pair) == 0 {
			return nil, nil, errors.New("Proxy.Proxies is not a (definitions, deposit) pair")
		}
		definitions, _ := listOf(pair[0])
		for _, definition := range definitions {
			delegateValue, _ := fieldOf(definition, "delegate")
			delegate, ok := bytesOf(delegateValue)
			if !ok {
				return nil, nil, errors.New("proxy definition has no delegate account")
			}
			kind := ""
			if kindValue, ok := fieldOf(definition, "proxy_type"); ok {
				if selected, ok := kindValue.(*variant); ok {
					kind = selected.name
				}
			}
			found := false
			for index := range delegates {
				if bytes.Equal(delegates[index].account, delegate) {
					delegates[index].kinds = append(delegates[index].kinds, kind)
					found = true
				}
			}
			if !found && !bytes.Equal(delegate, sudo) {
				delegates = append(delegates, proxyDelegate{account: delegate, kinds: []string{kind}})
			}
		}
	}
	return sudo, delegates, nil
}

func setCodeOnly(kinds []string) bool {
	if len(kinds) == 0 {
		return false
	}
	for _, kind := range kinds {
		if kind != "SudoUncheckedSetCode" {
			return false
		}
	}
	return true
}

func (self *watcher) multisigs(ctx context.Context, reader *chainReader, observed *observation, codes *[][]byte) error {
	sudo, delegates, err := self.watchSet(ctx, reader)
	if err != nil {
		return err
	}
	if sudo == nil {
		observed.watched = 0
		return nil
	}
	type watchedAccount struct {
		account []byte
		role    string
		setCode bool
	}
	accounts := []watchedAccount{{account: sudo, role: "sudo"}}
	for _, delegate := range delegates {
		accounts = append(accounts, watchedAccount{account: delegate.account, role: "proxy " + strings.Join(delegate.kinds, ","), setCode: setCodeOnly(delegate.kinds)})
	}
	observed.watched = len(accounts)
	entry, err := reader.registry.entry("Multisig", "Multisigs")
	if err != nil {
		return err
	}
	fetched := 0
	seen := map[string]operationResult{}
	for _, account := range accounts {
		prefix, err := storageKey(entry, account.account)
		if err != nil {
			return err
		}
		keys, err := reader.keys(ctx, prefix)
		if err != nil {
			return err
		}
		raws, err := reader.raws(ctx, keys)
		if err != nil {
			return err
		}
		for position, key := range keys {
			raw := raws[position]
			if raw == nil {
				continue
			}
			operation, err := reader.registry.decode(entry.value, raw)
			if err != nil {
				return fmt.Errorf("decode Multisig.Multisigs: %w", err)
			}
			when, _ := fieldOf(operation, "when")
			heightValue, _ := fieldOf(when, "height")
			indexValue, _ := fieldOf(when, "index")
			height, okHeight := uintOf(heightValue)
			index, okIndex := uintOf(indexValue)
			if !okHeight || !okIndex {
				return errors.New("multisig operation has no timepoint")
			}
			if height+self.settings.WindowBlocks < observed.block {
				continue
			}
			timepoint := fmt.Sprintf("%d/%d", height, index)
			result, ok := self.operations[timepoint]
			if !ok {
				if fetched >= maxOperationFetchesPerPass {
					result = operationResult{class: operationOpaque, reason: "not fetched this pass", retry: true}
				} else {
					fetched += 1
					result, err = self.classify(ctx, reader, height, index)
					if err != nil {
						if ctx.Err() != nil {
							return err
						}
						// Retried next pass; until then it counts as hash-only.
						result = operationResult{class: operationOpaque, reason: "first approval unreadable: " + err.Error(), retry: true}
					}
				}
			}
			if !result.retry {
				seen[timepoint] = result
			}
			callHash := ""
			if len(key) >= 32 {
				callHash = encodeHex(key[len(key)-32:])
			}
			describe := fmt.Sprintf("multisig %s (%s) operation %s first approved at %s", encodeHex(account.account), account.role, callHash, timepoint)
			switch {
			case result.class == operationUpgrade:
				observed.multisig += 1
				*codes = append(*codes, result.codes...)
				observed.details = append(observed.details, describe+" carries an upgrade call")
			case result.class == operationOpaque && account.setCode:
				observed.multisig += 1
				observed.details = append(observed.details, describe+" is hash-only on a SudoUncheckedSetCode delegate ("+result.reason+")")
			case result.class == operationOpaque:
				observed.opaque += 1
				observed.details = append(observed.details, describe+" is hash-only ("+result.reason+")")
			}
		}
	}
	self.operations = seen
	return nil
}

// Classifies the extrinsic at a multisig timepoint, decoded with the runtime
// of its own block when that metadata can still be read.
func (self *watcher) classify(ctx context.Context, reader *chainReader, height uint64, index uint64) (operationResult, error) {
	var blockHash *string
	if err := reader.caller.call(ctx, &blockHash, "chain_getBlockHash", height); err != nil {
		return operationResult{}, err
	}
	if blockHash == nil {
		return operationResult{class: operationOpaque, reason: "its block is unknown"}, nil
	}
	var block struct {
		Block struct {
			Extrinsics []string `json:"extrinsics"`
		} `json:"block"`
	}
	if err := reader.caller.call(ctx, &block, "chain_getBlock", *blockHash); err != nil {
		return operationResult{}, err
	}
	if index >= uint64(len(block.Block.Extrinsics)) {
		return operationResult{class: operationOpaque, reason: "its extrinsic is missing"}, nil
	}
	raw, err := decodeHex(block.Block.Extrinsics[index])
	if err != nil {
		return operationResult{}, err
	}
	decoders := []*registry{}
	var version runtimeVersion
	if err := reader.caller.call(ctx, &version, "state_getRuntimeVersion", *blockHash); err == nil {
		if at, err := self.registryAt(ctx, reader.caller, *blockHash, version.SpecVersion); err == nil {
			decoders = append(decoders, at)
		}
	}
	if len(decoders) == 0 || decoders[0] != reader.registry {
		decoders = append(decoders, reader.registry)
	}
	for _, decoder := range decoders {
		found, err := decoder.decodeExtrinsicCall(raw)
		if err != nil {
			continue
		}
		facts := callFacts{}
		inspect(found, &facts)
		switch {
		case facts.upgrade:
			return operationResult{class: operationUpgrade, codes: facts.codes}, nil
		case facts.hashOnly:
			return operationResult{class: operationOpaque, reason: "approve_as_multi"}, nil
		default:
			return operationResult{class: operationOther}, nil
		}
	}
	if bytes.Contains(raw, zstdRuntimeMagic) {
		return operationResult{class: operationUpgrade, reason: "undecoded, carries runtime code"}, nil
	}
	return operationResult{class: operationOpaque, reason: "undecoded"}, nil
}
