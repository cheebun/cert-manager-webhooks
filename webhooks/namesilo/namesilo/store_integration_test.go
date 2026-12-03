// SPDX-License-Identifier: MIT

//go:build integration

package namesilo

import (
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

// TestConformanceIntegration runs the TXT contract against the real API (replaces the old
// add/list/delete integration tests). See testdata/namesilo/README.md.
func TestConformanceIntegration(t *testing.T) {
	key, zone := os.Getenv("NAMESILO_API_KEY"), os.Getenv("TEST_ZONE_NAME")
	if key == "" || zone == "" {
		t.Skip("NAMESILO_API_KEY and TEST_ZONE_NAME must be set")
	}
	webhooktest.Run(t, func(*testing.T) webhook.TXTStore {
		return &store{c: &client{key: key, baseURL: defaultBaseURL, http: &http.Client{}, policy: webhook.DefaultPolicy}}
	}, webhooktest.Options{Zone: zone, TTL: ttl, Consistency: 30 * time.Second})
}
