// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

var (
	errTransient = errors.New("transient")
	errFatal     = errors.New("fatal")
)

// fastPolicy keeps retry tests in the millisecond range.
func fastPolicy(attempts int) Policy {
	return Policy{Attempts: attempts, Base: time.Millisecond, Max: 2 * time.Millisecond}
}

// scripted returns fn that yields results[i] on call i (the last one repeats) and a call counter.
func scripted(results ...error) (fn func(context.Context) error, calls *int) {
	calls = new(int)
	return func(context.Context) error {
		i := min(*calls, len(results)-1)
		*calls++
		return results[i]
	}, calls
}

func TestDo(t *testing.T) {
	t.Parallel()
	retry := Retryable(errTransient)
	tests := []struct {
		name      string
		policy    Policy
		results   []error
		wantCalls int
		wantErr   error  // nil means success
		wantMsg   string // substring of the error text
	}{
		{"success first try", fastPolicy(4), []error{nil}, 1, nil, ""},
		{"success on attempt 3 of 4", fastPolicy(4), []error{retry, retry, nil}, 3, nil, ""},
		{"non-retryable makes one call", fastPolicy(4), []error{errFatal}, 1, errFatal, ""},
		{"non-retryable after a retry", fastPolicy(4), []error{retry, errFatal}, 2, errFatal, ""},
		{"four retryable failures", fastPolicy(4), []error{retry}, 4, errTransient, "4 attempts"},
		{"wrapped marker still retried", fastPolicy(3), []error{fmt.Errorf("call: %w", retry)}, 3, errTransient, "3 attempts"},
		{"zero attempts treated as one", fastPolicy(0), []error{retry}, 1, errTransient, "1 attempts"},
		{"negative attempts treated as one", fastPolicy(-3), []error{retry}, 1, errTransient, "1 attempts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fn, calls := scripted(tt.results...)
			err := Do(t.Context(), tt.policy, fn)
			if *calls != tt.wantCalls {
				t.Errorf("calls = %d, want %d", *calls, tt.wantCalls)
			}
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want it to wrap %v", err, tt.wantErr)
			}
			if !strings.Contains(fmt.Sprint(err), tt.wantMsg) {
				t.Errorf("err = %q, want it to contain %q", err, tt.wantMsg)
			}
		})
	}
}

func TestDoContextDone(t *testing.T) {
	t.Parallel()
	t.Run("cancelled during call", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		err := Do(ctx, fastPolicy(4), func(context.Context) error {
			calls++
			cancel()
			return Retryable(errTransient)
		})
		if calls != 1 {
			t.Errorf("calls = %d, want 1", calls)
		}
		if !errors.Is(err, context.Canceled) || !errors.Is(err, errTransient) {
			t.Errorf("err = %v, want it to wrap context.Canceled and the last error", err)
		}
	})
	t.Run("deadline during backoff", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		fn, calls := scripted(Retryable(errTransient))
		start := time.Now()
		// shortcut: the backoff is random in [0, 1h]; about 1 run in 180k draws < 20ms and makes a
		// second call. Make the jitter source injectable if this ever flakes in CI.
		err := Do(ctx, Policy{Attempts: 4, Base: time.Hour, Max: time.Hour}, fn)
		if d := time.Since(start); d > time.Second {
			t.Errorf("Do returned after %v, want it to stop at the deadline", d)
		}
		if *calls != 1 {
			t.Errorf("calls = %d, want 1", *calls)
		}
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errTransient) {
			t.Errorf("err = %v, want it to wrap context.DeadlineExceeded and the last error", err)
		}
	})
}

func TestPolicyDefaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   Policy
		want Policy
	}{
		{"all zero", Policy{}, Policy{Attempts: 1, Base: DefaultPolicy.Base, Max: DefaultPolicy.Max}},
		{"zero base", Policy{Attempts: 3, Max: time.Second}, Policy{Attempts: 3, Base: DefaultPolicy.Base, Max: time.Second}},
		{"zero max", Policy{Attempts: 3, Base: time.Millisecond}, Policy{Attempts: 3, Base: time.Millisecond, Max: DefaultPolicy.Max}},
		{"kept", fastPolicy(2), fastPolicy(2)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.in.normalized(); got != tt.want {
				t.Errorf("normalized() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestBackoffFullJitterBounds(t *testing.T) {
	t.Parallel()
	p := Policy{Attempts: 10, Base: 10 * time.Millisecond, Max: 50 * time.Millisecond}
	// Retry n waits at most min(Max, Base*2^(n-1)).
	caps := []time.Duration{10, 20, 40, 50, 50, 50, 50, 50}
	for i, c := range caps {
		n := i + 1
		upper := c * time.Millisecond
		for range 200 {
			if d := backoff(p, n); d < 0 || d > upper {
				t.Fatalf("backoff(n=%d) = %v, want within [0, %v]", n, d, upper)
			}
		}
	}
	if d := backoff(p, 1000); d < 0 || d > p.Max {
		t.Errorf("backoff(n=1000) = %v, want within [0, %v] without overflow", d, p.Max)
	}
}

func TestRetryable(t *testing.T) {
	t.Parallel()
	if err := Retryable(nil); err != nil {
		t.Errorf("Retryable(nil) = %v, want nil", err)
	}
	wrapped := fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", Retryable(errTransient)))
	var re *retryableError
	if !errors.As(wrapped, &re) {
		t.Errorf("errors.As did not find the retryable marker in %v", wrapped)
	}
	if !errors.Is(wrapped, errTransient) {
		t.Errorf("marker hides the original error: %v", wrapped)
	}
	if got := Retryable(errTransient).Error(); got != errTransient.Error() {
		t.Errorf("Retryable(err).Error() = %q, want %q", got, errTransient.Error())
	}
}

func TestIsRetryableStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		code int
		want bool
	}{
		{429, true}, {500, true}, {502, true}, {503, true}, {504, true},
		{200, false}, {400, false}, {401, false}, {403, false}, {404, false}, {501, false},
	}
	for _, tt := range tests {
		if got := IsRetryableStatus(tt.code); got != tt.want {
			t.Errorf("IsRetryableStatus(%d) = %v, want %v", tt.code, got, tt.want)
		}
	}
}

func TestWithCallTimeout(t *testing.T) {
	t.Parallel()
	t.Run("sets call timeout", func(t *testing.T) {
		t.Parallel()
		before := time.Now()
		ctx, cancel := WithCallTimeout(context.Background())
		defer cancel()
		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("no deadline set")
		}
		if lo, hi := before.Add(CallTimeout), time.Now().Add(CallTimeout); dl.Before(lo) || dl.After(hi) {
			t.Errorf("deadline = %v, want within [%v, %v]", dl, lo, hi)
		}
		cancel()
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("after cancel, ctx.Err() = %v, want context.Canceled", ctx.Err())
		}
	})
	t.Run("sooner parent deadline wins", func(t *testing.T) {
		t.Parallel()
		parent, cancelParent := context.WithTimeout(context.Background(), time.Second)
		defer cancelParent()
		want, _ := parent.Deadline()
		ctx, cancel := WithCallTimeout(parent)
		defer cancel()
		if got, ok := ctx.Deadline(); !ok || !got.Equal(want) {
			t.Errorf("deadline = %v (set %v), want parent's %v", got, ok, want)
		}
	})
}
