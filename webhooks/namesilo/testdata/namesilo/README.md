# Solver testdata directory

Get an API key from the NameSilo API Manager. Never commit it: put it in the environment
or in a git-ignored `testdata/*.local/` directory.

Integration tests (real API, a zone you own; they create and delete TXT records under
`_acme-challenge.cmwtest-*` names only):

```sh
# TXT store conformance suite
NAMESILO_API_KEY=… TEST_ZONE_NAME=example.com. go test -tags integration -count=1 -v -run TestConformanceIntegration ./namesilo

# cert-manager acmetest: put the base64 key into namesilo-api-key.yaml first
TEST_ZONE_NAME=example.com. go test -tags integration -count=1 -v -run TestRunsSuite .
```
