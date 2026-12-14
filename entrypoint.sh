#!/usr/bin/env bash
# Zero-policy watchdog: restart after a crash, never after a clean exit or a
# configuration error (exit status 2: the same file would fail the same way).
# SIGTERM is forwarded.
set -u
CHILD_PID=0

forward_term() {
  echo "[watchdog] forwarding SIGTERM to pid=$CHILD_PID"
  if [ "$CHILD_PID" -ne 0 ]; then
    kill -TERM "$CHILD_PID" 2>/dev/null || true
    wait "$CHILD_PID" || true
  fi
  exit 0
}
trap forward_term SIGTERM SIGINT

while true; do
  /app/hivestrike "$@" &
  CHILD_PID=$!
  wait "$CHILD_PID"
  CODE=$?
  if [ "$CODE" -eq 0 ]; then
    echo "[watchdog] hivestrike exited 0; not restarting"
    exit 0
  fi
  if [ "$CODE" -eq 2 ]; then
    echo "[watchdog] hivestrike exited 2 (configuration); fix the configuration, not restarting"
    exit 2
  fi
  echo "[watchdog] hivestrike exited code=$CODE; restarting in 2s..."
  sleep 2
done
