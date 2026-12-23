// A parent cancellation can race the retained checkpoint load after successful
// admission. It joins that owner without reporting an invented custody loss.
package main

import (
	"context"
	"errors"

	"github.com/urfoundation/sn/v2026/internal/errorwalk"
	"github.com/urnetwork/connect/v2026/durablevolume"
)

func monitorCanceledCheckpointLoad(ctx context.Context, err error) bool {
	if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
		return false
	}
	var ownership *monitorOutputOwnershipError
	var cleanup *monitorAdmissionCleanupError
	var refused *monitorAdmissionRefusalError
	return !errors.Is(err, durablevolume.ErrIdentity) && !errors.Is(err, errRpcIdentityMismatch) && !errors.Is(err, errRpcIntegrity) && !errors.As(err, &ownership) && !errors.As(err, &cleanup) && !errors.As(err, &refused) && monitorOnlyCancellationCauses(err)
}

// Joined independent I/O/close failures are not canceled observations. Owned
// display wrappers can join a child deadline and parent cancellation without
// turning either into changed custody. Every leaf must be a cancellation.
func monitorOnlyCancellationCauses(err error) bool {
	return errorwalk.Every(err, func(cause error) errorwalk.Verdict {
		if cause == context.Canceled || cause == context.DeadlineExceeded {
			return errorwalk.Accept
		}
		return errorwalk.Descend
	})
}
