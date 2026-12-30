# Installation & setup

Use [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest) to check which builds are available. The app runs without development tools. Independent Linux verification uses Node and the GitHub CLI on a trusted machine. Use one release for the installer, package, manifest and checksums.

Mainnet custody is off by default for native transfers. The app and signer each require explicit authorization. Check both service configurations after an upgrade. Pairing a signer or selecting a wallet does not grant permission to move funds. Paper works without a signer.

## Linux package notices

Keep the original archive for your version. Its `LICENSE` and `NOTICE` files cover Fased and third-party attribution. The separately bundled AppArmor policy has its own `APPARMOR-COPYING`, `APPARMOR-COPYRIGHT` and `APPARMOR-SOURCE.md` files.

For DEB and RPM packages, look in `/opt/fased-app`. In the AppImage, look under `usr/lib/fased-app` inside the mounted image. The per-user Local installation directory contains runtime files and the installation receipt. It does not retain a copy of these notices.

## Choose your install

| Method               | Best for                               | Platforms                                                                   |
| :------------------- | :------------------------------------- | :-------------------------------------------------------------------------- |
| **Desktop App**      | Daily desktop use & pairing to a VPS   | macOS (`.dmg`), Windows (`-setup.exe`), Linux (`.deb`, `.rpm`, `.AppImage`) |
| **Local Terminal**   | Quick browser UI + CLI on your machine | macOS, Linux, Windows (`PowerShell`)                                        |
| **Remote Linux VPS** | 24/7 mining & background tasks         | Ubuntu (`24.04+`), Debian (`12+`), Fedora (`41+`), Rocky/Alma (`9+`)        |

---

## 1. Desktop App

