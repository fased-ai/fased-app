#!/bin/bash
# Unified cross-platform Fased installer template (macOS + Linux amd64/arm64).
# Publisher tooling pins exact release version, HTTPS URLs, and SHA-256 archive digests.
set -euo pipefail
umask 077

entry_version='@ENTRY_VERSION@'
development_only='@DEVELOPMENT_ONLY@'
fixture_ca_base64='@FIXTURE_CA_BASE64@'

die() { printf 'Fased: %s\n' "$*" >&2; exit 1; }
usage() {
  printf 'Usage: install.sh [--local|--server|--remote|--connect] [--url URL] [--hardened] [--transport tailscale|cloudflare|domain|ssh] [--domain HOST] [--keep-public-ssh] [--open|--start|--stop|--status|--uninstall] [--purge] [--upgrade] [--no-autostart] [--no-open] [--prepare-host] [--listen 127.0.0.1:PORT]\n'
}

profile='' action=install listen='127.0.0.1:7331'
server_transport='' server_domain='' connect_url='' hardened=0 keep_public_ssh=0 purge=0 upgrade=0 no_autostart=0 no_open=0 prepare_host=0
while (($#)); do
  case "$1" in
    --local) profile=local; shift ;;
    --server|--remote) profile=server; shift ;;
    --connect) profile=connect; shift ;;
    --url) (($# >= 2)) || die 'Missing connect URL.'; connect_url=$2; shift 2 ;;
    --hardened) hardened=1; shift ;;
    --keep-public-ssh) keep_public_ssh=1; shift ;;
    --transport) (($# >= 2)) || die 'Missing server transport.'; server_transport=$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]'); shift 2 ;;
    --domain) (($# >= 2)) || die 'Missing server domain.'; server_domain=$2; shift 2 ;;
    --open|--start|--stop|--status)
      [[ $action == install ]] || die 'Choose one management action.'
      action=${1#--}; shift ;;
    --uninstall)
      [[ $action == install ]] || die 'Choose one management action.'
      action=uninstall; shift ;;
    --purge) purge=1; shift ;;
    --upgrade) upgrade=1; shift ;;
    --no-autostart) no_autostart=1; shift ;;
    --no-open) no_open=1; shift ;;
    --prepare-host) prepare_host=1; shift ;;
    --listen) (($# >= 2)) || die 'Missing listener.'; listen=$2; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) die "Unknown option: $1" ;;
  esac
done

[[ $entry_version =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.-]+)?$ && ( $development_only == 0 || $development_only == 1 ) ]] || die 'No trusted installer release is published yet.'
if [[ $profile == connect && $action != install ]]; then
  die 'Connect does not manage an installation.'
fi
if [[ -n $connect_url ]]; then
  [[ $profile == connect && $action == install ]] || die '--url requires --connect.'
fi
if [[ $hardened == 1 && $profile != server ]]; then
  die '--hardened requires --server.'
fi
if [[ -n $server_transport || -n $server_domain ]]; then
  [[ $profile == server && $action == install ]] || die '--transport and --domain require --server.'
fi
if [[ -n $server_transport ]]; then
  [[ $server_transport == tailscale || $server_transport == cloudflare || $server_transport == domain || $server_transport == ssh ]] || die 'Server transport must be tailscale, cloudflare, domain, or ssh.'
