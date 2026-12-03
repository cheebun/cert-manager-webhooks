// SPDX-License-Identifier: MIT

//go:build integration

package volcengine

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/volcengine/volc-sdk-golang/service/dns"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

// TestIntegration_Conformance runs the conformance suite against the real API on a test
// zone. See testdata/volcengine/README.md.
func TestIntegration_Conformance(t *testing.T) {
	zone, ak, sk := os.Getenv("TEST_ZONE_NAME"), os.Getenv("VOLC_ACCESSKEY"), os.Getenv("VOLC_SECRETKEY")
	if zone == "" || ak == "" || sk == "" {
		t.Skip("set TEST_ZONE_NAME, VOLC_ACCESSKEY and VOLC_SECRETKEY")
	}
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		log, level := newLogger(os.Stderr)
		level.Set(slog.LevelDebug)
		cfg := Config{Region: defaultRegion, Host: defaultHost, TTL: defaultTTL}
		return newStore(dns.NewClient(newCaller(cfg, ak, sk, log)), log)
	}, webhooktest.Options{Zone: zone, Consistency: 30 * time.Second})
}
