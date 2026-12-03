// SPDX-License-Identifier: MIT

//go:build integration

package alidns

import (
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook/webhooktest"
	"github.com/stretchr/testify/require"
)

// TestConformanceReal runs the conformance suite against the real Alidns API. It replaces
// v1's alidns_test.go and keeps its environment variables; see testdata/alidns/README.md.
func TestConformanceReal(t *testing.T) {
	id, secret := os.Getenv("WEBHOOK_ACCESS_KEY_ID"), os.Getenv("WEBHOOK_ACCESS_KEY_SECRET")
	zone := os.Getenv("WEBHOOK_DOMAIN_NAME")
	if id == "" || secret == "" || zone == "" {
		t.Skip("WEBHOOK_ACCESS_KEY_ID, WEBHOOK_ACCESS_KEY_SECRET and WEBHOOK_DOMAIN_NAME must be set")
	}
	webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
		s, err := newStore(endpointFor(os.Getenv("WEBHOOK_REGION")), "https", id, secret,
			slog.New(slog.NewJSONHandler(io.Discard, nil)))
		require.NoError(t, err)
		return s
	}, webhooktest.Options{Zone: zone + ".", Consistency: 30 * time.Second, PageProbe: 3})
}
