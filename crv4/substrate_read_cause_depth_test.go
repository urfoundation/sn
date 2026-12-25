package crv4

import (
	"context"
	"errors"
	"testing"
)

// The error an owner returns when it joins the close of each of its resources
// to its failure, one wrapper per resource.
func substrateReadCauseUnderClosers(err error, closers int) error {
	for range closers {
		err = errors.Join(err, nil)
	}
	return err
}

// 2026-12-21: a validator census refused for load sat under more than 90 such
// joins, and every classifier that stopped at 32 levels read it as hard. Each
// reader of a native failure keeps its verdict at any depth, and a hard cause
// at the bottom stays hard.
func TestSubstrateReadCauseVerdictsHoldAtAnyDepth(t *testing.T) {
	hard := errors.New("synthetic contradiction")
	for _, classifier := range []struct {
		name string
		read func(error) bool
		leaf error
		// A hard cause beside the leaf does not hide where it came from.
		presence bool
	}{
		{name: "RPC", read: substrateRPCDisconnected, leaf: context.DeadlineExceeded},
		{name: "HTTP", read: RetryableSubstrateReadTransportError, leaf: &SubstrateReadHttpStatusError{status: 503}},
		{name: "presence", read: HasSubstrateReadTransportCause, leaf: &SubstrateReadHttpStatusError{status: 503}, presence: true},
		{name: "capacity", read: substrateRPCHistoricalCapacity, leaf: &substrateReadCapacityReply{message: "Historical work rate limit exceeded"}},
		{name: "receipt", read: receiptScanUnavailable, leaf: &ReceiptEvidenceUnavailableError{Field: "synthetic"}},
		{name: "receipt transport", read: receiptScanUnavailable, leaf: &SubstrateReadHttpStatusError{status: 503}},
		{name: "observation", read: runtimeObservationMayRepeat, leaf: &runtimeTransportObservationError{}},
	} {
		for _, closers := range []int{0, 33, 97, 5000} {
			if !classifier.read(substrateReadCauseUnderClosers(classifier.leaf, closers)) {
				t.Errorf("%s: its own cause was refused under %d closers", classifier.name, closers)
			}
			if classifier.read(substrateReadCauseUnderClosers(errors.Join(classifier.leaf, hard), closers)) != classifier.presence {
				t.Errorf("%s: the hard cause beside its own was lost under %d closers", classifier.name, closers)
			}
			if classifier.read(substrateReadCauseUnderClosers(hard, closers)) {
				t.Errorf("%s: a hard cause was accepted under %d closers", classifier.name, closers)
			}
		}
	}
}

// Every resource's own failure is one more cause, so an owner of many resources
// also exceeds an allowance counted in causes.
func TestSubstrateReadCauseVerdictsHoldForManyCauses(t *testing.T) {
	err := error(&SubstrateReadHttpStatusError{status: 503})
	for range 300 {
		err = errors.Join(err, context.DeadlineExceeded)
	}
	if !RetryableSubstrateReadTransportError(err) || !receiptScanUnavailable(err) || !substrateRPCDisconnected(err) {
		t.Fatal("a pure unavailability of 300 causes was read as hard")
	}
	if err = errors.Join(err, errors.New("synthetic contradiction")); RetryableSubstrateReadTransportError(err) || receiptScanUnavailable(err) || substrateRPCDisconnected(err) {
		t.Fatal("300 transient causes hid a hard one")
	}
}
