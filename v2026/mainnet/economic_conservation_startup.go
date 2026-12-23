// A supervisor may retry an unavailable startup after every partial owner has
// joined. Unknown or contradictory authority and uncertain publication stay held.
package main

import (
	"context"
	"os"
	"syscall"

	"github.com/urfoundation/sn/v2026/internal/errorwalk"
	"github.com/urnetwork/connect/v2026/durablevolume"
)

// This classifier never invokes custom Is/As and cannot accept an empty, cyclic,
// typed-nil or malformed graph as retry authority. Every actual leaf must be a
// known observation/resource error; a joined hard cause therefore dominates.
func economicConservationStartupPending(err error) bool {
	return errorwalk.Every(err, func(cause error) errorwalk.Verdict {
		switch cause.(type) {
		case *monitorAdmissionCleanupError, *monitorOutputOwnershipError:
			return errorwalk.Refuse
		}
		if cause == context.DeadlineExceeded || cause == durablevolume.ErrBusy || cause == durablevolume.ErrUnavailable || cause == os.ErrClosed {
			return errorwalk.Accept
		}
		if errno, ok := cause.(syscall.Errno); ok {
			switch errno {
			case syscall.EAGAIN, syscall.EBUSY, syscall.EIO, syscall.EMFILE, syscall.ENFILE, syscall.ENOSPC, syscall.EDQUOT, syscall.EINTR, syscall.ETIMEDOUT, syscall.EBADF:
				return errorwalk.Accept
			}
			return errorwalk.Refuse
		}
		return errorwalk.Descend
	})
}
