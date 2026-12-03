// SPDX-License-Identifier: MIT

package webhooktest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// Options adapts the suite to one store. The zero value suits an in-memory or
// httptest-backed store.
type Options struct {
	// Zone is the absolute zone, with trailing dot. Default "example.com.".
	Zone string
	// TTL passed to Create. Default 600.
	TTL int
	// NewName returns a fresh absolute record name under Zone for one case.
	// Default: "_acme-challenge.cmwtest-<8 random hex>." + Zone, so the parent
	// name is never the zone apex.
	NewName func() string
	// Consistency is how long a check polls List for a write to show up.
	// 0 (default) checks once. Integration runs against real APIs set it, e.g. 30s.
	Consistency time.Duration
	// PageProbe, when > 0, makes the "list-paginates" case create this many records on
	// one name. Set it above the page size of the store's API (or of the fake server).
	// 0 skips that case.
	PageProbe int
}

// Case is one named contract check. Check returns an error instead of failing a
// *testing.T, so the suite can be tested against deliberately broken stores.
type Case struct {
	Name  string
	Check func(ctx context.Context, s webhook.TXTStore, env Env) error
}

// Env is what a Check gets besides the store: the resolved options and a name and
// value source. Every record a Check creates is tracked so Run can remove it.
type Env struct {
	zone        string
	ttl         int
	newName     func() string
	consistency time.Duration
	created     *created
}

// created is every value a case created, per name, in first-touched name order.
type created struct {
	mu     sync.Mutex
	names  []string
	values map[string]map[string]bool
}

func (c *created) add(name, value string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.values[name] == nil {
		c.names = append(c.names, name)
		c.values[name] = map[string]bool{}
	}
	c.values[name][webhook.NormalizeTXTValue(value)] = true
}

// owns reports whether the case created value at name.
func (c *created) owns(name, value string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.values[name][webhook.NormalizeTXTValue(value)]
}

// Zone returns the absolute zone, with trailing dot.
func (e Env) Zone() string { return e.zone }

// TTL returns the TTL the suite passes to Create.
func (e Env) TTL() int { return e.ttl }

// NewName returns a fresh absolute record name under Zone.
func (e Env) NewName() string {
	if e.newName == nil {
		return defaultName(e.zone)
	}
	return e.newName()
}

// NewValue returns a fresh 43-char base64url value, like an ACME key authorization digest.
func (e Env) NewValue() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error since Go 1.24
	return base64.RawURLEncoding.EncodeToString(b)
}

func defaultName(zone string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "_acme-challenge.cmwtest-" + hex.EncodeToString(b) + "." + zone
}

// resolve fills in the documented defaults.
func resolve(o Options) Options {
	if o.Zone == "" {
		o.Zone = "example.com."
	}
	if !strings.HasSuffix(o.Zone, ".") {
		o.Zone += "."
	}
	if o.TTL <= 0 {
		o.TTL = 600
	}
	if o.NewName == nil {
		zone := o.Zone
		o.NewName = func() string { return defaultName(zone) }
	}
	o.Consistency = max(o.Consistency, 0)
	o.PageProbe = max(o.PageProbe, 0)
	return o
}

// newEnv returns a fresh Env for one case; o must be resolved.
func newEnv(o Options) Env {
	return Env{
		zone:        o.Zone,
		ttl:         o.TTL,
		newName:     o.NewName,
		consistency: o.Consistency,
		created:     &created{values: map[string]map[string]bool{}},
	}
}

// Run runs every case as a subtest with a fresh store from newStore, then deletes
// every record the case created (best effort, reported with t.Errorf on failure).
func Run(t *testing.T, newStore func(t *testing.T) webhook.TXTStore, opts Options) {
	t.Helper()
	if newStore == nil {
		t.Fatal("webhooktest.Run: newStore is nil")
	}
	opts = resolve(opts)
	for _, c := range Cases(opts) {
		t.Run(c.Name, func(t *testing.T) {
			if c.Name == caseListPaginates && opts.PageProbe == 0 {
				t.Skip("Options.PageProbe is 0")
			}
			s := newStore(t)
			env := newEnv(opts)
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), opts.Consistency+30*time.Second)
				defer cancel()
				if err := env.cleanup(ctx, s); err != nil {
					t.Errorf("case %s, zone %s: %v", c.Name, env.zone, err)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2*opts.Consistency+30*time.Second)
			defer cancel()
			if err := c.Check(ctx, s, env); err != nil {
				t.Errorf("case %s, zone %s: %v", c.Name, env.zone, err)
			}
		})
	}
}

