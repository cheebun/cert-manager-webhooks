// SPDX-License-Identifier: MIT

package namesilo

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

// TestConformance runs the TXT contract against the fake, once per host form the list
// may use (suspected N4). NameSilo does not page dnsListRecords, so PageProbe is 0.
func TestConformance(t *testing.T) {
	t.Parallel()
	for name, relative := range map[string]bool{"full-host": false, "relative-host": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
				api := newFakeAPI(t)
				api.setRelativeHosts(relative)
				return &store{c: api.client()}
			}, webhooktest.Options{Zone: testZone})
		})
	}
}

// TestStore_ReplyCodeStringOrNumber covers the old CodeWrapper tests: the reply code is
// accepted both as a JSON number (documented) and as a string (seen in the wild).
func TestStore_ReplyCodeStringOrNumber(t *testing.T) {
	t.Parallel()
	for name, asString := range map[string]bool{"number": false, "string": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.setCodeAsString(asString)
			api.seed("TXT", testHost, "value-a")
			recs, err := (&store{c: api.client()}).List(t.Context(), testZone, testFQDN)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if len(recs) != 1 || recs[0].Value != "value-a" || recs[0].ID == "" {
				t.Errorf("List = %+v, want one record value-a with an ID", recs)
			}
		})
	}
}

// TestStore_ListParsesAndFilters covers the old list-parsing test: record_id, type, host and
// value are read, and only TXT records at the name are returned.
func TestStore_ListParsesAndFilters(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed("TXT", testHost, "value-a")
	api.seed("CNAME", testHost, "target.example.net")
	api.seed("TXT", "x."+testHost, "value-child")
	api.seed("TXT", "", "value-apex")

	recs, err := (&store{c: api.client()}).List(t.Context(), testZone, "_ACME-Challenge.Example.COM.")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(recs) != 1 || recs[0].Value != "value-a" || recs[0].ID != "rr1" || recs[0].Name == "" {
		t.Errorf("List = %+v, want only rr1 value-a", recs)
	}
}

// TestStore_QueryParams covers the old query-parameter test: version=1, type=json, the key
// and the domain without trailing dot are sent on every call, via GET.
func TestStore_QueryParams(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s := &store{c: api.client()}
	if err := s.Create(t.Context(), "Example.COM.", testFQDN, "value-a", 3600); err != nil {
		t.Fatalf("Create: %v", err)
	}
	reqs := api.requestsFor("dnsAddRecord")
	if len(reqs) != 1 {
		t.Fatalf("dnsAddRecord requests = %d, want 1", len(reqs))
	}
	q := reqs[0].query
	for k, want := range map[string]string{
		"version": "1", "type": "json", "key": testKey, "domain": testDomain,
		"rrtype": "TXT", "rrhost": testHost, "rrvalue": "value-a", "rrttl": "3600",
	} {
		if got := q.Get(k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
}

// TestStore_RecordHost covers the old RRHost tests: the rrhost sent to dnsAddRecord is the
// name relative to the zone, lowercased, for nested names and mixed-case zones.
func TestStore_RecordHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ fqdn, zone, want string }{
		{"_acme-challenge.example.com.", "example.com.", "_acme-challenge"},
		{"_acme-challenge.sub.example.com.", "example.com.", "_acme-challenge.sub"},
		{"_acme-challenge.example.com.", "EXAMPLE.COM.", "_acme-challenge"},
		{"_acme-challenge.a.b.c.example.com.", "example.com.", "_acme-challenge.a.b.c"},
		{"_ACME-Challenge.Example.com", "example.com", "_acme-challenge"},
	} {
		api := newFakeAPI(t)
		if err := (&store{c: api.client()}).Create(t.Context(), tc.zone, tc.fqdn, "v", 3600); err != nil {
			t.Errorf("Create(%q, %q): %v", tc.fqdn, tc.zone, err)
			continue
		}
		if got := api.requestsFor("dnsAddRecord")[0].query.Get("rrhost"); got != tc.want {
			t.Errorf("Create(%q, %q) rrhost = %q, want %q", tc.fqdn, tc.zone, got, tc.want)
		}
	}
	api := newFakeAPI(t)
	if err := (&store{c: api.client()}).Create(t.Context(), testZone, "other.org.", "v", 3600); err == nil {
		t.Error("Create of a name outside the zone succeeded")
	}
	if n := len(api.requestsFor("")); n != 0 {
		t.Errorf("a name outside the zone reached the API (%d requests)", n)
	}
}

// TestStore_CreateDuplicateIsErrRecordExists: NameSilo answers a duplicate add with the
// generic 280; the store confirms the value is listed and returns ErrRecordExists.
func TestStore_CreateDuplicateIsErrRecordExists(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed("TXT", testHost, "value-a")
	err := (&store{c: api.client()}).Create(t.Context(), testZone, testFQDN, "value-a", 3600)
	if !errors.Is(err, webhook.ErrRecordExists) {
		t.Errorf("Create duplicate = %v, want ErrRecordExists", err)
	}
}

