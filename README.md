# cert-manager-webhooks

A monorepo of [cert-manager](https://cert-manager.io/) DNS01 webhook solvers for multiple DNS providers.

## Providers

| Provider | Directory | Chart |
|----------|-----------|-------|
| [Alibaba Cloud DNS](https://www.alibabacloud.com/product/dns) | `webhooks/alidns/` | [`alidns-webhook`](charts/alidns-webhook/README.md) |
| [NameSilo](https://www.namesilo.com/) | `webhooks/namesilo/` | [`namesilo-webhook`](charts/namesilo-webhook/README.md) |
| [Spaceship](https://www.spaceship.com/) | `webhooks/spaceship/` | [`spaceship-webhook`](charts/spaceship-webhook/README.md) |
| [Tencent Cloud DNSPod](https://cloud.tencent.com/product/cns) | `webhooks/tencent/` | [`tencent-webhook`](charts/tencent-webhook/README.md) |
| [Volcengine TrafficRoute DNS](https://www.volcengine.com/product/TrafficRoute) | `webhooks/volcengine/` | [`volcengine-webhook`](charts/volcengine-webhook/README.md) |

## Architecture

Each provider is an independent Go module with its own `go.mod`, Dockerfile, and Helm chart.
Shared webhook plumbing lives in `pkg/webhook`, which providers use through a relative
`replace`. A Go workspace (`go.work`) enables local cross-module development; CI builds each
module with `GOWORK=off`.

```
pkg/webhook/               # Shared module: retry, timeouts, TXT and secret helpers
└── webhooktest/           # Shared test helpers
webhooks/<provider>/       # One module per provider
├── main.go                # Entrypoint
├── <pkg>/                 # Provider package (e.g. alidns, dnspod)
│   ├── config.go          # Solver config decoding and validation
│   ├── client.go          # DNS API client
│   ├── store.go           # TXT record operations
│   └── solver.go          # DNS01 Present/CleanUp
└── Dockerfile
charts/<provider>-webhook/ # Helm chart
```

## Install

Charts are published to a Helm repository on GitHub Pages and as OCI artifacts at
`oci://ghcr.io/cheebun/cert-manager-webhooks/charts/<provider>-webhook`. Set `groupName` to a domain you
own; the issuer must use the same value.

```bash
helm repo add cert-manager-webhooks https://cheebun.github.io/cert-manager-webhooks
helm install namesilo-webhook cert-manager-webhooks/namesilo-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com

# or, from the OCI registry
helm install namesilo-webhook oci://ghcr.io/cheebun/cert-manager-webhooks/charts/namesilo-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: letsencrypt
spec:
  acme:
    server: https://acme-v02.api.letsencrypt.org/directory
    email: admin@example.com
    privateKeySecretRef:
      name: letsencrypt-account-key
    solvers:
      - dns01:
          webhook:
            groupName: acme.example.com
            solverName: namesilo
            config:
              apiKey:
                name: namesilo-credentials
                key: apiKey
```

Each provider's solver config is documented in its `<pkg>/config.go`.

## Quick Start

```bash
go work sync
cd webhooks/alidns && go run .
```

## License

[MIT License](LICENSE)
