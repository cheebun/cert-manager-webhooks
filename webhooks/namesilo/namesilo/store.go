// SPDX-License-Identifier: MIT

package namesilo

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// store is a webhook.TXTStore over the NameSilo API.
type store struct{ c *client }

// domain is the zone as NameSilo names it: lowercase, no trailing dot.
func domain(zone string) string { return strings.ToLower(strings.TrimSuffix(zone, ".")) }

// List fetches the whole zone (dnsListRecords does not filter or page) and keeps the TXT
// records at name. The host may come back relative or absolute (N4); HostMatches takes both.
func (s *store) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error) {
	r, err := s.c.call(ctx, "dnsListRecords", url.Values{"domain": {domain(zone)}})
	if err != nil {
		return nil, fmt.Errorf("namesilo: list %s: %w", domain(zone), err)
	}
	var out []webhook.TXTRecord
	for _, rr := range r.ResourceRecord {
		if strings.EqualFold(rr.Type, "TXT") && webhook.HostMatches(rr.Host, name, zone) {
			out = append(out, webhook.TXTRecord{ID: rr.ID, Name: name, Value: rr.Value})
		}
	}
	return out, nil
}

// Create adds one TXT record with dnsAddRecord. NameSilo answers a duplicate with the
// generic 280, so on 280 the store lists name and reports ErrRecordExists if value is there.
func (s *store) Create(ctx context.Context, zone, name, value string, ttl int) error {
	host, err := webhook.RecordName(name, zone)
	if err != nil {
		return fmt.Errorf("namesilo: %w", err)
	}
	if host == "@" {
		host = "" // shortcut: apex sent as empty rrhost, unverified; ACME names are never the apex
	}
	_, err = s.c.call(ctx, "dnsAddRecord", url.Values{
		"domain": {domain(zone)}, "rrtype": {"TXT"}, "rrhost": {host},
		"rrvalue": {value}, "rrttl": {strconv.Itoa(ttl)},
	})
	if err == nil {
		return nil
	}
	if is280(err) {
		recs, lerr := s.List(ctx, zone, name)
		if lerr == nil && slices.ContainsFunc(recs, func(r webhook.TXTRecord) bool {
			return webhook.NormalizeTXTValue(r.Value) == webhook.NormalizeTXTValue(value)
		}) {
			return webhook.ErrRecordExists
		}
	}
	return fmt.Errorf("namesilo: add TXT %s in %s: %w", host, domain(zone), err)
}

// Delete removes rec by record_id. A 280 for an id the zone no longer lists means the
// record is already gone.
func (s *store) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	_, err := s.c.call(ctx, "dnsDeleteRecord", url.Values{"domain": {domain(zone)}, "rrid": {rec.ID}})
	if err == nil {
		return nil
	}
	if is280(err) {
		r, lerr := s.c.call(ctx, "dnsListRecords", url.Values{"domain": {domain(zone)}})
		if lerr == nil && !slices.ContainsFunc(r.ResourceRecord, func(rr resourceRecord) bool { return rr.ID == rec.ID }) {
			return nil
		}
	}
	return fmt.Errorf("namesilo: delete TXT record %s in %s: %w", rec.ID, domain(zone), err)
}

func is280(err error) bool {
	e, ok := errors.AsType[*APIError](err)
	return ok && e.isCode(replyDNSModificationError)
}
