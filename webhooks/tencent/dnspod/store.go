// SPDX-License-Identifier: MIT

package dnspod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	dnspod "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/dnspod/v20210323"
)

// store is a webhook.TXTStore over the DNSPod API.
type store struct {
	api    *dnspod.Client
	line   string
	policy webhook.Policy
	log    *slog.Logger
}

var txtType = "TXT"

// domain is DNSPod's Domain for an absolute zone.
func domain(zone string) string { return strings.ToLower(strings.TrimSuffix(zone, ".")) }

// List pages through DescribeRecordList filtered on the record name and type, then
// re-filters on the client: the server-side filter is never trusted alone.
func (s *store) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	sub, err := webhook.RecordName(name, zone)
	if err != nil {
		return nil, fmt.Errorf("dnspod: %w", err)
	}
	dom := domain(zone)
	var out []webhook.TXTRecord
	for offset := uint64(0); ; {
		req := dnspod.NewDescribeRecordListRequest()
		req.Domain, req.Subdomain, req.RecordType = &dom, &sub, &txtType
		req.Offset, req.Limit = common.Uint64Ptr(offset), common.Uint64Ptr(maxLimit)
		var resp *dnspod.DescribeRecordListResponseParams
		err := s.call(ctx, "DescribeRecordList", func(ctx context.Context) error {
			r, err := s.api.DescribeRecordListWithContext(ctx, req)
			if err == nil && r.Response == nil {
				err = errors.New("dnspod api: DescribeRecordList: empty response")
			}
			if err == nil {
				resp = r.Response
			}
			return err
		}, "fqdn", name, "offset", offset)
		if isCode(err, codeNoDataOfRecord) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("dnspod: list TXT %s in %s: %w", sub, dom, err)
		}
		for _, r := range resp.RecordList {
			if r == nil || r.RecordId == nil || r.Name == nil || r.Type == nil || r.Value == nil ||
				*r.Type != txtType || !webhook.HostMatches(*r.Name, name, zone) {
				continue
			}
			out = append(out, webhook.TXTRecord{ID: strconv.FormatUint(*r.RecordId, 10), Name: *r.Name, Value: *r.Value})
		}
		offset += uint64(len(resp.RecordList))
		// TotalCount counts the filtered records; an empty page also ends the loop in case it does not.
		if len(resp.RecordList) == 0 || resp.RecordCountInfo == nil || resp.RecordCountInfo.TotalCount == nil ||
			offset >= *resp.RecordCountInfo.TotalCount {
			return out, nil
		}
	}
}

// Create adds one TXT record with CreateRecord; it never modifies existing records.
func (s *store) Create(ctx context.Context, zone, name, value string, ttl int) error {
	sub, err := webhook.RecordName(name, zone)
	if err != nil {
		return fmt.Errorf("dnspod: %w", err)
	}
	dom := domain(zone)
	req := dnspod.NewCreateRecordRequest()
	req.Domain, req.SubDomain, req.RecordType, req.RecordLine, req.Value = &dom, &sub, &txtType, &s.line, &value
	req.TTL = common.Uint64Ptr(uint64(max(ttl, 1)))
	err = s.call(ctx, "CreateRecord", func(ctx context.Context) error {
		_, err := s.api.CreateRecordWithContext(ctx, req)
		return err
	}, "fqdn", name)
	if isCode(err, codeRecordExists) {
		return fmt.Errorf("dnspod: create TXT %s in %s: %w: %w", sub, dom, webhook.ErrRecordExists, err)
	}
	if err != nil {
		return fmt.Errorf("dnspod: create TXT %s in %s: %w", sub, dom, err)
	}
	return nil
}

// Delete removes exactly rec by record ID. A record that is already gone returns nil.
func (s *store) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	id, err := strconv.ParseUint(rec.ID, 10, 64)
	if err != nil {
		return fmt.Errorf("dnspod: delete TXT record: bad record id %q", rec.ID)
	}
	dom := domain(zone)
	req := dnspod.NewDeleteRecordRequest()
	req.Domain, req.RecordId = &dom, &id
	err = s.call(ctx, "DeleteRecord", func(ctx context.Context) error {
		_, err := s.api.DeleteRecordWithContext(ctx, req)
		return err
	}, "recordId", id)
	if isCode(err, codeRecordIDInvalid, codeNoDataOfRecord) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("dnspod: delete TXT record %d in %s: %w", id, dom, err)
	}
	return nil
}

// call runs one API action under webhook.Do, each attempt bounded by
// webhook.WithCallTimeout. attrs are logged with every attempt; they must never hold a
// credential or a TXT value.
func (s *store) call(ctx context.Context, action string, fn func(context.Context) error, attrs ...any) error {
	attempt := 0
	return webhook.Do(ctx, s.policy, func(ctx context.Context) error {
		attempt++
		ctx, cancel := webhook.WithCallTimeout(ctx)
		defer cancel()
		err := classify(fn(ctx))
		s.log.Debug("dnspod api call", slices.Concat(attrs, []any{"action", action, "attempt", attempt, "error", err})...)
		return err
	})
}
