//go:build linux || darwin

// A provider registration that declares provide intent falls back to the
// request without it only on the refusal of an api from before the
// declaration (server c5aff331d), keeps the request it sent durable, and binds
// one request with either api.
package clientauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

func readProvideIntentTestRecord(t *testing.T, fixture *registrationTestFixture) registrationRecord {
	t.Helper()
	raw, err := os.ReadFile(fixture.clientPath + ".registration")
	if err != nil {
		t.Fatal(err)
	}
	var record registrationRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

// Whether the record and the first-send anchor on disk name exactly one request,
// declaring provide intent or not. A record without the declaration then has
// the bytes, and its anchor the bytes, that a build from before the
// declaration keeps for the same request, so a release rolled back reads them.
func provideIntentTestCustodyIs(t *testing.T, fixture *registrationTestFixture, provideIntent bool) bool {
	t.Helper()
	raw, err := os.ReadFile(fixture.clientPath + ".registration")
	if err != nil {
		t.Fatal(err)
	}
	record := readProvideIntentTestRecord(t, fixture)
	anchor, err := os.ReadFile(fixture.clientPath + ".registration.started")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := registrationOperationAnchor(&record)
	if err != nil {
		t.Fatal(err)
	}
	return record.Request.ProvideIntent == provideIntent && bytes.Contains(raw, []byte("provide_intent")) == provideIntent && bytes.Equal(anchor, expected)
}

func provideIntentTestBodies(fixture *registrationTestFixture) [][]byte {
	fixture.stateLock.Lock()
	defer fixture.stateLock.Unlock()
	bodies := make([][]byte, len(fixture.bodies))
	copy(bodies, fixture.bodies)
	return bodies
}

func declaresProvideIntent(body []byte) bool {
	return bytes.HasSuffix(body, []byte(`,"provide_intent":true}`))
}

// Only the older api's exact reply is the refusal: 400 with the router's fixed
// text, alone or as every leaf of the error.
func TestProvideIntentRefusedByOlderApiMatchesOnlyItsReply(t *testing.T) {
	refusal := func() error {
		return &connect.HttpStatusError{StatusCode: http.StatusBadRequest, Status: "400 Bad Request", Body: []byte("Invalid request body.\n")}
	}
	cases := []struct {
		err  error
		want bool
	}{
		{refusal(), true},
		{&connect.HttpStatusError{StatusCode: http.StatusBadRequest, Body: []byte("Invalid request body.")}, true},
		{fmt.Errorf("synthetic wrap: %w", refusal()), true},
		{errors.Join(refusal(), refusal()), true},
		{nil, false},
		{(*connect.HttpStatusError)(nil), false},
		{&connect.HttpStatusError{StatusCode: http.StatusBadRequest, Body: []byte("request body must not be null\n")}, false},
		{&connect.HttpStatusError{StatusCode: http.StatusBadRequest, Body: []byte("The request body could not be read.\n")}, false},
		{&connect.HttpStatusError{StatusCode: http.StatusBadRequest}, false},
		{&connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Body: []byte("Invalid request body.\n")}, false},
		{&connect.HttpStatusError{StatusCode: http.StatusInternalServerError, Body: []byte("Invalid request body.\n")}, false},
		{&connect.HttpStatusError{StatusCode: http.StatusTooManyRequests, Body: []byte("Invalid request body.\n")}, false},
		{errors.Join(refusal(), &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable}), false},
		{errors.Join(refusal(), errors.New("synthetic hard sibling")), false},
		{errors.New("Invalid request body."), false},
	}
	for i, c := range cases {
		if got := provideIntentRefusedByOlderApi(c.err); got != c.want {
			t.Errorf("case %d (%v): refused by older api = %t, want %t", i, c.err, got, c.want)
		}
	}
}

