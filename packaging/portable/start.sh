#!/usr/bin/env bash
# Roami portable launcher (self-contained release bundle, no source tree needed).
#
# Usage:
#   ./start.sh               Start Roami in background (default)
#   ./start.sh fg            Run in foreground (Ctrl-C to stop)
#   ./start.sh stop          Gracefully stop background Roami instance
#   ./start.sh restart       Restart background Roami instance
#   ./start.sh status        Show running status and URLs
#   ./start.sh logs          Tail log file
#   ./start.sh install-cli   Symlink roami / roami-term into ~/.local/bin
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
ROAMI_BIN="$ROOT/bin/roami"
TERM_BIN="$ROOT/bin/roami-term"
RUNTIME_DIR="$ROOT/runtime"

[ -x "$ROAMI_BIN" ] || { echo "Missing executable: $ROAMI_BIN" >&2; exit 1; }
[ -d "$RUNTIME_DIR" ] || { echo "Missing runtime directory: $RUNTIME_DIR" >&2; exit 1; }

export PATH="$ROOT/bin:$PATH"
export LANG="${LANG:-en_US.UTF-8}"
export ROAMI_AGENT_RUNTIME="$RUNTIME_DIR"

# Load optional adjacent .env without overriding already-set variables.
if [ -f "$ROOT/.env" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in ''|\#*) continue ;; esac
    [ "${line#*=}" = "$line" ] && continue
    key="${line%%=*}"
    key="$(printf '%s' "$key" | tr -d '[:space:]')"
    val="${line#*=}"
    case "$key" in
      [A-Za-z_][A-Za-z0-9_]*)
        if [ -z "${!key:-}" ]; then
          export "$key=$val"
        fi
        ;;
    esac
  done < "$ROOT/.env"
fi

STATE_ROOT="${ROAMI_DATA:-${ROAMI_HOME:-$HOME/.roami}}"
RUN_DIR="$STATE_ROOT/run"
PIDFILE="${ROAMI_PORTABLE_PID:-$RUN_DIR/roami-portable.pid}"
LOGFILE="${ROAMI_PORTABLE_LOG:-$RUN_DIR/roami-portable.log}"
OS="$(uname -s 2>/dev/null || echo unknown)"

lan_ip() {
  if [ "$OS" = "Darwin" ]; then
    ipconfig getifaddr en0 2>/dev/null \
      || ipconfig getifaddr en1 2>/dev/null \
      || route -n get default 2>/dev/null | awk '/interface:/{print $2}' | xargs -I{} ipconfig getifaddr {} 2>/dev/null \
      || true
  else
    hostname -I 2>/dev/null | awk '{print $1}' || true
  fi
}

read_pid() {
  [ -f "$PIDFILE" ] || return 1
  local pid
  pid="$(cat "$PIDFILE" 2>/dev/null || true)"
  [[ "$pid" =~ ^[0-9]+$ ]] || return 1
  kill -0 "$pid" 2>/dev/null || return 1
  printf '%s\n' "$pid"
}

ensure_runtime() {
  if [ ! -f "$RUNTIME_DIR/requirements.txt" ]; then
    return 0
  fi
  "$ROAMI_BIN" agent setup --runtime-dir "$RUNTIME_DIR"
}

daemon_start() {
  mkdir -p "$RUN_DIR"
  if command -v setsid >/dev/null 2>&1; then
    setsid "$ROAMI_BIN" "$@" </dev/null >>"$LOGFILE" 2>&1 &
  else
    nohup "$ROAMI_BIN" "$@" </dev/null >>"$LOGFILE" 2>&1 &
  fi
  printf '%s\n' "$!" > "$PIDFILE"
}