// cleanup deletes every record at a touched name whose value the case created, and
// nothing else.
// shortcut: lists each name once, so a write the API has not shown yet leaks; poll up
// to Consistency here if integration runs leave records behind.
func (e Env) cleanup(ctx context.Context, s webhook.TXTStore) error {
	if e.created == nil {
		return nil
	}
	e.created.mu.Lock()
	names := slices.Clone(e.created.names)
	e.created.mu.Unlock()
	var errs []error
	for _, name := range names {
		recs, err := s.List(ctx, e.zone, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("cleanup: list %s: %w", name, err))
			continue
		}
		for _, r := range recs {
			if !e.created.owns(name, r.Value) {
				continue
			}
			if err := s.Delete(ctx, e.zone, r); err != nil {
				errs = append(errs, fmt.Errorf("cleanup: delete %s (id %s) value %s: %w", name, r.ID, r.Value, err))
			}
		}
	}
	return errors.Join(errs...)
}

// create tracks value at name, then creates it.
func (e Env) create(ctx context.Context, s webhook.TXTStore, name, value string) error {
	e.created.add(name, value)
	if err := s.Create(ctx, e.zone, name, value, e.ttl); err != nil {
		return fmt.Errorf("create %s value %s: %w", name, value, err)
	}
	return nil
}

// ensurePresent tracks value at name, then calls webhook.EnsurePresent.
func (e Env) ensurePresent(ctx context.Context, s webhook.TXTStore, name, value string) error {
	e.created.add(name, value)
	if err := webhook.EnsurePresent(ctx, s, e.zone, name, value, e.ttl); err != nil {
		return fmt.Errorf("EnsurePresent %s value %s: %w", name, value, err)
	}
	return nil
}

// ensureAbsent calls webhook.EnsureAbsent.
func (e Env) ensureAbsent(ctx context.Context, s webhook.TXTStore, name, value string) error {
	if err := webhook.EnsureAbsent(ctx, s, e.zone, name, value); err != nil {
		return fmt.Errorf("EnsureAbsent %s value %s: %w", name, value, err)
	}
	return nil
}

// waitFor lists name until ok accepts the normalized values, polling up to
// Consistency. want describes ok for the failure message.
func (e Env) waitFor(ctx context.Context, s webhook.TXTStore, name, want string, ok func([]string) bool) ([]webhook.TXTRecord, error) {
	deadline := time.Now().Add(e.consistency)
	interval := max(e.consistency/10, time.Millisecond)
	for {
		recs, err := s.List(ctx, e.zone, name)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", name, err)
		}
		got := normalized(recs)
		if ok(got) {
			return recs, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return recs, fmt.Errorf("zone %s name %s: want %s, got %q", e.zone, name, want, got)
		}
		select {
		case <-ctx.Done():
			return recs, fmt.Errorf("zone %s name %s: want %s, last got %q: %w", e.zone, name, want, got, ctx.Err())
		case <-time.After(min(left, interval)):
		}
	}
}

// expectValues waits until name holds exactly want (normalized, any order, duplicates
// counted).
func (e Env) expectValues(ctx context.Context, s webhook.TXTStore, name string, want ...string) error {
	w := slices.Sorted(slices.Values(want))
	_, err := e.waitFor(ctx, s, name, fmt.Sprintf("exactly %q", w), func(got []string) bool {
		return slices.Equal(slices.Sorted(slices.Values(got)), w)
	})
	return err
}

// expectContains waits until name holds value.
func (e Env) expectContains(ctx context.Context, s webhook.TXTStore, name, value string) error {
	_, err := e.waitFor(ctx, s, name, fmt.Sprintf("to include %q", value), func(got []string) bool {
		return slices.Contains(got, value)
	})
	return err
}

// find waits until name holds value and returns that record.
func (e Env) find(ctx context.Context, s webhook.TXTStore, name, value string) (webhook.TXTRecord, error) {
	recs, err := e.waitFor(ctx, s, name, fmt.Sprintf("to include %q", value), func(got []string) bool {
		return slices.Contains(got, value)
	})
	if err != nil {
		return webhook.TXTRecord{}, err
	}
	i := slices.IndexFunc(recs, func(r webhook.TXTRecord) bool { return webhook.NormalizeTXTValue(r.Value) == value })
	return recs[i], nil
}

func normalized(recs []webhook.TXTRecord) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = webhook.NormalizeTXTValue(r.Value)
	}
	return out
}