// TestStore_Create280NotDuplicateIsError: a 280 for a value that is not listed stays an error.
func TestStore_Create280NotDuplicateIsError(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail("dnsAddRecord", fakeFailure{code: replyDNSModificationError})
	err := (&store{c: api.client()}).Create(t.Context(), testZone, testFQDN, "value-a", 3600)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "280" || errors.Is(err, webhook.ErrRecordExists) {
		t.Errorf("Create = %v, want *APIError code 280 and not ErrRecordExists", err)
	}
}

// TestStore_Delete280StillListedIsError: a 280 on delete while the record is still listed
// is an error, not "already gone".
func TestStore_Delete280StillListedIsError(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed("TXT", testHost, "value-a")
	api.fail("dnsDeleteRecord", fakeFailure{code: replyDNSModificationError})
	err := (&store{c: api.client()}).Delete(t.Context(), testZone, webhook.TXTRecord{ID: "rr1", Name: testFQDN, Value: "value-a"})
	if err == nil {
		t.Error("Delete = nil, want an error while rr1 is still listed")
	}
}

// TestClient_HTTPStatus covers the old non-200 tests: a non-200 status is an *APIError
// carrying the status; 5xx is retried, 404 is not.
func TestClient_HTTPStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status, wantRequests int
	}{
		{http.StatusInternalServerError, fastPolicy.Attempts},
		{http.StatusNotFound, 1},
	} {
		api := newFakeAPI(t)
		api.fail("dnsListRecords", fakeFailure{status: tc.status})
		_, err := (&store{c: api.client()}).List(t.Context(), testZone, testFQDN)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != tc.status {
			t.Errorf("status %d: List error = %v, want *APIError with that status", tc.status, err)
		}
		if n := len(api.requestsFor("dnsListRecords")); n != tc.wantRequests {
			t.Errorf("status %d: %d requests, want %d", tc.status, n, tc.wantRequests)
		}
	}
}

// TestClient_ReplyCodes: retryable reply codes are retried until success; unknown codes are
// permanent and carry code and detail.
func TestClient_ReplyCodes(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail("dnsListRecords", fakeFailure{code: replyRequestInProgress, times: 1})
	if _, err := (&store{c: api.client()}).List(t.Context(), testZone, testFQDN); err != nil {
		t.Errorf("List after one 400 reply: %v", err)
	}

	api = newFakeAPI(t)
	api.fail("dnsListRecords", fakeFailure{code: 110})
	_, err := (&store{c: api.client()}).List(t.Context(), testZone, testFQDN)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "110" || apiErr.Detail == "" {
		t.Errorf("List error = %v, want *APIError code 110 with detail", err)
	}
	if n := len(api.requestsFor("dnsListRecords")); n != 1 {
		t.Errorf("code 110 tried %d times, want 1", n)
	}
}

// TestClient_InvalidJSON covers the old invalid-JSON test: a 200 with a body that is not
// JSON is a permanent error.
func TestClient_InvalidJSON(t *testing.T) {
	t.Parallel()
	c := &client{key: testKey, http: http.DefaultClient, policy: fastPolicy}
	srv := newRawServer(t, "not-json")
	c.baseURL = srv
	_, err := (&store{c: c}).List(t.Context(), testZone, testFQDN)
	if err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("List error = %v, want a decode error", err)
	}
}

// TestClient_TransportErrorRetried covers the old transport-error test: the error is
// returned (after retries), without the key.
func TestClient_TransportErrorRetried(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail("dnsListRecords", fakeFailure{transport: true, times: 1})
	if _, err := (&store{c: api.client()}).List(t.Context(), testZone, testFQDN); err != nil {
		t.Errorf("List after one transport failure: %v", err)
	}

	api.fail("dnsListRecords", fakeFailure{transport: true})
	_, err := (&store{c: api.client()}).List(t.Context(), testZone, testFQDN)
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("List error = %v, want an error without the key", err)
	}
}

// TestClient_CancelledContext: a cancelled caller context stops the call.
func TestClient_CancelledContext(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (&store{c: api.client()}).List(ctx, testZone, testFQDN); !errors.Is(err, context.Canceled) {
		t.Errorf("List error = %v, want context.Canceled", err)
	}
}

// TestStore_NeverSendsOtherNames: CleanUp-style deletes reach dnsDeleteRecord only with ids
// of TXT records at the target name.
func TestStore_NeverSendsOtherNames(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed("A", testHost, "value-a")     // rr1
	api.seed("TXT", "other", "value-a")    // rr2
	api.seed("TXT", testHost, "value-a")   // rr3
	api.seed("MX", "", "mail.example.com") // rr4
	if err := webhook.EnsureAbsent(t.Context(), &store{c: api.client()}, testZone, testFQDN, "value-a"); err != nil {
		t.Fatalf("EnsureAbsent: %v", err)
	}
	var ids []string
	for _, r := range api.requestsFor("dnsDeleteRecord") {
		ids = append(ids, r.query.Get("rrid"))
	}
	if !slices.Equal(ids, []string{"rr3"}) {
		t.Errorf("deleted ids = %q, want [rr3]", ids)
	}
}
