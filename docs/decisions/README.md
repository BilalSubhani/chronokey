# Decision records

Each file records one decision: the context, what we chose, the alternatives
and why they lost, and the consequences. Records are never edited to change a
decision; a new record supersedes the old one.

Copy [template.md](template.md) and use the next number.

| # | Decision | Status |
|---|---|---|
| [0001](0001-record-decisions.md) | Record decisions as numbered Markdown files | Accepted |
| [0002](0002-go-for-the-backend.md) | Go for the backend, shipped as one binary | Accepted |
| [0003](0003-public-monorepo-plus-private-infra.md) | Public monorepo plus private infra repo | Accepted |
| [0004](0004-apache-2-license.md) | Apache-2.0 license | Accepted |
| [0005](0005-shadow-valkey-computes-values.md) | A shadow Valkey computes values | Accepted |
| [0006](0006-branching-model.md) | One branch and one pull request per task | Accepted |
| [0007](0007-keys-from-primary-key-specs.md) | Find keys with the primary's own key specs | Accepted |
| [0008](0008-ack-at-transaction-boundaries.md) | Acknowledge and resume only at transaction boundaries | Accepted |
| [0009](0009-chronokey-controls-the-shadow.md) | Chronokey controls the shadow and authenticates it per run | Accepted |
| [0010](0010-reconnect-with-partial-resync.md) | Reconnect with partial resync, retry only network errors | Accepted |
| [0011](0011-history-store-layout.md) | History store layout in Pebble | Accepted |
| [0012](0012-exact-checkpoints-by-pausing-the-shadow.md) | Exact checkpoints by pausing the shadow | Accepted |
| [0013](0013-scratch-valkey-in-import-mode.md) | Rebuild values in a scratch Valkey running in import mode | Accepted |
| [0014](0014-api-security-defaults.md) | API security defaults: localhost and a token | Accepted |
| [0015](0015-batch-units-between-checkpoint-pauses.md) | Batch units between checkpoint pauses | Accepted |
| [0016](0016-browser-sessions.md) | Browser login with an in-memory session cookie | Accepted |
| [0017](0017-web-ui-stack.md) | Web UI: React + Vite, embedded in the binary | Accepted |
| [0018](0018-restore.md) | Restore: preview, then an all-or-nothing write to the primary | Accepted |
| [0019](0019-key-filters.md) | Key filters: decided when recording, set by flags | Accepted |
| [0020](0020-value-size-cap.md) | Value size cap: keep the size and a hash above it | Accepted |
| [0021](0021-retention.md) | Retention: a background sweep that keeps later moments exact | Accepted |
| [0022](0022-disk-alerts.md) | Disk alerts: warn, then pause recording before the disk is full | Accepted |
| [0023](0023-public-read-only-mode.md) | Public read-only mode for the demo | Accepted |
| [0024](0024-container-image.md) | Container image and Compose files for self-hosting | Accepted |
| [0025](0025-versioning-and-releases.md) | Versioning and releases | Accepted |
| [0026](0026-share-heatmap-answers.md) | Share heatmap answers between viewers for 5 seconds | Accepted |
| [0027](0027-checkpoint-big-keys-less-often.md) | Checkpoint big keys less often | Accepted |
| [0028](0028-ui-redesign.md) | UI redesign: one gutter, a phone layout, styled native selects | Accepted |
| [0029](0029-older-redis-primaries.md) | Record Redis 6.0 to 7.0 primaries with the Valkey 8.1 shadow | Accepted |
| [0030](0030-newer-redis-and-valkey.md) | Record Redis 7.4+ and Valkey 9 with a shadow on the primary's image | Accepted |

Still to record, each when its milestone starts: SQLite for
settings, the frontend stack, Astro Starlight docs, supported targets, testing, CI/CD,
Caddy, demo hosting.
