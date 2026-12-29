// A provider's durable client request binds its actual role, endpoint, key and
// proxy slot. No chain, validator or native-registration authority is inferred.
package miner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"

	"github.com/urfoundation/sn/v2026/clientauth"
)

// Fault hooks run only after a real attempt or complete authenticated handoff.
// An added failure cannot replace disk custody, API success or identity checks.
type providerRegistrationHooks struct {
	afterAttempt           func(error) error
	additionalAttemptError func(error) error
	afterAuthenticated     func(string, connect.Id, []byte) error
	afterWallet            func(error) error
	beforeDevice           func(string, *sdk.DeviceLocalSettings) error
	afterApiJoined         func()
	// in place of (*sdk.SnFleetDevice).RunWithContext, whose first check is hours away
	runFleetDevice func(context.Context, *sdk.SnFleetDevice, sdk.SnFleetDeviceListener)
	// the slot has started everything it runs
	afterDevice func()
}

// Hooks belong to one explicitly supplied run context, never global state.
type providerRegistrationHooksKey struct{}

// Exact direct/proxy identity excludes credentials and map iteration order.
func providerRegistrationSlot(settings *connect.ProxySettings) string {
	if settings == nil {
		return "direct"
	}
	sum := sha256.Sum256([]byte(settings.Network + "\x00" + settings.Address))
	return "proxy-sha256:" + hex.EncodeToString(sum[:])
}

// Full slot and legacy credential-path uniqueness both precede all workers.
// A truncated filename collision is a refusal, never a shared client identity.
func validateProviderRegistrationSlots(providers []*connect.ProxySettings) error {
	if len(providers) > 4096 {
		return errors.New("provider registration exceeds its 4096 member bound")
	}
	slotKVs, pathKVs := map[string]bool{}, map[string]bool{}
	for _, settings := range providers {
		slot := providerRegistrationSlot(settings)
		path, err := providerClientJwtPath(settings)
		if err != nil {
			return err
		}
		if slotKVs[slot] || pathKVs[path] {
			return errors.New("provider registration slots or credential paths overlap")
		}
		slotKVs[slot], pathKVs[path] = true, true
	}
	return nil
}

// Only the versioned route's typed availability leaves may replay. Completed
// refusals, malformed replies and local custody faults cannot become retries.
func providerRegistrationRetryable(err error, depth int) bool {
	budget := &minerReadCauseBudget{remaining: minerReadCauseMaximumNodes}
	return providerRegistrationRetryCause(err, depth, budget)
}

