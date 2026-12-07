# Installation & setup

Download verified official binaries from [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest) with zero Go, Node, or Git dependencies.

## Choose your install

| Method               | Best for                               | Platforms                                                                   |
| :------------------- | :------------------------------------- | :-------------------------------------------------------------------------- |
| **Desktop App**      | Daily desktop use & pairing to a VPS   | macOS (`.dmg`), Windows (`-setup.exe`), Linux (`.deb`, `.rpm`, `.AppImage`) |
| **Local Terminal**   | Quick browser UI + CLI on your machine | macOS, Linux, Windows (`PowerShell`)                                        |
| **Remote Linux VPS** | 24/7 mining & background tasks         | Ubuntu (`24.04+`), Debian (`12+`), Fedora (`41+`), Rocky/Alma (`9+`)        |

---

## 1. Desktop App

1. Download your OS package from [GitHub Releases](https://github.com/fased-ai/fased-app/releases/latest).
2. Early desktop packages are self-hosted builds:
   - **macOS:** Drag to Applications, Control-click, and choose **Open** (or allow in **System Settings → Privacy & Security**).
   - **Windows:** Click **More info → Run anyway** on the prompt.
3. Launch Fased to run locally, or click **Connect to Remote** to pair with a Linux VPS.

---

## 2. Local Terminal / CLI

**macOS / Linux:**

```bash
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | bash
```

Optional flags: `--no-open`, `--upgrade` (pass via `| bash -s -- --no-open`).

**Windows (PowerShell):**

```powershell
irm https://github.com/fased-ai/fased-app/releases/latest/download/install.ps1 | iex
```

Optional flags (`-NoOpen`, `-Upgrade`):

```powershell
& ([scriptblock]::Create((irm https://github.com/fased-ai/fased-app/releases/latest/download/install.ps1))) -NoOpen
```

What happens automatically:

- Installs Fased for your user (no `sudo` required) with automatic signed updates **ON**.
- Starts the background service on `127.0.0.1:7331`.
- Opens your browser to set an optional **Owner Password** (`6+` chars) and **Passkey**.

---

## 3. Remote Linux VPS (24/7)

SSH into your server (`ssh root@<VPS_IP>` or a `sudo` user) and run:

```bash
curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | sudo bash -s -- --server
```

Pass `--keep-public-ssh` (`... | sudo bash -s -- --server --keep-public-ssh`) only if you want public SSH port `22` kept open.

### Tailscale & first-run steps

1. **Prepare Tailscale:** Create a free account at [tailscale.com](https://tailscale.com), install Tailscale on your laptop or phone, and turn on **MagicDNS** and **HTTPS Certificates** in Tailscale Admin → **DNS**.
2. **Authorize your server:** Open the `https://login.tailscale.com/...` link printed during setup while signed into that **same** Tailscale account.
3. **Save your server details:** Copy these values from the final wizard summary card before closing your terminal:
   - **Tailscale domain:** `https://<host>.<tailnet>.ts.net`
   - **SSH over Tailscale:** `ssh <user>@<host>.<tailnet>.ts.net`
   - **One-click `#pair=` URL:** opens your private server session directly.
4. **Claim your server:** Open the `#pair=` link on your Tailscale-connected device, set a mandatory **Owner Password** (`12+` chars), and add an optional **Passkey**.
5. **Pair more devices later:** Approve from **Settings → Connection**, or SSH via Tailscale and run `sudo fased pair`.

---

## Security defaults

- **Key isolation:** Wallet signing runs in an isolated process separate from the web UI and requires your owner authorization and spending caps.
- **Private VPS access:** After setup, Fased serves only over private Tailscale HTTPS (`:443`), enables automatic OS security patches, disables public SSH passwords, and drops unsolicited public inbound ports (`sudo fased server firewall --reset` re-opens public access anytime).
- **Local checklist:** Keep full-disk encryption and an OS lock screen enabled, set an **Owner Password**, enroll a **Passkey**, and save an offline wallet backup.

---

## Backup, restore & uninstall

```bash
# Create & restore a backup
fased backup
fased restore <archive>

# Hardened Linux VPS backup
sudo fased backup --data-dir /var/lib/fased-app

# Uninstall (keeps wallets & data by default)
fased uninstall
sudo fased uninstall --hardened

# Uninstall and delete all local wallets & data
fased uninstall --purge
```

See [Updates](updates.md) for automatic update windows and CLI upgrades.

---

## Troubleshooting

| Issue                                                   | Fix                                                                                                                                                                                                                        |
| :------------------------------------------------------ | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Can't reach `https://<host>.<tailnet>.ts.net`           | Check `tailscale status` on both devices to confirm they share the same Tailscale account, and confirm **MagicDNS** + **HTTPS Certificates** are enabled. Re-auth the VPS anytime with `sudo tailscale up --force-reauth`. |
| Browser says _"Use an approved device or a setup link"_ | Setup links work once. Run `sudo fased pair` over Tailscale SSH (or your VPS web console), or approve from a signed-in browser in **Settings → Connection**.                                                               |
| Need public SSH back / reset firewall                   | Open your VPS provider web console or Tailscale SSH and run `sudo fased server firewall --reset` (re-lock anytime with `sudo fased server firewall --lock-public`).                                                        |
| Local service health checks                             | Run `fased service status`, `fased service restart`, or `fased doctor` (add `--data-dir /var/lib/fased-app` on VPS).                                                                                                       |
