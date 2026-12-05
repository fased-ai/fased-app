# Updates

Fased uses the official [GitHub releases](https://github.com/fased-ai/fased-app/releases). Installation and updates verify downloaded binaries automatically and preserve the same workspace, owner account, keys, and recovery records.

## CLI & UI Updates

On official signed installations, open **Settings → Updates → Check desktop release** and click **Update now** to verify the signed release manifest, swap the binary with rollback protection, and restart Fased automatically. You can also check or apply updates from the command line:

```sh
fased update
```

On cross-platform CLI and standalone installations (`Linux`, `macOS`, `Windows`), check or apply the latest verified release with:

```sh
fased-app update self --check
fased-app update self
```

Re-running an already-current installation reports **Already current**. `install.sh --upgrade` (Linux/macOS) and `install.ps1 -Upgrade` (Windows) also upgrade binaries in place while preserving state.

## Automatic updates

Automatic updates remain **OFF by default** (`Mode: Manual`). When set to **Automatic** in **Settings → Updates** on an official signed writable installation, Fased checks GitHub Releases periodically and applies verified updates inside your configured **Maintenance window** without interrupting active transactions or signing.

## Earlier installations

If a managed Linux installation needs an interactive reinstall/upgrade via the official cross-platform CLI installer, run:

```sh
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | sh
fased update self
```

## Recovery

Inspect or recover an interrupted update in **Settings → Updates** or via:

```sh
fased update recover
```

Keep the installation and recovery records intact; an uncertain transaction must be resolved before starting another update.

## Verification

Official releases verify repository origin, `SHA256SUMS.txt`, SLSA Build L3 provenance, and manifest signatures before installation.
