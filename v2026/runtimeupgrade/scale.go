package runtimeupgrade

// A small SCALE decoder driven by the runtime's own V14 type registry. It
// decodes storage values and extrinsics into plain values, and every value of
// the outer RuntimeCall type into a call node, so a nested call (Sudo, Proxy,
// Utility, Multisig, Scheduler wrappers) is found by its pallet and call names
// at any depth. Nothing here hard-codes a pallet or call index.

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
)

// Nesting bound for one decode; real calls nest a handful of levels.
const maxDecodeDepth = 96

type field struct {
	name  string
	value any
}

type composite struct {
	fields []field
}

type variant struct {
	name   string
	index  uint8
	fields []field
}

// A RuntimeCall value: the pallet's variant name and the call's.
type call struct {
	pallet string
	name   string
	args   []field
}

type storageEntry struct {
	prefix  string
	name    string
	hashers []types.StorageHasherV10
	value   int64
}

type registry struct {
	types     map[int64]*types.Si1Type
	call      int64
	address   int64
	signature int64
	extra     int64
	storage   map[[2]string]storageEntry
}

func typeID(id types.Si1LookupTypeID) int64 {
	return id.Int64()
}

func newRegistry(metadata *types.Metadata) (*registry, error) {
	if metadata == nil || metadata.Version != 14 {
		return nil, errors.New("runtime metadata is not version 14")
	}
	v14 := &metadata.AsMetadataV14
	self := &registry{types: map[int64]*types.Si1Type{}, call: -1, address: -1, signature: -1, extra: -1, storage: map[[2]string]storageEntry{}}
	for index := range v14.Lookup.Types {
		portable := &v14.Lookup.Types[index]
		self.types[typeID(portable.ID)] = &portable.Type
	}
	extrinsic := self.types[typeID(v14.Extrinsic.Type)]
	if extrinsic == nil {
		return nil, errors.New("runtime metadata has no extrinsic type")
	}
	for _, param := range extrinsic.Params {
		if !param.HasType {
			continue
		}
		switch string(param.Name) {
		case "Call":
			self.call = typeID(param.Type)
		case "Address":
			self.address = typeID(param.Type)
		case "Signature":
			self.signature = typeID(param.Type)
		case "Extra", "Extension":
			self.extra = typeID(param.Type)
		}
	}
	if self.call < 0 || self.types[self.call] == nil || !self.types[self.call].Def.IsVariant {
		return nil, errors.New("runtime metadata has no RuntimeCall variant type")
	}
	for _, pallet := range v14.Pallets {
		if !pallet.HasStorage {
			continue
		}
		for _, item := range pallet.Storage.Items {
			entry := storageEntry{prefix: string(pallet.Storage.Prefix), name: string(item.Name)}
			if item.Type.IsMap {
				entry.hashers = item.Type.AsMap.Hashers
				entry.value = typeID(item.Type.AsMap.Value)
			} else {
				entry.value = typeID(item.Type.AsPlainType)
			}
			self.storage[[2]string{string(pallet.Name), string(item.Name)}] = entry
		}
	}
	return self, nil
}

func (self *registry) entry(pallet string, item string) (storageEntry, error) {
	entry, ok := self.storage[[2]string{pallet, item}]
	if !ok {
		return storageEntry{}, fmt.Errorf("runtime has no storage %s.%s", pallet, item)
	}
	return entry, nil
}

// Decodes exactly one value of the type; trailing bytes are an error.
func (self *registry) decode(id int64, data []byte) (any, error) {
	decoder := &decoder{registry: self, data: data}
	value, err := decoder.value(id)
	if err != nil {
		return nil, err
	}
	if decoder.position != len(data) {
		return nil, fmt.Errorf("%d trailing bytes after the value", len(data)-decoder.position)
	}
	return value, nil
}

// Decodes bytes that hold exactly one encoded RuntimeCall.
func (self *registry) decodeCall(data []byte) (*call, error) {
	value, err := self.decode(self.call, data)
	if err != nil {
		return nil, err
	}
	return value.(*call), nil
}

// Decodes one block extrinsic (with its length prefix) and returns its call.
// Signed and bare extrinsics of versions 4 and 5 are read.
func (self *registry) decodeExtrinsicCall(data []byte) (*call, error) {
	decoder := &decoder{registry: self, data: data}
	length, err := decoder.compactLength()
	if err != nil {
		return nil, err
	}
	if length != uint64(len(data)-decoder.position) {
		return nil, errors.New("extrinsic length prefix does not match its bytes")
	}
	version, err := decoder.byte()
	if err != nil {
		return nil, err
	}
	switch {
	case version == 0x84:
		if self.address < 0 || self.signature < 0 || self.extra < 0 {
			return nil, errors.New("runtime metadata does not name the signed extrinsic types")
		}
		for _, id := range []int64{self.address, self.signature, self.extra} {
			if _, err := decoder.value(id); err != nil {
				return nil, fmt.Errorf("signed extrinsic: %w", err)
			}
		}
	case version == 0x04 || version == 0x05:
	case version == 0x45:
		if self.extra < 0 {
			return nil, errors.New("runtime metadata does not name the extension type")
		}
		// The extension version byte, then the extensions.
		if _, err := decoder.byte(); err != nil {
			return nil, err
		}
		if _, err := decoder.value(self.extra); err != nil {
			return nil, fmt.Errorf("general extrinsic: %w", err)
		}
	default:
		return nil, fmt.Errorf("extrinsic version byte 0x%02x is not supported", version)
	}
	value, err := decoder.value(self.call)
	if err != nil {
		return nil, err
	}
	if decoder.position != len(data) {
		return nil, fmt.Errorf("%d trailing bytes after the extrinsic call", len(data)-decoder.position)
	}
	return value.(*call), nil
}

