// The economic monitor reads the wallet consent histories as the operator's
// monitor, with the operator secret, since the api answers them only to it and
// to admitted validators (owner decision 53, 2026-12-12). The policy names the
// secret's private file, never the secret.
package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

// Empty keeps the exact legacy policy bytes. A named secret file is an
// absolute canonical path of its own, and its endpoint carries a secret only
// over https or to a loopback api address.
func TestEconomicProviderWalletOperatorSecretPolicy(t *testing.T) {
	policy, _ := economicProviderAttemptPolicyFixture(t)
	legacy, err := json.Marshal(policy)
	if err != nil || bytes.Contains(legacy, []byte("wallet_operator_secret")) || policy.validate(economicConservationPolicy{}) != nil {
		t.Fatal("a policy without the operator secret changed or was refused", err)
	}
	policy.WalletOperatorSecret = filepath.Join(filepath.Dir(policy.AttemptAuthority.Path), "operator-secret")
	if err := policy.validate(economicConservationPolicy{}); err != nil {
		t.Fatal("a canonical operator secret path was refused", err)
	}
	for _, invalid := range []string{"operator-secret", policy.WalletOperatorSecret + "/", filepath.Dir(policy.WalletOperatorSecret) + "/./operator-secret", policy.AttemptAuthority.Path} {
		named := *policy
		named.WalletOperatorSecret = invalid
		if err := named.validate(economicConservationPolicy{}); err == nil {
			t.Fatalf("operator secret path %q was admitted", invalid)
		}
	}
	plain := *policy
	plain.WalletEndpoint = "http://synthetic-wallet.example"
	if err := plain.validate(economicConservationPolicy{}); err == nil {
		t.Fatal("the operator secret would travel over plain http")
	}
	loopback := *policy
	loopback.WalletEndpoint = "http://127.0.0.1:8080"
	if err := loopback.validate(economicConservationPolicy{}); err != nil {
		t.Fatal("a loopback api was refused the operator secret", err)
	}
}
