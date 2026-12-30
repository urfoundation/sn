//go:build linux || darwin

// The api answers the attempt objects only to its monitor and admitted
// validators once its reads close (owner decision 51, 2026-12-12). A read or
// head of an api whose activation this validator holds carries its bearer and
// class token, or is not sent.
package validator

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/urfoundation/sn/v2026/protocol"
)

// With a class token the read carries both credentials. Without one it is not
// sent, and the caller gets errValidatorAPICredentialMissing to retry. An api
// with no installed identity is read as before, with neither.
func TestAttemptStreamV2HTTPReadsCarryTheValidatorCredential(t *testing.T) {
	t.Parallel()
	api := newValidatorAPIIdentityTestAPI(t, 9, time.Now)
	reader := newAttemptStreamV2HTTPTestReader(t, api.server.URL)
	hash := attemptHex32(sha256.Sum256([]byte("credential read")))
	sent := func() int {
		api.lock.Lock()
		defer api.lock.Unlock()
		return len(api.seen)
	}

	uninstall, err := installValidatorAPIIdentity(api.server.URL, &validatorAPIIdentity{credential: func() string { return "client-jwt" }, class: validatorClassTestTokens(t, "class-live")})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = reader.ReadMetadata(t.Context(), hash, 16)
	uninstall()
	if seen := api.lastHeaders(); seen.Get("Authorization") != "Bearer client-jwt" || seen.Get(protocol.ValidatorClassHeader) != "class-live" {
		t.Fatalf("a read carried %q and %q", seen.Get("Authorization"), seen.Get(protocol.ValidatorClassHeader))
	}

	api.failMints.Store(true)
	refused, err := newValidatorClassTokens(t.Context(), 9, api.server.URL, func() string { return "client-jwt" }, validatorAPIIdentityTestSigner(t, 9))
	if err != nil {
		t.Fatal(err)
	}
	uninstall, err = installValidatorAPIIdentity(api.server.URL, &validatorAPIIdentity{credential: func() string { return "client-jwt" }, class: refused})
	if err != nil {
		t.Fatal(err)
	}
	before := sent()
	_, err = reader.ReadMetadata(t.Context(), hash, 16)
	uninstall()
	if !errors.Is(err, errValidatorAPICredentialMissing) || sent() != before {
		t.Fatalf("a read without a class token was sent, or failed otherwise: %v", err)
	}

	before = sent()
	_, _ = reader.ReadMetadata(t.Context(), hash, 16)
	if seen := api.lastHeaders(); sent() != before+1 || seen.Get("Authorization") != "" || seen.Get(protocol.ValidatorClassHeader) != "" {
		t.Fatalf("a read of an api with no identity carried %q and %q", seen.Get("Authorization"), seen.Get(protocol.ValidatorClassHeader))
	}
}

// The writer's head carries the upload's bearer and the class token, and is
// not sent without a session credential.
func TestAttemptStreamV2HTTPHeadCarriesTheUploadCredential(t *testing.T) {
	t.Parallel()
	api := newValidatorAPIIdentityTestAPI(t, 9, time.Now)
	bounds, _ := attemptReplayV2TestBounds()
	credential := "client-jwt"
	writer, err := NewHTTPAttemptStreamV2Writer(api.server.URL, bounds, func() string { return credential })
	if err != nil {
		t.Fatal(err)
	}
	uninstall, err := installValidatorAPIIdentity(api.server.URL, &validatorAPIIdentity{credential: func() string { return "client-jwt" }, class: validatorClassTestTokens(t, "class-live")})
	if err != nil {
		t.Fatal(err)
	}
	defer uninstall()
	hash := attemptHex32(sha256.Sum256([]byte("credential head")))
	writer.head(t.Context(), "metadata", hash, 16)
	if seen := api.lastHeaders(); seen.Get("Authorization") != "Bearer client-jwt" || seen.Get(protocol.ValidatorClassHeader) != "class-live" {
		t.Fatalf("a head carried %q and %q", seen.Get("Authorization"), seen.Get(protocol.ValidatorClassHeader))
	}
	api.lock.Lock()
	before := len(api.seen)
	api.lock.Unlock()
	credential = ""
	if head := writer.head(t.Context(), "metadata", hash, 16); head != attemptObjectAbsent {
		t.Fatalf("a head without a session credential answered %d", head)
	}
	api.lock.Lock()
	after := len(api.seen)
	api.lock.Unlock()
	if after != before {
		t.Fatal("a head without a session credential was sent")
	}
}
