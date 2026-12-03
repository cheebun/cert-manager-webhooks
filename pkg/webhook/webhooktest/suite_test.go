// SPDX-License-Identifier: MIT

package webhooktest

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const testPageSize = 3

// pagedStore fetches List page by page, like a provider over a paginated API.
type pagedStore struct{ *MemStore }

func (s pagedStore) page(ctx context.Context, zone, name string, i int) ([]webhook.TXTRecord, error) {
	recs, err := s.MemStore.List(ctx, zone, name)
	if err != nil {
		return nil, err
	}
	lo := min(i*testPageSize, len(recs))
	return recs[lo:min(lo+testPageSize, len(recs))], nil
}

func (s pagedStore) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	out := []webhook.TXTRecord{}
	for i := 0; ; i++ {
		p, err := s.page(ctx, zone, name, i)
		if err != nil {
			return nil, err
		}
		out = append(out, p...)
		if len(p) < testPageSize {
			return out, nil
		}
	}
}

// lagStore hides a value from List until lag after its latest Create.
type lagStore struct {
	*MemStore
	lag  time.Duration
	mu   sync.Mutex
	born map[string]time.Time
}

func newLagStore(lag time.Duration) *lagStore {
	return &lagStore{MemStore: NewMemStore(), lag: lag, born: map[string]time.Time{}}
}

func (s *lagStore) Create(ctx context.Context, zone, name, value string, ttl int) error {
	if err := s.MemStore.Create(ctx, zone, name, value, ttl); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.born[value] = time.Now()
	return nil
}

func (s *lagStore) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	recs, err := s.MemStore.List(ctx, zone, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(recs, func(r webhook.TXTRecord) bool { return time.Since(s.born[r.Value]) < s.lag }), err
}

// failAtStore fails its k-th call (1-based, any op) with errBoom.
type failAtStore struct {
	*MemStore
	k int64
	n atomic.Int64
}

func (s *failAtStore) hit() bool { return s.n.Add(1) == s.k }

func (s *failAtStore) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	if s.hit() {
		return nil, errBoom
	}
	return s.MemStore.List(ctx, zone, name)
}

func (s *failAtStore) Create(ctx context.Context, zone, name, value string, ttl int) error {
	if s.hit() {
		return errBoom
	}
	return s.MemStore.Create(ctx, zone, name, value, ttl)
}

func (s *failAtStore) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	if s.hit() {
		return errBoom
	}
	return s.MemStore.Delete(ctx, zone, rec)
}

func caseNames(cs []Case) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}

func caseByName(t *testing.T, opts Options, n string) Case {
	t.Helper()
	cs := Cases(opts)
	i := slices.IndexFunc(cs, func(c Case) bool { return c.Name == n })
	if i < 0 {
		t.Fatalf("no case %q", n)
	}
	return cs[i]
}

func TestCasesNamesAndOrder(t *testing.T) {
	t.Parallel()
	want := []string{
		"list-empty", "create-then-list", "create-keeps-others", "create-duplicate",
		"delete-only-target", "delete-gone-is-nil", "list-isolated", "list-paginates",
		"list-cancelled-ctx", "ensure-present-adds", "ensure-present-idempotent",
		"ensure-absent-only-matching", "ensure-absent-no-match", "ensure-absent-idempotent",
		"wildcard-and-apex", "concurrent-present",
	}
	if got := caseNames(Cases(Options{})); !slices.Equal(got, want) {
		t.Fatalf("Cases() names = %q, want %q", got, want)
	}
}

