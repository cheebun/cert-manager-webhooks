// SPDX-License-Identifier: MIT

package alidns

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	acme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	testNS        = "cert-manager"
	testKeyID     = "LTAI-test-key-id"
	testKeySecret = "test-key-secret-do-not-log"
	testConfig    = `{"accessKeyIdRef":{"name":"alidns-secret","key":"access-key-id"},` +
		`"accessKeySecretRef":{"name":"alidns-secret","key":"access-key-secret"}}`
)

// solverFor returns a Solver pointed at api, with a fake kube holding the test Secret.
func solverFor(t *testing.T, api *fakeAPI) *Solver {
	t.Helper()
	return solverWithSecret(t, api, map[string][]byte{
		"access-key-id": []byte(testKeyID), "access-key-secret": []byte(testKeySecret),
	})
}

func solverWithSecret(t *testing.T, api *fakeAPI, data map[string][]byte) *Solver {
	t.Helper()
	s := NewSolver()
	s.log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	s.kube = fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "alidns-secret", Namespace: testNS}, Data: data,
	})
	s.endpoint, s.protocol = api.host(), "http"
	s.budget = 10 * time.Second
	return s
}

// logTo makes s write debug-level JSON logs to buf.
func logTo(s *Solver, buf *bytes.Buffer) {
	s.logLevel.Set(slog.LevelDebug)
	s.log = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: s.logLevel}))
}

func challenge(fqdn, zone, key string) *acme.ChallengeRequest {
	return challengeWith(fqdn, zone, key, testConfig)
}

func challengeWith(fqdn, zone, key, cfg string) *acme.ChallengeRequest {
	return &acme.ChallengeRequest{
		ResolvedFQDN: fqdn, ResolvedZone: zone, Key: key, ResourceNamespace: testNS,
		Config: &extapi.JSON{Raw: []byte(cfg)},
	}
}

// TestRegression_A1_PresentKeepsOtherValues reproduces defect A1: AddRecord overwrote the
// first TXT record on the name (UpdateDomainRecord) when its value differed, breaking the
// other pending challenge for example.com + *.example.com.
func TestRegression_A1_PresentKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")

	err := solverFor(t, api).Present(challenge("_acme-challenge.example.com.", "example.com.", "value-b"))

	require.NoError(t, err)
	assert.Equal(t, []string{"value-a", "value-b"}, api.txtValues("example.com", "_acme-challenge"))
	assert.Empty(t, api.calls("UpdateDomainRecord"))
}

// TestRegression_A2_CleanUpDeletesEveryMatch reproduces defect A2: DeleteRecord returned
// after the first matching record and left duplicates behind.
func TestRegression_A2_CleanUpDeletesEveryMatch(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a", "value-b", "value-a")

	err := solverFor(t, api).CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "value-a"))

	require.NoError(t, err)
	assert.Equal(t, []string{"value-b"}, api.txtValues("example.com", "_acme-challenge"))
}

// TestRegression_A3_ListsEveryPage reproduces defect A3: only the first page of
// DescribeDomainRecords was read, so records past it were never seen.
func TestRegression_A3_ListsEveryPage(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.setMaxPage(2)
	api.seedTXT("example.com", "_acme-challenge", "v1", "v2", "v3", "v4", "v5")
	s := solverFor(t, api)

	t.Run("present sees a value on the last page", func(t *testing.T) {
		require.NoError(t, s.Present(challenge("_acme-challenge.example.com.", "example.com.", "v5")))
		assert.Empty(t, api.calls("AddDomainRecord"))
	})
	t.Run("cleanup deletes a value on the last page", func(t *testing.T) {
		require.NoError(t, s.CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "v5")))
		assert.Equal(t, []string{"v1", "v2", "v3", "v4"}, api.txtValues("example.com", "_acme-challenge"))
	})
}

// TestRegression_A4_RecordNameCaseAndApex reproduces defect A4: rrhost was case-sensitive
// and turned the zone apex into the full zone name instead of "@".
func TestRegression_A4_RecordNameCaseAndApex(t *testing.T) {
	t.Parallel()
	t.Run("mixed case", func(t *testing.T) {
		t.Parallel()
		api := newFakeAPI(t)
		err := solverFor(t, api).Present(challenge("_ACME-Challenge.Sub.EXAMPLE.com.", "example.COM.", "v"))
		require.NoError(t, err)
		adds := api.calls("AddDomainRecord")
		require.Len(t, adds, 1)
		assert.Equal(t, "_acme-challenge.sub", adds[0].params.Get("RR"))
		assert.Equal(t, "example.com", adds[0].params.Get("DomainName"))
	})
	t.Run("apex", func(t *testing.T) {
		t.Parallel()
		api := newFakeAPI(t)
		require.NoError(t, solverFor(t, api).Present(challenge("example.com.", "example.com.", "v")))
		assert.Equal(t, []string{"v"}, api.txtValues("example.com", "@"))
	})
}

// TestRegression_A5_RetriesAndBudget reproduces defect A5: no retries on throttling or 5xx,
// and no overall budget on a request.
func TestRegression_A5_RetriesAndBudget(t *testing.T) {
	t.Parallel()
	t.Run("throttling and 503 are retried", func(t *testing.T) {
		t.Parallel()
		api := newFakeAPI(t)
		api.fail("DescribeDomainRecords", http.StatusBadRequest, "Throttling.User")
		api.fail("AddDomainRecord", http.StatusServiceUnavailable, "ServiceUnavailable")

		err := solverFor(t, api).Present(challenge("_acme-challenge.example.com.", "example.com.", "v"))

		require.NoError(t, err)
		assert.Equal(t, []string{"v"}, api.txtValues("example.com", "_acme-challenge"))
	})
	t.Run("a hung API is cut off by the budget", func(t *testing.T) {
		t.Parallel()
		api := newFakeAPI(t)
		api.hang("DescribeDomainRecords")
		s := solverFor(t, api)
		s.budget = 300 * time.Millisecond

		start := time.Now()
		err := s.Present(challenge("_acme-challenge.example.com.", "example.com.", "v"))

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), 5*time.Second)
		assert.NotEmpty(t, api.calls("DescribeDomainRecords"))
	})
}
