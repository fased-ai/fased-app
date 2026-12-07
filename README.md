<p align="center">
  <img src="https://docs.fased.ai/assets/fased-mark-color.svg" alt="Fased" width="84" />
</p>

# Fased

Self-hosted desktop and Linux server app for **WEN mining**, **AI chat**, **automated tasks**, **wallets**, and upcoming **trading** & **news**.

[Install](#install) · [Docs](https://docs.fased.ai) · [Releases](https://github.com/fased-ai/fased-app/releases/latest) · [Pricing & Commercial](COMMERCIAL.md) · [License](LICENSE)

<img src="https://fased.ai/art/hero-dark.webp" alt="Fased workspace" width="100%" />

---

## Features

- **Mine** _(Live)_: WEN mining terminal with live 10-minute BTC/USD rounds, multi-wallet support, automated 24/7 rounds, claiming, and staking.
- **Chat & AI Providers** _(Live)_: Connect OpenAI, Anthropic, Google, xAI, local models, or host CLIs in one workspace with local memory and MCP support.
- **Tasks** _(Live)_: Run scheduled or event-driven automation workflows with approval cards and Telegram alerts.
- **Wallets** _(Live)_: Self-custodial Solana wallets with Passkey unlock, spending caps, Helius/custom RPC, and encrypted backups.
- **Trade** _(Coming next)_: Multi-venue charting with Solana and Hyperliquid execution.
- **News** _(Coming next)_: Live macro headlines, prediction markets, and chart alerts.

---

## Install

Download verified binaries from [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest) (no Go, Node, or Git required):

### 1. Desktop App

Download the native installer for your OS from [Latest Release](https://github.com/fased-ai/fased-app/releases/latest):

- **macOS:** `.dmg` (`arm64`)
- **Windows:** `-setup.exe` (`amd64`)
- **Linux:** `.deb`, `.rpm`, or `.AppImage` (`amd64`, `arm64`)

### 2. Local Terminal / CLI

**macOS / Linux:**

```bash
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash
```

**Windows (PowerShell):**

```powershell
irm https://github.com/fased-ai/fased-app/releases/latest/download/install.ps1 | iex
```

Installs for your user, turns on automatic signed updates, starts the local service, and opens your browser directly to set an optional **Owner Password** and **Passkey**.

### 3. 24/7 Linux VPS

SSH into your server (`Ubuntu`, `Debian`, `Fedora`, `Rocky`, or `AlmaLinux`) and run:

```bash
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | sudo bash -s -- --server
```

What the VPS wizard does automatically:

- Installs isolated server services and turns on automatic signed updates and OS security patches.
- Installs Tailscale and prints one sign-in link to connect the server to your private Tailscale account.
- Prints and saves your **Tailscale domain** (`https://<host>.<tailnet>.ts.net`), **SSH over Tailscale** command (`ssh <user>@<host>.<tailnet>.ts.net`), and 1-click `#pair=` setup link, then locks down public inbound ports (`--keep-public-ssh` keeps public port `22` open).

> New to Tailscale? Create a free account at [tailscale.com](https://tailscale.com), install it on your laptop or phone, enable **MagicDNS** + **HTTPS Certificates** in DNS settings, then authorize the server using the same account.

---

## Updates & Privacy

- **Zero background telemetry:** Private keys, chats, and workspace records stay on your computer or VPS.
- **Automatic signed updates:** Enabled by default (`Settings → Updates`) with automatic health checks and rollback.
- **Troubleshooting & CLI:** See [docs/install.md](docs/install.md), [docs/updates.md](docs/updates.md), or the full [User Guide](https://docs.fased.ai).

---

## Pricing & License

- **Self-hosted app (`$0`):** Free to run personally or internally across **Mine**, **Chat & AI**, **Tasks**, **Wallets**, and upcoming **Trade** & **News**.
- **WEN Mining:** Follows separate on-chain protocol economics (`0%` extra Fased app fee).
- **Live Trading (`Coming next`):** Transparent execution fees will apply when live **Solana** and **Hyperliquid** trading launches. Optional future tiers will only be listed once available.

Source-available under [FSAL-1.0](LICENSE) by **Fased AI / Fcode AI**. See [COMMERCIAL.md](COMMERCIAL.md), [PRIVACY.md](PRIVACY.md), and [TRADEMARK.md](TRADEMARK.md).
