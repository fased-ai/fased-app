# Fased App product guide

Fased is the self-hosted agent, research, charting, intelligence, mining, and trading operating system in the **Fcode AI** ecosystem (`v0.6.x`). A shared design language never pools keys or grants spending authority, and Fased enforces strict total **`0` telemetry** (`PRIVACY.md`).

**Availability:** Attested dual-arch Linux (`amd64` + `arm64`) bundles, cross-platform CLI (`install-cli.sh`, `install.ps1`, `fased update self`), unsigned desktop packages, live AI providers (OAuth, API key, local server, Host CLI/ACP), zero-by-default pluggable `Data & Feeds`, native Go Custody V2 (`fased-app signer-daemon`), and Stages 1–6 engines are shipped. Default non-Devnet live financial execution, Mainnet custody, and auto-updates remain strictly disabled (`--execution-profile=off`, `--allow-mainnet-custody=false`, `updater: false`). See the [User guide](https://docs.fased.ai) and [Availability](https://docs.fased.ai/reference/status).

The single `56px` borderless top bar covers **Mine, Trade, Tasks, News, Chat** (plus brand logo → **Dashboard** `#overview`, mobile menu `<= 768px`, and icon-only right tools: **Wallets**, notifications, theme toggle, **Settings** gear opening `<SettingsModal>`, connection status icon, and sign out).

- **Mine (`#mine`):** WEN-aligned 3-pane mining terminal with 5-range allocation curve, `RoleMining` wallet binding, `Manual`/`Semi-Auto`/`Auto` task templates, and Claim/Stake panels (Devnet active; Mainnet strictly gated).
- **Trade (`#trade`):** Borderless 3-pane terminal with synchronized `1×1`–`2×2` multi-asset charts, 9 candle styles + Orderflow/Heatmap/TPO/Options GEX, execution ticket, DOM/Tape, Positions/Orders, and Bots routing.
- **Tasks (`#tasks`):** Universal Task Engine Command Center with Visual Flow Canvas, `continuous`/`interval`/`cron`/`once`/`event` cadences, Task Chain DAGs, Persona/Skill/Strategy/Template libraries, and live log streaming.
- **News (`#news`):** Clean 3-pane global News wire, Macro & SEC Form 4 filings, Polymarket↔Kalshi prediction odds, and chart event pins (all sources opt-in from `Settings → Data & Feeds`).
- **Chat (`#chat`):** Conversational Agent V2 with `/api/v1/mcp` (`/mcp` alias), External MCP Client, Rules/Memory, and fail-closed Telegram controls.
- **Wallets (`#wallets`):** Native Go Custody V2 (`fased-app signer-daemon` over Unix sockets with `SO_PEERCRED`/`LOCAL_PEERCRED`, OS KEK sealing, Helius-preferred Solana RPC + witness cross-check, fail-closed policy/caps, pre-sign simulation gate, hash-chained audit log, owner step-up confirmation, and Argon2id encrypted recovery backups).

Read [Satcoin Mining](satcoin-mining.md) for WEN boundaries, [Installation](install.md) and [Updates](updates.md) for deployment, and [Shared design language](design-language.md) for Fased's WEN Muted Pro Dark/Light tokens.
