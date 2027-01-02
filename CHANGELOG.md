# blobhound changelog

⚠️ **blobhound is in alpha. We can’t guarantee file access or recovery. Keep independent copies of important files.**

<!-- Collect changes under "## Unreleased". On release, give that section a version
and date. Explain what changed since the previous release, who benefits, and
any action needed for existing files, access, settings or backups. -->

## [0.0.2](https://github.com/blobhound/blobhound/releases/tag/v0.0.2) — 2027-01-02

**Codex, Claude Code and Pi can now call blobhound tools directly through MCP.** Agents previously ran shell commands through the skill. Try asking Claude Code to find the notes you saved with Codex and download Friday’s version as `friday.md`.

### What changed

- **Eight optional tools.** List files, search, inspect metadata, browse versions, upload, update, download and delete. The skill and CLI still work if you skip MCP.
- **MCP reads and writes local files only inside your project folder.** Hidden paths and links are blocked. Downloads never overwrite a file. Deletion requires confirmation. If your agent can’t show the form, use the CLI.
- **Setup can verify your email** when you create keys for hosted storage. Keyring errors now link to [troubleshooting steps](https://blobhound.ai/guide#keyring-access).
- **No OS keyring?** Setup can encrypt your keys in a file. If you opt into automatic access, it saves the passphrase in plain text in a separate private file. Anyone who can read both files can use your keys.
- **Using S3?** Enable MCP with your bucket settings active. If your agent later lacks S3 credentials, the transfer stops. Your file stays off hosted storage.

### Upgrading from 0.0.1

- **No migration needed.** Rerun the installer with your existing keys. Choose agents interactively or use `--codex-mcp`, `--claude-mcp` or `--pi-mcp`. Claude Code uses your user profile across trusted projects. Restart Codex or Claude Code, or run `/reload` in Pi, then check `/mcp`.
- **Already using a list-only connection?** Setup asks before granting workspace access. Decline to keep listing only.
- **Backup compatibility.** Version 0.0.2 accepts passphrases shorter than 16 bytes. Version 0.0.1 can’t restore those backups, so update the receiving device first. Use a long, unique passphrase.

[Compare with 0.0.1](https://github.com/blobhound/blobhound/compare/v0.0.1...v0.0.2)

## [0.0.1](https://github.com/blobhound/blobhound/releases/tag/v0.0.1) — 2026-12-27

**Save a file with one agent and find it with another.** Ask Codex to save `expenses.csv` as “Lisbon travel expenses.” Then ask Claude Code to find the report by description. Both agents need the same keys and storage.

### What shipped

- **Encrypted storage.** The skill works with Codex, Claude Code, Pi and Antigravity. Files are encrypted on your device before upload to 5 GiB of free hosted storage or your own S3-compatible bucket.
- **Private search.** Search filenames, descriptions and tags by keyword or meaning. Search runs on your device and doesn’t read file contents.
- **File history.** Ask your agent to save edits as a new version. You can download an earlier draft under a new name without disturbing the latest copy. Hosted storage keeps the latest copy without a time limit. Older versions expire 14 days after replacement or their last download, whichever is later.
- **Key backup and recovery.** Export an encrypted backup before switching computers. Restore it on the new device to open your existing files. Verifying your email alone can’t restore your keys.

### If you installed an earlier build labeled 0.0.1

The version number was reused. Run `~/.local/share/blobhound/scripts/blobhound versions --help` to check for file history. If the command is missing, rerun the installer and keep your existing keys.
