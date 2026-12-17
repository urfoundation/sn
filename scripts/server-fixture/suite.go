// Completes the existing private fixture for the exact portable suite contract.
// Only the supplied frozen server inputs are read; no host vault is a fallback.
package main

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The generator owns this exact typed census. A changed upstream manifest
// requires an explicit resource implementation, never a generic empty file.
var suiteFixtureResourceKindNames = map[string][]string{
	"vault":      {"auth.yml", "brevo.yml", "circle.yml", "client.yml", "coinbase.yml", "helius.yml", "idempotency.yml", "jwt.yml", "jwt-local-evaluator.pem", "jwt-local-evaluator-pair.pem", "password.yml", "pg.yml", "proxy.yml", "redis.yml", "services.yml", "st.yml", "stripe.yml", "wireguard.yml", "x402.yml"},
	"vault_tree": {"tls"},
	"config":     {"apple_roots.pem", "brevo.yml", "db.yml", "email.yml", "mmdb/places.yml", "pro.yml", "redis.yml", "settings.yml", "subsidy.yml", "tls.yml"},
}

// The Authorization the fixture's Helius webhook expects. The server refuses
// every Helius webhook without a configured value, so the fixture carries one,
// visibly synthetic so it is never mistaken for a deployment's secret.
const suiteFixtureHeliusWebhookAuthorization = "fixture-synthetic-helius-webhook-authorization"

// The portable suite resolves its documentation and local transport subnets
// without importing the production-sized location database. Public addresses
// outside those fixtures retain their separate database resource contract.
// The last two entries match connect/tun.go's default local allocators. Keep
// the generator dependency-free; tests exercise actual allocated addresses.
const suiteFixtureSettings = `all:
  ip_overrides:
    - subnet: "192.0.2.0/24"
      country_code: "zz"
      country: "Fixture Country"
      region: "Fixture Region"
      city: "Fixture City"
    - subnet: "2001:db8::/32"
      country_code: "zz"
      country: "Fixture Country"
      region: "Fixture Region"
      city: "Fixture City"
    - subnet: "127.0.0.0/8"
      country_code: "zz"
      country: "Fixture Country"
      region: "Fixture Region"
      city: "Fixture City"
    - subnet: "::1/128"
      country_code: "zz"
      country: "Fixture Country"
      region: "Fixture Region"
      city: "Fixture City"
    - subnet: "169.254.0.0/16"
      country_code: "zz"
      country: "Fixture Country"
      region: "Fixture Region"
      city: "Fixture City"
    - subnet: "fd75:726e:6574::/96"
      country_code: "zz"
      country: "Fixture Country"
      region: "Fixture Region"
      city: "Fixture City"
`

// pro.yml is a physical member of the frozen suite resource census. Keep its
// product values inert while still satisfying the server's typed parser: an
// empty mapping is present-but-malformed, whereas these explicit zero values
// exercise the same fail-open/no-grant/no-sale behavior as an absent spec.
const suiteFixturePro = `enforce_concurrent_clients: false
enforce_features: false
free:
  concurrent_clients: 0
  data: 0b
  data_period: 0s
  features: {}
pro:
  concurrent_clients: 0
  data: 0b
  data_period: 0s
  price_usd:
    monthly: 0
    yearly: 0
  features: {}
referral:
  bonus_per_referral: 0b
  referred_bonus: 0b
  period: 0s
  max_referrals: 0
seeker:
  data_multiplier: 1
data_code:
  duration: 0s
  skus: []
validator_grant:
  data: 0b
  duration: 0s
`

