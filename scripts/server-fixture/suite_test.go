// The complete suite uses real generated resources and the checked-in manifest;
// mutations use only synthetic source trees and never an ambient vault.
package main

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	clientconnect "github.com/urnetwork/connect"
	serverpkg "github.com/urnetwork/server"
	servercontroller "github.com/urnetwork/server/controller"
	servermodel "github.com/urnetwork/server/model"
	serveroauth "github.com/urnetwork/server/oauth"
	serversession "github.com/urnetwork/server/session"
	"gopkg.in/yaml.v3"
)

// Only the frozen source resource contract is shared with the real adapter.
func suiteFixtureServerSource(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	server, err := filepath.EvalSymlinks(filepath.Join(cwd, "..", "..", "..", "server"))
	if err != nil {
		t.Fatal(err)
	}
	return server
}

// An independently located real manifest combines with a synthetic tls contract
// for destructive input controls. No host or captured certificate is copied.
func suiteFixtureTestInputs(t *testing.T) (string, string) {
	t.Helper()
	parent, server := fixtureTestInputs(t)
	manifest, err := readSuiteFixtureSource(suiteFixtureServerSource(t), "local/suite-resource-manifest.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(server, "local", "suite-resource-manifest.txt"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	contract := "test_env_tls_tree_complete() {\n    for host_name in fixture.example connect.fixture.example; do\n        :\n    done\n}\n"
	if err := os.WriteFile(filepath.Join(server, "test-env.sh"), []byte(contract), 0600); err != nil {
		t.Fatal(err)
	}
	return parent, server
}

// This is the original failure boundary: every upstream required file/tree is
// materialized without linking the unavailable workspace vault or local data.
func TestServerFixtureSuiteSatisfiesActualResourceCensus(t *testing.T) {
	parent, _ := fixtureTestInputs(t)
	server := suiteFixtureServerSource(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := readSuiteFixtureSource(server, "local/suite-resource-manifest.txt")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(string(manifest)), "\n")[1:] {
		kind, name, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatal("actual manifest framing differs")
		}
		if kind == "vault_tree" {
			kind = "vault"
		}
		info, err := os.Lstat(filepath.Join(report.Workspace, kind, filepath.FromSlash(name)))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("required physical %s: %v", line, err)
		}
		count++
	}
	// the sidecar's evaluator key pair and main's idempotency pepper each add
	// one resource to the base census of 28
	wantCount := 30
	if strings.Contains(string(manifest), "\nvault=ipinfo.yml\n") {
		wantCount = 32
	}
	// a server from before its idempotency pepper names one resource fewer
	if !strings.Contains(string(manifest), "\nvault=idempotency.yml\n") {
		wantCount--
	}
	if count != wantCount {
		t.Fatalf("independent suite census changed: %d", count)
	}
	err = filepath.Walk(report.Workspace, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == filepath.Join(report.Workspace, "server") {
			return nil
		}
		want := os.FileMode(0600)
		if info.IsDir() {
			want = 0700
		} else if !info.Mode().IsRegular() {
			t.Fatalf("unexpected fixture alias %s", path)
		}
		if info.Mode().Perm() != want {
			t.Fatalf("nonprivate suite resource %s mode %o", path, info.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"vault/local", "config/local", "vault/nonservice.yml"} {
		if _, err := os.Lstat(filepath.Join(report.Workspace, absent)); !os.IsNotExist(err) {
			t.Fatalf("ambient fixture alias %s survived: %v", absent, err)
		}
	}
	for _, pair := range [][2]string{{"vault/pg.yml", "vault/pg_maintenance.yml"}, {"config/db.yml", "config/db_maintenance.yml"}} {
		first, err := os.ReadFile(filepath.Join(report.Workspace, pair[0]))
		if err != nil {
			t.Fatal(err)
		}
		second, err := os.ReadFile(filepath.Join(report.Workspace, pair[1]))
		if err != nil || !bytes.Equal(first, second) {
			t.Fatalf("maintenance source differs: %v", err)
		}
	}
}

// The suite's token pair is fresh, private and in the layout server's keyring
// reads (§7.8): jwt.yml names it under pair_key_paths only, its file holds an
// RSA-3072 key then an ML-DSA-65 key as two PKCS #8 blocks, and the real
// session package signs an admin_refused client's token with it and verifies
// that token, while an ordinary token still signs with the single key.
func TestServerFixtureSuiteTokenPairSignsAdminRefusedTokens(t *testing.T) {
	parent, _ := fixtureTestInputs(t)
	server := suiteFixtureServerSource(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	other, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	encodedConfig, err := os.ReadFile(filepath.Join(report.Workspace, "vault", "jwt.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		TlsKeyPaths  []string `yaml:"tls_key_paths"`
		PairKeyPaths []string `yaml:"pair_key_paths"`
	}
	if err := yaml.Unmarshal(encodedConfig, &config); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(config.TlsKeyPaths, []string{fixtureKeyName}) || !slices.Equal(config.PairKeyPaths, []string{fixturePairKeyName}) {
		t.Fatalf("suite jwt.yml names %v and the pairs %v", config.TlsKeyPaths, config.PairKeyPaths)
	}
	path := filepath.Join(report.Workspace, "vault", fixturePairKeyName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("the token pair is not a private physical file: %v", err)
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	otherEncoded, err := os.ReadFile(filepath.Join(other.Workspace, "vault", fixturePairKeyName))
	if err != nil || bytes.Equal(encoded, otherEncoded) {
		t.Fatalf("two suites share a token pair: %v", err)
	}
	rsaBlock, rest := pem.Decode(encoded)
	mlDsaBlock, rest := pem.Decode(rest)
	if rsaBlock == nil || mlDsaBlock == nil || rsaBlock.Type != "PRIVATE KEY" || mlDsaBlock.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatal("the token pair is not exactly two PRIVATE KEY blocks")
	}
	parsedRsa, err := x509.ParsePKCS8PrivateKey(rsaBlock.Bytes)
	if rsaKey, ok := parsedRsa.(*rsa.PrivateKey); err != nil || !ok || rsaKey.N.BitLen() != 3072 || rsaKey.E != 65537 {
		t.Fatalf("the pair's first block is not an RSA-3072 key: %v", err)
	}
	parsedMlDsa, err := x509.ParsePKCS8PrivateKey(mlDsaBlock.Bytes)
	if mlDsaKey, ok := parsedMlDsa.(*mldsa.PrivateKey); err != nil || !ok || mlDsaKey.PublicKey().Parameters() != mldsa.MLDSA65() {
		t.Fatalf("the pair's second block is not an ML-DSA-65 key: %v", err)
	}

	t.Setenv("WARP_HOME", report.Workspace)
	t.Setenv("WARP_VAULT_HOME", filepath.Join(report.Workspace, "vault"))
	t.Setenv("WARP_CONFIG_HOME", filepath.Join(report.Workspace, "config"))
	t.Setenv("WARP_SITE_HOME", filepath.Join(report.Workspace, "site"))
	refused := serversession.NewByJwt(serverpkg.NewId(), serverpkg.NewId(), "fixture", false, false)
	refused.AdminRefused = true
	signed := refused.Testing_Sign()
	header, _, _ := strings.Cut(signed, ".")
	if !strings.Contains(suiteFixtureTestDecodeSegment(t, header), `"alg":"PS256+ML-DSA-65"`) {
		t.Fatal("the admin_refused token is not signed with the pair")
	}
	verified, err := serversession.ParseByJwt(context.Background(), signed)
	if err != nil || !verified.AdminRefused || verified.NetworkId != refused.NetworkId {
		t.Fatalf("the suite's pair token did not verify: %v", err)
	}
	ordinary := serversession.NewByJwt(serverpkg.NewId(), serverpkg.NewId(), "fixture", false, false).Testing_Sign()
	header, _, _ = strings.Cut(ordinary, ".")
	if !strings.Contains(suiteFixtureTestDecodeSegment(t, header), `"alg":"ES256"`) {
		t.Fatal("an ordinary token is not signed with the single key")
	}
	if _, err := serversession.ParseByJwt(context.Background(), ordinary); err != nil {
		t.Fatalf("the suite's single-key token did not verify: %v", err)
	}
}

// The suite's dedicated OAuth signer is a pair, the only alg server's OAuth key
// sets take (D-TEAM-43): the real oauth package loads it from auth.yml under
// the kid its own thumbprint gives, and it signs and verifies a pair token.
func TestServerFixtureSuiteOauthSignerIsAPairUnderItsThumbprint(t *testing.T) {
	parent, _ := fixtureTestInputs(t)
	server := suiteFixtureServerSource(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WARP_HOME", report.Workspace)
	t.Setenv("WARP_VAULT_HOME", filepath.Join(report.Workspace, "vault"))
	t.Setenv("WARP_CONFIG_HOME", filepath.Join(report.Workspace, "config"))
	t.Setenv("WARP_SITE_HOME", filepath.Join(report.Workspace, "site"))
	key := serveroauth.SigningKey()
	kid, err := serveroauth.SignerPairKid(&key.RsaKey.PublicKey, key.MlDsaKey.PublicKey())
	if err != nil || key.Alg != serveroauth.SignerAlgPair || key.Kid != kid || len(serveroauth.VerificationKeys()) != 1 {
		t.Fatalf("the suite's OAuth signer is not one pair under its thumbprint: %s %s %v", key.Alg, key.Kid, err)
	}
	if serveroauth.Issuer() != "https://auth.fixture.example" {
		t.Fatalf("the suite's OAuth issuer is %s", serveroauth.Issuer())
	}
	signed, err := gojwt.NewWithClaims(serveroauth.SigningMethodPair, gojwt.RegisteredClaims{Subject: "fixture"}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(signed, ".")
	if len(parts) != 3 {
		t.Fatal("the OAuth pair token is not a JWS")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	if err := serveroauth.SigningMethodPair.Verify(parts[0]+"."+parts[1], signature, key.PairPublicKey()); err != nil {
		t.Fatalf("the suite's OAuth pair does not verify its own token: %v", err)
	}
}

// A JWS segment's JSON.
func suiteFixtureTestDecodeSegment(t *testing.T, segment string) string {
	t.Helper()
	decoded, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		t.Fatal(err)
	}
	return string(decoded)
}

// Both explicitly supported manifests get their own complete typed resource
// set. Compatibility never becomes permission for generic unknown files.
func TestServerFixtureSuiteSelectsExactGeographyProfile(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		parent, server := suiteFixtureTestInputs(t)
		path := filepath.Join(server, "local", "suite-resource-manifest.txt")
		manifest, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"vault=ipinfo.yml", "config=city-list.yml", "config=iso-country-list.yml", "config=mmdb/places.yml"} {
			manifest = bytes.ReplaceAll(manifest, []byte(name+"\n"), nil)
		}
		if legacy {
			manifest = append(manifest, []byte("vault=ipinfo.yml\nconfig=city-list.yml\nconfig=iso-country-list.yml\n")...)
		} else {
			manifest = append(manifest, []byte("config=mmdb/places.yml\n")...)
		}
		if err := os.WriteFile(path, manifest, 0600); err != nil {
			t.Fatal(err)
		}
		selectedLegacy, err := validateSuiteFixtureManifest(manifest)
		if err != nil || selectedLegacy != legacy {
			t.Fatalf("geography profile differs: legacy=%v selected=%v error=%v", legacy, selectedLegacy, err)
		}
		report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"vault/ipinfo.yml": "token: ''\n", "config/city-list.yml": "{}\n", "config/iso-country-list.yml": "{}\n"} {
			actual, err := os.ReadFile(filepath.Join(report.Workspace, filepath.FromSlash(name)))
			if legacy && (err != nil || string(actual) != want) || !legacy && !os.IsNotExist(err) {
				t.Fatalf("legacy=%v resource %s differs: error=%v", legacy, name, err)
			}
		}
	}
}

// Portable connection fixtures resolve reserved addresses without requiring
// the production-sized location database or masking real-database test inputs.
func TestServerFixtureSuiteUsesDocumentationIpOverrideWithoutMmdb(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(filepath.Join(report.Workspace, "config", "settings.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		All struct {
			IpOverrides []struct {
				Subnet      string `yaml:"subnet"`
				CountryCode string `yaml:"country_code"`
				Country     string `yaml:"country"`
				Region      string `yaml:"region"`
				City        string `yaml:"city"`
			} `yaml:"ip_overrides"`
		} `yaml:"all"`
	}
	if err := yaml.Unmarshal(encoded, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.All.IpOverrides) != 6 {
		t.Fatalf("ip override count = %d, want 6", len(settings.All.IpOverrides))
	}
	for index, expected := range []struct {
		Prefix  string
		Inside  string
		Outside string
	}{
		{Prefix: "192.0.2.0/24", Inside: "192.0.2.1", Outside: "198.51.100.1"},
		{Prefix: "2001:db8::/32", Inside: "2001:db8::1", Outside: "::1"},
		{Prefix: "127.0.0.0/8", Inside: "127.0.0.1", Outside: "128.0.0.1"},
		{Prefix: "::1/128", Inside: "::1", Outside: "::2"},
		{Prefix: "169.254.0.0/16", Inside: "169.254.0.1", Outside: "192.0.2.1"},
		{Prefix: netip.PrefixFrom(clientconnect.LocalIpv6Prefix.Addr(), 96).String(), Inside: clientconnect.LocalIpv6Prefix.Addr().Next().String(), Outside: "2001:db8::1"},
	} {
		override := settings.All.IpOverrides[index]
		prefix, err := netip.ParsePrefix(override.Subnet)
		if err != nil {
			t.Fatal(err)
		}
		if prefix.String() != expected.Prefix || !prefix.Contains(netip.MustParseAddr(expected.Inside)) || prefix.Contains(netip.MustParseAddr(expected.Outside)) {
			t.Fatalf("fixture override %d does not isolate the intended test subnet", index)
		}
		if override.CountryCode != "zz" || override.Country != "Fixture Country" || override.Region != "Fixture Region" || override.City != "Fixture City" {
			t.Fatalf("fixture override %d lost its synthetic location fields", index)
		}
	}
	if _, err := os.Lstat(filepath.Join(report.Workspace, "config", "mmdb", "geolite2.mmdb")); !os.IsNotExist(err) {
		t.Fatalf("portable fixture unexpectedly materialized the location database: %v", err)
	}
}

// Real proxy providers connect over loopback. Exercise the same location and
// ownership lookups in a fresh process so their once caches cannot borrow a
// database or settings from a different fixture. No database service is needed.
func TestServerFixtureSuiteLoopbackResolvesWithoutDatabases(t *testing.T) {
	const childVariable = "RELEASE_GATE_FIXTURE_LOOPBACK_TEST_CHILD"
	if os.Getenv(childVariable) == "1" {
		for _, raw := range []string{"127.0.0.1", "127.255.255.254", "::1", "192.0.2.1", "2001:db8::1"} {
			address := netip.MustParseAddr(raw)
			location, err := serverpkg.GetIpInfo(address)
			if err != nil || location == nil || location.CountryCode != "zz" || location.Country != "Fixture Country" || location.Region != "Fixture Region" || location.City != "Fixture City" {
				t.Fatalf("portable transport address %s location: %v %+v", raw, err, location)
			}
			owner, err := serverpkg.GetArinInfo(address)
			if err != nil || owner == nil || !slices.Equal(owner.OrgCountryCodes, []string{"zz"}) {
				t.Fatalf("portable transport address %s ownership: %v %+v", raw, err, owner)
			}
		}
		return
	}
	parent, source := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, source, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mmdb/geolite2.mmdb", "arindb/arin.mmdb"} {
		if _, err := os.Lstat(filepath.Join(report.Workspace, "config", name)); !os.IsNotExist(err) {
			t.Fatalf("portable fixture unexpectedly has database %s: %v", name, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServerFixtureSuiteLoopbackResolvesWithoutDatabases$", "-test.count=1", "-test.v")
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if !strings.HasPrefix(name, "WARP_") && !strings.HasPrefix(name, "BRINGYOUR_") && name != childVariable {
			command.Env = append(command.Env, value)
		}
	}
	command.Env = append(command.Env, childVariable+"=1", "WARP_HOME="+report.Workspace,
		"WARP_CONFIG_HOME="+filepath.Join(report.Workspace, "config"), "WARP_VAULT_HOME="+filepath.Join(report.Workspace, "vault"),
		"WARP_SITE_HOME="+filepath.Join(report.Workspace, "site"), "WARP_ENV=local", "WARP_SERVICE=test")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("portable loopback location consumer: %v\n%s", err, output)
	}
}

// Local carrier addresses come from the real default allocator, not incident
// literals. The mapped form must pass the same request normalizer as h1.
func TestServerFixtureSuiteLocalTunIpv4ResolvesWithoutDatabases(t *testing.T) {
	requireSuiteFixtureLocalTunConsumer(t, "4")
}

// The default dual-stack tun's low local /96 is distinct from documentation
// IPv6 and from the rest of the native-tunnel /64.
func TestServerFixtureSuiteLocalTunIpv6ResolvesWithoutDatabases(t *testing.T) {
	requireSuiteFixtureLocalTunConsumer(t, "6")
}

// A fresh consumer process binds the generated settings before Server's once
// caches initialize. Missing databases are a tripwire, not a lookup fallback.
func requireSuiteFixtureLocalTunConsumer(t *testing.T, family string) {
	t.Helper()
	const childVariable = "RELEASE_GATE_FIXTURE_LOCAL_TUN_TEST_CHILD"
	const marker = "local-tun-location-consumer-complete"
	if os.Getenv(childVariable) == family {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, ipv4Only := range []bool{false, true} {
			settings := clientconnect.DefaultTunSettings()
			if ipv4Only {
				settings.Mtu = 1280 - 1
			}
			tun, err := clientconnect.CreateTun(ctx, settings)
			if err != nil {
				t.Fatal(err)
			}
			addresses := tun.LocalAddresses()
			if err := tun.Close(); err != nil {
				t.Fatal(err)
			}
			wantCount := 2
			if ipv4Only {
				wantCount = 1
			}
			if len(addresses) != wantCount || !addresses[0].Is4() || !ipv4Only && !addresses[1].Is6() {
				t.Fatalf("actual tun address families differ: %v", addresses)
			}
			matched := 0
			for _, address := range addresses {
				if address.Is4() != (family == "4") {
					continue
				}
				matched++
				rawAddresses := []netip.Addr{address}
				if address.Is4() {
					rawAddresses = append(rawAddresses, netip.AddrFrom16(address.As16()))
				}
				for _, rawAddress := range rawAddresses {
					request := &http.Request{RemoteAddr: netip.AddrPortFrom(rawAddress, 1).String()}
					resolved, err := serversession.ResolveClientAddressFromRequest(request)
					if err != nil {
						t.Fatal(err)
					}
					resolvedAddress, err := netip.ParseAddrPort(resolved)
					if err != nil || resolvedAddress.Addr() != address || resolvedAddress.Port() != 1 {
						t.Fatalf("actual request normalization differs: %s %v", resolved, err)
					}
					location, err := serverpkg.GetIpInfoFromString(resolvedAddress.Addr().String())
					if err != nil || location == nil || location.CountryCode != "zz" || location.Country != "Fixture Country" || location.Region != "Fixture Region" || location.City != "Fixture City" {
						t.Fatalf("actual local tun IPv%s location: %v %+v", family, err, location)
					}
					owner, err := serverpkg.GetArinInfo(resolvedAddress.Addr())
					if err != nil || owner == nil || !slices.Equal(owner.OrgCountryCodes, []string{"zz"}) {
						t.Fatalf("actual local tun IPv%s ownership: %v %+v", family, err, owner)
					}
				}
			}
			wantMatched := 1
			if ipv4Only && family == "6" {
				wantMatched = 0
			}
			if matched != wantMatched {
				t.Fatalf("IPv%s consumer visited %d allocated addresses, want %d", family, matched, wantMatched)
			}
		}
		t.Log(marker)
		return
	}
	parent, source := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, source, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mmdb/geolite2.mmdb", "arindb/arin.mmdb"} {
		if _, err := os.Lstat(filepath.Join(report.Workspace, "config", name)); !os.IsNotExist(err) {
			t.Fatalf("portable fixture unexpectedly has database %s: %v", name, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	command.WaitDelay = 5 * time.Second
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if !strings.HasPrefix(name, "WARP_") && !strings.HasPrefix(name, "BRINGYOUR_") &&
			name != childVariable && name != "URNETWORK_TEST_REAL_VAULT" {
			command.Env = append(command.Env, value)
		}
	}
	command.Env = append(command.Env, childVariable+"="+family, "URNETWORK_TEST_REAL_VAULT=",
		"WARP_HOME="+report.Workspace, "WARP_CONFIG_HOME="+filepath.Join(report.Workspace, "config"),
		"WARP_VAULT_HOME="+filepath.Join(report.Workspace, "vault"), "WARP_SITE_HOME="+filepath.Join(report.Workspace, "site"),
		"WARP_ENV=local", "WARP_SERVICE=test")
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), marker) {
		t.Fatalf("actual local tun IPv%s location consumer: %v\n%s", family, err, output)
	}
}

// The required physical pro.yml must be valid under the owning server parser,
// while its synthetic values remain inert rather than copying a real product
// plan into the portable fixture.
func TestServerFixtureSuiteProConfigIsSyntheticAndParseable(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WARP_CONFIG_HOME", filepath.Join(report.Workspace, "config"))

	config := servermodel.Pro()
	if config.EnforceConcurrentClients || config.EnforceFeatures {
		t.Fatal("portable Pro fixture unexpectedly enables enforcement")
	}
	if config.MaxConcurrentClients(false) != 0 || config.MaxConcurrentClients(true) != 0 {
		t.Fatal("portable Pro fixture unexpectedly configures client limits")
	}
	if config.DataAmount(false) != 0 || config.DataAmount(true) != 0 || config.ReferralBonus != 0 || config.ReferredBonus != 0 {
		t.Fatal("portable Pro fixture unexpectedly configures a data grant")
	}
	if config.PriceMonthlyUsd() != 0 || config.PriceYearlyUsd() != 0 || config.DataCodeDuration != 0 || len(config.DataCodeSkus) != 0 {
		t.Fatal("portable Pro fixture unexpectedly configures a product for sale")
	}
	if config.MaxReferrals != 0 || config.ReferralsCapped(0) || config.SeekerDataMultiplier() != 1 || config.ReferralGrantPeriod() <= 0 {
		t.Fatal("portable Pro fixture lost the inert referral/task contract")
	}
}

// The required physical x402.yml must load under the owning server's x402
// loader and leave x402 off. The loader panics on a sku catalog that is not a
// mapping, which takes down every process that reads it, such as a whole
// controller test binary.
func TestServerFixtureSuiteX402ConfigIsInertAndParseable(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WARP_VAULT_HOME", filepath.Join(report.Workspace, "vault"))

	config := servercontroller.X402()
	if config.Enabled || servercontroller.X402Enabled() {
		t.Fatal("portable x402 fixture unexpectedly enables x402")
	}
	if len(config.Skus) != 0 || len(config.Networks) != 0 || len(config.PayTo) != 0 {
		t.Fatal("portable x402 fixture unexpectedly offers a sku, a network or a settlement address")
	}
}

// The required physical helius.yml must carry a Helius webhook secret that the
// owning server verifies. The server refuses every Helius webhook without one,
// and before it failed closed, the missing key panicked on each webhook.
func TestServerFixtureSuiteHeliusWebhookVerifiesSyntheticSecret(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WARP_VAULT_HOME", filepath.Join(report.Workspace, "vault"))

	verify := func(authorization string) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panicked: %v", r)
			}
		}()
		req := httptest.NewRequest(http.MethodPost, "/pay/solana", strings.NewReader("[]"))
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		_, err = servercontroller.VerifyHeliusBody(nil, req)
		return err
	}
	if err := verify(suiteFixtureHeliusWebhookAuthorization); err != nil {
		t.Fatalf("the fixture's synthetic Helius secret did not verify: %v", err)
	}
	if err := verify(""); err == nil {
		t.Fatal("a Helius webhook without the fixture's secret was accepted")
	}
}

