# namesilo

cert-manager DNS01 webhook solver for [NameSilo](https://www.namesilo.com/) DNS (solver
name `namesilo`). It adds the challenge TXT record with `dnsAddRecord` and deletes only
that record with `dnsDeleteRecord`, leaving other TXT values on the name alone. Install,
credentials, configuration and troubleshooting are in the chart README:
[charts/namesilo-webhook/README.md](../../charts/namesilo-webhook/README.md).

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

Unit tests run against an `httptest` fake of the NameSilo API (`namesilo/fake_test.go`).
The integration tests (`namesilo/store_integration_test.go` and the `acmetest` run in
`main_test.go`) need a real API key and a test zone; see
[testdata/namesilo/README.md](testdata/namesilo/README.md).
