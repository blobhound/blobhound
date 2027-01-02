#!/usr/bin/env bash
# Exercise the package with isolated homes, including one with spaces.
set -euo pipefail
umask 077
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/blobhound-test.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
name="blobhound-$(go env GOOS)-$(go env GOARCH)"
tar -xzf "dist/$name.tar.gz" -C "$work"
cp "dist/$name.tar.gz" "$work/"
digest=$(shasum -a 256 < "$work/$name.tar.gz")
sed -e 's/@TAG@/v0.0.0/' -e "s/@SUMS@/${digest%% *}  $name.tar.gz/" scripts/download.sh.in > "$work/download.sh"
cmp LICENSE "$work/$name/LICENSE"
grep -q "^filippo.io/age " "$work/$name/DEPENDENCY_LICENSES"
cp dist/cli.test "$work/"
installer="$work/$name/install.sh"
unset CLAUDE_CONFIG_DIR CODEX_HOME PI_CODING_AGENT_DIR BLOBHOUND_IDENTITY BLOBHOUND_IDENTITY_MODE BLOBHOUND_PASSPHRASE_FILE
unset BLOBHOUND_STORAGE BLOBHOUND_S3_ENDPOINT BLOBHOUND_S3_BUCKET BLOBHOUND_S3_STYLE
export HOME="$work/Test Home"
export XDG_CONFIG_HOME="$HOME/.config"
mkdir "$HOME"
cd "$work"

"$installer" --dry-run > "$work/plan"
grep -Fq "Skill link         $HOME/.agents/skills/blobhound" "$work/plan"
if grep -q 'installed' "$work/plan"; then exit 1; fi
[[ ! -e $HOME/.local && ! -e $HOME/.agents ]]
if "$installer" --agent unknown; then exit 1; fi

# A conflict in the last target must leave the others untouched.
conflict="$HOME/.gemini/config/skills/blobhound"
mkdir -p "$conflict"
echo keep > "$conflict/SKILL.md"
if "$installer"; then exit 1; fi
[[ ! -e $HOME/.agents && $(cat "$conflict/SKILL.md") == keep ]]
mv "$conflict" "$HOME/other-skill"

# Never overwrite an unrelated directory at the shared installation path.
dest="$HOME/.local/share/blobhound"
mkdir -p "$dest"
if "$installer"; then exit 1; fi
rmdir "$dest"
printf 'yes\n' | TERM=xterm-256color NO_COLOR= "$installer" > "$work/installed"
command_path='~/.local/share/blobhound/scripts/blobhound'
if grep -Eq $'\033|Skill link|Skill and helper|Run init now' "$work/installed"; then exit 1; fi
grep -Fq 'Skill and CLI installed' "$work/installed"
grep -q 'S3-compatible bucket' "$work/installed"
grep -Fq 'https://blobhound.ai/guide#s3' "$work/installed"
grep -Fxq "      $command_path init" "$work/installed"
grep -Fxq "      $command_path recover < blobhound-backup.age" "$work/installed"
grep -Fxq "      $command_path verify" "$work/installed"
grep -q 'telemetry is off by default' "$work/installed"
[[ $("$dest/scripts/blobhound" telemetry status) == off ]]
# Let Cobra finish writing before grep exits. An early pipe close can cause SIGPIPE.
"$dest/scripts/blobhound" verify --help > "$work/verify-help"
grep -q 'one-time code' "$work/verify-help"
"$dest/scripts/blobhound" mcp --help > "$work/mcp-help"
grep -q 'list tool' "$work/mcp-help"
touch "$dest/keep"
echo old > "$dest/SKILL.md"
"$installer" </dev/null
[[ -f $dest/keep ]]
for root in .agents/skills .gemini/config/skills .claude/skills; do
    skill="$HOME/$root/blobhound"
    [[ $skill -ef $dest && -x $skill/scripts/blobhound ]]
    cmp "$skill/SKILL.md" "$name/skills/blobhound/SKILL.md"
    cmp "$skill/agents/openai.yaml" "$name/skills/blobhound/agents/openai.yaml"
done

# A replaced helper must never redirect the updater into another file.
mv "$dest/scripts/blobhound" "$work/helper"
ln -s "$dest/keep" "$dest/scripts/blobhound"
if "$installer"; then exit 1; fi
[[ ! -s $dest/keep && -L $dest/scripts/blobhound ]]
unlink "$dest/scripts/blobhound"
mv "$work/helper" "$dest/scripts/blobhound"

