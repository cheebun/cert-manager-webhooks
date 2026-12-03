// SPDX-License-Identifier: MIT

package webhooktest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const (
	zone  = "example.com."
	name  = "_acme-challenge.example.com."
	other = "_acme-challenge.www.example.com."
)

var errBoom = errors.New("boom")

func values(recs []webhook.TXTRecord) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.Value
	}
	return out
}

func mustCreate(t *testing.T, m *MemStore, z, n, v string) {
	t.Helper()
	if err := m.Create(context.Background(), z, n, v, 60); err != nil {
		t.Fatalf("Create(%s, %s, %s): %v", z, n, v, err)
	}
}

func mustList(t *testing.T, m *MemStore, z, n string) []webhook.TXTRecord {
	t.Helper()
	recs, err := m.List(context.Background(), z, n)
	if err != nil {
		t.Fatalf("List(%s, %s): %v", z, n, err)
	}
	return recs
}

func TestCreateListRoundTrip(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	if recs := mustList(t, m, zone, name); len(recs) != 0 {
		t.Fatalf("fresh List = %v, want empty", recs)
	}
	mustCreate(t, m, zone, name, "A")
	mustCreate(t, m, zone, name, "B")
	got := mustList(t, m, zone, name)
	want := []webhook.TXTRecord{{ID: "1", Name: name, Value: "A"}, {ID: "2", Name: name, Value: "B"}}
	if !slices.Equal(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
}

func TestCaseInsensitiveKeys(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	mustCreate(t, m, "Example.COM.", "_ACME-Challenge.Example.com.", "A")
	for _, tc := range []struct{ z, n string }{
		{zone, name},
		{"EXAMPLE.COM.", "_ACME-CHALLENGE.EXAMPLE.COM."},
		{"example.Com.", "_acme-challenge.EXAMPLE.com."},
	} {
		got := mustList(t, m, tc.z, tc.n)
		if len(got) != 1 || got[0].Value != "A" {
			t.Errorf("List(%s, %s) = %v, want one record A", tc.z, tc.n, got)
		}
		// Name is stored as given to Create.
		if len(got) == 1 && got[0].Name != "_ACME-Challenge.Example.com." {
			t.Errorf("Name = %q, want as given", got[0].Name)
		}
	}
}

func TestNamesAndZonesIsolated(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	mustCreate(t, m, zone, name, "A")
	mustCreate(t, m, zone, other, "B")
	mustCreate(t, m, zone, "example.com.", "C")
	mustCreate(t, m, "example.net.", name, "D")
	for _, tc := range []struct {
		z, n string
		want []string
	}{
		{zone, name, []string{"A"}},
		{zone, other, []string{"B"}},
		{zone, "example.com.", []string{"C"}},
		{"example.net.", name, []string{"D"}},
		{zone, "nope.example.com.", []string{}},
	} {
		if got := values(mustList(t, m, tc.z, tc.n)); !slices.Equal(got, tc.want) {
			t.Errorf("List(%s, %s) = %v, want %v", tc.z, tc.n, got, tc.want)
		}
	}
}

func TestDeleteOnlyTarget(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	mustCreate(t, m, zone, name, "A")
	mustCreate(t, m, zone, name, "B")
	mustCreate(t, m, zone, other, "C")
	recs := mustList(t, m, zone, name)
	if err := m.Delete(context.Background(), zone, recs[0]); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := values(m.Records()); !slices.Equal(got, []string{"B", "C"}) {
		t.Fatalf("Records = %v, want [B C]", got)
	}
}

func TestDeleteUnknownIsNil(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	mustCreate(t, m, zone, name, "A")
	for _, rec := range []webhook.TXTRecord{
		{ID: "99", Name: name, Value: "A"},
		{ID: "", Name: name, Value: "A"},
	} {
		if err := m.Delete(context.Background(), zone, rec); err != nil {
			t.Errorf("Delete(%v) = %v, want nil", rec, err)
		}
	}
	// A real ID under another zone is unknown in that zone.
	if err := m.Delete(context.Background(), "example.net.", webhook.TXTRecord{ID: "1"}); err != nil {
		t.Errorf("Delete in other zone = %v, want nil", err)
	}
	if got := values(m.Records()); !slices.Equal(got, []string{"A"}) {
		t.Fatalf("Records = %v, want [A]", got)
	}
	rec := mustList(t, m, zone, name)[0]
	for i := range 2 {
		if err := m.Delete(context.Background(), zone, rec); err != nil {
			t.Fatalf("Delete #%d = %v, want nil", i+1, err)
		}
	}
	if got := m.Records(); len(got) != 0 {
		t.Fatalf("Records = %v, want empty", got)
	}
}

func TestDuplicates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		desc    string
		opts    []MemOption
		second  string
		wantErr error
		want    []string
	}{
		{"default stores", nil, "A", nil, []string{"A", "A"}},
		{"default stores quoted", nil, `"A"`, nil, []string{"A", `"A"`}},
		{"reject", []MemOption{WithRejectDuplicates()}, "A", webhook.ErrRecordExists, []string{"A"}},
		{"reject quoted", []MemOption{WithRejectDuplicates()}, ` "A" `, webhook.ErrRecordExists, []string{"A"}},
		{"reject allows distinct", []MemOption{WithRejectDuplicates()}, "B", nil, []string{"A", "B"}},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			m := NewMemStore(tc.opts...)
			mustCreate(t, m, zone, name, "A")
			err := m.Create(context.Background(), zone, name, tc.second, 60)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("second Create = %v, want %v", err, tc.wantErr)
			}
			if got := values(mustList(t, m, zone, name)); !slices.Equal(got, tc.want) {
				t.Fatalf("List = %v, want %v", got, tc.want)
			}
		})
	}
	// Duplicate detection is per name: the same value on another name is fine.
	m := NewMemStore(WithRejectDuplicates())
	mustCreate(t, m, zone, name, "A")
	mustCreate(t, m, zone, other, "A")
}

