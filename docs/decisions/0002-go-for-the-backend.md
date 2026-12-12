# 0002. Go for the backend, shipped as one binary

- Status: Accepted
- Date: 2026-12-12

## Context

Chronokey holds long-lived TCP connections (to the primary and the shadow),
parses a byte stream fast, writes to an embedded store, and serves an HTTP API.
Users should be able to install it as one container or one file.

## Decision

Write the backend in Go and ship a single static binary that also serves the
web UI (embedded with `go:embed`). The module path is
`github.com/BilalSubhani/chronokey`. `go.mod` sets `go 1.26` so that the two
supported Go releases can build it.

## Alternatives considered

- **Rust**: faster in the hot path and no GC pauses, but slower to write, and
  the expected bottleneck is the network and disk, not CPU. Pebble (our
  planned store) is Go-native.
- **Java/Kotlin**: mature networking, but a JVM is a heavy runtime for a
  sidecar-style tool and harder to ship as one small file.
- **Node.js or Python**: easy to write, but weaker for sustained binary-stream
  parsing at 20k–100k writes/sec, and they need a runtime installed.

## Consequences

- Goroutines map well to one-connection-per-direction designs.
- Cross-compiling for amd64 and arm64 is trivial, which suits GoReleaser.
- GC pauses must be watched when measuring replication lag.
