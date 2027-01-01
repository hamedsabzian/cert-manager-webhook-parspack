# Contributing

[فارسی](CONTRIBUTING.md) · **English**

Thanks for helping! By participating you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.en.md).

## Reporting bugs and requesting features

Use the [issue templates](https://github.com/hamedsabzian/cert-manager-webhook-parspack/issues/new/choose). For a bug, please include the webhook version, cert-manager version, the webhook logs and the `Challenge` status — and **remove tokens and any other secrets** first. Security problems go through [SECURITY.en.md](SECURITY.en.md), not public issues.

## Development setup

You need Go (see `go.mod`) and, optionally, Docker.

```bash
git clone https://github.com/hamedsabzian/cert-manager-webhook-parspack
cd cert-manager-webhook-parspack
go vet ./...
go test ./...
```

The tests use fakes for the Kubernetes Secret lookup, DNS lookups and the ParsPack HTTP API, so they need no network or cluster.

## Pull requests

1. Open an issue first for anything bigger than a small fix, so we can agree on the approach.
2. Keep each pull request focused on one change.
3. Add or update tests for behavior changes. `go vet ./...` and `go test ./...` must pass; CI runs both.
4. Update the Persian **and** English docs (`README.md` / `README.en.md`, `docs/`) when behavior or configuration changes. If you cannot write Persian, say so in the PR and a maintainer will help.
5. Write commit messages in English following [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, `docs:`, `chore:` …). PRs are squash-merged.

## Design rules worth knowing

- Handlers (`Present`/`CleanUp`) must stay inside the time budget and return an error instead of blocking; cert-manager retries.
- Records are addressed by exact TXT content. Never delete "all TXT records at a host".
- Only retry failures a retry can fix.

## Good first contributions

- A Helm chart / manifests for deploying the webhook.
- Pagination for the zone listing (accounts with more than 200 zones).
- Persian documentation improvements.
