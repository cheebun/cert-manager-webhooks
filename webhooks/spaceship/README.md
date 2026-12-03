# spaceship

cert-manager DNS01 webhook solver for [Spaceship](https://www.spaceship.com/) DNS (solver
name `spaceship`). It adds the challenge TXT record with `PUT /v1/dns/records/{domain}`
and deletes only that record with a single-item `DELETE`, leaving other TXT values on the
name alone. Install, credentials, configuration and troubleshooting are in the chart
README: [charts/spaceship-webhook/README.md](../../charts/spaceship-webhook/README.md).

## Development

Run from this directory; CI builds every module with `GOWORK=off`:

```bash
export GOWORK=off
go build ./...
go vet ./...
go vet -tags integration ./...
go mod tidy -diff
go test -race -count=1 -cover ./...
golangci-lint run --build-tags integration ./...
```

Unit tests run against an `httptest` fake of the Spaceship API (`spaceship/fake_test.go`).
The integration test (`spaceship/store_integration_test.go`) needs a real API key and
secret and a test zone; see [testdata/spaceship/README.md](testdata/spaceship/README.md).
