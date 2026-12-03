// SPDX-License-Identifier: MIT

package dnspod

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeRecord is one record held by fakeAPI.
type fakeRecord struct {
	ID                              uint64
	Domain, Name, Type, Value, Line string
	TTL                             uint64
}

// fault is an injected failure for one action.
type fault struct {
	code   string // DNSPod error code in a 200 response
	status int    // non-200 HTTP status (takes precedence over code)
	hang   bool   // block until the client gives up
	raw    string // 200 response with this body
	times  int    // how many requests fail; 0 means every request
}

// fakeRequest is one request as the fake received it.
type fakeRequest struct {
	Action, Auth string
	Body         fakeBody
}

// fakeBody holds the request fields the three actions use. Subdomain also catches
// CreateRecord's "SubDomain": encoding/json matches keys case-insensitively.
type fakeBody struct {
	Domain, Subdomain, RecordType, RecordLine, Value string
	Offset, Limit, TTL, RecordId                     *uint64 //nolint:revive // DNSPod's field name
}

// fakeAPI is an httptest fake of the DNSPod 2021-03-23 API: DescribeRecordList (with
// Offset/Limit paging), CreateRecord and DeleteRecord. It checks that requests are
// TC3-signed but does not verify signatures.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu            sync.Mutex
	records       []fakeRecord
	nextID        uint64
	pageSize      int  // most records one DescribeRecordList returns; default 3000
	ignoreFilters bool // return every record of the domain, any name and type
	faults        map[string]*fault
	requests      []fakeRequest
}

const fakeMaxLimit = 3000

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t, nextID: 100, pageSize: fakeMaxLimit, faults: map[string]*fault{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// host is the endpoint the SDK is pointed at.
func (f *fakeAPI) host() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func (f *fakeAPI) inject(action string, ft fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults[action] = &ft
}

func (f *fakeAPI) setPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

func (f *fakeAPI) seed(r fakeRecord) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	r.ID = f.nextID
	if r.Line == "" {
		r.Line = "默认"
	}
	f.records = append(f.records, r)
	return r.ID
}

func (f *fakeAPI) seedTXT(domain, name string, values ...string) {
	for _, v := range values {
		f.seed(fakeRecord{Domain: domain, Name: name, Type: "TXT", Value: v, TTL: 600})
	}
}

// txtValues returns the sorted TXT values at name in domain.
func (f *fakeAPI) txtValues(domain, name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.records {
		if r.Domain == domain && strings.EqualFold(r.Name, name) && r.Type == "TXT" {
			out = append(out, r.Value)
		}
	}
	slices.Sort(out)
	return out
}

func (f *fakeAPI) allRecords() []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.records)
}

