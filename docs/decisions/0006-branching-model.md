# 0006. One branch and one pull request per task

- Status: Accepted
- Date: 2026-12-13

## Context

Pushing straight to `main` mixes unfinished work with releasable code and
leaves no place to review a change before it lands.

## Decision

- `main` holds released code. `dev` collects finished work.
- Every task gets its own branch from `dev` and its own pull request into
  `dev`. Branch names start with a prefix that says what kind of change it is:
  - `feat/`: new behaviour
  - `fix/`: bug fix
  - `chore/`: tooling, docs, config, no behaviour change
  - `refact/`: restructuring without behaviour change
  - `merge/`: brings `dev` into `main` for a release
- Example: `feat/resp-codec`, `fix/psync-offset`.
- Task pull requests are squash-merged into `dev` once tests and the secret
  scan pass, so `dev` has one commit per task.
- At the end of each working day a pull request from `dev` into `main` is
  opened and the whole day's code is reviewed there before it lands.

## Alternatives considered

- **Trunk-based (short branches straight into `main`)**: simpler, but `main`
  would hold work between releases; a `dev` branch lets `main` stay equal to
  the last release.
- **Full Git Flow (release and hotfix branches)**: more ceremony than a
  one-person project needs.
- **Committing straight to `main`**: no review step and no CI gate per change.

## Consequences

- Each change gets its own pull request and CI run (once CI is added); the
  full review happens once a day on the `dev` → `main` pull request.
- Small extra work per task: create a branch, open a pull request.
- Work that depends on an unmerged branch either waits or is stacked on it.
