// Assignment capture classifies the original read causes within one finite
// traversal. Cancellation and retry share the original hard-cause rules.
package validator

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"syscall"

	gethrpc "github.com/ethereum/go-ethereum/rpc"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/internal/errorwalk"
)

// Refuses malformed and explicitly hard nodes before unwrapping; branches
// cannot use custom matching to substitute transport authority for their
// original cause. Standard errno has its own concrete taxonomy despite
// implementing Is. Depth and size decide nothing: each classification walks
// the whole original once, and only a cycle refuses on shape.
func attemptReadCauseAdmit(err error) bool {
	if errorwalk.Nil(err) {
		return false
	}
	if _, standard := crv4.StandardContextError(err); standard {
		// net's own deadline or cancellation value; callers judge it as the
		// context error it stands for.
		return true
	}
	switch cause := err.(type) {
	case *os.PathError, *os.LinkError, *TrailFatalError:
		return false
	case *net.DNSError:
		return !cause.IsNotFound
	case syscall.Errno:
		return true
	case interface{ Is(error) bool }, interface{ As(any) bool }:
		return false
	}
	return true
}

// Requires typed binding-read provenance on every branch and refuses any
// cancellation, integrity state, or unknown failure in the original tree.
func retryableAttemptBindingReadError(err error) bool {
	retryable, bindingRead := classifyAttemptBindingReadRetry(err, false)
	return retryable && bindingRead
}

// Owns one walk of the complete original cause.
func classifyAttemptBindingReadRetry(err error, bindingRead bool) (bool, bool) {
	return classifyAttemptBindingReadRetryWalk(err, bindingRead, errorwalk.New[bool, [2]bool]())
}

// Preserves typed provenance through ordinary wrappers without promoting an
// untyped sibling. All joined causes must independently authorize retry.
func classifyAttemptBindingReadRetryWalk(err error, bindingRead bool, walk *errorwalk.Walk[bool, [2]bool]) (retryable bool, sawBindingRead bool) {
	if !attemptReadCauseAdmit(err) {
		return false, bindingRead
	}
	entered, known, step := walk.Enter(err, bindingRead)
	switch step {
	case errorwalk.Known:
		return known[0], known[1]
	case errorwalk.Cyclic:
		return false, bindingRead
	}
	defer func() { walk.Leave(entered, [2]bool{retryable, sawBindingRead}) }()
	if standard, ok := crv4.StandardContextError(err); ok {
		err = standard
	}
	if readErr, ok := err.(*attemptBindingReadError); ok {
		return classifyAttemptBindingReadRetryWalk(readErr.cause, true, walk)
	}
	// A concrete dns failure may have no underlying error. If it does have
	// one, that original cause still has to pass the complete walk below.
	if dnsErr, ok := err.(*net.DNSError); ok && dnsErr.UnwrapErr == nil {
		return bindingRead && (dnsErr.Timeout() || dnsErr.Temporary()), bindingRead
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 || len(causes) > errorwalk.MaximumJoinWidth {
			return false, bindingRead
		}
		seenBindingRead := bindingRead
		for _, cause := range causes {
			retryable, causeBindingRead := classifyAttemptBindingReadRetryWalk(cause, bindingRead, walk)
			seenBindingRead = seenBindingRead || causeBindingRead
			if !retryable {
				return false, seenBindingRead
			}
		}
		return true, seenBindingRead
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return classifyAttemptBindingReadRetryWalk(wrapped.Unwrap(), bindingRead, walk)
	}
	if !bindingRead {
		return false, false
	}
	if err == context.DeadlineExceeded || err == io.EOF || err == io.ErrUnexpectedEOF {
		return true, true
	}
	if err == context.Canceled {
		return false, true
	}
	if netErr, ok := err.(net.Error); ok && (netErr.Timeout() || netErr.Temporary()) {
		return true, true
	}
	statusCode := 0
	switch httpErr := err.(type) {
	case gethrpc.HTTPError:
		statusCode = httpErr.StatusCode
	case *gethrpc.HTTPError:
		statusCode = httpErr.StatusCode
	}
	switch statusCode {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true, true
	}
	switch err {
	case syscall.ECONNABORTED, syscall.ECONNREFUSED, syscall.ECONNRESET,
		syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.EPIPE, syscall.ETIMEDOUT:
		return true, true
	}
	return false, true
}

// Only a complete tree of the owner's exact context cause may omit the fatal
// assigned-work result. Local file and lifecycle failures remain hard.
func onlyAttemptContextError(err, want error) bool {
	if want != context.Canceled && want != context.DeadlineExceeded {
		return false
	}
	return onlyAttemptContextErrorWalk(err, want, errorwalk.New[struct{}, bool]())
}

// Cancellation examines the same complete original tree as retry, before any
// wrapper can hide a second hard cause or invoke a foreign matching method.
func onlyAttemptContextErrorWalk(err, want error, walk *errorwalk.Walk[struct{}, bool]) (only bool) {
	if !attemptReadCauseAdmit(err) {
		return false
	}
	entered, known, step := walk.Enter(err, struct{}{})
	switch step {
	case errorwalk.Known:
		return known
	case errorwalk.Cyclic:
		return false
	}
	defer func() { walk.Leave(entered, only) }()
	if standard, ok := crv4.StandardContextError(err); ok {
		err = standard
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 || len(causes) > errorwalk.MaximumJoinWidth {
			return false
		}
		for _, cause := range causes {
			if !onlyAttemptContextErrorWalk(cause, want, walk) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return onlyAttemptContextErrorWalk(wrapped.Unwrap(), want, walk)
	}
	return err == want
}
