// SPDX-License-Identifier: MIT

package webhooktest

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// MemStore is a concurrency-safe in-memory TXTStore. The zero value is ready to use.
type MemStore struct {
	rejectDuplicates bool
	nextID           atomic.Uint64

	mu      sync.Mutex
	records []memRecord // ascending ID: IDs are taken and appended under mu
	calls   []Call
	fail    map[Op]failure
}

type memRecord struct {
	zone, name string // lowercased keys
	rec        webhook.TXTRecord
}

type failure struct {
	err error
	n   int
}

// MemOption configures a MemStore.
type MemOption func(*MemStore)

// WithRejectDuplicates makes Create of an existing value return webhook.ErrRecordExists.
func WithRejectDuplicates() MemOption { return func(m *MemStore) { m.rejectDuplicates = true } }

// NewMemStore returns an empty MemStore.
func NewMemStore(opts ...MemOption) *MemStore {
	m := &MemStore{}
	for _, o := range opts {
		o(m)
	}
	return m
}

var _ webhook.TXTStore = (*MemStore)(nil)

// Op names a TXTStore method.
type Op string

// Ops recorded in Call and accepted by FailNext.
const (
	OpList   Op = "list"
	OpCreate Op = "create"
	OpDelete Op = "delete"
)

// Call is one recorded TXTStore call.
type Call struct {
	Op                Op
	Zone, Name, Value string // Value empty for list; Name from the record for delete
	ID                string // delete only
}

// begin records c and returns the error the call must fail with, if any.
// Callers hold m.mu. A cancelled context wins and leaves FailNext armed.
func (m *MemStore) begin(ctx context.Context, c Call) error {
	m.calls = append(m.calls, c)
	if err := ctx.Err(); err != nil {
		return err
	}
	f, ok := m.fail[c.Op]
	if !ok {
		return nil
	}
	if f.n--; f.n == 0 {
		delete(m.fail, c.Op)
	} else {
		m.fail[c.Op] = f
	}
	return f.err
}

// List returns every record at (zone, name), compared case-insensitively, in ID order.
func (m *MemStore) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.begin(ctx, Call{Op: OpList, Zone: zone, Name: name}); err != nil {
		return nil, err
	}
	z, n := strings.ToLower(zone), strings.ToLower(name)
	out := []webhook.TXTRecord{}
	for _, r := range m.records {
		if r.zone == z && r.name == n {
			out = append(out, r.rec)
		}
	}
	return out, nil
}

// Create adds a record; with WithRejectDuplicates an equal normalized value on the same
// name returns webhook.ErrRecordExists. ttl is ignored.
func (m *MemStore) Create(ctx context.Context, zone, name, value string, ttl int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.begin(ctx, Call{Op: OpCreate, Zone: zone, Name: name, Value: value}); err != nil {
		return err
	}
	z, n := strings.ToLower(zone), strings.ToLower(name)
	if m.rejectDuplicates {
		want := webhook.NormalizeTXTValue(value)
		for _, r := range m.records {
			if r.zone == z && r.name == n && webhook.NormalizeTXTValue(r.rec.Value) == want {
				return webhook.ErrRecordExists
			}
		}
	}
	id := strconv.FormatUint(m.nextID.Add(1), 10)
	m.records = append(m.records, memRecord{zone: z, name: n, rec: webhook.TXTRecord{ID: id, Name: name, Value: value}})
	return nil
}

// Delete removes the record with rec.ID in zone. An unknown ID returns nil.
func (m *MemStore) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.begin(ctx, Call{Op: OpDelete, Zone: zone, Name: rec.Name, Value: rec.Value, ID: rec.ID}); err != nil {
		return err
	}
	z := strings.ToLower(zone)
	m.records = slices.DeleteFunc(m.records, func(r memRecord) bool { return r.zone == z && r.rec.ID == rec.ID })
	return nil
}

// Records returns a snapshot of every record, sorted by ID.
func (m *MemStore) Records() []webhook.TXTRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]webhook.TXTRecord, len(m.records))
	for i, r := range m.records {
		out[i] = r.rec
	}
	return out
}

// Calls returns every call in order, including calls that failed through FailNext or a
// done context.
func (m *MemStore) Calls() []Call {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// FailNext makes the next n calls of op return err without touching state. It replaces
// any earlier setting for op; n <= 0 or a nil err disarms op.
func (m *MemStore) FailNext(op Op, err error, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n <= 0 || err == nil {
		delete(m.fail, op)
		return
	}
	if m.fail == nil {
		m.fail = map[Op]failure{}
	}
	m.fail[op] = failure{err: err, n: n}
}
