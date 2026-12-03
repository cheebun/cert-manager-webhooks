// SPDX-License-Identifier: MIT

package volcengine

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeFault is an injected failure for one action.
type fakeFault struct {
	status  int    // HTTP status; 0 means 400 when code is set, else 500
	code    string // Volcengine error code, may be empty
	message string
	hang    bool // block until the client gives up
	times   int  // fail this many requests, then succeed; 0 means always
}

type fakeRecord struct {
	id, host, typ, value string
	zid                  int64
	ttl                  int64
}

// fakeAPI is an in-memory Volcengine DNS OpenAPI for ListZones, ListRecords,
// CreateRecord and DeleteRecord. It checks that requests are signed and versioned, but
// not the signature itself.
type fakeAPI struct {
	mu       sync.Mutex
	pageSize int
	zones    map[string]int64 // zone name without trailing dot → ZID
	records  map[string]fakeRecord
	nextID   int
	faults   map[string]*fakeFault
	requests []string // action of every request that passed the auth checks
}

func newFakeAPI(pageSize int, zones ...string) *fakeAPI {
	f := &fakeAPI{pageSize: pageSize, zones: map[string]int64{}, records: map[string]fakeRecord{},
		faults: map[string]*fakeFault{}}
	for i, z := range zones {
		f.zones[z] = int64(1000 + i)
	}
	return f
}

// start serves f over TLS until the test ends.
func (f *fakeAPI) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeAPI) fail(action string, fault fakeFault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults[action] = &fault
}

func (f *fakeAPI) count(action string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, a := range f.requests {
		if a == action {
			n++
		}
	}
	return n
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	action := q.Get("Action")
	if r.Header.Get("Authorization") == "" || r.Header.Get("X-Date") == "" || q.Get("Version") != apiVersion {
		writeErr(w, action, http.StatusBadRequest, "MissingRequestInfo", "missing Authorization, X-Date or Version")
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, action)
	fault := f.faults[action]
	if fault != nil && fault.times > 0 {
		if fault.times--; fault.times == 0 {
			delete(f.faults, action)
		}
	}
	f.mu.Unlock()
	if fault != nil {
		if fault.hang {
			<-r.Context().Done()
			return
		}
		status := fault.status
		if status == 0 && fault.code != "" {
			status = http.StatusBadRequest
		} else if status == 0 {
			status = http.StatusInternalServerError
		}
		writeErr(w, action, status, fault.code, fault.message)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	switch action {
	case "ListZones":
		f.listZones(w, q)
	case "ListRecords":
		f.listRecords(w, q)
	case "CreateRecord":
		f.createRecord(w, r)
	case "DeleteRecord":
		f.deleteRecord(w, r)
	default:
		writeErr(w, action, http.StatusNotFound, "InvalidActionOrVersion", "unknown action "+action)
	}
}

func (f *fakeAPI) listZones(w http.ResponseWriter, q map[string][]string) {
	key := first(q["Key"])
	var zones []map[string]any
	for _, name := range slices.Sorted(maps.Keys(f.zones)) {
		if name == key || first(q["SearchMode"]) != "exact" && strings.Contains(name, key) {
			zones = append(zones, map[string]any{"ZID": f.zones[name], "ZoneName": name})
		}
	}
	writeOK(w, "ListZones", map[string]any{"Zones": zones, "Total": len(zones)})
}

func (f *fakeAPI) listRecords(w http.ResponseWriter, q map[string][]string) {
	zid, err := strconv.ParseInt(first(q["ZID"]), 10, 64)
	if err != nil {
		writeErr(w, "ListRecords", http.StatusBadRequest, "ErrParamInvalid", "validation fail: ZID")
		return
	}
	host, typ := first(q["Host"]), first(q["Type"])
	var match []fakeRecord
	for _, id := range slices.Sorted(maps.Keys(f.records)) {
		rec := f.records[id]
		if rec.zid == zid && (typ == "" || rec.typ == typ) &&
			(host == "" || rec.host == host || first(q["SearchMode"]) != "exact" && strings.Contains(rec.host, host)) {
			match = append(match, rec)
		}
	}
	page, size := atoiOr(first(q["PageNumber"]), 1), atoiOr(first(q["PageSize"]), 10)
	size = min(size, f.pageSize)
	lo, hi := min((page-1)*size, len(match)), min(page*size, len(match))
	recs := []map[string]any{}
	for _, r := range match[lo:hi] {
		recs = append(recs, map[string]any{"RecordID": r.id, "Host": r.host, "Type": r.typ, "Value": r.value, "TTL": r.ttl})
	}
	writeOK(w, "ListRecords", map[string]any{"Records": recs, "TotalCount": len(match), "PageNumber": page, "PageSize": size})
}

func (f *fakeAPI) createRecord(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ZID               int64
		Host, Type, Value string
		TTL               int64
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Host == "" || req.Type == "" || req.Value == "" {
		writeErr(w, "CreateRecord", http.StatusBadRequest, "ErrParsingParams", "parsing params error")
		return
	}
	if !slices.Contains(slices.Collect(maps.Values(f.zones)), req.ZID) {
		writeErr(w, "CreateRecord", http.StatusBadRequest, "ErrZoneNotFound", "zone not found")
		return
	}
	for _, rec := range f.records {
		if rec.zid == req.ZID && rec.host == req.Host && rec.typ == req.Type && rec.value == req.Value {
			writeErr(w, "CreateRecord", http.StatusConflict, codeDBDuplicated, "duplicated: "+req.Host)
			return
		}
	}
	f.nextID++
	id := strconv.Itoa(f.nextID)
	f.records[id] = fakeRecord{id: id, zid: req.ZID, host: req.Host, typ: req.Type, value: req.Value, ttl: req.TTL}
	writeOK(w, "CreateRecord", map[string]any{"RecordID": id, "Host": req.Host, "Type": req.Type, "Value": req.Value})
}

func (f *fakeAPI) deleteRecord(w http.ResponseWriter, r *http.Request) {
	var req struct{ RecordID string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RecordID == "" {
		writeErr(w, "DeleteRecord", http.StatusBadRequest, "ErrParsingParams", "parsing params error")
		return
	}
	if _, ok := f.records[req.RecordID]; !ok {
		writeErr(w, "DeleteRecord", http.StatusBadRequest, codeDBNotFound, "record not found :"+req.RecordID)
		return
	}
	delete(f.records, req.RecordID)
	writeOK(w, "DeleteRecord", nil)
}

func writeEnvelope(w http.ResponseWriter, status int, action string, errObj map[string]any, result any) {
	meta := map[string]any{"RequestId": "fake-" + action,
		"Action": action, "Version": apiVersion, "Service": "dns", "Region": defaultRegion}
	if errObj != nil {
		meta["Error"] = errObj
	}
	body := map[string]any{"ResponseMetadata": meta}
	if result != nil {
		body["Result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeOK(w http.ResponseWriter, action string, result any) {
	writeEnvelope(w, http.StatusOK, action, nil, result)
}

func writeErr(w http.ResponseWriter, action string, status int, code, msg string) {
	var errObj map[string]any
	if code != "" {
		errObj = map[string]any{"Code": code, "CodeN": 400000, "Message": msg}
	}
	writeEnvelope(w, status, action, errObj, nil)
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return def
}
