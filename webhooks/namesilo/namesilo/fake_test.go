// SPDX-License-Identifier: MIT

package namesilo

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const (
	// testKey is distinctive so a leak into an error or a log line is easy to detect.
	testKey    = "ns-Api-Key-Do-Not-Leak-7f3c9a"
	testDomain = "example.com"
	testZone   = "example.com."
)

// fastPolicy keeps retry tests quick.
var fastPolicy = webhook.Policy{Attempts: 3, Base: time.Millisecond, Max: 2 * time.Millisecond}

type fakeRecord struct{ id, typ, host, value string } // host relative to testDomain, "" is the apex

// fakeFailure makes the fake answer an operation with an error instead of serving it.
type fakeFailure struct {
	status    int  // HTTP status, 0 means 200 with a reply code
	code      int  // reply code when status is 0
	transport bool // close the connection without a response
	hang      bool // block until the client gives up
	times     int  // number of requests to fail; 0 means every request
	used      int
}

type fakeRequest struct {
	op    string
	query url.Values
}

// fakeAPI is an httptest fake of the NameSilo API operations the store uses
// (https://www.namesilo.com/api-reference): dnsListRecords returns the whole zone,
// dnsAddRecord, dnsDeleteRecord. Hosts are listed in full form (as documented) unless
// relativeHosts is set. A duplicate add or a delete of an unknown record_id answers 280.
type fakeAPI struct {
	srv *httptest.Server

	mu            sync.Mutex
	relativeHosts bool // list "_acme-challenge" instead of "_acme-challenge.example.com"
	codeAsString  bool // "code":"300" instead of "code":300
	next          int
	records       []fakeRecord
	failures      map[string]*fakeFailure
	requests      []fakeRequest
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{failures: map[string]*fakeFailure{}}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) baseURL() string { return f.srv.URL + "/api" }

// client returns a client pointed at the fake.
func (f *fakeAPI) client() *client {
	return &client{key: testKey, baseURL: f.baseURL(), http: f.srv.Client(), policy: fastPolicy}
}

func (f *fakeAPI) setRelativeHosts(v bool) { f.mu.Lock(); f.relativeHosts = v; f.mu.Unlock() }
func (f *fakeAPI) setCodeAsString(v bool)  { f.mu.Lock(); f.codeAsString = v; f.mu.Unlock() }

// fail injects a failure for op.
func (f *fakeAPI) fail(op string, ff fakeFailure) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures[op] = &ff
}

// seed adds records of typ at host (relative, "" for the apex), one per value.
func (f *fakeAPI) seed(typ, host string, values ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range values {
		f.add(typ, host, v)
	}
}

func (f *fakeAPI) add(typ, host, value string) string {
	f.next++
	id := "rr" + strconv.Itoa(f.next)
	f.records = append(f.records, fakeRecord{id: id, typ: typ, host: strings.ToLower(host), value: value})
	return id
}

// txtValues returns the sorted TXT values at host.
func (f *fakeAPI) txtValues(host string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.records {
		if r.typ == "TXT" && r.host == host {
			out = append(out, r.value)
		}
	}
	slices.Sort(out)
	return out
}

// count returns how many records the zone holds.
func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.records)
}

// requestsFor returns the recorded requests for op ("" for all).
func (f *fakeAPI) requestsFor(op string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeRequest
	for _, r := range f.requests {
		if op == "" || r.op == op {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/api/")
	q := r.URL.Query()

	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{op: op, query: q})
	ff := f.failures[op]
	inject := ff != nil && (ff.times == 0 || ff.used < ff.times)
	if inject {
		ff.used++
	}
	f.mu.Unlock()

	if inject {
		switch {
		case ff.transport:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		case ff.hang:
			<-r.Context().Done()
		case ff.status != 0:
			w.WriteHeader(ff.status)
		default:
			f.reply(w, op, ff.code, "injected failure", nil)
		}
		return
	}

	switch {
	case r.Method != http.MethodGet:
		f.reply(w, op, 107, "operations must be invoked via GET", nil)
	case q.Get("key") == "":
		f.reply(w, op, 109, "No API key specified", nil)
	case q.Get("key") != testKey:
		f.reply(w, op, 110, "Invalid API key", nil)
	case q.Get("version") != "1":
		f.reply(w, op, 103, "Invalid API version", nil)
	case q.Get("type") != "json":
		f.reply(w, op, 105, "Invalid API type", nil)
	case q.Get("domain") != testDomain:
		f.reply(w, op, 200, "Domain is not active, or does not belong to this user", nil)
	default:
		f.serve(w, op, q)
	}
}

func (f *fakeAPI) serve(w http.ResponseWriter, op string, q url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch op {
	case "dnsListRecords":
		rrs := make([]map[string]string, 0, len(f.records))
		for _, rec := range f.records {
			host := rec.host
			switch {
			case !f.relativeHosts && host == "":
				host = testDomain
			case !f.relativeHosts:
				host += "." + testDomain
			case host == "":
				host = "@"
			}
			rrs = append(rrs, map[string]string{
				"record_id": rec.id, "type": rec.typ, "host": host, "value": rec.value,
				"ttl": "7207", "distance": "0",
			})
		}
		f.replyLocked(w, op, 300, "success", map[string]any{"resource_record": rrs})
	case "dnsAddRecord":
		typ, host, value := q.Get("rrtype"), strings.ToLower(q.Get("rrhost")), q.Get("rrvalue")
		if typ == "" || value == "" || !q.Has("rrhost") {
			f.replyLocked(w, op, 108, "Missing parameters for the specified operation", nil)
			return
		}
		if slices.ContainsFunc(f.records, func(r fakeRecord) bool {
			return r.typ == typ && r.host == host && r.value == value
		}) {
			f.replyLocked(w, op, 280, "DNS modification error: record already exists", nil)
			return
		}
		f.replyLocked(w, op, 300, "success", map[string]any{"record_id": f.add(typ, host, value)})
	case "dnsDeleteRecord":
		i := slices.IndexFunc(f.records, func(r fakeRecord) bool { return r.id == q.Get("rrid") })
		if i < 0 {
			f.replyLocked(w, op, 280, "DNS modification error: invalid rrid", nil)
			return
		}
		f.records = slices.Delete(f.records, i, i+1)
		f.replyLocked(w, op, 300, "success", nil)
	default:
		f.replyLocked(w, op, 107, "Invalid API operation", nil)
	}
}

func (f *fakeAPI) reply(w http.ResponseWriter, op string, code int, detail string, extra map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replyLocked(w, op, code, detail, extra)
}

func (f *fakeAPI) replyLocked(w http.ResponseWriter, op string, code int, detail string, extra map[string]any) {
	reply := map[string]any{"code": code, "detail": detail}
	if f.codeAsString {
		reply["code"] = strconv.Itoa(code)
	}
	for k, v := range extra {
		reply[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"request": map[string]string{"operation": op, "ip": "192.0.2.1"},
		"reply":   reply,
	})
}

// newRawServer answers every request with 200 and body, and returns its base URL.
func newRawServer(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
