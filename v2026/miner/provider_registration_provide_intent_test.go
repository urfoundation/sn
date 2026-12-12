//go:build linux || darwin

// A provider registers with an api from before provide intent (server
// c5aff331d), which refuses the declaration, and with one that accepts it
// (05e6ec401), through the real runner, sdk and HTTP fixture.
package miner

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Whether an api from before provide intent (server c5aff331d) refuses the
// body at decoding: its versioned request admits only these names, and its
// router answers any other with 400 "Invalid request body." before it
// authenticates the request or reads a binding.
func olderApiRefusesRegistrationBody(body []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return true
	}
	for name := range fields {
		switch name {
		case "schema", "registration_id", "scope_sha256", "description", "device_spec":
		default:
			return true
		}
	}
	return false
}

func providerRegistrationTestDeclares(body []byte) bool {
	return bytes.HasSuffix(body, []byte(`,"provide_intent":true}`))
}

// The versioned requests and the one request bound, under the fixture's lock.
func (self *providerRegistrationFixture) versionedBodies(t *testing.T) ([][]byte, []byte) {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	bodies := make([][]byte, len(self.bodies))
	copy(bodies, self.bodies)
	if len(self.requests) != 1 {
		return bodies, nil
	}
	for _, bound := range self.requests {
		return bodies, bytes.Clone(bound)
	}
	return bodies, nil
}

// The older api refuses the declared request once, and the same attempt
// registers without the declaration: no wait, no recovery.
func TestProviderRegistrationOlderApiFallsBackWithoutProvideIntent(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	fixture.olderApi = true
	if waits := testingProviderRegistrationRetryWaits(t, fixture); len(waits) != 0 {
		t.Fatalf("waits = %v, want none: the fallback is the same attempt", waits)
	}
	bodies, bound := fixture.versionedBodies(t)
	if len(bodies) != 2 || !providerRegistrationTestDeclares(bodies[0]) || providerRegistrationTestDeclares(bodies[1]) || !bytes.Equal(bound, bodies[1]) {
		t.Fatalf("requests = %q, bound %q: want one refused declared request, then one bound without it", bodies, bound)
	}
}

// The newer api takes the declared request: one request, no fallback.
func TestProviderRegistrationNewerApiTakesProvideIntentWithoutRetry(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	if waits := testingProviderRegistrationRetryWaits(t, fixture); len(waits) != 0 {
		t.Fatalf("waits = %v, want none", waits)
	}
	bodies, bound := fixture.versionedBodies(t)
	if len(bodies) != 1 || !providerRegistrationTestDeclares(bodies[0]) || !bytes.Equal(bound, bodies[0]) {
		t.Fatalf("requests = %q, bound %q: want the declared request alone", bodies, bound)
	}
}

// Every other refusal stays the provider's recovery as before, and the
// fallback is sent once at most.
func TestProviderRegistrationOtherRefusalsDoNotFallBack(t *testing.T) {
	cases := []struct {
		olderApi bool
		statuses []int
		posts    int
	}{
		{statuses: []int{http.StatusBadRequest}, posts: 1},
		{statuses: []int{http.StatusConflict}, posts: 1},
		{statuses: []int{http.StatusNotFound}, posts: 1},
		{olderApi: true, statuses: []int{http.StatusBadRequest}, posts: 2},
	}
	for i, c := range cases {
		fixture := newProviderRegistrationFixture(t)
		fixture.olderApi, fixture.statuses = c.olderApi, c.statuses
		stop := errors.New("synthetic stop after authentication")
		err := fixture.run(t.Context(), true, providerRegistrationHooks{afterAuthenticated: func(string, connect.Id, []byte) error { return stop }})
		if err == nil || errors.Is(err, stop) {
			t.Errorf("case %d: the refusal registered: %v", i, err)
		}
		if posts, _, _, _ := fixture.counts(); posts != c.posts {
			t.Errorf("case %d: %d requests, want %d", i, posts, c.posts)
		}
	}
}

// A real refusal of the request without the declaration backs off as any
// other, and its replay sends the same request: the waits double, with
// jitter, as in TestProviderRegistrationRetryBacksOff.
func TestProviderRegistrationFallbackKeepsTheBackoff(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	fixture.olderApi = true
	fixture.statuses = []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}
	waits := testingProviderRegistrationRetryWaits(t, fixture)
	if len(waits) != 2 || waits[0] < 500 || 1000 <= waits[0] || waits[1] < 1000 || 2000 <= waits[1] {
		t.Fatalf("waits = %v ms, want one in [500, 1000) then one in [1000, 2000)", waits)
	}
	bodies, bound := fixture.versionedBodies(t)
	if len(bodies) != 4 || !providerRegistrationTestDeclares(bodies[0]) || providerRegistrationTestDeclares(bodies[1]) || !bytes.Equal(bodies[1], bodies[2]) || !bytes.Equal(bodies[1], bodies[3]) || !bytes.Equal(bound, bodies[1]) {
		t.Fatalf("requests = %q, bound %q: want the refused declared request, then the request without it three times", bodies, bound)
	}
}
