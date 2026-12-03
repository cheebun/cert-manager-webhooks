# tencent

cert-manager DNS01 webhook solver for [Tencent Cloud DNSPod](https://cloud.tencent.com/product/cns)
(solver name `dnspod`, package `dnspod`). It adds the challenge TXT record with
`CreateRecord` and deletes only that record with `DeleteRecord`, leaving other TXT values
on the name alone. Install, credentials, configuration, troubleshooting and migration from
`imroc/cert-manager-webhook-dnspod` are in the chart README:
[charts/tencent-webhook/README.md](../../charts/tencent-webhook/README.md).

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

Unit tests run against an `httptest` fake of the DNSPod API (`dnspod/fake_test.go`).
The integration tests (`dnspod/integration_test.go` and the `acmetest` run in
`main_test.go`) need a real sub-account key and a test zone; see
[testdata/tencent/README.md](testdata/tencent/README.md).
