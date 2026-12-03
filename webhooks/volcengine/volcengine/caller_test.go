// SPDX-License-Identifier: MIT

package volcengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"

	"github.com/volcengine/volc-sdk-golang/service/dns"
)

const (
	testAK = "AKLTtestaccesskeyid"
	testSK = "testsecretaccesskeyvalue"
)

type ctxKey struct{}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func okBody(result string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(`{"ResponseMetadata":{"RequestId":"r1"},"Result":` + result + `}`))}
}

// Success Criterion 4: the production client uses https and the configured host, and signs.
func TestCallerRequestShape(t *testing.T) {
	t.Parallel()
	cfg := Config{Region: "cn-shanghai", Host: "dns.example-volc.test", TTL: 600}
	log, _ := newLogger(io.Discard)
	c := newCaller(cfg, testAK, testSK, log)
	var got *http.Request
	var body []byte
	c.hc.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		return okBody(`{"RecordID":"42"}`), nil
	})
	ctx := context.WithValue(t.Context(), ctxKey{}, "marker")
	resp, err := dns.NewClient(c).CreateRecord(ctx, &dns.CreateRecordRequest{Host: new("_acme-challenge"), Value: new("v")})
	if err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}
	if resp.RecordID == nil || *resp.RecordID != "42" {
		t.Errorf("RecordID = %v, want 42 from Result", resp.RecordID)
	}
	if got.URL.Scheme != "https" || got.URL.Host != cfg.Host || got.Host != cfg.Host {
		t.Errorf("request URL = %s (Host %q), want https://%s", got.URL, got.Host, cfg.Host)
	}
	q := got.URL.Query()
	if q.Get("Version") != "2018-08-01" || q.Get("Action") != "CreateRecord" {
		t.Errorf("query = %s, want Version=2018-08-01 and Action=CreateRecord", got.URL.RawQuery)
	}
	if ct := got.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	auth := got.Header.Get("Authorization")
	if !strings.Contains(auth, "Credential="+testAK+"/") || !strings.Contains(auth, "/cn-shanghai/dns/request") {
		t.Errorf("Authorization = %q, want an HMAC-SHA256 credential scope for cn-shanghai/dns", auth)
	}
	if got.Header.Get("X-Date") == "" {
		t.Error("X-Date header missing")
	}
	if got.Context().Value(ctxKey{}) != "marker" {
		t.Error("request does not carry the caller's context")
	}
	if !bytes.Contains(body, []byte(`"Host":"_acme-challenge"`)) {
		t.Errorf("body = %s, want the JSON request", body)
	}
	for k, v := range got.Header {
		if strings.Contains(strings.Join(v, " "), testSK) {
			t.Errorf("header %s carries the secret", k)
		}
	}
}

