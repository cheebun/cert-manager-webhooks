// SPDX-License-Identifier: MIT

package spaceship

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

const challengeFQDN = "_acme-challenge.example.com."

// TestRegression_S1_DeleteSendsOnlyTargetTXT reproduces defect S1: List sent unsupported
// name/type filters, got the whole zone back, and CleanUp sent all of it to DELETE.
// Every DELETE body must hold exactly one TXT item for the target name and value, while
// the zone also holds A, CNAME, MX and other TXT records. Run against both suspected API
// behaviours: (i) unknown parameters ignored, (ii) a GET without skip rejected.
func TestRegression_S1_DeleteSendsOnlyTargetTXT(t *testing.T) {
	t.Parallel()
	for _, requireSkip := range []bool{false, true} {
		t.Run(fmt.Sprintf("requireSkip=%v", requireSkip), func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.requireSkip = requireSkip
			others := []fakeRecord{
				{Type: "A", Name: "@", Data: "192.0.2.1", TTL: 3600},
				{Type: "CNAME", Name: "www", Data: "example.net", TTL: 3600},
				{Type: "MX", Name: "@", Data: "mail.example.com", TTL: 3600},
				txt("@", "v=spf1 -all"),
				txt("_acme-challenge", "other-value"),
				txt("_acme-challenge.sub", "target-value"),
				txt("_acme-challenge", "TARGET-VALUE"), // TXT matching is case-sensitive
			}
			api.seed(others[:4]...)
			api.seed(txt("_acme-challenge", "target-value"))
			api.seed(others[4:]...)

			err := api.solver(nil).CleanUp(challenge(challengeFQDN, "example.com.", "target-value"))
			if err != nil {
				t.Fatalf("CleanUp: %v", err)
			}

			dels := api.requests(http.MethodDelete)
			if len(dels) == 0 {
				t.Fatal("no DELETE sent")
			}
			want := []map[string]any{{"type": "TXT", "name": "_acme-challenge", "value": "target-value"}}
			for _, d := range dels {
				var items []map[string]any
				if err := json.Unmarshal([]byte(d.Body), &items); err != nil || !reflect.DeepEqual(items, want) {
					t.Errorf("DELETE body = %s, want exactly %v", d.Body, want)
				}
			}
			if got := api.records(); !slices.Equal(got, others) {
				t.Errorf("zone after CleanUp = %v, want %v", got, others)
			}
			for _, g := range api.requests(http.MethodGet) {
				for k := range g.Query {
					if k != "take" && k != "skip" {
						t.Errorf("GET sent undocumented parameter %q", k)
					}
				}
			}
		})
	}
}

// TestRegression_S2_ListAlwaysSendsSkip reproduces defect S2: the required skip
// parameter was missing, so an API that enforces it failed every Present.
func TestRegression_S2_ListAlwaysSendsSkip(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.requireSkip = true

	if err := api.solver(nil).Present(challenge(challengeFQDN, "example.com.", "v1")); err != nil {
		t.Fatalf("Present: %v", err)
	}

	if got := api.txtValues("_acme-challenge"); !slices.Equal(got, []string{"v1"}) {
		t.Errorf("TXT values = %q, want [v1]", got)
	}
	gets := api.requests(http.MethodGet)
	if len(gets) == 0 {
		t.Fatal("no GET sent")
	}
	for _, g := range gets {
		if !g.Query.Has("skip") || !g.Query.Has("take") {
			t.Errorf("GET query %v lacks take or skip", g.Query)
		}
	}
}

// TestRegression_S3_CleanUpKeepsOtherValues reproduces defect S3: CleanUp deleted every
// listed record regardless of value.
func TestRegression_S3_CleanUpKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("_acme-challenge", "value-a"), txt("_acme-challenge", "value-b"))

	if err := api.solver(nil).CleanUp(challenge(challengeFQDN, "example.com.", "value-a")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}

	if got := api.txtValues("_acme-challenge"); !slices.Equal(got, []string{"value-b"}) {
		t.Errorf("TXT values = %q, want [value-b]", got)
	}
}

