//go:build linux || darwin

// 2026-12-21: the api refused a census of 96 clients with 429. The capture
// closes one slot per client and joins each close, so the refusal reached the
// steering loop under more than 90 wrappers. Every classifier stopped at 32,
// took the refusal for a hard failure, and the process ended after ten
// attempts, in every restart. A refusal for load is a wait at any depth, a
// hard failure beside it still counts, and a cycle still ends the walk.
package validator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/urfoundation/sn/v2026/protocol"
)

// The capture's own shape: one join per closed slot, most of them of one child.
func releaseDeepTestJoins(err error, levels int) error {
	for range levels {
		err = errors.Join(err, nil)
	}
	return err
}

func releaseDeepTestRefusal() error {
	return &clientKeyObservationHttpStatusError{status: http.StatusTooManyRequests, operation: "batch", retryAfter: 40 * time.Second}
}

// The levels a refusal lies at: just past the former bound of 32, as deep as
// the incident's census, and far deeper than the largest census.
var releaseDeepTestLevels = []int{33, 97, 5000}

func TestReleaseRateLimitPauseReadsADeepRefusal(t *testing.T) {
	t.Parallel()
	settings := DefaultReleaseSteeringSettings()
	for _, levels := range releaseDeepTestLevels {
		deep := fmt.Errorf("compact live head client census observation read: %w", releaseDeepTestJoins(releaseDeepTestRefusal(), levels))
		for name, err := range map[string]error{
			"as the capture returned it": deep,
			"observed":                   observeReleaseError(deep),
			"as a preparation failure":   productionPreparationFailure(t.Context(), deep),
		} {
			if pause := releaseRateLimitPause(err, settings); pause != 40*time.Second {
				t.Errorf("%d levels, %s: pause %s, want the refusal's 40s", levels, name, pause)
			}
		}
	}
}

// Runs the steering loop until it ends or has made attempts attempts, each
// paced as runProductionSteering paces it. Returns the attempts made, the
// pauses taken and the loop's result.
func runReleaseDeepTestLoop(ctx context.Context, attempts int, progress *releaseProgress, submit func(attempt int) error) (int, []time.Duration, error) {
	made, pauses := 0, []time.Duration{}
	err := runReleaseProductionSteeringLoopWithWait(ctx, func() error {
		made++
		return paceReleaseSteeringAttempt(ctx, submit(made), DefaultReleaseSteeringSettings(), func(_ context.Context, pause time.Duration) error {
			pauses = append(pauses, pause)
			return nil
		})
	}, func() bool { return made < attempts }, progress)
	return made, pauses, err
}

// The refusal reaches the loop both ways: marked as a preparation read's wait,
// and unmarked from any other phase of an attempt.
func TestProductionSteeringOutlastsDeepRateLimits(t *testing.T) {
	t.Parallel()
	attempts := releaseSteeringFailureLimit + 2
	for _, levels := range releaseDeepTestLevels {
		deep := releaseDeepTestJoins(releaseDeepTestRefusal(), levels)
		for name, outcome := range map[string]error{"marked": productionPreparationFailure(t.Context(), deep), "unmarked": deep} {
			progress, _ := newReleaseProgressTest(t)
			made, pauses, err := runReleaseDeepTestLoop(t.Context(), attempts, progress, func(int) error { return outcome })
			var limit *releaseSteeringFailureLimitError
			if made != attempts || err != nil || errors.As(err, &limit) {
				t.Fatalf("%d levels, %s: %d rate-limited attempts ended the loop: %v", levels, name, made, err)
			}
			if len(pauses) != attempts || pauses[0] != 40*time.Second || pauses[attempts-1] != 40*time.Second {
				t.Fatalf("%d levels, %s: pauses %v, want 40s before each of %d outcomes", levels, name, pauses, attempts)
			}
			if steering := releaseProgressTestSnapshot(t, progress).Steering; steering == nil || steering.Outcome != "read_wait" {
				t.Fatalf("%d levels, %s: a rate limit did not read as a wait: %+v", levels, name, steering)
			}
		}
	}
}

