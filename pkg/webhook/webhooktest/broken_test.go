// SPDX-License-Identifier: MIT

package webhooktest

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// brokenStores are deliberately broken TXTStores and the cases each must fail.
var brokenStores = []struct {
	name     string
	store    func() webhook.TXTStore
	mustFail []string
}{
	{"overwriteStore", func() webhook.TXTStore { return overwriteStore{NewMemStore()} },
		[]string{"create-keeps-others", "ensure-present-adds"}},
	{"deleteByNameStore", func() webhook.TXTStore { return deleteByNameStore{NewMemStore()} },
		[]string{"delete-only-target", "ensure-absent-only-matching"}},
	{"firstPageStore", func() webhook.TXTStore { return firstPageStore{pagedStore{NewMemStore()}} },
		[]string{"list-paginates"}},
	{"strictDeleteStore", func() webhook.TXTStore { return strictDeleteStore{NewMemStore()} },
		[]string{"delete-gone-is-nil", "ensure-absent-idempotent"}},
	{"leakyListStore", func() webhook.TXTStore { return leakyListStore{NewMemStore()} },
		[]string{"list-isolated"}},
	{"ignoreCtxStore", func() webhook.TXTStore { return ignoreCtxStore{NewMemStore()} },
		[]string{"list-cancelled-ctx"}},
}

// overwriteStore: Create replaces existing values on the name.
type overwriteStore struct{ *MemStore }

func (s overwriteStore) Create(ctx context.Context, zone, name, value string, ttl int) error {
	recs, err := s.List(ctx, zone, name)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if err := s.Delete(ctx, zone, r); err != nil {
			return err
		}
	}
	return s.MemStore.Create(ctx, zone, name, value, ttl)
}

// deleteByNameStore: Delete removes every record on the name.
type deleteByNameStore struct{ *MemStore }

func (s deleteByNameStore) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	recs, err := s.List(ctx, zone, rec.Name)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if err := s.MemStore.Delete(ctx, zone, r); err != nil {
			return err
		}
	}
	return nil
}

// firstPageStore: List returns only the first page.
type firstPageStore struct{ pagedStore }

func (s firstPageStore) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	return s.page(ctx, zone, name, 0)
}

var errNotFound = errors.New("record not found")

// strictDeleteStore: Delete of a gone record returns not-found.
type strictDeleteStore struct{ *MemStore }

func (s strictDeleteStore) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	recs, err := s.List(ctx, zone, rec.Name)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(recs, func(r webhook.TXTRecord) bool { return r.ID == rec.ID }) {
		return errNotFound
	}
	return s.MemStore.Delete(ctx, zone, rec)
}

// leakyListStore: List matches by suffix, returning child names.
type leakyListStore struct{ *MemStore }

func (s leakyListStore) List(ctx context.Context, _, name string) ([]webhook.TXTRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := []webhook.TXTRecord{}
	for _, r := range s.Records() {
		if strings.HasSuffix(strings.ToLower(r.Name), strings.ToLower(name)) {
			out = append(out, r)
		}
	}
	return out, nil
}

// ignoreCtxStore: ignores context cancellation.
type ignoreCtxStore struct{ *MemStore }

func (s ignoreCtxStore) List(_ context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	return s.MemStore.List(context.Background(), zone, name)
}

func (s ignoreCtxStore) Create(_ context.Context, zone, name, value string, ttl int) error {
	return s.MemStore.Create(context.Background(), zone, name, value, ttl)
}

func (s ignoreCtxStore) Delete(_ context.Context, zone string, rec webhook.TXTRecord) error {
	return s.MemStore.Delete(context.Background(), zone, rec)
}
