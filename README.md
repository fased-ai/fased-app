<p align="center">
  <img src="https://docs.fased.ai/assets/fased-mark-color.svg" alt="Fased" width="96">
</p>

# Fased

Self-hosted, source-available trading, mining, and AI agent terminal built by **Fcode AI**. Run Fased on your own computer or private Linux server with one consolidated workspace for **Mine**, **Trade**, **Tasks**, **News**, **Chat**, and self-custodial **Wallets**.

**[Install](#install) · [User guide](https://docs.fased.ai) · [Wallets](https://docs.fased.ai/guide/wallets) · [Mining](https://docs.fased.ai/wen/mining) · [Commercial & Tiers](COMMERCIAL.md)**

> **Architecture & Safety:** Keys, API secrets, and SQLite databases stay strictly on your own machine inside a two-process isolated signer (`fased-signer`) with OS Keychain / `systemd-creds` sealing, FIDO2/WebAuthn Passkeys, and cryptographic audit chains. Live non-WEN Mainnet execution and WEN Mainnet mining remain gated by explicit owner activation and safety caps; paper trading, charting, News, and deterministic Tasks run immediately out of the box.

## What’s inside

| Workspace      | Capabilities                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| :------------- | :---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Mine**       | Native WEN Mining terminal with live 10-minute BTC/USD candles, Technicals & Pulse overlays, 5-range allocation curves (`A–E`), atomic single-transaction multi-range commits, multi-wallet support, autonomous Self-Keeper reveal/claim/close-nonce lifecycle, Staking, and optional Vault auto-sweep.                                                                                                                                                                                                                       |
| **Trade**      | Multi-chart `1×1`–`2×2` Lightweight Charts v5 terminal across 15 venues, 9 candle styles, Orderflow (`Footprint`, `DOM`, `Tape`, `VP`, `CVD`), **11 Sovereign Solana Order Modes** (`Swap`, `Limit`, `Ladder`, `Trailing`, `OCO`, `DCA`, `TWAP`, `Grid`, `BTC-Gate`, `Ejector`, `Whale Copy`), `xStocks` RWAs, **Solana DeFi Pools** (`#trade/pools`), sandboxed Strategy IDE with 4-Gate validation, and Paper Desk.                                                                                                         |
| **Wallets**    | Isolated two-process Solana custody (`Mining`, `Trading`, `AI & Bots`, `Vault`, `Watch`, Hardware), instant empty wallet creation, zero-popup bounded-auto hot wallets within signer-enforced caps, 1-tap Passkey onboarding (`Touch ID` / `YubiKey` / `Windows Hello`), Helius DAS + dual SPL/Token-2022 balances, Unified Send & Simulation Preview, Multi-Venue Hyperliquid & CEX API vault, Relay Bridge, HD Wallet Clusters, Rent Reclaim, Privacy Rings (ZK), Tax CSV, Address Book anti-poisoning, and Panic Evacuate. |
| **Tasks**      | Universal Task Engine (`standalone`, `ai`, `hybrid`) with cron, interval, continuous, and sub-second event triggers (`price`, `indicator`, `news`, `prediction`, `mining`, `trade.fill`), parent-child DAG workflows, built-in templates, webhooks, and Telegram alerts/approvals with `/kill`.                                                                                                                                                                                                                               |
| **News**       | Three-column live terminal combining global macro releases (`FRED`, `SEC`, `GDELT`, `USGS`, RSS), Polymarket & Kalshi prediction odds/spreads, clickable chart event pins, and one-click trigger handoff into **Tasks**.                                                                                                                                                                                                                                                                                                      |
| **Chat & MCP** | Multi-provider AI workspace (OAuth, API keys, local servers, Host CLI/ACP for Codex, Claude, Antigravity, Gemini, Grok) with persistent FTS5 memory, `/compact`, `/side`, voice input, `58` Agent V2 tools, `55` MCP tools (`/api/v1/mcp`), and external SSRF-guarded MCP clients.                                                                                                                                                                                                                                            |
| **Settings**   | Unified `SettingsModal` (`General` + Passkeys, `AI Providers` + API Quotas, `Agents`, `Data & Feeds`, `Notifications`, `Connection`, `Updates`, `System`) plus `fased-app doctor` and hot SQLite `backup` / `restore`.                                                                                                                                                                                                                                                                                                        |

## Install

Fased distributes signed/attested Linux installers (`Ubuntu 24.04`, `Debian 12–13`, `Fedora 41–45` on `amd64` and `arm64`), cross-platform CLI installers (`install-cli.sh` for macOS/Linux, `install.ps1` for Windows), and native Desktop packages (`.dmg`, `.exe`, `.deb`, `.AppImage`) via [GitHub Releases](https://github.com/fased-ai/fased-app/releases). No Go, Node, npm, or Git is required.

| Mode                 | Setup and access                                                                                                                                                                                   |
| :------------------- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Desktop / Local**  | Automatic setup for your OS user with isolated `fased-signer` + OS Keychain sealing; set a recovery owner password and optionally enroll a 1-tap Passkey (`localhost`).                            |
| **Remote Linux VPS** | Hardened 3-UID `systemd` deployment (`fased-signer` / `fased-app` / `fased-admin`) with `systemd-creds`, private HTTPS access, dual-stack firewall lockdown, and one-time browser/desktop pairing. |
| **Updates**          | Shared **Settings → Updates** and `fased update` flow (Manual default; opt-in Automatic available) preserving all wallet keys, limits, and databases.                                              |

## Get started

1. Install Fased from [GitHub Releases](https://github.com/fased-ai/fased-app/releases) and open the printed address (or launch the Desktop app).
2. Set your recovery owner password and optionally add a 1-tap **Passkey** (or manage Passkeys anytime in **Settings → General**).
3. Open **Settings → Data & Feeds** and **Settings → AI Providers** to enable the feeds and models you want.
4. Open **Wallets** to configure your Solana RPC (Helius recommended) and create dedicated `Mining`, `Trading`, or `Vault` wallets.
5. Open **Mine**, **Trade**, **Tasks**, **News**, or **Chat** from the consolidated top bar.

## Guides

[Install](https://docs.fased.ai/guide/install) · [Quickstart](https://docs.fased.ai/guide/quickstart) · [Wallets](https://docs.fased.ai/guide/wallets) · [Trade](https://docs.fased.ai/guide/trading) · [Tasks](https://docs.fased.ai/guide/tasks) · [News](https://docs.fased.ai/guide/news) · [Mining](https://docs.fased.ai/wen/mining)

## License & Commercial Terms

Original Fased App code is **Source-Available and Auditable** under the [Fased Source-Available License 1.0](LICENSE) (`Copyright (c) 2026 Fased AI / Fcode AI`). Personal and internal self-hosted use is free; hosted/competing services, fee or tier circumvention, and third-party redistribution of modified builds require a [Commercial License](COMMERCIAL.md). Brand usage is governed by the [Trademark Policy](TRADEMARK.md). Third-party notices remain in [NOTICE](NOTICE).
