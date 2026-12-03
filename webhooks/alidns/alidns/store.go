// SPDX-License-Identifier: MIT

package alidns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	sdk "github.com/alibabacloud-go/alidns-20150109/v4/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// maxPageSize is DescribeDomainRecords' PageSize maximum ("最大值500"), from
// https://api.aliyun.com/meta/v1/products/Alidns/versions/2015-01-09/apis/DescribeDomainRecords/api.json
const maxPageSize = 500

var errEmptyResponse = errors.New("alidns API: empty response")

// store is a webhook.TXTStore over the Alidns API. It is built per request and never cached.
type store struct {
	mu       sync.Mutex // the SDK client mutates its own fields on every call
	api      *sdk.Client
	runtime  *dara.RuntimeOptions
	pageSize int64
	log      *slog.Logger
}

func newStore(endpoint, protocol, id, secret string, log *slog.Logger) (*store, error) {
	api, err := newClient(endpoint, protocol, id, secret)
	if err != nil {
		return nil, err
	}
	return &store{api: api, runtime: callRuntime(), pageSize: maxPageSize, log: log}, nil
}

// call runs one API action under webhook.Do with a per-call timeout. fn returns the
// provider request ID on success.
func (s *store) call(ctx context.Context, action, zone string, fn func(ctx context.Context) (string, error)) error {
	attempt := 0
	return webhook.Do(ctx, webhook.DefaultPolicy, func(ctx context.Context) error {
		attempt++
		ctx, cancel := webhook.WithCallTimeout(ctx)
		defer cancel()
		s.mu.Lock()
		rid, err := fn(ctx)
		s.mu.Unlock()
		err = classify(err)
		if e, ok := errors.AsType[*APIError](err); ok {
			rid = e.RequestID
		}
		s.log.DebugContext(ctx, "alidns API call", "action", action, "zone", zone,
			"requestId", rid, "attempt", attempt, "error", err)
		return err
	})
}

// List returns the TXT records at name. The server filters by RR, but in EXACT mode it
// ignores TypeKeyWord, so every page is filtered again on the client.
func (s *store) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	rr, err := webhook.RecordName(name, zone)
	if err != nil {
		return nil, fmt.Errorf("alidns: %w", err)
	}
	domain := domainName(zone)
	out := []webhook.TXTRecord{}
	for page, seen := int64(1), int64(0); ; page++ {
		var body *sdk.DescribeDomainRecordsResponseBody
		err := s.call(ctx, "DescribeDomainRecords", zone, func(ctx context.Context) (string, error) {
			resp, err := s.api.DescribeDomainRecordsWithContext(ctx, &sdk.DescribeDomainRecordsRequest{
				DomainName: tea.String(domain), KeyWord: tea.String(rr), SearchMode: tea.String("EXACT"),
				TypeKeyWord: tea.String("TXT"), PageSize: tea.Int64(s.pageSize), PageNumber: tea.Int64(page),
			}, s.runtime)
			if err != nil {
				return "", err
			}
			if resp == nil || resp.Body == nil {
				return "", errEmptyResponse
			}
			body = resp.Body
			return tea.StringValue(body.RequestId), nil
		})
		if err != nil {
			return nil, fmt.Errorf("alidns: list TXT %s in %s (page %d): %w", name, zone, page, err)
		}
		var recs []*sdk.DescribeDomainRecordsResponseBodyDomainRecordsRecord
		if body.DomainRecords != nil {
			recs = body.DomainRecords.Record
		}
		for _, r := range recs {
			if r != nil && strings.EqualFold(tea.StringValue(r.Type), "TXT") &&
				webhook.HostMatches(tea.StringValue(r.RR), name, zone) {
				out = append(out, webhook.TXTRecord{
					ID: tea.StringValue(r.RecordId), Name: tea.StringValue(r.RR), Value: tea.StringValue(r.Value),
				})
			}
		}
		seen += int64(len(recs))
		if len(recs) == 0 || seen >= tea.Int64Value(body.TotalCount) {
			return out, nil
		}
	}
}

// Create adds one TXT record; DomainRecordDuplicate becomes webhook.ErrRecordExists.
func (s *store) Create(ctx context.Context, zone, name, value string, ttl int) error {
	rr, err := webhook.RecordName(name, zone)
	if err != nil {
		return fmt.Errorf("alidns: %w", err)
	}
	req := &sdk.AddDomainRecordRequest{
		DomainName: tea.String(domainName(zone)), RR: tea.String(rr), Type: tea.String("TXT"), Value: tea.String(value),
	}
	if ttl > 0 {
		req.TTL = tea.Int64(int64(ttl))
	}
	var id string
	err = s.call(ctx, "AddDomainRecord", zone, func(ctx context.Context) (string, error) {
		resp, err := s.api.AddDomainRecordWithContext(ctx, req, s.runtime)
		if err != nil {
			return "", err
		}
		if resp == nil || resp.Body == nil {
			return "", errEmptyResponse
		}
		id = tea.StringValue(resp.Body.RecordId)
		return tea.StringValue(resp.Body.RequestId), nil
	})
	if hasCode(err, codeDuplicate) {
		return webhook.ErrRecordExists
	}
	if err != nil {
		return fmt.Errorf("alidns: add TXT %s in %s: %w", name, zone, err)
	}
	s.log.InfoContext(ctx, "created TXT record", "zone", zone, "fqdn", name, "recordId", id)
	return nil
}

// Delete removes exactly rec by ID; a record that is already gone returns nil.
func (s *store) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	err := s.call(ctx, "DeleteDomainRecord", zone, func(ctx context.Context) (string, error) {
		resp, err := s.api.DeleteDomainRecordWithContext(ctx, &sdk.DeleteDomainRecordRequest{RecordId: tea.String(rec.ID)}, s.runtime)
		if err != nil {
			return "", err
		}
		if resp == nil || resp.Body == nil {
			return "", errEmptyResponse
		}
		return tea.StringValue(resp.Body.RequestId), nil
	})
	if hasCode(err, codeNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("alidns: delete TXT record %s in %s: %w", rec.ID, zone, err)
	}
	s.log.InfoContext(ctx, "deleted TXT record", "zone", zone, "recordId", rec.ID)
	return nil
}

// domainName is the API's DomainName for an absolute zone.
func domainName(zone string) string { return strings.ToLower(strings.TrimSuffix(zone, ".")) }
