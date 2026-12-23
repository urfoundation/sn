//go:build linux || darwin

package validator

import (
	"errors"
	"time"

	"github.com/urfoundation/sn/v2026/crv4"
)

// ValidatorUploadNativeStatus is what an upload admission's refreshes last read
// of the native chain, for an operator's gauges. It admits nothing.
//
// Subtensor replaces its runtime every few days. A runtime that is neither the
// approved one nor a successor the signed config admits stops the validator's
// steering, and this admission refuses every validator upload, until a release
// that admits it is installed (sn mainnet/VALIDATOR-PRODUCTION-RUNTIME.md).
// RuntimeAdmitted false names that runtime while the refusal lasts.
type ValidatorUploadNativeStatus struct {
	// The last finalized head a refresh read in full and its chain time; zero
	// until one has. A head past the approval's window is refused unread, so
	// the last head inside it stays.
	HeadBlock uint64
	HeadTime  time.Time
	// The runtime at the newest head whose runtime a refresh authenticated or
	// refused, whether it was admitted, and when (the refresh's clock); zero
	// until a refresh has judged one. A refresh that fails for another reason
	// leaves these as they were.
	Runtime         crv4.RuntimeVersionIdentity
	RuntimeAdmitted bool
	RuntimeObserved time.Time
}

// NativeStatus reports a copy of what the refreshes last read of the native
// chain.
func (self *ValidatorUploadAdmission) NativeStatus() ValidatorUploadNativeStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.nativeStatus
}

// Keeps a complete native observation, or the runtime a failed one refused:
// unreviewed, or not an admitted successor of the approved runtime.
func (self *ValidatorUploadAdmission) observeNativeStatus(observer ValidatorUploadNativeObserver, err error, now time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err == nil {
		self.nativeStatus = ValidatorUploadNativeStatus{HeadBlock: observer.Number, HeadTime: time.UnixMilli(int64(observer.TimestampMillis)).UTC(),
			Runtime: observer.Runtime, RuntimeAdmitted: true, RuntimeObserved: now}
		return
	}
	var unreviewed *crv4.UnreviewedRuntimeError
	var refused *crv4.RuntimeSuccessorRefusedError
	switch {
	case errors.As(err, &unreviewed):
		self.nativeStatus.Runtime = unreviewed.Version
	case errors.As(err, &refused):
		self.nativeStatus.Runtime = refused.Version
	default:
		return
	}
	self.nativeStatus.RuntimeAdmitted, self.nativeStatus.RuntimeObserved = false, now
}