func TestFailNext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	call := map[Op]func(m *MemStore) error{
		OpList: func(m *MemStore) error {
			_, err := m.List(ctx, zone, name)
			return err
		},
		OpCreate: func(m *MemStore) error { return m.Create(ctx, zone, name, "B", 60) },
		OpDelete: func(m *MemStore) error {
			return m.Delete(ctx, zone, webhook.TXTRecord{ID: "1", Name: name, Value: "A"})
		},
	}
	for _, op := range []Op{OpList, OpCreate, OpDelete} {
		t.Run(string(op), func(t *testing.T) {
			t.Parallel()
			m := NewMemStore()
			mustCreate(t, m, zone, name, "A")
			m.FailNext(op, errBoom, 2)
			for i := range 2 {
				if err := call[op](m); !errors.Is(err, errBoom) {
					t.Fatalf("call #%d = %v, want errBoom", i+1, err)
				}
				// State untouched by failed calls.
				if got := values(m.Records()); !slices.Equal(got, []string{"A"}) {
					t.Fatalf("after failed call Records = %v, want [A]", got)
				}
			}
			// Other ops are unaffected while the failure is armed.
			for o, f := range call {
				if o != op && o != OpDelete {
					m.FailNext(op, errBoom, 1)
					if err := f(m); err != nil {
						t.Fatalf("%s while %s armed = %v", o, op, err)
					}
					m.FailNext(op, nil, 0)
				}
			}
			if err := call[op](m); err != nil {
				t.Fatalf("call after failures consumed = %v, want nil", err)
			}
		})
	}
}

func TestFailNextDisarm(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		desc string
		err  error
		n    int
	}{
		{"zero n", errBoom, 0},
		{"negative n", errBoom, -1},
		{"nil err", nil, 3},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			m := NewMemStore()
			m.FailNext(OpCreate, errBoom, 5)
			m.FailNext(OpCreate, tc.err, tc.n) // replaces the earlier setting
			mustCreate(t, m, zone, name, "A")
		})
	}
	var zero MemStore // zero value must not panic
	zero.FailNext(OpList, errBoom, 1)
	if _, err := zero.List(context.Background(), zone, name); !errors.Is(err, errBoom) {
		t.Fatalf("zero-value List = %v, want errBoom", err)
	}
	if err := zero.Create(context.Background(), zone, name, "A", 60); err != nil {
		t.Fatalf("zero-value Create = %v", err)
	}
}

func TestCancelledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := NewMemStore()
	mustCreate(t, m, zone, name, "A")
	m.FailNext(OpList, errBoom, 1)
	m.FailNext(OpCreate, errBoom, 1)
	m.FailNext(OpDelete, errBoom, 1)

	if recs, err := m.List(ctx, zone, name); !errors.Is(err, context.Canceled) || recs != nil {
		t.Errorf("List = %v, %v; want nil, context.Canceled", recs, err)
	}
	if err := m.Create(ctx, zone, name, "B", 60); !errors.Is(err, context.Canceled) {
		t.Errorf("Create = %v, want context.Canceled", err)
	}
	if err := m.Delete(ctx, zone, webhook.TXTRecord{ID: "1"}); !errors.Is(err, context.Canceled) {
		t.Errorf("Delete = %v, want context.Canceled", err)
	}
	if got := values(m.Records()); !slices.Equal(got, []string{"A"}) {
		t.Fatalf("Records = %v, want [A]", got)
	}
	// Cancelled calls do not consume FailNext.
	if _, err := m.List(context.Background(), zone, name); !errors.Is(err, errBoom) {
		t.Errorf("List after cancelled = %v, want errBoom", err)
	}
}