fi
if [[ -n $server_domain ]]; then
  [[ $server_transport != ssh ]] || die 'SSH tunnel transport does not take --domain.'
  [[ ${#server_domain} -le 253 && $server_domain == *.* && $server_domain =~ ^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$ ]] || die 'Invalid server HTTPS domain.'
fi
if [[ $purge == 1 ]]; then
  [[ $action == uninstall ]] || die '--purge requires --uninstall.'
fi
if [[ $action == uninstall ]]; then
  [[ $profile == server || $profile == local ]] || die '--uninstall requires --local or --server.'
fi
if [[ $no_autostart == 1 ]]; then
  [[ $action == install && $profile != server && $profile != connect ]] || die '--no-autostart is only supported with --local install.'
fi
if [[ $no_open == 1 ]]; then
  [[ $action == install && $profile != server && $profile != connect ]] || die '--no-open is only supported with --local install.'
fi
if [[ $keep_public_ssh == 1 ]]; then
  [[ $profile == server && $action == install ]] || die '--keep-public-ssh requires --server install.'
fi
if [[ $prepare_host == 1 ]]; then
  [[ $action == install && $profile != server && $profile != connect ]] || die '--prepare-host is only supported with --local install.'
fi
if [[ $upgrade == 1 ]]; then
  [[ $action == install && $profile != connect ]] || die '--upgrade is only supported with --local or --server install.'
fi
[[ $listen =~ ^127\.0\.0\.1:([0-9]{4,5})$ ]] || die 'Use a fixed loopback port (127.0.0.1:PORT).'
port=${BASH_REMATCH[1]}
[[ $port == "$((10#$port))" ]] && ((10#$port >= 1024 && 10#$port <= 65535)) || die 'Invalid listener port.'

os_raw=$(uname -s)
case "$os_raw" in
  Darwin) os_name=darwin ;;
  Linux) os_name=linux ;;
  *) die "Unsupported operating system: $os_raw" ;;
esac
if [[ $(id -u) == 0 && $os_name == linux && $action == install ]]; then
  if [[ -z $profile ]]; then profile=server; fi
  if [[ $profile == server ]]; then hardened=1; fi
fi
if [[ $(id -u) != 0 && $os_name == linux && $profile == server && $action == install && $hardened == 0 && ${FASED_ALLOW_USER_SERVER:-0} != 1 ]]; then
  hardened=1
fi
explicit_transport=0
if [[ -n $server_transport ]]; then explicit_transport=1; fi
if [[ $profile == server && $action == install && -z $server_transport ]]; then
  server_transport=ssh
fi

if [[ $hardened == 1 && $os_name != linux ]]; then
  die '--hardened is supported on Linux only.'
fi

if [[ $(id -u) == 0 ]]; then
  if [[ $profile != server || $hardened != 1 || $os_name != linux ]]; then
    die 'Run Fased setup from your ordinary user account, without sudo.'
  fi
fi

arch_raw=$(uname -m)
case "$arch_raw" in
  arm64|aarch64) arch_name=arm64 ;;
  x86_64|amd64) arch_name=amd64 ;;
  *) die "No verified package for CPU architecture: $arch_raw" ;;
esac
target="${os_name}-${arch_name}"

archive_url='' archive_sha256='' archive_ext=''
@CLI_TARGET_BINDINGS@
[[ $archive_sha256 =~ ^[a-f0-9]{64}$ ]] || die 'No authenticated CLI package checksum is pinned.'
if [[ $development_only == 0 ]]; then
  [[ $archive_url == "https://github.com/fased-ai/fased-app/releases/download/v${entry_version}/fased-app-${target}.${archive_ext}" && -z $fixture_ca_base64 ]] || die 'Untrusted CLI installer source.'
