---
title: HTTP API
description: The JSON API the UI uses, for scripts and tools.
---

Everything is under `/api/`. Send `Authorization: Bearer <token>` (or the
session cookie the UI gets from `POST /api/session`). Times are RFC 3339;
**positions** are Chronokey's ordering of changes, returned by every
endpoint that lists changes.

| Method and path | What it returns |
|---|---|
| `GET /api/keys?db=&match=&after=&limit=` | Recorded keys matching a pattern, with their latest change |
| `GET /api/keys/{key}/history?db=&from=&to=&limit=&values=` | A key's changes in order; `values=1` adds the value after each |
| `GET /api/keys/{key}/at?db=&t=` or `&pos=` | The key's value at a time or position |
| `GET /api/changes?db=&match=&before=&since=&limit=` | Recorded changes across keys, newest first |
| `GET /api/heatmap?db=&match=&from=&to=&buckets=&top=` | Change counts over time for the busiest keys (cached 5 s) |
| `GET /api/stream?db=&match=&after=` | New changes as server-sent events (`event: change`) |
| `GET /api/status` | Disk and store usage, whether restore is on |
| `GET /api/health` | No auth. 200 once synced with the primary, 503 before |
| `POST /api/restore/preview` | `{"db", "key" or "match", "t" or "pos"}` → a plan |
| `POST /api/restore` | `{"plan", "restore_token"}` → writes the plan |
| `POST /api/session` | `{"token"}` → session cookie (for browsers) |

Keys go in the path URL-encoded (`user%3A1%2Fa`). Values come back in a
readable form (`data`) and as the exact `DUMP` payload (`dump`, base64).

```sh
curl -H "Authorization: Bearer $CHRONOKEY_API_TOKEN" \
  "http://127.0.0.1:7379/api/keys/cart%3Au8812/at?t=2026-12-13T14:03:22Z"
```