// The synthetic place list covers cities with and without a subdivision and
// one city with coordinate spread, without a production-sized database. Tests
// validate its schema and values; server exporter parity is not yet available.
const suiteFixturePlaces = `# Synthetic place-list fixture for the intended connect/GEOMAP.md schema.
# This resource has not been validated against a server GeoLite2 exporter.

# This product includes GeoLite2 data created by MaxMind, available from
# https://www.maxmind.com. GeoLite2 incorporates GeoNames data (CC BY 4.0).

version: 1
source: fixture
build_epoch: 946684800
countries:
  de: {name: Germany, geoname_id: 2921044, continent_code: eu, continent: Europe}
  gb: {name: United Kingdom, geoname_id: 2635167, continent_code: eu, continent: Europe}
  sg: {name: Singapore, geoname_id: 1880251, continent_code: as, continent: Asia}
  us: {name: United States, geoname_id: 6252001, continent_code: na, continent: North America}
places:
  de:
    Hesse:
      Frankfurt am Main: {geoname_id: 2925533, region_geoname_id: 2905330, latitude: 50.1155, longitude: 8.6842, spread_km: 0, time_zone: Europe/Berlin}
  gb:
    England:
      East Finchley: {geoname_id: 2650444, region_geoname_id: 6269131, latitude: 51.5967, longitude: -0.1593, spread_km: 0, time_zone: Europe/London}
      London: {geoname_id: 2643743, region_geoname_id: 6269131, latitude: 51.5081, longitude: -0.1278, spread_km: 0, time_zone: Europe/London}
  sg:
    Singapore:
      Bedok New Town: {geoname_id: 1884382, latitude: 1.3264, longitude: 103.9394, spread_km: 0, time_zone: Asia/Singapore}
  us:
    California:
      Palo Alto: {geoname_id: 5380748, region_geoname_id: 5332921, latitude: 37.4419, longitude: -122.143, spread_km: 6, time_zone: America/Los_Angeles}
`

// Suite admission reads a few fixed small physical source files only.
func readSuiteFixtureSource(server, relative string) ([]byte, error) {
	path := filepath.Join(server, filepath.FromSlash(relative))
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	resolved, resolveErr := filepath.EvalSymlinks(path)
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1024*1024 || resolveErr != nil || resolved != path {
		return nil, errors.New("suite fixture input is not a bounded physical file")
	}
	return os.ReadFile(path)
}

// Each supported geography profile is an exact resource set. A frozen legacy
// server still needs disabled ipinfo/country/city resources; mixed profiles fail.
func validateSuiteFixtureManifest(encoded []byte) (bool, error) {
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(encoded))
	if !scanner.Scan() || scanner.Text() != "format=urnetwork-server-suite-resources-v1" {
		return false, errors.New("suite fixture manifest format differs")
	}
	for scanner.Scan() {
		line := scanner.Text()
		if seen[line] {
			return false, fmt.Errorf("suite fixture manifest contains duplicate resource %q", line)
		}
		seen[line] = true
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	legacyGeography := !seen["config=mmdb/places.yml"]
	want := map[string]bool{}
	for kind, names := range suiteFixtureResourceKindNames {
		for _, name := range names {
			want[kind+"="+name] = true
		}
	}
	if legacyGeography {
		delete(want, "config=mmdb/places.yml")
		for _, name := range []string{"vault=ipinfo.yml", "config=city-list.yml", "config=iso-country-list.yml"} {
			want[name] = true
		}
	}
	// A server from before its idempotency pepper (server 289d12cfc) names no
	// idempotency.yml. The fixture writes the pepper either way; such a server
	// never reads it.
	if !seen["vault=idempotency.yml"] {
		delete(want, "vault=idempotency.yml")
	}
	for line := range seen {
		if !want[line] {
			return false, fmt.Errorf("suite fixture manifest contains unknown resource %q", line)
		}
		delete(want, line)
	}
	if len(want) != 0 {
		return false, errors.New("suite fixture manifest is incomplete")
	}
	return legacyGeography, nil
}

