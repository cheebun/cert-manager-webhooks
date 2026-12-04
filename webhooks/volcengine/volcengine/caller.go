// SPDX-License-Identifier: MIT

package volcengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"

	"github.com/volcengine/volc-sdk-golang/base"
	"github.com/volcengine/volc-sdk-golang/service/dns"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const (
	apiVersion  = dns.ServiceVersion // "2018-08-01"
	maxRespBody = 4 << 20
)

// Error codes, from the DNS public error codes
// (https://www.volcengine.com/docs/6758/155089), the CreateRecord and DeleteRecord pages
// (https://www.volcengine.com/docs/6758/155104, /155105) and the OpenAPI gateway public
// error codes (https://www.volcengine.com/docs/6369/68677). Read 2026-12-03. Duplicate and
// not-found confirmed against the real API on 2026-12-04; throttling not observed.
const (
	codeDBDuplicated = "ErrDBDuplicated" // 400103, HTTP 409: CreateRecord duplicate
	codeDBNotFound   = "ErrDBNotFound"   // 400104, HTTP 400: DeleteRecord unknown RecordID
)

// retryableCodes are throttling and server-side failures. Every other code is permanent.
var retryableCodes = []string{
	"FlowLimitExceeded",      // 100018, HTTP 429: gateway throttling
	"ErrInternalServer",      // 500100, HTTP 500: DNS service internal error
	"InternalError",          // 100014, HTTP 500
	"InternalServiceTimeout", // 100016, HTTP 504
	"ServiceUnavailableTemp", // 100019, HTTP 503
	"InternalServiceError",   // 100023, HTTP 502
}

// APIError is a failed Volcengine OpenAPI call: a non-2xx status or an error envelope.
type APIError struct {
	HTTPStatus int
	Code       string
	CodeN      int64
	RequestID  string
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("volcengine api: http %d, code %q (%d), request id %q: %s",
		e.HTTPStatus, e.Code, e.CodeN, e.RequestID, e.Message)
}

// caller implements dns.Caller in place of the SDK's VolcCaller: https only, the
// request's own context, and the HTTP status kept in APIError.
type caller struct {
	creds base.Credentials
	host  string // tests point it at an httptest TLS server; the scheme stays https
	hc    *http.Client
	log   *slog.Logger
}

var _ dns.Caller = (*caller)(nil)

func newCaller(cfg Config, accessKeyID, secretAccessKey string, log *slog.Logger) *caller {
	return &caller{
		creds: base.Credentials{
			AccessKeyID:     accessKeyID,
			SecretAccessKey: secretAccessKey,
			Service:         dns.ServiceName,
			Region:          cfg.Region,
		},
		host: cfg.Host,
		hc:   &http.Client{}, // no client timeout: the context bounds each call
		log:  log,
	}
}

// Do sends r, built by the SDK with a path-only URL, and returns a response whose body
// is the envelope's Result.
func (c *caller) Do(r *http.Request) (*http.Response, error) {
	r.URL.Scheme, r.URL.Host, r.Host = "https", c.host, c.host
	q := r.URL.Query()
	q.Set("Version", apiVersion)
	r.URL.RawQuery = q.Encode()
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	action := q.Get("Action")
	r = c.creds.Sign(r)

	resp, err := c.hc.Do(r)
	if err != nil {
		return nil, fmt.Errorf("volcengine %s: %w", action, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))
	if err != nil {
		return nil, fmt.Errorf("volcengine %s: read response: %w", action, err)
	}

	var top dns.TopResponse
	jsonErr := json.Unmarshal(body, &top)
	meta := top.ResponseMetadata
	c.log.Debug("volcengine api call", "action", action, "status", resp.StatusCode,
		"request_id", meta.RequestID, "code", meta.Error.Code)
	if meta.Error.Code != "" || resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := meta.Error.Message
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, &APIError{HTTPStatus: resp.StatusCode, Code: meta.Error.Code, CodeN: meta.Error.CodeN,
			RequestID: meta.RequestID, Message: msg}
	}
	if jsonErr != nil {
		return nil, fmt.Errorf("volcengine %s: decode response (request id %q): %w", action, meta.RequestID, jsonErr)
	}
	result := []byte(top.Result)
	if len(result) == 0 {
		result = []byte("null")
	}
	return &http.Response{StatusCode: resp.StatusCode, Header: resp.Header, Request: r,
		Body: io.NopCloser(bytes.NewReader(result))}, nil
}

// classify marks retryable API errors (HTTP 429/5xx, throttling and internal codes) and
// network errors with webhook.Retryable, and returns everything else unchanged.
func classify(err error) error {
	if err == nil {
		return nil
	}
	if ae, ok := errors.AsType[*APIError](err); ok {
		if webhook.IsRetryableStatus(ae.HTTPStatus) || slices.Contains(retryableCodes, ae.Code) {
			return webhook.Retryable(err)
		}
		return err
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return webhook.Retryable(err)
	}
	return err
}

// hasCode reports whether err carries the Volcengine error code.
func hasCode(err error, code string) bool {
	ae, ok := errors.AsType[*APIError](err)
	return ok && ae.Code == code
}