HOME="$work/selected" "$installer" --agent pi --agent codex --skills-dir "$work/extra skills" </dev/null
[[ ! -e $work/selected/.claude && ! -e $work/selected/.gemini ]]
[[ "$work/extra skills/blobhound" -ef "$work/selected/.agents/skills/blobhound" ]]

# Use a stand-in for Codex so this test never changes a developer's config.
(
    export HOME="$work/Codex Home" CODEX_HOME="$work/Codex Home/.codex"
    export XDG_CONFIG_HOME="$HOME/.config" DBUS_SESSION_BUS_ADDRESS="unix:path=$work/session"
    mkdir -p "$HOME" "$work/codex-bin"
    cat > "$work/codex-bin/codex" <<'SH'
#!/usr/bin/env bash
set -eu
case "$*" in
    'mcp get blobhound --json')
        if [[ -n ${GET_ERROR:-} ]]; then echo "$GET_ERROR" >&2; exit 1; fi
        if [[ ! -f $HOME/registered ]]; then echo "Error: No MCP server named 'blobhound' found." >&2; exit 1; fi
        printf '{"enabled":true,"transport":{"command":"%s/.local/share/blobhound/scripts/blobhound","args":["mcp","--workspace","."]}}\n' "$HOME" ;;
    'mcp add blobhound '*) set -C; printf '%s\n' "$@" > "$HOME/registered" ;;
    *) exit 1 ;;
esac
SH
    chmod +x "$work/codex-bin/codex"
    export PATH="$work/codex-bin:$PATH"
    "$installer" --codex-mcp --dry-run > plan
    grep -q 'Codex MCP' plan
    [[ ! -e $HOME/registered && ! -e $HOME/.local ]]
    "$installer" --agent codex </dev/null > log
    [[ ! -e $HOME/registered ]]
    if GET_ERROR='Invalid config.toml' "$installer" --codex-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -q 'Cannot safely read Codex' log
    [[ ! -e $HOME/registered ]]
    "$installer" --codex-mcp </dev/null > log
    helper="$HOME/.local/share/blobhound/scripts/blobhound"
    [[ -x $helper && $HOME/.agents/skills/blobhound/scripts/blobhound -ef $helper ]]
    printf '%s\n' mcp add blobhound --env "DBUS_SESSION_BUS_ADDRESS=$DBUS_SESSION_BUS_ADDRESS" \
        --env "XDG_CONFIG_HOME=$XDG_CONFIG_HOME" -- "$helper" mcp --workspace . > expected
    cmp expected "$HOME/registered"
    "$installer" --codex-mcp </dev/null > log
    grep -q 'Keeping your existing blobhound MCP' log
    # Standalone Codex users may have no JSON reader on PATH.
    mkdir "$work/no-node"
    for tool in bash dirname mkdir mktemp readlink install mv rm; do
        ln -s "$(command -v "$tool")" "$work/no-node/$tool"
    done
    PATH="$work/no-node:$work/codex-bin" "$installer" --codex-mcp </dev/null > log
    grep -q 'Keeping your existing blobhound MCP' log
    cmp expected "$HOME/registered"
    if BLOBHOUND_STORAGE=s3 "$installer" --codex-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -q 'approve the update' log
    if grep -q 'Codex starts enabled' log; then exit 1; fi
    cmp expected "$HOME/registered"
    mv "$HOME/registered" "$HOME/previous"
    AWS_SECRET_ACCESS_KEY=never-persist AWS_SESSION_TOKEN=never-persist BLOBHOUND_S3_BUCKET=example \
        "$installer" --codex-mcp </dev/null > log
    grep -Fxq 'BLOBHOUND_STORAGE=s3' "$HOME/registered"
    grep -Fq 'env_vars = [' log
    if grep -q 'never-persist' log "$HOME/registered"; then exit 1; fi
    [[ ! -e $HOME/.claude && ! -e $HOME/.gemini ]]
)

