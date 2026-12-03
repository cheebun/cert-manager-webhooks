# alidns

cert-manager DNS01 webhook solver for [Alibaba Cloud DNS](https://www.alibabacloud.com/product/dns)
(solver name `alidns`). It adds the challenge TXT record with `AddDomainRecord` and
deletes only that record with `DeleteDomainRecord`, leaving other TXT values on the name
alone. Install, credentials, configuration and troubleshooting are in the chart README:
[charts/alidns-webhook/README.md](../../charts/alidns-webhook/README.md).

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

Unit tests run against an `httptest` fake of the Alidns API (`alidns/fake_test.go`).
The integration test (`alidns/store_integration_test.go`) needs a real RAM AccessKey and a
test zone; see [testdata/alidns/README.md](testdata/alidns/README.md).
