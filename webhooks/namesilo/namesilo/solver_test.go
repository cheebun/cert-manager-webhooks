// SPDX-License-Identifier: MIT

package namesilo

import (
	"strings"
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/client-go/rest"
)

func TestSolver_NameAndLogLevel(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	if s.Name() != "namesilo" {
		t.Errorf("Name = %q, want namesilo", s.Name())
	}
	for _, l := range []string{"debug", "info", "warn", "error"} {
		if err := s.SetLogLevel(l); err != nil {
			t.Errorf("SetLogLevel(%q): %v", l, err)
		}
	}
	if err := s.SetLogLevel("loud"); err == nil {
		t.Error("SetLogLevel(loud) = nil, want an error")
	}
}

func TestSolver_Initialize(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	if err := s.Initialize(&rest.Config{Host: "https://127.0.0.1:6443"}, nil); err != nil || s.kube == nil {
		t.Errorf("Initialize = %v, kube set = %v", err, s.kube != nil)
	}
	if err := s.Initialize(&rest.Config{Host: "://bad"}, nil); err == nil {
		t.Error("Initialize with a bad host = nil, want an error")
	}
}

// TestSolver_PresentAddsAndCleanUpDeletes covers the old Present/CleanUp happy paths
// through the public Solver: add when absent, no-op when present, delete when matching,
// no-op when nothing matches.
func TestSolver_PresentAddsAndCleanUpDeletes(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(api)
	ch := challenge(testFQDN, testZone, "value-a")

	for range 2 {
		if err := s.Present(ch); err != nil {
			t.Fatalf("Present: %v", err)
		}
	}
	if got := api.txtValues(testHost); len(got) != 1 || got[0] != "value-a" {
		t.Errorf("after Present twice, values = %q, want [value-a]", got)
	}
	for range 2 {
		if err := s.CleanUp(ch); err != nil {
			t.Fatalf("CleanUp: %v", err)
		}
	}
	if got := api.txtValues(testHost); len(got) != 0 {
		t.Errorf("after CleanUp, values = %q, want none", got)
	}
	if n := len(api.requestsFor("dnsDeleteRecord")); n != 1 {
		t.Errorf("dnsDeleteRecord calls = %d, want 1", n)
	}
}

// TestSolver_APIErrors covers the old list/add/delete error tests: each failure is
// returned from Present or CleanUp.
func TestSolver_APIErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		op      string
		present bool
	}{
		{"dnsListRecords", true},
		{"dnsAddRecord", true},
		{"dnsListRecords", false},
		{"dnsDeleteRecord", false},
	} {
		api := newFakeAPI(t)
		api.seed("TXT", testHost, "value-a")
		api.fail(tc.op, fakeFailure{code: 210})
		s, _ := solverFor(api)
		call, value := s.CleanUp, "value-a" // CleanUp needs a matching record to reach delete
		if tc.present {
			call, value = s.Present, "value-b" // Present needs a missing value to reach add
		}
		err := call(challenge(testFQDN, testZone, value))
		if err == nil || !strings.Contains(err.Error(), "210") {
			t.Errorf("%s failing (present=%v): error = %v, want it to carry code 210", tc.op, tc.present, err)
		}
	}
}

// TestSolver_ConfigAndSecretErrors: a bad config or a missing Secret fails before any API
// call, and the error does not contain the key.
func TestSolver_ConfigAndSecretErrors(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(api)

	bad := challenge(testFQDN, testZone, "value-a")
	bad.Config = &extapi.JSON{Raw: []byte(`{}`)}
	if err := s.Present(bad); err == nil || !strings.Contains(err.Error(), "apiKey") {
		t.Errorf("Present with {} config = %v, want an apiKey error", err)
	}

	missing := challenge(testFQDN, testZone, "value-a")
	missing.ResourceNamespace = "elsewhere"
	if err := s.CleanUp(missing); err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("CleanUp with missing Secret = %v, want an error without the key", err)
	}
	if n := len(api.requestsFor("")); n != 0 {
		t.Errorf("%d API requests, want 0", n)
	}
}