# Pi shares the skill directory with Codex, but registration is per host.
(
    export HOME="$work/Pi Home" PI_CODING_AGENT_DIR="$work/Pi profile"
    export XDG_CONFIG_HOME="$HOME/.config" CODEX_HOME="$HOME/.codex"
    mkdir -p "$HOME" "$PI_CODING_AGENT_DIR" "$work/pi-bin"
    cat > "$work/pi-bin/pi" <<'SH'
#!/usr/bin/env bash
set -eu
[[ $1 == mcp && $2 == add && $3 == blobhound ]] || exit 1
set -C
printf '%s\n' "$@" > "$HOME/pi-registration"
SH
    chmod +x "$work/pi-bin/pi"
    export PATH="$work/pi-bin:$work/codex-bin:$PATH"
    "$installer" --pi-mcp --dry-run > plan
    grep -q 'Pi MCP' plan
    [[ ! -e $HOME/pi-registration && ! -e $HOME/.local ]]
    "$installer" --agent pi </dev/null > log
    [[ ! -e $HOME/pi-registration ]]
    "$installer" --pi-mcp </dev/null > log
    grep -Fxq "$HOME/.local/share/blobhound/scripts/blobhound" "$HOME/pi-registration"
    grep -Fxq direct "$HOME/pi-registration"
    grep -Fxq -- --workspace "$HOME/pi-registration"
    [[ ! -e $HOME/registered && ! -e $HOME/.claude && ! -e $HOME/.gemini ]]
    printf '%s\n' '{"mcpServers":{"blobhound":{"enabled":false,"command":"custom"}}}' > "$PI_CODING_AGENT_DIR/mcp.json"
    "$installer" --pi-mcp </dev/null > log
    grep -q 'Keeping your existing blobhound MCP configuration in Pi' log
    printf '{invalid' > "$PI_CODING_AGENT_DIR/mcp.json"
    if "$installer" --pi-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -q 'Cannot safely read Pi' log
    grep -Fxq '{invalid' "$PI_CODING_AGENT_DIR/mcp.json"
)

# Claude's status command can launch an existing server. Only add, remove
# and restore a user-scoped entry. Keep the real profile out of this test.
(
    export HOME="$work/Claude Home" CLAUDE_CONFIG_DIR="$work/Claude profile"
    export XDG_CONFIG_HOME="$HOME/.config" DBUS_SESSION_BUS_ADDRESS="unix:path=$work/session"
    mkdir -p "$HOME" "$work/claude-bin"
    helper="$HOME/.local/share/blobhound/scripts/blobhound"
    profile="$CLAUDE_CONFIG_DIR/.claude.json"
    cat > "$work/claude-bin/claude" <<'SH'
#!/usr/bin/env bash
set -eu
profile="${CLAUDE_CONFIG_DIR:-$HOME}/.claude.json"
case "$*" in
    'mcp add blobhound --scope user --transport stdio '*)
        [[ ${FAIL_ADD:-} != yes ]] || exit 1
        printf '%s\n' "$@" > "$HOME/added"
        printf '{"mcpServers":{"blobhound":{"type":"stdio","command":"%s/.local/share/blobhound/scripts/blobhound","args":["mcp","--workspace","."]}}}\n' "$HOME" > "$profile" ;;
    'mcp remove --scope user blobhound') mv "$profile" "$HOME/removed" ;;
    'mcp add-json --scope user blobhound -') cat > "$HOME/rollback" ;;
    *) touch "$HOME/unexpected"; exit 1 ;;
