//go:build linux || darwin

// SelfRegister on real private custody: only a signed-in directory without
// client history creates its key and reports self-registration; every other
// state keeps the refusal it had. Every identity and credential is synthetic.
package clientauth

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// A network sign-in token: a network principal and no client.
func selfRegistrationSignIn(t *testing.T, client string) []byte {
	t.Helper()
	claims := gojwt.MapClaims{"network_id": "00000000-0000-0000-0000-000000000301", "user_id": "00000000-0000-0000-0000-000000000401", "network_name": "synthetic"}
	if client != "" {
		claims["client_id"], claims["device_id"] = client, "00000000-0000-0000-0000-000000000202"
	}
	return []byte(networkTokenTestJwt(t, claims))
}

func selfRegistrationMarker(seed []byte) []byte {
	return []byte("urnetwork-provider-client-key-v1\n0x" + hex.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)) + "\n")
}

// A private directory with files written 0600, and its key path.
func selfRegistrationDir(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := providerRegistrationPrivateDir(t)
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, ".provider.key")
}

// The 2026.3.23 layout (the sign-in token, with what a refused start of a
// later miner leaves: its owner lock and status file) creates a key, durable
// with its marker, and reports self-registration; a reopen reports it again
// until a slot has history, then never.
func TestProviderClientKeySelfRegistersASignedInDevice(t *testing.T) {
	path := selfRegistrationDir(t, map[string][]byte{"jwt": selfRegistrationSignIn(t, ""), ".provider.key.registration.lock": nil, "miner-status.json": []byte("{}"), "jwt.registration.lock": nil})
	owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	seed := owner.Seed()
	if !owner.Created() || !owner.SelfRegistering() {
		t.Fatal("a signed-in device without history did not register by itself")
	}
	marker, err := os.ReadFile(filepath.Join(filepath.Dir(path), ".provider.key.identity"))
	if err != nil || !bytes.Equal(marker, selfRegistrationMarker(seed)) {
		t.Fatal("self-registration created a key without its durable marker")
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	// stopped before any request: the next open finishes with the same key
	reopened, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Created() || !reopened.SelfRegistering() || !bytes.Equal(seed, reopened.Seed()) {
		t.Fatal("an interrupted self-registration did not finish with its key")
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	// once a slot has a credential it is an ordinary restart
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".provider.jwt"), []byte("synthetic credential"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.Created() || restarted.SelfRegistering() {
		t.Fatal("a registered device was offered self-registration")
	}
}

// A seed published by a first start that stopped before its marker finishes
// the marker and self-registers; a retained marker of another key does not.
func TestProviderClientKeySelfRegistrationKeepsTheRetainedKey(t *testing.T) {
	seed := bytes.Repeat([]byte{37}, ed25519.SeedSize)
	path := selfRegistrationDir(t, map[string][]byte{"jwt": selfRegistrationSignIn(t, ""), ".provider.key": seed})
	owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	marker, markerErr := os.ReadFile(filepath.Join(filepath.Dir(path), ".provider.key.identity"))
	if owner.Created() || !owner.SelfRegistering() || !bytes.Equal(seed, owner.Seed()) || markerErr != nil || !bytes.Equal(marker, selfRegistrationMarker(seed)) {
		t.Fatal("a retained seed without history did not finish its first start")
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}

	other := bytes.Repeat([]byte{41}, ed25519.SeedSize)
	path = selfRegistrationDir(t, map[string][]byte{"jwt": selfRegistrationSignIn(t, ""), ".provider.key": seed, ".provider.key.identity": selfRegistrationMarker(other)})
	if owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true}); err == nil || owner != nil {
		t.Fatal("self-registration accepted a key that differs from its marker")
	}
}

// Every other state keeps its refusal under SelfRegister, and a refused
// missing key is never written: no sign-in, an empty or unreadable one, one
// that names a client, and any client history.
func TestProviderClientKeySelfRegistrationRefusesEveryOtherState(t *testing.T) {
	signIn := selfRegistrationSignIn(t, "")
	cases := map[string]map[string][]byte{
		"empty directory":   {},
		"lock only":         {".provider.key.registration.lock": nil},
		"empty sign-in":     {"jwt": []byte(" \n")},
		"malformed sign-in": {"jwt": []byte("not a token")},
		"client sign-in":    {"jwt": selfRegistrationSignIn(t, "00000000-0000-0000-0000-000000000901")},
		"marker only":       {"jwt": signIn, ".provider.key.identity": selfRegistrationMarker(bytes.Repeat([]byte{43}, ed25519.SeedSize))},
	}
	for _, name := range []string{".provider.jwt", ".provider-0123456789abcdef.jwt", ".provider.jwt.registration", ".provider.jwt.registration.started", ".provider.jwt.registration.existing", ".provider.jwt.registration.lock", ".provider.jwt.rejected", ".provider.cert", ".provider.extender.key", ".provider.unknown"} {
		cases["history "+name] = map[string][]byte{"jwt": signIn, name: []byte("synthetic retained history")}
	}
	for label, files := range cases {
		path := selfRegistrationDir(t, files)
		owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
		if err == nil || owner != nil {
			t.Fatalf("%s: self-registration created a provider", label)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: a refused self-registration wrote a key", label)
		}
	}

	// history beside a retained key: an ordinary restart, never self-registration
	seed := bytes.Repeat([]byte{47}, ed25519.SeedSize)
	path := selfRegistrationDir(t, map[string][]byte{"jwt": signIn, ".provider.key": seed, ".provider.key.identity": selfRegistrationMarker(seed), ".provider.jwt.registration.started": []byte("synthetic anchor")})
	owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if owner.SelfRegistering() {
		t.Fatal("a key with a sent request was offered self-registration")
	}
}

// Without SelfRegister nothing changes: a signed-in directory without history
// still needs explicit creation, and adoption excludes self-registration.
func TestProviderClientKeySelfRegistrationIsAnOption(t *testing.T) {
	path := selfRegistrationDir(t, map[string][]byte{"jwt": selfRegistrationSignIn(t, "")})
	var refused *RegistrationRefusedError
	if owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{}); !errors.As(err, &refused) || refused.Code != "provider_key_requires_explicit_recovery" || owner != nil {
		t.Fatal("a start without self-registration created a provider", err)
	}
	if owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true, AdoptLegacyKey: true}); err == nil || owner != nil {
		t.Fatal("legacy adoption was combined with self-registration")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused open wrote a key")
	}
	owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{AllowCreate: true, SelfRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if !owner.Created() || owner.SelfRegistering() {
		t.Fatal("explicit creation was reported as self-registration")
	}
}

// A retained key never needed the census, so a registered device whose
// directory is over the census bound still starts, without self-registration.
func TestProviderClientKeySelfRegistrationCensusIsBestEffortForARetainedKey(t *testing.T) {
	seed := bytes.Repeat([]byte{53}, ed25519.SeedSize)
	path := selfRegistrationDir(t, map[string][]byte{"jwt": selfRegistrationSignIn(t, ""), ".provider.key": seed, ".provider.key.identity": selfRegistrationMarker(seed), ".provider.jwt": []byte("synthetic credential")})
	for i := 0; i < 4097; i++ {
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), fmt.Sprintf("synthetic-%04d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
	if err != nil {
		t.Fatal("a registered device over the census bound did not start", err)
	}
	defer owner.Close()
	if owner.SelfRegistering() || !bytes.Equal(seed, owner.Seed()) {
		t.Fatal("a registered device over the census bound changed identity or self-registered")
	}
}
