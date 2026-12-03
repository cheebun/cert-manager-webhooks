// SPDX-License-Identifier: MIT

// Package webhooktest holds the conformance suite every webhook.TXTStore must pass, and
// MemStore, an in-memory TXTStore for tests that do not need a real DNS API.
//
// Unit tests run the suite against the provider's real store code pointed at an
// httptest fake of the provider's API. Set PageProbe above the fake's page size so the
// list-paginates case runs:
//
//	func TestConformance(t *testing.T) {
//		webhooktest.Run(t, func(t *testing.T) webhook.TXTStore {
//			srv := httptest.NewServer(newFakeAPI())
//			t.Cleanup(srv.Close)
//			return newStore(srv.Client(), srv.URL)
//		}, webhooktest.Options{PageProbe: 7})
//	}
//
// Integration tests, in a file built only with the integration tag, run the same suite
// against the real API on a test zone. Set Zone to that zone and Consistency to how long
// the API may take to show a write, for example 30 * time.Second.
//
// Every case uses fresh random names and values under Zone, never the zone apex with the
// default NewName. After each case Run deletes the records whose values the case
// created, and only those, so the suite is safe to point at a zone that holds other
// records. Use Cases to run single checks, for example against a deliberately broken
// store.
package webhooktest