// TestRegression_S4_ListPagesPastFirstPage reproduces defect S4: only the first page was
// read, so a record on a later page was neither seen by Present nor deleted by CleanUp.
func TestRegression_S4_ListPagesPastFirstPage(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.pageSize = 2
	api.seed(
		fakeRecord{Type: "A", Name: "@", Data: "192.0.2.1", TTL: 3600},
		fakeRecord{Type: "CNAME", Name: "www", Data: "example.net", TTL: 3600},
		txt("a", "1"), txt("b", "2"), txt("c", "3"),
		txt("_acme-challenge", "target"),
	)
	s := api.solver(nil)

	if err := s.Present(challenge(challengeFQDN, "example.com.", "target")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if n := len(api.requests(http.MethodPut)); n != 0 {
		t.Errorf("Present sent %d PUTs for a value already on page 3, want 0", n)
	}
	if err := s.CleanUp(challenge(challengeFQDN, "example.com.", "target")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if got := api.txtValues("_acme-challenge"); len(got) != 0 {
		t.Errorf("TXT values after CleanUp = %q, want none", got)
	}
}

// TestRegression_S5_PresentDoesNotForce reproduces defect S5: Present sent force: true,
// which turns off the API's conflict checker.
func TestRegression_S5_PresentDoesNotForce(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)

	if err := api.solver(nil).Present(challenge(challengeFQDN, "example.com.", "v1")); err != nil {
		t.Fatalf("Present: %v", err)
	}

	puts := api.requests(http.MethodPut)
	if len(puts) != 1 {
		t.Fatalf("PUTs = %d, want 1", len(puts))
	}
	var body struct {
		Force *bool            `json:"force"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(puts[0].Body), &body); err != nil {
		t.Fatalf("PUT body %s: %v", puts[0].Body, err)
	}
	if body.Force == nil || *body.Force {
		t.Errorf("PUT body %s: want \"force\": false", puts[0].Body)
	}
	want := []map[string]any{{"type": "TXT", "name": "_acme-challenge", "value": "v1", "ttl": float64(60)}}
	if !reflect.DeepEqual(body.Items, want) {
		t.Errorf("PUT items = %v, want %v", body.Items, want)
	}
}

// TestRegression_S6_ApexIsAt reproduces defect S6: the zone apex became "" instead of
// Spaceship's "@".
func TestRegression_S6_ApexIsAt(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed(txt("@", "v=spf1 -all"))
	s := api.solver(nil)

	if err := s.Present(challenge("example.com.", "example.com.", "apex-value")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if got := api.txtValues("@"); !slices.Equal(got, []string{"v=spf1 -all", "apex-value"}) {
		t.Fatalf("apex TXT values = %q, want [v=spf1 -all apex-value]", got)
	}
	if err := s.CleanUp(challenge("example.com.", "example.com.", "apex-value")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if got := api.txtValues("@"); !slices.Equal(got, []string{"v=spf1 -all"}) {
		t.Errorf("apex TXT values after CleanUp = %q, want [v=spf1 -all]", got)
	}
}

// TestRegression_S7_ConfigRefsValidated reproduces defect S7: a missing ref was not
// reported at config load but surfaced later as a confusing Secret error.
func TestRegression_S7_ConfigRefsValidated(t *testing.T) {
	t.Parallel()
	ref := `{"name":"spaceship-credentials","key":"k"}`
	cases := map[string]struct{ raw, want string }{
		"no config":            {"", "config"},
		"missing apiKeyRef":    {`{"apiSecretRef":` + ref + `}`, "apiKeyRef"},
		"missing apiSecretRef": {`{"apiKeyRef":` + ref + `}`, "apiSecretRef"},
		"apiKeyRef no key":     {`{"apiKeyRef":{"name":"x"},"apiSecretRef":` + ref + `}`, "apiKeyRef"},
		"apiSecretRef no name": {`{"apiKeyRef":` + ref + `,"apiSecretRef":{"key":"k"}}`, "apiSecretRef"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			s := api.solver(nil)
			ch := challenge(challengeFQDN, "example.com.", "v1")
			ch.Config = nil
			if tc.raw != "" {
				ch.Config = &extapi.JSON{Raw: []byte(tc.raw)}
			}
			for op, fn := range map[string]func() error{
				"Present": func() error { return s.Present(ch) },
				"CleanUp": func() error { return s.CleanUp(ch) },
			} {
				err := fn()
				if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "load secret") {
					t.Errorf("%s error = %v, want a config error naming %q", op, err, tc.want)
				}
			}
			if n := len(api.requests(http.MethodGet)) + len(api.requests(http.MethodPut)); n != 0 {
				t.Errorf("%d API requests sent with invalid config", n)
			}
		})
	}
}
