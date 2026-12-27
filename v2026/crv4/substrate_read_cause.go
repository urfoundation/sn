// Native read classifiers read the whole cause graph, however deep, through one
// shared walk (internal/errorwalk). Opaque transport markers still retain their
// own complete cause; custom matchers grant nothing.
package crv4

import "github.com/urfoundation/sn/v2026/internal/errorwalk"

// How a cause was reached decides its verdict: below a physical transport
// wrapper a bare EOF is a lost connection, and outside one it is not.
type substrateReadCauseMode struct {
	transportOrigin      bool
	allowReconnectMarker bool
}

type substrateReadCauseWalk = errorwalk.Walk[substrateReadCauseMode, bool]

func newSubstrateReadCauseWalk() *substrateReadCauseWalk {
	return errorwalk.New[substrateReadCauseMode, bool]()
}

// An empty or malformed branch is incomplete evidence, even if its first
// member would otherwise admit a transient failure.
func substrateReadCauseBranch(causes []error) bool {
	return len(causes) != 0 && len(causes) <= errorwalk.MaximumJoinWidth
}

// Concrete trusted errno and transport leaves are handled before this guard.
// Arbitrary Is/As implementations must not override the complete cause tree.
func substrateReadCustomMatcher(err error) bool {
	switch err.(type) {
	case interface{ Is(error) bool }, interface{ As(any) bool }:
		return true
	default:
		return false
	}
}
