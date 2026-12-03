// SPDX-License-Identifier: MIT

package volcengine

import (
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	cmacme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	restclient "k8s.io/client-go/rest"
)

const (
	testNS     = "cert-manager"
	apexFQDN   = "_acme-challenge.example.com."
	testConfig = `{"accessKeyIdRef":{"name":"volcengine-dns","key":"access-key-id"},` +
		`"secretAccessKeyRef":{"name":"volcengine-dns","key":"secret-access-key"}}`
)

// testSolver returns a Solver reading the test Secret from a fake clientset and talking
// to api with a fast retry policy. logs, when non-nil, receives debug-level logs.
func testSolver(t *testing.T, api *fakeAPI, logs io.Writer) *Solver {
	t.Helper()
	srv := api.start(t)
	s := NewSolver()
	s.kube = fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "volcengine-dns", Namespace: testNS},
		Data:       map[string][]byte{"access-key-id": []byte(testAK + "\n"), "secret-access-key": []byte(testSK)},
	})
	s.patch = func(c *caller, st *store) {
		c.host, c.hc = srv.Listener.Addr().String(), srv.Client()
		st.policy = fastPolicy
	}
	if logs != nil {
		s.log, s.logLevel = newLogger(logs)
		s.logLevel.Set(slog.LevelDebug)
	}
	return s
}

func challenge(fqdn, key string) *cmacme.ChallengeRequest {
	return &cmacme.ChallengeRequest{
		ResolvedFQDN: fqdn, ResolvedZone: testZone, Key: key, ResourceNamespace: testNS,
		Config: &extapi.JSON{Raw: []byte(testConfig)},
	}
}

// values returns the sorted TXT values the fake holds at host.
func (f *fakeAPI) values(host string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.records {
		if r.host == host && r.typ == "TXT" {
			out = append(out, r.value)
		}
	}
	slices.Sort(out)
	return out
}

func TestSolver_NameLogLevelBudget(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	if s.Name() != "volcengine" {
		t.Errorf("Name() = %q, want volcengine", s.Name())
	}
	if s.budget != 45*time.Second {
		t.Errorf("budget = %v, want 45s", s.budget)
	}
	for _, l := range []string{"debug", "info", "warn", "error"} {
		if err := s.SetLogLevel(l); err != nil {
			t.Errorf("SetLogLevel(%s) = %v", l, err)
		}
	}
	if err := s.SetLogLevel("loud"); err == nil {
		t.Error("SetLogLevel(loud) = nil, want error")
	}
}

func TestSolver_InitializeBuildsKubeClient(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	if err := s.Initialize(&restclient.Config{Host: "https://127.0.0.1:0"}, nil); err != nil || s.kube == nil {
		t.Fatalf("Initialize = %v, kube set = %v", err, s.kube != nil)
	}
	if err := s.Initialize(&restclient.Config{Host: "https://127.0.0.1:0", QPS: 1, Burst: -1}, nil); err == nil {
		t.Error("Initialize with an invalid rate limit = nil, want error")
	}
}

func TestSolver_PresentAndCleanUp(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(2, "example.com")
	s := testSolver(t, api, nil)
	for range 2 { // the second Present finds the record and creates nothing
		if err := s.Present(challenge(testName, "token")); err != nil {
			t.Fatalf("Present: %v", err)
		}
	}
	if got := api.values(testHost); !slices.Equal(got, []string{"token"}) {
		t.Errorf("after Present: TXT values = %q, want [token]", got)
	}
	if n := api.count("CreateRecord"); n != 1 {
		t.Errorf("CreateRecord calls = %d, want 1", n)
	}
	for range 2 {
		if err := s.CleanUp(challenge(testName, "token")); err != nil {
			t.Fatalf("CleanUp: %v", err)
		}
	}
	if got := api.values(testHost); len(got) != 0 {
		t.Errorf("after CleanUp: TXT values = %q, want none", got)
	}
}

