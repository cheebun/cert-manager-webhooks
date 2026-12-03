// SPDX-License-Identifier: MIT

package spaceship

import (
	"bytes"
	"net/http"
	"slices"
	"strings"
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	restclient "k8s.io/client-go/rest"
)

func TestSolver_NameAndLogLevel(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	if s.Name() != "spaceship" {
		t.Errorf("Name() = %q, want spaceship", s.Name())
	}
	if err := s.SetLogLevel("debug"); err != nil {
		t.Errorf("SetLogLevel(debug) = %v", err)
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

func TestSolver_PresentAddsBesideOtherValue(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("_acme-challenge", "old-token"))
	if err := api.solver(nil).Present(challenge(challengeFQDN, "example.com.", "new-token")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if got := api.txtValues("_acme-challenge"); !slices.Equal(got, []string{"old-token", "new-token"}) {
		t.Errorf("TXT values = %q, want [old-token new-token]", got)
	}
}

func TestSolver_ListErrorSendsNoWrite(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("_acme-challenge", "v"))
	api.fail(http.MethodGet, http.StatusBadRequest, 2)
	s := api.solver(nil)
	if err := s.Present(challenge(challengeFQDN, "example.com.", "w")); err == nil {
		t.Error("Present with a failing list = nil, want error")
	}
	if err := s.CleanUp(challenge(challengeFQDN, "example.com.", "v")); err == nil {
		t.Error("CleanUp with a failing list = nil, want error")
	}
	if p, d := len(api.requests(http.MethodPut)), len(api.requests(http.MethodDelete)); p+d != 0 {
		t.Errorf("PUTs, DELETEs = %d, %d, want 0, 0", p, d)
	}
}

func TestSolver_CleanUpDeleteErrorReturned(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("_acme-challenge", "v"))
	api.fail(http.MethodDelete, http.StatusForbidden, 1)
	if err := api.solver(nil).CleanUp(challenge(challengeFQDN, "example.com.", "v")); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("CleanUp error = %v, want HTTP 403", err)
	}
}

func TestSolver_CleanUpNothingToDelete(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("_acme-challenge", "other"))
	s := api.solver(nil)
	if err := s.CleanUp(challenge(challengeFQDN, "example.com.", "v")); err != nil {
		t.Errorf("CleanUp with no match = %v, want nil", err)
	}
	if err := s.CleanUp(challenge("_acme-challenge.missing.org.", "missing.org.", "v")); err != nil {
		t.Errorf("CleanUp in an unknown zone = %v, want nil", err)
	}
	if n := len(api.requests(http.MethodDelete)); n != 0 {
		t.Errorf("DELETEs = %d, want 0", n)
	}
}

func TestSolver_SecretErrors(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s := api.solver(nil)
	for _, raw := range []string{
		`{"apiKeyRef":{"name":"spaceship-credentials","key":"nope"},"apiSecretRef":{"name":"spaceship-credentials","key":"api-secret"}}`,
		`{"apiKeyRef":{"name":"spaceship-credentials","key":"api-key"},"apiSecretRef":{"name":"absent","key":"api-secret"}}`,
	} {
		ch := challenge(challengeFQDN, "example.com.", "v")
		ch.Config = &extapi.JSON{Raw: []byte(raw)}
		if err := s.Present(ch); err == nil || !strings.Contains(err.Error(), "load secret") {
			t.Errorf("Present error = %v, want a Secret error", err)
		}
	}
	if n := len(api.requests(http.MethodGet)); n != 0 {
		t.Errorf("GETs = %d, want 0", n)
	}
}

// TestSolver_NeverLogsCredentialsOrValue checks debug logs and returned errors on both
// the success and the failure path.
func TestSolver_NeverLogsCredentialsOrValue(t *testing.T) {
	t.Parallel()
	const value = "private-challenge-value"
	api := newFakeAPI(t)
	var logs bytes.Buffer
	s := api.solver(&logs)
	var errs []error
	errs = append(errs, s.Present(challenge(challengeFQDN, "example.com.", value)),
		s.CleanUp(challenge(challengeFQDN, "example.com.", value)))
	api.fail(http.MethodGet, http.StatusBadRequest, 2)
	errs = append(errs, s.Present(challenge(challengeFQDN, "example.com.", value)),
		s.CleanUp(challenge(challengeFQDN, "example.com.", value)))
	if errs[0] != nil || errs[1] != nil || errs[2] == nil || errs[3] == nil {
		t.Fatalf("errors = %v, want nil, nil, error, error", errs)
	}
	text := logs.String()
	for _, err := range errs[2:] {
		text += err.Error()
	}
	if !strings.Contains(logs.String(), challengeFQDN) {
		t.Errorf("logs lack the fqdn: %s", logs.String())
	}
	for _, s := range []string{testKey, testSecret, value} {
		if strings.Contains(text, s) {
			t.Errorf("logs or errors contain %q:\n%s", s, text)
		}
	}
}
