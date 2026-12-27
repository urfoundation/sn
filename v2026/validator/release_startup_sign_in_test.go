//go:build linux || darwin

// The startup signs each origin operator in before its replay, and hands the
// session to the operator's runtime (docs/ATTEMPT-READS-SIGN-IN.md §1).
package validator

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urnetwork/connect/v2026"
)

// A mint's answer reaches a sign-in as held, absent (404: the api has no
// validator class), refused (another 4xx) or unavailable (5xx).
func TestValidatorClassAwaitReportsTheMintAnswer(t *testing.T) {
	t.Parallel()
	signer := validatorAPIIdentityTestSigner(t, 9)
	credential := func() string { return "client-jwt" }

	api := newValidatorAPIIdentityTestAPI(t, 9, time.Now)
	held, err := newValidatorClassTokens(t.Context(), 9, api.server.URL, credential, signer)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	if outcome, err := held.await(t.Context()); outcome != validatorClassHeld || err != nil {
		t.Fatalf("a minted class token was not held: outcome=%d err=%v", outcome, err)
	}
	if outcome, _ := held.await(t.Context()); outcome != validatorClassHeld || api.mints.Load() != 1 {
		t.Fatalf("a live token was minted again: outcome=%d mints=%d", outcome, api.mints.Load())
	}

	refusing := newValidatorAPIIdentityTestAPI(t, 9, time.Now)
	refusing.failMints.Store(true)
	refused, err := newValidatorClassTokens(t.Context(), 9, refusing.server.URL, credential, signer)
	if err != nil {
		t.Fatal(err)
	}
	defer refused.close()
	if outcome, err := refused.await(t.Context()); outcome != validatorClassRefused || err == nil || refused.absent() {
		t.Fatalf("a refused mint was not reported as refused: outcome=%d err=%v", outcome, err)
	}

	for _, answer := range []struct {
		status int
		want   validatorClassOutcome
	}{{http.StatusNotFound, validatorClassAbsent}, {http.StatusServiceUnavailable, validatorClassUnavailable}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(answer.status) }))
		t.Cleanup(server.Close)
		tokens, err := newValidatorClassTokens(t.Context(), 9, server.URL, credential, signer)
		if err != nil {
			t.Fatal(err)
		}
		outcome, _ := tokens.await(t.Context())
		absent := tokens.absent()
		tokens.close()
		if outcome != answer.want || absent != (answer.status == http.StatusNotFound) {
			t.Fatalf("a mint answered %d reached the sign-in as %d (absent=%t)", answer.status, outcome, absent)
		}
	}
}

// An api whose mint answers 404 has no validator class, so its reads are
// still open: a read that requires the validator's credentials is sent as it
// is, not refused for want of a class token.
func TestValidatorAPITransportSendsReadsWhereTheClassIsAbsent(t *testing.T) {
	t.Parallel()
	var lock sync.Mutex
	var seen http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == validatorClassMintPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		lock.Lock()
		seen = r.Header.Clone()
		lock.Unlock()
	}))
	t.Cleanup(server.Close)
	tokens, err := newValidatorClassTokens(t.Context(), 9, server.URL, func() string { return "client-jwt" }, validatorAPIIdentityTestSigner(t, 9))
	if err != nil {
		t.Fatal(err)
	}
	if outcome, _ := tokens.await(t.Context()); outcome != validatorClassAbsent {
		t.Fatalf("the mint's 404 was not absent: %d", outcome)
	}
	uninstall, err := installValidatorAPIIdentity(server.URL, &validatorAPIIdentity{credential: func() string { return "client-jwt" }, class: tokens})
	if err != nil {
		t.Fatal(err)
	}
	defer uninstall()
	client := &http.Client{Transport: validatorAPITransport(nil)}
	request, err := http.NewRequestWithContext(withValidatorAPICredentialRequired(t.Context()), http.MethodGet, server.URL+"/sn/attempt-artifact?kind=metadata&hash=0x00", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("a read of an api without the class was refused: %v", err)
	}
	response.Body.Close()
	lock.Lock()
	defer lock.Unlock()
	if seen == nil || seen.Get("Authorization") != "" || seen.Get(protocol.ValidatorClassHeader) != "" {
		t.Fatalf("a read of an api without the class carried %q and %q", seen.Get("Authorization"), seen.Get(protocol.ValidatorClassHeader))
	}
}

// A read refused for want of a credential is retried, in a production stage
// and at runtime alike; a hard cause beside it still fails.
func TestValidatorAPICredentialMissingIsRetryable(t *testing.T) {
	t.Parallel()
	missing := &url.Error{Op: "Get", URL: "https://api.example/sn/attempt-artifact", Err: errValidatorAPICredentialMissing}
	if !retryableProductionSteeringRead(missing) || !RetryableEvidenceTransportError(missing) {
		t.Fatal("a read without its credential yet is not retried")
	}
	if retryableProductionSteeringRead(errors.Join(missing, errors.New("synthetic hard cause"))) {
		t.Fatal("a missing credential hid a hard cause")
	}
}