print_urls() {
  local bind port scheme lan
  bind="${ROAMI_WEB_BIND:-0.0.0.0:13579}"
  port="${bind##*:}"
  case "$(printf '%s' "${ROAMI_WEB_TLS:-1}" | tr 'A-Z' 'a-z')" in
    0|off|false|no) scheme="http" ;;
    *)              scheme="https" ;;
  esac
  lan="$(lan_ip)"
  echo "  Local : ${scheme}://127.0.0.1:${port}"
  [ -n "$lan" ] && echo "  LAN   : ${scheme}://${lan}:${port}"
  echo "  Logs  : $LOGFILE"
}

cmd_stop() {
  local pid
  if ! pid="$(read_pid)"; then
    rm -f "$PIDFILE"
    echo "Roami is not running."
    return 0
  fi
  echo "==> Stopping Roami (pid $pid)..."
  kill -TERM "$pid" 2>/dev/null || true
  local i=0
  while [ "$i" -lt 25 ]; do
    if ! kill -0 "$pid" 2>/dev/null; then
      rm -f "$PIDFILE"
      echo "Roami stopped."
      return 0
    fi
    sleep 1
    i=$((i + 1))
  done
  kill -KILL "$pid" 2>/dev/null || true
  rm -f "$PIDFILE"
  echo "Roami stopped (forced)."
}

cmd_status() {
  local pid
  if pid="$(read_pid)"; then
    echo "Roami is running (pid $pid)"
    print_urls
    return 0
  fi
  echo "Roami is not running."
  return 1
}

cmd_install_cli() {
  local bin_dir="${ROAMI_BIN_DIR:-$HOME/.local/bin}"
  mkdir -p "$bin_dir"
  ln -sfn "$ROAMI_BIN" "$bin_dir/roami"
  ln -sfn "$ROAMI_BIN" "$bin_dir/roam"
  [ -x "$TERM_BIN" ] && ln -sfn "$TERM_BIN" "$bin_dir/roami-term"
  mkdir -p "$HOME/.local/share/bash-completion/completions"
  "$ROAMI_BIN" completion > "$HOME/.local/share/bash-completion/completions/roami" 2>/dev/null || true
  "$ROAMI_BIN" session completion >/dev/null 2>&1 || true
  echo "Installed CLI symlinks into $bin_dir"
  case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *) echo "Add to PATH: export PATH=\"$bin_dir:\$PATH\"" ;;
  esac
}

ACTION="${1:-start}"
if [ $# -gt 0 ]; then
  shift
fi

case "$ACTION" in
  start)
    if pid="$(read_pid)"; then
      echo "Roami is already running (pid $pid)."
      print_urls
      exit 0
    fi
    echo "==> Preparing bundled Python runtime..."
    ensure_runtime
    echo "==> Starting Roami..."
    daemon_start "$@"
    ready=0
    for _ in $(seq 1 "${ROAMI_START_WAIT_SECONDS:-45}"); do
      if ! read_pid >/dev/null; then
        echo "Roami exited unexpectedly. Recent logs:" >&2
        tail -n 40 "$LOGFILE" >&2 || true
        exit 1
      fi
      if "$ROAMI_BIN" agent installed-status >/dev/null 2>&1; then
        ready=1
        break
      fi
      sleep 1
    done
    if [ "$ready" -eq 1 ]; then
      echo "Roami is ready (pid $(cat "$PIDFILE"))."
    else
      echo "Roami started (pid $(cat "$PIDFILE")), still warming up; check logs if needed."
    fi
    print_urls
    ;;
  fg)
    echo "==> Preparing bundled Python runtime..."
    ensure_runtime
    exec "$ROAMI_BIN" "$@"
    ;;
  stop)
    cmd_stop
    ;;
  restart)
    cmd_stop
    exec "$0" start "$@"
    ;;
  status)
    cmd_status
    ;;
  logs)
    mkdir -p "$RUN_DIR"
    touch "$LOGFILE"
    exec tail -n 100 -f "$LOGFILE"
    ;;
  install-cli)
    cmd_install_cli
    ;;
  -h|--help|help)
    sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
    ;;
  *)
    echo "Unknown command: $ACTION (use: start | fg | stop | restart | status | logs | install-cli)" >&2
    exit 2
    ;;
esac
