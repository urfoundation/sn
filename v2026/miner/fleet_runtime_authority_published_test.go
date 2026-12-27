package miner

// The documents in mainnet/fleet-runtime-authority are what an operator passes
// to provider fleet, so each must load through the provider's own loader for
// the mainnet fleet scope: a draft whose review digest is still a placeholder,
// or a malformed catalog, never sits there. A file's name says which runtimes
// it holds, and a catalog entry for a runtime that also has its own document
// restates that document exactly.
import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docopt/docopt-go"
	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/protocol"
)

func TestPublishedFleetRuntimeAuthorityDocumentsLoad(t *testing.T) {
	mainnet := &protocol.FleetManifest{ChainID: 964, Netuid: 25, Coordinator: [20]byte(common.HexToAddress("0xC18925925E2B7bb9059b7d696b8c92762AE86406"))}
	paths, err := filepath.Glob(filepath.Join("..", "mainnet", "fleet-runtime-authority", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatal("no published fleet runtime authority documents", err)
	}
	single := map[crv4.RuntimeVersionIdentity]*fleetMainnetRuntimeAuthority{}
	catalogs := map[string]*fleetMainnetRuntimeAuthority{}
	for _, path := range paths {
		name := filepath.Base(path)
		absolute, err := filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(absolute)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		opts := docopt.Opts{"--mainnet-runtime-authority": absolute, "--mainnet-runtime-authority-sha256": hex.EncodeToString(digest[:])}
		authority, err := loadFleetMainnetRuntimeAuthority(opts, mainnet)
		if err != nil {
			t.Errorf("%s is not a reviewed mainnet fleet runtime authority: %v", name, err)
			continue
		}
		want := fmt.Sprintf("runtime-%d.json", authority.RuntimeVersion.SpecVersion)
		if authority.Schema == fleetRuntimeCatalogSchema {
			specs := []string{}
			for _, entry := range authority.RuntimeCatalog {
				specs = append(specs, fmt.Sprint(entry.RuntimeVersion.SpecVersion))
			}
			want = "catalog-" + strings.Join(specs, "-") + ".json"
			catalogs[name] = authority
		} else {
			single[authority.RuntimeVersion] = authority
		}
		if name != want {
			t.Errorf("%s should be named %s for the runtimes it holds", name, want)
		}
	}
	for name, catalog := range catalogs {
		for _, entry := range catalog.RuntimeCatalog {
			document, found := single[entry.RuntimeVersion]
			if !found {
				continue
			}
			if entry.RuntimeSourceCommit != document.RuntimeSourceCommit || entry.RuntimeReviewSha256 != document.RuntimeReviewSha256 || entry.identity() != document.artifactIdentity() ||
				catalog.NativeChain != document.NativeChain || catalog.GenesisHash != document.GenesisHash || catalog.Coordinator != document.Coordinator {
				t.Errorf("%s's runtime %d entry differs from runtime-%d.json", name, entry.RuntimeVersion.SpecVersion, entry.RuntimeVersion.SpecVersion)
			}
		}
	}
}
