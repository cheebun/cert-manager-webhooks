// SPDX-License-Identifier: MIT

package dnspod

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	corev1 "k8s.io/api/core/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

const (
	testNS        = "cert-manager"
	testSecretID  = "AKIDfakeSecretId0001"
	testSecretKey = "fakeSecretKeyValue0001"
	testConfig    = `{"secretIdRef":{"name":"dnspod-secret","key":"secretId"},` +
		`"secretKeyRef":{"name":"dnspod-secret","key":"secretKey"}}`
)

// fastPolicy keeps retry tests quick; the classification is what is under test.
var fastPolicy = webhook.Policy{Attempts: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}

func dnspodSecret(id, key string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "dnspod-secret", Namespace: testNS},
		Data:       map[string][]byte{"secretId": []byte(id), "secretKey": []byte(key)},
	}
}

// solverFor returns a Solver pointed at api, with a Secret in testNS and debug logs
// captured in the returned buffer.
func solverFor(t *testing.T, api *fakeAPI) (*Solver, *bytes.Buffer) {
	t.Helper()
	s := NewSolver()
	logs := &bytes.Buffer{}
	s.log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.kube = fake.NewClientset(dnspodSecret(testSecretID, testSecretKey))
	s.endpoint, s.scheme = api.host(), "HTTP"
	s.policy = fastPolicy
	return s, logs
}

func challenge(fqdn, zone, key string) *v1alpha1.ChallengeRequest {
	return &v1alpha1.ChallengeRequest{
		ResolvedFQDN:      fqdn,
		ResolvedZone:      zone,
		Key:               key,
		ResourceNamespace: testNS,
		Config:            &extapi.JSON{Raw: []byte(testConfig)},
	}
}

func assertValues(t *testing.T, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("TXT values = %q, want %q", got, want)
	}
}

// Behaviours carried over from the deleted record_test.go (old createTxtRecord and
// ensureTxtRecordsDeleted tests), now driven through the public Solver.

func TestSolver_PresentCreatesWhenNoRecords(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t) // empty zone: DescribeRecordList answers ResourceNotFound.NoDataOfRecord
	s, _ := solverFor(t, api)

	if err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "value-a")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge"), "value-a")
	got := api.calls("CreateRecord")
	if len(got) != 1 {
		t.Fatalf("CreateRecord calls = %d, want 1", len(got))
	}
	b := got[0].Body
	if b.RecordType != "TXT" || b.RecordLine != "默认" || b.TTL == nil || *b.TTL != 600 {
		t.Fatalf("CreateRecord body = %+v, want TXT, line 默认, ttl 600", b)
	}
}

func TestSolver_PresentSkipsExistingValue(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")
	s, _ := solverFor(t, api)

	if err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "value-a")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if n := len(api.calls("CreateRecord")); n != 0 {
		t.Fatalf("CreateRecord calls = %d, want 0", n)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge"), "value-a")
}

func TestSolver_PresentListErrorDoesNotCreate(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.inject("DescribeRecordList", fault{code: "UnauthorizedOperation"})
	s, _ := solverFor(t, api)

	if err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "value-a")); err == nil {
		t.Fatal("Present: want error, got nil")
	}
	if n := len(api.calls("CreateRecord")); n != 0 {
		t.Fatalf("CreateRecord calls = %d, want 0", n)
	}
}

func TestSolver_PresentCreateErrorReturned(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.inject("CreateRecord", fault{code: "LimitExceeded.RecordTtlLimit"})
	s, _ := solverFor(t, api)

	err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "value-a"))
	if err == nil || !strings.Contains(err.Error(), "LimitExceeded.RecordTtlLimit") {
		t.Fatalf("Present error = %v, want LimitExceeded.RecordTtlLimit", err)
	}
}

func TestSolver_CleanUpNoRecords(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)

	if err := s.CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "value-a")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if n := len(api.calls("DeleteRecord")); n != 0 {
		t.Fatalf("DeleteRecord calls = %d, want 0", n)
	}
}

func TestSolver_CleanUpIgnoresOtherNamesAndTypes(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.ignoreFilters = true // a server that ignores Subdomain/RecordType must not cause deletes
	api.seedTXT("example.com", "_other-subdomain", "value-a")
	api.seed(fakeRecord{Domain: "example.com", Name: "_acme-challenge", Type: "CNAME", Value: "value-a"})
	api.seedTXT("example.com", "_acme-challenge.sub", "value-a")
	s, _ := solverFor(t, api)

	if err := s.CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "value-a")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if n := len(api.calls("DeleteRecord")); n != 0 {
		t.Fatalf("DeleteRecord calls = %d, want 0; records %+v", n, api.allRecords())
	}
}

func TestSolver_CleanUpDeleteErrorReturned(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")
	api.inject("DeleteRecord", fault{code: "OperationDenied.DomainOwnerAllowedOnly"})
	s, _ := solverFor(t, api)

	err := s.CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "value-a"))
	if err == nil || !strings.Contains(err.Error(), "OperationDenied.DomainOwnerAllowedOnly") {
		t.Fatalf("CleanUp error = %v, want OperationDenied.DomainOwnerAllowedOnly", err)
	}
}