// A refusal for load hides no other cause: the hard failure beside it counts,
// however deep it lies, and the tenth ends the process as before.
func TestProductionSteeringCountsAHardFailureBesideADeepRateLimit(t *testing.T) {
	t.Parallel()
	contradiction := errors.New("canonical commitment differs")
	for name, hard := range map[string]error{
		"contradiction": releaseDeepTestJoins(contradiction, 97),
		"local file":    releaseDeepTestJoins(&os.PathError{Op: "write", Path: "synthetic-slot", Err: os.ErrPermission}, 97),
		"beside it":     contradiction,
	} {
		mixed := releaseDeepTestJoins(errors.Join(releaseDeepTestRefusal(), hard), 97)
		for _, outcome := range []error{mixed, productionPreparationFailure(t.Context(), mixed)} {
			progress, _ := newReleaseProgressTest(t)
			made, pauses, err := runReleaseDeepTestLoop(t.Context(), 3*releaseSteeringFailureLimit, progress, func(int) error { return outcome })
			var limit *releaseSteeringFailureLimitError
			if made != releaseSteeringFailureLimit || !errors.As(err, &limit) || limit.failures != releaseSteeringFailureLimit {
				t.Fatalf("%s: a rate limit hid a hard failure: %d attempts, %v", name, made, err)
			}
			if len(pauses) != made || pauses[0] != 40*time.Second {
				t.Fatalf("%s: the refusal beside a hard failure did not pace the attempt: %v", name, pauses)
			}
		}
	}
}

// A rate-limit wait neither spends nor restores the failure budget: nine hard
// failures stay nine across any number of refusals.
func TestProductionSteeringRateLimitWaitKeepsTheFailureBudget(t *testing.T) {
	t.Parallel()
	progress, _ := newReleaseProgressTest(t)
	refusals := 2 * releaseSteeringFailureLimit
	last := releaseSteeringFailureLimit + refusals
	made, _, err := runReleaseDeepTestLoop(t.Context(), last+10, progress, func(attempt int) error {
		if attempt < releaseSteeringFailureLimit || attempt == last {
			return errors.New("canonical commitment differs")
		}
		return releaseDeepTestJoins(releaseDeepTestRefusal(), 97)
	})
	var limit *releaseSteeringFailureLimitError
	if made != last || !errors.As(err, &limit) || limit.failures != releaseSteeringFailureLimit {
		t.Fatalf("%d attempts, %v; want the limit at attempt %d", made, err, last)
	}
}

// The production startup stages read the same graphs before the loop runs. A
// 503 without a Retry-After keeps the ordinary pace, so nothing waits here.
func TestProductionStartupStageWaitsOutADeepUnavailability(t *testing.T) {
	t.Parallel()
	cfg := &ReleaseConfig{SchemaVersion: ReleaseMainnetProductionSchemaVersion}
	refusals := releaseSteeringFailureLimit + 2
	attempts := 0
	err := awaitProductionStartupStage(t.Context(), cfg, nil, "server-key history", func(context.Context) error {
		attempts++
		if attempts <= refusals {
			return releaseDeepTestJoins(&clientKeyObservationHttpStatusError{status: http.StatusServiceUnavailable, operation: "batch"}, 97)
		}
		return nil
	})
	if err != nil || attempts != refusals+1 {
		t.Fatalf("startup gave up on a deep unavailability: %d attempts, %v", attempts, err)
	}
}

// Refuses every POST for load, as the api does once the hour's budget is spent.
type releaseDeepTestRefusingTransport struct {
	posts int
}

func (self *releaseDeepTestRefusingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	self.posts++
	return &http.Response{StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Retry-After": {"40"}}, Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
}

// The incident's composed path: the real capture of a 96-client census, whose
// refusal comes back through every slot's close, then the real loop.
func TestProductionSteeringOutlastsARateLimitedCensusCapture(t *testing.T) {
	t.Parallel()
	fixture := newReleaseClientKeyAuthorityV2TestFixture(t)
	fixture.cfg.StateDir = newReleaseHeadV2TestStateDir(t)
	requests := releaseClientKeyHistoryBatchV2Requests(fixture, 96)
	reader := newReleaseHeadV2ClientKeyReader(t, &fixture.cfg, fixture.domain.NoID)
	transport := &releaseDeepTestRefusingTransport{}
	reader.client.Transport = transport
	attempts := releaseSteeringFailureLimit + 2
	progress, _ := newReleaseProgressTest(t)
	made, pauses, err := runReleaseDeepTestLoop(t.Context(), attempts, progress, func(int) error {
		ctx, owner := fixture.owner(t, t.Context(), protocol.MaxClientKeyObservationBatchControlBytes)
		captures, err := captureReleaseClientKeysV2(ctx, fixture.chain, reader, fixture.cfg.StateDir, fixture.domain, requests, protocol.MaxClientKeyObservationBatchResponseBytes, 1024*1024*1024)
		if captures != nil {
			t.Error("a refused census returned captures")
		}
		return productionPreparationFailure(t.Context(), fmt.Errorf("compact live head client census observation read: %w", owner.finish(err)))
	})
	if made != attempts || err != nil || transport.posts != attempts {
		t.Fatalf("a rate-limited census ended steering: %d attempts, %d POSTs, %v", made, transport.posts, err)
	}
	if len(pauses) != attempts || pauses[0] != 40*time.Second {
		t.Fatalf("a rate-limited census was not paced: %v", pauses)
	}
}
