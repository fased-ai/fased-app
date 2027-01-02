# Updates

Check the installed version, platform and available [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest). The self-updater verifies the signed manifest with its configured public key and checks the selected artifact. If verification, compatibility or recovery checks fail, stop and inspect the reported reason. Keep the current installation and its protected state until the replacement passes its startup checks.

## Verify a signed Linux x64 download before running it

Use a current independently trusted Fased checkout, Node 24 and GitHub CLI with attestation verification. Keep downloaded files in a separate private directory. Obtain the approved 40-character source revision, version and packaging run with its attempt from the publisher through a trusted channel. Never take the verifier, pins or expected values from that download.

Download `desktop-release-manifest.json`, its `.sig`, `SHA256SUMS.txt` and the selected files below.

| Target     | Files                                                       |
| ---------- | ----------------------------------------------------------- |
| `cli`      | `install.sh` and `fased-app-linux-amd64.tar.gz`             |
| `portable` | `fased-desktop-linux-amd64.tar.gz`                          |
| `deb`      | `fased-app-linux-amd64.deb`                                 |
| `rpm`      | `fased-app-linux-amd64.rpm` and `fased-rpm-signing-key.asc` |
| `AppImage` | `fased-app-linux-amd64.AppImage`                            |

From the trusted checkout, set `RUN` to the approved value in the form `12345/attempts/1`. For the terminal installer run

```sh
node scripts/linux-trust.mjs bootstrap "$DOWNLOADS" "$SOURCE" "$VERSION" "$RUN" cli
```

Replace `cli` with the selected target. The command verifies provenance and inventory without launching downloaded files. Stop on any failure or missing identity. Preserve the verified files unchanged. For RPM, also check the certificate fingerprint against the approved policy and require the package manager to verify the package signature. Individual download checks leave the system trust store unchanged.

For a complete Linux x64 candidate, use `linux-x64` instead of `cli` with all seven assets and the three verification files in one directory. Run this check on Linux with GitHub CLI, GnuPG, RPM and rpmkeys available. It requires the exact file list, signed inventory, checksums and attestations from one approved run attempt. It also verifies the downloaded RPM against the pinned public certificate in a temporary RPM database and checks the package name, version and x86_64 architecture. It installs nothing and removes the temporary database. Stop if any check fails.

## Update safeguards

**Identify the installation.** Run `"/path/to/fased-app" doctor --data-dir "/path/to/profile"` using the intended executable and profile. Compare the invoked file, running version, update owner and signer. A different command on PATH or multiple desktop launchers require a check of their targets. Preserve other profiles and launchers. An unknown update owner or an unverified recovery path needs separate investigation.

**Before restarting.** Finish or reconcile pending signer operations, active orders and reservations, uncertain Task runs and restores. Keep new jobs paused until the same instance, intended version and protected signer are healthy. A failed readiness check defers a managed update. Do not force a server update with `--no-restart`. Earlier releases can lack readiness evidence. Use the version-specific verified recovery procedure, keeping the previous executable and recovery records until validation succeeds. For an offline archive compare the running binary with the independently verified file.

**Installer validity.** Signed release assembly gives the shell and PowerShell installers the same start and expiry times as the signed manifest. Installation and upgrade check the clock before setup and again before unpacking. If the installer has expired, check the clock and obtain a current installer from a trusted source. Existing service controls remain available. These time checks do not authenticate the script itself. Verify its provenance independently before running it.

**Signed update history.** The CLI and in-app updater remember the highest signed version admitted for replacement and its exact manifest digest in `.fased-release/stable.json` beside the executable. A failed activation may restore the previous binaries. Retry the same signed manifest or use a newer signed release. If Fased reports a history conflict, stop and check the publisher's release inventory. Preserve the history during recovery. A check alone never advances it. A manually pinned offline archive is a separate recovery path and its checksum must come from an independently trusted source.

