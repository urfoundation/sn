package runtimeupgrade

// The spec of a runtime carried in a set_code call, read from the Wasm's
// runtime_version custom section without running anything. Runtime code is
// usually zstd-compressed behind Substrate's 8-byte magic.

import (
	"bytes"
	"errors"
	"io"

	"github.com/klauspost/compress/zstd"
)

var zstdRuntimeMagic = []byte{0x52, 0xbc, 0x53, 0x76, 0x46, 0xdb, 0x8e, 0x05}
var wasmMagic = []byte{0x00, 0x61, 0x73, 0x6d}

// Substrate's own bomb limit for decompressed runtime code.
const maxRuntimeCodeBytes = 64 << 20

type runtimeIdentity struct {
	specName    string
	specVersion uint32
}

func isRuntimeCode(code []byte) bool {
	return bytes.HasPrefix(code, zstdRuntimeMagic) || bytes.HasPrefix(code, wasmMagic)
}

func runtimeIdentityOfCode(code []byte) (runtimeIdentity, error) {
	wasm := code
	if bytes.HasPrefix(code, zstdRuntimeMagic) {
		reader, err := zstd.NewReader(bytes.NewReader(code[len(zstdRuntimeMagic):]), zstd.WithDecoderMaxMemory(maxRuntimeCodeBytes), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return runtimeIdentity{}, err
		}
		defer reader.Close()
		wasm, err = io.ReadAll(io.LimitReader(reader, maxRuntimeCodeBytes+1))
		if err != nil {
			return runtimeIdentity{}, err
		}
		if len(wasm) > maxRuntimeCodeBytes {
			return runtimeIdentity{}, errors.New("runtime code decompresses past its bound")
		}
	}
	section, err := wasmCustomSection(wasm, "runtime_version")
	if err != nil {
		return runtimeIdentity{}, err
	}
	// RuntimeVersion: spec_name, impl_name (SCALE strings), authoring_version,
	// spec_version (u32), ...
	decoder := &decoder{data: section}
	var names [2]string
	for index := range names {
		length, err := decoder.compactLength()
		if err != nil {
			return runtimeIdentity{}, err
		}
		raw, err := decoder.take(length)
		if err != nil {
			return runtimeIdentity{}, err
		}
		names[index] = string(raw)
	}
	raw, err := decoder.take(8)
	if err != nil {
		return runtimeIdentity{}, err
	}
	spec := uint32(raw[4]) | uint32(raw[5])<<8 | uint32(raw[6])<<16 | uint32(raw[7])<<24
	return runtimeIdentity{specName: names[0], specVersion: spec}, nil
}

func wasmCustomSection(wasm []byte, name string) ([]byte, error) {
	if len(wasm) < 8 || !bytes.HasPrefix(wasm, wasmMagic) {
		return nil, errors.New("runtime code is not a Wasm module")
	}
	position := 8
	for position < len(wasm) {
		id := wasm[position]
		position += 1
		size, read, err := leb128(wasm[position:])
		if err != nil {
			return nil, err
		}
		position += read
		if size > uint64(len(wasm)-position) {
			return nil, errors.New("wasm section is longer than the module")
		}
		payload := wasm[position : position+int(size)]
		position += int(size)
		if id != 0 {
			continue
		}
		length, read, err := leb128(payload)
		if err != nil || length > uint64(len(payload)-read) {
			return nil, errors.New("wasm custom section name is malformed")
		}
		if string(payload[read:read+int(length)]) == name {
			return payload[read+int(length):], nil
		}
	}
	return nil, errors.New("wasm has no " + name + " section")
}

func leb128(data []byte) (uint64, int, error) {
	value := uint64(0)
	for index := 0; index < len(data) && index < 10; index++ {
		value |= uint64(data[index]&0x7f) << (7 * index)
		if data[index]&0x80 == 0 {
			return value, index + 1, nil
		}
	}
	return 0, 0, errors.New("leb128 value is malformed")
}