// With an api from before provide intent, the declared request is refused at
// decoding, and the same registration is sent once more without it: today's
// request. The record and its first-send anchor name the request sent and
// bound, as a build from before the declaration keeps them, and a restart takes
// the client from custody.
func TestProviderRegistrationFallsBackWithoutProvideIntentOnOlderApi(t *testing.T) {
	fixture := newRegistrationTestFixture(t)
	fixture.scope = providerRegistrationTestScope(fixture)
	fixture.olderApi = true
	token, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, true)
	if err != nil || token == "" {
		t.Fatalf("the provider did not register with the older api: %v", err)
	}
	bodies := provideIntentTestBodies(fixture)
	if len(bodies) != 2 || !declaresProvideIntent(bodies[0]) || declaresProvideIntent(bodies[1]) {
		t.Fatalf("requests = %q, want the declared request, then one without the declaration", bodies)
	}
	if !bytes.Equal(fixture.requestBytes(), bodies[1]) {
		t.Fatal("the older api bound a request other than the one without the declaration")
	}
	var declared, sent sdk.RegisterNetworkClientArgs
	if json.Unmarshal(bodies[0], &declared) != nil || json.Unmarshal(bodies[1], &sent) != nil || sent.RegistrationId != declared.RegistrationId || sent.ScopeSha256 != declared.ScopeSha256 {
		t.Fatal("the fallback changed the registration id or scope")
	}
	record := readProvideIntentTestRecord(t, fixture)
	want, err := sdk.EncodeNetworkClientRegistration(&record.Request)
	if err != nil || !bytes.Equal(want, bodies[1]) || record.ClientId != testClientId || record.DeviceId != testDeviceId {
		t.Fatal("the record does not name the request the older api bound, with its identity")
	}
	if !provideIntentTestCustodyIs(t, fixture, false) {
		t.Fatal("the custody is not what a build from before provide intent keeps for the request bound")
	}
	if token, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, false); err != nil || token == "" || fixture.postCount() != 2 {
		t.Fatalf("a restart did not take the registered client from custody: %v", err)
	}
}

// A reply lost after the request without the declaration is replayed with its
// exact bytes, also once the api accepts the declaration: the request an api
// bound is never sent again in its other form, which it would refuse as a
// changed request. Stopped between writing the record and its anchor, the
// record that dropped the declaration is admitted against the declared anchor.
func TestProviderRegistrationFallbackReplaysItsRequestAfterTheApiUpdates(t *testing.T) {
	fixture := newRegistrationTestFixture(t)
	fixture.scope = providerRegistrationTestScope(fixture)
	fixture.olderApi = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fixture.onCommit = cancel
	if _, _, err := LoadOrRegisterClientJwt(ctx, fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("the lost reply of the request without the declaration was not its cancellation: %v", err)
	}
	record := readProvideIntentTestRecord(t, fixture)
	if record.ClientId != "" || !provideIntentTestCustodyIs(t, fixture, false) {
		t.Fatal("the custody does not name the unresolved request without the declaration")
	}
	declared := record
	declared.Request.ProvideIntent = true
	declaredAnchor, err := registrationOperationAnchor(&declared)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.clientPath+".registration.started", declaredAnchor, 0600); err != nil {
		t.Fatal(err)
	}
	fixture.stateLock.Lock()
	fixture.olderApi = false
	fixture.stateLock.Unlock()
	token, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, false)
	if err != nil || token == "" {
		t.Fatalf("the updated api did not resume the bound request: %v", err)
	}
	bodies := provideIntentTestBodies(fixture)
	if len(bodies) != 3 || !declaresProvideIntent(bodies[0]) || !bytes.Equal(bodies[1], bodies[2]) || !bytes.Equal(fixture.requestBytes(), bodies[1]) {
		t.Fatalf("requests = %q, want the declared request, then the request without it twice", bodies)
	}
}

// A completed refusal of the request without the declaration binds nothing:
// the record declares provide intent again, and once the api accepts it, the
// next attempt registers with it.
func TestProviderRegistrationCompletedRefusalWithoutProvideIntentDeclaresItAgain(t *testing.T) {
	fixture := newRegistrationTestFixture(t)
	fixture.scope = providerRegistrationTestScope(fixture)
	fixture.olderApi = true
	fixture.refusalCode = "client_limit"
	_, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, true)
	var refused *RegistrationRefusedError
	if !errors.As(err, &refused) || refused.Code != "client_limit" || fixture.postCount() != 2 {
		t.Fatalf("the completed refusal was not returned after one fallback: %v", err)
	}
	if record := readProvideIntentTestRecord(t, fixture); record.ClientId != "" || !provideIntentTestCustodyIs(t, fixture, true) {
		t.Fatal("the custody did not declare provide intent again after a refusal that bound nothing")
	}
	fixture.stateLock.Lock()
	fixture.olderApi = false
	fixture.stateLock.Unlock()
	token, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, false)
	if err != nil || token == "" {
		t.Fatalf("the updated api did not register the declared request: %v", err)
	}
	bodies := provideIntentTestBodies(fixture)
	if len(bodies) != 3 || !bytes.Equal(bodies[0], bodies[2]) || !bytes.Equal(fixture.requestBytes(), bodies[0]) {
		t.Fatalf("requests = %q, want the declared request bound by the updated api", bodies)
	}
}