func TestRecordsSortedCopy(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	for i := range 12 { // past 9 so string order would differ from numeric order
		mustCreate(t, m, zone, fmt.Sprintf("n%d.example.com.", i%3), strconv.Itoa(i))
	}
	got := m.Records()
	if len(got) != 12 {
		t.Fatalf("len(Records) = %d, want 12", len(got))
	}
	for i, r := range got {
		if r.ID != strconv.Itoa(i+1) {
			t.Fatalf("Records[%d].ID = %s, want %d", i, r.ID, i+1)
		}
	}
	got[0].Value = "mutated"
	if m.Records()[0].Value != "0" {
		t.Fatal("mutating Records result changed the store")
	}
	l := mustList(t, m, zone, "n0.example.com.")
	l[0].Value = "mutated"
	if mustList(t, m, zone, "n0.example.com.")[0].Value != "0" {
		t.Fatal("mutating List result changed the store")
	}
}

func TestCallsRecorded(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	mustCreate(t, m, zone, name, "A")
	rec := mustList(t, m, zone, name)[0]
	m.FailNext(OpCreate, errBoom, 1)
	_ = m.Create(ctx, zone, name, "B", 60)
	_ = m.Delete(cancelled, zone, rec)
	_ = m.Delete(ctx, zone, rec)
	_, _ = m.List(cancelled, zone, other)

	want := []Call{
		{Op: OpCreate, Zone: zone, Name: name, Value: "A"},
		{Op: OpList, Zone: zone, Name: name},
		{Op: OpCreate, Zone: zone, Name: name, Value: "B"},          // failed via FailNext
		{Op: OpDelete, Zone: zone, Name: name, Value: "A", ID: "1"}, // cancelled
		{Op: OpDelete, Zone: zone, Name: name, Value: "A", ID: "1"},
		{Op: OpList, Zone: zone, Name: other}, // cancelled
	}
	got := m.Calls()
	if !slices.Equal(got, want) {
		t.Fatalf("Calls =\n%v\nwant\n%v", got, want)
	}
	got[0].Value = "mutated"
	if m.Calls()[0].Value != "A" {
		t.Fatal("mutating Calls result changed the store")
	}
}

func TestConcurrentUse(t *testing.T) {
	t.Parallel()
	m := NewMemStore()
	const workers, per = 16, 25
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			n := fmt.Sprintf("n%d.example.com.", w%4)
			for i := range per {
				v := fmt.Sprintf("w%d-%d", w, i)
				if err := m.Create(context.Background(), zone, n, v, 60); err != nil {
					t.Errorf("Create: %v", err)
					return
				}
				recs, err := m.List(context.Background(), zone, n)
				if err != nil {
					t.Errorf("List: %v", err)
					return
				}
				// Delete this worker's odd-numbered values.
				for _, r := range recs {
					if r.Value == v && i%2 == 1 {
						if err := m.Delete(context.Background(), zone, r); err != nil {
							t.Errorf("Delete: %v", err)
						}
					}
				}
				_ = m.Records()
				_ = m.Calls()
			}
		})
	}
	wg.Wait()
	wantLeft := workers * ((per + 1) / 2)
	recs := m.Records()
	if len(recs) != wantLeft {
		t.Fatalf("Records = %d, want %d", len(recs), wantLeft)
	}
	seen := map[string]bool{}
	for i, r := range recs {
		if seen[r.ID] {
			t.Fatalf("duplicate ID %s", r.ID)
		}
		seen[r.ID] = true
		if i > 0 {
			prev, _ := strconv.Atoi(recs[i-1].ID)
			cur, _ := strconv.Atoi(r.ID)
			if cur <= prev {
				t.Fatalf("Records not sorted: %s after %s", r.ID, recs[i-1].ID)
			}
		}
	}
	if got, want := len(m.Calls()), workers*per*2+workers*(per/2); got != want {
		t.Fatalf("len(Calls) = %d, want %d", got, want)
	}
}

func TestEnsureSmoke(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := NewMemStore(WithRejectDuplicates())
	for _, v := range []string{"A", "A", "B"} {
		if err := webhook.EnsurePresent(ctx, m, zone, name, v, 60); err != nil {
			t.Fatalf("EnsurePresent(%s): %v", v, err)
		}
	}
	if got := values(m.Records()); !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("after EnsurePresent Records = %v, want [A B]", got)
	}
	for _, v := range []string{"B", "B", "A"} {
		if err := webhook.EnsureAbsent(ctx, m, zone, name, v); err != nil {
			t.Fatalf("EnsureAbsent(%s): %v", v, err)
		}
	}
	if got := m.Records(); len(got) != 0 {
		t.Fatalf("after EnsureAbsent Records = %v, want empty", got)
	}
}
