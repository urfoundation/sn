//go:build linux || darwin

// A signed-in device that never sent a registration registers by itself on a
// bare provide start (owner 2026-12-10, "Let the miner self-register"): the
// 2026.3.23 miner kept only the network sign-in token, made a new client on
// every start, and its installs run `urnetwork provide` without
// --allow-client-registration. Every other state keeps its refusal. These run
// the real runner, custody files and SDK HTTP path against the registration
// fixture; all identities are synthetic.
package miner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A stop after the first authenticated slot, recording its client.
func providerSelfRegistrationStop(registered *connect.Id) (providerRegistrationHooks, error) {
	stop := errors.New("synthetic stop after authenticated provider")
	return providerRegistrationHooks{afterAuthenticated: func(_ string, id connect.Id, _ []byte) error {
		*registered = id
		return stop
	}}, stop
}

// The 2026.3.23 layout, with what a refused start of a later miner leaves
// beside the token: a bare start registers once, and a restart reuses that
// client without another allocation.
func TestProviderSelfRegistrationSignedInDevice(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	for _, name := range []string{"miner-status.json", ".provider.key.registration.lock"} {
		if err := os.WriteFile(filepath.Join(fixture.dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var registered connect.Id
	hooks, stop := providerSelfRegistrationStop(&registered)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal("a signed-in device without a registration did not register by itself", err)
	}
	posts, legacy, allocated, _ := fixture.counts()
	if posts != 1 || legacy != 0 || allocated != 1 || registered.String() != "00000000-0000-0000-0000-000000000101" {
		t.Fatalf("self-registration: posts=%d legacy=%d allocations=%d client=%s", posts, legacy, allocated, registered)
	}
	for _, name := range []string{".provider.key", ".provider.key.identity", ".provider.jwt", ".provider.jwt.registration", ".provider.jwt.registration.started"} {
		if _, err := os.Stat(filepath.Join(fixture.dir, name)); err != nil {
			t.Fatal("self-registration left no durable custody", name, err)
		}
	}
	seed, err := os.ReadFile(filepath.Join(fixture.dir, ".provider.key"))
	if err != nil {
		t.Fatal(err)
	}
	registered = connect.Id{}
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal("a self-registered provider did not restart", err)
	}
	posts, legacy, allocated, _ = fixture.counts()
	retained, err := os.ReadFile(filepath.Join(fixture.dir, ".provider.key"))
	if posts != 1 || legacy != 0 || allocated != 1 || registered.String() != "00000000-0000-0000-0000-000000000101" || err != nil || !bytes.Equal(seed, retained) {
		t.Fatalf("a self-registered restart allocated again or rotated its key: posts=%d legacy=%d allocations=%d", posts, legacy, allocated)
	}
}

// A first start stopped after it published the key, before or after its
// marker, and before any request: the next bare start finishes it with the
// same key.
func TestProviderSelfRegistrationFinishesAnInterruptedFirstStart(t *testing.T) {
	for _, marked := range []bool{false, true} {
		fixture := newProviderRegistrationFixture(t)
		seed := bytes.Repeat([]byte{37}, ed25519.SeedSize)
		if err := os.WriteFile(filepath.Join(fixture.dir, ".provider.key"), seed, 0600); err != nil {
			t.Fatal(err)
		}
		if marked {
			public := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
			marker := "urnetwork-provider-client-key-v1\n0x" + hex.EncodeToString(public) + "\n"
			if err := os.WriteFile(filepath.Join(fixture.dir, ".provider.key.identity"), []byte(marker), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var registered connect.Id
		hooks, stop := providerSelfRegistrationStop(&registered)
		if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
			t.Fatal("an interrupted first start did not finish by itself", marked, err)
		}
		posts, legacy, allocated, _ := fixture.counts()
		retained, err := os.ReadFile(filepath.Join(fixture.dir, ".provider.key"))
		if posts != 1 || legacy != 0 || allocated != 1 || err != nil || !bytes.Equal(seed, retained) {
			t.Fatalf("interrupted first start (marked=%v): posts=%d legacy=%d allocations=%d", marked, posts, legacy, allocated)
		}
	}
}

// Without the flag, a device keeps every refusal the custody rule makes: no
// sign-in, a sign-in that names no network principal, client history without
// its key, a key that differs from its marker, history beside the key, legacy
// adoption, and a capture launch, which needs its retained identity. None
// creates a key or reaches allocation.
func TestProviderSelfRegistrationKeepsCustodyRefusals(t *testing.T) {
	writePrivate := func(t *testing.T, path string, raw []byte) {
		t.Helper()
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	otherSeed := bytes.Repeat([]byte{41}, ed25519.SeedSize)
	otherMarker := "urnetwork-provider-client-key-v1\n0x" + hex.EncodeToString(ed25519.NewKeyFromSeed(otherSeed).Public().(ed25519.PublicKey)) + "\n"
	cases := []struct {
		name    string
		prepare func(t *testing.T, fixture *providerRegistrationFixture, settings *providerRunSettings)
		// the key stays absent
		keyless bool
	}{
		{"not signed in", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			if err := os.Remove(filepath.Join(fixture.dir, "jwt")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"empty sign-in", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, "jwt"), []byte("\n"))
		}, true},
		{"sign-in names a client", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, "jwt"), []byte(providerRegistrationTestToken(t, "00000000-0000-0000-0000-000000000901", "client")))
		}, true},
		{"client credential without its key", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider.jwt"), []byte(providerRegistrationTestToken(t, "00000000-0000-0000-0000-000000000901", "retained")))
		}, true},
		{"proxy credential without its key", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider-0123456789abcdef.jwt"), []byte(providerRegistrationTestToken(t, "00000000-0000-0000-0000-000000000901", "retained")))
		}, true},
		{"request without its key", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider.jwt.registration"), []byte("{}"))
		}, true},
		{"rejection without its key", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider.jwt.rejected"), []byte("blocked"))
		}, true},
		{"unknown provider file", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider.unknown"), []byte("synthetic"))
		}, true},
		{"key differs from its marker", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider.key"), bytes.Repeat([]byte{43}, ed25519.SeedSize))
			writePrivate(t, filepath.Join(fixture.dir, ".provider.key.identity"), []byte(otherMarker))
		}, false},
		{"first-send anchor beside the key", func(t *testing.T, fixture *providerRegistrationFixture, _ *providerRunSettings) {
			writePrivate(t, filepath.Join(fixture.dir, ".provider.key"), otherSeed)
			writePrivate(t, filepath.Join(fixture.dir, ".provider.key.identity"), []byte(otherMarker))
			writePrivate(t, filepath.Join(fixture.dir, ".provider.jwt.registration.started"), []byte("synthetic anchor"))
		}, false},
		{"legacy adoption", func(t *testing.T, _ *providerRegistrationFixture, settings *providerRunSettings) {
			settings.adoptLegacyProviderKey = true
		}, true},
		{"capture launch", func(t *testing.T, fixture *providerRegistrationFixture, settings *providerRunSettings) {
			profile, _ := providerWorkCaptureFixture(t)
			profile.ApiUrl = fixture.server.URL
			path, digest := writeProviderWorkCaptureFixture(t, profile)
			settings.workCapturePath, settings.workCaptureSha256, settings.requireWorkCapture = path, digest, true
		}, true},
	}
	for _, c := range cases {
		fixture := newProviderRegistrationFixture(t)
		settings := fixture.settings(false)
		c.prepare(t, fixture, &settings)
		var registered connect.Id
		hooks, stop := providerSelfRegistrationStop(&registered)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		err := settings.run(context.WithValue(ctx, providerRegistrationHooksKey{}, hooks), &providerRefusedWriter{})
		cancel()
		posts, legacy, allocated, _ := fixture.counts()
		if err == nil || errors.Is(err, stop) || posts != 0 || legacy != 0 || allocated != 0 {
			t.Fatalf("%s: a refused state registered: posts=%d legacy=%d allocations=%d error=%v", c.name, posts, legacy, allocated, err)
		}
		if _, statErr := os.Stat(filepath.Join(fixture.dir, ".provider.key")); c.keyless && !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("%s: a refused state created a provider key", c.name)
		}
	}
}