// A fake operator api for one startup sign-in: it refreshes the client JWT,
// mints a class token for the consent of that session, and records each
// attempt read's headers.
type releaseStartupSignInTestAPI struct {
	server     *httptest.Server
	credential string
	refreshes  atomic.Int64
	mints      atomic.Int64
	lock       sync.Mutex
	reads      []http.Header
}

func newReleaseStartupSignInTestAPI(t *testing.T) *releaseStartupSignInTestAPI {
	t.Helper()
	claims := gojwt.MapClaims{"client_id": connect.NewId().String(), "device_id": connect.NewId().String(), "exp": time.Now().Add(24 * time.Hour).Unix()}
	credential, err := gojwt.NewWithClaims(gojwt.SigningMethodNone, claims).SignedString(gojwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	self := &releaseStartupSignInTestAPI{credential: credential}
	self.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/refresh":
			if r.Header.Get("Authorization") != "Bearer "+self.credential {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			self.refreshes.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"by_jwt": self.credential})
		case validatorClassMintPath:
			bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			intent, err := protocol.VerifyValidatorClassHeader(r.Header.Get(protocol.ValidatorClassIntentHeader))
			session, hashErr := protocol.ValidatorAttemptUploadSessionHash(bearer)
			if !ok || bearer != self.credential || err != nil || hashErr != nil || intent.SessionHash != session || intent.ReplicaNoID != 9 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			self.mints.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "class-for-startup", "expires_at": time.Now().Add(4 * time.Minute).UTC()})
		case "/sn/attempt-artifact":
			self.lock.Lock()
			self.reads = append(self.reads, r.Header.Clone())
			self.lock.Unlock()
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(self.server.Close)
	return self
}

func (self *releaseStartupSignInTestAPI) lastRead() http.Header {
	self.lock.Lock()
	defer self.lock.Unlock()
	if len(self.reads) == 0 {
		return nil
	}
	return self.reads[len(self.reads)-1]
}

