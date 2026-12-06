# Installation and update contract

The [user guide](https://docs.fased.ai/guide/install) describes the end-user flow. Official releases live on [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest) with zero Go, Node, or Git dependencies.

## Choose your install

1. **Desktop App (Recommended for daily personal use — macOS, Windows, Linux Desktop):**
   - Download the installer for your OS from [Latest Release](https://github.com/fased-ai/fased-app/releases/latest): **macOS** `.dmg` (`arm64`), **Windows** `-setup.exe` (`amd64`), or **Linux** `.deb` / `.rpm` / `.AppImage` (`amd64` + `arm64`).
   - Runs locally with isolated `fased-app signer-daemon` and OS Keychain sealing, or connects to a remote VPS via **Settings → Connection**.

2. **Local Terminal / CLI Installer (macOS, Linux, Windows `amd64` + `arm64`, zero `sudo`):**
   - **macOS / Linux:** `curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash`
   - **Windows (PowerShell):** `irm https://github.com/fased-ai/fased-app/releases/latest/download/install.ps1 | iex`
   - Runs zero-prompt, installs Fased with automatic signed updates enabled, starts the background service on `127.0.0.1:7331`, and automatically opens your browser directly to **Create owner password / Passkey**. Pass `--no-open` / `-NoOpen` to skip opening the browser.

3. **Remote Linux VPS (Recommended for 24/7 Automated Mining & Tasks):**
   - Log in over SSH (`ssh root@<VPS_IP>`) and run one command:
     ```bash
     curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash -s -- --server
     ```
   - Automatically runs the complete hardened setup with zero follow-up commands:
     1. Installs isolated separate-UID `fased-signer` + `fased-app` (`SO_PEERCRED`, `systemd-creds`, `1 GiB` auto-swap on `< 1.5 GiB` RAM hosts) and `fased-updater.{service,path,timer}` with **Automatic signed updates ON**.
     2. Installs Tailscale automatically and prints a single browser login link (`https://login.tailscale.com/...`) to attach the VPS to your Tailscale account.
     3. Reconfigures Fased for private HTTPS (`https://<host>.<tailnet>.ts.net`) over `tailscale serve --https=443`.
     4. Enables automatic OS security patches (`unattended-upgrades` / `dnf-automatic`), disables public SSH password login, and locks `nftables` to drop all unsolicited public inbound traffic (including port `22`, leaving `tailscale0` + `lo` + WireGuard `41641/udp`). Use `--keep-public-ssh` only if you want public SSH left open.

## Security: Local vs Remote VPS

- **Built-in Fased security (automatic on Local & VPS):**
  - Separate `fased-signer` process owns all private keys (`fased-app` never touches raw key material).
  - Keys are sealed by your OS keychain (macOS Keychain / Windows DPAPI / Linux Secret Service) or `systemd-creds` + your **Owner Password** and **Passkey**.
  - Signed Ed25519 updates verify SHA-256 + signatures and roll back automatically on post-update failure, backed by idle session auto-lock.
- **Complete Local security (your checklist):**
  - Enable full-disk encryption on your laptop/PC (`FileVault` on macOS, `BitLocker` on Windows, `LUKS` on Linux) + OS screen lock.
  - Choose a strong **Owner Password**, add a 1-tap **Passkey** (`Touch ID` / `Windows Hello` / security key), and back up your wallet recovery phrase offline.
- **Remote VPS automatic protections:** Fased is reachable only over private Tailscale HTTPS (`:443`) from devices signed into your Tailscale account, all unsolicited public inbound traffic (including port `22`) is dropped by a scoped `nftables` table (`tailscale0`, `lo`, WireGuard `41641/udp`, DHCP, and ICMPv6 PMTUD only — without flushing existing firewall tables; reset cleanly via `sudo fased server firewall --reset`), public SSH password login is disabled on `00-fased-hardening.conf`, and both OS security patches and signed Fased updates stay automatic by default (`--keep-public-ssh` opts out of closing public SSH).

## First-run access & pairing

- **Local (`127.0.0.1:7331`):** Create your **Owner Password** (`>= 6` chars) and add a **Passkey**. Configure UI lock timeout (`15m`–`24h` or `Never`) in **Settings → General**.
- **Remote VPS (`https://<host>.<tailnet>.ts.net`):** Open the printed private Tailscale URL on any device signed into your Tailscale account, create your strong **Owner Password** (`>= 12` chars), enroll a **Passkey**, and pair extra devices or the Desktop app anytime via **Settings → Connection** (`sudo fased pair`).

## Updates & execution safety defaults

- **Automatic signed updates (`Mode: Automatic` ON by default):** Check and apply signed Ed25519 releases automatically (local service restart or root-isolated `fased-updater.{service,path,timer}` on VPS) with SHA-256 + SLSA provenance + auto-rollback, zero telemetry. Configure an optional **Maintenance window** or switch to **Manual** anytime in **Settings → Updates**.
- **Financial safety defaults:** Live non-WEN Mainnet execution and Mainnet custody remain disabled by default (`--allow-mainnet-custody=false`).

See [Updates](updates.md) for local, remote hardened VPS, and CLI update details.