// One shared work budget covers every branch. Typed availability remains the
// route owner's verdict; no foreign Is/As or nil receiver can supply one.
func providerRegistrationRetryCause(err error, depth int, budget *minerReadCauseBudget) bool {
	if !budget.admit(err, depth) {
		return false
	}
	switch err.(type) {
	case *os.PathError, *os.LinkError:
		return false
	case *sdk.NetworkClientRegistrationUnavailableError, *clientauth.RegistrationRefreshUnavailableError:
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 || len(causes) > 32 || len(causes) > budget.remaining {
			return false
		}
		for _, cause := range causes {
			if !providerRegistrationRetryCause(cause, depth+1, budget) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return providerRegistrationRetryCause(wrapped.Unwrap(), depth+1, budget)
	}
	return false
}

// A registration the server refused for its network sign-in (a 401 on the
// request that carried the token) needs a new sign-in, not custody recovery,
// and so does a provider that was signed out in every slot.
func providerAuthenticationRecoveryEvent(err error, networkJwtPath string) providerDiagnosticEvent {
	if clientauth.IsNetworkCredentialRejected(err) {
		return providerNetworkSignInRejected
	}
	var refused *clientauth.RegistrationRefusedError
	if errors.As(err, &refused) && refused.Code == "client_revoked" {
		if signedOut, err := clientauth.SignedOutProvider(networkJwtPath); err == nil && signedOut {
			return providerSignedOut
		}
	}
	return providerStartupRecoveryRequired
}

// Each attempt is finite. Later attempts replay the same durably retained
// operation and never fall back to the legacy allocating endpoint, after the
// waits of retrySettings (nil uses the defaults).
func authenticateProvider(ctx context.Context, api *sdk.Api, networkPath, clientPath string, keyOwner *clientauth.ProviderClientKeyOwner, slot string, allowCreate bool, retrySettings *providerRegistrationRetrySettings, output *providerDiagnostics, index uint64) (string, connect.Id, error) {
	hooks, _ := ctx.Value(providerRegistrationHooksKey{}).(providerRegistrationHooks)
	if retrySettings == nil {
		retrySettings = defaultProviderRegistrationRetrySettings()
	}
	failures := 0
	for {
		attempt, cancel := context.WithTimeout(ctx, 300*time.Second)
		token, id, err := keyOwner.LoadOrRegisterClientJwt(attempt, api, networkPath, clientPath, slot, allowCreate)
		cancel()
		if hooks.afterAttempt != nil {
			if hookErr := hooks.afterAttempt(err); hookErr != nil {
				return "", connect.Id{}, errors.Join(err, hookErr)
			}
		}
		if err != nil && hooks.additionalAttemptError != nil {
			err = errors.Join(err, hooks.additionalAttemptError(err))
		}
		if err == nil {
			if hooks.afterAuthenticated != nil {
				if err := hooks.afterAuthenticated(token, id, keyOwner.Seed()); err != nil {
					return "", connect.Id{}, err
				}
			}
			return token, id, nil
		}
		if ctx.Err() != nil {
			return "", connect.Id{}, errors.Join(err, ctx.Err())
		}
		if !providerRegistrationRetryable(err, 0) {
			return "", connect.Id{}, fmt.Errorf("provider client identity requires recovery: %w", err)
		}
		failures += 1
		wait := providerRegistrationRetryWait(retrySettings, failures, err, rand.Int64N)
		output.observe(providerAuthenticationWait, index, true, err, wait, nil)
		select {
		case <-ctx.Done():
			return "", connect.Id{}, errors.Join(err, ctx.Err())
		case <-time.After(wait):
		}
	}
}

// The waits between a provider's registration attempts after an availability
// failure (providerRegistrationRetryable). They double from BaseDelay up to
// MaxDelay with equal jitter, half fixed and half drawn at random, so slots
// that fail together spread apart and back off rather than each asking again
// every second; and each is at least the reply's Retry-After, held to
// MaxRetryAfter. With a fixed second, a fleet of tens of thousands of slots
// refused together kept the api's rate limit answering thousands of 429s a
// second.
type providerRegistrationRetrySettings struct {
	// the first wait, before jitter
	BaseDelay time.Duration
	// the longest wait, before jitter
	MaxDelay time.Duration
	// the longest Retry-After waited for; a longer one is held to it
	MaxRetryAfter time.Duration
}

// A second to start, as before, doubling to five minutes; a Retry-After of up
// to an hour, as the sdk's own request seam allows (connect
// net_http_rate_limit.go).
func defaultProviderRegistrationRetrySettings() *providerRegistrationRetrySettings {
	return &providerRegistrationRetrySettings{
		BaseDelay:     time.Second,
		MaxDelay:      5 * time.Minute,
		MaxRetryAfter: time.Hour,
	}
}

// The wait after the failures-th availability failure in a row: the doubled
// delay, in [delay/2, delay) by draw, which returns a value in [0, n); and at
// least the Retry-After of err's reply.
func providerRegistrationRetryWait(settings *providerRegistrationRetrySettings, failures int, err error, draw func(n int64) int64) time.Duration {
	delay := max(settings.BaseDelay, 1)
	for doubled := 1; doubled < failures && delay < settings.MaxDelay; doubled += 1 {
		delay *= 2
	}
	delay = min(delay, max(settings.MaxDelay, settings.BaseDelay))
	wait := delay - delay/2
	if spread := delay / 2; 0 < spread {
		wait += time.Duration(draw(int64(spread)))
	}
	var status *connect.HttpStatusError
	if errors.As(err, &status) && wait < status.RetryAfter {
		wait = max(wait, min(status.RetryAfter, settings.MaxRetryAfter))
	}
	return wait
}

// Refresh identity is checked before the existing persistence callback. A
// malformed completed refresh can cancel only its captured current API owner.
type providerBoundRefresh struct {
	original  string
	callbacks *providerAuthenticationCallbacks
}

// Stable principal, roles and client/device identity survive token renewal.
func (self *providerBoundRefresh) JwtRefreshed(token string) {
	if err := clientauth.ValidateRefreshedClientJwt(self.original, token); err != nil {
		self.callbacks.retainFailure(err)
		self.callbacks.cancel()
		self.callbacks.diagnostics.observe(providerAuthenticationRejected, self.callbacks.provider, true, err, 0, nil)
		return
	}
	self.callbacks.JwtRefreshed(token)
}

// The SDK generation check occurs at the cancellation boundary, including an
// equal-byte replacement login. No new credential or revocation is invented.
func (self *providerBoundRefresh) ClientRefreshInvalid(notice *sdk.ClientRefreshIntegrityNotice) {
	if notice.CloseApiIfCurrent() {
		err := errors.New("provider client refresh requires identity recovery")
		self.callbacks.retainFailure(err)
		self.callbacks.cancel()
		self.callbacks.diagnostics.observe(providerAuthenticationRejected, self.callbacks.provider, true, err, 0, nil)
	}
}
