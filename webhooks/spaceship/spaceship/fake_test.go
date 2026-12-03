// SPDX-License-Identifier: MIT

package spaceship

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cmacme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	corev1 "k8s.io/api/core/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	testKey    = "test-api-key-AKIA0001"
	testSecret = "test-api-secret-0002"
	testNS     = "cert-manager"
	testZone   = "example.com"
	// testConfig is the config shape documented in charts/spaceship-webhook/values.yaml.
	testConfig = `{"apiKeyRef":{"name":"spaceship-credentials","key":"api-key"},` +
		`"apiSecretRef":{"name":"spaceship-credentials","key":"api-secret"}}`
)

// testPolicy retries like DefaultPolicy but without the wait.
var testPolicy = webhook.Policy{Attempts: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}

// fakeRecord is one resource record in the fake zone. Data is the type's value field:
// address (A), cname (CNAME), exchange (MX), value (TXT and anything else).
type fakeRecord struct {
	Type, Name, Data string
	TTL              int
}

func txt(name, value string) fakeRecord {
	return fakeRecord{Type: "TXT", Name: name, Data: value, TTL: 60}
}

func dataField(typ string) string {
	switch strings.ToUpper(typ) {
	case "A", "AAAA":
		return "address"
	case "CNAME":
		return "cname"
	case "MX":
		return "exchange"
	}
	return "value"
}

func (r fakeRecord) item() map[string]any {
	m := map[string]any{"type": r.Type, "name": r.Name, "ttl": r.TTL, "group": map[string]string{"type": "custom"}}
	m[dataField(r.Type)] = r.Data
	if r.Type == "MX" {
		m["preference"] = 10
	}
	return m
}

func recordFrom(item map[string]any) fakeRecord {
	s := func(k string) string { v, _ := item[k].(string); return v }
	ttl, _ := item["ttl"].(float64)
	return fakeRecord{Type: s("type"), Name: s("name"), Data: s(dataField(s("type"))), TTL: int(ttl)}
}

// same matches records the way the API documents: case-insensitive, except TXT data.
func (r fakeRecord) same(o fakeRecord) bool {
	data := strings.EqualFold(r.Data, o.Data)
	if strings.EqualFold(r.Type, "TXT") {
		data = r.Data == o.Data
	}
	return strings.EqualFold(r.Type, o.Type) && strings.EqualFold(r.Name, o.Name) && data
}

type loggedRequest struct {
	Method, ContentType string
	Query               url.Values
	Body                string
}

type fault struct {
	method        string
	status, times int
}

// fakeAPI is an httptest fake of the Spaceship DNS records API (GET, PUT, DELETE on
// /v1/dns/records/{domain}). Like the real API it has no name or type filter: unknown
// query parameters are ignored and GET returns the whole zone, any type (S1 mode (i)).
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	zones       map[string][]fakeRecord
	pageSize    int  // most items one GET returns; the API documents 100
	requireSkip bool // S2 mode (ii): reject a GET without skip with 422
	faults      []fault
	log         []loggedRequest
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t, zones: map[string][]fakeRecord{testZone: nil}, pageSize: 100}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) seed(recs ...fakeRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zones[testZone] = append(f.zones[testZone], recs...)
}

// fail makes the next times requests with method answer status without acting.
func (f *fakeAPI) fail(method string, status, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, fault{method, status, times})
}

func (f *fakeAPI) records() []fakeRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.zones[testZone])
}

// txtValues returns the TXT values at name, in zone order.
func (f *fakeAPI) txtValues(name string) []string {
	var out []string
	for _, r := range f.records() {
		if r.Type == "TXT" && strings.EqualFold(r.Name, name) {
			out = append(out, r.Data)
		}
	}
	return out
}

func (f *fakeAPI) requests(method string) []loggedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []loggedRequest
	for _, r := range f.log {
		if r.Method == method {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeAPI) client() *client {
	return newClient(f.srv.Client(), f.srv.URL, testKey, testSecret)
}

func (f *fakeAPI) store() *store { return newStore(f.client(), testPolicy) }

// solver returns a Solver wired to the fake, a fake clientset holding the credentials
// Secret, and a debug log written to logs.
func (f *fakeAPI) solver(logs *bytes.Buffer) *Solver {
	s := NewSolver()
	s.kube = fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "spaceship-credentials", Namespace: testNS},
		Data:       map[string][]byte{"api-key": []byte(testKey + "\n"), "api-secret": []byte(testSecret)},
	})
	s.baseURL, s.httpClient, s.policy = f.srv.URL, f.srv.Client(), testPolicy
	if logs != nil {
		s.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return s
}

