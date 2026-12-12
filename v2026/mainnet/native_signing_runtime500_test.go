// The owner's native signing envelope on runtime 500: its zero-size
// CheckPqBinding joins the reviewed extension list in its one position only.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
)

// Bounded decompression; the exact size, SHA-256 and BLAKE2b-256 pins are
// checked before any interface is interpreted. 499 is Finney's live metadata at
// block 9679903; 500 is the Metadata_metadata of subtensor v500's release Wasm.
func nativeSigningRuntimeTestMetadata(t *testing.T, spec int) *types.Metadata {
	t.Helper()
	pins := map[int]struct {
		size         int
		sha256, hash string
	}{
		499: {413082, "53a8711bef00dc0def175e936b1d75b6f6c17d33dfa15b454d24a0ac75598b22", "0xd1b08ab87bedcdc2e7a17eb582b245db9bc646e9f3f766d8cec9363010e1d23d"},
		500: {433073, "e5af815bf97a3c12d87f6f91adfbe34ec1726128e36b92edadc6bd4bdeae7acd", "0xf6da4ad0270036af9f33d3367ca2ff155bc59d0a593f49e504b7a567e7d11b16"},
	}
	pin := pins[spec]
	encoded, err := os.ReadFile("../crv4/testdata/runtime" + map[int]string{499: "499", 500: "500"}[spec] + "-metadata.scale.gz.base64")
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
	reader.Multistream(false)
	raw, err := io.ReadAll(io.LimitReader(reader, int64(pin.size)+1))
	if err != nil || len(raw) != pin.size || reader.Close() != nil {
		t.Fatalf("runtime%d metadata size %d: %v", spec, len(raw), err)
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != pin.sha256 {
		t.Fatalf("runtime%d metadata SHA-256 differs from its pin", spec)
	}
	metadata, hash, err := nativePinnedMetadata("0x"+hex.EncodeToString(raw), pin.hash)
	if err != nil || hash != pin.hash {
		t.Fatalf("runtime%d metadata BLAKE2b-256 differs from its pin: %s %v", spec, hash, err)
	}
	return metadata
}

// Runtime 500's envelope is runtime 499's with CheckPqBinding, empty both ways,
// before CheckMetadataHash: both Sr25519 and Ed25519 owner signing admit it,
// and 499's 13-extension envelope still signs.
func TestNativeSigningProfileAdmitsRuntime500AndKeepsRuntime499(t *testing.T) {
	for _, spec := range []int{499, 500} {
		metadata := nativeSigningRuntimeTestMetadata(t, spec)
		if err := nativeSigningProfile(metadata); err != nil {
			t.Fatalf("runtime%d Sr25519 owner signing refused: %v", spec, err)
		}
		if err := nativeSigningProfileForSignature(metadata, "Ed25519", 0); err != nil {
			t.Fatalf("runtime%d Ed25519 owner signing refused: %v", spec, err)
		}
		if err := nativeSigningProfileForSignature(metadata, "Ecdsa", 1); err == nil {
			t.Fatalf("runtime%d admitted a signature at another variant's index", spec)
		}
	}
	names := []string{}
	for _, extension := range nativeSigningRuntimeTestMetadata(t, 500).AsMetadataV14.Extrinsic.SignedExtensions {
		names = append(names, string(extension.Identifier))
	}
	if len(names) != 14 || names[12] != "CheckPqBinding" || names[13] != "CheckMetadataHash" {
		t.Fatalf("runtime500's extension list is not the reviewed one: %v", names)
	}
}

// Anything but that exact entry in that position still changes the envelope:
// an unknown or renamed extension, CheckPqBinding first, after
// CheckMetadataHash or twice, with a field or implicit data, or with another
// pallet's empty type.
func TestNativeSigningProfileRefusesAnyOtherExtensionChange(t *testing.T) {
	for _, fault := range []string{"renamed", "unknown-in-499", "first", "after-metadata-hash", "duplicated", "explicit-u32", "implicit-u32", "path"} {
		t.Run(fault, func(t *testing.T) {
			metadata := nativeSigningRuntimeTestMetadata(t, 500)
			if fault == "unknown-in-499" {
				metadata = nativeSigningRuntimeTestMetadata(t, 499)
			}
			list := slices.Clone(metadata.AsMetadataV14.Extrinsic.SignedExtensions)
			spec := list[1]
			switch fault {
			case "renamed":
				list[12].Identifier = "CheckPqBindingV2"
			case "unknown-in-499":
				unknown := list[8] // SudoTransactionExtension: empty both ways, another name
				unknown.Identifier = "CheckSomethingElse"
				list = slices.Insert(list, 12, unknown)
			case "first":
				binding := list[12]
				list = append([]types.SignedExtensionMetadataV14{binding}, slices.Delete(list, 12, 13)...)
			case "after-metadata-hash":
				list[12], list[13] = list[13], list[12]
			case "duplicated":
				list = slices.Insert(list, 12, list[12])
			case "explicit-u32":
				list[12].Type = spec.AdditionalSigned
			case "implicit-u32":
				list[12].AdditionalSigned = spec.AdditionalSigned
			case "path":
				list[12].Type = list[6].Type // CheckWeight: empty, but frame_system's type
			}
			metadata.AsMetadataV14.Extrinsic.SignedExtensions = list
			for _, signature := range []struct {
				variant string
				index   uint8
			}{{"Sr25519", 1}, {"Ed25519", 0}} {
				if err := nativeSigningProfileForSignature(metadata, signature.variant, signature.index); err == nil {
					t.Fatalf("%s extension list admitted for %s owner signing", fault, signature.variant)
				}
			}
		})
	}
}