// Server 289d12cfc gave the idempotency records' pepper its own vault resource,
// idempotency.yml, and the fixture refused that manifest as naming an unknown
// resource, so neither the SN release gate nor the server's private portable
// mode could start against it. Each fixture now writes a fresh synthetic
// pepper that the owning server's vault reader returns as one non-blank value,
// which its pepper loader requires, and which is not client.yml's pepper. A
// server from before that resource names none; it still gets the pepper,
// which it never reads.
func TestServerFixtureSuiteIdempotencyPepperIsFreshAndReadable(t *testing.T) {
	peppers := map[string]bool{}
	for _, named := range []bool{true, false} {
		parent, server := suiteFixtureTestInputs(t)
		path := filepath.Join(server, "local", "suite-resource-manifest.txt")
		manifest, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// the same input whichever server checkout is beside this one
		manifest = bytes.ReplaceAll(manifest, []byte("vault=idempotency.yml\n"), nil)
		if named {
			manifest = append(manifest, []byte("vault=idempotency.yml\n")...)
		}
		if err := os.WriteFile(path, manifest, 0600); err != nil {
			t.Fatal(err)
		}
		report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
		if err != nil {
			t.Fatalf("named=%v: %v", named, err)
		}
		t.Setenv("WARP_VAULT_HOME", filepath.Join(report.Workspace, "vault"))

		resource, err := serverpkg.Vault.SimpleResource("idempotency.yml")
		if err != nil {
			t.Fatalf("named=%v: %v", named, err)
		}
		pepper := resource.String("idempotency_pepper")
		if len(pepper) != 1 || strings.TrimSpace(pepper[0]) == "" {
			t.Fatalf("named=%v: the fixture's idempotency pepper is missing or blank", named)
		}
		client, err := serverpkg.Vault.SimpleResource("client.yml")
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(client.String("client_ip_hash_pepper"), pepper[0]) {
			t.Fatalf("named=%v: the idempotency pepper is client.yml's pepper", named)
		}
		if peppers[pepper[0]] {
			t.Fatal("two fixtures share one idempotency pepper")
		}
		peppers[pepper[0]] = true
	}
}