// One required attempt read through the shared api transport.
func releaseStartupSignInTestRead(t *testing.T, origin string) error {
	t.Helper()
	client := &http.Client{Transport: validatorAPITransport(nil)}
	request, err := http.NewRequestWithContext(withValidatorAPICredentialRequired(t.Context()), http.MethodGet, origin+"/sn/attempt-artifact?kind=metadata&hash=0x00", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err == nil {
		response.Body.Close()
	}
	return err
}

// A non-production startup signs its origin operator in with its stored
// client JWT and mints the class before its replay, whose reads then carry
// both. The runtime takes the session, and the stored sign-in as its first,
// once; the startup's identity is gone by then.
func TestReleaseStartupSignsTheOriginInBeforeItsReplay(t *testing.T) {
	t.Parallel()
	api := newReleaseStartupSignInTestAPI(t)
	root := identityTestStateDir(t)
	key := ed25519.NewKeyFromSeed(append([]byte{0x41}, make([]byte, 31)...))
	op := OperatorConfig{NoID: 9, APIURL: api.server.URL, ClientKeySeedFile: filepath.Join(root, "client.seed"), NetworkJWTFile: filepath.Join(root, "network.jwt"), ClientJWTFile: filepath.Join(root, "client.jwt")}
	writeReleaseBootstrapV2TestFile(t, op.ClientKeySeedFile, key.Seed())
	writeReleaseBootstrapV2TestFile(t, op.ClientJWTFile, []byte(api.credential))
	cfg := &ReleaseConfig{ValidatorID: 3, Operators: []OperatorConfig{op}}
	fixture := newValidatorUploadAuthorityTestFixture(t)
	source := &releaseAttemptUploadSourceV2{activation: fixture.authority.Expected, maximumIntentSeconds: 25}
	copy(source.privateKey[:], key)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	signIn, err := signInReleaseStartupOperator(ctx, ctx, cfg, op, source)
	if err != nil {
		t.Fatal(err)
	}
	defer signIn.close()
	if err := signIn.awaitClass(ctx, cfg, op); err != nil || signIn.local() {
		t.Fatalf("the origin's class was not held before the replay: local=%t err=%v", signIn.local(), err)
	}
	if err := releaseStartupSignInTestRead(t, api.server.URL); err != nil {
		t.Fatal(err)
	}
	if seen := api.lastRead(); seen.Get("Authorization") != "Bearer "+api.credential || seen.Get(protocol.ValidatorClassHeader) != "class-for-startup" {
		t.Fatalf("the replay's read carried %q and %q", seen.Get("Authorization"), seen.Get(protocol.ValidatorClassHeader))
	}
	if api.refreshes.Load() != 1 || api.mints.Load() != 1 {
		t.Fatalf("the sign-in refreshed %d times and minted %d", api.refreshes.Load(), api.mints.Load())
	}

	if strategy, other, result := signIn.take(10); strategy != nil || other != nil || result != nil {
		t.Fatal("another operator's runtime took this session")
	}
	strategy, adopted, result := signIn.take(9)
	if strategy == nil || adopted == nil || result == nil || result.token != api.credential || result.failure != nil {
		t.Fatal("the runtime did not take the signed-in session")
	}
	defer func() {
		adopted.Close()
		strategy.Close()
	}()
	if strategy, other, result := signIn.take(9); strategy != nil || other != nil || result != nil {
		t.Fatal("the session was taken twice")
	}
	// The startup's identity serves every startup read until the workers
	// start, after the runtime took the session.
	if err := releaseStartupSignInTestRead(t, api.server.URL); err != nil {
		t.Fatal(err)
	}
	if seen := api.lastRead(); seen.Get("Authorization") != "Bearer "+api.credential || seen.Get(protocol.ValidatorClassHeader) != "class-for-startup" {
		t.Fatal("the startup's identity stopped serving reads at the handover")
	}
	signIn.removeIdentity()
	if err := releaseStartupSignInTestRead(t, api.server.URL); err != nil {
		t.Fatal(err)
	}
	if seen := api.lastRead(); seen.Get("Authorization") != "" || seen.Get(protocol.ValidatorClassHeader) != "" {
		t.Fatal("the startup's identity outlived its removal")
	}
	if api.refreshes.Load() != 1 {
		t.Fatalf("the handover refreshed again: %d", api.refreshes.Load())
	}
}

// A runtime's identity is installed once, when the workers start, and closed
// with the runtime; one never installed only ends its class tokens.
func TestReleaseOperatorAPIIdentityInstallsOnceAtWorkerStart(t *testing.T) {
	t.Parallel()
	api := newValidatorAPIIdentityTestAPI(t, 9, time.Now)
	identity := &releaseOperatorAPIIdentity{origin: api.server.URL, identity: &validatorAPIIdentity{credential: func() string { return "client-jwt" }, class: validatorClassTestTokens(t, "class-live")}}
	validatorAPIIdentityTestGet(t, api.server.URL+"/sn/artifact", "")
	if seen := api.lastHeaders(); seen.Get(protocol.ValidatorClassHeader) != "" {
		t.Fatal("a runtime identity served reads before the workers started")
	}
	if err := identity.install(); err != nil {
		t.Fatal(err)
	}
	if err := identity.install(); err == nil {
		t.Fatal("a runtime identity was installed twice")
	}
	validatorAPIIdentityTestGet(t, api.server.URL+"/sn/artifact", "")
	if seen := api.lastHeaders(); seen.Get("Authorization") != "Bearer client-jwt" || seen.Get(protocol.ValidatorClassHeader) != "class-live" {
		t.Fatal("the installed runtime identity did not serve reads")
	}
	identity.close()
	validatorAPIIdentityTestGet(t, api.server.URL+"/sn/artifact", "")
	if seen := api.lastHeaders(); seen.Get(protocol.ValidatorClassHeader) != "" {
		t.Fatal("a closed runtime identity still served reads")
	}
	if err := identity.install(); err == nil {
		t.Fatal("a closed runtime identity was installed again")
	}
	never := &releaseOperatorAPIIdentity{origin: api.server.URL, identity: &validatorAPIIdentity{credential: func() string { return "client-jwt" }, class: validatorClassTestTokens(t, "class-live")}}
	never.close()
	never.close()
}

// The startup signs in only the configured operators whose apis are the
// origins, each with its own activation.
func TestReleaseStartupSignInRefusesAnUnknownOrigin(t *testing.T) {
	t.Parallel()
	signIns := map[uint64]*releaseStartupSignIn{}
	cfg := &ReleaseConfig{ValidatorID: 3, Operators: []OperatorConfig{{NoID: 9, APIURL: "https://first.example"}}}
	if _, _, err := signInReleaseStartupOrigins(t.Context(), t.Context(), cfg, []string{"https://other.example"}, nil, signIns); err == nil {
		t.Fatal("an origin that differs from its operator signed in")
	}
	if _, _, err := signInReleaseStartupOrigins(t.Context(), t.Context(), cfg, []string{"https://first.example"}, nil, signIns); err == nil || len(signIns) != 0 {
		t.Fatal("an origin operator without an activation signed in")
	}
}
