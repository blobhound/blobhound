#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
generator=$PWD/scripts/release-notes.sh
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cp CHANGELOG.md "$work/"
cd "$work"

# Both published releases must render from the same source.
for tag in v0.0.1 v0.0.2; do
    bash "$generator" "$tag"
    grep -Fxq "tag: $tag" "dist/notes/$tag.md"
    grep -Fq 'Keep independent copies' "dist/notes/$tag.github.md"
    grep -Fq 'https://blobhound.ai/install.sh' "dist/notes/$tag.github.md"
    tail -n +5 "dist/notes/$tag.md" > body.md
    head -n "$(wc -l < body.md)" "dist/notes/$tag.github.md" | cmp - body.md
done
[[ ! -e dist/release ]]

cat > CHANGELOG.md <<'MARKDOWN'
# blobhound changelog

⚠️ **blobhound is in alpha. Keep independent copies.**

## Unreleased

Do not publish yet.

## 1.2.30 — 2027-01-04

A different version.

## [1.2.3](https://example.org) — 2027-01-03

### Upgrading

- Keep your keys.

## 1.2.2 — 2027-01-02

### Empty
MARKDOWN

bash "$generator" v1.2.3
grep -Fxq '### Upgrading' dist/notes/v1.2.3.md
grep -Fxq -- '- Keep your keys.' dist/notes/v1.2.3.md
if grep -Eq 'Unreleased|Do not publish|different version|Empty' dist/notes/v1.2.3.md; then exit 1; fi
for tag in v1.2.2 v1.2.4 v1.2.3-rc1; do
    if bash "$generator" "$tag" 2>/dev/null; then exit 1; fi
done
printf '\n## 1.2.3\n\nDuplicate.\n' >> CHANGELOG.md
if bash "$generator" v1.2.3 2>/dev/null; then exit 1; fi
