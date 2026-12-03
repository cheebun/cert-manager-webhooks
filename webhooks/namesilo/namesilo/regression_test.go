// SPDX-License-Identifier: MIT

package namesilo

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	v1alpha1 "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	testNamespace = "cert-manager"
	testFQDN      = "_acme-challenge.example.com."
	testHost      = "_acme-challenge"
)

// syncBuffer is a bytes.Buffer safe for concurrent log writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// solverFor returns a Solver wired to api, a fake clientset holding the API key Secret,
// and debug-level logs captured in the returned buffer.
func solverFor(api *fakeAPI) (*Solver, *syncBuffer) {
	logs := &syncBuffer{}
	s := NewSolver()
	s.log, s.level = newLogger(logs)
	s.level.Set(slog.LevelDebug)
	s.kube = fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "namesilo-api-key", Namespace: testNamespace},
		Data:       map[string][]byte{"namesilo-api-key": []byte(testKey + "\n")},
	})
	s.baseURL, s.http, s.policy = api.baseURL(), api.srv.Client(), fastPolicy
	return s, logs
}

// challenge builds the request cert-manager sends, with today's config shape.
func challenge(fqdn, zone, value string) *v1alpha1.ChallengeRequest {
	return &v1alpha1.ChallengeRequest{
		ResolvedFQDN:      fqdn,
		ResolvedZone:      zone,
		Key:               value,
		ResourceNamespace: testNamespace,
		Config:            &extapi.JSON{Raw: []byte(`{"apiKey":{"name":"namesilo-api-key","key":"namesilo-api-key"}}`)},
	}
}

// TestRegression_N1_TransportErrorHidesAPIKey reproduces defect N1: a transport error
// returned the *url.Error, whose text holds the full URL with the key query parameter.
func TestRegression_N1_TransportErrorHidesAPIKey(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail("dnsListRecords", fakeFailure{transport: true})
	s, logs := solverFor(api)

	for name, call := range map[string]func(*v1alpha1.ChallengeRequest) error{"Present": s.Present, "CleanUp": s.CleanUp} {
		err := call(challenge(testFQDN, testZone, "value-a"))
		if err == nil {
			t.Fatalf("%s: want an error from a transport failure, got nil", name)
		}
		if strings.Contains(err.Error(), testKey) {
			t.Errorf("%s: error contains the API key: %v", name, err)
		}
	}
	if n := len(api.requestsFor("dnsListRecords")); n < 2 {
		t.Errorf("want dnsListRecords attempted by both calls, got %d requests", n)
	}
	if strings.Contains(logs.String(), testKey) {
		t.Errorf("logs contain the API key:\n%s", logs)
	}
}

// TestRegression_N2_PresentKeepsOtherValues reproduces defect N2: Present overwrote the
// first TXT record on the name (dnsUpdateRecord) instead of adding one.
func TestRegression_N2_PresentKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed("TXT", testHost, "value-old")
	s, _ := solverFor(api)

	if err := s.Present(challenge(testFQDN, testZone, "value-new")); err != nil {
		t.Fatalf("Present: %v", err)
	}

	if got, want := api.txtValues(testHost), []string{"value-new", "value-old"}; !slices.Equal(got, want) {
		t.Errorf("TXT values = %q, want %q", got, want)
	}
	if n := len(api.requestsFor("dnsUpdateRecord")); n != 0 {
		t.Errorf("dnsUpdateRecord called %d times, want 0", n)
	}
}

// TestRegression_N3_CleanUpKeepsOtherValues reproduces defect N3: CleanUp deleted every
// TXT record on the name instead of only the one whose value matched.
func TestRegression_N3_CleanUpKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seed("TXT", testHost, "value-a", "value-b")
	api.seed("A", testHost, "192.0.2.10")
	s, _ := solverFor(api)

	if err := s.CleanUp(challenge(testFQDN, testZone, "value-a")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}

	if got, want := api.txtValues(testHost), []string{"value-b"}; !slices.Equal(got, want) {
		t.Errorf("TXT values = %q, want %q", got, want)
	}
	if api.count() != 2 {
		t.Errorf("zone holds %d records, want 2 (value-b and the A record)", api.count())
	}
}

// TestRegression_N4_BothHostFormsMatch reproduces suspected defect N4: records were matched
// on the relative host only, but dnsListRecords is documented to return the full host, so
// Present never saw an existing record and CleanUp never deleted one. Both forms are tested.
func TestRegression_N4_BothHostFormsMatch(t *testing.T) {
	t.Parallel()
	for name, relative := range map[string]bool{"full": false, "relative": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.setRelativeHosts(relative)
			api.seed("TXT", testHost, "value-a")
			api.seed("TXT", "other", "value-a")
			s, _ := solverFor(api)

			if err := s.Present(challenge(testFQDN, testZone, "value-a")); err != nil {
				t.Fatalf("Present: %v", err)
			}
			if n := len(api.requestsFor("dnsAddRecord")); n != 0 {
				t.Errorf("Present added a record that already existed (%d dnsAddRecord calls)", n)
			}
			if err := s.CleanUp(challenge(testFQDN, testZone, "value-a")); err != nil {
				t.Fatalf("CleanUp: %v", err)
			}
			if got := api.txtValues(testHost); len(got) != 0 {
				t.Errorf("CleanUp left %q at %s", got, testHost)
			}
			if got := api.txtValues("other"); !slices.Equal(got, []string{"value-a"}) {
				t.Errorf("CleanUp touched another name: other = %q", got)
			}
		})
	}
}

// TestRegression_N5_RequestsUseCallerContext reproduces defect N5: requests ran on
// context.Background(), so a hung API call outlived the solver's budget.
func TestRegression_N5_RequestsUseCallerContext(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail("dnsListRecords", fakeFailure{hang: true})
	s, _ := solverFor(api)
	s.budget = 200 * time.Millisecond

	start := time.Now()
	err := s.Present(challenge(testFQDN, testZone, "value-a"))

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Present error = %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Present took %s, want it bounded by the 200ms budget", d)
	}
	if len(api.requestsFor("dnsListRecords")) == 0 {
		t.Error("Present never called dnsListRecords")
	}
}

// TestRegression_N6_TXTValueNotLogged reproduces defect N6: the challenge value was
// logged at info level.
func TestRegression_N6_TXTValueNotLogged(t *testing.T) {
	t.Parallel()
	const value = "txt-Value-Must-Not-Be-Logged-91b2"
	api := newFakeAPI(t)
	s, logs := solverFor(api)

	if err := s.Present(challenge(testFQDN, testZone, value)); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if got := api.txtValues(testHost); !slices.Equal(got, []string{value}) {
		t.Fatalf("after Present, TXT values = %q", got)
	}
	if err := s.CleanUp(challenge(testFQDN, testZone, value)); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}

	out := logs.String()
	if out == "" {
		t.Error("no log output at debug level")
	}
	for _, secret := range []string{value, testKey} {
		if strings.Contains(out, secret) {
			t.Errorf("logs contain %q:\n%s", secret, out)
		}
	}
}
