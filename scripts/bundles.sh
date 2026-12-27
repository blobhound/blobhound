#!/usr/bin/env bash
# Build the same platform bundles and checksums for previews and releases.
set -euo pipefail
export LC_ALL=C GOWORK=off
out=${1:?expected a new or empty output directory}
mkdir -p "$out"
for pair in darwin-amd64 darwin-arm64 linux-386 linux-amd64 linux-arm linux-arm64 linux-riscv64; do
    GOOS=${pair%-*} GOARCH=${pair#*-} GOARM=7 bash scripts/bundle.sh
    cp "dist/blobhound-$pair.tar.gz" "$out/"
done
(
    cd "$out"
    sha256sum blobhound-*.tar.gz > SHA256SUMS
    sha256sum -c SHA256SUMS
)
