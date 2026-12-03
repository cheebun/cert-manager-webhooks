// SPDX-License-Identifier: MIT

package alidns

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func storeFor(t *testing.T, api *fakeAPI) *store {
	t.Helper()
	s, err := newStore(api.host(), "http", testKeyID, testKeySecret, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	require.NoError(t, err)
	return s
}

func TestConformance(t *testing.T) {
	t.Parallel()
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		api := newFakeAPI(t)
		api.setMaxPage(2)
		s := storeFor(t, api)
		s.pageSize = 2
		return s
	}, webhooktest.Options{PageProbe: 5})
}

func TestStore_ListSendsDocumentedFilters(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	_, err := storeFor(t, api).List(t.Context(), "Example.com.", "_acme-challenge.WWW.example.com.")
	require.NoError(t, err)
	calls := api.calls("DescribeDomainRecords")
	require.Len(t, calls, 1)
	p := calls[0].params
	assert.Equal(t, "example.com", p.Get("DomainName"))
	assert.Equal(t, "_acme-challenge.www", p.Get("KeyWord"))
	assert.Equal(t, "EXACT", p.Get("SearchMode"))
	assert.Equal(t, "TXT", p.Get("TypeKeyWord"))
	assert.Equal(t, "500", p.Get("PageSize"))
	assert.Equal(t, "1", p.Get("PageNumber"))
	assert.Equal(t, testKeyID, calls[0].keyID)
}

// The API ignores TypeKeyWord in EXACT mode and KeyWord may match values, so List must
// filter on the client.
func TestStore_ListFiltersOnClient(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "mine")
	api.seed("example.com", "_acme-challenge", "CNAME", "target.example.net")
	api.seedTXT("example.com", "other", "_acme-challenge")
	api.seedTXT("example.com", "_acme-challenge.sub", "sibling")

	recs, err := storeFor(t, api).List(t.Context(), "example.com.", "_acme-challenge.example.com.")

	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, "mine", recs[0].Value)
	assert.NotEmpty(t, recs[0].ID)
}

func TestStore_CreateDuplicateIsErrRecordExists(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "v")
	err := storeFor(t, api).Create(t.Context(), "example.com.", "_acme-challenge.example.com.", "v", 600)
	require.ErrorIs(t, err, webhook.ErrRecordExists)
}

func TestStore_CreateSendsTXTAndTTL(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	require.NoError(t, storeFor(t, api).Create(t.Context(), "example.com.", "_acme-challenge.example.com.", "v", 120))
	adds := api.calls("AddDomainRecord")
	require.Len(t, adds, 1)
	assert.Equal(t, "TXT", adds[0].params.Get("Type"))
	assert.Equal(t, "120", adds[0].params.Get("TTL"))
	assert.Equal(t, "v", adds[0].params.Get("Value"))
}

func TestStore_DeleteMissingIsNil(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	err := storeFor(t, api).Delete(t.Context(), "example.com.", webhook.TXTRecord{ID: "424242"})
	require.NoError(t, err)
	assert.Len(t, api.calls("DeleteDomainRecord"), 1)
}

func TestStore_PermanentErrorsAreNotRetried(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.fail("DescribeDomainRecords", http.StatusBadRequest, "InvalidDomainName.NoExist")

	_, err := storeFor(t, api).List(t.Context(), "example.com.", "_acme-challenge.example.com.")

	require.Error(t, err)
	assert.Len(t, api.calls("DescribeDomainRecords"), 1)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "InvalidDomainName.NoExist", apiErr.Code)
	assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	assert.Equal(t, "req-err", apiErr.RequestID)
}

func TestClassify(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status    int
		code      string
		retryable bool
	}{
		{http.StatusBadRequest, codeThrottling, true},
		{http.StatusBadRequest, codeThrottlingUser, true},
		{http.StatusBadRequest, codeThrottlingAPI, true},
		{http.StatusTooManyRequests, "Whatever", true},
		{http.StatusInternalServerError, "InternalError", true},
		{http.StatusBadGateway, "", true},
		{http.StatusServiceUnavailable, "ServiceUnavailable", true},
		{http.StatusGatewayTimeout, "", true},
		{http.StatusBadRequest, codeDuplicate, false},
		{http.StatusBadRequest, codeNotFound, false},
		{http.StatusForbidden, "Forbidden.RAM", false},
		{http.StatusBadRequest, "SomethingNew", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.fail("DescribeDomainRecords", tc.status, tc.code)
			s := storeFor(t, api)
			_, err := s.List(t.Context(), "example.com.", "_acme-challenge.example.com.")
			want := 1
			if tc.retryable {
				want = 2 // the injected failure, then success
				require.NoError(t, err)
			} else {
				var apiErr *APIError
				require.True(t, errors.As(err, &apiErr), "err %v", err)
				assert.Equal(t, tc.code, apiErr.Code)
			}
			assert.Len(t, api.calls("DescribeDomainRecords"), want)
		})
	}
}
