# Fased App guide

Fased is a self-hosted desktop and Linux server app built by **Fcode AI** with **zero telemetry** ([PRIVACY.md](../PRIVACY.md)). Live financial execution on Mainnet stays gated behind explicit owner activation.

See the public user guide at [docs.fased.ai](https://docs.fased.ai).

## Workspaces

| Workspace                | Status          | Overview                                                                                                               |
| :----------------------- | :-------------- | :--------------------------------------------------------------------------------------------------------------------- |
| **Mine** (`#mine`)       | **Live**        | WEN mining terminal with 10-minute BTC/USD rounds, multi-wallet support, automated 24/7 rounds, claiming, and staking. |
| **Wallets** (`#wallets`) | **Live**        | Self-custodial Solana wallets with isolated key signing, spending limits, Helius/custom RPC, and Passkey unlock.       |
| **Tasks** (`#tasks`)     | **Live**        | Scheduled and event-driven automation workflows with approval policies and Telegram alerts.                            |
| **Chat** (`#chat`)       | **Live**        | Multi-provider AI workspace (API keys, OAuth, local models, host CLIs, and local MCP access).                          |
| **Trade** (`#trade`)     | **Coming next** | Multi-venue charting and live Solana & Hyperliquid execution.                                                          |
| **News** (`#news`)       | **Coming next** | Live headlines, macro events, prediction markets, and chart alerts.                                                    |

## Repository docs

- [Installation & Tailscale VPS setup](install.md)
- [Automatic & manual updates](updates.md)
- [Satcoin / WEN mining notes](satcoin-mining.md)
- [Shared design language](design-language.md)
