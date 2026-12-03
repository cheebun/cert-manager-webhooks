// SPDX-License-Identifier: MIT

package alidns

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeAPI is an httptest fake of the three Alibaba Cloud DNS (2015-01-09) actions the store
// uses. It checks that an ACS3 Authorization header and the action/version headers are
// present but does not verify the signature.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	nextID   int
	records  []fakeRecord
	maxPage  int // server-side cap on PageSize; 0 means 500
	inject   map[string][]injection
	requests []fakeRequest
}

type fakeRecord struct {
	domain, id, rr, typ, value string
	ttl                        int
}

// injection is one scripted failure for the next call of an action.
type injection struct {
	status int
	code   string
	hang   bool // block until the client gives up
	drop   bool // close the connection without a response
}

type fakeRequest struct {
	action string
	params url.Values
	keyID  string // AccessKeyId from the Authorization header
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t, nextID: 1000, inject: map[string][]injection{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// host is the endpoint to put in openapi.Config (no scheme).
func (f *fakeAPI) host() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func (f *fakeAPI) setMaxPage(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maxPage = n
}

// seed adds records of type typ at rr in domain, one per value.
func (f *fakeAPI) seed(domain, rr, typ string, values ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range values {
		f.addLocked(domain, rr, typ, v, 600)
	}
}

func (f *fakeAPI) seedTXT(domain, rr string, values ...string) { f.seed(domain, rr, "TXT", values...) }

func (f *fakeAPI) addLocked(domain, rr, typ, value string, ttl int) string {
	f.nextID++
	id := strconv.Itoa(f.nextID)
	f.records = append(f.records, fakeRecord{domain: strings.ToLower(domain), id: id, rr: rr, typ: typ, value: value, ttl: ttl})
	return id
}

// txtValues returns the sorted TXT values at rr in domain (rr compared case-insensitively).
func (f *fakeAPI) txtValues(domain, rr string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, r := range f.records {
		if r.domain == strings.ToLower(domain) && strings.EqualFold(r.rr, rr) && r.typ == "TXT" {
			out = append(out, r.value)
		}
	}
	slices.Sort(out)
	return out
}

// all returns a copy of every record.
func (f *fakeAPI) all() []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.records)
}

// fail makes the next call of action answer with status and provider error code.
func (f *fakeAPI) fail(action string, status int, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inject[action] = append(f.inject[action], injection{status: status, code: code})
}

// hang makes the next call of action block until the client gives up.
func (f *fakeAPI) hang(action string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inject[action] = append(f.inject[action], injection{hang: true})
}

// drop makes the next n calls of action close the connection without answering.
func (f *fakeAPI) drop(action string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for range n {
		f.inject[action] = append(f.inject[action], injection{drop: true})
	}
}

// calls returns every recorded request for action ("" means all).
func (f *fakeAPI) calls(action string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeRequest
	for _, r := range f.requests {
		if action == "" || r.action == action {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeErr(w, http.StatusBadRequest, "InvalidParameter")
		return
	}
	action := r.Header.Get("x-acs-action")
	auth := r.Header.Get("Authorization")
	keyID, ok := strings.CutPrefix(auth, "ACS3-HMAC-SHA256 Credential=")
	keyID, _, _ = strings.Cut(keyID, ",")
	if !ok || keyID == "" || r.Header.Get("x-acs-version") != "2015-01-09" || action == "" {
		writeErr(w, http.StatusBadRequest, "IncompleteSignature")
		return
	}

	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{action: action, params: r.Form, keyID: keyID})
	var inj *injection
	if q := f.inject[action]; len(q) > 0 {
		inj, f.inject[action] = &q[0], q[1:]
	}
	f.mu.Unlock()

	if inj != nil {
		if inj.hang {
			<-r.Context().Done()
			return
		}
		if inj.drop {
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		writeErr(w, inj.status, inj.code)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	switch action {
	case "DescribeDomainRecords":
		f.describeLocked(w, r.Form)
	case "AddDomainRecord":
		f.addRecordLocked(w, r.Form)
	case "DeleteDomainRecord":
		f.deleteLocked(w, r.Form)
	default:
		writeErr(w, http.StatusBadRequest, "InvalidAction.NotFound")
	}
}

// describeLocked models DescribeDomainRecords. With SearchMode LIKE or EXACT the API
// ignores TypeKeyWord (documented), so this fake returns every type; KeyWord in EXACT mode
// matches the RR or the value, so callers must filter on the client.
func (f *fakeAPI) describeLocked(w http.ResponseWriter, p url.Values) {
	domain := strings.ToLower(p.Get("DomainName"))
	if domain == "" {
		writeErr(w, http.StatusBadRequest, "MissingDomainName")
		return
	}
	size := intParam(p, "PageSize", 20)
	page := intParam(p, "PageNumber", 1)
	maxPage := f.maxPage
	if maxPage == 0 {
		maxPage = 500
	}
	if size < 1 || size > 500 || page < 1 {
		writeErr(w, http.StatusBadRequest, "InvalidParameter")
		return
	}
	size = min(size, maxPage)
	kw, mode := p.Get("KeyWord"), p.Get("SearchMode")
	var match []fakeRecord
	for _, r := range f.records {
		if r.domain != domain {
			continue
		}
		if kw != "" && mode == "EXACT" && !strings.EqualFold(r.rr, kw) && r.value != kw {
			continue
		}
		match = append(match, r)
	}
	type rec struct {
		RecordId, RR, Type, Value, DomainName string
		TTL                                   int
	}
	out := []rec{}
	for i := (page - 1) * size; i < len(match) && i < page*size; i++ {
		r := match[i]
		out = append(out, rec{RecordId: r.id, RR: r.rr, Type: r.typ, Value: r.value, DomainName: r.domain, TTL: r.ttl})
	}
	writeJSON(w, map[string]any{
		"RequestId": "req-describe", "TotalCount": len(match), "PageNumber": page, "PageSize": size,
		"DomainRecords": map[string]any{"Record": out},
	})
}

func (f *fakeAPI) addRecordLocked(w http.ResponseWriter, p url.Values) {
	domain, rr, typ, value := strings.ToLower(p.Get("DomainName")), p.Get("RR"), p.Get("Type"), p.Get("Value")
	if domain == "" || rr == "" || typ == "" || value == "" {
		writeErr(w, http.StatusBadRequest, "Record.empty")
		return
	}
	for _, r := range f.records {
		if r.domain == domain && strings.EqualFold(r.rr, rr) && r.typ == typ && r.value == value {
			writeErr(w, http.StatusBadRequest, "DomainRecordDuplicate")
			return
		}
	}
	id := f.addLocked(domain, rr, typ, value, intParam(p, "TTL", 600))
	writeJSON(w, map[string]any{"RequestId": "req-add", "RecordId": id})
}

func (f *fakeAPI) deleteLocked(w http.ResponseWriter, p url.Values) {
	id := p.Get("RecordId")
	i := slices.IndexFunc(f.records, func(r fakeRecord) bool { return r.id == id })
	if i < 0 {
		writeErr(w, http.StatusBadRequest, "DomainRecordNotBelongToUser")
		return
	}
	f.records = slices.Delete(f.records, i, i+1)
	writeJSON(w, map[string]any{"RequestId": "req-delete", "RecordId": id})
}

func intParam(p url.Values, k string, def int) int {
	v := p.Get(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1
	}
	return n
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"RequestId":"req-err","Code":%q,"Message":"fake %s"}`, code, code)
}
