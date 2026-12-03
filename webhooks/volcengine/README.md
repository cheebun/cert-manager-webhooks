# volcengine

cert-manager DNS01 webhook solver for [Volcengine DNS](https://www.volcengine.com/product/TrafficRoute)
(solver name `volcengine`). It looks the zone up with `ListZones`, adds the challenge TXT
record with `CreateRecord` and deletes only that record with `DeleteRecord`, leaving other
TXT values on the name alone. Install, credentials, configuration and troubleshooting are
in the chart README:
[charts/volcengine-webhook/README.md](../../charts/volcengine-webhook/README.md).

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

Unit tests run against an `httptest` fake of the Volcengine DNS OpenAPI
(`volcengine/fake_test.go`). The integration tests
(`volcengine/store_integration_test.go` and the `acmetest` run in `main_test.go`) need a
real sub-account AccessKey and a test zone; see
[testdata/volcengine/README.md](testdata/volcengine/README.md).
