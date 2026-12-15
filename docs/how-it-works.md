# How it works

English | [فارسی](how-it-works.fa.md)

## Background: DNS-01 and webhooks

For a DNS-01 challenge, Let's Encrypt gives cert-manager a token and expects to find `TXT <token-digest>` at `_acme-challenge.<domain>`. cert-manager delegates the DNS part to a *solver*. For providers it does not support natively it calls an external **webhook** with two operations:

- `Present` — make the TXT record exist.
- `CleanUp` — remove it.

This project implements both for ParsPack, under the solver name `parspack`.

## `Present`

1. Read the solver config and the API token from the referenced Secret.
2. Convert the FQDN to a ParsPack host (`_acme-challenge.app.example.com.` in zone `example.com.` → `_acme-challenge.app`; the apex becomes `@`).
3. Resolve the zone UUID (`GET /v1/zones`, cached for 1 h).
4. List the zone's records; if a TXT with the exact value already exists, skip creation (ParsPack *appends* to an existing host+type, so blindly re-posting would accumulate duplicates).
5. `POST` the TXT record.
6. **Propagation gate:** look up the zone's NS records, query each nameserver directly (concurrently) for the TXT, and return an error until every one returns the value. cert-manager retries `Present`, so the challenge simply waits.

## `CleanUp`

1. Same config/token/zone resolution.
2. `DELETE` the record **by exact content** — a wildcard and its apex produce two live challenges on one host with different values, and each must survive until its own `CleanUp`.
3. Retry up to 4 times with exponential backoff (250 ms base) for transport errors, 5xx, 429 and 408 only.
4. ParsPack's `400 Records not found to update or delete!` means the record is already gone, which is the goal, so it counts as success. cert-manager calls `CleanUp` again after success, so this must be tolerated.

## Design decisions

| Decision | Reason |
|---|---|
| 20 s budget per call, 8 s per API request | The webhook is an extension apiserver that aborts handlers exceeding its request timeout (`http: Handler timeout`). A `CleanUp` killed that way orphans the TXT record, and the renewal later fails because the only record left holds an obsolete key. |
| Propagation gate on *all* authoritative NS | ParsPack's nameservers sync with up to minutes of lag; Let's Encrypt validates from several vantage points, so a stale NS fails secondary validation. |
| Zone UUID cache + 404 invalidation | The 200-entry zone listing was the largest fixed cost per call. A 404 means the cached UUID is stale; the entry is dropped and the call retried once. |
| Delete by content, never "all at host" | Wildcard + apex coexist on one host. |
| `User-Agent: curl/8.0` | ParsPack's WAF was observed returning `403 IP Blocked` for Go's default User-Agent. |
| Public resolvers in cert-manager | Avoids cached `NXDOMAIN` from in-cluster DNS during cert-manager's own propagation check. |

## Source layout

- `main.go` — the whole solver (config, API client, zone cache, propagation check, handlers).
- `main_test.go` — unit tests with fakes for Secret lookup, DNS and the ParsPack HTTP API.
- `Dockerfile` — multi-stage build; runs the tests, produces a non-root Alpine image.
