package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The server serves an operator's verification evidence indexes only to its
// monitor, with the operator secret, and to admitted validators (owner
// decision, 2026-12-12: "Sign-in only"). The simulator writes each operator a
// secret of its own and reads the indexes with it, as the monitor does; no
// other read carries it.
func TestOperatorEvidenceSecretIsRenderedAndSentToTheIndexesOnly(t *testing.T) {
	cfg := testResolvedConfig(t)
	root := t.TempDir()
	if err := renderOperatorEvidenceSecret(cfg, 1, root); err != nil {
		t.Fatal(err)
	}
	var credential struct {
		IngestSecret string `yaml:"ingest_secret"`
	}
	path := filepath.Join(root, "vault", "provider_egress.yml")
	if err := strictYAML(path, &credential); err != nil {
		t.Fatal(err)
	}
	if credential.IngestSecret != operatorEvidenceSecret(cfg, 1) || len(credential.IngestSecret) != 64 || operatorEvidenceSecret(cfg, 2) == credential.IngestSecret {
		t.Fatal("the operator's evidence secret is not its own 32-byte secret")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the evidence secret is not private: %v", err)
	}
	for endpoint, want := range map[string]bool{
		"http://127.0.0.1:18081/verify/stats?limit=100000": true,
		"http://127.0.0.1:18081/verify/proofs?limit=10000": true,
		"http://127.0.0.1:18081/verify/keys":               false,
		"http://127.0.0.1:18081/status":                    false,
	} {
		header := operatorEvidenceHeader(cfg, 1, endpoint)
		if got := header.Get(operatorEvidenceSecretHeader); (got == operatorEvidenceSecret(cfg, 1)) != want || (got == "") == want {
			t.Fatalf("%s carries %q", endpoint, got)
		}
	}
	if operatorEvidenceHeader(nil, 1, "http://127.0.0.1:18081/verify/proofs") != nil {
		t.Fatal("a read without a resolved configuration carries a secret")
	}

	// the live probe's reads: each operator's indexes with its own secret
	var lock sync.Mutex
	secrets := map[string]string{}
	probe := &liveScenarioProbe{cfg: cfg, client: &http.Client{Transport: scenarioOperatorTestTransport(func(request *http.Request) (*http.Response, error) {
		lock.Lock()
		secrets[request.URL.Host+request.URL.Path] = request.Header.Get(operatorEvidenceSecretHeader)
		lock.Unlock()
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
	})}}
	probe.readOperatorSurfaces(t.Context(), []string{"http://operator-1", "http://operator-2"})
	for operator, host := range []string{"operator-1", "operator-2"} {
		for path, indexed := range map[string]bool{"/verify/stats": true, "/verify/proofs": true, "/verify/keys": false, "/status": false} {
			got, read := secrets[host+path]
			if !read {
				t.Fatalf("%s%s was not read", host, path)
			}
			if want := operatorEvidenceSecret(cfg, operator+1); indexed && got != want || !indexed && got != "" {
				t.Fatalf("%s%s was read with %q", host, path, got)
			}
		}
	}
}
