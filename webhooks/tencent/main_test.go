// SPDX-License-Identifier: MIT

//go:build integration

package main

import (
	"os"
	"testing"

	acmetest "github.com/cert-manager/cert-manager/test/acme"
	"github.com/cheebun/cert-manager-webhooks/webhooks/tencent/dnspod"
)

// TestRunsSuite runs cert-manager's acmetest against the real DNSPod API. See
// testdata/tencent/README.md.
func TestRunsSuite(t *testing.T) { //nolint:paralleltest
	zone := os.Getenv("TEST_ZONE_NAME")
	if zone == "" {
		t.Skip("TEST_ZONE_NAME not set")
	}
	manifests := os.Getenv("TEST_MANIFEST_PATH")
	if manifests == "" {
		manifests = "testdata/tencent"
	}
	fixture := acmetest.NewFixture(dnspod.NewSolver(),
		acmetest.SetResolvedZone(zone),
		acmetest.SetAllowAmbientCredentials(false),
		acmetest.SetManifestPath(manifests),
		acmetest.SetDNSServer("119.29.29.29:53"), // DNSPod public resolver
	)
	fixture.RunBasic(t)
	fixture.RunExtended(t)
}