esac
SH
    chmod +x "$work/claude-bin/claude"
    export PATH="$work/claude-bin:$work/codex-bin:$PATH"
    "$installer" --claude-mcp --dry-run > plan
    grep -Fq 'Claude Code MCP (user scope)' plan
    grep -Fq "$CLAUDE_CONFIG_DIR/skills/blobhound" plan
    "$installer" --codex-mcp --claude-mcp --pi-mcp --dry-run > plan
    [[ $(grep -c '^Skill link' plan) == 2 && $(grep -c 'mcp --workspace' plan) == 3 ]]
    [[ ! -e $HOME/.local && ! -e $CLAUDE_CONFIG_DIR ]]
    if PATH="$work/no-node" "$installer" --claude-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -Fq 'Install the Claude Code CLI' log
    [[ ! -e $HOME/.local ]]
    "$installer" --agent claude </dev/null > log
    [[ $CLAUDE_CONFIG_DIR/skills/blobhound/scripts/blobhound -ef $helper && ! -e $HOME/added ]]
    [[ ! -e $HOME/.agents && ! -e $HOME/.gemini && ! -e $HOME/.claude ]]
    "$installer" --claude-mcp </dev/null > log
    grep -q 'Start Claude Code.*/mcp' log
    printf '%s\n' mcp add blobhound --scope user --transport stdio --env "DBUS_SESSION_BUS_ADDRESS=$DBUS_SESSION_BUS_ADDRESS" \
        --env "XDG_CONFIG_HOME=$XDG_CONFIG_HOME" -- "$helper" mcp --workspace . > expected
    cmp expected "$HOME/added"
    mv "$HOME/added" "$HOME/first"
    PATH="$work/no-node:$work/claude-bin" "$installer" --claude-mcp </dev/null > log
    grep -q 'Keeping your existing blobhound MCP configuration in Claude Code' log
    [[ ! -e $HOME/added && ! -e $HOME/removed ]]
    printf '{"mcpServers":{"blobhound":{"command":"/custom","env":{"SECRET":"keep-private"}}}}' > "$profile"
    "$installer" --claude-mcp </dev/null > log
    grep -q 'Keeping your existing' log
    grep -q 'keep-private' "$profile"
    if grep -q 'keep-private' log; then exit 1; fi
    printf '{invalid' > "$profile"
    if "$installer" --claude-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -q 'Cannot safely read Claude Code' log
    grep -Fxq '{invalid' "$profile"
    mv "$profile" "$HOME/malformed"
    ln -s "$HOME/malformed" "$profile"
    if "$installer" --claude-mcp </dev/null > log 2>&1; then exit 1; fi
    unlink "$profile"
    unset CLAUDE_CONFIG_DIR
    profile="$HOME/.claude.json"
    legacy=$(printf '{"type":"stdio","command":"%s","args":["mcp"]}' "$helper")
    printf '{"unrelated":"keep-private","mcpServers":{"blobhound":%s}}' "$legacy" > "$profile"
    if "$installer" --claude-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -Fq 'approve the update' log
    [[ ! -e $HOME/removed && ! -e $HOME/added ]]
    mkdir -p "$XDG_CONFIG_HOME/blobhound"
    touch "$XDG_CONFIG_HOME/blobhound/identity"
    run_claude() {
        local command="bash '$installer'"
        if [[ ${1:-} != all ]]; then command+=' --agent claude'; fi
        if [[ $OSTYPE == darwin* ]]; then
            script -q /dev/null bash -c "$command"
        else
            SHELL=/bin/bash script -qec "$command" /dev/null
        fi
    }
    printf 'n\n' | run_claude > log
    grep -q 'Upgrade blobhound MCP in Claude Code' log
    [[ ! -e $HOME/removed && ! -e $HOME/added ]]
    if printf 'y\n' | FAIL_ADD=yes run_claude > log; then exit 1; fi
    grep -q 'Restored the previous Claude Code entry' log
    [[ $(cat "$HOME/rollback") == "$legacy" ]]
    mv "$HOME/removed" "$profile"
    printf 'y\n' | run_claude > log
    cmp expected "$HOME/added"
    mv "$profile" "$HOME/upgraded"
    mv "$HOME/added" "$HOME/last"
    printf 'n\n' | run_claude > log
    grep -Fq 'Enable blobhound MCP file tools in Claude Code' log
    [[ ! -e $HOME/added && ! -e $profile ]]
    # Default interactive setup with only Claude Code available.
    for tool in script grep ln; do
        ln -s "$(command -v "$tool")" "$work/no-node/$tool"
    done
    printf 'y\n' | PATH="$work/claude-bin:$work/no-node" run_claude all > log
    grep -Fq 'Enable blobhound MCP file tools in Claude Code' log
    cmp expected "$HOME/added"
    mv "$profile" "$HOME/default"
    AWS_SECRET_ACCESS_KEY=never-persist AWS_SESSION_TOKEN=never-persist BLOBHOUND_STORAGE=s3 \
        "$installer" --claude-mcp </dev/null > log
    grep -Fxq 'BLOBHOUND_STORAGE=s3' "$HOME/added"
    if grep -q 'never-persist' log "$HOME/added"; then exit 1; fi
    [[ ! -e $HOME/unexpected && ! -e $HOME/registered && ! -e .mcp.json ]]
)

