// SPDX-License-Identifier: MIT

package spaceship

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// pageSize is the largest take the API accepts. Its schema caps a returned page at 100
// items, so List advances skip by what came back, not by pageSize.
const pageSize = 500

// store is a webhook.TXTStore over the Spaceship DNS records API.
type store struct {
	c      *client
	policy webhook.Policy
}

var _ webhook.TXTStore = (*store)(nil)

func newStore(c *client, p webhook.Policy) *store { return &store{c: c, policy: p} }

// call runs fn under the retry policy, each attempt bounded by webhook.CallTimeout.
func (s *store) call(ctx context.Context, fn func(context.Context) error) error {
	return webhook.Do(ctx, s.policy, func(ctx context.Context) error {
		ctx, cancel := webhook.WithCallTimeout(ctx)
		defer cancel()
		return fn(ctx)
	})
}

// domain turns cert-manager's absolute zone into the API's domain path segment.
func domain(zone string) (string, error) {
	d := strings.ToLower(strings.TrimSuffix(zone, "."))
	if d == "" {
		return "", errors.New("spaceship: zone must not be empty")
	}
	return d, nil
}

// List reads the whole zone, page by page, and keeps the TXT records at name. The API
// has no type or name filter, so all filtering happens here. A zone the account does
// not hold (404) has no records.
func (s *store) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	if _, err := webhook.RecordName(name, zone); err != nil {
		return nil, fmt.Errorf("spaceship: %w", err)
	}
	d, err := domain(zone)
	if err != nil {
		return nil, err
	}
	var out []webhook.TXTRecord
	for skip := 0; ; {
		var page []item
		var total int
		err := s.call(ctx, func(ctx context.Context) error {
			var err error
			page, total, err = s.c.list(ctx, d, pageSize, skip)
			return err
		})
		if isNotFound(err) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("spaceship: list records of %s (skip %d): %w", d, skip, err)
		}
		for _, it := range page {
			if strings.EqualFold(it.Type, "TXT") && webhook.HostMatches(it.Name, name, zone) {
				out = append(out, webhook.TXTRecord{ID: it.Name, Name: it.Name, Value: it.Value})
			}
		}
		skip += len(page)
		if len(page) == 0 || skip >= total {
			return out, nil
		}
	}
}

// Create adds one TXT record. The API matches an identical record and only updates its
// TTL, so a repeat is not an error.
func (s *store) Create(ctx context.Context, zone, name, value string, ttl int) error {
	host, err := webhook.RecordName(name, zone)
	if err != nil {
		return fmt.Errorf("spaceship: %w", err)
	}
	d, err := domain(zone)
	if err != nil {
		return err
	}
	it := item{Type: "TXT", Name: host, Value: value, TTL: ttl}
	if err := s.call(ctx, func(ctx context.Context) error { return s.c.put(ctx, d, it) }); err != nil {
		return fmt.Errorf("spaceship: create TXT %s in %s: %w", host, d, err)
	}
	return nil
}

// Delete sends exactly one TXT item, rec's name and value, to DELETE.
func (s *store) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	if rec.Name == "" || rec.Value == "" {
		return errors.New("spaceship: delete: record name and value must not be empty")
	}
	d, err := domain(zone)
	if err != nil {
		return err
	}
	it := item{Type: "TXT", Name: rec.Name, Value: rec.Value}
	err = s.call(ctx, func(ctx context.Context) error { return s.c.delete(ctx, d, it) })
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("spaceship: delete TXT %s in %s: %w", rec.Name, d, err)
	}
	return nil
}

func isNotFound(err error) bool {
	e, ok := errors.AsType[*APIError](err)
	return ok && e.Status == http.StatusNotFound
}
