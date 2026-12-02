# Updates

Fased uses the official [GitHub releases](https://github.com/fased-ai/fased-app/releases). Installation and updates verify downloaded binaries automatically and preserve the same workspace, owner account, keys, and recovery records.

## CLI & UI Updates

On managed Linux installations, open **Settings → Updates → Check** or run:

```sh
fased update
```

On cross-platform CLI and standalone installations (`Linux`, `macOS`, `Windows`), check or apply the latest verified release with:

```sh
fased-app update self --check
fased-app update self
```

Re-running an already-current installation reports **Already current**. `install-cli.sh --upgrade` (Linux/macOS) and `install.ps1 -Upgrade` (Windows) also upgrade binaries in place while preserving state.

## Automatic updates

Automatic updates remain **OFF by default** (`updater: false`). On managed installations where the owner opts in and configures a maintenance window, Fased checks for eligible releases and applies them while preserving credential locks, approvals, and unresolved recovery holds.

## Earlier installations

If a managed Linux installation needs a compatibility upgrade, run the official installer:

```sh
bash <(curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh) --update
```

## Recovery

Inspect or recover an interrupted update in **Settings → Updates** or via:

```sh
fased update recover
```

Keep the installation and recovery records intact; an uncertain transaction must be resolved before starting another update.

## Verification

Official releases verify repository origin, `SHA256SUMS.txt`, SLSA Build L3 provenance, and manifest signatures before installation. See the [maintainer release guide](maintainers/ubuntu-release.md#one-candidate-one-acceptance-flow) and [recovery details](maintainers/ubuntu-release.md#recovery-and-tag-discipline).