1. Download your OS package from [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest). On Linux x64, follow the [independent verification steps](updates.md#verify-a-signed-linux-x64-download-before-running-it) for your package before opening it.
2. Match the exact filename, architecture and SHA-256 digest against the trusted release inventory and `SHA256SUMS.txt`. A checksum alone cannot identify the publisher. Check the macOS signature and notarization, Windows publisher signature or Linux build provenance as applicable. Stop if the identity is missing, the package is marked unsigned or the operating system warns that it cannot verify the publisher.
   For RPMs, compare the full fingerprint of `fased-rpm-signing-key.asc` with one obtained from an independent trusted Fased channel before trusting the key. The certificate in the download alone cannot establish publisher identity. With the verified key trusted, run `rpmkeys --checksig --verbose ./PACKAGE.rpm` using your downloaded filename. Require a valid signature from that key and successful digest checks. Stop if the fingerprint is unavailable, the signature is missing or the key is unknown. Keep system verification enabled.
3. Launch Fased to run locally, or click **Connect to Remote** to pair with a Linux VPS.

---

## 2. Local Terminal / CLI

**Linux x64**

Start with the [signed download checklist](updates.md#verify-a-signed-linux-x64-download-before-running-it). Get the source revision, release version and workflow run independently. Keep the installer, CLI archive and verification files together in a private directory. From the trusted checkout, verify them as an ordinary user.

```bash
node scripts/linux-trust.mjs bootstrap "$DOWNLOADS" "$SOURCE" "$VERSION" "$RUN" cli &&
  bash "$DOWNLOADS/install.sh" --local
```

The installer downloads the archive again and requires its pinned digest before extraction. Stop on an error or missing publisher identity. You can verify on another trusted machine and transfer the verified files over an authenticated connection. Keep them unchanged. For an existing installation, [check which engine owns updates](updates.md#update-safeguards) before using `--upgrade`. Add `--no-open` to skip opening a browser.

**Other platforms**

Use a verified native package where available. Wait for a supported signed build if you cannot authenticate its publisher. Never pipe an unverified network response into a shell.

What happens automatically:

- Installs Fased for your user (no `sudo` required) and records an update preference. Check **Settings → Updates** for the active updater and its status.
- Starts the background service on `127.0.0.1:7331`.
- Opens your browser to set an optional **Owner Password** (`6+` chars) and **Passkey**.

### Linux Local signer recovery

Core can remain available while the isolated signer is offline. If the login keyring was locked or unavailable at startup, unlock the original keyring in your desktop session. Confirm the collection is unlocked. If needed, save your work and sign back in to the same account.

Once the keyring is unlocked and the instance is idle, restart Local as the user who installed it. For a default Linux desktop installation, use the installed engine directly.

```bash
"$HOME/.local/share/fased-app/fased-app" service restart
"$HOME/.local/share/fased-app/fased-app" service status
```

Terminal installations with the `fased` command on your path also support `fased service restart` and `fased service status`. If systemd reports too many start attempts, wait for its retry interval before restarting again. Check the original instance and signer status before resuming wallet operations. If the signer remains unavailable, preserve the original keyring and Fased data directory. Do not reset the keyring or replace the sealed key as a recovery step.

---

## 3. Remote Linux VPS (24/7)

**Already running hardened Linux 0.7.6?** [Stage the corrected updater first](updates.md#hardened-linux-upgrade-from-076). The old updater can report a rollback while the rejected signer is still running. Pause automatic updates until you verify both services.

For a fresh Linux x64 server, verify the CLI files as above and transfer them over authenticated SSH to a private directory. Set `DOWNLOADS` to that directory on the server. Run the verified script from an ordinary administrator account. It checks the pinned package before requesting installation privileges.

```bash
bash "$DOWNLOADS/install.sh" --server --hardened --keep-public-ssh
```

This keeps public SSH available. Verify private access and independent console recovery before considering changes to SSH or firewall rules.

### Tailscale & first-run steps

1. **Prepare Tailscale:** Create a free account at [tailscale.com](https://tailscale.com), install Tailscale on your laptop or phone, and turn on **MagicDNS** and **HTTPS Certificates** in Tailscale Admin → **DNS**.
2. **Authorize your server:** Open the `https://login.tailscale.com/...` link printed during setup while signed into that **same** Tailscale account.
3. **Save your server details:** Copy these values from the final wizard summary card before closing your terminal:
   - **Tailscale domain:** `https://<host>.<tailnet>.ts.net`
   - **SSH over Tailscale:** `ssh <user>@<host>.<tailnet>.ts.net`
   - **One-click `#pair=` URL:** starts one-time device enrollment. Keep this link private. Use the plain HTTPS address for return visits.
4. **Claim your server:** Open the `#pair=` link on your Tailscale-connected device, set a mandatory **Owner Password** (`8+` chars), and add an optional **Passkey**.
5. **Pair more devices later:** Approve from **Settings → Connection**, or SSH via Tailscale and run `sudo fased pair`.

---

## Security defaults

- **Key isolation** — The signer runs separately from the web UI. Mainnet signing requires explicit authorization. If protected key storage is unavailable, custody remains unavailable. You can still explore without funding a wallet.
- **Private VPS access** uses Tailscale HTTPS on port 443. Restrict access to intended users and devices in your tailnet. After HTTPS verification, confirm lockdown to apply SSH hardening and inbound firewall rules. With `--keep-public-ssh` or without confirmation, existing firewall and SSH authentication rules remain unchanged. Verify host rules with `sudo fased server firewall --status`, then check the hosting firewall and SSH login policy separately. Keep console access available.
- **Owner access** belongs to one Fased owner per instance. Use Settings → Security → Change password or the login screen’s Recovery instructions if locked out. Offline recovery requires access to the host and the correct profile. Stop Core and signer first. Confirm which services were updated before restarting. Resetting the owner password revokes sessions and does not recover lost wallet keys or provider credentials.
- **Local checklist:** Keep full-disk encryption and an OS lock screen enabled, set an **Owner Password**, enroll a **Passkey**, and save an offline wallet backup.

---

## Backup, restore & uninstall

New wallet backups require an independent signer recovery file in addition to the archive password or 24 words. Create it once as the signer user with OS protection available. Keep it offline outside both data directories, separate from the archive and password. Never upload it through the app. The signer retains a sealed copy for future backups. Import the matching file before verification or recovery on a new machine. Importing allows restore only. Before the next backup on that machine, save its own recovery file using a new filename. Older encrypted wallet archives still use offline `backup verify` and `restore` with their original password alone. App-only backups with `--include-custody=false` omit wallets.

Keep the encrypted archive outside the application directory. Save the passphrase separately. Confirm the archive covers the intended data and signer before relying on it. Market recordings require `--include-marketdata`.

```bash
# Stop Core and signer first. Set both paths from the installed service arguments.
# Linux example with separate Local services. For a shared root use signer="$app".
app="$HOME/.local/share/fased-app-v2"
signer="$HOME/.local/share/fased-signer"
factor=/path/to/private-offline-storage/signer.key
fased backup signer-key --signer-data-dir "$signer" --out "$factor"

# Create an encrypted backup and check both factors
fased backup --full --data-dir "$app" --include-custody --signer-data-dir "$signer" --out "$HOME/fased.fasedbackup"
fased backup verify --signer-data-dir "$signer" --from "$HOME/fased.fasedbackup"

# Restore into an empty, private directory with the writer stopped
target="$HOME/fased-restored"
fased backup signer-key --signer-data-dir "$target" --from "$factor"
fased restore --from "$HOME/fased.fasedbackup" --data-dir "$target" --signer-data-dir "$target"

# Uninstall (keeps wallets & data by default)
fased uninstall
sudo fased uninstall --hardened

# Uninstall and delete all local wallets & data
fased uninstall --purge
```

See [Updates](updates.md) for automatic update windows and CLI upgrades.

---

### Hardened Linux backup and recovery

For the default systemd installation, use a root maintenance shell on a trusted server. The ordinary Local command cannot open the separate signer's protected file. Keep the original service directories and encrypted credentials intact. Use a private passphrase file on temporary storage (root only, mode 0600), keep a separate offline copy of the passphrase, and never put its contents in a command. Allow space for a temporary custody snapshot. These commands assume an idle server with no pending update. Record which updater triggers were active and wait for any running update to finish.

**Prepare the maintenance session** for either operation. Use the installed executable and existing encrypted systemd credentials. Stop if any command fails.

```bash
set -eu
umask 077
app=/var/lib/fased-app
signer=/var/lib/fased-signer
archive=/root/fased.fasedbackup
factor=/path/to/private-offline-storage/signer.key
pass=/run/fased-backup.pass
test "$(stat -c %u:%a "$pass")" = 0:600
systemctl stop fased-updater.timer fased-updater.path
test "$(systemctl show -p ActiveState --value fased-updater.service)" = inactive
systemctl stop fased-app fased-signer
protected_cli() {
  systemd-run --quiet --wait --pipe --collect --setenv=HOME=/root \
    -p LoadCredentialEncrypted=fased-signer-kek:/etc/credstore.encrypted/fased-signer-kek \
    -p LoadCredentialEncrypted=fased-provider-task-key:/etc/credstore.encrypted/fased-provider-task-key \
    /usr/local/bin/fased-app "$@"
}
```

**Create and verify** a new archive. Use a unique recovery file for each staged backup. The snapshot keeps the original signer ownership unchanged. A nonempty SQLite WAL means the copy may be incomplete. Stop and investigate without deleting the WAL.

```bash
(
  test ! -e "$archive"
  vault=$signer/signer-vault
  test ! -s "$vault/custody.sqlite-wal"
  test ! -s "$vault/custody.sqlite-journal"
  stage=$(mktemp -d /root/fased-backup.XXXXXXXX)
  trap 'rm -f -- "$stage/signer-vault/"{custody.sqlite,custody.sqlite-wal,custody.sqlite-shm,signer-master.key.sealed,signer.lock,backup-recovery.sealed}; rmdir "$stage/signer-vault" "$stage"' EXIT
  install -d -m 700 "$stage/signer-vault"
  for name in custody.sqlite signer-master.key.sealed; do
    src=$vault/$name
    test -f "$src"
    test ! -L "$src"
    test "$(stat -c %U:%h "$src")" = fased-signer:1
    install -m 600 "$src" "$stage/signer-vault/$name"
  done
  protected_cli backup signer-key --signer-data-dir "$stage" --out "$factor"
  protected_cli backup --full --include-custody --data-dir "$app" \
    --signer-data-dir "$stage" --passphrase-file "$pass" --out "$archive"
  protected_cli backup verify --signer-data-dir "$stage" --from "$archive" --passphrase-file "$pass" --json
)
```

Check that `valid` and `custodyIncluded` are true. After a backup, proceed directly to restart. Store the verified encrypted archive offline, separate from its passphrase.

**Restore only during recovery.** Use the preparation above and verify the archive first. Preserve the old directories separately. Use empty targets with the service accounts, systemd units and credentials already provisioned. Never run this against a populated target. The privileged restore creates a lock and sealed files. Return them to the signer before starting it. This example assumes a new protected wallet archive.

```bash
test ! -e "$app"
test ! -e "$signer"
install -d -o fased-app -g fased-app -m 700 "$app"
install -d -o fased-signer -g fased-signer -m 700 "$signer"
protected_cli backup signer-key --signer-data-dir "$signer" --from "$factor"
protected_cli backup verify --signer-data-dir "$signer" --from "$archive" --passphrase-file "$pass" --json
protected_cli restore --from "$archive" --passphrase-file "$pass" \
  --data-dir "$app" --signer-data-dir "$signer"
chown --no-dereference fased-signer:fased-signer \
  "$signer/signer-vault" "$signer/signer-vault"/backup-import-*.sealed \
  "$signer/signer-vault/signer.lock" "$signer/signer-vault/signer-master.key.sealed"
```

**Restart and check** before resuming activity.

```bash
systemctl start fased-signer fased-app
systemctl is-active fased-signer fased-app
curl --retry 10 --retry-connrefused --retry-delay 1 -fsS http://127.0.0.1:7331/api/v1/health
```

Confirm the original instance ID, signer readiness, expected wallets and application records. Recheck permissions and connected accounts before enabling automation. Restore only previously active updater triggers. Remove the temporary passphrase file once the offline recovery factors are secure. If recovery fails, keep writers stopped and preserve both generations.

## Troubleshooting

| Issue                                                   | Fix                                                                                                                                                                                                                        |
| :------------------------------------------------------ | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Can't reach `https://<host>.<tailnet>.ts.net`           | Check `tailscale status` on both devices to confirm they share the same Tailscale account, and confirm **MagicDNS** + **HTTPS Certificates** are enabled. Re-auth the VPS anytime with `sudo tailscale up --force-reauth`. |
| Browser says _"Use an approved device or a setup link"_ | Setup links work once. Run `sudo fased pair` over Tailscale SSH (or your VPS web console), or approve from a signed-in browser in **Settings → Connection**.                                                               |
| Need public SSH back / reset firewall                   | Open your VPS provider web console or Tailscale SSH and run `sudo fased server firewall --reset` (re-lock anytime with `sudo fased server firewall --lock-public`).                                                        |
| Local service health checks                             | See [Linux Local signer recovery](#linux-local-signer-recovery) for desktop commands. With the CLI, run `fased service status` or `fased doctor`. For VPS diagnostics, add `--data-dir /var/lib/fased-app`.                |
