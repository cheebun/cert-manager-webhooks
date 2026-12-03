// SPDX-License-Identifier: MIT

package alidns

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	sdk "github.com/alibabacloud-go/alidns-20150109/v4/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// Error codes pinned from the Alidns 2015-01-09 error code list (errorCodes in
// https://api.aliyun.com/meta/v1/products/Alidns/versions/2015-01-09/api-docs.json,
// fetched 2026-12-03).
const (
	codeDuplicate      = "DomainRecordDuplicate"       // "The DNS record already exists."
	codeNotFound       = "DomainRecordNotBelongToUser" // "The DNS record does not exist in your account."
	codeThrottling     = "Throttling"                  // "Request refused by the traffic control system."
	codeThrottlingUser = "Throttling.User"             // "Request was denied due to user flow control."
	codeThrottlingAPI  = "Throttling.Api"              // not in the Alidns list; the SDK maps it to ThrottlingError
)

// APIError is an error response from the Alidns API.
type APIError struct {
	Status                   int // HTTP status
	Code, RequestID, Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("alidns API: status %d, code %s, request id %s: %s", e.Status, e.Code, e.RequestID, e.Message)
}

// newClient returns an SDK client for endpoint (host[:port]) over protocol ("https" in
// production; tests point it at an httptest server over "http").
func newClient(endpoint, protocol, id, secret string) (*sdk.Client, error) {
	cli, err := sdk.NewClient(&openapi.Config{
		Endpoint:        tea.String(endpoint),
		Protocol:        tea.String(protocol),
		AccessKeyId:     tea.String(id),
		AccessKeySecret: tea.String(secret),
		HttpClient:      sharedHTTP{},
	})
	if err != nil {
		return nil, fmt.Errorf("alidns: new client: %w", err)
	}
	return cli, nil
}

// sharedHTTP replaces dara's pooled http.Client, whose Timeout the SDK rewrites on every
// call while other goroutines read it (a data race between concurrent challenges). It
// carries no credentials: requests are signed in their headers.
type sharedHTTP struct{}

var httpClient = &http.Client{Timeout: webhook.CallTimeout}

func (sharedHTTP) Call(req *http.Request, _ *http.Transport) (*http.Response, error) {
	return httpClient.Do(req) //nolint:gosec // URL is the configured Alidns endpoint
}

// callRuntime is passed to every SDK call; the SDK's own retries stay off (the default)
// and the per-call context from webhook.WithCallTimeout bounds each request.
func callRuntime() *dara.RuntimeOptions {
	ms := int(webhook.CallTimeout / time.Millisecond)
	return &dara.RuntimeOptions{ReadTimeout: dara.Int(ms), ConnectTimeout: dara.Int(ms)}
}

// classify turns an SDK error into an *APIError, marking throttling, retryable HTTP
// statuses and transport errors with webhook.Retryable. Unknown codes are permanent.
func classify(err error) error {
	if err == nil {
		return nil
	}
	se, ok := errors.AsType[*tea.SDKError](err)
	if !ok {
		return webhook.Retryable(redactURL(err))
	}
	e := &APIError{
		Status: tea.IntValue(se.StatusCode), Code: tea.StringValue(se.Code),
		Message: tea.StringValue(se.Message), RequestID: requestID(se),
	}
	switch {
	case e.Code == codeThrottling, e.Code == codeThrottlingUser, e.Code == codeThrottlingAPI,
		webhook.IsRetryableStatus(e.Status),
		e.Status == 0 && e.Code == "": // no response at all
		return webhook.Retryable(e)
	}
	return e
}

// redactURL drops the query from a transport error: the SDK sends parameters, including
// the TXT value, in the query string.
func redactURL(err error) error {
	ue, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}
	u, perr := url.Parse(ue.URL)
	if perr != nil {
		return fmt.Errorf("%s request: %w", ue.Op, ue.Err)
	}
	u.RawQuery, u.Fragment = "", ""
	return &url.Error{Op: ue.Op, URL: u.String(), Err: ue.Err}
}

func requestID(se *tea.SDKError) string {
	var body struct{ RequestId string } //nolint:revive // API field name
	_ = json.Unmarshal([]byte(tea.StringValue(se.Data)), &body)
	return body.RequestId
}

// hasCode reports whether err carries an *APIError with code.
func hasCode(err error, code string) bool {
	e, ok := errors.AsType[*APIError](err)
	return ok && e.Code == code
}
