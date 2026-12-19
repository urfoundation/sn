package validator

import "testing"

// An epoch's public attempt objects are read within 8 epochs of the current
// one, and not from the 8th on (owner decision 55, 2026-12-12).
func TestAttemptObjectsPastRetention(t *testing.T) {
	for _, c := range []struct {
		epoch, current uint64
		past           bool
	}{
		{epoch: 10, current: 10},
		{epoch: 10, current: 17},
		{epoch: 10, current: 18, past: true},
		{epoch: 0, current: 1000, past: true},
		{epoch: 11, current: 10},
		{epoch: ^uint64(0), current: ^uint64(0)},
	} {
		if got := attemptObjectsPastRetention(c.epoch, c.current); got != c.past {
			t.Fatalf("epoch %d at %d: past %t, want %t", c.epoch, c.current, got, c.past)
		}
	}
}
