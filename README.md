# MailArchive

A simple desktop tool that downloads your **entire IMAP mailbox** 
and keeps it on your own computer, compressed and searchable. 
Runs on Windows, macOS and Linux as a single program with a 
tray icon and a browser UI (German and English).

![Overview of a mailbox](docs/screenshots/overview.png)

## What it does

- **Archives** whole mailboxes over IMAP: parallel connections that adapt to
  the provider's limits, resumable, incremental (later runs only fetch new
  mail), deduplicated and zstd-compressed.
- **Read-only** towards the server. Nothing is deleted, moved or even marked
  as read.
- **Careful with your data.** Every message is stored with its SHA-256 and
  checked on every read, a crash mid-write never loses what's already
  archived, and *Verify* re-reads the whole archive so the next run
  downloads anything damaged again.
- **Exports** everything as plain `.eml` files in the mailbox's folder
  structure, so you're never locked in. Any mail program can open them.
- **Search** (optional index): full text, sender/recipient with suggestions,
  date, size, attachments, folders. Mails open in a sandboxed viewer, and
  remote images stay blocked unless you allow them.
- **Statistics**: mails over time, top senders and recipients, when mail
  arrives, folders, attachment types, largest mails – each one clickable
  into the search.
- Presets for common (mostly German) providers – GMX, WEB.DE, 1&1, IONOS,
  T-Online, Strato, freenet, Posteo, mailbox.org – plus any other IMAP
  server. Passwords live in the OS keychain.

<table>
  <tr>
    <td><img src="docs/screenshots/search.png" alt="Search with filters and the mail viewer"></td>
    <td><img src="docs/screenshots/statistics.png" alt="Statistics"></td>
  </tr>
  <tr>
    <td align="center">Search</td>
    <td align="center">Statistics</td>
  </tr>
</table>

<details>
<summary>Dark mode</summary>

![Search in dark mode](docs/screenshots/search-dark.png)

</details>

## Quick start

### Install

**macOS / Linux** (Terminal):

```sh
curl -fsSL https://github.com/BlackIc3/MailArchive/releases/latest/download/install.sh | sh
```

**Windows** (PowerShell):

```powershell
irm https://github.com/BlackIc3/MailArchive/releases/latest/download/install.ps1 | iex
```

The scripts install for your user only (no admin rights, nothing
system-wide) and add a launcher / start menu entry:

| | Installed to |
|---|---|
| Windows | `%LOCALAPPDATA%\Programs\MailArchive` |
| macOS | `~/Applications/MailArchive.app` |
| Linux | `~/.local/share/mailarchive`, command `mailarchive` |

The binaries aren't code-signed (hobby project, no certificates). Installing
via the script instead of a browser download avoids the Gatekeeper and
SmartScreen warnings. Run the same command again to update. To uninstall,
append `-s -- --uninstall` to the `sh` on macOS/Linux, or use
*Settings → Apps* on Windows. Your archive is never touched either way.

### Use

1. Start **MailArchive**. It opens in your browser at `http://localhost:47321`
   and sits in the tray.
2. **Add mailbox**: enter your address and password. For known providers the
   server is filled in automatically, and *Test connection* checks it.
3. **Archive**. The first run counts everything on the server, then downloads
   it. You can close the window, pause or quit at any time – the next run
   picks up where it stopped.
4. Optionally **create the search index** and look around in *Search* and
   *Statistics*, or **export** everything as `.eml` files.

By default the archive goes to `~/Documents/MailArchive` (changeable in the
settings). That folder is self-contained: copy it to an external drive or
another computer, point MailArchive at it, and you're good. You'll just have
to enter the passwords again.

## Building from source

You need Go ≥ 1.27 and Node ≥ 22.

```sh
git clone https://github.com/BlackIc3/MailArchive.git
cd MailArchive
make build              # builds the web UI, then dist/mailarchive
./dist/mailarchive
```

On macOS the tray needs cgo (Xcode command line tools). Other targets:
`make test` (go vet + tests) and `make check` (+ svelte-check).

### Development mode

```sh
make dev                # or: go run ./cmd/devrun -open
```

This opens **http://localhost:5173** with hot reload for the UI (Vite) and an
automatic rebuild and restart of the Go backend whenever a `.go` file
changes. A failed build keeps the previous version running and prints the
error.

Dev mode stays out of the way of a real installation: all data lives in
`./.dev` (delete it for a fresh start), passwords go to the keychain service
`MailArchive-dev`, the backend uses port 47322, there is no tray icon, and a
**DEV** badge shows next to the logo.

It also starts a local **test IMAP server** with about 1,500 generated German
mails over ten years (some with attachments), throttled like a real provider.
Add the mailbox `test@dev.local` with password `test` to play with it. The
screenshots above were taken with it.

devrun flags: `-open`, `-ui-port 5173`, `-backend-port 47322`, `-no-ui`,
`-imap-port 1993` (0 = off), `-imap-conns 3`, `-imap-rate 1.5` (MB/s).

App flags: `--no-tray`, `--no-browser`, `--port`, `--config-dir`,
`--archive-root`, `--dev`, `--version`.

### How it's put together

- `cmd/mailarchive` is the app, `cmd/devrun` the dev runner.
- `internal/` holds the Go packages: `imapx` (IMAP client), `archive`
  (discovery, archive engine, verify), `pack` (append-only pack files),
  `catalog` (per-mailbox SQLite catalog), `index` (search index and
  statistics), `export`, `server` (local HTTP/SSE API), `tray` and a few
  helpers. Each package's doc comment explains its part; `pack` and
  `catalog` describe the on-disk format.
- `web/` is the Svelte 5 UI, embedded into the binary at build time.

Where things live:

| What | Where |
|---|---|
| Settings, logs | `%AppData%\MailArchive`, `~/Library/Application Support/MailArchive`, `~/.config/MailArchive` |
| Archive | your chosen folder, default `~/Documents/MailArchive` |
| Passwords | OS keychain, service `MailArchive` |

Releases: push a tag `v*` and GitHub Actions builds all platforms and
publishes the release, including the install scripts.

## Not (yet) there

- OAuth sign-in (Gmail, Microsoft 365) – only password / app-password IMAP.
- Self-update, other export formats (mbox, ZIP), uploading to another IMAP
  server.

## License

[MIT](LICENSE)
