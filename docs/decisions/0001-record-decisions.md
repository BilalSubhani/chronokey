# 0001. Record decisions as numbered Markdown files

- Status: Accepted
- Date: 2026-12-12

## Context

Chronokey makes many design choices early (storage, protocol approach, stack).
Months later, the reason behind a choice is easy to forget, and contributors
or reviewers will ask "why not X?".

## Decision

Each decision gets a short Markdown file in `docs/decisions/`, numbered
`NNNN-short-title.md`, with: context, decision, alternatives considered and why
each was rejected, and consequences. A changed decision gets a new record that
supersedes the old one; old records stay as history.

## Alternatives considered

- **Comments in code or the README**: scattered, and they don't keep the
  rejected alternatives, which is the most useful part.
- **GitHub issues or a wiki**: not versioned with the code, and lost if the
  project moves host.
- **A tool such as adr-tools or Log4brains**: adds a dependency for something
  a copied template does just as well.

## Consequences

- Decisions are reviewed in the same pull request as the code they affect.
- Writing a record takes a few minutes per decision; small, reversible choices
  (naming, file layout inside a package) don't need one.
