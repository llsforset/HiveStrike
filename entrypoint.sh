#!/usr/bin/env bash
# Unified dual-mode entrypoint for BlackLance (Hosted direct <-> Local VPN + UI).
#
#   Hosted mode (default, zero CLI args, no .ovpn mounted):
#     - No OpenVPN, no UI port forwarder.
#     - Runs /app/blacklance (defaults to -mode ctf: no web UI, no online translation).
#
#   Local mode (auto-detected when BLACKLANCE_VPN_CONFIG or /run/vpn-src/task.ovpn exists):
#     - Copies the .ovpn to root-only 0600 /run/vpn/task.ovpn, starts OpenVPN, waits for tun0.
#     - When effective mode is ui/view and BLACKLANCE_UI_FORWARD_PORT is set, starts an
#       eth0:<fwd> -> 127.0.0.1:<ui-port> socat forwarder so the host browser can reach the UI
#       while keeping loopback isolated from operators.
#
# Watchdog policy: restart after a crash, never after a clean exit (0) or configuration error (2).
set -u
CHILD_PID=0
SOCAT_PID=0

# Ensure root-only permissions on config and traversable native data dirs so
# privilege separation (operator uid 1001) and CredentialLeaks checks pass cleanly.
if [ -f /app/config.yaml ]; then
  chmod 0600 /app/config.yaml 2>/dev/null || true
fi
DATA_DIR="${BLACKLANCE_DATA_DIR:-/var/lib/blacklance/data}"
mkdir -p "$DATA_DIR/artifacts" "$DATA_DIR/workspaces" /data 2>/dev/null || true
chmod 0755 /var/lib/blacklance "$DATA_DIR" "$DATA_DIR/artifacts" "$DATA_DIR/workspaces" 2>/dev/null || true
chown operator:operator "$DATA_DIR/workspaces" 2>/dev/null || true

cleanup_helpers() {
  if [ "$SOCAT_PID" -ne 0 ]; then
    kill -TERM "$SOCAT_PID" 2>/dev/null || true
  fi
  if [ -f /run/vpn/openvpn.pid ]; then
    VPN_PID="$(cat /run/vpn/openvpn.pid 2>/dev/null || true)"
    if [ -n "$VPN_PID" ]; then
      kill -TERM "$VPN_PID" 2>/dev/null || true
    fi
  fi
}

forward_term() {
  echo "[watchdog] forwarding SIGTERM to pid=$CHILD_PID"
  if [ "$CHILD_PID" -ne 0 ]; then
    kill -TERM "$CHILD_PID" 2>/dev/null || true
    wait "$CHILD_PID" || true
  fi
  cleanup_helpers
  exit 0
}
trap forward_term SIGTERM SIGINT

# 1. Auto-detect local OpenVPN profile (skipped completely in hosted mode).
VPN_SRC="${BLACKLANCE_VPN_CONFIG:-}"
if [ -z "$VPN_SRC" ] && [ -f /run/vpn-src/task.ovpn ]; then
  VPN_SRC="/run/vpn-src/task.ovpn"
fi
if [ -n "$VPN_SRC" ]; then
  if [ ! -f "$VPN_SRC" ]; then
    echo "[entrypoint] ERROR: BLACKLANCE_VPN_CONFIG=$VPN_SRC does not exist"
    exit 2
  fi
  if ! command -v openvpn >/dev/null 2>&1; then
    echo "[entrypoint] ERROR: openvpn is not installed in this image"
    exit 2
  fi
  install -d -m 700 /run/vpn
  cp "$VPN_SRC" /run/vpn/task.ovpn
  chmod 600 /run/vpn/task.ovpn
  echo "[entrypoint] local VPN detected; starting isolated OpenVPN..."
  openvpn \
    --config /run/vpn/task.ovpn \
    --log /run/vpn/openvpn.log \
    --writepid /run/vpn/openvpn.pid \
    --daemon
  vpn_ready=0
  for _ in $(seq 1 25); do
    if ip -4 addr show tun0 2>/dev/null | grep -q 'inet '; then
      vpn_ready=1
      break
    fi
    sleep 1
  done
  if [ "$vpn_ready" -ne 1 ]; then
    echo "[entrypoint] ERROR: tun0 did not come up within 25s"
    tail -n 40 /run/vpn/openvpn.log 2>/dev/null || true
    cleanup_helpers
    exit 1
  fi
  echo "[entrypoint] tun0 is up:"
  ip -4 addr show tun0 | grep 'inet ' || true
fi

# 2. Detect effective mode & optional local UI port forwarder (strictly off in ctf mode).
EFF_MODE="${BLACKLANCE_MODE:-ctf}"
EFF_LISTEN="${BLACKLANCE_UI_LISTEN:-127.0.0.1:8080}"
prev=""
for arg in "$@"; do
  case "$prev" in
    -mode|--mode) EFF_MODE="$arg"; prev=""; continue ;;
    -ui-listen|--ui-listen) EFF_LISTEN="$arg"; prev=""; continue ;;
  esac
  case "$arg" in
    -mode=*|--mode=*) EFF_MODE="${arg#*=}" ;;
    -ui-listen=*|--ui-listen=*) EFF_LISTEN="${arg#*=}" ;;
    -mode|--mode|-ui-listen|--ui-listen) prev="$arg" ;;
  esac
done
EFF_MODE="$(printf '%s' "$EFF_MODE" | tr '[:upper:]' '[:lower:]')"

FWD_PORT="${BLACKLANCE_UI_FORWARD_PORT:-}"
if [ -n "$FWD_PORT" ] && { [ "$EFF_MODE" = "ui" ] || [ "$EFF_MODE" = "view" ]; }; then
  UI_PORT="${EFF_LISTEN##*:}"
  UI_PORT="${UI_PORT:-8080}"
  ETH0_IP="$(ip -4 -o addr show eth0 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -n 1 || true)"
  BIND_IP="${ETH0_IP:-0.0.0.0}"
  echo "[entrypoint] starting local UI forwarder ${BIND_IP}:${FWD_PORT} -> 127.0.0.1:${UI_PORT} (mode=$EFF_MODE)"
  socat "TCP-LISTEN:${FWD_PORT},bind=${BIND_IP},fork,reuseaddr" "TCP:127.0.0.1:${UI_PORT}" &
  SOCAT_PID=$!
fi

echo "[watchdog] starting blacklance mode=${EFF_MODE} args=${*:-<default>} vpn=${VPN_SRC:+on} gateway_override=${LLM_GATEWAY_URL:+set} benchmark_url=${BENCHMARK_BASE_URL:+set} benchmark_token=${BENCHMARK_TOKEN:+set} model_key=${BLACKLANCE_MODEL_KEY:+set}"

while true; do
  /app/blacklance "$@" &
  CHILD_PID=$!
  wait "$CHILD_PID"
  CODE=$?
  if [ "$CODE" -eq 0 ]; then
    echo "[watchdog] blacklance exited 0; not restarting"
    cleanup_helpers
    exit 0
  fi
  if [ "$CODE" -eq 2 ]; then
    echo "[watchdog] blacklance exited 2 (configuration); fix the configuration, not restarting"
    cleanup_helpers
    exit 2
  fi
  echo "[watchdog] blacklance exited code=$CODE; restarting in 2s..."
  sleep 2
done