func TestCallerHonoursContext(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	c := testCaller(srv)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := dns.NewClient(c).DeleteRecord(ctx, &dns.DeleteRecordRequest{RecordID: new("1")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestCallerErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		status int
		body   string
		want   *APIError // nil means a non-API error
	}{
		{name: "error envelope", status: 400,
			body: `{"ResponseMetadata":{"RequestId":"rid-1","Error":{"Code":"ErrDBNotFound","CodeN":400104,"Message":"record not found :1"}}}`,
			want: &APIError{HTTPStatus: 400, Code: "ErrDBNotFound", CodeN: 400104, RequestID: "rid-1", Message: "record not found :1"}},
		{name: "error envelope with 200", status: 200,
			body: `{"ResponseMetadata":{"RequestId":"rid-2","Error":{"Code":"FlowLimitExceeded","CodeN":100018,"Message":"slow down"}}}`,
			want: &APIError{HTTPStatus: 200, Code: "FlowLimitExceeded", CodeN: 100018, RequestID: "rid-2", Message: "slow down"}},
		{name: "5xx without json", status: 503, body: `<html>busy</html>`,
			want: &APIError{HTTPStatus: 503, Message: "Service Unavailable"}},
		{name: "4xx with empty envelope", status: 403, body: `{"ResponseMetadata":{"RequestId":"rid-3"}}`,
			want: &APIError{HTTPStatus: 403, RequestID: "rid-3", Message: "Forbidden"}},
		{name: "200 not json", status: 200, body: `not json`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			err := dns.NewClient(testCaller(srv)).DeleteRecord(t.Context(), &dns.DeleteRecordRequest{RecordID: new("1")})
			if err == nil {
				t.Fatal("err = nil, want an error")
			}
			ae, ok := errors.AsType[*APIError](err)
			if tt.want == nil {
				if ok {
					t.Fatalf("err = %#v, want a non-API error", ae)
				}
				return
			}
			if !ok || *ae != *tt.want {
				t.Fatalf("err = %#v, want %#v", err, tt.want)
			}
			if tt.want.RequestID != "" && !strings.Contains(err.Error(), tt.want.RequestID) {
				t.Errorf("Error() = %q, want it to carry the request ID", err)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	netErr := &url.Error{Op: "Get", URL: "https://x", Err: errors.New("connection reset")}
	tests := []struct {
		name      string
		err       error
		retryable bool
	}{
		{"429", &APIError{HTTPStatus: 429}, true},
		{"500", &APIError{HTTPStatus: 500}, true},
		{"502", &APIError{HTTPStatus: 502}, true},
		{"503", &APIError{HTTPStatus: 503}, true},
		{"504", &APIError{HTTPStatus: 504}, true},
		{"400", &APIError{HTTPStatus: 400}, false},
		{"401", &APIError{HTTPStatus: 401}, false},
		{"403", &APIError{HTTPStatus: 403}, false},
		{"404", &APIError{HTTPStatus: 404}, false},
		{"409", &APIError{HTTPStatus: 409}, false},
		{"501", &APIError{HTTPStatus: 501}, false},
		{"unknown code", &APIError{HTTPStatus: 400, Code: "ErrSomethingNew"}, false},
		{"network error", netErr, true},
		{"wrapped network error", fmt.Errorf("x: %w", netErr), true},
		{"decode error", &json.SyntaxError{}, false},
		{"plain error", errors.New("boom"), false},
	}
	for _, c := range retryableCodes {
		tests = append(tests, struct {
			name      string
			err       error
			retryable bool
		}{"code " + c, &APIError{HTTPStatus: 400, Code: c}, true})
	}
	for _, c := range []string{codeDBDuplicated, codeDBNotFound, "ErrZoneNotFound", "ErrParamInvalid",
		"InvalidAccessKey", "SignatureDoesNotMatch", "AccessDenied"} {
		tests = append(tests, struct {
			name      string
			err       error
			retryable bool
		}{"code " + c, &APIError{HTTPStatus: 400, Code: c}, false})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := classify(tt.err)
			if !errors.Is(got, tt.err) {
				t.Fatalf("classify(%v) = %v, lost the original error", tt.err, got)
			}
			if r := isRetryable(got); r != tt.retryable {
				t.Errorf("classify(%v) retryable = %v, want %v", tt.err, r, tt.retryable)
			}
		})
	}
	if classify(nil) != nil {
		t.Error("classify(nil) != nil")
	}
}

// testCaller points a caller at srv, an httptest TLS server, keeping scheme https.
func testCaller(srv *httptest.Server) *caller {
	log, _ := newLogger(io.Discard)
	c := newCaller(Config{Region: defaultRegion, Host: defaultHost, TTL: defaultTTL}, testAK, testSK, log)
	c.host = srv.Listener.Addr().String()
	c.hc = srv.Client()
	return c
}

// isRetryable reports whether webhook.Do retries err.
func isRetryable(err error) bool {
	n := 0
	_ = webhook.Do(context.Background(), webhook.Policy{Attempts: 2, Base: time.Nanosecond, Max: time.Nanosecond},
		func(context.Context) error { n++; return err })
	return n == 2
}
