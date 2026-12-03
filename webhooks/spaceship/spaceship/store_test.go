// SPDX-License-Identifier: MIT

package spaceship

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

func TestConformance(t *testing.T) {
	t.Parallel()
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		api := newFakeAPI(t)
		api.pageSize = 2
		return api.store()
	}, webhooktest.Options{PageProbe: 5})
}

func TestStore_CreateRecordNames(t *testing.T) {
	t.Parallel()
	cases := []struct{ fqdn, zone, want string }{
		{"_acme-challenge.example.com.", "example.com.", "_acme-challenge"},
		{"_acme-challenge.sub.example.com.", "example.com.", "_acme-challenge.sub"},
		{"_acme-challenge.example.com.", "example.com", "_acme-challenge"},
		{"_ACME-Challenge.Example.COM.", "example.com.", "_acme-challenge"},
	}
	for _, tc := range cases {
		t.Run(tc.fqdn+" in "+tc.zone, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			if err := api.store().Create(t.Context(), tc.zone, tc.fqdn, "v", 60); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if got := api.records(); len(got) != 1 || got[0].Name != tc.want {
				t.Errorf("records = %v, want one named %q", got, tc.want)
			}
		})
	}
}

func TestStore_RejectsNameOutsideZone(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s := api.store()
	for _, tc := range []struct{ fqdn, zone string }{
		{"_acme-challenge.example.com.", ""},
		{"_acme-challenge.other.org.", "example.com."},
	} {
		if err := s.Create(t.Context(), tc.zone, tc.fqdn, "v", 60); err == nil {
			t.Errorf("Create(%q in %q) = nil, want error", tc.fqdn, tc.zone)
		}
		if _, err := s.List(t.Context(), tc.zone, tc.fqdn); err == nil {
			t.Errorf("List(%q in %q) = nil, want error", tc.fqdn, tc.zone)
		}
	}
	if n := len(api.log); n != 0 {
		t.Errorf("%d requests sent, want 0", n)
	}
}

func TestClient_SendsJSONAndAccepts200(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail(http.MethodPut, http.StatusOK, 1)
	if err := api.store().Create(t.Context(), "example.com.", challengeFQDN, "v", 60); err != nil {
		t.Fatalf("Create with 200: %v", err)
	}
	puts := api.requests(http.MethodPut)
	if len(puts) != 1 || puts[0].ContentType != "application/json" {
		t.Errorf("PUTs = %+v, want one with Content-Type application/json", puts)
	}
}

func TestClient_WrongCredentialsNotRetried(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s := newStore(newClient(api.srv.Client(), api.srv.URL, "wrong", testSecret), testPolicy)
	_, err := s.List(t.Context(), "example.com.", challengeFQDN)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("List error = %v, want HTTP 401", err)
	}
	if n := len(api.requests(http.MethodGet)); n != 1 {
		t.Errorf("GETs = %d, want 1", n)
	}
}

func TestStore_RetriesOn429And5xx(t *testing.T) {
	t.Parallel()
	for _, status := range []int{429, 500, 502, 503, 504} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.fail(http.MethodGet, status, 2)
			api.fail(http.MethodPut, status, 2)
			api.fail(http.MethodDelete, status, 2)
			s := api.store()
			if err := s.Create(t.Context(), "example.com.", challengeFQDN, "v", 60); err != nil {
				t.Fatalf("Create: %v", err)
			}
			recs, err := s.List(t.Context(), "example.com.", challengeFQDN)
			if err != nil || len(recs) != 1 {
				t.Fatalf("List = %v, %v, want one record", recs, err)
			}
			if err := s.Delete(t.Context(), "example.com.", recs[0]); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
				if n := len(api.requests(m)); n != 3 {
					t.Errorf("%s requests = %d, want 3", m, n)
				}
			}
		})
	}
}

