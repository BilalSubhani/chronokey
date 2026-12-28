# 0024. Container image and Compose files for self-hosting

- Status: Accepted
- Date: 2026-12-13

## Context

Most people will try and run Chronokey with Docker. It needs a shadow and
a scratch Valkey next to it, and settings such as retention must be easy
to change without rebuilding a command line.

## Decision

- One multi-stage `Dockerfile`: the UI is built with Node, the binary with
  Go (`CGO_ENABLED=0`, static), and the result runs on
  `gcr.io/distroless/static-debian12:nonroot` (about 36 MB, no shell, not
  root). `--target demo` builds the traffic generator image.
- `chronokey health` and `chronokey token` exist because the image has no
  shell or curl: the first is the `HEALTHCHECK`, the second prints the
  generated API token.
- Every flag can come from the environment (`CHRONOKEY_RETAIN`, ...), so
  `deploy/.env` holds the whole configuration.
- `deploy/compose.yaml` runs Chronokey, shadow and scratch on a private
  network; only the API is published, on 127.0.0.1. `deploy/try.yaml` adds
  a throwaway primary and the demo shop.
- The shadow replicates from Chronokey across the Compose network, so
  `-shadow-advertise` (e.g. `chronokey:7380`) tells it where to connect.

## Alternatives considered

- **Alpine or Debian base**: a shell helps debugging, but adds packages to
  patch and more for an attacker to use; `docker compose exec` with the
  CLI covers what users need.
- **One container with Valkey and Chronokey inside**: hides the shadow's
  memory cost and needs a process supervisor; separate services are
  standard and restart independently.
- **A config file**: one more format to document and parse; environment
  variables are what Compose, systemd and Kubernetes already speak.
- **Shipping only binaries**: users would have to set up two extra Valkey
  instances by hand.

## Consequences

- Debugging inside the container uses the `chronokey` CLI only.
- The shadow's memory equals the primary's; the Compose file and README
  say so.