// The synthetic place-list resource has the intended schema and exact values.
// Exporter/loader parity remains separate until the owning server API exists.
func TestServerFixtureSuitePlacesHaveSyntheticSchemaAndValues(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(report.Workspace, "config", "mmdb", "places.yml"))
	if err != nil || !bytes.Equal(written, []byte(suiteFixturePlaces)) {
		t.Fatalf("place-list resource bytes differ: %v", err)
	}
	type country struct {
		Name          string `yaml:"name"`
		GeonameId     uint64 `yaml:"geoname_id"`
		ContinentCode string `yaml:"continent_code"`
		Continent     string `yaml:"continent"`
	}
	type place struct {
		GeonameId       uint64  `yaml:"geoname_id"`
		RegionGeonameId uint64  `yaml:"region_geoname_id"`
		Latitude        float64 `yaml:"latitude"`
		Longitude       float64 `yaml:"longitude"`
		SpreadKm        float64 `yaml:"spread_km"`
		TimeZone        string  `yaml:"time_zone"`
	}
	var resource struct {
		Version    int                                    `yaml:"version"`
		Source     string                                 `yaml:"source"`
		BuildEpoch uint64                                 `yaml:"build_epoch"`
		Countries  map[string]country                     `yaml:"countries"`
		Places     map[string]map[string]map[string]place `yaml:"places"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(written))
	decoder.KnownFields(true)
	if err := decoder.Decode(&resource); err != nil {
		t.Fatal(err)
	}
	if resource.Version != 1 || resource.Source != "fixture" || resource.BuildEpoch != 946684800 || len(resource.Countries) != 4 || len(resource.Places) != 4 {
		t.Fatalf("synthetic place-list header or country census differs: %+v", resource)
	}
	expectedCountries := map[string]country{
		"de": {Name: "Germany", GeonameId: 2921044, ContinentCode: "eu", Continent: "Europe"},
		"gb": {Name: "United Kingdom", GeonameId: 2635167, ContinentCode: "eu", Continent: "Europe"},
		"sg": {Name: "Singapore", GeonameId: 1880251, ContinentCode: "as", Continent: "Asia"},
		"us": {Name: "United States", GeonameId: 6252001, ContinentCode: "na", Continent: "North America"},
	}
	cityCount := 0
	for countryCode, regions := range resource.Places {
		if resource.Countries[countryCode] != expectedCountries[countryCode] || len(regions) == 0 {
			t.Fatalf("country %s has the wrong identity or no regions", countryCode)
		}
		for _, cities := range regions {
			cityCount += len(cities)
		}
	}
	if cityCount != 5 {
		t.Fatalf("synthetic place list has %d cities, expected five", cityCount)
	}
	for _, expected := range []struct {
		countryCode string
		region      string
		city        string
		value       place
	}{
		{countryCode: "de", region: "Hesse", city: "Frankfurt am Main", value: place{GeonameId: 2925533, RegionGeonameId: 2905330, Latitude: 50.1155, Longitude: 8.6842, TimeZone: "Europe/Berlin"}},
		{countryCode: "gb", region: "England", city: "East Finchley", value: place{GeonameId: 2650444, RegionGeonameId: 6269131, Latitude: 51.5967, Longitude: -0.1593, TimeZone: "Europe/London"}},
		{countryCode: "gb", region: "England", city: "London", value: place{GeonameId: 2643743, RegionGeonameId: 6269131, Latitude: 51.5081, Longitude: -0.1278, TimeZone: "Europe/London"}},
		{countryCode: "sg", region: "Singapore", city: "Bedok New Town", value: place{GeonameId: 1884382, Latitude: 1.3264, Longitude: 103.9394, TimeZone: "Asia/Singapore"}},
		{countryCode: "us", region: "California", city: "Palo Alto", value: place{GeonameId: 5380748, RegionGeonameId: 5332921, Latitude: 37.4419, Longitude: -122.143, SpreadKm: 6, TimeZone: "America/Los_Angeles"}},
	} {
		if actual := resource.Places[expected.countryCode][expected.region][expected.city]; actual != expected.value {
			t.Fatalf("synthetic %s/%s/%s differs: got=%+v want=%+v", expected.countryCode, expected.region, expected.city, actual, expected.value)
		}
	}
}

// Required tls aliases carry a valid generated key pair with a synthetic
// certificate identity, never the live names used by the legacy path contract.
func TestServerFixtureSuiteUsesSyntheticCertificatesForRequiredAliases(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	report, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371")
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"fixture.example", "connect.fixture.example"} {
		base := filepath.Join(report.Workspace, "vault", "tls", alias, alias)
		pair, err := tls.LoadX509KeyPair(base+".crt", base+".key")
		if err != nil || len(pair.Certificate) != 1 {
			t.Fatalf("required pair is not genuine: %v", err)
		}
		certificate, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if certificate.Subject.CommonName != "fixture.example" || !slices.Equal(certificate.DNSNames, []string{"fixture.example"}) || len(certificate.IPAddresses) != 0 {
			t.Fatal("synthetic certificate acquired a source alias identity")
		}
		if err := certificate.CheckSignatureFrom(certificate); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.ReadFile(filepath.Join(report.Workspace, "config", "apple_roots.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode(root)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		t.Fatal("synthetic local root is malformed")
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		t.Fatal(err)
	}
}

// A missing implementation, duplicate or altered format refuses before output;
// silently creating placeholder files could not satisfy this contract.
func TestServerFixtureSuiteRejectsManifestDriftBeforeMutation(t *testing.T) {
	for _, fault := range []string{"missing", "duplicate", "unknown", "format", "mixed-geography", "missing-geography"} {
		parent, server := suiteFixtureTestInputs(t)
		path := filepath.Join(server, "local", "suite-resource-manifest.txt")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		switch fault {
		case "missing":
			data = bytes.Replace(data, []byte("vault=auth.yml\n"), nil, 1)
		case "duplicate":
			data = append(data, []byte("vault=auth.yml\n")...)
		case "unknown":
			data = append(data, []byte("vault=unknown.yml\n")...)
		case "format":
			data = bytes.Replace(data, []byte("resources-v1"), []byte("resources-v2"), 1)
		case "mixed-geography":
			if bytes.Contains(data, []byte("config=mmdb/places.yml\n")) {
				data = append(data, []byte("vault=ipinfo.yml\n")...)
			} else {
				data = append(data, []byte("config=mmdb/places.yml\n")...)
			}
		case "missing-geography":
			for _, name := range []string{"vault=ipinfo.yml", "config=city-list.yml", "config=iso-country-list.yml", "config=mmdb/places.yml"} {
				data = bytes.ReplaceAll(data, []byte(name+"\n"), nil)
			}
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371"); err == nil {
			t.Fatalf("%s manifest admitted", fault)
		}
		requireEmptyFixtureParent(t, parent)
	}
}

// New source inputs keep the original physical-file and bounded-read contract.
func TestServerFixtureSuiteRejectsAliasedOrExcessiveSourceBeforeMutation(t *testing.T) {
	for _, name := range []string{"local/suite-resource-manifest.txt", "test-env.sh"} {
		for _, fault := range []string{"missing", "alias", "excessive"} {
			parent, server := suiteFixtureTestInputs(t)
			path := filepath.Join(server, filepath.FromSlash(name))
			if err := os.Rename(path, path+".retained"); err != nil {
				t.Fatal(err)
			}
			if fault == "alias" {
				if err := os.Symlink(path+".retained", path); err != nil {
					t.Fatal(err)
				}
			}
			if fault == "excessive" {
				if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1024*1024+1), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := createSuiteFixture(parent, server, "127.0.0.1:35431", "127.0.0.1:36371"); err == nil {
				t.Fatalf("%s %s source admitted", name, fault)
			}
			requireEmptyFixtureParent(t, parent)
		}
	}
}

// No supplied authority can escape the exact two private daemon endpoints.
func TestServerFixtureSuiteRequiresDistinctCanonicalLoopbackAuthorities(t *testing.T) {
	for _, pair := range [][2]string{{"", "127.0.0.1:36371"}, {"localhost:35431", "127.0.0.1:36371"}, {"192.0.2.1:35431", "127.0.0.1:36371"}, {"127.0.0.1:035431", "127.0.0.1:36371"}, {"127.0.0.1:0", "127.0.0.1:36371"}, {"127.0.0.1:65536", "127.0.0.1:36371"}, {"127.0.0.1:36371", "127.0.0.1:36371"}} {
		parent, server := suiteFixtureTestInputs(t)
		if _, err := createSuiteFixture(parent, server, pair[0], pair[1]); err == nil {
			t.Fatal("foreign or ambiguous service authority admitted")
		}
		requireEmptyFixtureParent(t, parent)
	}
}

// The alias parser admits only one finite literal contract, never executable
// shell expansion or a path traversal from the source resource inventory.
func TestServerFixtureSuiteRejectsChangedTlsAliasContract(t *testing.T) {
	for _, hosts := range []string{"", "fixture.example fixture.example", "../fixture.example", "$(command)", strings.Repeat("a", 254) + ".example", strings.Repeat("fixture.example ", 17)} {
		contract := []byte("test_env_tls_tree_complete() {\n    for host_name in " + hosts + "; do\n        :\n    done\n}\n")
		if _, err := suiteFixtureTlsAliases(contract); err == nil {
			t.Fatalf("invalid tls alias contract admitted: %q", hosts)
		}
	}
}

// Suite-only CLI fields cannot silently widen the authentication-only mode.
func TestServerFixtureSuiteCliRequiresExplicitModeAndCompleteAuthorities(t *testing.T) {
	parent, server := suiteFixtureTestInputs(t)
	base := []string{"--parent", parent, "--server", server}
	for _, extra := range [][]string{{"--path-only"}, {"--postgres-authority", "127.0.0.1:35431"}, {"--suite"}, {"--suite", "--postgres-authority", "127.0.0.1:35431"}} {
		var output bytes.Buffer
		if err := run(append(append([]string(nil), base...), extra...), &output); err == nil || output.Len() != 0 {
			t.Fatalf("incomplete suite emitted output: %v", err)
		}
		requireEmptyFixtureParent(t, parent)
	}
	var output bytes.Buffer
	if err := run(append(base, "--suite", "--postgres-authority", "127.0.0.1:35431", "--redis-authority", "127.0.0.1:36371", "--path-only"), &output); err != nil {
		t.Fatal(err)
	}
	root := strings.TrimSuffix(output.String(), "\n")
	if filepath.Dir(root) != parent || strings.Contains(root, "\n") {
		t.Fatal("path-only output lost its private owner")
	}
	if _, err := os.Stat(filepath.Join(root, "vault", "auth.yml")); err != nil {
		t.Fatal(err)
	}
}