type decoder struct {
	registry *registry
	data     []byte
	position int
	depth    int
}

var errShort = errors.New("value is longer than its bytes")

func (self *decoder) remaining() int {
	return len(self.data) - self.position
}

func (self *decoder) take(n uint64) ([]byte, error) {
	if n > uint64(self.remaining()) {
		return nil, errShort
	}
	out := self.data[self.position : self.position+int(n)]
	self.position += int(n)
	return out, nil
}

func (self *decoder) byte() (uint8, error) {
	out, err := self.take(1)
	if err != nil {
		return 0, err
	}
	return out[0], nil
}

func (self *decoder) compact() (*big.Int, error) {
	first, err := self.byte()
	if err != nil {
		return nil, err
	}
	switch first & 3 {
	case 0:
		return big.NewInt(int64(first >> 2)), nil
	case 1:
		next, err := self.take(1)
		if err != nil {
			return nil, err
		}
		return big.NewInt(int64((uint64(first) | uint64(next[0])<<8) >> 2)), nil
	case 2:
		next, err := self.take(3)
		if err != nil {
			return nil, err
		}
		value := uint64(first) | uint64(next[0])<<8 | uint64(next[1])<<16 | uint64(next[2])<<24
		return new(big.Int).SetUint64(value >> 2), nil
	default:
		size := uint64(first>>2) + 4
		raw, err := self.take(size)
		if err != nil {
			return nil, err
		}
		return littleEndian(raw), nil
	}
}

func (self *decoder) compactLength() (uint64, error) {
	value, err := self.compact()
	if err != nil {
		return 0, err
	}
	if !value.IsUint64() || value.Uint64() > uint64(self.remaining()) {
		return 0, errShort
	}
	return value.Uint64(), nil
}

func littleEndian(raw []byte) *big.Int {
	reversed := make([]byte, len(raw))
	for index, value := range raw {
		reversed[len(raw)-1-index] = value
	}
	return new(big.Int).SetBytes(reversed)
}

func (self *decoder) isByte(id int64) bool {
	element := self.registry.types[id]
	return element != nil && element.Def.IsPrimitive && element.Def.Primitive.Si0TypeDefPrimitive == types.IsU8
}

