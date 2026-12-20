//go:build linux || darwin

// The operator's own readers send the operator secret with their attempt
// reads, only to the origins they are configured with (owner decisions 51
// and 55, 2026-12-12).
package validator

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// A configured origin's attempt reads carry the operator secret; another
// origin's carry nothing, and the source without the option sends none.
func TestProviderAttemptReadsSendTheOperatorSecretOnlyToItsOrigins(t *testing.T) {
	t.Parallel()
	type api struct {
		server *httptest.Server
		lock   sync.Mutex
		secret []string
	}
	serve := func() *api {
		self := &api{}
		self.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			self.lock.Lock()
			self.secret = append(self.secret, r.Header.Get("X-UR-Operator-Secret"))
			self.lock.Unlock()
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(self.server.Close)
		return self
	}
	operator, other := serve(), serve()
	bounds, _ := attemptReplayV2TestBounds()
	hash := attemptHex32(sha256.Sum256([]byte("operator secret read")))
	read := func(source *ProviderAttemptAuthoritySource, target *api) string {
		t.Helper()
		reader, err := source.attemptReader(target.server.URL, bounds, 64)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = reader.ReadMetadata(t.Context(), hash, 16)
		target.lock.Lock()
		defer target.lock.Unlock()
		if len(target.secret) == 0 {
			t.Fatal("the attempt read was not sent")
		}
		return target.secret[len(target.secret)-1]
	}

	plain := &ProviderAttemptAuthoritySource{}
	if read(plain, operator) != "" {
		t.Fatal("a source without the option sent an operator secret")
	}
	secret, err := plain.WithOperatorSecret("synthetic-operator-secret", []string{operator.server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if read(secret, operator) != "synthetic-operator-secret" {
		t.Fatal("the configured origin's read did not carry the operator secret")
	}
	if read(secret, other) != "" {
		t.Fatal("another origin's read carried the operator secret")
	}
	if read(plain, operator) != "" {
		t.Fatal("the option changed the source it was copied from")
	}
}

// The secret is one header line, and goes only to bare https origins, or to
// a loopback api address, each named once.
func TestProviderAttemptOperatorSecretRefusesUnsafeConfiguration(t *testing.T) {
	t.Parallel()
	source := &ProviderAttemptAuthoritySource{}
	if _, err := source.WithOperatorSecret("synthetic-operator-secret", []string{"https://api.example", "http://127.0.0.1:8080"}); err != nil {
		t.Fatal("https and loopback origins were refused", err)
	}
	for _, secret := range []string{"", "two\nlines", "with space"} {
		if _, err := source.WithOperatorSecret(secret, []string{"https://api.example"}); err == nil {
			t.Fatalf("operator secret %q was admitted", secret)
		}
	}
	for _, origins := range [][]string{
		nil,
		{"http://api.example"},
		{"https://api.example/sn"},
		{"https://api.example?x=1"},
		{"https://user@api.example"},
		{"https://api.example", "https://API.example"},
		{"api.example"},
	} {
		if err := ProviderAttemptOperatorOriginsAllowed(origins); err == nil {
			t.Fatalf("operator secret origins %q were admitted", origins)
		}
		if _, err := source.WithOperatorSecret("synthetic-operator-secret", origins); err == nil {
			t.Fatalf("operator secret origins %q were admitted", origins)
		}
	}
}
