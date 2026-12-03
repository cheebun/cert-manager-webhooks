// SPDX-License-Identifier: MIT

package namesilo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const defaultBaseURL = "https://www.namesilo.com/api"

// Reply codes from https://www.namesilo.com/api-reference/response-codes (checked
// 2026-12-03). NameSilo has no dedicated "duplicate record" or "record not found" code;
// both surface as the generic 280, which the store disambiguates by listing.
const (
	replyOK                   = 300 // Successful API operation
	replyRegistryNotResponds  = 115 // Central Registry Not Responding - try again later
	replyDNSModificationError = 280 // DNS modification error
	replyRequestInProgress    = 400 // Existing API request is still processing - re-submit
)

// maxBody bounds a response body; a whole-zone list is far below it.
const maxBody = 8 << 20

// client calls the NameSilo API. The key travels in the query string, as the API
// requires, so no error built here may contain the request URL.
type client struct {
	key, baseURL string
	http         *http.Client
	policy       webhook.Policy
}

// APIError is a NameSilo call that got an answer other than success: a non-200 HTTP
// status (Code empty), or a reply code other than 300.
type APIError struct {
	Op     string
	Status int
	Code   string
	Detail string
}

func (e *APIError) Error() string {
	if e.Status != http.StatusOK {
		return fmt.Sprintf("namesilo %s: HTTP %d", e.Op, e.Status)
	}
	return fmt.Sprintf("namesilo %s: reply code %s: %s", e.Op, e.Code, e.Detail)
}

func (e *APIError) isCode(code int) bool { return e.Code == strconv.Itoa(code) }

func (e *APIError) retryable() bool {
	return webhook.IsRetryableStatus(e.Status) || e.isCode(replyRegistryNotResponds) || e.isCode(replyRequestInProgress)
}

// replyCode accepts the code as a JSON number (documented) or a string (seen in practice).
type replyCode string

func (c *replyCode) UnmarshalJSON(b []byte) error {
	*c = replyCode(strings.Trim(string(b), `"`))
	return nil
}

type resourceRecord struct {
	ID    string `json:"record_id"`
	Type  string `json:"type"`
	Host  string `json:"host"`
	Value string `json:"value"`
}

type reply struct {
	Code           replyCode        `json:"code"`
	Detail         string           `json:"detail"`
	ResourceRecord []resourceRecord `json:"resource_record"`
}

// call runs op with params under the retry policy; each attempt gets its own call timeout.
func (c *client) call(ctx context.Context, op string, params url.Values) (reply, error) {
	var out reply
	err := webhook.Do(ctx, c.policy, func(ctx context.Context) error {
		ctx, cancel := webhook.WithCallTimeout(ctx)
		defer cancel()
		var err error
		out, err = c.once(ctx, op, params)
		return err
	})
	return out, err
}

// once makes one request. Transport errors and retryable API errors are marked with
// webhook.Retryable.
func (c *client) once(ctx context.Context, op string, params url.Values) (reply, error) {
	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	q.Set("version", "1")
	q.Set("type", "json")
	q.Set("key", c.key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/"+op+"?"+q.Encode(), nil)
	if err != nil {
		return reply{}, fmt.Errorf("namesilo %s: build request: %s", op, redact(err.Error(), c.key))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// *url.Error's text holds the full URL, key included (N1): keep only its cause.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return reply{}, webhook.Retryable(fmt.Errorf("namesilo %s: %w", op, err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return reply{}, classify(&APIError{Op: op, Status: resp.StatusCode})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return reply{}, webhook.Retryable(fmt.Errorf("namesilo %s: read response: %w", op, err))
	}
	var env struct {
		Reply reply `json:"reply"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return reply{}, fmt.Errorf("namesilo %s: decode response: %w", op, err)
	}
	if env.Reply.Code != replyCode(strconv.Itoa(replyOK)) {
		return reply{}, classify(&APIError{Op: op, Status: resp.StatusCode, Code: string(env.Reply.Code), Detail: redact(env.Reply.Detail, c.key)})
	}
	return env.Reply, nil
}

// classify marks retryable API errors for webhook.Do; everything else is permanent.
func classify(e *APIError) error {
	if e.retryable() {
		return webhook.Retryable(e)
	}
	return e
}

// redact removes the key from s, in case a URL or the API echoes it.
func redact(s, key string) string {
	if key == "" {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, key, "REDACTED"), url.QueryEscape(key), "REDACTED")
}
