#!/usr/bin/env bash
# Install the blobhound skill for the current user, from source or a release bundle.
set -euo pipefail
umask 077

usage() {
    cat <<'HELP'
Usage: ./install.sh [--agent NAME | --skills-dir DIR | --codex-mcp | --pi-mcp]... [--dry-run]

Install or update blobhound for all supported local agents by default.
  --agent NAME       codex, pi, claude, or antigravity (repeatable)
  --codex-mcp        Install for Codex and enable workspace file tools
  --pi-mcp           Install for Pi and enable workspace file tools
  --skills-dir DIR   Register in another harness's skills directory
  --dry-run          Show destinations without building or writing files
  -h, --help         Show this help

Codex and Pi share ~/.agents/skills. Interactive setup offers key creation,
hosted storage verification and optional MCP file tools for Codex and Pi.
Existing keys are left alone. Restart your agent after setup.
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
request_codex=false
codex_mcp=false
offer_codex=false
request_pi=false
pi_mcp=false
offer_pi=false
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
                codex) offer_codex=true; add_root "$shared" ;;
                pi) offer_pi=true; add_root "$shared" ;;
                claude) add_root "$claude" ;;
                antigravity) add_root "$antigravity" ;;
                *) fail 'Expected --agent codex, pi, claude, or antigravity.' ;;
            esac
            shift 2 ;;
        --skills-dir)
            [[ -n ${2:-} && $2 != -* ]] || fail 'Expected --skills-dir DIR.'
            add_root "$2"
            shift 2 ;;
        --codex-mcp) request_codex=true; add_root "$shared"; shift ;;
        --pi-mcp) request_pi=true; add_root "$shared"; shift ;;
        --dry-run) dry_run=true; shift ;;
        -h|--help) usage; exit 0 ;;
        *) fail "Unknown option $1. Run with --help." ;;
    esac