func challenge(fqdn, zone, key string) *cmacme.ChallengeRequest {
	return &cmacme.ChallengeRequest{
		ResolvedFQDN: fqdn, ResolvedZone: zone, Key: key, ResourceNamespace: testNS,
		Config: &extapi.JSON{Raw: []byte(testConfig)},
	}
}

func problem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("spaceship-error-code", "application.fake")
	w.Header().Set("spaceship-operation-id", "0123456789abcdef")
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": detail})
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, loggedRequest{r.Method, r.Header.Get("Content-Type"), r.URL.Query(), string(body)})
	if r.Header.Get("X-API-Key") != testKey || r.Header.Get("X-API-Secret") != testSecret {
		problem(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	for i, fl := range f.faults {
		if fl.method == r.Method && fl.times > 0 {
			f.faults[i].times--
			if fl.status < 300 {
				w.WriteHeader(fl.status)
			} else {
				problem(w, fl.status, "injected failure")
			}
			return
		}
	}
	domain, _ := strings.CutPrefix(r.URL.Path, "/v1/dns/records/")
	recs, ok := f.zones[strings.ToLower(domain)]
	if !ok {
		problem(w, http.StatusNotFound, "domain not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.get(w, r.URL.Query(), recs)
	case http.MethodPut:
		f.put(w, body, domain)
	case http.MethodDelete:
		f.del(w, body, domain)
	default:
		problem(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (f *fakeAPI) get(w http.ResponseWriter, q url.Values, recs []fakeRecord) {
	take, err := strconv.Atoi(q.Get("take"))
	if err != nil || take < 1 || take > 500 {
		problem(w, http.StatusUnprocessableEntity, "take must be 1..500")
		return
	}
	skip := 0
	if s := q.Get("skip"); s != "" {
		if skip, err = strconv.Atoi(s); err != nil || skip < 0 {
			problem(w, http.StatusUnprocessableEntity, "skip must be >= 0")
			return
		}
	} else if f.requireSkip {
		problem(w, http.StatusUnprocessableEntity, "skip is required")
		return
	}
	items := []map[string]any{}
	for i := skip; i < len(recs) && len(items) < min(take, f.pageSize); i++ {
		items = append(items, recs[i].item())
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(recs)})
}

// put adds records or, for a record that already exists, updates its TTL.
func (f *fakeAPI) put(w http.ResponseWriter, body []byte, domain string) {
	var req struct {
		Force *bool            `json:"force"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &req); err != nil || len(req.Items) < 1 || len(req.Items) > 500 {
		problem(w, http.StatusUnprocessableEntity, "invalid body")
		return
	}
	for _, it := range req.Items {
		rec := recordFrom(it)
		if rec.Type == "" || rec.Name == "" || rec.Data == "" || strings.HasSuffix(rec.Name, ".") {
			problem(w, http.StatusUnprocessableEntity, "invalid item")
			return
		}
		if i := slices.IndexFunc(f.zones[domain], rec.same); i >= 0 {
			f.zones[domain][i].TTL = rec.TTL
			continue
		}
		f.zones[domain] = append(f.zones[domain], rec)
	}
	w.WriteHeader(http.StatusNoContent)
}

// del removes every listed record that exists; unknown items are ignored.
func (f *fakeAPI) del(w http.ResponseWriter, body []byte, domain string) {
	var items []map[string]any
	if err := json.Unmarshal(body, &items); err != nil || len(items) < 1 || len(items) > 500 {
		problem(w, http.StatusUnprocessableEntity, "invalid body")
		return
	}
	for _, it := range items {
		rec := recordFrom(it)
		f.zones[domain] = slices.DeleteFunc(f.zones[domain], rec.same)
	}
	w.WriteHeader(http.StatusNoContent)
}
