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
unset CLAUDE_CONFIG_DIR BLOBHOUND_IDENTITY BLOBHOUND_IDENTITY_MODE BLOBHOUND_PASSPHRASE_FILE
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
    export PATH="$work/bin:$PATH" DO_NOT_TRACK=1 BLOBHOUND_IDENTITY_MODE=file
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
    printf 'YES\n' | run_install > log
    grep -q 'Created your keys' log
    grep -q '^age-encryption.org/v1' "$BLOBHOUND_IDENTITY"
    cp "$BLOBHOUND_IDENTITY" saved
    printf 'y\n' | run_install > log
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
        printf 'y\n' | run_install > log
        grep -q 'OS keyring unavailable.*D-Bus' log
        grep -Fq 'https://blobhound.ai/guide#keyring-access' log
        grep -Fq "BLOBHOUND_IDENTITY_MODE=file $command_path init" log
        [[ ! -e $XDG_CONFIG_HOME/blobhound/identity ]]
    fi
)

# Run the existing round trip against the installed helper after moving the bundle.
mv "$name" unpacked
cd "$dest/scripts"
BLOBHOUND_RUN_E2E=1 "$work/cli.test" -test.v -test.run '^TestCLIRoundTrip$'