done
if (( ${#roots[@]} == 0 )); then
    roots=("$shared" "$claude" "$antigravity")
    offer_codex=true
    offer_pi=true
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
check_mcp_host() {
    local host=$1 label=$2
    if $dry_run; then
        printf '%-18s %s mcp --workspace . (ask before upgrades)\n' "$label MCP" "$dest/scripts/blobhound"
    else
        command -v "$host" >/dev/null || fail "Install the $label CLI before using --$host-mcp."
    fi
}
if $request_codex; then check_mcp_host codex Codex; fi
if $request_pi; then check_mcp_host pi Pi; fi
if $dry_run; then exit 0; fi

mkdir -p "$HOME/.local/share"
stage=$(mktemp -d "$HOME/.local/share/.blobhound.XXXXXXXX")
pending_passfile=''
cleanup() {
    # Keep the file if init committed an identity just before interruption.
    if [[ -n $pending_passfile && ! -e $identity && ! -L $identity ]]; then
        rm -f -- "$pending_passfile"
    fi
    rm -rf -- "$stage"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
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

interactive=false
if [[ -t 0 && -t 1 && -t 2 ]]; then interactive=true; fi
confirm() {
    local answer
    $interactive && read -r -p "      $1 [y/N] " answer && [[ $answer =~ ^[Yy]([Ee][Ss])?$ ]]
}

# The MCP process has no terminal. Only store a passphrase with explicit
# consent, separately from the identity, and never put it on a command line.
create_file_identity() {
    local dir="$HOME/.local/state/blobhound" first second
    if [[ -L $dir || -L $HOME/.local/state ]]; then
        printf '      Cannot save a passphrase through a symlinked state directory.\n' >&2
        return 1
    fi
    printf '\n      Without a keyring, blobhound can encrypt your keys with a passphrase.\n'
    printf '      For automatic access, it will save the passphrase in plain text in a private file under %s.\n' "$dir"
    printf '      Anyone who can read both files can use your keys.\n'
    confirm 'Create file-based keys and save the passphrase on this computer?' || return 1
    set +x
    while true; do
        IFS= read -rs -p '      Choose a long, unique passphrase: ' first || return 1
        printf '\n'
        if [[ -z $first ]]; then
            printf '      Passphrase cannot be empty.\n'
            continue
        fi
        IFS= read -rs -p '      Confirm passphrase: ' second || return 1
        printf '\n'
        if [[ $first == "$second" ]]; then break; fi
        printf '      Passphrases do not match. Try again.\n'
    done
    mkdir -p "$dir" || return 1
    [[ -d $dir && -O $dir && ! -L $dir ]] || return 1
    pending_passfile=$(mktemp "$dir/passphrase.XXXXXXXX") || return 1
    printf '%s\n' "$first" > "$pending_passfile" || return 1
    unset first second
    BLOBHOUND_IDENTITY_MODE=file BLOBHOUND_PASSPHRASE_FILE="$pending_passfile" "$helper" init >/dev/null || return 1
    export BLOBHOUND_PASSPHRASE_FILE="$pending_passfile"
    pending_passfile=''
    storage='a passphrase-encrypted file'
    saved_passphrase=true
}

# Inspect just the named server. "pi mcp list" would launch unrelated tools.
# Only reuse an installer-owned passphrase path for the same helper and identity.
# Never scan for passphrase files or guess which one is current.
mcp_registration() {
    local host=$1 dir=${PI_CODING_AGENT_DIR:-"$HOME/.pi/agent"} node=node diagnostic
    if ! command -v node >/dev/null; then node="${XDG_DATA_HOME:-$HOME/.local/share}/pi-node/current/bin/node"; fi
    case "$dir" in
        '~') dir=$HOME ;;
        '~/'*) dir="$HOME/${dir:2}" ;;
    esac
    if [[ $host == pi ]]; then
        if [[ ! -e $dir/mcp.json && ! -L $dir/mcp.json ]]; then printf 'absent'; return; fi
        [[ -f $dir/mcp.json && ! -L $dir/mcp.json ]] || return 1
    elif ! diagnostic=$(codex mcp get blobhound --json 2>&1 >/dev/null); then
        # A malformed or inaccessible config must never authorize replacement.
        [[ ${diagnostic##*$'\n'} == "Error: No MCP server named 'blobhound' found." ]] || return 1
        printf 'absent'
        return
    fi
    if ! command -v "$node" >/dev/null; then
        printf '      Node.js is needed to inspect this existing MCP configuration.\n' >&2
        return 1
    fi
    {
        if [[ $host == pi ]]; then cat "$dir/mcp.json"; else codex mcp get blobhound --json; fi
    } 2>/dev/null | "$node" -e '
        const fs = require("node:fs"), path = require("node:path");
        const [host, helper, identity, dir, s3] = process.argv.slice(1);
        const text = fs.readFileSync(0, "utf8").replace(/^\uFEFF/, "");
        function inspect() {
            const doc = JSON.parse(text);
            const entry = host === "pi" ? doc.mcpServers?.blobhound : doc;
            if (entry === undefined) return "absent";
            const t = host === "pi" ? entry : entry.transport;
            if (entry.enabled === false || !t?.command || path.normalize(t.command) !== path.normalize(helper) || t.cwd ||
                entry.disabled_tools?.length || entry.enabled_tools || entry.toolExposure ||
                (entry.exposure && entry.exposure !== "direct" && entry.exposure !== "codemode")) return "existing";
            const args = JSON.stringify(t.args);
            let mode = args === JSON.stringify(["mcp"]) ? "legacy" :
                args === JSON.stringify(["mcp", "--workspace", "."]) ? "workspace" : "existing";
            const env = t.env || {};
            const config = process.platform === "darwin" ? path.join(process.env.HOME, "Library/Application Support")
                : env.XDG_CONFIG_HOME || path.join(process.env.HOME, ".config");
            const normalize = value => path.resolve(value);
            if (normalize(env.BLOBHOUND_IDENTITY || path.join(config, "blobhound/identity")) !== normalize(identity) ||
                t.env_vars?.length || Object.keys(env).some(k => !["DBUS_SESSION_BUS_ADDRESS","XDG_CONFIG_HOME",
                    "BLOBHOUND_IDENTITY","BLOBHOUND_PASSPHRASE_FILE","BLOBHOUND_STORAGE"].includes(k))) return "existing";
            if (env.BLOBHOUND_STORAGE && env.BLOBHOUND_STORAGE !== (s3 === "true" ? "s3" : "hosted")) return "existing";
            if (mode === "workspace" && s3 === "true" && !env.BLOBHOUND_STORAGE) mode = "storage";
            const file = env.BLOBHOUND_PASSPHRASE_FILE;
            if (!file || mode === "existing") return mode;
            if (!path.isAbsolute(file) || file.split("/").includes("..") ||
                normalize(path.dirname(file)) !== normalize(dir) ||
                !/^passphrase\.[A-Za-z0-9]{8}$/.test(path.basename(file))) return "existing";
            let stat;
            try { stat = fs.lstatSync(file); }
            catch (error) { if (error.code === "ENOENT") return mode; throw error; }
            if (!stat.isFile() || stat.uid !== process.getuid() || (stat.mode & 0o077)) return "existing";
            return mode+"|"+file;
        }
        process.stdout.write(inspect());
    ' -- "$host" "$helper" "$identity" "$HOME/.local/state/blobhound" "$s3" 2>/dev/null
}

configure_mcp() {
    local host=$1 label=$2 requested=$3 var args registration mode other prompt candidate
    local passfile=${BLOBHOUND_PASSPHRASE_FILE:-}
    if ! registration=$(mcp_registration "$host"); then
        printf '      Cannot safely read %s MCP settings. Leaving them unchanged.\n' "$label" >&2
        if $requested; then exit 1; fi
        return 0
    fi
    mode=${registration%%|*}
    if [[ $mode == existing ]]; then
        printf '      Keeping your existing blobhound MCP configuration in %s.\n' "$label"
        if $s3; then printf '      Check that this custom registration selects S3 before using it.\n'; fi
        return
    fi
    if [[ -z $passfile && -f $identity && ! -L $identity ]] &&
        grep -q '^age-encryption\.org/v1$' "$identity"; then
        # An older registration cannot unlock a newly created identity.
        candidate=$registration
        if [[ $keys == existing && $candidate != *'|'* ]]; then
            if [[ $host == pi ]]; then other=codex; else other=pi; fi
            candidate=$(mcp_registration "$other" 2>/dev/null) || candidate=absent
        fi
        if [[ $keys != existing || $candidate != *'|'* ]]; then
            printf '      %s MCP setup skipped. This encrypted identity requires a private BLOBHOUND_PASSPHRASE_FILE.\n' "$label" >&2
            printf '      You can still use the CLI with your passphrase in a terminal.\n' >&2
            if $requested; then exit 1; fi
            return 0
        fi
        passfile=${candidate#*|}
        printf '      %s can reuse your private passphrase file. Only the path goes into settings.\n' "$label"
    fi
    if [[ $mode == workspace && $saved_passphrase == false && ( -z $passfile || $registration == "workspace|$passfile" ) ]]; then
        printf '      Keeping your existing blobhound MCP configuration in %s.\n' "$label"
        return 0
    fi
    printf '\n      %s can search your storage, upload and update project files, and download new files.\n' "$label"
    printf '      The helper uses the folder where the agent starts it. Deletion requires confirmation.\n'
    if [[ $mode != absent ]]; then
        if ! $interactive; then
            fail "Existing $label MCP entry unchanged. Rerun setup in a terminal to approve the update."
        fi
        case "$mode" in
            legacy) prompt="Upgrade blobhound MCP in $label to enable file tools?" ;;
            storage) prompt="Update blobhound MCP in $label to use S3 storage?" ;;
            workspace) prompt="Update the private passphrase file path for blobhound MCP in $label?" ;;
        esac
        printf '      Replacing the existing blobhound entry resets its custom settings.\n'
        if ! confirm "$prompt"; then
            printf '      %s settings unchanged.\n' "$label"
            if [[ $mode == storage ]]; then printf '      This registration may still use hosted storage.\n' >&2; fi
            return 0
        fi
    elif ! $requested; then
        confirm "Enable blobhound MCP file tools in $label?" || return 0
    fi
    args=(mcp add blobhound)
    if [[ $host == pi ]]; then args+=(--exposure direct); fi
    # Pin the backend even if the host filters the S3 environment. The
    # helper must fail on missing credentials instead of using hosted storage.
    if $s3; then args+=(--env BLOBHOUND_STORAGE=s3); fi
    local BLOBHOUND_PASSPHRASE_FILE=$passfile
    for var in DBUS_SESSION_BUS_ADDRESS XDG_CONFIG_HOME BLOBHOUND_IDENTITY BLOBHOUND_PASSPHRASE_FILE; do
        [[ -n ${!var:-} ]] || continue
        # Pi interprets some strings as commands or variable references.
        if [[ $host == pi && ( ${!var} == '!'* || ${!var} == *'${'* ) ]]; then
            fail "Pi cannot safely store the literal value of $var."
        fi
        args+=(--env "$var=${!var}")
    done
    "$host" "${args[@]}" -- "$helper" mcp --workspace . || fail "Skill installed, but $label MCP registration failed."
    if [[ $host == pi ]]; then pi_mcp=true; else codex_mcp=true; fi
}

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
saved_passphrase=false
if [[ -e $identity || -L $identity ]]; then
    keys=existing
elif $interactive; then
    printf '\n  🔑  %sFirst time using blobhound?%s\n' "$bold" "$reset"
    printf '      Run init once to create keys in %s.\n' "$storage"
    printf '      %s%s init%s\n' "$accent" "$command_path" "$reset"
    printf '      Already have a backup? Press Enter to skip key creation.\n\n'
    if confirm 'Run init now?'; then
        if "$helper" init >/dev/null; then
            keys=created
        elif [[ -z ${BLOBHOUND_IDENTITY_MODE:-} && -z ${BLOBHOUND_PASSPHRASE_FILE:-} &&
                ! -e $identity && ! -L $identity ]] && create_file_identity; then
            keys=created
        else
            keys=failed
        fi
    fi
fi

s3=false
if [[ ${BLOBHOUND_STORAGE:-} == s3 || ( -z ${BLOBHOUND_STORAGE:-} &&
      -n ${BLOBHOUND_S3_ENDPOINT:-}${BLOBHOUND_S3_BUCKET:-}${BLOBHOUND_S3_STYLE:-} ) ]]; then
    s3=true
fi
if $request_codex || { $interactive && $offer_codex && [[ $keys == created || $keys == existing ]] && command -v codex >/dev/null; }; then
    configure_mcp codex Codex "$request_codex"
fi
if $request_pi || { $interactive && $offer_pi && [[ $keys == created || $keys == existing ]] && command -v pi >/dev/null; }; then
    configure_mcp pi Pi "$request_pi"
fi
verified=false
if [[ $keys == created ]] && ! $s3 && confirm 'Verify your email now for free hosted storage?'; then
    if "$helper" verify; then verified=true; fi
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

if $s3; then
    printf '\n  🪣  %s2. Your S3-compatible bucket%s\n' "$bold" "$reset"
    printf '      Keep your bucket settings in your agent’s environment.\n'
    if $codex_mcp; then
        printf '      In Codex, forward these names under [mcp_servers.blobhound] in config.toml.\n'
        printf '      env_vars = ["BLOBHOUND_S3_ENDPOINT", "BLOBHOUND_S3_BUCKET", "BLOBHOUND_S3_STYLE", "AWS_REGION", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"]\n'
        printf '      Keep credential values out of config.toml. Missing S3 settings will stop file operations.\n'
    fi
    printf '      No email verification needed. Your bucket’s retention rules apply.\n'
elif $verified; then
    printf '\n  ☁️  %s2. Hosted storage is ready%s\n' "$bold" "$reset"
else
    printf '\n  ☁️  %s2. Choose storage%s\n' "$bold" "$reset"
    printf '      For 5 GiB of free cloud storage, verify your email once.\n'
    printf '      %s%s verify%s\n' "$accent" "$command_path" "$reset"
    printf '      Or bring your own S3-compatible bucket. No email needed.\n'
    printf '      https://blobhound.ai/guide#s3\n'
fi
printf '\n  🐾  %s3. Restart your agent%s\n' "$bold" "$reset"
if $codex_mcp; then
    printf '      Codex starts enabled MCP servers automatically. Check /mcp in Codex.\n'
fi
if $pi_mcp; then
    printf '      In Pi, run /reload and check /mcp for blobhound.\n'
fi
printf '      Try “List my files in blobhound.”\n'
printf '      Setup and troubleshooting at https://blobhound.ai/guide\n'
printf '\n  ⚠️  The latest hosted version has no time limit. Older versions expire\n'
printf '      14 days after replacement or their last download, whichever is later.\n'
printf '      We can’t guarantee file access or recovery. Keep a separate copy.\n\n'
