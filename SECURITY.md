# Security Policy

English | [فارسی](SECURITY.fa.md)

## Supported versions

Only the latest release (and the `main` branch) receives security fixes.

## Reporting a vulnerability

**Please do not open a public issue for security problems.**

Use GitHub's private reporting: go to the repository's **Security** tab → **Report a vulnerability**
(<https://github.com/hamedsabzian/cert-manager-webhook-parspack/security/advisories/new>).

Include what you found, how to reproduce it, and the impact. You can expect an acknowledgement within a few days; this is a volunteer-maintained project, so fix timelines are best-effort.

## Scope and handling of secrets

- The webhook reads a ParsPack API token from a Kubernetes `Secret`. That token can read stored private keys on ParsPack's side — **never paste it into issues, logs or pull requests**. If you leaked one, revoke it in the ParsPack dashboard immediately.
- The webhook's service account only needs `get` on the token Secret's namespace; grant nothing broader.
