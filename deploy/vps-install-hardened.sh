#!/usr/bin/env bash
set -euo pipefail

# Canonical hardened two-process Linux VPS installer (Custody V2 + systemd-creds).
# Delegates all provisioning, unit generation, service startup, and rollback to
# `fased-app server install --hardened`.

BIN="/usr/local/bin/fased-app"
TRANSPORT="ssh"
DOMAIN=""
LISTEN="127.0.0.1:7331"
START="true"

usage() {
  cat <<'EOF'
Usage: vps-install-hardened.sh [options]
  --transport <ssh|tailscale|cloudflare|domain>   Ingress transport (default: ssh)
  --domain <host>                                 HTTPS hostname (for tailscale/cloudflare/domain)
  --listen <127.0.0.1:PORT>                       Loopback listener (default: 127.0.0.1:7331)
  --binary <path>                                 Path to fased-app binary (default: /usr/local/bin/fased-app)
  --no-start                                      Write units and creds without starting systemd services
  -h, --help                                      Show help
EOF
}

while (($#)); do
  case "$1" in
    --transport)
      (($# >= 2)) || { echo "error: --transport requires a value" >&2; exit 1; }
      TRANSPORT="$2"
      shift 2
      ;;
    --domain)
      (($# >= 2)) || { echo "error: --domain requires a value" >&2; exit 1; }
      DOMAIN="$2"
      shift 2
      ;;
    --listen)
      (($# >= 2)) || { echo "error: --listen requires a value" >&2; exit 1; }
      LISTEN="$2"
      shift 2
      ;;
    --binary)
      (($# >= 2)) || { echo "error: --binary requires a value" >&2; exit 1; }
      BIN="$2"
      shift 2
      ;;
    --no-start)
      START="false"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ "${EUID}" -ne 0 ]]; then
  echo "error: run as root" >&2
  exit 1
fi

if [[ ! -x "${BIN}" ]]; then
  echo "error: executable not found at ${BIN}" >&2
  exit 1
fi

ARGS=(
  server install
  --hardened
  --transport "${TRANSPORT}"
  --listen "${LISTEN}"
  --binary "${BIN}"
)
if [[ -n "${DOMAIN}" ]]; then
  ARGS+=(--domain "${DOMAIN}")
fi
if [[ "${START}" == "false" ]]; then
  ARGS+=(--start=false)
fi

exec "${BIN}" "${ARGS[@]}"
