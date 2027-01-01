#!/usr/bin/env bash
# Install the blobhound skill for the current user, from source or a release bundle.
set -euo pipefail
umask 077

usage() {
    cat <<'HELP'
Usage: ./install.sh [--agent NAME | --skills-dir DIR]... [--dry-run]

Install or update blobhound for all supported local agents by default.
  --agent NAME       codex, pi, claude, or antigravity (repeatable)
  --skills-dir DIR   Register in another harness's skills directory
  --dry-run          Show destinations without building or writing files
  -h, --help         Show this help

Codex and Pi share ~/.agents/skills. In a terminal, you can create your first
keys during installation. Existing keys are left alone. Reload your agent after setup.

Optional read-only MCP preview for trusted local agents
  Use ~/.local/share/blobhound/scripts/blobhound with the single argument mcp
  to list filenames, IDs and sizes. The installer leaves MCP settings alone.
HELP
}

fail() {
    printf 'blobhound installer: %s\n' "$*" >&2
    exit 1
}

[[ ${HOME:-} == /* && $HOME != / ]] || fail 'Set HOME to your absolute home directory.'
src=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
dest="$HOME/.local/share/blobhound"
shared="$HOME/.agents/skills"
claude="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/skills"
antigravity="$HOME/.gemini/config/skills"
roots=()
dry_run=false
add_root() {
    local root
    if (( ${#roots[@]} )); then
        for root in "${roots[@]}"; do
            if [[ $root == "$1" ]]; then return; fi
        done
    fi
    roots+=("$1")
}

while (( $# )); do
    case "$1" in
        --agent)
            case "${2:-}" in
                codex|pi) add_root "$shared" ;;
                claude) add_root "$claude" ;;
                antigravity) add_root "$antigravity" ;;
                *) fail 'Expected --agent codex, pi, claude, or antigravity.' ;;
            esac
            shift 2 ;;
        --skills-dir)
            [[ -n ${2:-} && $2 != -* ]] || fail 'Expected --skills-dir DIR.'
            add_root "$2"
            shift 2 ;;
        --dry-run) dry_run=true; shift ;;
        -h|--help) usage; exit 0 ;;
        *) fail "Unknown option $1. Run with --help." ;;
    esac
done
if (( ${#roots[@]} == 0 )); then
    roots=("$shared" "$claude" "$antigravity")
fi

# Check every destination before updating the shared helper or registering links.
marker='.blobhound-install'
if [[ -e $dest || -L $dest ]]; then
    [[ ! -L $dest && -f $dest/$marker && ! -L $dest/$marker ]] ||
        fail "Refusing to replace an unmanaged installation at $dest"
    for dir in agents scripts; do
        [[ ! -L $dest/$dir && ( ! -e $dest/$dir || -d $dest/$dir ) ]] ||
            fail "Unexpected installation path $dest/$dir"
    done
    for file in scripts/blobhound agents/openai.yaml SKILL.md; do
        [[ ! -L $dest/$file && ( ! -e $dest/$file || -f $dest/$file ) ]] ||
            fail "Unexpected installation file $dest/$file"
    done
fi
if $dry_run; then printf 'Skill and helper   %s\n' "$dest"; fi
for root in "${roots[@]}"; do
    link="$root/blobhound"
    if [[ -e $link || -L $link ]]; then
        [[ -L $link && $(readlink "$link") == "$dest" ]] ||
            fail "Existing skill at $link. Move it first or select another skills directory."
    fi
    if $dry_run; then printf 'Skill link         %s\n' "$link"; fi
done
if $dry_run; then exit 0; fi

mkdir -p "$HOME/.local/share"
stage=$(mktemp -d "$HOME/.local/share/.blobhound.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT
mkdir "$stage/agents" "$stage/scripts"
install -m 600 "$src/skills/blobhound/SKILL.md" "$stage/SKILL.md"
install -m 600 "$src/skills/blobhound/agents/openai.yaml" "$stage/agents/openai.yaml"
helper="$stage/scripts/blobhound"
if [[ -f $src/go.mod ]]; then
    command -v go >/dev/null || fail 'Installing from source requires Go 1.27.5 or newer. You can also use a prebuilt bundle.'
    GOWORK=off go build -C "$src" -mod=readonly -trimpath -o "$helper" .
else
    [[ -f $src/blobhound ]] || fail 'Run the installer from a complete checkout or unpacked bundle.'
    install -m 700 "$src/blobhound" "$helper"
fi
version=$("$helper" --version)
tag="v${version#blobhound version }"
for root in "${roots[@]}"; do
    mkdir -p -- "$root"
done
if [[ -d $dest ]]; then
    mkdir -p "$dest/agents" "$dest/scripts"
    for file in scripts/blobhound agents/openai.yaml SKILL.md; do
        mv -f "$stage/$file" "$dest/$file"
    done
else
    touch "$stage/$marker"
    mv "$stage" "$dest"
fi
for root in "${roots[@]}"; do
    if [[ ! -L $root/blobhound ]]; then
        ln -s "$dest" "$root/blobhound"
    fi
done

helper="$dest/scripts/blobhound"

# Show copyable commands even when the install path contains spaces.
command_path='~/.local/share/blobhound/scripts/blobhound'
accent='' bold='' reset=''
if [[ -t 1 && ${TERM:-dumb} != dumb && -z ${NO_COLOR:-} ]]; then
    accent=$'\033[1;36m'
    bold=$'\033[1m'
    reset=$'\033[0m'
fi

show_banner() {
    # Terminal rendition of the hound on blobhound.ai.
    printf '\n'
    printf '%s\n' \
        "  ${accent}      ▄▄▄▖${reset}" \
        "  ${accent}   ▗▟███▀▙▖    ${reset}  ${bold}blobhound${reset}  $tag" \
        "  ${accent} ▗▟█▀▘▟██████▌ ${reset}  End-to-end encrypted storage for AI agents" \
        "  ${accent}  ▟▙▟███▀▀▀▀▘${reset}" \
        "  ${accent} ▗█████        ${reset}  ✅  Skill and CLI installed" \
        "  ${accent}▗██████▌       ${reset}  CLI telemetry is off by default."
}

# Match identityPath and os.UserConfigDir without opening the keyring.
config=${XDG_CONFIG_HOME:-"$HOME/.config"}
if [[ $OSTYPE == darwin* ]]; then config="$HOME/Library/Application Support"; fi
identity=${BLOBHOUND_IDENTITY:-"$config/blobhound/identity"}
storage='your OS keyring'
if [[ ${BLOBHOUND_IDENTITY_MODE:-} == file ]]; then storage='a passphrase-encrypted file'; fi

# Finish all interactive prompts before printing the copyable next steps.
keys=pending
if [[ -e $identity || -L $identity ]]; then
    keys=existing
elif [[ -t 0 && -t 1 && -t 2 ]]; then
    printf '\n  🔑  %sFirst time using blobhound?%s\n' "$bold" "$reset"
    printf '      Run init once to create keys in %s.\n' "$storage"
    printf '      %s%s init%s\n' "$accent" "$command_path" "$reset"
    printf '      Already have a backup? Press Enter to skip key creation.\n\n'
    if read -r -p '      Run init now? [y/N] ' answer && [[ $answer =~ ^[Yy]([Ee][Ss])?$ ]]; then
        if "$helper" init >/dev/null; then keys=created; else keys=failed; fi
    fi
fi

show_banner
printf '\n  🔑  %s1. Your keys%s\n' "$bold" "$reset"
case "$keys" in
    existing)
        printf '      Keeping your existing identity. You can skip blobhound init.\n' ;;
    created)
        printf '      Created your keys in %s.\n' "$storage"
        printf '      Ask your agent to help you back them up privately.\n' ;;
    failed)
        printf '      Key setup failed. Fix the error above and retry init.\n' >&2
        printf '      %s%s init%s\n' "$accent" "$command_path" "$reset" >&2
        if [[ ${BLOBHOUND_IDENTITY_MODE:-keyring} == keyring ]]; then
            printf '      No OS keyring? Use a passphrase-encrypted file instead.\n' >&2
            printf '  BLOBHOUND_IDENTITY_MODE=file %s init\n' "$command_path" >&2
        fi ;;
    pending)
        printf '      Run init once to create keys in %s.\n' "$storage"
        printf '      %s%s init%s\n' "$accent" "$command_path" "$reset"
        printf '      Already have a backup? Restore it instead.\n'
        printf '      %s%s recover < blobhound-backup.age%s\n' "$accent" "$command_path" "$reset" ;;
esac

# Match the helper's backend selection without reading credentials.
if [[ ${BLOBHOUND_STORAGE:-} == s3 || ( -z ${BLOBHOUND_STORAGE:-} &&
      -n ${BLOBHOUND_S3_ENDPOINT:-}${BLOBHOUND_S3_BUCKET:-}${BLOBHOUND_S3_STYLE:-} ) ]]; then
    printf '\n  🪣  %s2. Your S3-compatible bucket%s\n' "$bold" "$reset"
    printf '      Keep your bucket settings in your agent’s environment.\n'
    printf '      No email verification needed. Your bucket’s retention rules apply.\n'
else
    printf '\n  ☁️  %s2. Choose storage%s\n' "$bold" "$reset"
    printf '      For 5 GiB of free cloud storage, verify your email once.\n'
    printf '      %s%s verify%s\n' "$accent" "$command_path" "$reset"
    printf '      Or bring your own S3-compatible bucket. No email needed.\n'
    printf '      https://blobhound.ai/guide#s3\n'
fi
printf '\n  🐾  %s3. Restart your agent%s\n' "$bold" "$reset"
printf '      Try “List my files in blobhound.”\n'
printf '      Setup and troubleshooting at https://blobhound.ai/guide\n'
printf '\n  ⚠️  The latest hosted version has no time limit. Older versions expire\n'
printf '      14 days after replacement or their last download, whichever is later.\n'
printf '      We can’t guarantee file access or recovery. Keep a separate copy.\n\n'
