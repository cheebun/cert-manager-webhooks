// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	tZone = "example.com."
	tName = "_acme-challenge.example.com."
	valA  = "tokenAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	valB  = "tokenBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
)

var errBoom = errors.New("boom")

// fakeStore is an in-memory TXTStore that records every call.
type fakeStore struct {
	mu        sync.Mutex
	recs      []TXTRecord
	calls     []string
	listErr   error
	createErr error
	deleteErr map[string]error // by record ID
	nextID    int
}

func newFake(values ...string) *fakeStore {
	f := &fakeStore{}
	for _, v := range values {
		f.add(v)
	}
	return f
}

func (f *fakeStore) add(v string) {
	f.nextID++
	f.recs = append(f.recs, TXTRecord{ID: fmt.Sprintf("id%d", f.nextID), Name: tName, Value: v})
}

func (f *fakeStore) List(_ context.Context, zone, name string) ([]TXTRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "list "+zone+" "+name)
	if f.listErr != nil {
		return nil, f.listErr
	}
	return slices.Clone(f.recs), nil
}

func (f *fakeStore) Create(_ context.Context, zone, name, value string, ttl int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("create %s %s %s %d", zone, name, value, ttl))
	if f.createErr != nil {
		return f.createErr
	}
	f.add(value)
	return nil
}

func (f *fakeStore) Delete(_ context.Context, zone string, rec TXTRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "delete "+zone+" "+rec.ID)
	if err := f.deleteErr[rec.ID]; err != nil {
		return err
	}
	f.recs = slices.DeleteFunc(f.recs, func(r TXTRecord) bool { return r.ID == rec.ID })
	return nil
}

func (f *fakeStore) values() []string {
	var vs []string
	for _, r := range f.recs {
		vs = append(vs, r.Value)
	}
	return vs
}

func (f *fakeStore) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func assertNoValue(t *testing.T, err error, values ...string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, v := range values {
		if strings.Contains(err.Error(), v) {
			t.Errorf("error %q contains the TXT value", err)
		}
	}
}

func TestEnsurePresent(t *testing.T) {
	t.Parallel()
	list := "list " + tZone + " " + tName
	createB := fmt.Sprintf("create %s %s %s 60", tZone, tName, valB)
	tests := []struct {
		name      string
		stored    []string
		value     string
		listErr   error
		createErr error
		wantErr   error // nil means success
		wantCalls []string
		wantVals  []string
	}{
		{
			name: "adds B and keeps A", stored: []string{valA}, value: valB,
			wantCalls: []string{list, createB}, wantVals: []string{valA, valB},
		},
		{
			name: "existing value skips create", stored: []string{valA, valB}, value: valB,
			wantCalls: []string{list}, wantVals: []string{valA, valB},
		},
		{
			name: "quoted stored value matches", stored: []string{`"` + valB + `"`}, value: valB,
			wantCalls: []string{list}, wantVals: []string{`"` + valB + `"`},
		},
		{
			name: "ErrRecordExists is success", stored: []string{valA}, value: valB,
			createErr: ErrRecordExists, wantCalls: []string{list, createB}, wantVals: []string{valA},
		},
		{
			name: "wrapped ErrRecordExists is success", stored: []string{valA}, value: valB,
			createErr: fmt.Errorf("api: code 409: %w", ErrRecordExists),
			wantCalls: []string{list, createB}, wantVals: []string{valA},
		},
		{
			name: "create error is returned", stored: []string{valA}, value: valB,
			createErr: errBoom, wantErr: errBoom,
			wantCalls: []string{list, createB}, wantVals: []string{valA},
		},
		{
			name: "list error is returned", stored: []string{valA}, value: valB,
			listErr: errBoom, wantErr: errBoom,
			wantCalls: []string{list}, wantVals: []string{valA},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(tt.stored...)
			f.listErr, f.createErr = tt.listErr, tt.createErr
			err := EnsurePresent(context.Background(), f, tZone, tName, tt.value, 60)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("EnsurePresent: unexpected error %v", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("EnsurePresent error = %v, want wrapping %v", err, tt.wantErr)
			}
			assertNoValue(t, err, valA, valB)
			if !slices.Equal(f.calls, tt.wantCalls) {
				t.Errorf("calls = %q, want %q", f.calls, tt.wantCalls)
			}
			if got := f.values(); !slices.Equal(got, tt.wantVals) {
				t.Errorf("stored values = %q, want %q", got, tt.wantVals)
			}
			if n := f.count("delete"); n != 0 {
				t.Errorf("EnsurePresent called Delete %d times", n)
			}
		})
	}
}

