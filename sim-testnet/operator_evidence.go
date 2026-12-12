// The operators' verification evidence indexes (GET /verify/stats, GET
// /verify/proofs) name providers' client ids, so the server serves them only to
// the operator's monitor, with the operator secret, and to admitted validators
// (VALIDATOR.md §3.3; owner decision, 2026-12-12: "Sign-in only"). The
// simulator reads them as the operator's monitor does: each operator's vault
// holds a secret the simulator derives, and every read of an index sends it.
package main

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// The header the server reads the operator secret from.
const operatorEvidenceSecretHeader = "X-UR-Operator-Secret"

// An operator's evidence secret, derived from the deployment's wallet
// material, so every run of one deployment reads with the secret its
// operators hold.
func operatorEvidenceSecret(cfg *ResolvedConfig, operator int) string {
	secret := derive32(cfg, fmt.Sprintf("server/operator-%d/evidence-reader", operator))
	return hex.EncodeToString(secret[:])
}

// Writes the operator's evidence secret where the server reads the operator
// secret (vault provider_egress.yml, ingest_secret), after
// renderOperatorProviderEgressProbeIsolation removed any copied production
// credential. The provider probe stays disabled: only the simulator holds the
// secret, and no prober runs.
func renderOperatorEvidenceSecret(cfg *ResolvedConfig, operator int, operatorRoot string) error {
	b, err := yaml.Marshal(map[string]string{"ingest_secret": operatorEvidenceSecret(cfg, operator)})
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(operatorRoot, "vault", "provider_egress.yml"), b, 0o600)
}

// Whether an endpoint reads a verification evidence index.
func operatorEvidenceEndpoint(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	return err == nil && (parsed.Path == "/verify/stats" || parsed.Path == "/verify/proofs")
}

// The headers a read of endpoint at the operator sends: the operator's
// evidence secret for an evidence index, none for anything else.
func operatorEvidenceHeader(cfg *ResolvedConfig, operator int, endpoint string) http.Header {
	if cfg == nil || !operatorEvidenceEndpoint(endpoint) {
		return nil
	}
	header := http.Header{}
	header.Set(operatorEvidenceSecretHeader, operatorEvidenceSecret(cfg, operator))
	return header
}
