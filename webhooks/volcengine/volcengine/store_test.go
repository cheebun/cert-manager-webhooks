// SPDX-License-Identifier: MIT

package volcengine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/volcengine/volc-sdk-golang/service/dns"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

const (
	testZone = "example.com."
	testName = "_acme-challenge.www.example.com."
	testHost = "_acme-challenge.www"
)

var fastPolicy = webhook.Policy{Attempts: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}

// syncBuffer is a bytes.Buffer safe for concurrent log writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// testStore returns the real store, logging at debug level to the returned buffer,
// pointed at srv with a fast retry policy.
func testStore(srv *httptest.Server) (*store, *syncBuffer) {
	buf := &syncBuffer{}
	log, level := newLogger(buf)
	level.Set(slog.LevelDebug)
	c := testCaller(srv)
	c.log = log
	s := newStore(dns.NewClient(c), log)
	s.policy = fastPolicy
	return s, buf
}

func TestConformance(t *testing.T) {
	t.Parallel()
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		s, _ := testStore(newFakeAPI(2, "example.com").start(t))
		return s
	}, webhooktest.Options{Zone: testZone, PageProbe: 5})
}

func TestNewStoreUsesDefaultPolicy(t *testing.T) {
	t.Parallel()
	if s := newStore(nil, slog.New(slog.DiscardHandler)); s.policy != webhook.DefaultPolicy {
		t.Errorf("policy = %+v, want webhook.DefaultPolicy", s.policy)
	}
}

// Success Criterion 3: retryable statuses and codes get 4 attempts, the rest one.
func TestRetryClassification(t *testing.T) {
	t.Parallel()
	type tc struct {
		name  string
		fault fakeFault
		calls int
	}
	tests := []tc{
		{"http 400", fakeFault{status: 400}, 1},
		{"http 401", fakeFault{status: 401}, 1},
		{"http 403", fakeFault{status: 403}, 1},
		{"http 404", fakeFault{status: 404}, 1},
		{"http 501", fakeFault{status: 501}, 1},
		{"auth InvalidAccessKey", fakeFault{status: 401, code: "InvalidAccessKey"}, 1},
		{"auth SignatureDoesNotMatch", fakeFault{status: 401, code: "SignatureDoesNotMatch"}, 1},
		{"permission AccessDenied", fakeFault{status: 403, code: "AccessDenied"}, 1},
		{"validation ErrParamInvalid", fakeFault{status: 400, code: "ErrParamInvalid"}, 1},
		{"not found ErrZoneNotFound", fakeFault{status: 400, code: "ErrZoneNotFound"}, 1},
		{"unknown code", fakeFault{status: 400, code: "ErrBrandNew"}, 1},
		{"unknown code on 200", fakeFault{status: 200, code: "ErrBrandNew"}, 1},
	}
	for _, s := range []int{429, 500, 502, 503, 504} {
		tests = append(tests, tc{"http " + http.StatusText(s), fakeFault{status: s}, 4})
	}
	for _, c := range retryableCodes {
		// HTTP 400 so only the code can make it retryable.
		tests = append(tests, tc{"code " + c, fakeFault{status: 400, code: c}, 4})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeAPI(100, "example.com")
			f.fail("ListZones", tt.fault)
			s, _ := testStore(f.start(t))
			_, err := s.List(t.Context(), testZone, testName)
			if err == nil {
				t.Fatal("List succeeded, want an error")
			}
			if got := f.count("ListZones"); got != tt.calls {
				t.Errorf("ListZones calls = %d, want %d (err: %v)", got, tt.calls, err)
			}
		})
	}
}

func TestRetryRecovers(t *testing.T) {
	t.Parallel()
	f := newFakeAPI(100, "example.com")
	f.fail("CreateRecord", fakeFault{status: 503, times: 2})
	s, _ := testStore(f.start(t))
	if err := s.Create(t.Context(), testZone, testName, "v1", 600); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := f.count("CreateRecord"); got != 3 {
		t.Errorf("CreateRecord calls = %d, want 3", got)
	}
}

