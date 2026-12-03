// SPDX-License-Identifier: MIT

//go:build integration

package spaceship

import (
	"os"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
)

// TestIntegration_Conformance runs the conformance suite against the real API on a test
// zone. See testdata/spaceship/README.md.
func TestIntegration_Conformance(t *testing.T) {
	zone, key, secret := os.Getenv("TEST_ZONE_NAME"), os.Getenv("SPACESHIP_API_KEY"), os.Getenv("SPACESHIP_API_SECRET")
	if zone == "" || key == "" || secret == "" {
		t.Skip("set TEST_ZONE_NAME, SPACESHIP_API_KEY and SPACESHIP_API_SECRET")
	}
	webhooktest.Run(t, func(*testing.T) webhook.TXTStore {
		return newStore(newClient(defaultHTTPClient, defaultBaseURL, key, secret), webhook.DefaultPolicy)
	}, webhooktest.Options{Zone: zone, Consistency: 30 * time.Second})
}
