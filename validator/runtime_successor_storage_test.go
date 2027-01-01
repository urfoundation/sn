// Captured mainnet metadata exercises the production successor storage gate;
// it grants no runtime authority by itself.
package validator

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/urfoundation/sn/crv4"
)

// One bounded gzip member of a crv4 fixture, matched by size and both digests.
func runtimeSuccessorStorageTestMetadata(t *testing.T, name string, size int, sha256Hex string, metadataHash string) *types.Metadata {
	t.Helper()
	encoded, err := os.ReadFile(filepath.Join("..", "crv4", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	input := bytes.NewReader(compressed)
	reader, err := gzip.NewReader(input)
	if err != nil {
		t.Fatal(err)
	}
	reader.Multistream(false)
	raw, readErr := io.ReadAll(io.LimitReader(reader, int64(size)+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != size || input.Len() != 0 {
		t.Fatalf("bounded %s member differs: read=%v close=%v bytes=%d trailing=%d", name, readErr, closeErr, len(raw), input.Len())
	}
	if digest := sha256.Sum256(raw); hex.EncodeToString(digest[:]) != sha256Hex {
		t.Fatalf("%s SHA256 differs", name)
	}
	metadata, hash, err := crv4.DecodeRuntimeMetadata(fmt.Sprintf("0x%x", raw))
	if err != nil || hash != metadataHash {
		t.Fatalf("%s normal metadata decoder/pin: %v %s", name, err, hash)
	}
	return metadata
}

// A successor is admitted only if the owner census, eligibility and treasury
// custody storage it decodes keep their shapes. Runtime488 passed this in
// production on 2026-11-06; runtime490 (2026-11-10), runtime491 (2026-11-16),
// runtime492 (2026-11-19), runtime493 (2026-11-20), runtime494 (2026-11-23, transaction version 2), runtime495
// (2026-11-24, transaction version 2), runtime497 (2026-11-25, transaction version 2), runtime498 (proposed
// 2026-12-02, SubnetInfoRuntimeApi version 4), runtime499 (2026-12-08, SubnetInfoRuntimeApi version 4), runtime500
// (proposed 2026-12-09, transaction version 3, never enacted), runtime501 (2026-12-10, transaction version 3) and
// runtime502 (2026-12-10, transaction version 3) and the pre-admitted runtime504, runtime503 and runtime505 (their CI
// try-runtime builds), the enacted runtime506 and runtime507 (2026-12-15), runtime508 (2026-12-16) and runtime509 (2026-12-18) and the proposed runtime600 (2026-12-18) and the enacted runtime601 (2026-12-21) and the proposed runtime602 (2026-12-22) and the enacted runtime603 (2026-12-27) and runtime604 (2026-12-29) must pass it too, as must the pre-admitted runtime605, runtime606 and runtime607, and runtime608, or the reviewed API tuple alone would
// still leave the validator refusing them.
func TestReviewedRuntimeSuccessorsKeepProductionStorage(t *testing.T) {
	for _, runtime := range []struct {
		name, sha256, hash string
		size               int
	}{
		{name: "runtime488-metadata.scale.gz.base64", size: 392151, sha256: "66804d7b7f326f3285f900a1533df30c17ffa1d2855a5c3f3559ae05471446b7", hash: "0x9ae276aa9166d8d4c72deb8d14e802df2171df3c3232198bbff65d5fe205e0ca"},
		{name: "runtime490-metadata.scale.gz.base64", size: 395984, sha256: "6c1f9314e97e88d9ec4ffbdc1e2f7335e86c2b41bf27e726bef5bd3fa5305401", hash: "0x58fd4d5d2a68ee7d6491c98979127b3ecedd54c7fbc0fd6a04794bade14458d3"},
		{name: "runtime491-metadata.scale.gz.base64", size: 395751, sha256: "5e7d5b553f5fd70d2fa6e53a529f28c811e8c23686ccae45975bcfeb053df137", hash: "0xae0df84c73d0dd04ebcab7d184a228b9e49d9817fa127f2203c627afe29d24a0"},
		{name: "runtime492-metadata.scale.gz.base64", size: 395745, sha256: "ca6174da65c56320bc449b0c1c98d6202c65339c40955eebcc914538a27bb878", hash: "0xc132138eacebe032e0871d2a2cbd75abad88d19a2bf8640205e268206d6d0cd0"},
		{name: "runtime493-metadata.scale.gz.base64", size: 395608, sha256: "4ed0c6997e668a995c9dc4ea4c8d587d1625c193fc3361a7781e49156a8db9df", hash: "0x25137f5e9ee03a4fbf1d6eade4bafb8e65a72a1f94a68526d495e3c944c1ed04"},
		{name: "runtime494-metadata.scale.gz.base64", size: 406936, sha256: "a2f8737e3b8acdf7bffbd764c587c5696e7bec9b2453be8d69bcc990306bf093", hash: "0x5378d4cbeebda6a70798f94f6c7ba6a10551bb54ff3506d96902e8b0cac12d3a"},
		{name: "runtime495-metadata.scale.gz.base64", size: 409264, sha256: "cfebbb78baf01a47a9b0bbd97888b46d07a593594f65ca7df231fa9b1b097343", hash: "0x15e58ecd5d479b0aff4e811f8e108db7b97715c288fe67c7d6fe659708f40ed6"},
		{name: "runtime497-metadata.scale.gz.base64", size: 409264, sha256: "d54cab26911b8c2d840b5bc0534945e43d43cf7be23266d5100f9c0c64ecdd4e", hash: "0x9a042e5c8bb2864af87d97cfa6739ad4d3d1a852de901df51e6a8d843bc76451"},
		{name: "runtime498-metadata.scale.gz.base64", size: 412195, sha256: "119aa43beb044dd758daf0630d8d301ab266170b2ae3d558b46f24e2cb16c8c6", hash: "0xe3648787aefc118777ec623e31f42709a28eb9542d839026042f93067bab23eb"},
		{name: "runtime499-metadata.scale.gz.base64", size: 413082, sha256: "53a8711bef00dc0def175e936b1d75b6f6c17d33dfa15b454d24a0ac75598b22", hash: "0xd1b08ab87bedcdc2e7a17eb582b245db9bc646e9f3f766d8cec9363010e1d23d"},
		{name: "runtime500-metadata.scale.gz.base64", size: 433073, sha256: "e5af815bf97a3c12d87f6f91adfbe34ec1726128e36b92edadc6bd4bdeae7acd", hash: "0xf6da4ad0270036af9f33d3367ca2ff155bc59d0a593f49e504b7a567e7d11b16"},
		{name: "runtime501-metadata.scale.gz.base64", size: 433073, sha256: "a06f730e1a78a677d3ade5ff4f88044078869bc3c8fe62410f6780c26642dc5b", hash: "0x8321ebac97880dd8c0dea6857b109ed1d63b79476e1858c3f6f781842f94e394"},
		{name: "runtime502-metadata.scale.gz.base64", size: 433277, sha256: "df0562612bef33d6f1351366781be4868cd01b9182cac785d218f0aefa16263a", hash: "0x350d1a364cf005b648672589ec38b2e458d5131352a6012823a2cbe812b87b8c"},
		{name: "runtime504-metadata.scale.gz.base64", size: 455830, sha256: "228188cdb9e3b0a717ee81497356da5999a4891911404545a4a5f31f6e0651f7", hash: "0xc1f3e3ad750718de802b53fabad2593b0505852b7d1f3da8930c6855e36ad351"},
		{name: "runtime503-metadata.scale.gz.base64", size: 456034, sha256: "a70fd7774b1c15f0b0d30942d7385a0d63ec2a50f6a9fdd0dd0ea6f55ef9e873", hash: "0xf6cf6d43411d1b5fc712032fdc7b0f906287a8e0375976b1f4b7584908bf0da7"},
		{name: "runtime505-metadata.scale.gz.base64", size: 457367, sha256: "06f99761970130ed8c2151fa086faa5b28b91723eb5c79f4f08d687c0f3e3a8e", hash: "0x13862652057d61ff4e6ce696a305499fc03cd95381fbfd0140928ea0d3ebacf7"},
		{name: "runtime506-metadata.scale.gz.base64", size: 463436, sha256: "53e1aa8e72b19cb981abc3be489582dd43f0a94cae7dfd38e325257868a445f8", hash: "0xa9a1a67f7bc5d7a90f0999a6c06a268046251894a6e3e362c10fa746992b2a93"},
		{name: "runtime507-metadata.scale.gz.base64", size: 463436, sha256: "c2d1e3162972ef9b28f507e528acb9649562a268da70039ca5c28bbf58e2c601", hash: "0x469b900de52f96b02e2fc5dadd916b47ecc5a81f0899b53174bc44d78d25c9c2"},
		{name: "runtime508-metadata.scale.gz.base64", size: 471040, sha256: "c2a196289e8a289a9880fffdd0144900b7dcd28a80d6c9d4ba1808265de4d528", hash: "0x5253853b337fc30e062230bf54164a1f7cc5eb66fbfe9a233ab9de5b1484be7e"},
		{name: "runtime509-metadata.scale.gz.base64", size: 476583, sha256: "1023f28c13fdfbc49e0915370274fa1f281f7247a83823b8ef5f7d4a90843331", hash: "0x5190377fd31c7a8f571c534dcdc58f43e909f9ee5e14fad426f27972df25e74d"},
		{name: "runtime600-metadata.scale.gz.base64", size: 476583, sha256: "92f6e8738897bd3b42f9d01e0770b5226f9ec4fc1715a8c5d68ea94ece89a617", hash: "0xa87deddd1793cc9cb8b3504b8ad3f666fb0087e4a72ef2cfc6cd04efc7f4c007"},
		{name: "runtime601-metadata.scale.gz.base64", size: 481450, sha256: "14b4e77b8c5ec62faaf27094be712c1155a7c873948224c0b02bb29de8299f38", hash: "0x82e263dbf194cfd26c721d3c8bcfb679a45bc0336327a7250bdfec032ed6e845"},
		{name: "runtime602-metadata.scale.gz.base64", size: 482225, sha256: "1a87f146eeb735446e1632a255e74362c59caac6d2847d4172cbd23e4efaba3c", hash: "0x91e643d761e7fc334835c86a11870cd6c70d499fec1831678d548e5214526965"},
		{name: "runtime603-metadata.scale.gz.base64", size: 482814, sha256: "75bb981e8afb78b52ffcec4f84d828bc133882186b834f84dc396900eadcb021", hash: "0xa1c6b29cc703ecf085d310333354883d37d3b513ca665fa08abf6d085243fec3"},
		{name: "runtime604-metadata.scale.gz.base64", size: 484073, sha256: "09921d7e14ab01442ab71fb6292fcf01df1db910bf6e9b43e2f704e12d6b3432", hash: "0x9712e9fb77f3f698741ff9375618b8c902249ec74148cd7b08e9944e309a5e29"},
		{name: "runtime605-metadata.scale.gz.base64", size: 484690, sha256: "9ca0d2a8fe1d1cca3463557050b27109e74bfe2ff7bf3b066c8b6a541665c22a", hash: "0x8a349169be817b6ccb06248b4a7affaa541a8c5e4188c51997aca031eb336baf"},
		{name: "runtime606-metadata.scale.gz.base64", size: 484073, sha256: "08f2ecb5202fbe976600ad95ded4c7bf49a17f0461cc1e6532a085a4d22785b0", hash: "0xe4ebdb0bd87b34fce89d83c8af78e548b4473048f230821b9b1013c1c15ed019"},
		{name: "runtime607-metadata.scale.gz.base64", size: 484073, sha256: "3b5f119e834e38f011bdff2c869d4104969ab871b769bff419cc48ae027c9d31", hash: "0xb839b6c415f7e28855b4c354aab020e3cc7ba51c0ff90b0fb8a054298364e89f"},
		{name: "runtime608-metadata.scale.gz.base64", size: 484073, sha256: "e035213ff33b18e9e7c75f3f02536cdb8a2294211e029359e2caee4841f323d7", hash: "0x867b7291719398975ac7942911a3b041b8bb4e1efb1da56d450a1d303ffe18d9"},
	} {
		t.Run(runtime.name, func(t *testing.T) {
			metadata := runtimeSuccessorStorageTestMetadata(t, runtime.name, runtime.size, runtime.sha256, runtime.hash)
			for _, treasury := range []bool{false, true} {
				if err := validateReleaseRuntimeSuccessorStorage(metadata, treasury); err != nil {
					t.Fatalf("successor storage (treasury=%v) refused: %v", treasury, err)
				}
			}
		})
	}
}