func TestCreateDuplicateIsErrRecordExists(t *testing.T) {
	t.Parallel()
	t.Run("from the fake", func(t *testing.T) {
		t.Parallel()
		s, _ := testStore(newFakeAPI(100, "example.com").start(t))
		if err := s.Create(t.Context(), testZone, testName, "v1", 600); err != nil {
			t.Fatalf("first Create: %v", err)
		}
		if err := s.Create(t.Context(), testZone, testName, "v1", 600); !errors.Is(err, webhook.ErrRecordExists) {
			t.Fatalf("second Create err = %v, want webhook.ErrRecordExists", err)
		}
	})
	t.Run("injected code", func(t *testing.T) {
		t.Parallel()
		f := newFakeAPI(100, "example.com")
		f.fail("CreateRecord", fakeFault{status: 409, code: codeDBDuplicated})
		s, _ := testStore(f.start(t))
		if err := s.Create(t.Context(), testZone, testName, "v1", 600); !errors.Is(err, webhook.ErrRecordExists) {
			t.Fatalf("Create err = %v, want webhook.ErrRecordExists", err)
		}
		if got := f.count("CreateRecord"); got != 1 {
			t.Errorf("CreateRecord calls = %d, want 1", got)
		}
	})
}

func TestCreateSendsRecord(t *testing.T) {
	t.Parallel()
	f := newFakeAPI(100, "example.com")
	s, _ := testStore(f.start(t))
	if err := s.Create(t.Context(), testZone, testName, "v1", 1234); err != nil {
		t.Fatalf("Create: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.records) != 1 {
		t.Fatalf("records = %v, want one", f.records)
	}
	for _, r := range f.records {
		want := fakeRecord{id: r.id, zid: f.zones["example.com"], host: testHost, typ: "TXT", value: "v1", ttl: 1234}
		if r != want {
			t.Errorf("record = %+v, want %+v", r, want)
		}
	}
}

func TestDeleteNotFoundIsNil(t *testing.T) {
	t.Parallel()
	t.Run("from the fake", func(t *testing.T) {
		t.Parallel()
		s, _ := testStore(newFakeAPI(100, "example.com").start(t))
		if err := s.Delete(t.Context(), testZone, webhook.TXTRecord{ID: "999", Name: testHost, Value: "v"}); err != nil {
			t.Fatalf("Delete of a missing record = %v, want nil", err)
		}
	})
	t.Run("injected code", func(t *testing.T) {
		t.Parallel()
		f := newFakeAPI(100, "example.com")
		f.fail("DeleteRecord", fakeFault{status: 400, code: codeDBNotFound})
		s, _ := testStore(f.start(t))
		if err := s.Delete(t.Context(), testZone, webhook.TXTRecord{ID: "1"}); err != nil {
			t.Fatalf("Delete = %v, want nil", err)
		}
	})
	t.Run("other errors are returned", func(t *testing.T) {
		t.Parallel()
		f := newFakeAPI(100, "example.com")
		f.fail("DeleteRecord", fakeFault{status: 400, code: "ErrZoneNotFound"})
		s, _ := testStore(f.start(t))
		err := s.Delete(t.Context(), testZone, webhook.TXTRecord{ID: "77"})
		if !hasCode(err, "ErrZoneNotFound") || !strings.Contains(err.Error(), "77") {
			t.Fatalf("Delete = %v, want the ErrZoneNotFound API error naming record 77", err)
		}
	})
}

func TestZoneLookup(t *testing.T) {
	t.Parallel()
	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		s, _ := testStore(newFakeAPI(100, "example.org").start(t))
		if _, err := s.List(t.Context(), testZone, testName); err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("List err = %v, want zone not found", err)
		}
	})
	t.Run("ambiguous", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeOK(w, "ListZones", map[string]any{"Zones": []map[string]any{
				{"ZID": 1, "ZoneName": "example.com"}, {"ZID": 2, "ZoneName": "Example.com."}}})
		}))
		defer srv.Close()
		s, _ := testStore(srv)
		if _, err := s.List(t.Context(), testZone, testName); err == nil || !strings.Contains(err.Error(), "2 zones") {
			t.Fatalf("List err = %v, want an ambiguity error", err)
		}
	})
	t.Run("ZID cached for the store's lifetime", func(t *testing.T) {
		t.Parallel()
		f := newFakeAPI(100, "example.com", "example.org")
		s, _ := testStore(f.start(t))
		ctx := t.Context()
		if err := webhook.EnsurePresent(ctx, s, testZone, testName, "v1", 600); err != nil {
			t.Fatal(err)
		}
		if err := webhook.EnsureAbsent(ctx, s, testZone, testName, "v1"); err != nil {
			t.Fatal(err)
		}
		if got := f.count("ListZones"); got != 1 {
			t.Errorf("ListZones calls = %d, want 1", got)
		}
	})
}

