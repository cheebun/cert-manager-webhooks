# Spaceship integration test

The unit tests run against an httptest fake of the Spaceship API. This test runs the
`webhooktest` conformance suite against the real API instead. It is manual: run it from
a server, on a zone used only for testing.

1. In the Spaceship API manager, create an API key with the `dnsrecords:read` and
   `dnsrecords:write` scopes only.
2. Pick a test zone with no wildcard (`*`) record. The suite creates and deletes
   `_acme-challenge.cmwtest-<random>` TXT records under it and touches nothing else.
3. From `webhooks/spaceship`:

   ```sh
   TEST_ZONE_NAME=example.com. \
   SPACESHIP_API_KEY=... SPACESHIP_API_SECRET=... \
   GOWORK=off go test -tags integration -count=1 -v -run TestIntegration ./spaceship
   ```

Keep real credentials in environment variables or in a git-ignored `testdata/*.local/`
directory, never in a committed file. The API allows 300 requests per 300 seconds and
answers 429 above that; the store retries 429 up to four attempts.

What to record after a run (spec items S1/S2): whether a `GET` without `skip` is
rejected, and whether `name`/`type` query parameters are ignored. The rewrite is safe
either way: it always sends `take` and `skip`, filters on the client, and sends one TXT
item per `DELETE`.
