package transfer

import (
	"testing"
	"time"
)

// setTransferGlobals overrides the package-level tuning variables for the
// duration of a test. Non-positive values leave the variable untouched.
func setTransferGlobals(t *testing.T, bufferSize, minimumRangeSize int64, copyDelay time.Duration) {
	t.Helper()

	oldBuffer, oldRange, oldDelay := BufferSize, MinimumRangeSize, CopyBufferDelay

	t.Cleanup(func() { BufferSize, MinimumRangeSize, CopyBufferDelay = oldBuffer, oldRange, oldDelay })

	if bufferSize > 0 {
		BufferSize = bufferSize
	}

	if minimumRangeSize > 0 {
		MinimumRangeSize = minimumRangeSize
	}

	if copyDelay > 0 {
		CopyBufferDelay = copyDelay
	}
}
