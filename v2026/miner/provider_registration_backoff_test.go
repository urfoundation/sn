// The waits between a provider's registration attempts, and the provide intent
// a new provider registration declares, through the real runner, sdk and HTTP
// fixture.
package miner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Runs the fixture until the provider authenticates and returns the waits its
// retry_wait diagnostics recorded, in order.
func testingProviderRegistrationRetryWaits(t *testing.T, fixture *providerRegistrationFixture) []uint64 {
	t.Helper()
	sink := &providerDiagnosticRecorder{records: make(chan []byte, 256)}
	stop := errors.New("synthetic stop after authentication")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, providerRegistrationHooksKey{}, providerRegistrationHooks{afterAuthenticated: func(string, connect.Id, []byte) error { return stop }})
	if err := fixture.settings(true).run(ctx, sink); !errors.Is(err, stop) {
		t.Fatalf("the provider did not authenticate after its retries: %v", err)
	}
	var waits []uint64
	for {
		select {
		case raw := <-sink.records:
			var record struct {
				Event   string `json:"event"`
				RetryMs uint64 `json:"retry_ms"`
			}
			if json.Unmarshal(raw, &record) == nil && record.Event == "retry_wait" {
				waits = append(waits, record.RetryMs)
			}
		default:
			return waits
		}
	}
}

// Availability failures in a row double the wait, with equal jitter: the
// first in [0.5 s, 1 s), the second in [1 s, 2 s). Before, every wait was one
// second, so a fleet refused together kept asking once a second per slot.
func TestProviderRegistrationRetryBacksOff(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	fixture.statuses = []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}
	waits := testingProviderRegistrationRetryWaits(t, fixture)
	if len(waits) != 2 {
		t.Fatalf("waits = %v, want two", waits)
	}
	if waits[0] < 500 || 1000 <= waits[0] || waits[1] < 1000 || 2000 <= waits[1] {
		t.Fatalf("waits = %v ms, want one in [500, 1000) then one in [1000, 2000)", waits)
	}
}

// A 429's Retry-After is waited for at least.
func TestProviderRegistrationRetryHonorsRetryAfter(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	fixture.statuses = []int{http.StatusTooManyRequests}
	fixture.retryAfter = "3"
	waits := testingProviderRegistrationRetryWaits(t, fixture)
	if len(waits) != 1 || waits[0] < 3000 {
		t.Fatalf("waits = %v ms, want one of at least the reply's 3 s Retry-After", waits)
	}
}

// The wait doubles to its cap, keeps equal jitter there, and holds a long
// Retry-After to its cap.
func TestProviderRegistrationRetryWaitBounds(t *testing.T) {
	settings := &providerRegistrationRetrySettings{BaseDelay: time.Second, MaxDelay: 8 * time.Second, MaxRetryAfter: time.Minute}
	low := func(int64) int64 { return 0 }
	high := func(n int64) int64 { return n - 1 }
	for failures, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 4: 8 * time.Second, 40: 8 * time.Second} {
		if wait := providerRegistrationRetryWait(settings, failures, nil, low); wait != want/2 {
			t.Errorf("failures %d: lowest wait %s, want %s", failures, wait, want/2)
		}
		if wait := providerRegistrationRetryWait(settings, failures, nil, high); wait != want-1 {
			t.Errorf("failures %d: highest wait %s, want %s", failures, wait, want-1)
		}
	}
	retryAfter := errors.Join(errors.New("synthetic"), &connect.HttpStatusError{StatusCode: http.StatusTooManyRequests, RetryAfter: time.Hour})
	if wait := providerRegistrationRetryWait(settings, 1, retryAfter, low); wait != time.Minute {
		t.Errorf("an hour's Retry-After waited %s, want its one minute cap", wait)
	}
}

// A new provider registration declares provide intent, so the server judges
// the client as a provider rather than a device.
func TestProviderRegistrationDeclaresProvideIntent(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	stop := errors.New("synthetic stop after authentication")
	if err := fixture.run(t.Context(), true, providerRegistrationHooks{afterAuthenticated: func(string, connect.Id, []byte) error { return stop }}); !errors.Is(err, stop) {
		t.Fatalf("the provider did not register: %v", err)
	}
	fixture.stateLock.Lock()
	defer fixture.stateLock.Unlock()
	if len(fixture.requests) != 1 {
		t.Fatalf("%d registrations, want one", len(fixture.requests))
	}
	for _, body := range fixture.requests {
		if !strings.HasSuffix(string(body), `,"provide_intent":true}`) {
			t.Fatalf("the provider's registration does not declare provide intent: %s", body)
		}
	}
}
