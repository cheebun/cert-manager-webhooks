// SPDX-License-Identifier: MIT

package spaceship

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const defaultBaseURL = "https://spaceship.dev/api"

// item is one resource record as the API sends and accepts it. Records of other types
// decode with an empty Value; the store filters them out.
type item struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
	TTL   int    `json:"ttl,omitempty"`
}

// APIError is a non-2xx answer from the Spaceship API.
type APIError struct {
	Status      int
	Code        string // spaceship-error-code header
	OperationID string // spaceship-operation-id header, for Spaceship support
	Detail      string // problem+json detail, TXT value redacted
}

func (e *APIError) Error() string {
	return fmt.Sprintf("spaceship API: HTTP %d %s (operation %s): %s", e.Status, e.Code, e.OperationID, e.Detail)
}

// client calls /v1/dns/records/{domain}. Errors worth retrying are marked with
// webhook.Retryable: transport errors and the statuses webhook.IsRetryableStatus accepts.
type client struct {
	hc                   *http.Client
	baseURL, key, secret string
}

func newClient(hc *http.Client, baseURL, key, secret string) *client {
	return &client{hc: hc, baseURL: strings.TrimSuffix(baseURL, "/"), key: key, secret: secret}
}

// list returns one page of the zone, every type, and the zone's total record count.
func (c *client) list(ctx context.Context, domain string, take, skip int) ([]item, int, error) {
	var resp struct {
		Items []item `json:"items"`
		Total int    `json:"total"`
	}
	q := url.Values{"take": {strconv.Itoa(take)}, "skip": {strconv.Itoa(skip)}}
	err := c.do(ctx, http.MethodGet, domain, q, nil, "", &resp)
	return resp.Items, resp.Total, err
}

// put adds it; force stays false so the API's conflict checker stays on.
func (c *client) put(ctx context.Context, domain string, it item) error {
	body := struct {
		Force bool   `json:"force"`
		Items []item `json:"items"`
	}{Items: []item{it}}
	return c.do(ctx, http.MethodPut, domain, nil, body, it.Value, nil)
}

// delete removes exactly it.
func (c *client) delete(ctx context.Context, domain string, it item) error {
	return c.do(ctx, http.MethodDelete, domain, nil, []item{it}, it.Value, nil)
}

// do sends one request and decodes a 2xx JSON answer into out (if not nil). redact is
// removed from the API's error detail, which may echo the request.
func (c *client) do(ctx context.Context, method, domain string, q url.Values, body any, redact string, out any) error {
	u := c.baseURL + "/v1/dns/records/" + url.PathEscape(domain)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("spaceship: encode %s request: %w", method, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return fmt.Errorf("spaceship: build %s request: %w", method, err)
	}
	req.Header.Set("X-API-Key", c.key)
	req.Header.Set("X-API-Secret", c.secret)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return webhook.Retryable(err) // *url.Error: carries the URL, never the headers
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &APIError{
			Status:      resp.StatusCode,
			Code:        resp.Header.Get("spaceship-error-code"),
			OperationID: resp.Header.Get("spaceship-operation-id"),
			Detail:      detail(resp.Body),
		}
		if redact != "" {
			e.Detail = strings.ReplaceAll(e.Detail, redact, "[redacted]")
		}
		if webhook.IsRetryableStatus(resp.StatusCode) {
			return webhook.Retryable(e)
		}
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("spaceship: decode %s response: %w", method, err)
	}
	return nil
}

// detail returns the problem+json detail, or the start of a body that is not one.
func detail(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	var p struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(b, &p) == nil && p.Detail != "" {
		return p.Detail
	}
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
