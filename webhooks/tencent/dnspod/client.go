// SPDX-License-Identifier: MIT

package dnspod

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	terrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	dnspod "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/dnspod/v20210323"
)

// DNSPod API 3.0 (version 2021-03-23) error codes and limits, from:
//
//	DescribeRecordList https://cloud.tencent.com/document/api/1427/56166
//	CreateRecord       https://cloud.tencent.com/document/api/1427/56180
//	DeleteRecord       https://cloud.tencent.com/document/api/1427/56176
//	Error codes        https://cloud.tencent.com/document/api/1427/56192
const (
	codeNoDataOfRecord  = "ResourceNotFound.NoDataOfRecord"    // 记录列表为空 (list, delete)
	codeRecordExists    = "InvalidParameter.DomainRecordExist" // 记录已经存在 (create)
	codeRecordIDInvalid = "InvalidParameter.RecordIdInvalid"   // 记录编号错误 (delete of a gone record)
	maxLimit            = 3000                                 // DescribeRecordList: 当前Limit最大支持3000
)

// Client-side codes of tencentcloud-sdk-go (common/client.go, common/http/response.go).
const (
	sdkNetworkError = "ClientError.NetworkError"
	sdkHTTPStatus   = "ClientError.HttpStatusCodeError"
)

// retryCodes are the throttling codes (1427/56192), InternalError and network errors.
var retryCodes = []string{
	"RequestLimitExceeded",
	"RequestLimitExceeded.RequestLimitExceeded",
	"RequestLimitExceeded.UinLimitExceeded",
	"RequestLimitExceeded.IPLimitExceeded",
	"RequestLimitExceeded.GlobalRegionUinLimitExceeded",
	"InternalError",
	sdkNetworkError,
}

// The SDK reports an HTTP status only as text: "...http status code: 503 ..." for a
// non-200 JSON reply, or statusTransport's "http status 503" inside a network error.
var statusRe = regexp.MustCompile(`http status (?:code: )?(\d{3})`)

// statusTransport turns a retryable HTTP status into a transport error. The SDK parses
// the body as JSON before it looks at the status, so a gateway's 502 page would
// otherwise surface as a permanent ClientError.ParseJsonError without the status.
type statusTransport struct{ base http.RoundTripper }

func (t statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err == nil && webhook.IsRetryableStatus(resp.StatusCode) {
		_ = resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
	return resp, err //nolint:wrapcheck // transport errors pass through unchanged
}

// statusError is what statusTransport returns. SDK v1.3.226+ keeps it as the cause of
// ClientError.NetworkError (reachable with errors.As) instead of copying its text.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("http status %d", int(e)) }

// APIError is a DNSPod or SDK error. Message is dropped for SDK client errors, whose
// text can carry the raw response body and with it TXT values.
type APIError struct {
	Code, Message, RequestID string
	Status                   int // HTTP status of a non-200 response, else 0
}

func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("dnspod api: " + e.Code)
	if e.Status != 0 {
		fmt.Fprintf(&b, " (http %d)", e.Status)
	}
	if e.Message != "" {
		b.WriteString(": " + e.Message)
	}
	if e.RequestID != "" {
		b.WriteString(" (request " + e.RequestID + ")")
	}
	return b.String()
}

// classify turns an SDK error into an *APIError, marked with webhook.Retryable when
// worth retrying. Other errors are returned unchanged.
func classify(err error) error {
	sdk, ok := errors.AsType[*terrors.TencentCloudSDKError](err)
	if !ok {
		return err
	}
	e := &APIError{Code: sdk.Code, Message: sdk.Message, RequestID: sdk.RequestId}
	if strings.HasPrefix(e.Code, "ClientError.") && e.Code != sdkNetworkError {
		e.Message = ""
	}
	if se, ok := errors.AsType[statusError](err); ok {
		e.Status = int(se)
	} else if m := statusRe.FindStringSubmatch(sdk.Message); (e.Code == sdkHTTPStatus || e.Code == sdkNetworkError) && m != nil {
		e.Status, _ = strconv.Atoi(m[1])
	}
	if slices.Contains(retryCodes, e.Code) || webhook.IsRetryableStatus(e.Status) {
		return webhook.Retryable(e)
	}
	return e
}

// isCode reports whether err carries one of the DNSPod error codes.
func isCode(err error, codes ...string) bool {
	e, ok := errors.AsType[*APIError](err)
	return ok && slices.Contains(codes, e.Code)
}

// newStore builds a store with its own SDK client; clients are never shared between
// requests, so no credential outlives the request that loaded it.
func (s *Solver) newStore(secretID, secretKey, recordLine string, log *slog.Logger) (*store, error) {
	cp := profile.NewClientProfile()
	cp.HttpProfile.ReqTimeout = int(webhook.CallTimeout / time.Second)
	if s.endpoint != "" {
		cp.HttpProfile.Endpoint = s.endpoint
	}
	if s.scheme != "" {
		cp.HttpProfile.Scheme = s.scheme
	}
	api, err := dnspod.NewClient(common.NewCredential(secretID, secretKey), "", cp)
	if err != nil {
		return nil, fmt.Errorf("dnspod: creating client: %w", err)
	}
	api.WithHttpTransport(statusTransport{base: http.DefaultTransport})
	return &store{api: api, line: recordLine, policy: s.policy, log: log}, nil
}