// The existing shell contract chooses resource aliases, not certificate
// identities. Derive those required paths without copying live hostnames into
// fixture data; every generated certificate instead names fixture.example.
func suiteFixtureTlsAliases(encoded []byte) ([]string, error) {
	start := bytes.Index(encoded, []byte("test_env_tls_tree_complete() {\n"))
	if start < 0 {
		return nil, errors.New("suite fixture tls contract is missing")
	}
	section := encoded[start:]
	end := bytes.Index(section, []byte("\n}\n"))
	if end < 0 {
		return nil, errors.New("suite fixture tls contract is incomplete")
	}
	rows := regexp.MustCompile(`(?m)^    for host_name in ([a-z0-9. -]+); do$`).FindAllSubmatch(section[:end], -1)
	if len(rows) != 1 {
		return nil, errors.New("suite fixture tls aliases have no single literal contract")
	}
	names := strings.Fields(string(rows[0][1]))
	if len(names) == 0 || len(names) > 16 {
		return nil, errors.New("suite fixture tls alias census exceeds its bound")
	}
	seen := map[string]bool{}
	pattern := regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*$`)
	for _, name := range names {
		if len(name) > 253 || !pattern.MatchString(name) || seen[name] {
			return nil, errors.New("suite fixture tls alias is invalid or duplicated")
		}
		seen[name] = true
	}
	return names, nil
}

// The service owner supplies real daemon-assigned loopback endpoints. Neither
// a DNS name nor a port default can redirect fixture database traffic.
func validateSuiteFixtureAuthorities(postgres, redis string) error {
	if postgres == redis {
		return errors.New("suite fixture services require distinct authorities")
	}
	for _, authority := range []string{postgres, redis} {
		host, port, err := net.SplitHostPort(authority)
		number, numberErr := strconv.ParseUint(port, 10, 16)
		if err != nil || host != "127.0.0.1" || numberErr != nil || number == 0 || strconv.FormatUint(number, 10) != port {
			return errors.New("suite fixture services require exact loopback host and nonzero port")
		}
	}
	return nil
}

// The RSA half of a signing pair: server reads only RSA-3072 there, in its token keyring and its OAuth signer keys
// alike (§7.8; owner decision 821).
const suiteFixturePairRsaBitCount = 3072

// The OAuth signer keys' only alg since server dropped ES256 from every key set (D-TEAM-43): a pair, signed with both.
const suiteFixtureOauthAlg = "PS256+ML-DSA-65"

// A fresh throwaway signing pair (§7.8): an RSA-3072 key then an ML-DSA-65 key, encoded as two PKCS #8 "PRIVATE KEY"
// blocks, the layout server's token keyring (pair_key_paths) and its OAuth signer keys both read.
type suiteFixturePair struct {
	rsa     *rsa.PrivateKey
	mlDsa   *mldsa.PrivateKey
	encoded []byte
}

func newSuiteFixturePair() (*suiteFixturePair, error) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, suiteFixturePairRsaBitCount)
	if err != nil {
		return nil, err
	}
	mlDsaKey, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, err
	}
	rsaDer, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		return nil, err
	}
	mlDsaDer, err := x509.MarshalPKCS8PrivateKey(mlDsaKey)
	if err != nil {
		return nil, err
	}
	encoded := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDer}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: mlDsaDer})...)
	return &suiteFixturePair{rsa: rsaKey, mlDsa: mlDsaKey, encoded: encoded}, nil
}

// The pair's OAuth kid in the unprefixed (mcp) set, as server's oauth.SignerPairKid computes it: the base64url sha256
// of the RSA key's and then the ML-DSA-65 key's RFC 7638 jwk thumbprints, whose member order is normative.
func (self *suiteFixturePair) oauthKid() string {
	n := base64.RawURLEncoding.EncodeToString(self.rsa.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(self.rsa.E)).Bytes())
	rsaThumbprint := sha256.Sum256([]byte(fmt.Sprintf(`{"e":"%s","kty":"RSA","n":"%s"}`, e, n)))
	pub := base64.RawURLEncoding.EncodeToString(self.mlDsa.PublicKey().Bytes())
	mlDsaThumbprint := sha256.Sum256([]byte(fmt.Sprintf(`{"alg":"ML-DSA-65","kty":"AKP","pub":"%s"}`, pub)))
	sum := sha256.Sum256(append(rsaThumbprint[:], mlDsaThumbprint[:]...))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Fresh independent key material never crosses the public report boundary.
func suiteFixtureSecret() ([]byte, error) {
	value := make([]byte, 32)
	_, err := rand.Read(value)
	return value, err
}

// This typed suite extension preserves the existing authentication-only CLI.
// Failed later writes retain the private output; original sources stay untouched.
func createSuiteFixture(parent, server, postgres, redis string) (report fixtureReport, returnErr error) {
	if err := validateSuiteFixtureAuthorities(postgres, redis); err != nil {
		return report, err
	}
	if err := requireServerInputs(server); err != nil {
		return report, err
	}
	manifest, err := readSuiteFixtureSource(server, "local/suite-resource-manifest.txt")
	if err != nil {
		return report, err
	}
	legacyGeography, err := validateSuiteFixtureManifest(manifest)
	if err != nil {
		return report, err
	}
	contract, err := readSuiteFixtureSource(server, "test-env.sh")
	if err != nil {
		return report, err
	}
	aliases, err := suiteFixtureTlsAliases(contract)
	if err != nil {
		return report, err
	}
	dbConfig, err := readSuiteFixtureSource(server, "local/testdata/config/local/db.yml")
	if err != nil {
		return report, err
	}
	redisConfig, err := readSuiteFixtureSource(server, "local/testdata/config/local/redis.yml")
	if err != nil {
		return report, err
	}
	// generated before any output exists, so a failure leaves the parent empty: the
	// admin_refused clients' token pair and the dedicated OAuth signer, both pairs
	tokenPair, err := newSuiteFixturePair()
	if err != nil {
		return report, err
	}
	oauthPair, err := newSuiteFixturePair()
	if err != nil {
		return report, err
	}
	report, err = createFixtureWithPair(parent, server, tokenPair.encoded)
	if err != nil {
		return report, err
	}
	defer func() {
		if returnErr != nil {
			returnErr = fmt.Errorf("complete suite fixture retained at %s: %w", report.Workspace, returnErr)
		}
	}()

	kid := oauthPair.oauthKid()
	wgKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return report, err
	}
	secrets := make([][]byte, 6)
	for index := range secrets {
		secrets[index], err = suiteFixtureSecret()
		if err != nil {
			return report, err
		}
	}
	jwtKey, err := os.ReadFile(filepath.Join(report.Workspace, "vault", fixtureKeyName))
	if err != nil {
		return report, err
	}
	tlsKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return report, err
	}
	tlsDer, err := x509.MarshalECPrivateKey(tlsKey)
	if err != nil {
		return report, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return report, err
	}
	certificate := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "fixture.example"}, DNSNames: []string{"fixture.example"},
		NotBefore: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true}
	certificateDer, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &tlsKey.PublicKey, tlsKey)
	if err != nil {
		return report, err
	}
	certificatePem := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDer})
	keyPem := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: tlsDer})
	pg := []byte(fmt.Sprintf("authority: %q\nuser: bringyour\npassword: urnetwork-local-test\ndb: bringyour\n", postgres))
	redisResource := []byte(fmt.Sprintf("authority: %q\npassword: \"\"\ndb: 0\ncluster: false\n", redis))
	resources := map[string][]byte{
		"vault/auth.yml":                []byte(fmt.Sprintf("reject_missing_expiration: true\nreject_expired: true\noauth:\n  issuer: https://auth.fixture.example\n  authorization_endpoint: https://auth.fixture.example/authorize\n  signer_keys:\n    - kid: %q\n      path: fixture-oauth.key\n      alg: %s\n      create_time: '2000-01-01T00:00:00Z'\n", kid, suiteFixtureOauthAlg)),
		"vault/fixture-oauth.key":       oauthPair.encoded,
		"vault/jwt-local-evaluator.pem": jwtKey,
		"vault/client.yml":              []byte(fmt.Sprintf("client_ip_hash_pepper: %q\n", hex.EncodeToString(secrets[0]))),
		"vault/idempotency.yml":         []byte(fmt.Sprintf("idempotency_pepper: %q\n", hex.EncodeToString(secrets[5]))),
		"vault/proxy.yml":               []byte(fmt.Sprintf("hosts:\n  proxy.fixture.example:\n    fixture:\n      socks: 1080\n      http: 8080\n      https: 8443\n      api: 8444\n      wg: 51820\nsecrets:\n  - %q\nwg:\n  private_key: %q\n  public_key: %q\n", hex.EncodeToString(secrets[1]), base64.StdEncoding.EncodeToString(wgKey.Bytes()), base64.StdEncoding.EncodeToString(wgKey.PublicKey().Bytes()))),
		"vault/wireguard.yml":           []byte(fmt.Sprintf("handoff_encryption_key: %q\n", hex.EncodeToString(secrets[2]))),
		"vault/pg.yml":                  pg, "vault/pg_maintenance.yml": pg, "vault/redis.yml": redisResource,
		"vault/brevo.yml":        []byte("brevo:\n  api_key: ''\n  webhook_bearers: []\n"),
		"vault/circle.yml":       []byte("wallet_set_id: ''\ncircle:\n  api_token: ''\n  entity_secret: ''\n  app_id: ''\n  solana_usdc_address: ''\n  polygon_usdc_address: ''\n  solana_wallet_id: ''\n  polygon_wallet_id: ''\n"),
		"vault/coinbase.yml":     []byte("api:\n  host: disabled.fixture.example\n  key: ''\nwebhook:\n  shared_secret: ''\n"),
		"vault/helius.yml":       []byte("api_key: ''\nhelius:\n  api_key: ''\n  webhook_auth_header: " + suiteFixtureHeliusWebhookAuthorization + "\n"),
		"vault/services.yml":     []byte("{}\n"),
		"vault/st.yml":           []byte("enabled: false\n"),
		"vault/stripe.yml":       []byte("api:\n  token: ''\n  publishable_key: ''\nwebhook:\n  signing_secret: ''\n"),
		"vault/x402.yml":         []byte("enabled: false\nskus: {}\n"),
		"vault/verify.yml":       []byte(fmt.Sprintf("profile: testnet\nkeys:\n  - server_key_id: 0\n    seed: %q\negress_hash_key: %q\nsettings:\n  step_timeout_seconds: 5\n  step_timeout_grace_seconds: 1\n  trail_ttl_grace_seconds: 60\n  egress_ttl_seconds: 600\n  egress_refresh_seconds: 60\n  reliability_a_min: 1\n  stats_period_seconds: 60\n  egress_ipv4_prefix: 29\n  egress_ipv6_prefix: 48\n  egress_hash_key_id: fixture-egress\n  soft_guardrails_enabled: false\n  hard_seed_per_minute_per_source: 40\n  hard_extend_per_minute_per_source: 400\n  hard_active_trails_per_source: 32\n", base64.StdEncoding.EncodeToString(secrets[3]), base64.StdEncoding.EncodeToString(secrets[4]))),
		"config/apple_roots.pem": certificatePem,
		"config/brevo.yml":       []byte("brevo:\n  list_ids:\n    new_networks: 1\n    network_users: 2\n"),
		"config/mmdb/places.yml": []byte(suiteFixturePlaces),
		"config/pro.yml":         []byte(suiteFixturePro),
		"config/db.yml":          dbConfig, "config/db_maintenance.yml": dbConfig, "config/redis.yml": redisConfig,
		"config/email.yml":    []byte("company_sender_email: nobody@fixture.example\nreply_to_email: nobody@fixture.example\n"),
		"config/settings.yml": []byte(suiteFixtureSettings),
		"config/subsidy.yml":  []byte("days: 1\nmin_days_fraction: 1\nusd_per_active_user: 0\nsubscription_net_revenue_fraction: 0\nmin_payout_usd: 1\nactive_user_byte_count_threshold: 1GiB\nreferral_parent_payout_fraction: 0\nreferral_child_payout_fraction: 0\naccount_points_per_payout: 0\nreliability_points_per_payout: 0\nreliability_subsidy_per_payout_usd: 0\ncountry_reliability_weight_target: 1\nmax_country_reliability_multiplier: 1\nmin_wallet_payout_usd: 1\nwallet_payout_timeout: 24h\nseeker_holder_multiplier: 1\n"),
		"config/tls.yml":      []byte("allowed_hosts:\n  - fixture.example\n"),
	}
	if legacyGeography {
		resources["vault/ipinfo.yml"] = []byte("token: ''\n")
		resources["config/city-list.yml"] = []byte("{}\n")
		resources["config/iso-country-list.yml"] = []byte("{}\n")
	}
	// the place list's directory, private like every other fixture directory
	if err := os.MkdirAll(filepath.Join(report.Workspace, "config", "mmdb"), 0700); err != nil {
		return report, err
	}
	if !slices.Contains(aliases, "fixture.example") {
		aliases = append(aliases, "fixture.example")
	}
	for _, alias := range aliases {
		directory := filepath.Join(report.Workspace, "vault", "tls", alias)
		if err := os.MkdirAll(directory, 0700); err != nil {
			return report, err
		}
		resources["vault/tls/"+alias+"/"+alias+".crt"] = certificatePem
		resources["vault/tls/"+alias+"/"+alias+".key"] = keyPem
	}
	paths := make([]string, 0, len(resources))
	for path := range resources {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		if err := writePrivateFile(filepath.Join(report.Workspace, filepath.FromSlash(path)), resources[path]); err != nil {
			return report, err
		}
	}
	return report, nil
}