func TestStore_GivesUpAfterAttempts(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail(http.MethodGet, http.StatusServiceUnavailable, 100)
	_, err := api.store().List(t.Context(), "example.com.", challengeFQDN)
	if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "0123456789abcdef") {
		t.Errorf("List error = %v, want HTTP 503 with the operation ID", err)
	}
	if n := len(api.requests(http.MethodGet)); n != testPolicy.Attempts {
		t.Errorf("GETs = %d, want %d", n, testPolicy.Attempts)
	}
}

func TestStore_ClientErrorsNotRetried(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("_acme-challenge", "v"))
	api.fail(http.MethodPut, http.StatusBadRequest, 1)
	api.fail(http.MethodDelete, http.StatusBadRequest, 1)
	s := api.store()
	if err := s.Create(t.Context(), "example.com.", challengeFQDN, "w", 60); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("Create error = %v, want HTTP 400", err)
	}
	rec := webhook.TXTRecord{ID: "_acme-challenge", Name: "_acme-challenge", Value: "v"}
	if err := s.Delete(t.Context(), "example.com.", rec); err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Errorf("Delete error = %v, want the API's detail", err)
	}
	if p, d := len(api.requests(http.MethodPut)), len(api.requests(http.MethodDelete)); p != 1 || d != 1 {
		t.Errorf("PUTs, DELETEs = %d, %d, want 1, 1", p, d)
	}
}

func TestStore_TransportErrorFails(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.srv.Close()
	_, err := api.store().List(t.Context(), "example.com.", challengeFQDN)
	if err == nil || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), testSecret) {
		t.Errorf("List error = %v, want a transport error without credentials", err)
	}
}

func TestStore_ListZoneNotFoundIsEmpty(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	recs, err := api.store().List(t.Context(), "missing.org.", "_acme-challenge.missing.org.")
	if err != nil || len(recs) != 0 {
		t.Errorf("List = %v, %v, want empty and nil", recs, err)
	}
}

func TestStore_DeleteNotFoundIsNil(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail(http.MethodDelete, http.StatusNotFound, 1)
	rec := webhook.TXTRecord{ID: "_acme-challenge", Name: "_acme-challenge", Value: "v"}
	if err := api.store().Delete(t.Context(), "example.com.", rec); err != nil {
		t.Errorf("Delete on 404 = %v, want nil", err)
	}
}

func TestStore_DeleteRejectsIncompleteRecord(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s := api.store()
	for _, rec := range []webhook.TXTRecord{{Name: "_acme-challenge"}, {Value: "v"}} {
		if err := s.Delete(t.Context(), "example.com.", rec); err == nil {
			t.Errorf("Delete(%+v) = nil, want error", rec)
		}
	}
	if n := len(api.log); n != 0 {
		t.Errorf("%d requests sent, want 0", n)
	}
}

func TestStore_ListMalformedResponse(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "not json")
	}))
	t.Cleanup(srv.Close)
	s := newStore(newClient(srv.Client(), srv.URL, testKey, testSecret), testPolicy)
	if _, err := s.List(t.Context(), "example.com.", challengeFQDN); err == nil {
		t.Error("List of a non-JSON body = nil error, want error")
	}
}

// TestClient_ErrorRedactsTXTValue: an API detail that echoes the request must not leak
// the TXT value into the returned error.
func TestClient_ErrorRedactsTXTValue(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		problem(w, http.StatusUnprocessableEntity, "bad record: "+string(body))
	}))
	t.Cleanup(srv.Close)
	s := newStore(newClient(srv.Client(), srv.URL, testKey, testSecret), testPolicy)
	const value = "very-private-txt-value"
	errs := []error{
		s.Create(t.Context(), "example.com.", challengeFQDN, value, 60),
		s.Delete(context.Background(), "example.com.", webhook.TXTRecord{Name: "_acme-challenge", Value: value}),
	}
	for _, err := range errs {
		if err == nil || strings.Contains(err.Error(), value) {
			t.Errorf("error = %v, want an error without the TXT value", err)
		}
	}
}