# Run the piped release script in a real terminal, with a local archive and
# file-mode keys so the test never needs a desktop keyring.
(
    mkdir bin
    cat > bin/curl <<'SH'
#!/usr/bin/env bash
set -eu
while [[ $1 != --output ]]; do shift; done
cp "./${3##*/}" "$2"
SH
    chmod +x bin/curl
    export PATH="$work/bin:$work/codex-bin:$PATH" DO_NOT_TRACK=1 BLOBHOUND_IDENTITY_MODE=file
    export BLOBHOUND_IDENTITY="$work/test identity" BLOBHOUND_PASSPHRASE_FILE="$work/pass"
    run_install() {
        local command='cat download.sh | bash -s -- --agent codex'
        if [[ $OSTYPE == darwin* ]]; then
            script -q /dev/null bash -c "$command"
        else
            SHELL=/bin/bash script -qec "$command" /dev/null
        fi
    }
    export TERM=xterm-256color
    unset NO_COLOR
    # A passphrase entered for manual file mode is unavailable to an MCP process.
    (
        unset BLOBHOUND_PASSPHRASE_FILE
        export BLOBHOUND_IDENTITY="$work/prompt-only"
        printf 'y\ninteractive-test\ninteractive-test\nn\n' | run_install > log
        grep -q 'Codex MCP setup skipped' log
        [[ -f $BLOBHOUND_IDENTITY && ! -e $HOME/registered ]]
    )
    printf '\n' | run_install > log
    grep -Fq $'\033[1;36m' log
    grep -Fq 'Run init now? [y/N]' log
    grep -Fq 'a passphrase-encrypted file' log
    grep -Fq "$command_path init" log
    [[ ! -e $BLOBHOUND_IDENTITY ]]
    export NO_COLOR=1
    printf 'y\n' | run_install > log
    if grep -Fq $'\033' log; then exit 1; fi
    grep -q 'Key setup failed' log
    grep -Fq "$command_path init" log
    [[ ! -e $BLOBHOUND_IDENTITY ]]
    head -c 32 /dev/urandom > "$BLOBHOUND_PASSPHRASE_FILE"
    # Decline MCP registration and hosted verification in the isolated home.
    printf 'YES\nn\nn\n' | run_install > log
    grep -q 'Created your keys' log
    grep -q '^age-encryption.org/v1' "$BLOBHOUND_IDENTITY"
    cp "$BLOBHOUND_IDENTITY" saved
    printf 'n\n' | run_install > log
    grep -q 'Keeping your existing' log
    if grep -Eq 'Run init now|scripts/blobhound init' log; then exit 1; fi
    cmp saved "$BLOBHOUND_IDENTITY"
    BLOBHOUND_STORAGE=s3 "$installer" > log
    grep -q 'No email verification needed' log
    if grep -q 'scripts/blobhound verify' log; then exit 1; fi

    # An unavailable Secret Service must not silently create a file identity.
    if [[ $OSTYPE == linux* ]]; then
        unset BLOBHOUND_IDENTITY BLOBHOUND_IDENTITY_MODE BLOBHOUND_PASSPHRASE_FILE
        export DBUS_SESSION_BUS_ADDRESS="unix:path=$work/no-bus"
        # Interrupt the installer precisely after it saves the private file,
        # before init commits an identity. No user credentials are involved.
        (
            export HOME="$work/interrupted" XDG_CONFIG_HOME="$work/interrupted/.config"
            mkdir "$HOME"
            cp -R "$name" interrupted-bundle
            cat > interrupted-bundle/blobhound <<'SH'
#!/usr/bin/env bash
case "$1" in
    --version) echo 'blobhound version 0.0.0' ;;
    init)
        [[ -n ${BLOBHOUND_PASSPHRASE_FILE:-} && -s $BLOBHOUND_PASSPHRASE_FILE ]] || exit 1
        touch "$HOME/passfile-created"
        kill -TERM "$PPID"
        exit 143 ;;
