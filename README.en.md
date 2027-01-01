<div align="center">

# cert-manager-webhook-parspack

**Automatic Let's Encrypt (ACME DNS-01) certificates for domains whose DNS is hosted on ParsPack, via cert-manager.**

[![CI](https://github.com/hamedsabzian/cert-manager-webhook-parspack/actions/workflows/ci.yml/badge.svg)](https://github.com/hamedsabzian/cert-manager-webhook-parspack/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[فارسی](README.md) · **English**

</div>

> **Unofficial project.** It is not affiliated with, endorsed by, or supported by ParsPack. It only calls ParsPack's public CDN/DNS API.

## What is this?

[cert-manager](https://cert-manager.io) can issue TLS certificates from Let's Encrypt automatically, but to prove you own a domain with the **DNS-01** challenge it must create a temporary `_acme-challenge` TXT record in your DNS zone. cert-manager has no built-in support for ParsPack, so it needs a *webhook solver*.

This project is that webhook. It runs inside your Kubernetes cluster and, when cert-manager asks, it:

1. **creates** the challenge TXT record in your ParsPack zone,
2. **waits until every authoritative nameserver serves it**, so Let's Encrypt validates reliably,
3. **deletes** the record once the challenge is finished.

## Why use it?

- Issue **wildcard certificates** (`*.example.com`) for ParsPack-hosted domains, which HTTP-01 cannot do.
- Issue certificates for services that are **not reachable from the internet**.
- Fully automatic issuance **and renewal**, with no manual DNS edits.

## Features

- Implements the cert-manager external webhook interface (`Present` / `CleanUp`).
- **Propagation gate:** `Present` only succeeds after *all* authoritative nameservers (queried concurrently) return the TXT value. ParsPack's nameservers can lag by minutes, and a challenge accepted while one is stale fails Let's Encrypt's multi-vantage-point validation.
- **Bounded retries:** every handler runs under a 20 s budget (8 s per API request) so the extension apiserver never kills a handler mid-flight. `CleanUp`'s `DELETE` is attempted up to 4 times with exponential backoff, only for failures a retry can survive (transport errors, 5xx, 429, 408).
- **Idempotent:** a repeated `Present` does not pile up duplicate TXT values, and a repeated `CleanUp` is treated as success.
- **Safe with wildcards:** records are always addressed by their exact TXT content. `example.com` and `*.example.com` create two live challenges on the same host; deleting one never touches the other.
- **Zone UUID cache** (1 h), invalidated automatically when ParsPack answers `404`.
- Small, non-root container image with unit tests run during the build.

## How it works

```
Ingress / Certificate ──► cert-manager ──► ClusterIssuer (webhook solver "parspack")
                                                   │
                                                   ▼
                                       cert-manager-webhook-parspack
                                       │            │             │
                       find zone UUID  │  create    │  verify on  │  delete TXT
                       (ParsPack API)  │  TXT       │  every NS   │  (CleanUp)
                                       ▼            ▼             ▼
                                 ParsPack API   ParsPack API   authoritative DNS
```

See [docs/how-it-works.en.md](docs/how-it-works.en.md) for the full flow and design decisions.

## Requirements

- Kubernetes with [cert-manager](https://cert-manager.io) **v1.15 or newer** (built against v1.15.3).
- A domain whose nameservers are ParsPack's (`*.parspack.net`).
- A ParsPack CDN API token (ParsPack CDN dashboard → *Generate API token*).

> **Treat the API token as a credential.** According to ParsPack's dashboard it grants read access to stored private keys. Keep it in a Kubernetes `Secret`; never inline it in a `ClusterIssuer`.

## Installation

### 1. Build the image

Replace `registry.example.com/team` with your registry and project path.

```bash
git clone https://github.com/hamedsabzian/cert-manager-webhook-parspack.git
cd cert-manager-webhook-parspack
IMAGE=registry.example.com/team/cert-manager-webhook-parspack:0.1.0
docker build -t "$IMAGE" . && docker push "$IMAGE"
```

The build runs `go test ./...`; it fails if any test fails.

### 2. Deploy the webhook

This repository ships the webhook binary and image only. **It does not include a Helm chart or Kubernetes manifests yet.** Deploy the image the same way cert-manager's reference webhook is deployed — see [cert-manager/webhook-example](https://github.com/cert-manager/webhook-example/tree/master/deploy/example-webhook) and adapt it. In short, you need:

- a `Deployment` + `Service` running the image, with the environment variable **`GROUP_NAME`** set (required; the process panics without it) to an API group you own, e.g. `acme.example.com`;
- the `APIService` registration and webhook serving certificate, as in the reference chart;
- RBAC allowing the webhook's service account to **`get` the token Secret in its namespace** (normally `cert-manager`), plus the standard webhook RBAC from the reference chart.

Contributions of a Helm chart are very welcome — see [CONTRIBUTING.en.md](CONTRIBUTING.en.md).

### 3. Create the API token Secret

Use Bash to enter the token without recording it in your shell history. If you changed the [cluster resource namespace](https://cert-manager.io/docs/configuration/#cluster-resource-namespace), use that namespace for the Secret and RBAC.

```bash
read -rs -p 'ParsPack API token: ' PARSPACK_TOKEN && printf '\n'
printf '%s' "$PARSPACK_TOKEN" | kubectl -n cert-manager create secret generic parspack-api-token \
  --from-file=apiToken=/dev/stdin
unset PARSPACK_TOKEN
```

### 4. Create a ClusterIssuer

For a first test, edit the email and `groupName` in both issuers in [clusterissuer.yaml](examples/clusterissuer.yaml). Run `kubectl apply -f examples/clusterissuer.yaml`. Copy [certificate-wildcard.yaml](examples/certificate-wildcard.yaml) to `certificate-staging.yaml`. Set your domains, `spec.issuerRef.name` to `parspack-issuer-staging`, `metadata.name` to `example-com-staging` and `spec.secretName` to `example-com-staging-tls`.

```bash
kubectl apply -f certificate-staging.yaml
kubectl -n default get certificate example-com-staging -w
```

Once ready, use your domains in the original certificate example and apply it for production. The original uses `parspack-issuer` and stores the certificate in `example-com-tls`. The following examples show a production issuer and an alternative Ingress request.

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: parspack-issuer
spec:
  acme:
    server: https://acme-v02.api.letsencrypt.org/directory
    email: you@example.com
    privateKeySecretRef:
      name: parspack-issuer-account-key
    solvers:
      - dns01:
          webhook:
            groupName: acme.example.com   # must equal GROUP_NAME
            solverName: parspack
            config:
              apiTokenSecretRef:
                name: parspack-api-token
                key: apiToken
              ttl: 60
```

### 5. Request a certificate

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: my-app
  annotations:
    cert-manager.io/cluster-issuer: "parspack-issuer"
spec:
  tls:
    - hosts: ["app.example.com"]
      secretName: my-app-tls
  # ...
```

## Troubleshooting DNS propagation

Check `kubectl -n default describe challenge`. A `TXT … not yet served` message may persist for a few minutes while nameservers synchronize. The webhook queries every authoritative nameserver directly.

If your cluster sees different DNS answers from the public internet, you can optionally [configure the cert-manager controller](https://cert-manager.io/docs/configuration/acme/dns01/#setting-nameservers-for-dns01-self-check) to use reachable recursive resolvers. Their caches can delay the self-check. These flags do not change the webhook's own queries.

```
--dns01-recursive-nameservers=1.1.1.1:53,8.8.8.8:53
--dns01-recursive-nameservers-only
```

## Configuration

Set under `solvers[].dns01.webhook.config`:

| Field | Default | Description |
|---|---|---|
| `apiTokenSecretRef.name` | — (**required**) | Name of the Secret holding the token. Must be in the namespace cert-manager resolves for the issuer (`cert-manager` by default for a `ClusterIssuer`). |
| `apiTokenSecretRef.key` | `apiToken` | Key inside the Secret. |
| `ttl` | `60` | TTL of the TXT record. Must be one of the values ParsPack allows (1, 2, 5, 10, 30, 60, 180, 300, …). |
| `apiBase` | `https://my.parspack.com/cdnapi` | ParsPack API base URL. |

Environment variable:

| Variable | Required | Description |
|---|---|---|
| `GROUP_NAME` | yes | API group name served by the webhook; must match `groupName` in the issuer. |

## ParsPack API calls used

| Purpose | Endpoint |
|---|---|
| Find zone UUID | `GET /external/api/v1/zones` |
| Read records | `GET /external/api/v2/zones/{uuid}/dns-records` |
| Create TXT | `POST /external/api/v2/zones/{uuid}/dns-records` |
| Delete TXT | `DELETE /external/api/v2/zones/{uuid}/dns-records` |

## Known limitations

- **Zone lookup reads one page (200 zones).** Accounts with more than 200 zones are not supported yet.
- **User-Agent workaround.** ParsPack's WAF has been observed answering Go's default `Go-http-client` User-Agent with `403 IP Blocked`, so the webhook sends `curl/8.0`. If ParsPack changes this behaviour, the constant `userAgent` in `main.go` is the place to change.
- No Helm chart / manifests are bundled (see [Installation](#2-deploy-the-webhook)).
- This project is based on ParsPack's API behaviour as observed in practice (for example, a `400 Records not found…` for deleting a missing record). It is not backed by an official API contract, and may break if the API changes.

## Development

```bash
go vet ./...
go test ./...      # unit tests; no network or cluster needed
docker build .     # also runs the tests
```

The tests cover FQDN-to-host conversion, config defaults, the zone-UUID cache and its 404 invalidation, the `CleanUp` retry policy, the handler time budget and the propagation gate.

## Contributing

Issues and pull requests are welcome. Please read [CONTRIBUTING.en.md](CONTRIBUTING.en.md) and the [Code of Conduct](CODE_OF_CONDUCT.en.md) first. Report security problems privately as described in [SECURITY.en.md](SECURITY.en.md).

## License

[MIT](LICENSE)