// Every other refusal is the caller's as before: one request, no fallback, and
// the record keeps its declared request.
func TestProviderRegistrationOtherRefusalsDoNotFallBack(t *testing.T) {
	cases := []struct {
		status      int
		body        string
		refusalCode string
	}{
		{status: http.StatusBadRequest, body: "request body must not be null"},
		{status: http.StatusBadRequest, body: "The request body could not be read."},
		{status: http.StatusBadRequest},
		{status: http.StatusConflict, body: "Invalid request body."},
		{status: http.StatusNotFound},
		{status: http.StatusTooManyRequests},
		{status: http.StatusServiceUnavailable, body: "Invalid request body."},
		{refusalCode: "client_limit"},
		{refusalCode: "invalid_request"},
	}
	for i, c := range cases {
		fixture := newRegistrationTestFixture(t)
		fixture.scope = providerRegistrationTestScope(fixture)
		fixture.status, fixture.statusBody, fixture.refusalCode = c.status, c.body, c.refusalCode
		if _, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, true); err == nil {
			t.Errorf("case %d: the refusal registered", i)
		}
		if posts := fixture.postCount(); posts != 1 {
			t.Errorf("case %d: %d requests, want one, without a fallback", i, posts)
		}
		if record := readProvideIntentTestRecord(t, fixture); !record.Request.ProvideIntent {
			t.Errorf("case %d: the record dropped its declared request", i)
		}
	}
}

// A request without the declaration has nothing to drop: the older api's
// refusal of it is returned as it is.
func TestValidatorRegistrationOlderApiRefusalDoesNotFallBack(t *testing.T) {
	fixture := newRegistrationTestFixture(t)
	fixture.status, fixture.statusBody = http.StatusBadRequest, "Invalid request body."
	_, err := fixture.register(t.Context(), true, registrationHooks{})
	var status *connect.HttpStatusError
	if !errors.As(err, &status) || status.StatusCode != http.StatusBadRequest || fixture.postCount() != 1 {
		t.Fatalf("a request without the declaration fell back or lost its refusal: %v", err)
	}
}

// The first-send anchor admits a record changed in one way only: a provider's
// request that dropped the declaration. Any other change of the request, scope
// or role, and a declaration added after the first send, is refused.
func TestRegistrationAnchorAdmitsOnlyTheDroppedDeclaration(t *testing.T) {
	fixture := newRegistrationTestFixture(t)
	fixture.scope = providerRegistrationTestScope(fixture)
	fixture.refusalCode = "synthetic_stop"
	if _, _, err := LoadOrRegisterClientJwt(t.Context(), fixture.api, fixture.networkPath, fixture.clientPath, "provider", fixture.scope, true); err == nil {
		t.Fatal("the synthetic refusal registered")
	}
	declared := readProvideIntentTestRecord(t, fixture)
	anchor, err := os.ReadFile(fixture.clientPath + ".registration.started")
	if err != nil || !declared.Request.ProvideIntent {
		t.Fatal("the provider's first send did not declare provide intent")
	}
	dropped := declared
	dropped.Request.ProvideIntent = false
	changed := dropped
	changed.Request.RegistrationId = strings.Repeat("56", 32)
	otherDescription := dropped
	otherDescription.Request.DeviceDescription = "synthetic other"
	validator := dropped
	validator.Scope.ClientRole = "validator-measurement-v1"
	for _, c := range []struct {
		record registrationRecord
		want   bool
	}{{declared, true}, {dropped, true}, {changed, false}, {otherDescription, false}, {validator, false}} {
		if got, err := registrationOperationAnchorMatches(&c.record, anchor); err != nil || got != c.want {
			t.Errorf("anchor admits %+v = %t (%v), want %t", c.record.Request, got, err, c.want)
		}
	}
	droppedAnchor, err := registrationOperationAnchor(&dropped)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := registrationOperationAnchorMatches(&declared, droppedAnchor); err != nil || got {
		t.Error("the anchor of a request without the declaration admitted the declared request")
	}
}
