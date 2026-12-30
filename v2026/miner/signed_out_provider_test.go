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
	"time"

	"github.com/docopt/docopt-go"

	"github.com/urnetwork/connect/v2026"

	"github.com/urfoundation/sn/v2026/clientauth"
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
		"password typed in a terminal":     {docopt.Opts{"auth": true, "--user_auth": "synthetic"}, true, true},
		"password given in a terminal":     {docopt.Opts{"auth": true, "--user_auth": "synthetic", "--password": "synthetic"}, true, false},
		"password in a script":             {docopt.Opts{"auth": true, "--user_auth": "synthetic"}, false, false},
		"auth-provide in a terminal":       {docopt.Opts{"auth-provide": true}, true, false},
		"an operator's hotkey, a terminal": {docopt.Opts{"auth": true, "--hotkey_seed_file": "/synthetic"}, true, false},
	} {
		if got := signInByPerson(c.opts, c.terminal); got != c.want {
			t.Errorf("%s: a sign-in by a person = %t, want %t", name, got, c.want)
		}
	}
}

// Every place that speaks about a signed-out device names the sign-in, never
// a backup or an unfinished registration: the old identity is refused for good,
// so neither helps.
func TestSignedOutProviderIsToldToSignInAgain(t *testing.T) {
	dir := phase2State(t)
	cliRun = func(string, ...string) (string, error) { return "", errors.New("no service manager in tests") }
	defer func() { cliRun = defaultCliRun }()
	jwtPath := filepath.Join(dir, "jwt")
	writeState(t, dir, "jwt", fakeJwt(map[string]any{"network_name": "synthetic"}))
	writeState(t, dir, ".provider.key", strings.Repeat("k", 32))
	writeState(t, dir, ".provider.jwt.rejected", "blocked")
	refused := error(&clientauth.RegistrationRefusedError{Code: "client_revoked"})
	require := func(place string, said string, want string) {
		t.Helper()
		if !strings.Contains(said, want) {
			t.Errorf("%s: %q, want %q", place, said, want)
		}
		for _, wrong := range []string{"backup", "Restore", "restore", "didn't finish", "incomplete"} {
			if strings.Contains(said, wrong) {
				t.Errorf("%s speaks of %q: %q", place, wrong, said)
			}
		}
	}

	// a person's start, and a service's, which goes on to register after the
	// next sign-in
	var out, errOut bytes.Buffer
	if !signedOutProviderStart(readMinerDevice(), true, &errOut) {
		t.Fatal("a signed-out provider's start wasn't stopped")
	}
	require("start", errOut.String(), signedOutProviderStartText)
	if signedOutProviderStart(readMinerDevice(), false, &errOut) || !providePreflight(docopt.Opts{}, true, nil, &out, &errOut) {
		t.Fatal("a service's start was stopped")
	}

	// the end of a run
	for _, err := range []error{refused, nil} {
		out.Reset()
		var log bytes.Buffer
		ui := &startTerminalUi{out: &out, log: &log, stop: make(chan struct{}), stopped: make(chan struct{})}
		close(ui.stopped)
		ui.finish(err, false)
		require("finish", out.String(), signedOutProviderStartText)
	}

	// the log of a service
	event := providerAuthenticationRecoveryEvent(refused, jwtPath)
	if event != providerSignedOut {
		t.Fatalf("event = %d, want the signed-out one", event)
	}
	sink := &providerDiagnosticRecorder{records: make(chan []byte, 1)}
	newProviderDiagnosticTestOwner(t, sink).observe(event, 0, true, refused, 0, nil)
	record := string(sink.next(t))
	require("log", record, signedOutProviderStartText)
	if !strings.Contains(record, `"event":"signed_out"`) {
		t.Errorf("log = %s", record)
	}

	// status
	report, code := buildMinerStatusReport(time.Now())
	if report.State != "needs_setup" || code != minerExitNeedsSetup || report.Next != "provider setup" {
		t.Errorf("status = %s/%d/%q", report.State, code, report.Next)
	}
	out.Reset()
	statusCmd(docopt.Opts{}, &out)
	require("status", out.String(), "signed out")

	// setup doesn't offer the old sign-in: only a new one helps
	out.Reset()
	errOut.Reset()
	if code := setupCmd(docopt.Opts{"--yes": true}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "auth code") {
		t.Errorf("setup = %d %q", code, errOut.String())
	}
	require("setup", out.String(), signedOutProviderSetupText)

	// a working slot beside the blocked one: a sign-in wouldn't help, so the
	// old answers stay
	writeState(t, dir, ".provider-0123456789abcdef.jwt", "synthetic")
	if readMinerDevice().signedOut || providerAuthenticationRecoveryEvent(refused, jwtPath) != providerStartupRecoveryRequired {
		t.Error("a device with a working slot reads as signed out")
	}
}