elif [[ $development_only == 1 ]]; then
  [[ $archive_url =~ ^https://127\.0\.0\.1:[0-9]+/ && -n $fixture_ca_base64 ]] || die 'Invalid controlled CLI fixture.'
  printf 'Fased: unpublished disposable-trust test installer.\n' >&2
else
  die 'Invalid installer binding.'
fi

if [[ $os_name == darwin ]]; then
  app_root="$HOME/Library/Application Support/Fased App/app"
  server_root="$HOME/Library/Application Support/Fased App/server"
  cache_root="$HOME/Library/Caches/fased-install"
else
  data_base="${XDG_DATA_HOME:-$HOME/.local/share}/fased-app"
  app_root="$data_base"
  server_root="$data_base"
  cache_root="${XDG_CACHE_HOME:-$HOME/.cache}/fased-install"
fi

if [[ $action != install ]]; then
  installed_bin=''
  if [[ $profile == server && $hardened == 0 && $os_name == linux ]]; then
    if [[ -x /usr/local/bin/fased-app && ( -f /etc/fased/server-config.json || -f /etc/systemd/system/fased-app.service ) ]]; then
      hardened=1
    fi
  fi
  if [[ $profile == server && $hardened == 1 ]]; then
    installed_bin='/usr/local/bin/fased-app'
    [[ -x $installed_bin ]] || die 'No installed hardened Fased server binary was found.'
    hard_args=(server "$action" --hardened)
    if [[ $action == uninstall && $purge == 1 ]]; then hard_args+=(--purge); fi
    if [[ $action == status || $action == uninstall ]]; then
      if [[ $(id -u) != 0 ]]; then exec sudo "$installed_bin" "${hard_args[@]}"; fi
      exec "$installed_bin" "${hard_args[@]}"
    fi
    die "Use 'sudo fased-app server status|uninstall --hardened' or systemctl for hardened Server lifecycle."
  elif [[ $profile == server ]]; then
    installed_bin="$server_root/fased-app"
    [[ -x $installed_bin ]] || die 'No installed Fased server binary was found.'
    case "$action" in
      uninstall)
        if [[ $purge == 1 ]]; then exec "$installed_bin" server uninstall --purge; fi
        exec "$installed_bin" server uninstall ;;
      status) exec "$installed_bin" server status ;;
      *) die "Use 'fased-app server status|uninstall' or the host service manager for Server lifecycle." ;;
    esac
  else
    if [[ -x "$app_root/fased-app" ]]; then
      installed_bin="$app_root/fased-app"
    elif [[ -z $profile && $action == status && -x "$server_root/fased-app" ]]; then
      exec "$server_root/fased-app" server status
    elif [[ -z $profile && $action == status && $os_name == linux && -x /usr/local/bin/fased-app && ( -f /etc/fased/server-config.json || -f /etc/systemd/system/fased-app.service ) ]]; then
      if [[ $(id -u) != 0 ]]; then exec sudo /usr/local/bin/fased-app server status --hardened; fi
      exec /usr/local/bin/fased-app server status --hardened
    fi
    [[ -n $installed_bin ]] || die 'No installed Fased Local binary was found.'
    case "$action" in
      uninstall)
        if [[ $purge == 1 ]]; then exec "$installed_bin" uninstall --purge; fi
        exec "$installed_bin" uninstall ;;
      open) exec "$installed_bin" open ;;
      start|stop|status) exec "$installed_bin" service "$action" ;;
    esac
  fi
fi

check_release_window() {
  local issued='@ISSUED_AT@' expires='@EXPIRES_AT@' now
  if [[ $issued == 0 && $expires == 0 ]]; then return; fi
  now=$(date -u +%s) || die 'Cannot check the system time.'
  [[ $now =~ ^[0-9]+$ ]] && ((issued <= now && now < expires)) ||
    die 'Installer outside its signed validity interval. Check the clock and download the current installer.'
}
check_release_window

has_tty=0
if { exec 3<>/dev/tty; } 2>/dev/null; then
  has_tty=1
fi
if [[ $(id -u) != 0 && $os_name == linux && $profile == server && $action == install && $hardened == 1 ]]; then
  if ! command -v sudo >/dev/null 2>&1; then
    die 'Server setup requires root privileges. Re-run as root or with sudo: curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | sudo bash -s -- --server'
  fi
  if [[ $has_tty == 0 ]] && ! sudo -n true >/dev/null 2>&1; then
    die 'Server setup requires sudo in non-interactive mode. Run: curl -fsSL https://github.com/fased-ai/fased-app/releases/latest/download/install.sh | sudo bash -s -- --server'
  fi
fi
needs_tty=0
if [[ $profile == connect && -z $connect_url ]]; then
  needs_tty=1
elif [[ $profile == server ]]; then
  if [[ ( $server_transport == tailscale || $server_transport == cloudflare || $server_transport == domain ) && -z $server_domain ]]; then
    needs_tty=1
  fi
fi
if [[ $needs_tty == 1 ]]; then
  [[ $has_tty == 1 ]] || die 'Run this command in an interactive terminal.'
fi
if [[ -z $profile ]]; then
  profile=local
