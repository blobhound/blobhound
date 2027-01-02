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
    if PATH="$work/no-node:$work/codex-bin" XDG_DATA_HOME="$HOME/.local/share" \
        "$installer" --codex-mcp </dev/null > log 2>&1; then exit 1; fi
    grep -q 'Node.js is needed' log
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
node -e '
    const env = {XDG_CONFIG_HOME: process.env.XDG_CONFIG_HOME, BLOBHOUND_PASSPHRASE_FILE: process.env.SAVED_PATH};
    const command = process.env.HOME + "/.local/share/blobhound/scripts/blobhound";
    console.log(JSON.stringify({enabled:true, transport:{type:"stdio", command, args:["mcp"], env}}));
'
SH
        chmod +x "$work/pi-bin/codex"
        export PATH="$work/pi-bin:$PATH" SAVED_PATH="${files[0]}"
        printf 'y\n' | SHELL=/bin/bash script -qec 'cat download.sh | bash -s -- --agent pi' /dev/null > log
        grep -q 'Enable blobhound MCP file tools in Pi' log
        grep -Fxq "BLOBHOUND_PASSPHRASE_FILE=${files[0]}" "$HOME/pi-registration"
        if grep -q 'short' "$HOME/pi-registration"; then exit 1; fi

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