func (self *decoder) value(id int64) (any, error) {
	self.depth += 1
	defer func() { self.depth -= 1 }()
	if self.depth > maxDecodeDepth {
		return nil, errors.New("value nests too deeply")
	}
	if id == self.registry.call {
		return self.call()
	}
	described := self.registry.types[id]
	if described == nil {
		return nil, fmt.Errorf("type %d is not in the registry", id)
	}
	definition := described.Def
	switch {
	case definition.IsComposite:
		fields, err := self.fields(definition.Composite.Fields)
		if err != nil {
			return nil, err
		}
		return &composite{fields: fields}, nil
	case definition.IsVariant:
		index, err := self.byte()
		if err != nil {
			return nil, err
		}
		for _, candidate := range definition.Variant.Variants {
			if uint8(candidate.Index) == index {
				fields, err := self.fields(candidate.Fields)
				if err != nil {
					return nil, err
				}
				return &variant{name: string(candidate.Name), index: index, fields: fields}, nil
			}
		}
		return nil, fmt.Errorf("type %d has no variant %d", id, index)
	case definition.IsSequence:
		length, err := self.compactLength()
		if err != nil {
			return nil, err
		}
		return self.elements(typeID(definition.Sequence.Type), length)
	case definition.IsArray:
		return self.elements(typeID(definition.Array.Type), uint64(definition.Array.Len))
	case definition.IsTuple:
		values := make([]any, 0, len(definition.Tuple))
		for _, element := range definition.Tuple {
			value, err := self.value(typeID(element))
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		return values, nil
	case definition.IsPrimitive:
		return self.primitive(definition.Primitive.Si0TypeDefPrimitive)
	case definition.IsCompact:
		return self.compact()
	case definition.IsBitSequence:
		bits, err := self.compact()
		if err != nil {
			return nil, err
		}
		store := self.registry.types[typeID(definition.BitSequence.BitStoreType)]
		width := uint64(1)
		if store != nil && store.Def.IsPrimitive {
			switch store.Def.Primitive.Si0TypeDefPrimitive {
			case types.IsU16:
				width = 2
			case types.IsU32:
				width = 4
			case types.IsU64:
				width = 8
			}
		}
		if !bits.IsUint64() {
			return nil, errShort
		}
		words := (bits.Uint64() + 8*width - 1) / (8 * width)
		return self.take(words * width)
	default:
		return nil, fmt.Errorf("type %d has an unsupported definition", id)
	}
}

func (self *decoder) fields(described []types.Si1Field) ([]field, error) {
	fields := make([]field, 0, len(described))
	for _, item := range described {
		value, err := self.value(typeID(item.Type))
		if err != nil {
			return nil, err
		}
		name := ""
		if item.HasName {
			name = string(item.Name)
		}
		fields = append(fields, field{name: name, value: value})
	}
	return fields, nil
}

// Byte sequences and arrays decode to []byte; others to []any. A sequence may
// not claim more elements than it has bytes left.
func (self *decoder) elements(element int64, length uint64) (any, error) {
	if self.isByte(element) {
		return self.take(length)
	}
	if length > uint64(self.remaining()) {
		return nil, errShort
	}
	values := make([]any, 0, length)
	for range length {
		value, err := self.value(element)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func (self *decoder) primitive(kind types.Si0TypeDefPrimitive) (any, error) {
	size := map[types.Si0TypeDefPrimitive]uint64{
		types.IsBool: 1, types.IsChar: 4, types.IsU8: 1, types.IsU16: 2, types.IsU32: 4, types.IsU64: 8, types.IsU128: 16, types.IsU256: 32,
		types.IsI8: 1, types.IsI16: 2, types.IsI32: 4, types.IsI64: 8, types.IsI128: 16, types.IsI256: 32,
	}
	if kind == types.IsStr {
		length, err := self.compactLength()
		if err != nil {
			return nil, err
		}
		raw, err := self.take(length)
		return string(raw), err
	}
	width, ok := size[kind]
	if !ok {
		return nil, fmt.Errorf("primitive %d is not supported", kind)
	}
	raw, err := self.take(width)
	if err != nil {
		return nil, err
	}
	if kind == types.IsBool {
		if raw[0] > 1 {
			return nil, errors.New("bool is neither 0 nor 1")
		}
		return raw[0] == 1, nil
	}
	value := littleEndian(raw)
	if width <= 8 && kind >= types.IsU8 && kind <= types.IsU64 || kind == types.IsChar {
		return value.Uint64(), nil
	}
	return value, nil
}

// A RuntimeCall: the pallet variant's single field is the pallet's call enum.
func (self *decoder) call() (any, error) {
	index, err := self.byte()
	if err != nil {
		return nil, err
	}
	for _, pallet := range self.registry.types[self.registry.call].Def.Variant.Variants {
		if uint8(pallet.Index) != index {
			continue
		}
		if len(pallet.Fields) != 1 {
			return nil, fmt.Errorf("RuntimeCall variant %s has %d fields", pallet.Name, len(pallet.Fields))
		}
		inner, err := self.value(typeID(pallet.Fields[0].Type))
		if err != nil {
			return nil, err
		}
		selected, ok := inner.(*variant)
		if !ok {
			return nil, fmt.Errorf("pallet %s calls are not a variant", pallet.Name)
		}
		return &call{pallet: string(pallet.Name), name: selected.name, args: selected.fields}, nil
	}
	return nil, fmt.Errorf("RuntimeCall has no pallet %d", index)
}

// The named field of a composite or variant value.
func fieldOf(value any, name string) (any, bool) {
	var fields []field
	switch typed := value.(type) {
	case *composite:
		fields = typed.fields
	case *variant:
		fields = typed.fields
	case *call:
		fields = typed.args
	}
	for _, item := range fields {
		if item.name == name {
			return item.value, true
		}
	}
	return nil, false
}

// Bytes through single-field wrappers (AccountId32, H256, BoundedVec<u8>).
func bytesOf(value any) ([]byte, bool) {
	for range maxDecodeDepth {
		switch typed := value.(type) {
		case []byte:
			return typed, true
		case *composite:
			if len(typed.fields) != 1 {
				return nil, false
			}
			value = typed.fields[0].value
		default:
			return nil, false
		}
	}
	return nil, false
}

// Elements through single-field wrappers (BoundedVec<T>, WeakBoundedVec<T>).
func listOf(value any) ([]any, bool) {
	for range maxDecodeDepth {
		switch typed := value.(type) {
		case []any:
			return typed, true
		case *composite:
			if len(typed.fields) != 1 {
				return nil, false
			}
			value = typed.fields[0].value
		default:
			return nil, false
		}
	}
	return nil, false
}

func uintOf(value any) (uint64, bool) {
	for range maxDecodeDepth {
		switch typed := value.(type) {
		case uint64:
			return typed, true
		case *big.Int:
			if !typed.IsUint64() {
				return 0, false
			}
			return typed.Uint64(), true
		case *composite:
			if len(typed.fields) != 1 {
				return 0, false
			}
			value = typed.fields[0].value
		default:
			return 0, false
		}
	}
	return 0, false
}

// The value inside Some, or false for None and anything else.
func someOf(value any) (any, bool) {
	selected, ok := value.(*variant)
	if !ok || selected.name != "Some" || len(selected.fields) != 1 {
		return nil, false
	}
	return selected.fields[0].value, true
}
