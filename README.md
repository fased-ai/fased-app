<p align="center">
  <img src="https://docs.fased.ai/assets/fased-mark-color.svg" alt="Fased" width="84" />
</p>

# Fased

Self-hosted desktop and Linux server app for **WEN mining**, **AI chat**, **automated tasks**, **wallets**, **trading** and **news**.

[Install](#install) · [Docs](https://docs.fased.ai) · [Releases](https://github.com/fased-ai/fased-app/releases/latest) · [Commercial](COMMERCIAL.md) · [License](LICENSE)

<img src="https://fased.ai/art/hero-dark.webp" alt="Fased workspace" width="100%" />

---

## Features

These features describe the source tree. Check the release notes and the installed build for platform support and availability.

- **Mine** includes the WEN terminal for ten-minute BTC/USD rounds, claims and staking. Network availability and access to automation depend on the deployment and your eligibility.
- **Chat & AI Providers** _(Live)_: Connect OpenAI, Anthropic, Google, xAI, local models, or host CLIs in one workspace with local memory and MCP support.
- **Tasks** _(Live)_: Run scheduled or event-driven automation workflows with approval cards and Telegram alerts.
- **Wallets** _(Live)_: Self-custodial Solana wallets with Passkey unlock, spending caps, Helius/custom RPC, and encrypted backups.
- **Trade** supports charting and local Paper simulation. Hyperliquid and Lighter API wallets, Solana and Polymarket require separate setup and authorization. Hyperliquid and Lighter Testnet accounts stay separate from production.
- **News** links headlines, prediction markets and chart events.

---

## Financial risk

Fased provides self-hosted tools for research, simulation, trading and automation. Charts, AI responses, strategies and examples are informational and do not constitute financial, investment, legal or tax advice.

Trading, mining and staking can cause losses. Simulated and historical results do not predict future performance. Review each decision, permission, fee and applicable restriction before authorizing an action.

[Fased risk disclosure](https://fased.ai/risk) · [Website terms](https://fased.ai/terms) · [WEN mining risks](https://wen.network/risk) · [App privacy](PRIVACY.md)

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

The installer sets up the Local service for your account. Open the setup link to configure an optional **Owner Password** and **Passkey**. Check the updater status after installation.

### 3. 24/7 Linux VPS

**Already running hardened Linux 0.7.6?** [Stage the corrected updater first](docs/updates.md#hardened-linux-upgrade-from-076). The old updater can report a rollback while the rejected signer is still running. Pause automatic updates until you verify both services.

SSH into your server (`Ubuntu`, `Debian`, `Fedora`, `Rocky`, or `AlmaLinux`) and run:

```bash
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | sudo bash -s -- --server
```

What the VPS wizard does automatically:

- Installs isolated server services and configures the updater and OS security patches.
- Installs Tailscale and prints one sign-in link to connect the server to your private Tailscale account.
- Prints and saves your **Tailscale domain** (`https://<host>.<tailnet>.ts.net`), **SSH over Tailscale** command (`ssh <user>@<host>.<tailnet>.ts.net`), and 1-click `#pair=` setup link, then locks down public inbound ports (`--keep-public-ssh` keeps public port `22` open).

> New to Tailscale? Create a free account at [tailscale.com](https://tailscale.com), install it on your laptop or phone, enable **MagicDNS** + **HTTPS Certificates** in DNS settings, then authorize the server using the same account.

---

## Updates & Privacy

- **Privacy.** Fased sends no background usage analytics. A remote model receives prompts and selected context. Review [network activity](PRIVACY.md#network-activity) before connecting services.
- **Updates.** Automatic is the default preference. Check **Settings → Updates** for **Automatic updates active**. Use the owning package manager for managed packages.
- **Troubleshooting & CLI:** See [docs/install.md](docs/install.md), [docs/updates.md](docs/updates.md), or the full [User Guide](https://docs.fased.ai).

---

## License

- Free to self-host personally or internally on your own computer or Linux server.
- Source-available under [FSAL-1.0](LICENSE) by **Fased AI / Fcode AI**. See [COMMERCIAL.md](COMMERCIAL.md), [PRIVACY.md](PRIVACY.md), and [TRADEMARK.md](TRADEMARK.md).
