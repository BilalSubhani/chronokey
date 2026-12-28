# Contributing

Thanks for looking at Chronokey. It is a personal project with one
maintainer, so please read this before spending time on a change.

## Open an issue first

- **Bugs and ideas:** open an issue. For a bug, include the Chronokey
  version, the Redis or Valkey version, the steps, and what you expected.
- **Code:** wait until we agree in the issue before writing it. Pull
  requests without an agreed issue may be closed without a review.
- **Security problems:** don't open an issue. See [SECURITY.md](SECURITY.md).

Never paste real data from your database, passwords or tokens into an issue.

## Making a change

1. Branch from `dev`, not `main`: `main` holds released code.
2. Keep it to one topic, with a test for any change in behaviour.
3. If it changes the design, add a decision record in
   [docs/decisions](docs/decisions/), using the template there.
4. Open the pull request into `dev`. CI has to pass.

You should understand and be able to explain every line you send.

## Running the checks

You need Go 1.26 or newer, Docker, and Node with pnpm for the web UI.

```sh
cp dev/.env.example dev/.env          # then set two random passwords
docker compose -f dev/compose.yaml up -d --wait
set -a; . dev/.env; set +a

gofmt -l .                            # should print nothing
go vet ./...
go test -count=1 -p 1 ./...           # packages share the dev servers

cd web && pnpm install && pnpm typecheck && pnpm build
```

The tests write to the dev servers and can erase what's on them. Never
point them at a server whose data you want to keep.

## License

Contributions are accepted under the project's
[Apache 2.0 license](LICENSE).
