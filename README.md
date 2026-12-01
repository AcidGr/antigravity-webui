# Antigravity WebUI

A minimal, zero-dependency, pure passthrough local launcher and reverse proxy for **Google Antigravity's official WebUI** on Linux (`x86_64` and `arm64` / `aarch64`, including headless servers and Android Linux chroots).

## Why?

Google's official Antigravity Remote Control routes browser traffic through `antigravity.google.com` cloud relays even when accessing your own local or LAN machine.

**Antigravity WebUI** runs Google's unmodified official `language_server --standalone` binary directly on your machine and exposes its built-in official WebUI over a direct local/LAN HTTP + WebSocket reverse proxy:

* **100% Official Unmodified Core & UI**: Downloads the official `language_server` binary directly from Google's public release bucket (`storage.googleapis.com/antigravity-public/...`). Zero JS/CSS/RPC/WebSocket patching — only swaps the placeholder 🎁 `<link rel="icon">` tag in HTML SPA routes for Google's official Antigravity favicon and Web App Manifest.
* **Direct Local / LAN Access (Zero Cloud Relay)**: No round-trips through US relay servers; connect directly to `http://127.0.0.1:8765` or your LAN IP.
* **Zero External Go Dependencies**: Built entirely with the Go standard library (`net/http/httputil`, `embed`, `crypto/*`).
* **Version-Pinned by Default, Update on Demand**: Keeps your downloaded `language_server` version stable until you explicitly choose to check or pull updates.
* **Standalone**: Does not depend on `agy` CLI or a desktop Electron environment.

---

## Requirements

* Linux (`x86_64` / `amd64` or `aarch64` / `arm64`)
* Go `1.22+` (for building the lightweight proxy binary)
* `curl`, `tar`, `python3` (for downloading/extracting the official `language_server` archive)

---

## Quick Start

```bash
git clone https://github.com/AcidGr/antigravity-webui.git
cd antigravity-webui
./start.sh
```

On first run, `start.sh` automatically:
1. Downloads the latest official `Antigravity` tarball for your CPU architecture (`linux-arm` or `linux-x64`) and extracts `bin/language_server`;
2. Compiles `antigravity-webui` from `main.go`;
3. Opens the interactive English launcher menu.

### Optional: Install Global `agy-web` Command in `PATH`

```bash
mkdir -p ~/.local/bin
ln -sf "$(pwd)/start.sh" ~/.local/bin/agy-web
```

Ensure `~/.local/bin` is in your `PATH`, then run `agy-web` from any directory.

---

## Commands Reference

### 1. Interactive Launcher Menu (`./start.sh` or `agy-web`)

Running without arguments opens a 3-option interactive menu:

```text
========================================
  Antigravity WebUI Launcher
========================================
  Local version : 2.37.0
  Listen target : http://0.0.0.0:8765
  Service state : Stopped
----------------------------------------
  1) Start service (Foreground / Background)
  2) Check for remote updates
  3) Cancel / Exit
----------------------------------------
```

* **`1) Start service`**: Choose **Foreground** (logs attached to terminal, `Ctrl+C` to stop) or **Background** (daemonized via `nohup`, logs saved to `.runtime/webui.log`). If already running in background, offers restart foreground, restart background, or stop.
* **`2) Check for remote updates`**: Queries Google's official release feed, compares against local `bin/version.txt`, and prompts before downloading/updating.
* **`3) Cancel / Exit`**: Exits immediately without starting or modifying anything.

### 2. Direct Launcher Subcommands

Skip the interactive menu with subcommands:

| Command | Description |
| :--- | :--- |
| `agy-web` (or `./start.sh`) | Open the interactive launcher menu |
| `agy-web fg` | Start the service directly in the foreground (`Ctrl+C` to stop) |
| `agy-web bg` | Start the service in the background and wait until port `8765` responds |
| `agy-web status` | Show local `language_server` version, listen target, PID, and log path |
| `agy-web stop` | Gracefully stop the background proxy and its `language_server` child process |
| `agy-web check` | Check Google's official release feed without downloading |
| `agy-web update` | Download and install the latest official `language_server` (backs up previous binary to `bin/language_server.bak`) |
| `agy-web update --force` | Force re-download even if local version already matches remote |
| `agy-web --help` | Print launcher usage |

