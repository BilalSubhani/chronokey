---
title: Getting started
description: Run Chronokey with Docker in two minutes, then point it at your own primary.
---

## Try it with demo data

This starts Chronokey, a throwaway primary and a fake shop writing about
300 changes a second to it:

```sh
git clone https://github.com/BilalSubhani/chronokey.git && cd chronokey
docker compose -f deploy/compose.yaml -f deploy/try.yaml up -d
docker compose -f deploy/compose.yaml exec chronokey chronokey token
```

Open <http://127.0.0.1:7379> and log in with the token. Try the **Live**
view, then open a `cart:` key and drag along its timeline.

## Record your own primary

1. Create a replication user on the primary. It can replicate and read
   command metadata, nothing else:

   ```
   ACL SETUSER chronokey on >PASSWORD +psync +replconf +ping +command|info
   ```

2. Configure Chronokey:

   ```sh
   cp deploy/.env.example deploy/.env
   ```

   Set `CHRONOKEY_PRIMARY` (as the container sees it),
   `CHRONOKEY_REPL_PASSWORD`, and how long to keep history
   (`CHRONOKEY_RETAIN`, 7 days by default). Every setting is listed in
   [Configuration](/reference/configuration/).

3. Start it:

   ```sh
   docker compose -f deploy/compose.yaml up -d
   ```

History starts from the first change after Chronokey has synced; keys
that don't change afterwards have no history yet.

:::caution[Memory]
The shadow holds a full copy of the primary's data. Give the host about as
much memory as the primary uses, plus a little for the scratch.
:::

## Without Docker

Build the binary (Go 1.27 and pnpm):

```sh
(cd web && pnpm install && pnpm build)
go build -o chronokey ./cmd/chronokey
```

Then run two dedicated Valkey instances next to it, a **shadow** (any
Valkey 8.1+) and a **scratch** (Valkey 8.1+ with `--import-mode yes`), and:

```sh
export CHRONOKEY_REPL_PASSWORD=...
chronokey serve -primary 10.0.0.5:6379 -shadow 127.0.0.1:6380 -scratch 127.0.0.1:6381
```

## Next

- Pick which keys get history: [Choosing what to record](/guides/choosing-what-to-record/).
- Reach the UI from another machine: [Behind a reverse proxy](/guides/reverse-proxy/).
- Put keys back: [Restore](/guides/restore/).
