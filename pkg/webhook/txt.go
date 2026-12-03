// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"errors"
	"fmt"
)

// TXTRecord is one TXT record as the provider reports it.
// ID is opaque to this package; stores use it for Delete.
type TXTRecord struct{ ID, Name, Value string }

// TXTStore is the only thing a provider implements.
// zone and name are absolute FQDNs with a trailing dot, exactly as
// cert-manager passes ResolvedZone and ResolvedFQDN. A store converts them to its
// API's host form itself (usually with RecordName) and compares names
// case-insensitively.
type TXTStore interface {
	// List returns every TXT record at name in zone, across all pages.
	List(ctx context.Context, zone, name string) ([]TXTRecord, error)
	// Create adds one TXT record. It must not modify existing records.
	// A provider-side "duplicate record" error should be returned as ErrRecordExists.
	Create(ctx context.Context, zone, name, value string, ttl int) error
	// Delete removes exactly rec. A record that is already gone returns nil.
	Delete(ctx context.Context, zone string, rec TXTRecord) error
}

// ErrRecordExists is returned by TXTStore.Create when the provider reports a duplicate.
var ErrRecordExists = errors.New("webhook: TXT record already exists")

// EnsurePresent creates a TXT record with value at name in zone unless one with an equal
// value already exists. It never updates or deletes a record.
func EnsurePresent(ctx context.Context, s TXTStore, zone, name, value string, ttl int) error {
	if err := validate(zone, name, value); err != nil {
		return fmt.Errorf("ensure present: %w", err)
	}
	recs, err := s.List(ctx, zone, name)
	if err != nil {
		return fmt.Errorf("list TXT %s in %s: %w", name, zone, err)
	}
	want := NormalizeTXTValue(value)
	for _, r := range recs {
		if NormalizeTXTValue(r.Value) == want {
			return nil
		}
	}
	if err := s.Create(ctx, zone, name, value, ttl); err != nil && !errors.Is(err, ErrRecordExists) {
		return fmt.Errorf("create TXT %s in %s: %w", name, zone, err)
	}
	return nil
}

// EnsureAbsent deletes every TXT record at name in zone whose value equals value, and
// nothing else. It returns nil when none match.
func EnsureAbsent(ctx context.Context, s TXTStore, zone, name, value string) error {
	if err := validate(zone, name, value); err != nil {
		return fmt.Errorf("ensure absent: %w", err)
	}
	recs, err := s.List(ctx, zone, name)
	if err != nil {
		return fmt.Errorf("list TXT %s in %s: %w", name, zone, err)
	}
	want := NormalizeTXTValue(value)
	var errs []error
	for _, r := range recs {
		if NormalizeTXTValue(r.Value) != want {
			continue
		}
		if err := s.Delete(ctx, zone, r); err != nil {
			errs = append(errs, fmt.Errorf("delete TXT %s (id %s): %w", name, r.ID, err))
		}
	}
	return errors.Join(errs...)
}

// validate rejects empty arguments; the error never contains the value.
func validate(zone, name, value string) error {
	if zone == "" || name == "" || value == "" {
		return errors.New("zone, name and value must not be empty")
	}
	return nil
}
