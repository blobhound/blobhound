#!/usr/bin/env bash
# Package only the runtime, installer, skill and licenses.
set -euo pipefail
umask 022
export GOWORK=off CGO_ENABLED=0 LC_ALL=C
name="blobhound-$(go env GOOS)-$(go env GOARCH)"
mkdir -p dist
work=$(mktemp -d dist/.bundle.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
dir="$work/$name"
mkdir -p "$dir/skills/blobhound/agents"
go build -mod=readonly -trimpath -ldflags='-s -w' -o "$dir/blobhound" .
install -m 755 install.sh "$dir/"
install -m 644 LICENSE "$dir/"
install -m 644 skills/blobhound/SKILL.md "$dir/skills/blobhound/"
install -m 644 skills/blobhound/agents/openai.yaml "$dir/skills/blobhound/agents/"

# Include the licenses for this platform's actual Go dependencies.
go list -mod=readonly -deps -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}' . |
    sort -u > "$work/modules"
{
    printf 'Go standard library\n\n'
    cat "$(go env GOROOT)/LICENSE"
    while read -r module version path; do
        license="$path/LICENSE"
        if [[ -f $license.txt ]]; then license="$license.txt"; fi
        printf '\n\n%s %s\n\n' "$module" "$version"
        cat "$license"
    done < "$work/modules"
} > "$dir/DEPENDENCY_LICENSES"

# Normalize the archive on the Linux release builder. Local macOS builds
# also work with the system's BSD tar.
if [[ $(tar --version) == *"GNU tar"* ]]; then
    tar --sort=name --format=ustar --owner=0 --group=0 --numeric-owner --mtime=@0 \
        -cf - -C "$work" "$name" | gzip -n > "$work/$name.tar.gz"
else
    tar -czf "$work/$name.tar.gz" -C "$work" "$name"
fi
mv "$work/$name.tar.gz" dist/
echo "dist/$name.tar.gz"
