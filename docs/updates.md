# Updates

Fased uses official [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest). Every update verifies SHA-256 checksums and the Ed25519 manifest signature before swapping binaries, preserves all wallet keys, limits, and SQLite databases, and rolls back automatically if health verification fails.

## UI & CLI updates (Local & Remote VPS)

On official signed releases, open **Settings → Updates → Check desktop release** and click **Update now**:

- **Local installs (`--local`):** Swaps the binary in place cleanly across macOS (`launchd`), Windows (Task Scheduler `<RestartOnFailure>` auto-recovery), and Linux (user `systemd` `fased-app-updater.{service,path,timer}` outside read-only sandboxing), restarting `fased-app` and `fased-signer.service` automatically.
- **Hardened Remote VPS (`--server --hardened`):** Signals the root-isolated `fased-updater.path` → `fased-updater.service` unit (giving zero root access to `fased-app`), verifies signatures, swaps `/usr/local/bin/fased-app`, restarts both `fased-signer` and `fased-app`, and reports progress back in the UI.

You can also check or apply updates directly from the command line:

```sh
# Local install
fased update self --check
fased update self

# Hardened Linux VPS (via sandboxed updater or CLI)
sudo systemctl start fased-updater.service
sudo fased update self --check
sudo fased update self --data-dir /var/lib/fased-app
```

Re-running an already-current installation reports **Already current**. `install.sh --upgrade` (macOS/Linux) and `install.ps1 -Upgrade` (Windows) also upgrade in place while preserving state.

## Automatic updates

Automatic signed updates are **ON by default** (`Mode: Automatic`). Every check fetches only public GitHub Release metadata with **zero telemetry** and zero device/wallet identifiers. Switch to **Manual** or configure a **Maintenance window** anytime in **Settings → Updates**:

- **Local installs** check every `6h` and apply verified unpinned updates inside your configured **Maintenance window** (or immediately when unrestricted) once no mining transaction (manual or autonomous Self-Keeper) is in flight.
- **Hardened Remote VPS installs** check every `6h` via `fased-updater.timer` and honor your synced `Mode`, **Maintenance window**, version pin, and in-flight mining execution guard. OS security packages also auto-update via `unattended-upgrades` / `dnf-automatic`.

## Diagnostics & earlier installations

Check service, update status, and database integrity anytime with:

```sh
fased update self --check --json
fased update status
fased doctor
```

If an update fails to apply or stays pending:

- **Hardened VPS:** Inspect `journalctl -u fased-updater.service -n 30` and `/var/lib/fased-app/update-status.json`.
- **Local Linux (`systemd --user`):** Inspect `journalctl --user -u fased-app-updater.service -n 30`.
- **Interrupted local install:** If an older Linux installation needs a clean upgrade to the latest entrypoints, run:

```sh
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash
```

## Verification

Official releases verify repository origin, `SHA256SUMS.txt`, SLSA Build L3 provenance, and detached Ed25519 manifest signatures before installation.
