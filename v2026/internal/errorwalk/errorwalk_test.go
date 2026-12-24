package errorwalk

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// A join whose Unwrap counts its calls.
type testJoin struct {
	causes  []error
	unwraps int
}

func (*testJoin) Error() string { return "synthetic join" }

func (self *testJoin) Unwrap() []error {
	self.unwraps++
	return self.causes
}

// An error whose value is a slice, which no map can hold as a key.
type testSliceJoin []error

func (testSliceJoin) Error() string { return "synthetic slice join" }

func (self testSliceJoin) Unwrap() []error { return self }

// A struct value that holds a slice has no identity.
type testValueWrapper struct {
	causes []error
}

func (testValueWrapper) Error() string { return "synthetic value wrapper" }

func (self testValueWrapper) Unwrap() []error { return self.causes }

type testValueLeaf struct{ data []byte }

func (testValueLeaf) Error() string { return "synthetic value leaf" }

func testDeadline(cause error) Verdict {
	if cause == context.DeadlineExceeded {
		return Accept
	}
	return Descend
}

// Depth decides nothing: a graph a hundred thousand levels deep gets the
// verdict of its one leaf.
func TestEveryReadsADeepGraphWhole(t *testing.T) {
	soft, hard := context.DeadlineExceeded, errors.New("hard")
	for range 100000 {
		soft, hard = errors.Join(soft, nil), errors.Join(hard, nil)
	}
	if !Every(soft, testDeadline) || Every(hard, testDeadline) {
		t.Fatal("a deep graph lost its leaf's verdict")
	}
}

// Every path back to an open node terminates and is refused, and the node is
// opened once.
func TestEveryTerminatesOnCycles(t *testing.T) {
	self := &testJoin{}
	self.causes = []error{context.DeadlineExceeded, self}
	outer, inner := &testJoin{}, &testJoin{}
	outer.causes, inner.causes = []error{fmt.Errorf("outer: %w", inner)}, []error{outer}
	slice := testSliceJoin{context.DeadlineExceeded, nil}
	slice[1] = slice
	for name, cycle := range map[string]error{"itself": self, "through a wrapper": outer, "through a slice value": slice} {
		if Every(cycle, testDeadline) {
			t.Errorf("a cycle through %s was accepted", name)
		}
	}
	if self.unwraps != 1 || outer.unwraps != 1 || inner.unwraps != 1 {
		t.Fatalf("cyclic nodes opened %d, %d and %d times", self.unwraps, outer.unwraps, inner.unwraps)
	}
}

// A graph of shared branches has two paths per level: read once per path, 64
// levels would never finish.
func TestEveryReadsASharedBranchOnce(t *testing.T) {
	branch := &testJoin{causes: []error{context.DeadlineExceeded}}
	var shared error = branch
	for range 64 {
		shared = &testJoin{causes: []error{shared, shared}}
	}
	if !Every(shared, testDeadline) || branch.unwraps != 1 {
		t.Fatalf("a shared branch was opened %d times", branch.unwraps)
	}
}

// Nothing incomplete, empty, over-wide or without an identity is accepted.
func TestEveryRefusesAMalformedGraph(t *testing.T) {
	wide := make([]error, MaximumJoinWidth+1)
	for index := range wide {
		wide[index] = context.DeadlineExceeded
	}
	if !Every(&testJoin{causes: wide[:MaximumJoinWidth]}, testDeadline) {
		t.Fatal("a join of the maximum width was refused")
	}
	var typedNil *testJoin
	for name, err := range map[string]error{
		"nil":                         nil,
		"typed nil":                   typedNil,
		"empty join":                  &testJoin{},
		"nil child":                   &testJoin{causes: []error{context.DeadlineExceeded, nil}},
		"wide join":                   &testJoin{causes: wide},
		"unknown leaf":                errors.New("unknown"),
		"hard sibling":                errors.Join(context.DeadlineExceeded, errors.New("hard")),
		"wrapper without an identity": testValueWrapper{causes: []error{context.DeadlineExceeded}},
	} {
		if Every(err, testDeadline) {
			t.Errorf("%s was accepted", name)
		}
	}
	// A leaf without an identity is still a leaf.
	if !Every(errors.Join(testValueLeaf{data: []byte{1}}, testValueLeaf{data: []byte{1}}), func(cause error) Verdict {
		if _, ok := cause.(testValueLeaf); ok {
			return Accept
		}
		return Descend
	}) {
		t.Fatal("a leaf without an identity was refused")
	}
}

// A verdict that depends on how a node was reached is held per mode.
func TestWalkHoldsAVerdictPerMode(t *testing.T) {
	walk := New[bool, string]()
	leaf := errors.New("leaf")
	visit, _, step := walk.Enter(leaf, true)
	if step != Open {
		t.Fatalf("first step %d", step)
	}
	if _, _, step := walk.Enter(leaf, true); step != Cyclic {
		t.Fatalf("an open node was entered again: step %d", step)
	}
	walk.Leave(visit, "through transport")
	if _, known, step := walk.Enter(leaf, true); step != Known || known != "through transport" {
		t.Fatalf("a finished node lost its verdict: step %d, %q", step, known)
	}
	if _, _, step := walk.Enter(leaf, false); step != Open {
		t.Fatalf("another mode reused the verdict: step %d", step)
	}
}