// TestRunPasses runs the whole suite against correct stores, checks it leaves every
// store empty, skips list-paginates only without PageProbe, and is fast.
func TestRunPasses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		newStore func() (webhook.TXTStore, *MemStore)
		opts     Options
	}{
		{"MemStore", func() (webhook.TXTStore, *MemStore) { m := NewMemStore(); return m, m }, Options{}},
		{"MemStoreRejectDuplicates", func() (webhook.TXTStore, *MemStore) {
			m := NewMemStore(WithRejectDuplicates())
			return m, m
		}, Options{}},
		{"MemStorePageProbe", func() (webhook.TXTStore, *MemStore) { m := NewMemStore(); return m, m }, Options{PageProbe: 7}},
		{"PagedStore", func() (webhook.TXTStore, *MemStore) { m := NewMemStore(); return pagedStore{m}, m }, Options{PageProbe: 7}},
		{"LagStore", func() (webhook.TXTStore, *MemStore) {
			l := newLagStore(20 * time.Millisecond)
			return l, l.MemStore
		}, Options{Consistency: time.Second, PageProbe: 7}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var (
				mu    sync.Mutex
				mems  []*MemStore
				names []string
			)
			start := time.Now()
			Run(t, func(st *testing.T) webhook.TXTStore {
				s, m := tt.newStore()
				mu.Lock()
				defer mu.Unlock()
				mems = append(mems, m)
				names = append(names, st.Name())
				return s
			}, tt.opts)
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("suite took %v, want < 2s", d)
			}
			for i, m := range mems {
				if recs := m.Records(); len(recs) != 0 {
					t.Errorf("%s left records %v", names[i], recs)
				}
			}
			ranPaging := slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "/list-paginates") })
			if want := tt.opts.PageProbe > 0; ranPaging != want {
				t.Errorf("list-paginates ran = %v, want %v", ranPaging, want)
			}
			if len(mems) == 0 {
				t.Fatal("newStore never called")
			}
		})
	}
}

func TestRunKeepsForeignRecords(t *testing.T) {
	t.Parallel()
	foreign := []webhook.TXTRecord{
		{Name: "example.com.", Value: "foreign-apex"},
		{Name: "_acme-challenge.example.com.", Value: "foreign-challenge"},
	}
	var mems []*MemStore
	Run(t, func(st *testing.T) webhook.TXTStore {
		m := NewMemStore()
		for _, r := range foreign {
			if err := m.Create(context.Background(), "example.com.", r.Name, r.Value, 60); err != nil {
				st.Fatalf("seed: %v", err)
			}
		}
		mems = append(mems, m)
		return m
	}, Options{PageProbe: 7})
	for _, m := range mems {
		got := m.Records()
		if len(got) != len(foreign) || got[0].Value != foreign[0].Value || got[1].Value != foreign[1].Value {
			t.Errorf("after Run records = %v, want only the seeded %v", got, foreign)
		}
	}
}

func TestCleanupDeletesOnlyOwnValues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := newEnv(resolve(Options{}))
	n := env.NewName()
	m := NewMemStore()
	mustCreate(t, m, env.Zone(), n, "foreign-same-name")
	mustCreate(t, m, env.Zone(), "other."+env.Zone(), "foreign-other-name")
	mine := env.NewValue()
	if err := env.create(ctx, m, n, mine); err != nil {
		t.Fatal(err)
	}
	if err := env.create(ctx, m, n, `"`+env.NewValue()+`"`); err != nil { // quoted form still ours
		t.Fatal(err)
	}
	if err := env.cleanup(ctx, m); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if got := values(m.Records()); !slices.Equal(got, []string{"foreign-same-name", "foreign-other-name"}) {
		t.Fatalf("after cleanup values = %q, want only the foreign ones", got)
	}
}

func TestCleanupReportsErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, op := range []Op{OpList, OpDelete} {
		env := newEnv(resolve(Options{}))
		n := env.NewName()
		m := NewMemStore()
		if err := env.create(ctx, m, n, env.NewValue()); err != nil {
			t.Fatal(err)
		}
		m.FailNext(op, errBoom, 1)
		err := env.cleanup(ctx, m)
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), n) {
			t.Errorf("cleanup with failing %s = %v, want errBoom naming %s", op, err, n)
		}
	}
	if err := (Env{}).cleanup(ctx, NewMemStore()); err != nil {
		t.Errorf("zero Env cleanup = %v, want nil", err)
	}
}

