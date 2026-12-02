# Installation and update contract

The [user guide](https://docs.fased.ai/guide/install) describes the end-user flow. The living [Architecture Spec](https://github.com/fased-ai/fased-app) and Milestone Roadmap (`M0 → M5`) govern the Core-First delivery contract.

- **Local setup (Linux, macOS, Windows `amd64` + `arm64`, zero `sudo`):** One-line CLI installers (`install-cli.sh` on Linux/macOS, `install.ps1` on Windows) and thin native desktop packages (`.dmg` `arm64`, Windows `-setup.exe`, Linux `.deb`/`.AppImage`) share the exact same Go core, isolated `signer-daemon`, and embedded web assets.
- **Remote VPS setup (Linux):** Target single canonical hardened Custody V2 topology (`fased-app` + `fased-signer` separate UIDs, `SO_PEERCRED`, `systemd-creds` OS KEK, `--require-os-kek --require-owner-auth`, private Tailscale/SSH/Cloudflare/Caddy ingress, and optional rollback-capable `vpsnetwork` nftables/SSH lockdown).
- **Routine updates (`fased update` / `fased update self`):** Verify downloaded releases cryptographically (SHA-256 + Ed25519 manifest signature / SLSA provenance), preserve workspace data, keys, authentication, and financial holds, and roll back cleanly if post-update health verification fails.
- **Safety defaults:** Non-Devnet live financial execution, Mainnet custody, and customer automatic updates remain strictly `false` by default (`--execution-profile=off`, `--allow-mainnet-custody=false`, `updater: false`, total `0` telemetry).

See [Updates](updates.md) and the [maintainer release guide](maintainers/ubuntu-release.md) for verification and publication procedures.
