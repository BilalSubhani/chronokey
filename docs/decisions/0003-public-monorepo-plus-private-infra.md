# 0003. Public monorepo plus private infra repo

- Status: Accepted
- Date: 2026-12-12

## Context

The project has a Go backend, a React UI, a docs site, a demo traffic
generator, benchmarks and the deployment of a public demo server. Some of this
is meant to be public; server details are not.

## Decision

Two repositories:

- `chronokey`: backend, UI, docs, demo app, benchmarks, CI, and example
  compose files for users. It starts private and is made public before launch
  (week 6); making a repo public keeps its full commit history.
- `infra` (private): demo server setup, Caddy config, monitoring, backups and
  deploy keys.

## Alternatives considered

- **Separate public repos for backend, UI and docs**: an API change then needs
  coordinated pull requests and releases, and stars are split.
- **Everything in one public repo**: hostnames, server layout and deploy
  details would be public, which helps attackers and leaks by accident.
- **Public from day one**: unfinished work would be visible before the README,
  benchmarks and docs are ready. Going public later loses nothing, because the
  history is kept.

## Consequences

- One pull request can change the API, the UI and the docs together; one
  release covers all of them.
- `chronokey` will be public, so it must never contain IPs, hostnames, keys or `.env` files;
  gitleaks runs before every push.
- The demo deploy in `infra` depends on images published from `chronokey`.
