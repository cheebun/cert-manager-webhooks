# Solver testdata directory

Manual integration run against the real DNSPod API (maintainer, from a server).

Use a DNSPod sub-account SecretId/SecretKey with DNS permissions only. Never commit it, and
never reuse the cluster's issuer Secret: put the values in the environment or in a
git-ignored `testdata/*.local/` directory.

The test zone must not have a `*` record (CNAME or any wildcard covering the test names):
DNSPod answers `_acme-challenge` queries through the wildcard, so DNS checks fail even when
the records are right. The API-level conformance suite is not affected.

The suite creates and deletes TXT records under random `_acme-challenge.cmwtest-*` names
only, and deletes only the values it created.

```sh
# From webhooks/tencent: TXT store conformance suite (Consistency 30s)
TENCENTCLOUD_SECRET_ID=… TENCENTCLOUD_SECRET_KEY=… TEST_ZONE_NAME=example.com. \
  GOWORK=off go test -tags integration -count=1 -v -run TestConformanceIntegration ./dnspod
```

Record the error codes DNSPod actually returns for a duplicate `CreateRecord`
(`InvalidParameter.DomainRecordExist` expected) and a `DeleteRecord` of an already deleted
record (`InvalidParameter.RecordIdInvalid` expected); they are pinned in `dnspod/client.go`.

cert-manager's acmetest (`RunBasic`, `RunExtended`) runs from `main_test.go`. Copy this
directory to `testdata/tencent.local/` (git-ignored), put the real sub-account values in
`credentials.yaml` there, then:

```sh
# From webhooks/tencent
TEST_ZONE_NAME=example.com. TEST_MANIFEST_PATH=testdata/tencent.local \
  GOWORK=off go test -tags integration -count=1 -v -run TestRunsSuite .
```