// A certificate for example.com and *.example.com presents two values at the same name.
func TestSolver_WildcardAndApexTwoValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(2, "example.com")
	s := testSolver(t, api, nil)
	for _, v := range []string{"apex", "wild"} {
		if err := s.Present(challenge(apexFQDN, v)); err != nil {
			t.Fatalf("Present(%s): %v", v, err)
		}
	}
	if got := api.values("_acme-challenge"); !slices.Equal(got, []string{"apex", "wild"}) {
		t.Fatalf("TXT values = %q, want [apex wild]", got)
	}
	if err := s.CleanUp(challenge(apexFQDN, "apex")); err != nil {
		t.Fatalf("CleanUp(apex): %v", err)
	}
	if got := api.values("_acme-challenge"); !slices.Equal(got, []string{"wild"}) {
		t.Errorf("after CleanUp(apex): TXT values = %q, want [wild]", got)
	}
	if err := s.CleanUp(challenge(apexFQDN, "wild")); err != nil {
		t.Fatalf("CleanUp(wild): %v", err)
	}
	if got := api.values("_acme-challenge"); len(got) != 0 {
		t.Errorf("after both CleanUps: TXT values = %q, want none", got)
	}
}

func TestSolver_ConfigAndSecretErrors(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(2, "example.com")
	s := testSolver(t, api, nil)
	for _, tc := range []struct{ raw, want string }{
		{`{"accessKeyIdRef":{"name":"volcengine-dns","key":"nope"},` +
			`"secretAccessKeyRef":{"name":"volcengine-dns","key":"secret-access-key"}}`, "accessKeyIdRef: load secret"},
		{`{"accessKeyIdRef":{"name":"volcengine-dns","key":"access-key-id"},` +
			`"secretAccessKeyRef":{"name":"absent","key":"secret-access-key"}}`, "secretAccessKeyRef: load secret"},
		{`{"accessKeyRef":{}}`, "decode config"},
	} {
		ch := challenge(testName, "v")
		ch.Config = &extapi.JSON{Raw: []byte(tc.raw)}
		for op, fn := range map[string]func(*cmacme.ChallengeRequest) error{"Present": s.Present, "CleanUp": s.CleanUp} {
			if err := fn(ch); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s error = %v, want it to contain %q", op, err, tc.want)
			}
		}
	}
	if n := len(api.requests); n != 0 {
		t.Errorf("API requests = %d, want 0", n)
	}
}

func TestSolver_APIErrorReturned(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(2, "example.com")
	api.fail("CreateRecord", fakeFault{status: 403, code: "AccessDenied", message: "denied"})
	if err := testSolver(t, api, nil).Present(challenge(testName, "v")); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("Present error = %v, want AccessDenied", err)
	}
}

// Success Criterion 5.
func TestSolver_HangingAPIFailsWithinBudget(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(2, "example.com")
	api.fail("ListZones", fakeFault{hang: true})
	s := testSolver(t, api, nil)
	s.budget = 300 * time.Millisecond
	for op, fn := range map[string]func(*cmacme.ChallengeRequest) error{"Present": s.Present, "CleanUp": s.CleanUp} {
		start := time.Now()
		err := fn(challenge(testName, "v"))
		if took := time.Since(start); err == nil || took > 3*time.Second {
			t.Errorf("%s = %v after %v, want an error within the budget", op, err, took)
		}
	}
}

// Success Criterion 6: debug logs and returned errors, on success and failure paths.
func TestSolver_NeverLogsCredentialsOrValue(t *testing.T) {
	t.Parallel()
	const value = "private-challenge-value"
	api := newFakeAPI(2, "example.com")
	logs := &syncBuffer{}
	s := testSolver(t, api, logs)
	errs := []error{s.Present(challenge(testName, value)), s.CleanUp(challenge(testName, value))}
	api.fail("CreateRecord", fakeFault{status: 403, code: "AccessDenied", message: "denied for value " + value})
	api.fail("DeleteRecord", fakeFault{status: 403, code: "AccessDenied", message: "denied"})
	errs = append(errs, s.Present(challenge(testName, value)))
	api.mu.Lock()
	api.records["seeded"] = fakeRecord{id: "seeded", zid: 1000, host: testHost, typ: "TXT", value: value}
	api.mu.Unlock()
	errs = append(errs, s.CleanUp(challenge(testName, value)))
	if errs[0] != nil || errs[1] != nil || errs[2] == nil || errs[3] == nil {
		t.Fatalf("errors = %v, want nil, nil, error, error", errs)
	}
	text := logs.String()
	for _, err := range errs[2:] {
		text += err.Error()
	}
	for _, want := range []string{testName, "request_id"} {
		if !strings.Contains(text, want) {
			t.Errorf("logs lack %q:\n%s", want, text)
		}
	}
	for _, secret := range []string{testAK, testSK, value} {
		if strings.Contains(text, secret) {
			t.Errorf("logs or errors contain %q:\n%s", secret, text)
		}
	}
}