**Hardened Linux servers running 0.7.6** must [stage the corrected updater first](#hardened-linux-upgrade-from-076). The installed updater can leave the rejected signer running even when it reports a rollback. Avoid the ordinary automatic, UI and CLI update paths until both services have moved together.

## Independent recovery from 0.7.6

The 0.7.6 reader cannot authenticate the new publisher. There is no signed bridge. Wait for an approved signed Linux x64 0.7.7 recovery set. Do not override the embedded key, accept an unsigned build, delete update history or rely on an automatic retry.

1. Pause automatic updates and execution. Reconcile pending actions, record the instance ID, and verify a protected backup with the separate signer recovery factor. Preserve the profile and login keyring. Stop if any operation is unsettled.
2. Use the [trusted checkout and selected files](#verify-a-signed-linux-x64-download-before-running-it) above. Independently confirm the SHA-256 of the **raw 32-byte successor public key**, the exact source revision and packaging run including attempt. Set `PUBLISHER_SHA256` to that lowercase digest. The publisher must provide these through a channel independent of the download. Choose `cli`, `portable`, `deb`, `rpm` or `AppImage` for the existing installation type.
3. Run the verifier from that checkout. It checks the old key is retired, the new publisher, source, run, expiry, inventory and selected bytes. It prints verified SHA-256 digests and executes nothing from the download.

```sh
node scripts/linux-trust.mjs recover-076 "${PUBLISHER_SHA256:?}" "${DOWNLOADS:?}" "${SOURCE:?}" 0.7.7 "${RUN:?}" "${TARGET:?}"
```

4. Stop on any error. Recheck the printed hashes immediately before use. For a [hardened server](#hardened-linux-upgrade-from-076), use the archive digest below. For a managed Local CLI install, extract the verified archive to a new private staging directory. Run its corrected executable as the installation owner with the existing data and executable directories. Never run the updater from the old installation for this swap.

```sh
"${STAGE:?}/fased-app-linux-amd64/fased-app" update self \
  --data-dir "${DATA_DIR:?}" --target-dir "${BIN_DIR:?}" \
  --from-archive "${DOWNLOADS:?}/fased-app-linux-amd64.tar.gz" --archive-sha256 "${SHA256:?}" --json
```

5. Close Fased before replacing a desktop installation. Preserve the old application and matching state. Confirm the OS can restore them before proceeding. If you have no recovery path, stop.

   **RPM users:** The published 0.7.6 RPM is unsigned. Fedora 45 can reject it even when its checksum matches. Keep a recoverable system snapshot from before the upgrade. Leave signature enforcement enabled and independently verify the new certificate fingerprint and native package signature.

   Use the existing package manager or portable installation method to replace only the verified application. Never manually downgrade a protected Linux Local profile to 0.7.6. See [signer recovery](install.md#linux-local-signer-recovery).

6. Verify the installed bytes, original instance, accounts, Core and signer. Check a subsequent signed update through the new reader before restoring automatic updates. Keep execution paused until reconciliation. If rollback restores 0.7.6, keep its updater disabled and repeat independent verification before retrying. Never import a retired pin into the new version.

## Automatic & UI updates

The default preference is **Automatic**. Check **Settings → Updates** for **Automatic updates active**. Saving a preference alone cannot install a service or authorize a restart. Use the owning package manager for managed packages.

- **Configure:** Open **Settings → Updates** to switch between **Automatic** and **Manual**, set a **Maintenance window**, or click **Update now**.
- **Mining safety:** Background restarts wait automatically whenever a mining transaction is in progress.

## CLI updates

```bash
# Local install
fased update self --check
fased update self

# Hardened Linux VPS after the 0.7.6 transition
sudo systemctl start fased-updater.service
sudo fased update self --check
sudo fased update self --data-dir /var/lib/fased-app
```

Re-running on the latest release reports **Already current**. You can also re-run `install.sh --upgrade` (macOS/Linux) or `install.ps1 -Upgrade` (Windows) to upgrade in place.

### Managed Linux recovery

Run Local updates as the account that installed Fased. Use the [installed engine on desktop](install.md#linux-local-signer-recovery) if the `fased` command is unavailable. Check `fased service status` and `systemctl --user status fased-app.service` from that account's session. The updater stops before replacing files if it cannot verify the installation or reach the user service manager. Wait for service transitions to finish and resolve failed or stale units before retrying. The `--no-restart` option requires a stopped managed service.

A candidate rejected during compatibility checks leaves the installed program in place. If activation fails after replacement, check the reported rollback result, `fased version`, service health and the original instance identity. Preserve the installation directory and pending record if recovery reports an error. Manual rollback requires a matching pending generation and verified previous executables.

**Automatic recovery after a failed start.** The corrected Local updater stops the rejected service before starting the restored executable. For an existing protected Linux Local signer, it verifies that a separate process from the same executable owns both signer sockets, then checks key protection and the audit anchor. When restoring the published Linux amd64 0.7.6 binary under the direct systemd user service, it starts the signer first inside the same sandbox. The next successful swap to the corrected version removes this startup adjustment. For a protected installation of that build using an unsupported launcher such as bubblewrap, the corrected CLI refuses the swap before stopping the service. Keep the sandbox enabled. If the signer is unreachable, it retries the service restart once. If recovery fails, keep wallet operations paused. Restored files alone do not confirm a working signer.

This recovery applies when the corrected updater controls the swap. The published 0.7.6 updater lacks these checks. Manual rollback to 0.7.6 on a protected Linux Local profile remains unsupported.

**Check the signer separately.** On Linux Local 0.7.6, Core can report healthy after a restart or rollback while the protected signer remains offline. Keep wallet operations paused. Preserve the original installation, profile and login keyring. Follow [Linux Local signer recovery](install.md#linux-local-signer-recovery). If the signer stays offline, keep the sealed file intact and use an authenticated, compatible in-place upgrade once available. Confirm the original instance and signer are available before resuming. Never delete or recreate the keyring to clear this condition.

### Hardened Linux upgrade from 0.7.6

Use this one-time procedure for the default Linux amd64 server layout. It requires an independently authenticated, approved 0.7.7 CLI archive. Stop if only an unsigned engineering build is available. The updater that starts the swap controls recovery. Use the corrected executable from the verified archive for this transition.

1. During an idle maintenance window, record the instance ID and the active state of the updater timer and path. Stop both triggers with `sudo systemctl stop fased-updater.timer fased-updater.path`. Wait for any running updater to finish. Check for pending requests, confirm the original app and signer are healthy and use the comparisons below to verify both processes. Resolve any mismatch before continuing.
2. Stage the archive as `/var/lib/fased-transition/cli.tar.gz` in a new root-owned, mode 0700 directory outside the app and signer data directories. Verify release provenance and obtain the archive digest from the authenticated release manifest. Set `SHA256` to that 64-character digest. Verify the staged bytes **before** extracting or executing anything.

```bash
stage=/var/lib/fased-transition
printf '%s  %s\n' "${SHA256:?trusted archive digest required}" "$stage/cli.tar.gz" |
  sudo sha256sum --check --strict - &&
  sudo tar -xzf "$stage/cli.tar.gz" -C "$stage" fased-app-linux-amd64/fased-app &&
  sudo "$stage/fased-app-linux-amd64/fased-app" update self \
    --data-dir /var/lib/fased-app --target-dir /usr/local/bin \
    --from-archive "$stage/cli.tar.gz" --archive-sha256 "$SHA256" --json
```

3. On an activation failure, expect a nonzero exit, a rollback report and **both** original processes restored automatically. Keep triggers paused. Verify the running files, health, instance ID and signer readiness before retrying with the staged updater. An offline receipt identifies the updater version and can label the target `offline-archive`. Check actual installed and running bytes.
4. After success, compare the installed file with the verified staged executable, repeat both live checks below and confirm health and identity. Restore only previously active triggers. Retire the temporary staging directory after verification.

For a scheduled transition, use the same verified files and a temporary, root-owned `/run/systemd/system/fased-updater.service.d/transition.conf` instead of the direct command. Verify and extract as in step 2. Replace `TRUSTED_DIGEST` with the authenticated digest. Keep the existing unit protections and policy.

```ini
[Service]
ExecStart=
ExecStart=/var/lib/fased-transition/fased-app-linux-amd64/fased-app update self --respect-policy --data-dir /var/lib/fased-app --target-dir /usr/local/bin --from-archive /var/lib/fased-transition/cli.tar.gz --archive-sha256 TRUSTED_DIGEST --trigger-file /var/lib/fased-app/update-request.json --status-file /var/lib/fased-app/update-status.json --json
```

Run `sudo systemctl daemon-reload` and inspect `systemctl show -p ExecStart fased-updater.service` before restoring the timer. Check the journal for an actual attempt. Policy can skip the run. Keep the path paused until an intentional retry is safe. The override disappears on reboot, so complete the transition within one boot. After verified success, stop the triggers, remove only this drop-in, reload systemd and confirm the service again invokes `/usr/local/bin/fased-app` before restoring normal scheduling.

### Hardened Linux recovery from 0.7.6

If the 0.7.6 updater reports rollback after the new app failed to start, the signer can still be running the rejected binary. Before resuming operations, check the restored executable against the trusted prior release. For a default installation, compare both running executables with that file.

```bash
(
  for unit in fased-signer.service fased-app.service; do
    pid=$(systemctl show -p MainPID --value "$unit") || exit 1
    test "$pid" -gt 1 || exit 1
    sudo cmp "/proc/$pid/exe" /usr/local/bin/fased-app || exit 1
  done
)
```

A nonzero exit means at least one process could not be verified. After an interrupted update or reboot, pause the updater triggers again and check which version is installed before retrying. Compare the installed file with the corresponding authenticated executable, then check both running processes, the original instance ID and signer readiness. If the previous version is still installed, repeat the staged procedure from the beginning. If the verified new version is already running and healthy, restore the original scheduling. A leftover `.prev` file alone does not authorize a rollback. Keep the files intact if the version or identity is uncertain.

If the restored file is verified and the signer differs, wait for the updater to finish and confirm the server is idle. In a maintenance window, stop the app, restart the signer and start the app in order.

```bash
sudo systemctl stop fased-app.service &&
  sudo systemctl restart fased-signer.service &&
  sudo systemctl start fased-app.service
```

Repeat both comparisons and confirm the original instance ID, version and healthy status before retrying. If any check fails, keep operations paused and retain the logs and recovery files.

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
