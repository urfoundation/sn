// Artifact availability preserves all observed transport causes. Incomplete
// error graphs and joined hard causes cannot establish a retryable absence.
package validator

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"

	"github.com/urfoundation/sn/v2026/internal/errorwalk"
)

// The whole graph is read, however deep; a cycle, a nil branch or a join
// wider than 128 children establishes nothing.
func artifactObservationPendingCause(err error) bool {
	walk := errorwalk.New[bool, bool]()
	var inspect func(error, bool) bool
	inspect = func(cause error, transport bool) (pending bool) {
		if errorwalk.Nil(cause) {
			return false
		}
		entered, known, step := walk.Enter(cause, transport)
		switch step {
		case errorwalk.Known:
			return known
		case errorwalk.Cyclic:
			return false
		}
		defer func() { walk.Leave(entered, pending) }()
		if many, ok := cause.(interface{ Unwrap() []error }); ok {
			children := many.Unwrap()
			if len(children) == 0 || len(children) > errorwalk.MaximumJoinWidth {
				return false
			}
			for _, child := range children {
				if !inspect(child, transport) {
					return false
				}
			}
			return true
		}
		switch observed := cause.(type) {
		case *url.Error:
			return inspect(observed.Err, true)
		case *net.OpError:
			return inspect(observed.Err, true)
		case *releaseHttpGetStatusError:
			return observed.status == http.StatusNotFound || observed.status == http.StatusRequestTimeout || observed.status == http.StatusTooEarly || observed.status == http.StatusTooManyRequests || observed.status >= 500 && observed.status <= 599
		}
		if single, ok := cause.(interface{ Unwrap() error }); ok {
			return inspect(single.Unwrap(), transport)
		}
		switch cause {
		case context.DeadlineExceeded, net.ErrClosed, syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.ECONNABORTED, syscall.ENETDOWN, syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.EPIPE, syscall.ETIMEDOUT:
			return true
		case io.EOF, io.ErrUnexpectedEOF:
			return transport
		case context.Canceled:
			return false
		}
		if network, ok := cause.(net.Error); ok {
			return network.Timeout() || network.Temporary()
		}
		return false
	}
	return inspect(err, false)
}