// calls returns the requests received for action ("" for all).
func (f *fakeAPI) calls(action string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeRequest
	for _, r := range f.requests {
		if action == "" || r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	action := r.Header.Get("X-TC-Action")
	auth := r.Header.Get("Authorization")
	raw, _ := io.ReadAll(r.Body)
	var body fakeBody
	if err := json.Unmarshal(raw, &body); err != nil {
		writeErr(w, "InvalidParameter", "bad json")
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{Action: action, Auth: auth, Body: body})
	ft := f.faults[action]
	if ft != nil && ft.times > 0 {
		if ft.times--; ft.times == 0 {
			delete(f.faults, action)
		}
	}
	f.mu.Unlock()

	if !strings.HasPrefix(auth, "TC3-HMAC-SHA256 Credential=") || r.Header.Get("X-TC-Version") != "2021-03-23" ||
		r.Header.Get("X-TC-Timestamp") == "" {
		writeErr(w, "AuthFailure.SignatureFailure", "missing signature")
		return
	}
	if ft != nil {
		switch {
		case ft.hang:
			<-r.Context().Done()
			return
		case ft.raw != "":
			_, _ = io.WriteString(w, ft.raw)
			return
		case ft.status != 0:
			w.WriteHeader(ft.status)
			_, _ = io.WriteString(w, "gateway says no")
			return
		default:
			writeErr(w, ft.code, "injected")
			return
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	switch action {
	case "DescribeRecordList":
		f.list(w, body)
	case "CreateRecord":
		f.create(w, body)
	case "DeleteRecord":
		f.delete(w, body)
	default:
		writeErr(w, "InvalidAction", "action not supported by the fake: "+action)
	}
}

func (f *fakeAPI) list(w http.ResponseWriter, b fakeBody) {
	limit, offset := uint64(100), uint64(0)
	if b.Limit != nil {
		limit = *b.Limit
	}
	if b.Offset != nil {
		offset = *b.Offset
	}
	if limit > fakeMaxLimit {
		writeErr(w, "InvalidParameter", "Limit too large")
		return
	}
	var match []fakeRecord
	for _, r := range f.records {
		if r.Domain != b.Domain {
			continue
		}
		if !f.ignoreFilters && (b.Subdomain != "" && !strings.EqualFold(r.Name, b.Subdomain) ||
			b.RecordType != "" && r.Type != b.RecordType) {
			continue
		}
		match = append(match, r)
	}
	if len(match) == 0 {
		writeErr(w, "ResourceNotFound.NoDataOfRecord", "记录列表为空。")
		return
	}
	page := match[min(offset, uint64(len(match))):]
	page = page[:min(len(page), int(limit), f.pageSize)]
	items := make([]map[string]any, 0, len(page))
	for _, r := range page {
		items = append(items, map[string]any{"RecordId": r.ID, "Name": r.Name, "Type": r.Type, "Value": r.Value,
			"Line": r.Line, "TTL": r.TTL, "Status": "ENABLE"})
	}
	writeOK(w, map[string]any{
		"RecordCountInfo": map[string]any{"TotalCount": len(match), "ListCount": len(items), "SubdomainCount": 1},
		"RecordList":      items,
	})
}

func (f *fakeAPI) create(w http.ResponseWriter, b fakeBody) {
	if b.Domain == "" || b.Subdomain == "" || b.RecordType == "" || b.RecordLine == "" || b.Value == "" {
		writeErr(w, "MissingParameter", "missing parameter")
		return
	}
	for _, r := range f.records {
		if r.Domain == b.Domain && strings.EqualFold(r.Name, b.Subdomain) && r.Type == b.RecordType &&
			r.Line == b.RecordLine && r.Value == b.Value {
			writeErr(w, "InvalidParameter.DomainRecordExist", "记录已经存在，无需再次添加。")
			return
		}
	}
	ttl := uint64(600)
	if b.TTL != nil {
		ttl = *b.TTL
	}
	f.nextID++
	f.records = append(f.records, fakeRecord{ID: f.nextID, Domain: b.Domain, Name: b.Subdomain, Type: b.RecordType,
		Value: b.Value, Line: b.RecordLine, TTL: ttl})
	writeOK(w, map[string]any{"RecordId": f.nextID})
}

func (f *fakeAPI) delete(w http.ResponseWriter, b fakeBody) {
	if b.RecordId == nil {
		writeErr(w, "MissingParameter", "RecordId")
		return
	}
	i := slices.IndexFunc(f.records, func(r fakeRecord) bool { return r.Domain == b.Domain && r.ID == *b.RecordId })
	if i < 0 {
		writeErr(w, "InvalidParameter.RecordIdInvalid", "记录编号错误。")
		return
	}
	f.records = slices.Delete(f.records, i, i+1)
	writeOK(w, map[string]any{})
}

var fakeReqID int64
var fakeReqMu sync.Mutex

func requestID() string {
	fakeReqMu.Lock()
	defer fakeReqMu.Unlock()
	fakeReqID++
	return fmt.Sprintf("fake-req-%d", fakeReqID)
}

func writeOK(w http.ResponseWriter, resp map[string]any) {
	resp["RequestId"] = requestID()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"Response": resp})
}

func writeErr(w http.ResponseWriter, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{
		"Error": map[string]string{"Code": code, "Message": msg}, "RequestId": requestID()}})
}
