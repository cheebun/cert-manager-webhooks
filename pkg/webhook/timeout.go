// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"time"
)

// CallTimeout bounds a single provider API call.
const CallTimeout = 30 * time.Second

// WithCallTimeout returns a context that expires after CallTimeout, or at ctx's deadline
// if that is sooner. Stores wrap each API call in it; Do wraps the whole sequence.
func WithCallTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, CallTimeout)
}
