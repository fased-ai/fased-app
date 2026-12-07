# Updates

Fased checks [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest) every `6h` with **zero telemetry** and zero user identifiers. Every release is cryptographically verified before installing, preserves all wallets and workspace history, and rolls back automatically if health checks fail.

## Automatic & UI updates

Automatic signed updates are **ON by default** on both Local and VPS installs:

- **Configure:** Open **Settings → Updates** to switch between **Automatic** and **Manual**, set a **Maintenance window**, or click **Update now**.
- **Mining safety:** Background restarts wait automatically whenever a mining transaction is in progress.

## CLI updates

```bash
# Local install
fased update self --check
fased update self

# Hardened Linux VPS
sudo systemctl start fased-updater.service
sudo fased update self --check
sudo fased update self --data-dir /var/lib/fased-app
```

Re-running on the latest release reports **Already current**. You can also re-run `install.sh --upgrade` (macOS/Linux) or `install.ps1 -Upgrade` (Windows) to upgrade in place.

## Diagnostics

```bash
fased update self --check --json
fased update status
fased doctor
```

On Linux, check updater logs with:

```bash
# Hardened VPS
journalctl -u fased-updater.service -n 30

# Local user service
journalctl --user -u fased-app-updater.service -n 30
```
