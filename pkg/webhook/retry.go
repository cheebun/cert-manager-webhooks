// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"time"
)

// Policy bounds how Do retries.
type Policy struct {
	Attempts  int           // total tries, including the first
	Base, Max time.Duration // backoff bounds
}

// DefaultPolicy is the policy providers use unless they have a reason not to.
var DefaultPolicy = Policy{Attempts: 4, Base: 500 * time.Millisecond, Max: 8 * time.Second}

// retryableError marks an error that Do may retry.
type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

// normalized applies the documented fallbacks: Attempts < 1 is 1, a non-positive Base or
// Max is DefaultPolicy's.
func (p Policy) normalized() Policy {
	p.Attempts = max(p.Attempts, 1)
	if p.Base <= 0 {
		p.Base = DefaultPolicy.Base
	}
	if p.Max <= 0 {
		p.Max = DefaultPolicy.Max
	}
	return p
}

// backoff returns the full-jitter wait before retry n (n = 1 is the first retry):
// uniform in [0, min(Max, Base*2^(n-1))].
func backoff(p Policy, n int) time.Duration {
	ceil := p.Base
	for i := 1; i < n && ceil < p.Max; i++ { // doubling stops at Max, so it cannot overflow
		ceil *= 2
	}
	ceil = min(ceil, p.Max)
	return time.Duration(rand.Int64N(int64(ceil) + 1)) //nolint:gosec // jitter, not security
}

// Do calls fn until it succeeds, fails with an error not marked by Retryable, runs out of
// attempts, or ctx is done. Errors not marked by Retryable are returned unchanged.
func Do(ctx context.Context, p Policy, fn func(ctx context.Context) error) error {
	p = p.normalized()
	for n := 1; ; n++ {
		err := fn(ctx)
		if err == nil {
			return nil
		}
		if _, ok := errors.AsType[*retryableError](err); !ok {
			return err
		}
		if n >= p.Attempts {
			return fmt.Errorf("gave up after %d attempts: %w", n, err)
		}
		if ctx.Err() != nil {
			return fmt.Errorf("stopped after %d attempts: %w: %w", n, ctx.Err(), err)
		}
		t := time.NewTimer(backoff(p, n))
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("stopped after %d attempts: %w: %w", n, ctx.Err(), err)
		case <-t.C:
		}
	}
}

// Retryable marks err so that Do retries it. Retryable(nil) returns nil.
func Retryable(err error) error {
	if err == nil {
		return nil
	}
	return &retryableError{err: err}
}

// IsRetryableStatus reports whether an HTTP status code is worth retrying:
// 429, 500, 502, 503 and 504.
func IsRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}
