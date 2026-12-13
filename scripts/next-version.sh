#!/usr/bin/env bash
# Prints the next release tag after the newest vX.Y.Z tag.
#
#   scripts/next-version.sh patch   # v0.3.1 -> v0.3.2  (fixes only)
#   scripts/next-version.sh minor   # v0.3.1 -> v0.4.0  (new features)
#   scripts/next-version.sh major   # v0.3.1 -> v1.0.0  (breaking changes)
#
# With no tags yet, the first release is v0.1.0 whatever the bump.
set -euo pipefail
bump=${1:?usage: next-version.sh patch|minor|major}
last=$(git tag --list 'v[0-9]*.[0-9]*.[0-9]*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -1 || true)
if [ -z "$last" ]; then
  echo v0.1.0
  exit 0
fi
IFS=. read -r major minor patch <<<"${last#v}"
case $bump in
  patch) patch=$((patch + 1)) ;;
  minor) minor=$((minor + 1)); patch=0 ;;
  major) major=$((major + 1)); minor=0; patch=0 ;;
  *) echo "bump must be patch, minor or major, not $bump" >&2; exit 2 ;;
esac
echo "v$major.$minor.$patch"