// A sign-in that changes nothing for a signed-out provider says what does.
func TestSignInThatLeavesASignedOutProviderSaysWhy(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	var registered connect.Id
	hooks, stop := providerSelfRegistrationStop(&registered)
	if err := fixture.run(t.Context(), false, hooks); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	jwtPath := filepath.Join(fixture.dir, "jwt")
	password := docopt.Opts{"auth": true, "--user_auth": "synthetic", "--password": "synthetic"}
	var out bytes.Buffer
	if err := setAsideSignedOutProvider(password, jwtPath, &out); err != nil || out.Len() != 0 {
		t.Fatalf("a sign-in for a working provider said %q, %v", out.String(), err)
	}

	signOutProviderSlot(t, fixture.dir, ".provider.jwt")
	if err := setAsideSignedOutProvider(password, jwtPath, &out); err != nil || out.String() != signedOutProviderSignInText+"\n" {
		t.Fatalf("a password on the command line: %q, %v", out.String(), err)
	}

	// the provider still runs and owns its key
	owner, err := clientauth.OpenProviderClientKey(t.Context(), filepath.Join(fixture.dir, ".provider.key"), clientauth.ProviderClientKeyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	code := docopt.Opts{"auth": true, "<auth_code>": "synthetic-code"}
	err = setAsideSignedOutProvider(code, jwtPath, &out)
	if closeErr := owner.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err == nil || err.Error() != signedOutProviderRunningText {
		t.Fatalf("a sign-in beside a running provider: %v", err)
	}
	if dirs := signedOutProviderDirs(t, fixture.dir); len(dirs) != 0 {
		t.Fatalf("set aside in %v", dirs)
	}
	if err := setAsideSignedOutProvider(code, jwtPath, &out); err != nil || len(signedOutProviderDirs(t, fixture.dir)) != 1 {
		t.Fatal("the stopped provider wasn't set aside", err)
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

// `provider auth --operator` signs in to one operator, whose identity has its
// own directory: a code sets that one aside when it was signed out, and a
// hotkey, which no person types, doesn't. The device's other identity stays.
func TestOperatorSignInSetsItsSignedOutProviderAside(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("URNETWORK_STATE_DIR", base)
	operator := newTestWalletOperator(t, testAliceKeypair(t))
	operator.setList(t, operator.operator("local.example"))
	dir := filepath.Dir(operatorJwtPath(base, "local.example"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity := map[string]string{".provider.key": strings.Repeat("k", 32), ".provider.jwt.rejected": "blocked"}
	for _, of := range []string{base, dir} {
		for name, text := range identity {
			if err := os.WriteFile(filepath.Join(of, name), []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	signIn := func(how string) string {
		t.Helper()
		opts := parseArgsForTest(t, []string{"auth", "--operator=local.example", how, "--operators-url=" + operator.listUrl(), "-f"})
		var out bytes.Buffer
		if err := operatorAuth(t.Context(), opts, testNoLoginPrompts(t), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	if out := signIn("--hotkey_seed_file=" + writeTestSeedFile(t, testAliceSeedHex)); !strings.Contains(out, signedOutProviderSignInText) || len(signedOutProviderDirs(t, dir)) != 0 {
		t.Fatalf("a hotkey's sign-in set aside %v and said %q", signedOutProviderDirs(t, dir), out)
	}
	out := signIn(testAuthCode)
	dirs := signedOutProviderDirs(t, dir)
	if len(dirs) != 1 || !strings.Contains(out, dirs[0]) {
		t.Fatalf("a code's sign-in set aside %v and said %q, want one directory and its name", dirs, out)
	}
	for name, text := range identity {
		if kept, err := os.ReadFile(filepath.Join(dirs[0], name)); err != nil || string(kept) != text {
			t.Fatalf("%s wasn't kept: %q, %v", name, kept, err)
		}
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s stayed: %v", name, err)
		}
		if other, err := os.ReadFile(filepath.Join(base, name)); err != nil || string(other) != text {
			t.Fatalf("the device's other identity changed: %s %q, %v", name, other, err)
		}
	}
	if dirs := signedOutProviderDirs(t, base); len(dirs) != 0 {
		t.Fatalf("the device's other identity was set aside in %v", dirs)
	}
}
