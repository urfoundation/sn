// Every classifier of this package gives a graph the verdict of its leaves,
// whatever wrappers lie above them, and ends on a cycle.
package validator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urnetwork/sdk/v2026"
)

// One classifier, a leaf it accepts, and whether it accepts a graph.
type releaseGraphTestClassifier struct {
	name    string
	leaf    error
	accepts func(error) bool
}

func releaseGraphTestClassifiers() []releaseGraphTestClassifier {
	return []releaseGraphTestClassifier{
		{name: "steering read", leaf: context.DeadlineExceeded, accepts: retryableProductionSteeringRead},
		{name: "observed steering read", leaf: context.DeadlineExceeded, accepts: func(err error) bool {
			return retryableProductionSteeringRead(observeProductionSteeringRead(err, false))
		}},
		{name: "observed error", leaf: context.DeadlineExceeded, accepts: func(err error) bool {
			return retryableProductionSteeringRead(observeReleaseError(err))
		}},
		{name: "lifecycle", leaf: context.Canceled, accepts: func(err error) bool { return releaseOnlyErrors(err, context.Canceled) }},
		{name: "snapshot retry", leaf: context.DeadlineExceeded, accepts: transientReleaseSnapshotError},
		{name: "evidence transport", leaf: context.DeadlineExceeded, accepts: RetryableEvidenceTransportError},
		{name: "preparation", leaf: errAttemptCutPending, accepts: func(err error) bool {
			retryable, _ := classifyReleasePreparationRetry(err)
			return retryable
		}},
		{name: "cut wait", leaf: errAttemptCutPending, accepts: productionSteeringCutWait},
		{name: "binding read", leaf: &attemptBindingReadError{cause: context.DeadlineExceeded}, accepts: retryableAttemptBindingReadError},
		{name: "attempt cancellation", leaf: context.Canceled, accepts: func(err error) bool { return onlyAttemptContextError(err, context.Canceled) }},
		{name: "artifact observation", leaf: &releaseHttpGetStatusError{endpoint: "https://api.example/sn/attempt-artifact", status: http.StatusTooManyRequests}, accepts: artifactObservationPendingCause},
		{name: "registration wait", leaf: &sdk.NetworkClientRegistrationUnavailableError{}, accepts: func(err error) bool {
			wait, _ := productionRegistrationWait(err)
			return wait
		}},
		{name: "runtime hold", leaf: &crv4.UnreviewedRuntimeError{BlockHash: types.Hash{1}}, accepts: func(err error) bool { return productionSteeringRuntimeHoldOf(err) != nil }},
	}
}

// Wraps err in levels alternating joins and single wrappers.
func releaseGraphTestWrap(err error, levels int) error {
	for level := range levels {
		if level%2 == 0 {
			err = errors.Join(err, nil)
		} else {
			err = fmt.Errorf("level %d: %w", level, err)
		}
	}
	return err
}

// The former bounds were a depth of 32 and at most 512 nodes.
func TestReleaseClassifiersReadADeepGraphWhole(t *testing.T) {
	t.Parallel()
	hard := errors.New("canonical commitment differs")
	for _, classifier := range releaseGraphTestClassifiers() {
		for _, levels := range []int{0, 32, 33, 97, 1000} {
			if !classifier.accepts(releaseGraphTestWrap(classifier.leaf, levels)) {
				t.Errorf("%s: its own leaf was refused under %d wrappers", classifier.name, levels)
			}
			mixed := releaseGraphTestWrap(errors.Join(classifier.leaf, releaseGraphTestWrap(hard, levels)), levels)
			if classifier.accepts(mixed) {
				t.Errorf("%s: a hard failure under %d wrappers was hidden", classifier.name, levels)
			}
		}
	}
}

// A cycle ends every walk without a verdict, even with an accepted leaf in it,
// and the cyclic node is opened a bounded number of times.
func TestReleaseClassifiersTerminateOnACycle(t *testing.T) {
	t.Parallel()
	for _, classifier := range releaseGraphTestClassifiers() {
		direct := &releaseCauseJoin{}
		direct.causes = []error{classifier.leaf, direct}
		far := &releaseCauseJoin{}
		far.causes = []error{classifier.leaf, releaseGraphTestWrap(far, 97)}
		for name, cycle := range map[string]*releaseCauseJoin{"direct": direct, "far": far} {
			if classifier.accepts(cycle) {
				t.Errorf("%s: a %s cycle was accepted", classifier.name, name)
			}
			// Some classifiers observe the graph first and then judge it.
			if cycle.visits == 0 || cycle.visits > 2 {
				t.Errorf("%s: a %s cycle was opened %d times", classifier.name, name, cycle.visits)
			}
		}
	}
}

// A refusal for load inside a cycle still sets the pace, but the cycle leaves
// the outcome hard: it counts, and the loop ends as for any hard failure.
func TestProductionSteeringCountsACyclicRefusal(t *testing.T) {
	t.Parallel()
	cycle := &releaseCauseJoin{}
	cycle.causes = []error{&clientKeyObservationHttpStatusError{status: http.StatusTooManyRequests, operation: "batch"}, releaseGraphTestWrap(cycle, 97)}
	settings := DefaultReleaseSteeringSettings()
	if pause := releaseRateLimitPause(cycle, settings); pause != settings.RateLimitPause {
		t.Fatalf("pause %s, want %s", pause, settings.RateLimitPause)
	}
	progress, _ := newReleaseProgressTest(t)
	attempts := 0
	err := runReleaseProductionSteeringLoopWithWait(t.Context(), func() error {
		attempts++
		return cycle
	}, func() bool { return attempts < 3*releaseSteeringFailureLimit }, progress)
	var limit *releaseSteeringFailureLimitError
	if attempts != releaseSteeringFailureLimit || !errors.As(err, &limit) {
		t.Fatalf("a cyclic refusal did not count: %d attempts", attempts)
	}
}
