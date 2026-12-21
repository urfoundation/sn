// Every classifier reads a release error graph whole. A depth or size
// allowance made a deep but ordinary graph hard on its shape alone: a
// rate-limit refusal joined under one wrapper per closed capture slot sat past
// the allowance, so steering neither paused for it nor waited it out, and ten
// such refusals ended the process. Termination rests on node identity instead.
// A node met again while its own walk is still open closes a cycle, which no
// verdict may rest on. A node met again after its walk ended is a shared
// branch, whose verdict the walk already holds, so a graph of shared branches
// costs one visit per node and mode, never one per path.
package validator

import "reflect"

// A node's identity within one walk. A comparable error is its own identity;
// an error whose value is a slice, map or function is its type and address.
type releaseErrorAddress struct {
	kind    reflect.Type
	address uintptr
	length  int
}

// A struct or array value that holds a slice, map or function has no
// identity: its copies cannot be told apart. Only a leaf may be such a value.
func releaseErrorNodeIdentity(err error) (any, bool) {
	value := reflect.ValueOf(err)
	if value.Comparable() {
		return err, true
	}
	switch value.Kind() {
	case reflect.Slice:
		return releaseErrorAddress{kind: value.Type(), address: value.Pointer(), length: value.Len()}, true
	case reflect.Map, reflect.Func:
		return releaseErrorAddress{kind: value.Type(), address: value.Pointer()}, true
	}
	return nil, false
}

// A nil interface, or a nil value of a reference kind, is never a cause.
func releaseErrorNil(err error) bool {
	if err == nil {
		return true
	}
	value := reflect.ValueOf(err)
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return value.IsNil()
	}
	return false
}

// Whether the value declares a child. Only the type is asked; no Unwrap runs.
func releaseErrorWraps(err error) bool {
	switch err.(type) {
	case interface{ Unwrap() []error }, interface{ Unwrap() error }:
		return true
	}
	return false
}

// What a walk does with a node it enters.
type releaseErrorWalkStep uint8

const (
	// Walk the node, then leave it with its verdict.
	releaseErrorWalkOpen releaseErrorWalkStep = iota
	// The node's verdict in this mode is already known.
	releaseErrorWalkKnown
	// The node closes a cycle, or wraps a child without an identity of its
	// own. Either way no verdict rests on it.
	releaseErrorWalkRefused
)

type releaseErrorWalkKey[M comparable] struct {
	node any
	mode M
}

// A walk's open and finished nodes. A classifier whose verdict depends on how
// a node was reached (through a transport wrapper, say) passes that as the
// mode, so a shared branch is reused only in the same mode.
type releaseErrorWalk[M comparable, R any] struct {
	open map[releaseErrorWalkKey[M]]bool
	done map[releaseErrorWalkKey[M]]R
}

// An entered node; leave records its verdict.
type releaseErrorWalkVisit[M comparable] struct {
	key   releaseErrorWalkKey[M]
	keyed bool
}

func newReleaseErrorWalk[M comparable, R any]() *releaseErrorWalk[M, R] {
	return &releaseErrorWalk[M, R]{open: make(map[releaseErrorWalkKey[M]]bool), done: make(map[releaseErrorWalkKey[M]]R)}
}

// The caller has already refused nil. A leaf without an identity is walked
// every time it is met, which is finite: it has no child.
func (self *releaseErrorWalk[M, R]) enter(err error, mode M) (releaseErrorWalkVisit[M], R, releaseErrorWalkStep) {
	var known R
	node, ok := releaseErrorNodeIdentity(err)
	if !ok {
		if releaseErrorWraps(err) {
			return releaseErrorWalkVisit[M]{}, known, releaseErrorWalkRefused
		}
		return releaseErrorWalkVisit[M]{}, known, releaseErrorWalkOpen
	}
	key := releaseErrorWalkKey[M]{node: node, mode: mode}
	if self.open[key] {
		return releaseErrorWalkVisit[M]{}, known, releaseErrorWalkRefused
	}
	if result, found := self.done[key]; found {
		return releaseErrorWalkVisit[M]{}, result, releaseErrorWalkKnown
	}
	self.open[key] = true
	return releaseErrorWalkVisit[M]{key: key, keyed: true}, known, releaseErrorWalkOpen
}

func (self *releaseErrorWalk[M, R]) leave(visit releaseErrorWalkVisit[M], result R) {
	if !visit.keyed {
		return
	}
	delete(self.open, visit.key)
	self.done[visit.key] = result
}
