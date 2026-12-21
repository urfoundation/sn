// Package errorwalk reads an error graph whole, however deep, and still
// terminates on any graph.
//
// A classifier that stops at a depth or a node allowance judges a deep but
// ordinary graph on its shape alone: a rate-limit refusal joined under one
// wrapper per closed resource sat past such an allowance, was taken for a hard
// failure, and ended a process that should have waited. Termination rests on
// node identity instead. A node met again while its own walk is still open
// closes a cycle, which no verdict may rest on. A node met again after its walk
// ended is a shared branch, whose verdict the walk already holds, so a graph of
// shared branches costs one visit per node and mode, never one per path.
package errorwalk

import "reflect"

// MaximumJoinWidth is the most children one join may have. A wider join is
// malformed: every owner that joins its failures bounds how many it joins.
const MaximumJoinWidth = 128

// A node's identity within one walk when the value itself cannot be one: a
// slice, map or function is its type and address.
type address struct {
	kind    reflect.Type
	pointer uintptr
	length  int
}

// Identity is a node's identity within one walk. A comparable error is its own
// identity, and a slice, map or function its type and address. A struct or
// array value that holds one of those has none: its copies cannot be told
// apart, so only a leaf may be such a value.
func Identity(err error) (any, bool) {
	value := reflect.ValueOf(err)
	if value.Comparable() {
		return err, true
	}
	switch value.Kind() {
	case reflect.Slice:
		return address{kind: value.Type(), pointer: value.Pointer(), length: value.Len()}, true
	case reflect.Map, reflect.Func:
		return address{kind: value.Type(), pointer: value.Pointer()}, true
	}
	return nil, false
}

// Nil reports a nil interface, or a nil value of a reference kind. Neither is
// ever a cause, and no method may be called on it.
func Nil(err error) bool {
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

// Wraps reports whether the value declares a child. Only the type is asked; no
// Unwrap runs.
func Wraps(err error) bool {
	switch err.(type) {
	case interface{ Unwrap() []error }, interface{ Unwrap() error }:
		return true
	}
	return false
}

// Step is what a walk does with a node it enters.
type Step uint8

const (
	// Open: walk the node, then leave it with its verdict.
	Open Step = iota
	// Known: the node's verdict in this mode is already known.
	Known
	// Cyclic: the node closes a cycle, or wraps a child without an identity
	// of its own, so nothing could tell it apart from its copies in a cycle.
	// Either way no verdict rests on it.
	Cyclic
)

type key[M comparable] struct {
	node any
	mode M
}

// Walk holds one walk's open and finished nodes. A classifier whose verdict
// depends on how a node was reached (through a transport wrapper, say) passes
// that as the mode, so a shared branch is reused only in the same mode.
type Walk[M comparable, R any] struct {
	open map[key[M]]bool
	done map[key[M]]R
}

// Visit is an entered node; Leave records its verdict.
type Visit[M comparable] struct {
	key   key[M]
	keyed bool
}

func New[M comparable, R any]() *Walk[M, R] {
	return &Walk[M, R]{open: make(map[key[M]]bool), done: make(map[key[M]]R)}
}

// Enter admits a node the caller has already found not Nil. A leaf without an
// identity is walked every time it is met, which is finite: it has no child.
func (self *Walk[M, R]) Enter(err error, mode M) (Visit[M], R, Step) {
	var known R
	node, ok := Identity(err)
	if !ok {
		if Wraps(err) {
			return Visit[M]{}, known, Cyclic
		}
		return Visit[M]{}, known, Open
	}
	key := key[M]{node: node, mode: mode}
	if self.open[key] {
		return Visit[M]{}, known, Cyclic
	}
	if result, found := self.done[key]; found {
		return Visit[M]{}, result, Known
	}
	self.open[key] = true
	return Visit[M]{key: key, keyed: true}, known, Open
}

// Leave closes an entered node with its verdict.
func (self *Walk[M, R]) Leave(visit Visit[M], result R) {
	if !visit.keyed {
		return
	}
	delete(self.open, visit.key)
	self.done[visit.key] = result
}

// Verdict is what a classifier says of one node before its children are read.
type Verdict uint8

const (
	// Refuse: the whole graph is refused, whatever lies below the node.
	Refuse Verdict = iota
	// Accept: the node is accepted, and what lies below it is not read.
	Accept
	// Descend: the node's children decide. A leaf has none and is refused.
	Descend
)

// Every reports whether judge accepts every cause of the graph. A nil cause, a
// cycle, an empty join and a join wider than MaximumJoinWidth are refused. It
// calls no method of an error but Unwrap, and each node's Unwrap once.
func Every(err error, judge func(error) Verdict) bool {
	walk := New[struct{}, bool]()
	var visit func(error) bool
	visit = func(cause error) (accepted bool) {
		if Nil(cause) {
			return false
		}
		entered, known, step := walk.Enter(cause, struct{}{})
		switch step {
		case Known:
			return known
		case Cyclic:
			return false
		}
		defer func() { walk.Leave(entered, accepted) }()
		switch judge(cause) {
		case Accept:
			return true
		case Refuse:
			return false
		}
		switch wrapper := cause.(type) {
		case interface{ Unwrap() []error }:
			children := wrapper.Unwrap()
			if len(children) == 0 || len(children) > MaximumJoinWidth {
				return false
			}
			for _, child := range children {
				if !visit(child) {
					return false
				}
			}
			return true
		case interface{ Unwrap() error }:
			return visit(wrapper.Unwrap())
		}
		return false
	}
	return visit(err)
}