esac
SH
            if printf 'y\ny\nexample\nexample\n' | SHELL=/bin/bash script -qec \
                './interrupted-bundle/install.sh --agent claude' /dev/null > log; then exit 1; fi
            [[ -f $HOME/passfile-created && -z $(ls -A "$HOME/.local/state/blobhound") ]]
        )
        printf 'y\nn\n' | run_install > log
        grep -q 'OS keyring unavailable.*D-Bus' log
        grep -Fq 'https://blobhound.ai/guide#keyring-access' log
        grep -Fq "BLOBHOUND_IDENTITY_MODE=file $command_path init" log
        [[ ! -e $XDG_CONFIG_HOME/blobhound/identity ]]
        mkdir -p "$HOME/.local/state" "$work/other-state"
        ln -s "$work/other-state" "$HOME/.local/state/blobhound"
        printf 'y\n' | run_install > log
        grep -q 'symlinked state directory' log
        [[ -z $(ls -A "$work/other-state") ]]
        unlink "$HOME/.local/state/blobhound"

        # File setup retries empty and mismatched input and accepts a short match.
        printf 'y\ny\n\nshort\nwrong\nshort\nshort\ny\nn\n' | run_install > log
        grep -q 'Passphrase cannot be empty' log
        grep -q 'Passphrases do not match' log
        grep -q 'Created your keys in a passphrase-encrypted file' log
        grep -q '^age-encryption.org/v1' "$XDG_CONFIG_HOME/blobhound/identity"
        # The registration gets only the private file path, never its contents.
        files=("$HOME"/.local/state/blobhound/passphrase.*)
        [[ ${#files[@]} == 1 && $(stat -c %a "${files[0]}") == 600 ]]
        grep -Fxq "BLOBHOUND_PASSPHRASE_FILE=${files[0]}" "$HOME/registered"
        if grep -q 'short' "$HOME/registered"; then exit 1; fi

        # A later Pi install must use the registered path even if a second,
        # newer passphrase file exists. No secret values travel through argv.
        touch "$HOME/.local/state/blobhound/passphrase.XXXXXXXX"
        cat > "$work/pi-bin/codex" <<'SH'
#!/usr/bin/env bash
set -eu
if [[ $1 == mcp && $2 == add && $3 == blobhound ]]; then
    printf '%s\n' "$@" > "$HOME/upgrade"
    exit
fi
[[ $* == 'mcp get blobhound --json' ]]
printf '{"enabled":true,"transport":{"type":"stdio","command":"%s","args":["mcp"],"env":{"XDG_CONFIG_HOME":"%s","BLOBHOUND_PASSPHRASE_FILE":"%s"}}}\n' \
    "$HOME/.local/share/blobhound/scripts/blobhound" "$XDG_CONFIG_HOME" "$SAVED_PATH"
SH
        chmod +x "$work/pi-bin/codex"
        export PATH="$work/pi-bin:$PATH" SAVED_PATH="${files[0]}"
        printf 'y\n' | SHELL=/bin/bash script -qec 'cat download.sh | bash -s -- --agent pi' /dev/null > log
        grep -q 'Enable blobhound MCP file tools in Pi' log
        grep -Fxq "BLOBHOUND_PASSPHRASE_FILE=${files[0]}" "$HOME/pi-registration"
        if grep -q 'short' "$HOME/pi-registration"; then exit 1; fi

        # Claude can use the same private path via Pi without starting Codex.
        mkdir -p "$HOME/.pi/agent"
        printf '{"mcpServers":{"blobhound":{"command":"%s","args":["mcp","--workspace","."],"env":{"BLOBHOUND_PASSPHRASE_FILE":"%s"}}}}' \
            "$HOME/.local/share/blobhound/scripts/blobhound" "${files[0]}" > "$HOME/.pi/agent/mcp.json"
        PATH="$work/claude-bin:$work/codex-bin:$PATH" "$installer" --claude-mcp </dev/null > log
        grep -Fxq "BLOBHOUND_PASSPHRASE_FILE=${files[0]}" "$HOME/added"
        if grep -q 'short' "$HOME/added" log; then exit 1; fi

        # Updating an existing list-only registration needs explicit consent.
        if "$installer" --codex-mcp </dev/null > log 2>&1; then exit 1; fi
        grep -q 'approve the update' log
        [[ ! -e $HOME/upgrade ]]
        printf 'n\n' | run_install > log
        grep -q 'Upgrade blobhound MCP in Codex' log
        [[ ! -e $HOME/upgrade ]]
        printf 'y\n' | run_install > log
        grep -Fxq "BLOBHOUND_PASSPHRASE_FILE=${files[0]}" "$HOME/upgrade"
        [[ $(tail -3 "$HOME/upgrade") == $'mcp\n--workspace\n.' ]]
    fi
)

# Run the existing round trip against the installed helper after moving the bundle.
mv "$name" unpacked
cd "$dest/scripts"
BLOBHOUND_RUN_E2E=1 "$work/cli.test" -test.v -test.run '^TestCLIRoundTrip$'
