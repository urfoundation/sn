package main

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"github.com/urnetwork/connect/v2026/durablevolume"
)

// The error a monitor returns when it joins the close of every earlier archive
// segment to its failure (monitor_economic_evm_archive_command.go), one wrapper
// per segment. An archive gains segments for as long as its monitor runs.
func monitorCauseUnderSegmentCloses(err error, segments int) error {
	for range segments {
		err = errors.Join(err, nil)
	}
	return err
}

// An archive of more than 32 segments once made a plain stop, or an unavailable
// disk, read as a hard failure: the classifiers stopped at 32 levels.
func TestMonitorCauseVerdictsHoldAtAnyDepth(t *testing.T) {
	for _, classifier := range []struct {
		name string
		read func(error) bool
		leaf error
	}{
		{name: "cancellation", read: monitorOnlyCancellationCauses, leaf: context.Canceled},
		{name: "root startup", read: rootMonitorStartupPending, leaf: durablevolume.ErrUnavailable},
		{name: "conservation startup", read: economicConservationStartupPending, leaf: syscall.EIO},
	} {
		for _, segments := range []int{0, 31, 32, 33, 97, 5000} {
			if !classifier.read(monitorCauseUnderSegmentCloses(classifier.leaf, segments)) {
				t.Errorf("%s: its own cause was refused under %d segment closes", classifier.name, segments)
			}
			if classifier.read(monitorCauseUnderSegmentCloses(errors.Join(classifier.leaf, durablevolume.ErrIdentity), segments)) {
				t.Errorf("%s: a changed identity was lost under %d segment closes", classifier.name, segments)
			}
		}
		calls := 0
		cycle := &monitorCyclicCause{calls: &calls}
		if classifier.read(cycle) || classifier.read(errors.Join(classifier.leaf, cycle)) || calls > 2 {
			t.Errorf("%s: a cycle was accepted, or opened %d times in two walks", classifier.name, calls)
		}
	}
}

// The stop itself: an observation canceled under a long archive is the caller's
// outcome, and is returned as it is.
func TestMonitorNamedObservationKeepsADeepCancellation(t *testing.T) {
	canceled := monitorCauseUnderSegmentCloses(context.Canceled, 97)
	if err := monitorNamedObservation(canceled); err != canceled {
		t.Fatalf("a canceled observation became %v", err)
	}
}

type monitorCyclicCause struct{ calls *int }

func (self *monitorCyclicCause) Error() string { return "synthetic cyclic cause" }

// Fails a walk that never ends by count, so the test does not hang.
func (self *monitorCyclicCause) Unwrap() error {
	*self.calls++
	if *self.calls > 1024 {
		panic("cause classifier does not terminate")
	}
	return self
}
