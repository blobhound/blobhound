<div align="center">

# 🐾 blobhound

**Save a file with one AI agent. Find it by description with another.**

Free, [open source](LICENSE) storage for **Codex**, **Claude Code**, **Antigravity** and **Pi**.

🔒 End-to-end encryption &nbsp; · &nbsp; 🛡️ Hybrid post-quantum encryption &nbsp; · &nbsp; 🔎 On-device embedding generation

[What it does](#-what-it-does) &nbsp; · &nbsp; [How it works](#-how-it-works) &nbsp; · &nbsp; [Install](#-how-to-install) &nbsp; · &nbsp; [Examples](#-examples) &nbsp; · &nbsp; [Security](#-security-and-privacy) &nbsp; · &nbsp; [Credits](#-credits)

</div>

> [!WARNING]
> **During alpha, we can’t guarantee file access or recovery. Keep a separate copy of anything important.** The latest hosted version has no time limit. Older versions expire 14 days after you replace them or last download them, whichever comes later. Your own bucket follows its own retention rules.

## 🎯 What it does

Use blobhound to carry notes, plans and code from one agent to another, even across computers.

💻 **Friday afternoon** · *Codex on your laptop*

> Save `kickoff.md` to blobhound as the Atlas kickoff notes. Tag it `planning`.

🖥️ **Monday morning** · *Claude Code on your desktop*

> Find the Atlas kickoff notes in blobhound and turn the action items into a checklist. Include any owners and deadlines mentioned in the notes.

Both agents use the **same blobhound identity and storage**. You don’t need the original chat, the exact filename or a copy of the file on your desktop.

## 🔄 How it works

1. **📥 Save a file.** blobhound reads the filename on your device. You or your agent can add a description and tags.
2. **🔒 Encrypt and upload.** blobhound encrypts the file and its details separately on your device, then sends them to free cloud storage or your own S3-compatible bucket.
3. **🔎 Find it later.** Ask any of your agents for the file in your own words. blobhound searches filenames, descriptions and tags on your device. It never searches inside files.
4. **📂 Open the original.** blobhound checks the download for changes and decrypts it locally. Your agent can then read the file, compare drafts or summarize your notes.

## 🚀 How to install

On **macOS or Linux**, run this command in your terminal. One install covers all four agents on this computer.

```sh
curl -fsSL https://blobhound.ai/install.sh | bash
```

[View the installer](https://blobhound.ai/install.sh) · [Read the blobhound guide](https://blobhound.ai/guide) · [Changelog](CHANGELOG.md)

### Create or restore your keys

**New to blobhound?** Enter **`y`** when the installer offers to create your first keys. These keys form your blobhound identity. By default, blobhound stores them in your **OS keyring** so your local agents can use the same identity.

**Using Codex, Claude Code or Pi?** When setup offers MCP file tools, choose which agents can use them. If you previously enabled listing only, you can approve an upgrade. Restart Codex or Claude Code, or run `/reload` in Pi. Open a trusted project folder and check `/mcp`.

**In Claude Code**, setup adds blobhound to your user profile so it’s available across trusted projects. Try asking Claude to find a file you saved with Codex and download it into the current folder. A project’s own blobhound configuration can take precedence.

<details>
<summary><strong>What can the MCP tools access?</strong></summary>

Your agent can search your storage, list files, inspect details and browse versions. For uploads and updates it can read individual files in the folder where it starts blobhound. Downloads create new private files there. Use a dedicated project folder. Keep secrets outside it. Hidden paths, links and paths outside the project are blocked.

Deleting a stored version through MCP requires a confirmation form. If your agent can’t show the form, you can delete that version in your terminal. Setup, key backups and recovery stay in your terminal.

</details>

**Already use blobhound on another computer?** Press Enter to skip key creation and [restore your backup](#take-your-keys-with-you). New keys can’t open your existing files. If you’re updating on the same computer, the installer keeps your keys.

**Skipped the prompt or got “no identity” in Codex?** To create your first keys, run this once in your terminal.

```sh
"$HOME/.local/share/blobhound/scripts/blobhound" init
```

<details>
<summary><strong>What if my agent can’t access my OS keyring?</strong></summary>

[See the sandbox and keyring guide](https://blobhound.ai/guide#keyring-access) for Codex, Pi, Claude Code and Linux desktop troubleshooting.

**Already have keys?** Try this in your desktop terminal, outside the agent. It checks storage access without uploading anything or showing file details.

```sh
"$HOME/.local/share/blobhound/scripts/blobhound" list --limit 1 >/dev/null && echo OK
```

- **You see `OK` or a verification request.** Your keys work in the terminal. On Linux, the agent’s sandbox can block access to an unlocked keyring. In Codex, ask for one-time approval to run just the requested blobhound command outside the sandbox.
- **You see a keyring error here too.** Use the same desktop account and keyring where you created or restored your keys. On Linux, check that your Secret Service provider is running. Unlock the keyring if it’s locked. **Keep your existing identity.** Creating new keys won’t restore access to your files.

**Setting up for the first time without a keyring?** If key creation fails, the installer can offer to encrypt your keys in a file. For automatic access, this option saves your passphrase in plain text in a separate private file. **Anyone who can read both files can use your keys.** When you enable MCP, the installer gives the selected agent the path to that file.

If you prefer to enter the passphrase yourself whenever you use the CLI, decline that option and run this command.

```sh
BLOBHOUND_IDENTITY_MODE=file "$HOME/.local/share/blobhound/scripts/blobhound" init
```

Choose a long, unique passphrase. You’ll need it whenever you use these keys. For an agent without a terminal, set `BLOBHOUND_PASSPHRASE_FILE` in its environment to the path of a private file containing the passphrase. Restrict the file to your user (`chmod 600`) and keep it separate from your keys. **Never paste a passphrase into chat.**

</details>

### Choose storage and restart your agent

Once your keys are ready, [back them up](#take-your-keys-with-you), choose a storage option below and **restart your agent**. Use the same keys and storage on each computer.

| Where to save files | What you need | How long files stay |
| --- | --- | --- |
| ☁️ [Free cloud storage from blobhound](#free-cloud-storage-from-blobhound) | A verified email address | No expiry for the latest version. Older versions expire after 14 days of inactivity. |
| 🪣 [Your own S3-compatible bucket](#use-your-own-bucket) | Bucket credentials, no email | You set the retention rules |

### Free cloud storage from blobhound

Each user can save up to **16 MiB per file** and **5 GiB total**, including older versions. Hosted access is currently limited. If it’s unavailable, you can [use your own bucket](#use-your-own-bucket).

📝 **We recommend text files** such as Markdown (`.md`), plain text (`.txt`) and Org mode (`.org`). Agents can read, edit and compare them directly.

You can store any file type. We discourage non-text formats such as PDFs, images and archives because agents may need extra tools to use them.

📬 **Verify your email once** during setup. If you skipped this step, run this command in your own terminal.

```sh
"$HOME/.local/share/blobhound/scripts/blobhound" verify
```

Enter your email, then check your inbox for an eight-digit code. It expires in 10 minutes. **Keep the code out of chat.**

One address can enable one identity. Restoring the same keys on another device brings your verification with you. Email can’t recover your keys or unlock files.

### Use your own bucket

Files go directly from your device to your bucket. Your provider’s charges apply.

<details>
<summary>🪣 <strong>Connect a private S3-compatible bucket</strong></summary>

Use a bucket you control. Give blobhound access to list, read, write and delete its files. Set these values in the environment your agents use, replacing the examples with your provider’s endpoint, bucket name and region.

```sh
export BLOBHOUND_STORAGE=s3
export BLOBHOUND_S3_ENDPOINT=https://s3.example.com
export BLOBHOUND_S3_BUCKET=my-private-bucket
export AWS_REGION=us-east-1
```

Supply `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` privately through your environment or secret manager. Include `AWS_SESSION_TOKEN` for temporary credentials. **Never paste credentials into chat.** Use dedicated credentials limited to this bucket. For providers that put the bucket name in the hostname, set `BLOBHOUND_S3_STYLE=virtual` and keep the bucket name out of the endpoint above.

**Using Codex MCP?** Run setup with your bucket settings active and approve the S3 update if prompted. In `~/.codex/config.toml`, add these names to `env_vars` under `[mcp_servers.blobhound]`. Include optional names only when you use them. Keep credential values in your environment.

```toml
env_vars = [
  "BLOBHOUND_S3_ENDPOINT", "BLOBHOUND_S3_BUCKET", "AWS_REGION",
  "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY",
  "BLOBHOUND_S3_STYLE", "AWS_SESSION_TOKEN" # optional
]
```

The installer sets `BLOBHOUND_STORAGE=s3` for the helper so missing credentials stop file operations. If you manage the MCP entry yourself, check that it selects S3 before you upload.

Restart your agent with those settings. Your device encrypts the file and sends it directly to your bucket. Your credentials stay out of blobhound’s hosted service. Use the same bucket and keys on every device.

Switching storage changes where you save and search. Files stay where you saved them. To switch back to free cloud storage, set `BLOBHOUND_STORAGE=hosted` in the shell and any MCP registration that sets it, then restart your agent.

</details>

## 💬 Examples

Try these requests with two agents that use the same blobhound identity and storage.

| File | Ask one agent to save it | Ask another to use it |
| --- | --- | --- |
| 🗒️ **Markdown** | “Save `decisions.md` to blobhound as the Atlas design decisions.” | “Find the Atlas design notes and summarize what we decided.” |
| 🧳 **Plain text** | “Save `packing.txt` to blobhound as my Lisbon packing list.” | “Find my Lisbon packing list and group the items by bag.” |
| ✅ **Org mode** | “Save `launch.org` to blobhound as the Atlas launch plan.” | “Find the Atlas launch plan and list the TODOs due this week.” |
| 📊 **CSV** | “Save `expenses.csv` to blobhound as my Lisbon travel expenses.” | “Get my Lisbon expenses and total flights and hotels separately.” |
| 💻 **Source code** | “Save `clean.py` to blobhound as the customer import script.” | “Compare the saved import script with my local version.” |

### 🕓 Keep a file’s history

> Save my edited `kickoff.md` as a new version of the Atlas kickoff notes.

> Show me the earlier versions and save Friday’s draft as `kickoff-friday.md`.

**Search and list show the latest version.** Each save uploads a complete encrypted copy. Tell your agent when you’re updating an existing file so it can link the drafts. Two files can share a name and still have separate histories.

On hosted storage, saving a new version gives the previous one **14 days**. Downloading an older version gives that version another 14 days. Browsing history, searching and editing a local copy leave the clock unchanged. You can restore a draft by asking your agent to save it as the newest version.

### Search tips

- 💡 **Describe the file in words you’ll remember.** Give `packing.txt` the description “Lisbon packing list” and the tag `travel`.
- 🧠 **Search by meaning.** Ask for “flights and hotels” to find a file described as “airfare and lodging.” By default, blobhound combines keyword search with embeddings it generates on your device.
- 🎯 **Narrow the results.** Filter by project, tag, file type, document date or when you saved the file. Ask for keyword-only search to skip related terms.

<details>
<summary>🔍 <strong>How search works across devices</strong></summary>

The first search on a new device syncs encrypted file details. blobhound keeps an encrypted local cache and checks for changes each time you search. You need a connection.

**On-device embedding generation.** A built-in model turns your search terms and each file’s name, description and tags into lists of numbers called *embeddings*. Your device compares them in memory to find related meanings. blobhound never sends your query or embeddings to the cloud. Search never decrypts file contents. Keyword-only search skips embedding generation.

With your own bucket, listing, searching and checking history all scan your saved versions and read the details of new ones. This can take longer for large collections and count toward your provider’s request charges.

</details>

<details>
<summary>⌨️ <strong>Use blobhound from the command line</strong></summary>

After installation, open a terminal in the folder containing your file.

```sh
bh="$HOME/.local/share/blobhound/scripts/blobhound"
```

If you haven’t already, [create or restore your keys](#create-or-restore-your-keys). Run `"$bh" verify` for free hosted storage or [configure your bucket](#use-your-own-bucket). Then save a file and search for it.

```sh
"$bh" put --project Atlas --tag planning --description 'Atlas kickoff notes' kickoff.md
"$bh" search --project Atlas --tag planning 'kickoff'
```

Copy the current result’s `id` into `CURRENT_ID` below. After editing `kickoff.md`, save your changes and check the history.

```sh
"$bh" put --update CURRENT_ID kickoff.md
"$bh" versions CURRENT_ID
```

Each version has its own `id`. Use the `file_id` to look up the history even after the first draft expires. To open a particular draft, copy its `id` into `VERSION_ID` and choose a new destination.

```sh
"$bh" get --out atlas-kickoff.md VERSION_ID
```

Deleting a version removes only that copy. If you delete the latest version, the newest remaining one becomes current. With personal S3 storage, coordinate edits across devices. Two simultaneous saves can produce two current versions.

Use `"$bh" search --keyword-only 'kickoff'` to skip related terms. Run `"$bh" --help` to explore the other commands.

</details>

## 🔐 Security and privacy

**Your files are encrypted before they leave your device.** Only give trusted agents access to your unlocked identity. Your agent can read files you ask it to open.

### One identity, three keys

Each private key has a separate job. **All three stay on your device.**

```text
                             ON YOUR DEVICE

                      +---------------------------+
                      |  Your blobhound identity  |
                      +-------------+-------------+
                                    |
           +------------------------+------------------------+
           |                        |                        |
           v                        v                        v
+---------------------+  +---------------------+  +---------------------+
| Authentication key  |  |  File signing key   |  |   Encryption key    |
+----------+----------+  +----------+----------+  +----------+----------+
           |                        |                        |
           v                        v                        v
    Prove a request          Detect changes           Keep files and
     came from you           to saved files           details private
           |                        |                        |
===========|========================|========================|===========
           v                        v                        v
    Signed requests          File signatures          Encrypted files
     (hosted only)                                      and details

                              CLOUD STORAGE
```

- 🛡️ **Hybrid post-quantum encryption.** blobhound combines [ML-KEM-768 (NIST FIPS 203)](https://csrc.nist.gov/pubs/fips/203/final) with [X25519 (RFC 7748)](https://www.rfc-editor.org/rfc/rfc7748.html) to protect each file’s encryption key.
- ✅ **Verified downloads.** blobhound checks the [ML-DSA-65 (NIST FIPS 204)](https://csrc.nist.gov/pubs/fips/204/final) signature and verifies the entire file before handing it to your agent. If the file was altered, the download fails.

### What can the cloud see?

Connections to free blobhound storage use TLS. The service can see **when you uploaded your meeting notes** and how large the file was. The filename, attendees and decisions stay encrypted.

| What happens to your data | What that includes |
| --- | --- |
| 🔒 **Encrypted on your device before upload** | File contents, filename, description, tags, project, document type, reporting period, date and source. |
| 🏠 **Stays on your device** | Private keys, the recovery passphrase, search terms, filters and embeddings. You choose where to keep your encrypted key backup. |
| 👁️ **Visible to the service** | Original and encrypted sizes, upload times, links between versions, file access, sync activity, IP address, identity and file IDs, public signing keys, signatures and checksums of encrypted files. |

📬 **Email verification** helps prevent abuse of free storage. blobhound and Resend see your address and code during verification. To recognize an address later, blobhound links a digital fingerprint of it to your identity. Your own bucket skips this step.

### Optional CLI telemetry

📊 **Telemetry is off by default.** When you create an identity in your terminal, press Enter to leave it off. Setup without a terminal skips the question. Your choice stays on this device.

If you opt in, blobhound sends PostHog the **command name and CLI version** after successful commands such as `put` and `search`. Each event uses a fresh random ID. PostHog receives the network connection from your IP address. The CLI leaves out arguments, filenames, file contents, search terms, credentials and your blobhound identity.

Ask your agent to check or change this setting, or use the terminal. Replace `status` with `on` or `off` to change it.

```sh
"$HOME/.local/share/blobhound/scripts/blobhound" telemetry status
```

Set `DO_NOT_TRACK=1` to disable CLI telemetry regardless of the saved setting. The website uses PostHog separately.

### Take your keys with you

**Switching laptops?** Export all three keys together in one encrypted backup. Those keys also unlock files you save later with the same identity.

> Walk me through backing up my blobhound keys so I can use them on another computer.

Install blobhound on the new computer, **skip key creation**, then ask your agent to guide you through restoring the backup. Enter your passphrase in the terminal. **Never paste it into a chat.**

<details>
<summary>🔑 <strong>Export and restore your keys from the terminal</strong></summary>

On your current computer, run this command and choose a long, unique passphrase when prompted. Older helpers require at least 16 bytes. Update the helper on the receiving computer before restoring a backup made with a shorter passphrase.

```sh
(umask 077 && set -C && "$HOME/.local/share/blobhound/scripts/blobhound" export > blobhound-backup.age)
```

Transfer `blobhound-backup.age` privately to the new computer. After installing blobhound, run this command from the folder containing the backup.

```sh
"$HOME/.local/share/blobhound/scripts/blobhound" recover < blobhound-backup.age
```

If you use your own bucket, [connect it on the new computer](#use-your-own-bucket) too. Ask your agent “What files do I have in blobhound?” to confirm you’re back in.

</details>

🔐 **There’s no password reset.** Keep your backup and passphrase in separate safe places. Your backup contains only your keys. It can’t restore a file that’s been lost or deleted.

## 🧡 Credits

- [age](https://github.com/FiloSottile/age) and [HPKE](https://pkg.go.dev/filippo.io/hpke) for encryption
- [Go crypto/mldsa](https://pkg.go.dev/crypto/mldsa) for digital signatures
- [go-keyring](https://github.com/zalando/go-keyring) for local key storage
- [Model2Vec](https://github.com/MinishLab/model2vec) and [potion-base-2M](https://huggingface.co/minishlab/potion-base-2M) for local search
- [Cobra](https://github.com/spf13/cobra) for the command line

---

<div align="center">

**🐾 blobhound** &nbsp; · &nbsp; [🚀 Install](#-how-to-install) &nbsp; · &nbsp; [📄 Apache 2.0](LICENSE)

</div>
