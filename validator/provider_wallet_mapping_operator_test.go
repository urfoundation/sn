// The wallet consent histories answer the operator's monitor only with the
// operator secret (owner decision 53, 2026-12-12: "Sign-in like Q1 now").
package validator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urfoundation/sn/protocol"
)

// A reader with the operator secret is served; one without it is refused
// once, without a retry, and stays without it.
func TestWalletMappingOperatorSecretReads(t *testing.T) {
	original, expected := walletMappingHttpFixture(t)
	raw, err := json.Marshal(struct {
		Originals []protocol.WalletMappingConsent `json:"originals"`
	}{Originals: []protocol.WalletMappingConsent{original}})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-UR-Operator-Secret") != "synthetic-operator-secret" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer endpoint.Close()
	reader, err := NewHttpWalletMappingReader(endpoint.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.CloseIdleConnections()
	if originals, verified, err := reader.Read(t.Context(), expected); originals != nil || verified != nil || err == nil || calls.Load() != 1 {
		t.Fatal("a reader without the operator secret was served, or retried its refusal", verified, err, calls.Load())
	}
	operator, err := reader.WithOperatorSecret("synthetic-operator-secret")
	if err != nil {
		t.Fatal(err)
	}
	defer operator.CloseIdleConnections()
	if originals, verified, err := operator.Read(t.Context(), expected); err != nil || len(originals) != 1 || originals[0] != original || verified == nil || calls.Load() != 2 {
		t.Fatal("the operator's reader was not served", verified, err)
	}
	if originals, _, err := reader.Read(t.Context(), expected); originals != nil || err == nil || calls.Load() != 3 {
		t.Fatal("the reader gained the operator secret of its copy", err)
	}
}

// Every history route is sent the secret: provider, network, delegation and
// global hotkey consent.
func TestWalletMappingOperatorSecretOnEveryHistoryRoute(t *testing.T) {
	var lock sync.Mutex
	secrets := map[string]string{}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		secrets[r.URL.Path] = r.Header.Get("X-UR-Operator-Secret")
		lock.Unlock()
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	}))
	defer endpoint.Close()
	reader, err := NewHttpWalletMappingReader(endpoint.URL)
	if err != nil {
		t.Fatal(err)
	}
	reader.wait = func(context.Context, time.Duration) error {
		t.Error("a refused history read was retried")
		return context.Canceled
	}
	operator, err := reader.WithOperatorSecret("synthetic-operator-secret")
	if err != nil {
		t.Fatal(err)
	}
	defer operator.CloseIdleConnections()
	_, providerExpected := walletMappingHttpFixture(t)
	_, networkExpected := networkWalletMappingHttpFixture(t)
	_, consentHashes := hotkeyConsentHttpChain(t, 1)
	_, delegationHashes := hotkeyDelegationHttpChain(t, 1, consentHashes[0])
	if _, _, err := operator.ReadBounded(t.Context(), providerExpected, 64*1024); err == nil {
		t.Fatal("a refused provider history was read")
	}
	if _, _, err := operator.ReadNetworkBounded(t.Context(), networkExpected, 64*1024); err == nil {
		t.Fatal("a refused network history was read")
	}
	if _, _, err := operator.ReadHotkeyDelegationBounded(t.Context(), hotkeyDelegationHttpExpected(delegationHashes[0], 1, 51), 64*1024); err == nil {
		t.Fatal("a refused delegation history was read")
	}
	if _, _, err := operator.ReadHotkeyConsentBounded(t.Context(), hotkeyConsentHttpExpected(t, consentHashes[0], 1, 55), 64*1024); err == nil {
		t.Fatal("a refused global consent history was read")
	}
	lock.Lock()
	defer lock.Unlock()
	for _, path := range []string{"/sn/wallet/consent/history", "/sn/wallet/network-consent/history", "/sn/wallet/hotkey-delegation/history", "/sn/wallet/hotkey-consent/history"} {
		if secret, ok := secrets[path]; !ok || secret != "synthetic-operator-secret" {
			t.Fatalf("%s was asked without the operator secret (asked %v)", path, ok)
		}
	}
}

// The secret travels over https, or to a loopback api address, as one line of
// visible ASCII, and only to the reader's own api.
func TestWalletMappingOperatorSecretRefusals(t *testing.T) {
	plain, err := NewHttpWalletMappingReader("http://api.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.OperatorSecretAllowed(); err == nil {
		t.Fatal("an http api that is not a loopback address may be sent the operator secret")
	}
	if _, err := plain.WithOperatorSecret("synthetic-operator-secret"); err == nil {
		t.Fatal("the operator secret would travel over plain http")
	}
	secure, err := NewHttpWalletMappingReader("https://api.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := secure.OperatorSecretAllowed(); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"", "synthetic operator", "synthetic\noperator", "synthetic\x7f", strings.Repeat("s", 4097)} {
		if _, err := secure.WithOperatorSecret(secret); err == nil {
			t.Fatalf("operator secret %q was accepted", secret)
		}
	}
	seen := map[string]string{}
	transport := &walletHistoryOperatorTransport{
		base: committedHttpTestTransport(func(r *http.Request) (*http.Response, error) {
			seen[r.URL.Scheme+"://"+r.URL.Host] = r.Header.Get("X-UR-Operator-Secret")
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody, Request: r}, nil
		}),
		scheme: "https",
		host:   "api.example",
		secret: "synthetic-operator-secret",
	}
	for _, target := range []string{"https://api.example/sn/wallet/consent/history", "https://other.example/sn/wallet/consent/history", "http://api.example/sn/wallet/consent/history"} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if request.Header.Get("X-UR-Operator-Secret") != "" {
			t.Fatal("the caller's request was changed")
		}
	}
	if seen["https://api.example"] != "synthetic-operator-secret" {
		t.Fatal("the reader's own api was not sent the operator secret")
	}
	if secret, ok := seen["https://other.example"]; !ok || secret != "" {
		t.Fatal("the operator secret went to another api")
	}
	if secret, ok := seen["http://api.example"]; !ok || secret != "" {
		t.Fatal("the operator secret went over plain http")
	}
}
