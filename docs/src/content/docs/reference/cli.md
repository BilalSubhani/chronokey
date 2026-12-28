---
title: CLI
description: The chronokey commands.
---

```
chronokey serve [flags]           record a primary and serve the history API
chronokey history [flags] <key>   list a key's changes (asks a running serve)
chronokey get [flags] <key>       a key's value at a moment (asks a running serve)
chronokey tail [flags]            follow a primary and print changes as JSON
chronokey restore [flags] <key>   put a key (or -match pattern) back to a moment
chronokey health [-api addr]      exit 0 if a running serve is up and synced
chronokey token [-data dir]       print the API token serve created
chronokey version                 print the version
```

`chronokey <command> -h` lists a command's flags. Flags go before the key.

The client commands (`history`, `get`, `restore`) talk to a running
`serve` at `-api` (default `127.0.0.1:7379`) and read its token from
`CHRONOKEY_API_TOKEN` or `<-data>/api-token`.

```sh
chronokey history -values session:8812        # every change, with the value after it
chronokey get -at 5m session:8812             # 5 minutes ago
chronokey get -at 2026-12-13T14:03:22Z session:8812
chronokey restore -at 10m -match 'cart:*'     # preview, confirm, write
chronokey tail | jq .                         # stream changes without storing them
```
