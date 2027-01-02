#!/usr/bin/env bash
# Build the same versioned assets locally and on a read-only GitHub runner.
set -euo pipefail
export LC_ALL=C GOWORK=off
[[ $(go env GOVERSION) == "go$(go list -m -f '{{.GoVersion}}')" ]] || {
    echo 'Use the exact Go version in go.mod for releases.' >&2
    exit 1
}
tag=$(git describe --tags --exact-match --match 'v*' HEAD)
number='(0|[1-9][0-9]*)'
version_pattern="^v$number[.]$number[.]$number$"
if [[ ! $tag =~ $version_pattern ||
      $(./blobhound --version) != "blobhound version ${tag#v}" ||
      -n $(git status --porcelain) ]]; then
    echo 'Use a clean checkout tagged with the CLI version.' >&2
    exit 1
fi
[[ $(tar --version) == *"GNU tar"* ]] || { echo 'Use GNU tar for releases.' >&2; exit 1; }
bash scripts/release-notes.sh "$tag"
work=$(mktemp -d dist/.release.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
bash scripts/bundles.sh "$work"
(
    cd "$work"
    sed -e "s/@TAG@/$tag/" -e '/^@SUMS@$/r SHA256SUMS' -e '/^@SUMS@$/d' \
        ../../scripts/download.sh.in > install.sh
    bash -n install.sh
    sha256sum install.sh >> SHA256SUMS
    sha256sum -c SHA256SUMS
)
mkdir -p dist/release
mv "$work"/* dist/release/
printf 'Website changelog saved to dist/notes/%s.md\n' "$tag"
printf 'gh release create %s --repo blobhound/blobhound --draft --verify-tag --title "blobhound %s" --notes-file dist/notes/%s.github.md dist/release/*\n' "$tag" "${tag#v}" "$tag"
