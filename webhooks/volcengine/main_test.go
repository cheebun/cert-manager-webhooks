// SPDX-License-Identifier: MIT

//go:build integration

package main

import (
	"cmp"
	"os"
	"testing"

	acmetest "github.com/cert-manager/cert-manager/test/acme"

	"github.com/cheebun/cert-manager-webhooks/webhooks/volcengine/volcengine"
)

// TestRunsSuite runs cert-manager's acmetest against the real API. See
// testdata/volcengine/README.md.
func TestRunsSuite(t *testing.T) {
	zone := os.Getenv("TEST_ZONE_NAME")
	if zone == "" {
		t.Skip("set TEST_ZONE_NAME and TEST_MANIFEST_PATH")
	}
	fixture := acmetest.NewFixture(volcengine.NewSolver(),
		acmetest.SetResolvedZone(zone),
		acmetest.SetAllowAmbientCredentials(false),
		acmetest.SetManifestPath(cmp.Or(os.Getenv("TEST_MANIFEST_PATH"), "testdata/volcengine")),
	)
	fixture.RunBasic(t)
	fixture.RunExtended(t)
}
