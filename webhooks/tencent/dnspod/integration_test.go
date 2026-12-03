// SPDX-License-Identifier: MIT

//go:build integration

package dnspod

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

// TestConformanceIntegration runs the conformance suite against the real DNSPod API.
// See testdata/tencent/README.md. It touches only random _acme-challenge.cmwtest-* names.
func TestConformanceIntegration(t *testing.T) {
	id, key, zone := os.Getenv("TENCENTCLOUD_SECRET_ID"), os.Getenv("TENCENTCLOUD_SECRET_KEY"), os.Getenv("TEST_ZONE_NAME")
	if id == "" || key == "" || zone == "" {
		t.Skip("set TENCENTCLOUD_SECRET_ID, TENCENTCLOUD_SECRET_KEY and TEST_ZONE_NAME")
	}
	if !strings.HasSuffix(zone, ".") {
		zone += "."
	}
	s := NewSolver()
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		st, err := s.newStore(id, key, defaultRecordLine, s.log)
		if err != nil {
			t.Fatalf("newStore: %v", err)
		}
		return st
	}, webhooktest.Options{Zone: zone, Consistency: 30 * time.Second})
}
