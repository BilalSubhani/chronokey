# 0025. Versioning and releases

- Status: Accepted
- Date: 2026-12-13

## Context

Self-hosters pin versions and need to know from the number alone whether
an upgrade is safe. Releases must be repeatable: binaries, images and
notes built the same way every time, never from a laptop.

## Decision

- **Semantic Versioning**, tags `vMAJOR.MINOR.PATCH`:
  - **patch**: bug fixes only; always safe to upgrade.
  - **minor**: new features; existing flags, API responses and stored
    history keep working.
  - **major**: anything that breaks those (a removed flag, an API change,
    a store format that needs migrating). The release notes say what to do.
  - Until 1.0, the store format may still change in a minor release; the
    notes say so when it does. 1.0 comes once the API and store format are
    stable.
- **Releases come from `main` only**, via the "Release" workflow run by
  hand: pick patch, minor or major, and it runs the full CI, tags the next
  version (`scripts/next-version.sh`), builds binaries with GoReleaser
  (Linux and macOS, amd64 and arm64), and pushes multi-arch images to GHCR:
  `chronokey:X.Y.Z`, `:X.Y` and `:latest`, plus `chronokey-demo`.
- The binary reports its version (`chronokey version`), set at build time.
- Then the demo deploys itself if the `DEPLOY_ENABLED` variable is on.

## Alternatives considered

- **Tag by hand and let tag pushes trigger the release**: easy to tag the
  wrong commit or skip CI; the button picks the number and checks first.
- **Versions from commit messages (release-please, semantic-release)**:
  needs Conventional Commit prefixes on every squash merge; one choice per
  release is simpler and keeps the decision with a person.
- **Calendar versions**: say when, not whether an upgrade is safe.
- **Images on Docker Hub**: rate limits for pulls and another account;
  GHCR sits next to the code and uses the workflow's own token.

## Consequences

- No release can skip CI or come from `dev`.
- Release notes are generated from the squash-merge titles, so PR titles
  must describe the change for users.
- The first release is `v0.1.0`.