### 3. Direct Proxy Binary Flags (`./antigravity-webui`)

You can pass flags after `fg` / `bg` (e.g., `agy-web bg --port 9000`) or configure via environment variables:

| Environment Variable | CLI Flag | Default | Description |
| :--- | :--- | :--- | :--- |
| `PORT` | `--port` | `8765` | Local HTTP port to listen on |
| `HOST` | `--bind` | `0.0.0.0` | Bind address (set `127.0.0.1` for localhost-only access) |
| `AGY_WEBUI_PASSWORD` | `--password` | *(empty)* | Optional HTTP Basic Auth password (recommended if exposing on LAN) |
| `AGY_APP_DATA_DIR` | `--app-data-dir` | `antigravity` | Data directory name under `~/.gemini/` (`antigravity` by default) |
| `LS_BIN` | `--ls-bin` | `./bin/language_server` | Path to the official `language_server` binary |
| `IDE_VERSION` | `--ide-version` | *(from `bin/version.txt`)* | Version string reported to `language_server` |
| `AGY_API_SERVER_URL` | — | `https://generativelanguage.googleapis.com` | Upstream Google API server URL |
| `AGY_CLOUD_CODE_ENDPOINT` | — | `https://daily-cloudcode-pa.googleapis.com` | Upstream Google CloudCode endpoint |

### 4. Utility Scripts (`scripts/`)

| Script | Description |
| :--- | :--- |
| `./scripts/update-ls.sh [--check] [--force]` | Check or download the latest official Google `language_server` binary for `linux-arm` / `linux-x64` |
| `./scripts/fix-migrated-summaries.sh [--dry-run]` | Utility for users who manually copied conversations from `~/.gemini/antigravity-cli` into `~/.gemini/antigravity`: strips `CORTEX_TRAJECTORY_SOURCE_CLI` tags from `agyhub_summaries_proto.pb`, restores original titles, removes orphan entries without `.db` files, and moves duplicate `~/.gemini/antigravity-cli/conversations` aside into a backup directory |

### 5. Development & Testing

```bash
go test -v ./...
go build -o antigravity-webui .
```

---

## First-Time Google Sign-In

1. Start the service (`agy-web fg` or `agy-web bg`) and open `http://127.0.0.1:8765` in your browser.
2. Open **Settings** in the Antigravity WebUI and click **Sign in with Google**.
3. On headless Linux machines without a desktop browser opener, the built-in `xdg-open` shim captures the official Google OAuth URL and prints it in the logs (and writes it to `.runtime/oauth-url.txt`).
4. Open that URL in your browser to complete sign-in. Credentials are stored natively by Google's `language_server` at `~/.gemini/jetski-standalone-oauth-token`.

---

## Architecture

```text
Browser (Phone / Laptop / LAN)
  │  HTTP / WebSocket (http://<host>:8765)
  ▼
antigravity-webui (Go stdlib reverse proxy)
  ├─ Serves official embedded Antigravity favicon & manifest.webmanifest
  ├─ Replaces placeholder 🎁 favicon tag in HTML SPA routes
  ├─ Sets loopback Host / Origin / local CSRF token header
  └─ Passes all JS, CSS, SSE, RPC, and WebSocket streams through unmodified
  │  HTTPS (https://127.0.0.1:<ephemeral-port>)
  ▼
bin/language_server --standalone (Unmodified official Google binary)
  │  gRPC / HTTPS
  ▼
Google Antigravity / CloudCode Backend
```

---

## Notes & Disclaimer

* This project is **not affiliated with or endorsed by Google**.
* It does **not** redistribute any Google binaries (downloaded directly from Google's official servers by the user), does **not** extract or export Google OAuth tokens, and does **not** expose Antigravity as an external model API proxy.
* Intended for **personal, single-user local access only**. Do not expose your instance publicly or share your personal account entitlements with other users.

## License

[MIT](LICENSE)