func TestListFiltersOnClient(t *testing.T) {
	t.Parallel()
	f := newFakeAPI(2, "example.com")
	zid := f.zones["example.com"]
	f.records = map[string]fakeRecord{
		"1": {id: "1", zid: zid, host: testHost, typ: "TXT", value: "keep"},
		"2": {id: "2", zid: zid, host: "_ACME-challenge.WWW", typ: "TXT", value: "keep-case"},
		"3": {id: "3", zid: zid, host: testHost, typ: "A", value: "192.0.2.1"},
		"4": {id: "4", zid: zid, host: "x." + testHost, typ: "TXT", value: "child"},
		"5": {id: "5", zid: zid, host: "_acme-challenge", typ: "TXT", value: "parent"},
	}
	// A lax server ignores Host, Type and SearchMode, so only the client filter is left.
	lax := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		q.Del("Host")
		q.Del("Type")
		q.Del("SearchMode")
		r.URL.RawQuery = q.Encode()
		f.ServeHTTP(w, r)
	}))
	defer lax.Close()
	s, _ := testStore(lax)
	recs, err := s.List(t.Context(), testZone, testName)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range recs {
		got = append(got, r.ID+"="+r.Value)
	}
	if strings.Join(got, ",") != "1=keep,2=keep-case" {
		t.Errorf("List = %v, want records 1 and 2 only", got)
	}
	if n := f.count("ListRecords"); n != 3 {
		t.Errorf("ListRecords calls = %d, want 3 pages of 2 for 5 records", n)
	}
}

func TestListStopsAtTotalCount(t *testing.T) {
	t.Parallel()
	f := newFakeAPI(2, "example.com")
	s, _ := testStore(f.start(t))
	for _, v := range []string{"a", "b", "c", "d"} {
		if err := s.Create(t.Context(), testZone, testName, v, 600); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := s.List(t.Context(), testZone, testName)
	if err != nil || len(recs) != 4 {
		t.Fatalf("List = %v, %v; want 4 records", recs, err)
	}
	if n := f.count("ListRecords"); n != 2 {
		t.Errorf("ListRecords calls = %d, want 2 (no extra empty page)", n)
	}
}

func TestHangingAPIStopsAtDeadline(t *testing.T) {
	t.Parallel()
	f := newFakeAPI(100, "example.com")
	f.fail("ListZones", fakeFault{hang: true})
	s, _ := testStore(f.start(t))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := s.List(ctx, testZone, testName)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("List err = %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("List returned after %v, want about 200ms", d)
	}
}

func TestNoSecretsOrValuesLeak(t *testing.T) {
	t.Parallel()
	const value = "secret-challenge-digest-0123456789"
	f := newFakeAPI(2, "example.com")
	s, logs := testStore(f.start(t))
	ctx := t.Context()
	if err := webhook.EnsurePresent(ctx, s, testZone, testName, value, 600); err != nil {
		t.Fatal(err)
	}
	if err := webhook.EnsureAbsent(ctx, s, testZone, testName, value); err != nil {
		t.Fatal(err)
	}
	f.fail("CreateRecord", fakeFault{status: 400, code: "ErrParamInvalid", message: "validation fail: value " + value})
	err := s.Create(ctx, testZone, testName, value, 600)
	if err == nil {
		t.Fatal("Create succeeded, want the injected error")
	}
	f.fail("CreateRecord", fakeFault{status: 503, message: "busy with " + value})
	err2 := s.Create(ctx, testZone, testName, value, 600)
	if err2 == nil {
		t.Fatal("Create succeeded, want the injected error")
	}
	if !strings.Contains(logs.String(), "request_id") {
		t.Errorf("logs carry no request_id:\n%s", logs)
	}
	for _, secret := range []string{value, testAK, testSK} {
		for what, text := range map[string]string{"error": err.Error(), "retried error": err2.Error(), "logs": logs.String()} {
			if strings.Contains(text, secret) {
				t.Errorf("%s contains %q:\n%s", what, secret, text)
			}
		}
	}
}

func TestFakeRejectsUnsignedRequests(t *testing.T) {
	t.Parallel()
	f := newFakeAPI(100, "example.com")
	srv := f.start(t)
	for _, path := range []string{"/?Action=ListZones", "/?Action=ListZones&Version=" + apiVersion} {
		resp, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, resp.StatusCode)
		}
	}
	if n := f.count("ListZones"); n != 0 {
		t.Errorf("unsigned requests reached the handler %d times", n)
	}
}
