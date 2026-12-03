// SPDX-License-Identifier: MIT

package dnspod

import (
	"context"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestRegression_T1_PresentKeepsOtherValues reproduces defect T1: Present overwrote the
// first TXT record on the name with ModifyRecord instead of adding a second value.
func TestRegression_T1_PresentKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")
	s, _ := solverFor(t, api)

	if err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "value-b")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge"), "value-a", "value-b")
	if n := len(api.calls("ModifyRecord")); n != 0 {
		t.Fatalf("ModifyRecord calls = %d, want 0", n)
	}
}

// TestRegression_T2_CleanUpKeepsOtherValues reproduces defect T2: CleanUp deleted every
// TXT record on the name ("record value does not match, delete anyway").
func TestRegression_T2_CleanUpKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a", "value-b")
	s, _ := solverFor(t, api)

	if err := s.CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "value-a")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge"), "value-b")
}

// TestRegression_T3_ListPages reproduces defect T3: only the first DescribeRecordList page
// was read, so a value beyond it was never found (Present duplicated it, CleanUp left it).
func TestRegression_T3_ListPages(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.setPageSize(2)
	api.seedTXT("example.com", "_acme-challenge", "v1", "v2", "v3", "v4", "v5")
	s, _ := solverFor(t, api)

	if err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "v5")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if n := len(api.calls("CreateRecord")); n != 0 {
		t.Fatalf("CreateRecord calls = %d, want 0 (v5 is on page 3)", n)
	}
	if err := s.CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "v5")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge"), "v1", "v2", "v3", "v4")
	for _, c := range api.calls("DescribeRecordList") {
		if c.Body.Limit == nil || *c.Body.Limit != 3000 || c.Body.Offset == nil {
			t.Fatalf("DescribeRecordList body = %+v, want Limit 3000 and an Offset", c.Body)
		}
	}
}

// TestRegression_T4_NoCredentialCache reproduces defect T4: clients were cached by
// credential for the life of the pod. Each request now reads the Secret and builds its
// own client, so a rotated key is used immediately.
func TestRegression_T4_NoCredentialCache(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)
	ch := challenge("_acme-challenge.example.com.", "example.com.", "value-a")

	if err := s.Present(ch); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if _, err := s.kube.CoreV1().Secrets(testNS).Update(context.Background(),
		dnspodSecret("AKIDrotatedSecretId02", "rotatedSecretKey02"), metav1.UpdateOptions{}); err != nil {
		t.Fatalf("rotate secret: %v", err)
	}
	if err := s.CleanUp(ch); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	calls := api.calls("")
	last := calls[len(calls)-1]
	if !strings.Contains(last.Auth, "Credential=AKIDrotatedSecretId02/") {
		t.Fatalf("last request signed with %q, want the rotated SecretId", last.Auth)
	}
}

// TestRegression_T5_PresentHonoursBudget reproduces defect T5: calls used the
// non-context SDK methods with the SDK's 60 s timeout. A hanging API now fails Present
// within the solver's budget.
func TestRegression_T5_PresentHonoursBudget(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.inject("DescribeRecordList", fault{hang: true})
	s, _ := solverFor(t, api)
	s.budget = 300 * time.Millisecond

	start := time.Now()
	err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "value-a"))
	if err == nil {
		t.Fatal("Present against a hanging API: want error")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Present took %v, want about the 300ms budget", d)
	}
}

// TestRegression_T6_NoSecretsOrValuesInLogs reproduces defect T6: full requests and
// responses, TXT values included, were logged. Neither the TXT value nor a credential
// may appear in logs or returned errors, even at debug level and on failure.
func TestRegression_T6_NoSecretsOrValuesInLogs(t *testing.T) {
	t.Parallel()
	const value = "secret-txt-value-6f1c"
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "other-value-9a2b")
	s, logs := solverFor(t, api)
	ch := challenge("_acme-challenge.example.com.", "example.com.", value)

	var errs []error
	errs = append(errs, s.Present(ch), s.CleanUp(ch))
	api.inject("DescribeRecordList", fault{status: 503})
	errs = append(errs, s.Present(ch))
	api.inject("DescribeRecordList", fault{code: "AuthFailure.SecretIdNotFound"})
	errs = append(errs, s.CleanUp(ch))
	// A malformed body makes the SDK put the raw response, values included, in its error.
	api.inject("DescribeRecordList", fault{raw: `{"Response":{"RecordList":[{"Value":"other-value-9a2b"`})
	errs = append(errs, s.CleanUp(ch))

	out := logs.String()
	for _, err := range errs {
		if err != nil {
			out += "\n" + err.Error()
		}
	}
	if !strings.Contains(out, "_acme-challenge.example.com.") {
		t.Fatalf("logs do not mention the fqdn; is debug logging wired? %s", out)
	}
	for _, secret := range []string{value, "other-value-9a2b", testSecretID, testSecretKey} {
		if strings.Contains(out, secret) {
			t.Fatalf("logs or errors contain %q:\n%s", secret, out)
		}
	}
}

// TestRegression_T7_RecordNameCaseAndApex reproduces defect T7: getRecordName was
// case-sensitive and turned the apex into the full zone name.
func TestRegression_T7_RecordNameCaseAndApex(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)

	if err := s.Present(challenge("_ACME-Challenge.Sub.EXAMPLE.com.", "example.COM.", "value-a")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := s.Present(challenge("example.com.", "Example.com.", "value-apex")); err != nil {
		t.Fatalf("Present apex: %v", err)
	}
	creates := api.calls("CreateRecord")
	if len(creates) != 2 {
		t.Fatalf("CreateRecord calls = %d, want 2", len(creates))
	}
	if b := creates[0].Body; b.Domain != "example.com" || b.Subdomain != "_acme-challenge.sub" {
		t.Fatalf("CreateRecord = domain %q sub %q, want example.com _acme-challenge.sub", b.Domain, b.Subdomain)
	}
	if b := creates[1].Body; b.Domain != "example.com" || b.Subdomain != "@" {
		t.Fatalf("apex CreateRecord = domain %q sub %q, want example.com @", b.Domain, b.Subdomain)
	}
	if err := s.CleanUp(challenge("_acme-challenge.sub.example.com.", "EXAMPLE.com.", "value-a")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if err := s.CleanUp(challenge("EXAMPLE.com.", "example.com.", "value-apex")); err != nil {
		t.Fatalf("CleanUp apex: %v", err)
	}
	if recs := api.allRecords(); len(recs) != 0 {
		t.Fatalf("records left after CleanUp: %+v", recs)
	}
}
