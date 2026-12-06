# Installation and update contract

The [user guide](https://docs.fased.ai/guide/install) describes the end-user flow. Official releases live on [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest) with zero Go, Node, or Git dependencies.

## Choose your install

1. **Desktop App (Recommended for daily personal use — macOS, Windows, Linux Desktop):**
   - Download the installer for your OS from [Latest Release](https://github.com/fased-ai/fased-app/releases/latest): **macOS** `.dmg` (`arm64`), **Windows** `-setup.exe` (`amd64`), or **Linux** `.deb` / `.rpm` / `.AppImage` (`amd64` + `arm64`).
   - Runs locally with isolated `fased-app signer-daemon` and OS Keychain sealing, or connects to a remote VPS via **Settings → Connection**.

2. **Local Terminal / CLI Installer (macOS, Linux, Windows `amd64` + `arm64`, zero `sudo`):**
   - **macOS / Linux:** `curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash`
   - **Windows (PowerShell):** `irm https://github.com/fased-ai/fased-app/releases/latest/download/install.ps1 | iex`
   - Installs Fased for your user, starts the background service on `127.0.0.1:7331`, and opens the UI where you set an **Owner Password** and optional **Passkey**.

3. **Remote Linux VPS (Recommended for 24/7 Automated Mining & Tasks):**
   - Log in over SSH (`ssh root@<VPS_IP>`) and run one command:
     ```bash
     curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash -s -- --server
     ```
   - Automatically enables `--hardened` separate-UID Custody V2 (`fased-signer` + `fased-app`, `SO_PEERCRED`, `systemd-creds`, `1 GiB` auto-swap on `< 1.5 GiB` RAM hosts) and root-isolated updater units (`fased-updater.{service,path,timer}`).
   - Starts immediately over SSH tunnel, then prompts to enable private **Tailscale HTTPS** (or run `sudo fased server tailscale` anytime later). After Tailscale is connected, optionally close public inbound ports with `sudo fased server firewall --lock-public`.

## First-run access & pairing

- **Local (`127.0.0.1:7331`):** Create your **Owner Password** (`>= 6` chars) and optionally register a 1-tap **Passkey** (`Touch ID` / `Windows Hello` / `YubiKey`). Configure UI lock timeout (`15m`–`24h` or `Never`) in **Settings → General**.
- **Remote VPS (`https://<host>.<tailnet>.ts.net` or SSH tunnel):** Claim via the first-run link (`#setup=` or `sudo fased pair`), create a strong **Owner Password** (`>= 12` chars), optionally enroll a **Passkey**, and pair extra browsers or the Desktop app anytime via `sudo fased pair`.

## Updates & safety defaults

- **Updates (`fased update self` / UI **Settings → Updates**):** Verify SHA-256 + Ed25519 manifest `.sig` + SLSA provenance, preserve all keys, limits, and SQLite state, and auto-roll back if post-update health checks fail.
- **Safety defaults:** Live non-WEN Mainnet execution, Mainnet custody, and automatic updates remain off by default (`updater: false`, `0` telemetry).

See [Updates](updates.md) for local, remote hardened VPS, and CLI update details.