// TestBrokenStoresFail checks every broken store fails at least its listed cases.
func TestBrokenStoresFail(t *testing.T) {
	t.Parallel()
	opts := resolve(Options{PageProbe: 7})
	for _, b := range brokenStores {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			var failed []string
			for _, c := range Cases(opts) {
				if err := c.Check(context.Background(), b.store(), newEnv(opts)); err != nil {
					failed = append(failed, c.Name)
					t.Logf("%s: %v", c.Name, err)
				}
			}
			t.Logf("%s fails %q", b.name, failed)
			for _, n := range b.mustFail {
				if !slices.Contains(failed, n) {
					t.Errorf("%s passed %s, want failure", b.name, n)
				}
			}
		})
	}
}

// TestStoreErrorsFailCases fails each store call of each case in turn and requires the
// case to return that error, wrapped.
func TestStoreErrorsFailCases(t *testing.T) {
	t.Parallel()
	opts := resolve(Options{PageProbe: 7})
	for _, c := range Cases(opts) {
		if c.Name == "list-cancelled-ctx" { // a failing List is what it expects
			continue
		}
		clean := NewMemStore()
		if err := c.Check(context.Background(), clean, newEnv(opts)); err != nil {
			t.Fatalf("%s on MemStore: %v", c.Name, err)
		}
		total := int64(len(clean.Calls()))
		for k := int64(1); k <= total; k++ {
			s := &failAtStore{MemStore: NewMemStore(), k: k}
			if err := c.Check(context.Background(), s, newEnv(opts)); !errors.Is(err, errBoom) {
				t.Errorf("%s with call %d/%d failing = %v, want errBoom", c.Name, k, total, err)
			}
		}
	}
}

func TestPollingGivesUp(t *testing.T) {
	t.Parallel()
	c := caseByName(t, Options{}, "create-then-list")
	start := time.Now()
	err := c.Check(context.Background(), newLagStore(time.Hour), newEnv(resolve(Options{Consistency: 30 * time.Millisecond})))
	if err == nil || !strings.Contains(err.Error(), "example.com.") {
		t.Fatalf("Check = %v, want a timeout error naming the zone", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("gave up after %v, want about 30ms", d)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err = c.Check(ctx, newLagStore(time.Hour), newEnv(resolve(Options{Consistency: time.Hour})))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Check with expiring ctx = %v, want DeadlineExceeded", err)
	}
}

func TestListIsolatedRejectsApexParent(t *testing.T) {
	t.Parallel()
	opts := resolve(Options{NewName: func() string { return "_acme-challenge.example.com." }})
	c := caseByName(t, opts, "list-isolated")
	m := NewMemStore()
	if err := c.Check(context.Background(), m, newEnv(opts)); err == nil {
		t.Fatal("Check = nil, want error for a name whose parent is the apex")
	}
	if len(m.Calls()) != 0 {
		t.Errorf("store calls = %v, want none", m.Calls())
	}
}

func TestEnvAndDefaults(t *testing.T) {
	t.Parallel()
	o := resolve(Options{Zone: "Example.org", Consistency: -1, PageProbe: -1})
	if o.Zone != "Example.org." || o.TTL != 600 || o.Consistency != 0 || o.PageProbe != 0 {
		t.Fatalf("resolve = %+v", o)
	}
	if d := resolve(Options{}); d.Zone != "example.com." {
		t.Fatalf("default zone = %q", d.Zone)
	}
	env := newEnv(resolve(Options{TTL: 42}))
	if env.Zone() != "example.com." || env.TTL() != 42 {
		t.Fatalf("env zone/ttl = %q/%d", env.Zone(), env.TTL())
	}
	seen := map[string]bool{}
	for _, e := range []Env{env, {zone: "example.com."}} {
		for range 50 {
			n, v := e.NewName(), e.NewValue()
			host, err := webhook.RecordName(n, "example.com.")
			if err != nil || !strings.HasPrefix(host, "_acme-challenge.cmwtest-") || len(host) != len("_acme-challenge.cmwtest-")+8 {
				t.Fatalf("NewName = %q (host %q, err %v)", n, host, err)
			}
			if b, err := base64.RawURLEncoding.DecodeString(v); len(v) != 43 || err != nil || len(b) != 32 {
				t.Fatalf("NewValue = %q, want 43-char base64url", v)
			}
			if seen[n] || seen[v] {
				t.Fatalf("repeat: %q %q", n, v)
			}
			seen[n], seen[v] = true, true
		}
	}
}