fi
if [[ $profile == server && $action == install ]]; then
  if [[ $explicit_transport == 0 ]]; then
    server_transport=ssh
  fi
  if [[ ( $server_transport == tailscale || $server_transport == cloudflare || $server_transport == domain ) && -z $server_domain ]]; then
    if [[ $server_transport == tailscale ]]; then
      printf 'Tailscale MagicDNS domain (e.g. box.tailnet.ts.net): ' >&3
    else
      printf 'HTTPS domain (e.g. fased.example.com): ' >&3
    fi
    IFS= read -r server_domain <&3
    [[ ${#server_domain} -le 253 && $server_domain == *.* && $server_domain =~ ^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$ ]] || die 'Invalid server HTTPS domain.'
  fi
fi
if [[ $profile == connect ]]; then
  if [[ -z $connect_url ]]; then
    printf 'Fased instance URL (e.g. https://box.tailnet.ts.net): ' >&3
    IFS= read -r connect_url <&3
  fi
  [[ $connect_url =~ ^https://[^[:space:]]+$ || $connect_url =~ ^http://(127\.0\.0\.1|localhost)(:[0-9]+)?(/.*)?$ ]] || die 'Connect URL must be an https:// address (or loopback http://127.0.0.1).'
fi

mkdir -p -m 0700 "$cache_root"
work=$(mktemp -d "$cache_root/entry.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT

wiz_color=0
if [[ -t 2 && -z ${NO_COLOR:-} && -z ${CI:-} && -z ${GITHUB_ACTIONS:-} && ${TERM:-} != dumb ]]; then
  wiz_color=1
fi
wiz_paint() {
  local code=$1 text=$2
  if [[ $wiz_color == 1 && -n $code ]]; then
    printf '%b%s\033[0m' "$code" "$text"
  else
    printf '%s' "$text"
  fi
}
wiz_local_banner() {
  local ver="v${entry_version}"
  local ver_pad=$((18 - ${#ver}))
  if (( ver_pad < 1 )); then ver_pad=1; fi
  local ver_spaces
  ver_spaces="$(printf '%*s' "$ver_pad" '')"
  printf '\n' >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '╭──────────────────────────────────────────────────────────────╮')" >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '│')  $(wiz_paint '\033[38;2;229;71;106m\033[1m' '███████╗ █████╗ ███████╗███████╗██████╗')     $(wiz_paint '\033[97m\033[1m' 'LOCAL WIZARD')    $(wiz_paint '\033[90m' '│')" >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '│')  $(wiz_paint '\033[38;2;229;71;106m\033[1m' '██╔════╝██╔══██╗██╔════╝██╔════╝██╔══██╗')  $(wiz_paint '\033[2m' "$ver")${ver_spaces}$(wiz_paint '\033[90m' '│')" >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '│')  $(wiz_paint '\033[38;2;229;71;106m\033[1m' '█████╗  ███████║███████╗█████╗  ██║  ██║')                    $(wiz_paint '\033[90m' '│')" >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '│')  $(wiz_paint '\033[38;2;229;71;106m\033[1m' '██╔══╝  ██╔══██║╚════██║██╔══╝  ██║  ██║')                    $(wiz_paint '\033[90m' '│')" >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '│')  $(wiz_paint '\033[38;2;229;71;106m\033[1m' '██║     ██║  ██║███████║███████╗██████╔╝')                    $(wiz_paint '\033[90m' '│')" >&2
  printf '%s\n' "$(wiz_paint '\033[90m' '│')  $(wiz_paint '\033[38;2;229;71;106m\033[1m' '╚═╝     ╚═╝  ╚═╝╚══════╝╚══════╝╚═════╝')                     $(wiz_paint '\033[90m' '│')" >&2
  printf '%s\n\n' "$(wiz_paint '\033[90m' '╰──────────────────────────────────────────────────────────────╯')" >&2
}
wiz_step_ok() {
  printf '  %s %s %s\n' "$(wiz_paint '\033[2m' "[$1/$2]")" "$(wiz_paint '\033[32m\033[1m' '✓')" "$3" >&2
}

wizard_local=0
if [[ $profile == local && $development_only == 0 && -z ${CI:-} && -z ${GITHUB_ACTIONS:-} ]]; then
  wizard_local=1
  wiz_local_banner
fi

curl_args=(-q --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 --noproxy '*' --connect-timeout 10 --max-time 180 --max-filesize 268435456 -H 'Accept-Encoding: identity')
if [[ $development_only == 1 ]]; then
  if [[ $os_name == darwin ]]; then
    printf '%s' "$fixture_ca_base64" | base64 -D > "$work/ca.pem"
  else
    printf '%s' "$fixture_ca_base64" | base64 --decode > "$work/ca.pem"
  fi
  curl_args+=(--cacert "$work/ca.pem")
fi

archive_path="$work/archive.${archive_ext}"
if [[ $wizard_local == 0 ]]; then
  printf 'Downloading and verifying Fased (%s)…\n' "$target" >&2
fi
curl "${curl_args[@]}" --output "$archive_path" "$archive_url"
if [[ $os_name == darwin ]]; then
  read -r actual _ < <(shasum -a 256 "$archive_path")
else
  read -r actual _ < <(sha256sum "$archive_path")
fi
[[ $actual == "$archive_sha256" ]] || die 'Archive checksum differs; nothing was executed.'
if [[ $wizard_local == 1 ]]; then
  wiz_step_ok 1 4 "Verified & downloaded Fased ($target)"
fi
if [[ $development_only == 0 && ${FASED_REQUIRE_ATTESTATION:-0} == 1 ]]; then
  command -v gh >/dev/null 2>&1 || die 'FASED_REQUIRE_ATTESTATION=1 requires GitHub CLI (gh).'
  gh attestation verify "$archive_path" --repo fased-ai/fased-app >/dev/null || die 'GitHub build provenance attestation verification failed.'
fi

check_release_window
mkdir -p -m 0700 "$work/extract"
if [[ $archive_ext == zip ]]; then
  ditto -xk "$archive_path" "$work/extract"
else
  tar -xzf "$archive_path" -C "$work/extract"
fi

bundle_dir=''
if [[ -x "$work/extract/Fased App.app/Contents/MacOS/fased-app" && -f "$work/extract/Fased App.app/Contents/MacOS/bundle.json" ]]; then
  bundle_dir="$work/extract/Fased App.app/Contents/MacOS"
elif [[ -x "$work/extract/fased-app-${target}/fased-app" && -f "$work/extract/fased-app-${target}/bundle.json" ]]; then
  bundle_dir="$work/extract/fased-app-${target}"
else
  die 'Verified archive is missing fased-app or bundle.json.'
fi
bundle_engine="$bundle_dir/fased-app"

case "$profile" in
  local)
    local_args=(install --bundle "$bundle_dir" --listen "$listen")
    if [[ $no_autostart == 0 ]]; then
      local_args+=(--autostart)
    fi
    if [[ $prepare_host == 1 ]]; then
      local_args+=(--prepare-host)
    fi
    if [[ $upgrade == 1 || -f "$app_root/install.json" ]]; then
      local_args+=(--upgrade)
    fi
    if [[ $wizard_local == 1 ]]; then
      if ! install_out=$("$bundle_engine" "${local_args[@]}" 2>&1); then
        printf '%s\n' "$install_out" >&2
        exit 1
      fi
      wiz_step_ok 2 4 'Installed Fased Core, Isolated Key Vault & CLI'
    else
      "$bundle_engine" "${local_args[@]}"
    fi
    bin_dir="$HOME/.local/bin"
    mkdir -p "$bin_dir" 2>/dev/null || true
    if [[ -d $bin_dir && ! -e "$bin_dir/fased" && ! -L "$bin_dir/fased" && -x "$app_root/fased-app" ]]; then
      ln -s "$app_root/fased-app" "$bin_dir/fased" 2>/dev/null || true
    fi
    opened_browser=0
    if [[ $no_open == 0 && $development_only == 0 && -z ${CI:-} && -z ${GITHUB_ACTIONS:-} && -x "$app_root/fased-app" ]]; then
      if [[ $os_name == darwin || -n ${DISPLAY:-}${WAYLAND_DISPLAY:-} ]]; then
        if "$app_root/fased-app" open >/dev/null 2>&1; then
          opened_browser=1
        fi
      fi
    fi
    if [[ $wizard_local == 1 ]]; then
      wiz_step_ok 3 4 "Started background service (http://$listen)"
      if [[ $opened_browser == 1 ]]; then
        wiz_step_ok 4 4 "Opened Fased in your browser"
      else
        wiz_step_ok 4 4 "Ready to open at http://$listen"
      fi
      printf '\n%s\n' "$(wiz_paint '\033[38;2;229;71;106m\033[1m' '╭─ FASED IS READY ─────────────────────────────────────────────╮')" >&2
      printf '  %s\n' "$(wiz_paint '\033[97m\033[1m' "URL:  http://$listen")" >&2
      if [[ $os_name == darwin && $opened_browser == 0 ]]; then
        printf '  %s\n' "$(wiz_paint '\033[2m' "Tip:  Run 'fased open' to launch an authenticated local browser session.")" >&2
      fi
      if [[ ":${PATH:-}:" != *":$bin_dir:"* ]]; then
        printf '  %s\n' "$(wiz_paint '\033[33m' "PATH: Add $bin_dir to your PATH to run 'fased' directly.")" >&2
      fi
      printf '\n  %s\n' "$(wiz_paint '\033[97m\033[1m' 'WHAT HAPPENS NEXT:')" >&2
      printf '  1. Open the URL above on this computer only. Return with fased open.\n' >&2
      printf '  2. Create and confirm your Owner Password (at least 6 characters) in Fased, or skip for now.\n' >&2
      printf '  3. Manage your password and optional passkey in Settings > Security.\n' >&2
      printf '\n  %s\n' "$(wiz_paint '\033[97m\033[1m' 'HELPER COMMANDS:')" >&2
      printf '  • Open UI:          fased open\n' >&2
      printf '  • Service status:   fased service status\n' >&2
      printf '  • Managed restart:   fased service restart\n' >&2
      printf '  • Full diagnostics: fased doctor\n' >&2
      printf '  • Manual update:    fased update self\n' >&2
      printf '  • Uninstall cleanly: fased uninstall (--purge deletes state)\n' >&2
      printf '%s\n\n' "$(wiz_paint '\033[38;2;229;71;106m' '╰──────────────────────────────────────────────────────────────╯')" >&2
    fi
    ;;
  server)
    auto_tailscale=0
    if [[ $hardened == 1 && $explicit_transport == 0 && $os_name == linux && $has_tty == 1 ]]; then
      auto_tailscale=1
    fi
    srv_args=(server install)
    if [[ $hardened == 1 ]]; then srv_args+=(--hardened); fi
    if [[ $auto_tailscale == 1 ]]; then srv_args+=(--quiet); fi
    srv_args+=(--transport "$server_transport" --listen "$listen")
    if [[ -n $server_domain ]]; then srv_args+=(--domain "$server_domain"); fi
    if [[ $hardened == 1 && $(id -u) != 0 ]]; then
      sudo "$bundle_engine" "${srv_args[@]}"
    else
      "$bundle_engine" "${srv_args[@]}"
    fi
    if [[ $hardened == 1 && $explicit_transport == 0 && $os_name == linux ]]; then
      if [[ $has_tty == 1 ]]; then
        ts_args=(server tailscale --from-installer)
        if [[ $keep_public_ssh == 1 ]]; then ts_args+=(--keep-public-ssh); fi
        if [[ $(id -u) != 0 ]]; then
          sudo /usr/local/bin/fased-app "${ts_args[@]}" <&3
        else
          /usr/local/bin/fased-app "${ts_args[@]}" <&3
        fi
      else
        printf "Installed hardened Fased server over SSH tunnel. For private HTTPS without changing public SSH rules, run 'sudo fased server tailscale --keep-public-ssh'.\n" >&2
      fi
    fi
    ;;
  connect)
    "$bundle_engine" connect --url "$connect_url"
    ;;
esac
