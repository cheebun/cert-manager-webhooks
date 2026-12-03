// SPDX-License-Identifier: MIT

package dnspod

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

func storeFor(t *testing.T, api *fakeAPI) webhook.TXTStore {
	t.Helper()
	s, _ := solverFor(t, api)
	st, err := s.newStore(testSecretID, testSecretKey, "默认", s.log)
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	return st
}

func TestConformance(t *testing.T) {
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		api := newFakeAPI(t)
		api.setPageSize(2)
		return storeFor(t, api)
	}, webhooktest.Options{PageProbe: 5})
}

func TestStore_ErrorClassification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		f     fault
		calls int // 4 = retried to DefaultPolicy's attempts, 1 = permanent
	}{
		{"RequestLimitExceeded", fault{code: "RequestLimitExceeded"}, 4},
		{"RequestLimitExceeded.RequestLimitExceeded", fault{code: "RequestLimitExceeded.RequestLimitExceeded"}, 4},
		{"RequestLimitExceeded.UinLimitExceeded", fault{code: "RequestLimitExceeded.UinLimitExceeded"}, 4},
		{"RequestLimitExceeded.IPLimitExceeded", fault{code: "RequestLimitExceeded.IPLimitExceeded"}, 4},
		{"RequestLimitExceeded.GlobalRegionUinLimitExceeded",
			fault{code: "RequestLimitExceeded.GlobalRegionUinLimitExceeded"}, 4},
		{"InternalError", fault{code: "InternalError"}, 4},
		{"http 429", fault{status: 429}, 4},
		{"http 500", fault{status: 500}, 4},
		{"http 502", fault{status: 502}, 4},
		{"http 503", fault{status: 503}, 4},
		{"http 504", fault{status: 504}, 4},
		{"http 400", fault{status: 400}, 1},
		{"http 403", fault{status: 403}, 1},
		{"AuthFailure.SignatureFailure", fault{code: "AuthFailure.SignatureFailure"}, 1},
		{"UnauthorizedOperation", fault{code: "UnauthorizedOperation"}, 1},
		{"unknown code", fault{code: "FailedOperation.Whatever"}, 1},
		{"malformed body", fault{raw: "{"}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.inject("DescribeRecordList", c.f)
			_, err := storeFor(t, api).List(context.Background(), "example.com.", "_acme-challenge.example.com.")
			if err == nil {
				t.Fatal("List: want error")
			}
			if n := len(api.calls("DescribeRecordList")); n != c.calls {
				t.Fatalf("DescribeRecordList calls = %d, want %d (err %v)", n, c.calls, err)
			}
			if want := fmt.Sprintf("(http %d)", c.f.status); c.calls == 4 && c.f.status != 0 &&
				!strings.Contains(err.Error(), want) {
				t.Fatalf("List error = %v, want it to carry %s", err, want)
			}
		})
	}
}

func TestStore_RetryThenSucceed(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")
	api.inject("DescribeRecordList", fault{code: "RequestLimitExceeded", times: 2})

	recs, err := storeFor(t, api).List(context.Background(), "example.com.", "_acme-challenge.example.com.")
	if err != nil || len(recs) != 1 || recs[0].Value != "value-a" {
		t.Fatalf("List = %+v, %v; want value-a", recs, err)
	}
	if n := len(api.calls("DescribeRecordList")); n != 3 {
		t.Fatalf("DescribeRecordList calls = %d, want 3", n)
	}
}

func TestStore_NetworkErrorRetried(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	s, _ := solverFor(t, api)
	s.endpoint = "127.0.0.1:1" // nothing listens on port 1
	st, err := s.newStore(testSecretID, testSecretKey, "默认", s.log)
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	_, err = st.List(context.Background(), "example.com.", "_acme-challenge.example.com.")
	if err == nil || !strings.Contains(err.Error(), "gave up after 4 attempts") {
		t.Fatalf("List error = %v, want retried network error", err)
	}
}

func TestStore_CreateDuplicateIsErrRecordExists(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")

	err := storeFor(t, api).Create(context.Background(), "example.com.", "_acme-challenge.example.com.", "value-a", 600)
	if !errors.Is(err, webhook.ErrRecordExists) {
		t.Fatalf("Create duplicate: err = %v, want ErrRecordExists", err)
	}
}

func TestStore_DeleteNotFoundIsNil(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"", "ResourceNotFound.NoDataOfRecord"} {
		api := newFakeAPI(t)
		if code != "" {
			api.inject("DeleteRecord", fault{code: code})
		}
		// With no injected fault the fake answers InvalidParameter.RecordIdInvalid.
		rec := webhook.TXTRecord{ID: "4242", Name: "_acme-challenge.example.com.", Value: "value-a"}
		if err := storeFor(t, api).Delete(context.Background(), "example.com.", rec); err != nil {
			t.Fatalf("Delete of a missing record (fault %q): %v", code, err)
		}
	}
}

func TestStore_DeleteSendsOnlyTheRecordID(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a")
	id := api.seed(fakeRecord{Domain: "example.com", Name: "_acme-challenge", Type: "TXT", Value: "value-b"})
	st := storeFor(t, api)

	recs, err := st.List(context.Background(), "example.com.", "_acme-challenge.example.com.")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, r := range recs {
		if r.Value == "value-b" {
			if err := st.Delete(context.Background(), "example.com.", r); err != nil {
				t.Fatalf("Delete: %v", err)
			}
		}
	}
	dels := api.calls("DeleteRecord")
	if len(dels) != 1 || dels[0].Body.RecordId == nil || *dels[0].Body.RecordId != id || dels[0].Body.Domain != "example.com" {
		t.Fatalf("DeleteRecord calls = %+v, want one for id %d", dels, id)
	}
	assertValues(t, api.txtValues("example.com", "_acme-challenge"), "value-a")
}

func TestStore_BadInput(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	st := storeFor(t, api)
	ctx := context.Background()

	if _, err := st.List(ctx, "example.com.", "_acme-challenge.example.org."); err == nil {
		t.Error("List of a name outside the zone: want error")
	}
	if err := st.Create(ctx, "example.com.", "example.org.", "v", 600); err == nil {
		t.Error("Create of a name outside the zone: want error")
	}
	if err := st.Delete(ctx, "example.com.", webhook.TXTRecord{ID: "not-a-number"}); err == nil {
		t.Error("Delete with a non-numeric ID: want error")
	}
	if n := len(api.calls("")); n != 0 {
		t.Fatalf("API calls = %d, want 0", n)
	}
}