func TestEnsurePresentTwiceCreatesOnce(t *testing.T) {
	t.Parallel()
	f := newFake()
	for i := range 2 {
		if err := EnsurePresent(context.Background(), f, tZone, tName, valA, 60); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	if n := f.count("create"); n != 1 {
		t.Errorf("Create called %d times, want 1", n)
	}
	if n := f.count("delete"); n != 0 {
		t.Errorf("Delete called %d times, want 0", n)
	}
}

func TestEnsureAbsent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		stored      []string
		value       string
		listErr     error
		deleteErr   map[string]error
		wantErr     error
		wantDeletes []string // record IDs passed to Delete, in order
		wantVals    []string
	}{
		{
			name: "deletes only A", stored: []string{valA, valB}, value: valA,
			wantDeletes: []string{"id1"}, wantVals: []string{valB},
		},
		{
			name: "deletes duplicate A records", stored: []string{valA, valB, valA}, value: valA,
			wantDeletes: []string{"id1", "id3"}, wantVals: []string{valB},
		},
		{
			name: "no match is nil", stored: []string{valB}, value: valA,
			wantVals: []string{valB},
		},
		{
			name: "no records is nil", value: valA,
		},
		{
			name: "quoted stored value matches", stored: []string{`"` + valA + `"`, valB}, value: valA,
			wantDeletes: []string{"id1"}, wantVals: []string{valB},
		},
		{
			name: "quoted wanted value matches", stored: []string{valA}, value: ` "` + valA + `" `,
			wantDeletes: []string{"id1"},
		},
		{
			name: "failed delete does not stop others", stored: []string{valA, valA, valA}, value: valA,
			deleteErr: map[string]error{"id2": errBoom}, wantErr: errBoom,
			wantDeletes: []string{"id1", "id2", "id3"}, wantVals: []string{valA},
		},
		{
			name: "list error is returned", stored: []string{valA}, value: valA,
			listErr: errBoom, wantErr: errBoom, wantVals: []string{valA},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(tt.stored...)
			f.listErr, f.deleteErr = tt.listErr, tt.deleteErr
			err := EnsureAbsent(context.Background(), f, tZone, tName, tt.value)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("EnsureAbsent: unexpected error %v", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("EnsureAbsent error = %v, want wrapping %v", err, tt.wantErr)
			}
			assertNoValue(t, err, valA, valB)
			for id := range tt.deleteErr {
				if !strings.Contains(err.Error(), id) {
					t.Errorf("error %q does not name failed record %s", err, id)
				}
			}
			var deletes []string
			for _, c := range f.calls {
				if id, ok := strings.CutPrefix(c, "delete "+tZone+" "); ok {
					deletes = append(deletes, id)
				}
			}
			if !slices.Equal(deletes, tt.wantDeletes) {
				t.Errorf("deleted IDs = %q, want %q", deletes, tt.wantDeletes)
			}
			if got := f.values(); !slices.Equal(got, tt.wantVals) {
				t.Errorf("stored values = %q, want %q", got, tt.wantVals)
			}
			if n := f.count("list"); n != 1 {
				t.Errorf("List called %d times, want 1", n)
			}
			if n := f.count("create"); n != 0 {
				t.Errorf("EnsureAbsent called Create %d times", n)
			}
		})
	}
}

func TestEnsureTXTRejectsEmptyArgs(t *testing.T) {
	t.Parallel()
	args := []struct{ name, zone, rname, value string }{
		{"empty zone", "", tName, valA},
		{"empty name", tZone, "", valA},
		{"empty value", tZone, tName, ""},
	}
	ops := []struct {
		name string
		call func(f *fakeStore, zone, name, value string) error
	}{
		{"EnsurePresent", func(f *fakeStore, zone, name, value string) error {
			return EnsurePresent(context.Background(), f, zone, name, value, 60)
		}},
		{"EnsureAbsent", func(f *fakeStore, zone, name, value string) error {
			return EnsureAbsent(context.Background(), f, zone, name, value)
		}},
	}
	for _, op := range ops {
		for _, a := range args {
			t.Run(op.name+"/"+a.name, func(t *testing.T) {
				t.Parallel()
				f := newFake(valA)
				err := op.call(f, a.zone, a.rname, a.value)
				if err == nil {
					t.Fatal("want error, got nil")
				}
				assertNoValue(t, err, valA)
				if len(f.calls) != 0 {
					t.Errorf("store called before validation: %q", f.calls)
				}
			})
		}
	}
}
