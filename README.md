# cert-manager-webhook-parspack

ACME DNS-01 solver webhook for ParsPack DNS, replacing the dead `arvancloud-issuer`
for domains whose nameservers now point at `*.parspack.net`.

Uses the ParsPack CDN API:

| Call | Endpoint |
|---|---|
| Find zone UUID | `GET /external/api/v1/zones` |
| Read records | `GET /external/api/v2/zones/{uuid}/dns-records` |
| Create TXT | `POST /external/api/v2/zones/{uuid}/dns-records` |
| Delete TXT | `DELETE /external/api/v2/zones/{uuid}/dns-records` |

## Build & release

This repo only holds the Go source and Dockerfile. Deployment lives in
`projects-cd` under `tools/parspack-cert-manager/` (helmwave, deployed by
GitLab CI on main; the API token comes from the `PARSPACK_API_TOKEN` CI
variable). Do not `kubectl apply` from here.

Build and push the image (bump the tag, then update it in
`projects-cd/tools/parspack-cert-manager/values.yaml`):

```bash
docker build -t cr.signaldev.ir/tools/cert-manager-webhook-parspack:0.1.0 .
docker push cr.signaldev.ir/tools/cert-manager-webhook-parspack:0.1.0
```

The token comes from the ParsPack CDN dashboard → *Generate API token*. It
grants read access to stored private keys, so treat it as a credential — never
inline it in the ClusterIssuer.

Point an ingress at the issuer:

```yaml
annotations:
  cert-manager.io/cluster-issuer: "parspack-issuer"
```

## Required cert-manager change

cert-manager in this cluster runs with default flags, so DNS-01 propagation checks
resolve through in-cluster DNS. Add public resolvers or checks will hang on cached
NXDOMAIN:

```
--dns01-recursive-nameservers=1.1.1.1:53,8.8.8.8:53
--dns01-recursive-nameservers-only
```

## Config

| Field | Default | Notes |
|---|---|---|
| `apiTokenSecretRef.name` | — | required, Secret in `cert-manager` namespace |
| `apiTokenSecretRef.key` | `apiToken` | |
| `ttl` | `60` | must be one of ParsPack's allowed TTLs (1, 2, 5, 10, 30, 60, 180, 300, ...) |
| `apiBase` | `https://my.parspack.com/cdnapi` | |

## Tests

```bash
go test ./...
```

Covers FQDN-to-host conversion and config defaults. The Dockerfile runs it during build.
