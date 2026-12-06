# Privacy & Data Architecture

Fased App is **self-hosted first** and collects **zero background telemetry**.

## 1. Zero Default Telemetry

- **No analytics, tracking pixels, session replay, or crash beacons** run in the desktop app, web UI, or Go core.
- **No usage counts, wallet addresses, balances, trades, prompts, or strategies** are ever reported to Fcode AI or third parties.
- On first launch, all optional cloud features (`Cloud Runner`, `Managed Fast-Lane RPC`, `Fased Curated News`, and `Hosted MCP API`) start **disabled (`false`)**.
- **Automatic signed updates** are enabled by default (`Mode: Automatic`), querying signed GitHub Releases metadata once every `6` hours with **zero telemetry and zero user, wallet, or machine identifiers** (you can switch to **Manual** or set a **Maintenance window** anytime in **Settings → Updates**).

## 2. Local-Only Storage

All operational state lives strictly on your own machine or private server under your Fased data directory:

- **Wallet keys & API credentials:** Sealed inside the isolated `fased-signer` process using OS Keychain (`Keychain` / `Secret Service` / `DPAPI`) or Linux `systemd-creds`, never stored in browser `localStorage` and never exported to cloud relays.
- **Market Data Recorder (`marketdata.sqlite`):** Opt-in local 24/7 recorder storing trades, L2 orderbook snapshots, funding rates, open interest, and liquidations strictly on your local disk.
- **Tasks, Chat & News (`core.sqlite`, `agents.sqlite`, `tasks.sqlite`, `intel.sqlite`, `hub.sqlite`):** Stored locally in SQLite WAL mode with strict owner-only file permissions (`0o600` / `0o700`).

## 3. Explicit Opt-In Network Connections

Fased only makes outbound connections to services you explicitly enable or configure:

- **Personal API keys & exchanges:** Direct connections from your machine to exchanges/brokers you configure (Hyperliquid, Binance, OKX, Bybit, Kraken, Coinbase, Lighter, Alpaca, IBKR, Polygon, Databento, Helius, or custom RPCs).
- **Optional Fased Cloud (`api.fased.ai` / `rpc.fased.ai`):** Only contacted when you explicitly enable Cloud Runner, Fast-Lane RPC, Curated News, Hub Sync, or submit a wallet/payment tier claim. Cloud Runner task sync strips all private keys, wallet handles, and API secrets (`zeroSecretsOnly: true`).
- **Automatic signed updates:** Queries official GitHub Releases metadata every `6` hours to verify Ed25519 signatures and SHA-256 checksums without sending any telemetry, wallet addresses, or identifiers. Toggle between **Automatic** and **Manual** anytime in **Settings → Updates**.

## 4. Verification

Every claim above is auditable directly in the source-available codebase (`internal/cloud/`, `internal/custody/`, `internal/marketdata/`, `internal/worldintel/`, and `web/src/components/SettingsModal.tsx`).
