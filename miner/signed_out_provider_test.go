//go:build linux || darwin

// A signed-out provider, the real sign-in command and the real runner: a new
// sign-in makes the device provide again, nothing else does. All identities
// are synthetic.
package miner

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docopt/docopt-go"

	"github.com/urnetwork/connect"

	"github.com/urfoundation/sn/clientauth"
)

// The slot's client was signed out: the custody write of a running miner's
// AuthLogout.
func signOutProviderSlot(t *testing.T, dir string, slot string) {
	t.Helper()
	owner, err := clientauth.OpenProviderClientKey(t.Context(), filepath.Join(dir, ".provider.key"), clientauth.ProviderClientKeyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(owner.RejectClientJwt(filepath.Join(dir, slot)), owner.Close()); err != nil {
		t.Fatal(err)
	}
}

// `provider login <code>` against the fixture.
func signInWithCode(t *testing.T, fixture *providerRegistrationFixture, more docopt.Opts) {
	t.Helper()
	fixture.deviceHandler = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/code-login" {
			t.Errorf("the sign-in called %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"by_jwt": providerRegistrationTestToken(t, "", "second sign-in")})
	}
	opts := docopt.Opts{"auth": true, "-f": true, "<auth_code>": "synthetic-code", "--api_url": fixture.server.URL}
	for name, value := range more {
		opts[name] = value
	}
	if err := auth(opts); err != nil {
		t.Fatal(err)
	}
}

func signedOutProviderDirs(t *testing.T, dir string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(dir, "provider-signed-out-*"))
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

func requireClientRevoked(t *testing.T, err error) {
	t.Helper()
	var refused *clientauth.RegistrationRefusedError
	if !errors.As(err, &refused) || refused.Code != "client_revoked" {
		t.Fatal("a signed-out provider started", err)
	}
}

// The root cause: the block names the device's one identity for good, and the
// sign-in that the refusal asks for left it in place, so the device never
// provided again. The sign-in sets it aside whole, and the start registers a
// new client.
func TestSignedOutProviderProvidesAgainAfterANewSignIn(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	var registered connect.Id
	hooks, stop := providerSelfRegistrationStop(&registered)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	first := registered
	seed, err := os.ReadFile(filepath.Join(fixture.dir, ".provider.key"))
	if err != nil {
		t.Fatal(err)
	}
	// what a slot keeps beside its credential, and the device beside its key
	consents := filepath.Join(fixture.dir, ".provider.jwt.wallet-consent")
	if err := os.Mkdir(consents, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(consents, "history.json"), filepath.Join(fixture.dir, ".provider.cert"), filepath.Join(fixture.dir, ".provider.extender.key")} {
		if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	signOutProviderSlot(t, fixture.dir, ".provider.jwt")
	requireClientRevoked(t, fixture.run(t.Context(), false, hooks))

	signInWithCode(t, fixture, nil)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal("a signed-out provider didn't start after a new sign-in", err)
	}
	if _, _, allocated, _ := fixture.counts(); allocated != 2 || registered == first {
		t.Fatalf("allocations=%d client=%s, want a second client", allocated, registered)
	}
	dirs := signedOutProviderDirs(t, fixture.dir)
	if len(dirs) != 1 {
		t.Fatalf("set aside in %v, want one directory", dirs)
	}
	kept, err := os.ReadFile(filepath.Join(dirs[0], ".provider.key"))
	if err != nil || !bytes.Equal(kept, seed) {
		t.Fatal("the old key wasn't kept", err)
	}
	for _, name := range []string{".provider.key.identity", ".provider.jwt.registration", ".provider.jwt.registration.started", ".provider.jwt.rejected", ".provider.jwt.wallet-consent/history.json", ".provider.cert", ".provider.extender.key"} {
		if _, err := os.Stat(filepath.Join(dirs[0], name)); err != nil {
			t.Fatal("the old identity wasn't kept whole", err)
		}
	}
	// the new provider is an ordinary one: its restart and a further sign-in
	// leave it alone
	second := registered
	signInWithCode(t, fixture, nil)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) || registered != second {
		t.Fatal("a sign-in replaced a working provider", err)
	}
	if dirs := signedOutProviderDirs(t, fixture.dir); len(dirs) != 1 {
		t.Fatalf("set aside in %v, want one directory", dirs)
	}
}

// No start brings a signed-out provider back by itself, and neither does a
// sign-in that no person made: the one auth-provide makes at every start, and
// one with a hotkey or with a password outside a terminal.
func TestSignedOutProviderStaysBlockedWithoutASignInByAPerson(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	var registered connect.Id
	hooks, stop := providerSelfRegistrationStop(&registered)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	signOutProviderSlot(t, fixture.dir, ".provider.jwt")
	for _, allow := range []bool{false, true, false} {
		requireClientRevoked(t, fixture.run(t.Context(), allow, hooks))
	}
	signInWithCode(t, fixture, docopt.Opts{"auth": false, "auth-provide": true})
	requireClientRevoked(t, fixture.run(t.Context(), false, hooks))
	if dirs := signedOutProviderDirs(t, fixture.dir); len(dirs) != 0 {
		t.Fatalf("set aside in %v without a sign-in by a person", dirs)
	}

	for name, c := range map[string]struct {
		opts     docopt.Opts
		terminal bool
		want     bool
	}{
		"code":                             {docopt.Opts{"auth": true}, false, true},
		"password in a terminal":           {docopt.Opts{"auth": true, "--user_auth": "synthetic"}, true, true},
		"password in a script":             {docopt.Opts{"auth": true, "--user_auth": "synthetic"}, false, false},
		"auth-provide in a terminal":       {docopt.Opts{"auth-provide": true}, true, false},
		"an operator's hotkey, a terminal": {docopt.Opts{"auth": true, "--hotkey_seed_file": "/synthetic"}, true, false},
	} {
		if got := signInByPerson(c.opts, c.terminal); got != c.want {
			t.Errorf("%s: a sign-in by a person = %t, want %t", name, got, c.want)
		}
	}
}

// Slots share one key, so with one slot blocked and another still registered
// nothing moves: the working slot keeps its client.
func TestSignInLeavesAnIdentityWithAWorkingSlot(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	var registered connect.Id
	hooks, stop := providerSelfRegistrationStop(&registered)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	working := filepath.Join(fixture.dir, ".provider-0123456789abcdef.jwt")
	credential := []byte(providerRegistrationTestToken(t, "00000000-0000-0000-0000-000000000901", "second slot"))
	if err := os.WriteFile(working, credential, 0600); err != nil {
		t.Fatal(err)
	}
	signOutProviderSlot(t, fixture.dir, ".provider.jwt")
	names := func() string {
		t.Helper()
		entries, err := os.ReadDir(fixture.dir)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".provider") || strings.HasPrefix(entry.Name(), "provider-") {
				names = append(names, entry.Name())
			}
		}
		return strings.Join(names, " ")
	}
	before := names()
	signInWithCode(t, fixture, nil)
	if after := names(); after != before {
		t.Fatalf("the sign-in changed the identity:\nbefore %s\nafter  %s", before, after)
	}
	if kept, err := os.ReadFile(working); err != nil || !bytes.Equal(kept, credential) {
		t.Fatal("the working slot lost its credential", err)
	}
	requireClientRevoked(t, fixture.run(t.Context(), false, hooks))
}
