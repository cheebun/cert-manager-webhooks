# Volcengine integration tests

The unit tests run against an httptest fake of the Volcengine DNS OpenAPI. These two
tests run against the real API instead. They are manual and need:

- a sub-account AccessKey whose policy allows only Volcengine DNS (`ListZones`,
  `ListRecords`, `CreateRecord`, `DeleteRecord`);
- a test zone hosted on Volcengine DNS with no wildcard (`*`) record, CNAME included. A
  wildcard answers every `_acme-challenge` query and the tests cannot see their TXT
  records. The tests create and delete `_acme-challenge` TXT records only;
- a server to run on. acmetest makes real DNS queries; a workstation whose DNS goes
  through a proxy returns fake answers.

Never commit real values. Keep them in environment variables and in
`testdata/volcengine.local/`, which `.gitignore` excludes:

```sh
cd webhooks/volcengine
mkdir -p testdata/volcengine.local
cp testdata/volcengine/config.json testdata/volcengine.local/
cp testdata/volcengine/credentials.yaml testdata/volcengine.local/
# edit testdata/volcengine.local/credentials.yaml: put the real AccessKey ID and secret
# under stringData
```

Run both tests (the zone name ends with a dot):

```sh
VOLC_ACCESSKEY=... VOLC_SECRETKEY=... TEST_ZONE_NAME=example.com. \
TEST_MANIFEST_PATH=testdata/volcengine.local \
GOWORK=off go test -tags integration -count=1 -v ./...
```

`TestIntegration_Conformance` (`./volcengine`) runs the `webhooktest` suite with
`VOLC_ACCESSKEY` and `VOLC_SECRETKEY`. `TestRunsSuite` (`.`) runs cert-manager's acmetest
`RunBasic` and `RunExtended` with the Secret and config from `TEST_MANIFEST_PATH`
(default `testdata/volcengine`, which holds placeholders only). Each test skips when its
variables are unset.

After a run, record in the spec whether the duplicate (`ErrDBDuplicated`), not-found
(`ErrDBNotFound`) and throttling (`FlowLimitExceeded`) codes matched; the debug log shows
each call's code and request ID.