// New behaviours.

func TestSolver_Name(t *testing.T) {
	t.Parallel()
	if got := NewSolver().Name(); got != "dnspod" {
		t.Fatalf("Name() = %q, want dnspod", got)
	}
}

func TestSolver_SetLogLevel(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	for _, lv := range []string{"debug", "info", "warn", "error"} {
		if err := s.SetLogLevel(lv); err != nil {
			t.Fatalf("SetLogLevel(%q): %v", lv, err)
		}
	}
	if err := s.SetLogLevel("loud"); err == nil {
		t.Fatal("SetLogLevel(loud): want error")
	}
}

func TestSolver_ConfigAndSecretErrors(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)

	bad := challenge("_acme-challenge.example.com.", "example.com.", "value-a")
	bad.Config = &extapi.JSON{Raw: []byte(`{"secretKeyRef":{"name":"dnspod-secret","key":"secretKey"}}`)}
	if err := s.Present(bad); err == nil || !strings.Contains(err.Error(), "secretIdRef") {
		t.Fatalf("Present with missing secretIdRef: err = %v", err)
	}

	missing := challenge("_acme-challenge.example.com.", "example.com.", "value-a")
	missing.Config = &extapi.JSON{Raw: []byte(`{"secretIdRef":{"name":"dnspod-secret","key":"secretId"},` +
		`"secretKeyRef":{"name":"nope","key":"secretKey"}}`)}
	if err := s.CleanUp(missing); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("CleanUp with missing Secret: err = %v", err)
	}
	if err := s.Present(nil); err == nil {
		t.Fatal("Present(nil): want error")
	}
	if n := len(api.calls("")); n != 0 {
		t.Fatalf("API calls = %d, want 0", n)
	}
}

func TestSolver_Initialize(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	if err := s.Initialize(&rest.Config{Host: "https://127.0.0.1:1"}, nil); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if s.kube == nil {
		t.Fatal("Initialize did not set the kubernetes client")
	}
	if err := s.Initialize(&rest.Config{Host: "::bad"}, nil); err == nil {
		t.Fatal("Initialize with bad host: want error")
	}
}

// Regression, deu cluster 2026-12-18: the apex and wildcard challenges share
// _acme-challenge.<name>. The second value was added 1 s after the first was deleted, Let's
// Encrypt still saw the first (cached for the 600 s TTL) and failed the authorization with
// "Incorrect TXT record". Present must not add a value at a name cleaned up within the TTL.
func TestSolver_PresentWaitsOutTTLAfterCleanUpOnSameName(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)
	now := time.Date(2026, 12, 18, 4, 52, 47, 0, time.UTC)
	s.cooldown = webhook.NewCooldown(func() time.Time { return now })
	apex := challenge("_acme-challenge.upg.example.com.", "example.com.", "value-apex")
	wild := challenge("_acme-challenge.upg.example.com.", "example.com.", "value-wildcard")

	if err := s.Present(apex); err != nil {
		t.Fatalf("Present apex: %v", err)
	}
	if err := s.CleanUp(apex); err != nil {
		t.Fatalf("CleanUp apex: %v", err)
	}
	now = now.Add(time.Second)
	if err := s.Present(wild); err == nil {
		t.Fatal("Present wildcard 1 s after CleanUp on the same name: want error, got nil")
	}
	if n := len(api.calls("CreateRecord")); n != 1 {
		t.Fatalf("CreateRecord calls = %d, want 1 (apex only)", n)
	}
	if err := s.Present(challenge("_acme-challenge.other.example.com.", "example.com.", "value-other")); err != nil {
		t.Fatalf("Present on another name must not wait: %v", err)
	}

	now = now.Add(599 * time.Second) // 600 s after CleanUp: the default TTL has passed
	if err := s.Present(wild); err != nil {
		t.Fatalf("Present wildcard after the TTL: %v", err)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge.upg"), "value-wildcard")
}

func TestSolver_CleanUpCooldownUsesConfiguredTTL(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	s.cooldown = webhook.NewCooldown(func() time.Time { return now })
	ch := func(key string) *v1alpha1.ChallengeRequest {
		c := challenge("_acme-challenge.example.com.", "example.com.", key)
		c.Config = &extapi.JSON{Raw: []byte(strings.TrimSuffix(testConfig, "}") + `,"ttl":120}`)}
		return c
	}

	if err := s.Present(ch("value-a")); err != nil {
		t.Fatalf("Present a: %v", err)
	}
	if err := s.CleanUp(ch("value-a")); err != nil {
		t.Fatalf("CleanUp a: %v", err)
	}
	now = now.Add(119 * time.Second)
	if err := s.Present(ch("value-b")); err == nil {
		t.Fatal("Present b 119 s after CleanUp with ttl 120: want error, got nil")
	}
	now = now.Add(time.Second)
	if err := s.Present(ch("value-b")); err != nil {
		t.Fatalf("Present b 120 s after CleanUp with ttl 120: %v", err)
	}
}
