// SPDX-License-Identifier: MIT

package volcengine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/volcengine/volc-sdk-golang/service/dns"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// listPageSize is below ListRecords' documented maximum of 500
// (https://www.volcengine.com/docs/6758/155109, read 2026-12-03).
const listPageSize = 100

// store is a webhook.TXTStore on Volcengine DNS. It lives for one Present or CleanUp.
type store struct {
	api    *dns.Client
	log    *slog.Logger
	policy webhook.Policy // webhook.DefaultPolicy; tests shorten the backoff

	mu   sync.Mutex
	zids map[string]int64 // zone without trailing dot → ZID
}

var _ webhook.TXTStore = (*store)(nil)

func newStore(api *dns.Client, log *slog.Logger) *store {
	return &store{api: api, log: log, policy: webhook.DefaultPolicy, zids: map[string]int64{}}
}

// call runs fn under the retry policy with a per-attempt timeout. fn must not return an
// error that carries a TXT value: it is logged here.
func (s *store) call(ctx context.Context, action string, fn func(ctx context.Context) error) error {
	attempt := 0
	return webhook.Do(ctx, s.policy, func(ctx context.Context) error {
		attempt++
		ctx, cancel := webhook.WithCallTimeout(ctx)
		defer cancel()
		err := classify(fn(ctx))
		if err != nil {
			s.log.Debug("volcengine call failed", "action", action, "attempt", attempt, "error", err)
		}
		return err
	})
}

// zoneID looks the zone up by exact name once per store.
func (s *store) zoneID(ctx context.Context, zone string) (int64, error) {
	key := strings.TrimSuffix(zone, ".")
	s.mu.Lock()
	zid, ok := s.zids[key]
	s.mu.Unlock()
	if ok {
		return zid, nil
	}
	var resp *dns.ListZonesResponse
	err := s.call(ctx, "ListZones", func(ctx context.Context) (err error) {
		resp, err = s.api.ListZones(ctx, &dns.ListZonesRequest{Key: &key, SearchMode: new("exact")})
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("volcengine: look up zone %s: %w", zone, err)
	}
	var found []int64
	for _, z := range resp.Zones {
		if z.ZID != nil && z.ZoneName != nil && strings.EqualFold(strings.TrimSuffix(*z.ZoneName, "."), key) {
			found = append(found, *z.ZID)
		}
	}
	switch len(found) {
	case 0:
		return 0, fmt.Errorf("volcengine: zone %s not found in this account", zone)
	case 1:
	default:
		return 0, fmt.Errorf("volcengine: zone %s matches %d zones in this account", zone, len(found))
	}
	s.mu.Lock()
	s.zids[key] = found[0]
	s.mu.Unlock()
	return found[0], nil
}

func (s *store) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	zid, err := s.zoneID(ctx, zone)
	if err != nil {
		return nil, err
	}
	host, err := webhook.RecordName(name, zone)
	if err != nil {
		return nil, fmt.Errorf("volcengine: list TXT records: %w", err)
	}
	var out []webhook.TXTRecord
	for page, seen := 1, int64(0); ; page++ {
		req := &dns.ListRecordsRequest{
			ZID: new(strconv.FormatInt(zid, 10)), Host: &host, Type: new("TXT"), SearchMode: new("exact"),
			PageNumber: new(strconv.Itoa(page)), PageSize: new(strconv.Itoa(listPageSize)),
		}
		var resp *dns.ListRecordsResponse
		err := s.call(ctx, "ListRecords", func(ctx context.Context) (err error) {
			resp, err = s.api.ListRecords(ctx, req)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("volcengine: list TXT records %s in %s, page %d: %w", name, zone, page, err)
		}
		for _, r := range resp.Records {
			if deref(r.Type) == "TXT" && webhook.HostMatches(deref(r.Host), name, zone) {
				out = append(out, webhook.TXTRecord{ID: deref(r.RecordID), Name: deref(r.Host), Value: deref(r.Value)})
			}
		}
		seen += int64(len(resp.Records))
		if len(resp.Records) == 0 || resp.TotalCount == nil || seen >= *resp.TotalCount {
			return out, nil
		}
	}
}

func (s *store) Create(ctx context.Context, zone, name, value string, ttl int) error {
	zid, err := s.zoneID(ctx, zone)
	if err != nil {
		return err
	}
	host, err := webhook.RecordName(name, zone)
	if err != nil {
		return fmt.Errorf("volcengine: create TXT record: %w", err)
	}
	req := &dns.CreateRecordRequest{ZID: &zid, Host: &host, Type: new("TXT"), Value: &value, TTL: new(int64(ttl))}
	err = s.call(ctx, "CreateRecord", func(ctx context.Context) error {
		_, err := s.api.CreateRecord(ctx, req)
		return redact(err, value)
	})
	if hasCode(err, codeDBDuplicated) {
		return fmt.Errorf("volcengine: create TXT record %s in %s: %w", name, zone, webhook.ErrRecordExists)
	}
	if err != nil {
		return fmt.Errorf("volcengine: create TXT record %s in %s: %w", name, zone, err)
	}
	return nil
}

func (s *store) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	err := s.call(ctx, "DeleteRecord", func(ctx context.Context) error {
		return s.api.DeleteRecord(ctx, &dns.DeleteRecordRequest{RecordID: &rec.ID})
	})
	if hasCode(err, codeDBNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("volcengine: delete TXT record %s in %s: %w", rec.ID, zone, err)
	}
	return nil
}

// redact removes value from an API error message, which may echo the request.
func redact(err error, value string) error {
	if ae, ok := errors.AsType[*APIError](err); ok && value != "" {
		ae.Message = strings.ReplaceAll(ae.Message, value, "[redacted]")
	}
	return err
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
