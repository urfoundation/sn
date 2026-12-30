// An upstream that refuses for load sets the pace of the owner's next attempt.
// The pause never decides whether an outcome is a wait or a failure; the cause
// classifiers do that. It only keeps a retry from following a 429 at the poll
// interval, which on 2026-11-15 kept the load balancer's limit tripped.
package validator

import (
	"net/http"
	"time"

	"github.com/urfoundation/sn/v2026/internal/errorwalk"
	"github.com/urnetwork/connect/v2026"
)

// The pause an attempt's error asks for before the next attempt: the longest
// Retry-After that a 429 or 503 refusal in the graph carried, cut to
// RetryAfterLimit, or RateLimitPause when a 429 carried none. Zero when no
// refusal in the graph was for load. A 503 without a hint keeps the ordinary
// pace, since an api instance's own unavailability clears quickly.
func releaseRateLimitPause(err error, settings ReleaseSteeringSettings) time.Duration {
	hint, rateLimited, _ := releaseLoadRefusals(err)
	if settings.RetryAfterLimit > 0 {
		hint = min(hint, settings.RetryAfterLimit)
	} else {
		hint = 0
	}
	if hint == 0 && rateLimited && settings.RateLimitPause > 0 {
		return settings.RateLimitPause
	}
	return hint
}

// An upstream asked the owner to come back later: a 429, or a 503 that said
// when. That is load, not a fault of the attempt, however deep it lies.
func releaseLoadRefused(err error) bool {
	_, rateLimited, hinted := releaseLoadRefusals(err)
	return rateLimited || hinted
}

// The longest Retry-After any 429 or 503 refusal in the graph carried, whether
// any was a 429, and whether any 503 carried a Retry-After. The walk reads the
// whole graph, however deep, and reads each node once; it reads only this
// package's typed refusals and connect's typed status, and calls no method of
// an unknown error but Unwrap.
func releaseLoadRefusals(err error) (hint time.Duration, rateLimited bool, hinted bool) {
	walk := errorwalk.New[struct{}, struct{}]()
	var visit func(error)
	visit = func(cause error) {
		cause = releaseObservedValue(cause)
		if errorwalk.Nil(cause) {
			return
		}
		entered, _, step := walk.Enter(cause, struct{}{})
		if step != errorwalk.Open {
			return
		}
		defer walk.Leave(entered, struct{}{})
		status, retryAfter := 0, time.Duration(0)
		switch refusal := cause.(type) {
		case *attemptStreamHttpStatusError:
			status, retryAfter = refusal.status, refusal.retryAfter
		case *releaseHttpGetStatusError:
			status, retryAfter = refusal.status, refusal.retryAfter
		case *clientKeyObservationHttpStatusError:
			status, retryAfter = refusal.status, refusal.retryAfter
		case *connect.HttpStatusError:
			status = refusal.StatusCode
		}
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			hint = max(hint, retryAfter)
			rateLimited = rateLimited || status == http.StatusTooManyRequests
			hinted = hinted || status == http.StatusServiceUnavailable && retryAfter > 0
			return
		}
		switch wrapper := cause.(type) {
		case interface{ Unwrap() []error }:
			for _, child := range wrapper.Unwrap() {
				visit(child)
			}
		case interface{ Unwrap() error }:
			visit(wrapper.Unwrap())
		}
	}
	visit(err)
	return hint, rateLimited, hinted
}
