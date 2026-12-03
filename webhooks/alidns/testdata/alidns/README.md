# alidns real-API integration

Unit tests run against an httptest fake and need nothing here. This describes the manual
run against the real Alibaba Cloud DNS API.

Use a test zone hosted on Alibaba Cloud DNS that holds no `*` record, and a RAM
sub-account AccessKey limited to DNS (`AliyunDNSFullAccess` or narrower). Run from a
server, not from a workstation whose DNS goes through a proxy.

```sh
export WEBHOOK_ACCESS_KEY_ID=...        # RAM AccessKey ID
export WEBHOOK_ACCESS_KEY_SECRET=...    # RAM AccessKey secret
export WEBHOOK_DOMAIN_NAME=example.com  # test zone, no trailing dot
export WEBHOOK_REGION=                  # optional, e.g. cn-hangzhou; empty uses dns.aliyuncs.com

cd webhooks/alidns
GOWORK=off go test -tags integration -count=1 -v -run TestConformanceReal ./alidns/
```

The suite creates records under `_acme-challenge.cmwtest-<random>.<zone>` and deletes only
the values it created. Keep real values in environment variables, never in files under
the repository.
