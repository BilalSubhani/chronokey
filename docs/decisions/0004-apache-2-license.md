# 0004. Apache-2.0 license

- Status: Accepted
- Date: 2026-12-12

## Context

Chronokey is meant for teams to run in their own infrastructure. Companies'
legal teams approve some licenses quickly and block others.

## Decision

License the project under Apache-2.0.

## Alternatives considered

- **MIT**: just as permissive, but has no explicit patent grant. Apache-2.0's
  patent grant and termination clause are what many companies look for.
- **AGPL-3.0**: protects against a cloud provider selling it as a service, but
  many companies ban AGPL outright, which hurts adoption.
- **Source-available (BSL, SSPL, Elastic)**: not open source by the OSI
  definition; the community reaction to the Redis license change in 2024
  shows the cost in this exact ecosystem.

## Consequences

- Anyone may use, modify and sell it, including competitors.
- Contributions are accepted under the same license (Apache-2.0 section 5).
- Dependencies must have compatible licenses (MIT, BSD, Apache are fine).
