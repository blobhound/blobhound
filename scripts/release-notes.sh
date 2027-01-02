#!/usr/bin/env bash
# Keep the two publication formats outside dist/release, which contains downloads only.
set -euo pipefail
tag=${1:-}
number='(0|[1-9][0-9]*)'
if [[ ! $tag =~ ^v$number[.]$number[.]$number$ ]]; then
    echo 'Expected a release tag such as v0.0.2.' >&2
    exit 1
fi

# Each version has a level-two heading. Preserve its Markdown subsections,
# skip Unreleased and reuse the alpha warning above the first entry.
notes=$(awk -v version="${tag#v}" '
    /^## / {
        section = 1
        selected = ($2 == version || index($2, "[" version "](") == 1)
        if (selected) count++
        next
    }
    !section && /blobhound is in alpha/ { warning = $0 }
    selected {
        if (NF && $0 !~ /^#/) content = 1
        if (body || NF) body = body $0 ORS
    }
    END {
        if (count != 1 || !content || !warning) exit 1
        print warning ORS
        printf "%s", body
    }
' CHANGELOG.md) || {
    echo "Expected one nonempty entry for $tag in CHANGELOG.md and an alpha warning above the releases." >&2
    exit 1
}

mkdir -p dist/notes
{
    printf '%s\n' "$notes"
    cat <<'INSTALL'

### Install or update to the latest version

```sh
curl -fsSL https://blobhound.ai/install.sh | bash
```

[Full changelog](https://github.com/blobhound/blobhound/blob/main/CHANGELOG.md) · [Setup guide](https://blobhound.ai/guide)
INSTALL
} > "dist/notes/$tag.github.md"

printf '%s\n' '---' "tag: $tag" '---' '' "$notes" > "dist/notes/$tag.md"
