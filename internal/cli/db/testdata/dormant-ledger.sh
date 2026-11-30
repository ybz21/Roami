#!/usr/bin/env bash
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../.." && pwd)"
binary="${ROAMI_BIN:?Set ROAMI_BIN to the built roami binary}"
if [[ -z "${ROAMI_DORMANT_TEST_ROOT:-}" ]]; then
    fixture="$(mktemp -d /tmp/roami-dormant%20.XXXXXX)"
    trap '"$repo/scripts/dev/isolated-roami.sh" "$fixture" --stop' EXIT
    "$repo/scripts/dev/isolated-roami.sh" "$fixture" env ROAMI_DORMANT_TEST_ROOT="$fixture" bash "$0"
    exit $?
fi

root="$ROAMI_DORMANT_TEST_ROOT"
[[ "${ROAMI_HOME:-}" == "$root" && "${ROAMI_DATABASE_DIR:-}" == "$root/database" ]]
"$repo/scripts/dev/isolated-roami.sh" "$root" --verify >/dev/null
db="$root/database/meta.db"
cutoff=2026-07-20
jget() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
query() { sqlite3 -bail -cmd '.timeout 5000' "$db" "$1"; }
prune() { "$binary" db prune dormant --before "$cutoff" "$@"; }

if prune >"$root/unmigrated.log" 2>&1; then
    echo 'FAIL: preview unexpectedly succeeded on unmigrated storage' >&2
    exit 1
fi
[[ ! -e "$db" ]]
"$binary" db migrate >/dev/null
[[ "$("$binary" db status --json | jget 'd["path"]')" == "$db" ]]
"$binary" session ls --backend tmux --json >/dev/null
mkdir "$root/old-home" "$root/current-home"
query "
INSERT INTO sessions(id,status,died_reason,died_at,tmux_epoch,home_dir)
VALUES ('old-keep','dead','host-restart','2026-07-01T00:00:00Z','epoch-01','$root/old-home'),
       ('old-stale','dead','host-restart','2026-07-01T00:00:00Z','epoch-01','$root/deleted-home'),
       ('recent','dead','host-restart','2026-07-15T00:00:00Z','epoch-02','$root/current-home');
"
dormant=$("$binary" session ls --backend tmux --json | jget 'sorted(r["name"] for r in d if r.get("state") == "dormant")')
[[ "$dormant" == "['old-keep', 'recent']" ]]
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE died_reason='host-restart'")" == 3 ]]
echo "PASS: old and current epoch discoverable; listing preserves all 3 rows"
mkdir -p "$root/agents/professional"
printf '%s\n' '{"kinds":{"codex":{"profiles":[{"id":"fixture","name":"Fixture","model":"fixture-model"}]}}}' \
    >"$root/agents/professional/provider-presets.json"
[[ "$(prune --json | jget 'sorted(c["id"] for c in d["candidates"])')" == "['old-stale']" ]]
[[ ! -e "$root/agents/executions" ]]
echo "PASS: local model configuration allowed preview before the first execution"
query "
INSERT INTO sessions(id,status,died_reason,died_at,tmux_epoch,home_dir)
VALUES ('plugin-owned','dead','host-restart','2026-07-01T00:00:00Z','epoch-01','$root/deleted-home'),
       ('managed-owned','dead','host-restart','2026-07-01T00:00:00Z','epoch-01','$root/deleted-home');
INSERT INTO plugin_sessions (session,plugin,status) VALUES ('plugin-owned','fixture','running');
"

execution="$(printf '%s' 'dormant-receipt-fixture' | sha256sum | cut -d ' ' -f 1)"
receipt_path="$root/agents/executions/$execution/receipt.json"
mkdir -p "$(dirname "$receipt_path")"
managed_receipt='{"session":"managed-owned","state":"launched"}'
printf '%s\n' "$managed_receipt" >"$receipt_path"

prune
preview="$("$binary" session db prune dormant --before "$cutoff" --json)"
[[ "$(jget 'sorted(c["id"] for c in d["candidates"])' <<<"$preview")" == "['old-stale']" ]]
confirmation="$(jget 'd["token"]' <<<"$preview")"
printf '{' >"$receipt_path"
if prune >"$root/unreadable-preview.log" 2>&1 || prune --apply "$confirmation" >"$root/unreadable-apply.log" 2>&1; then
    echo 'FAIL: prune trusted unreadable ownership' >&2
    exit 1
fi
rg -q '无法核对受管会话归属' "$root/unreadable-preview.log"
rg -q '无法核对受管会话归属' "$root/unreadable-apply.log"
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE id IN ('old-stale','managed-owned')")" == 2 ]]
printf '%s\n' "$managed_receipt" >"$receipt_path"
echo "PASS: unreadable execution ownership blocked both preview and apply"

reject_ownership() {
    local log="$1" status=0
    shift
    timeout 5 "$binary" db prune dormant --before "$cutoff" "$@" >"$root/$log.log" 2>&1 || status=$?
    [[ "$status" == 1 ]]
    rg -q '无法核对受管会话归属' "$root/$log.log"
}

mv "$root/agents" "$root/attached-agents"
mkdir "$root/offline-mount"
ln -s "$root/offline-mount" "$root/agents"
reject_ownership offline-preview
reject_ownership offline-apply --apply "$confirmation"
unlink "$root/agents"
mv "$root/attached-agents" "$root/agents"
echo "PASS: an accessible offline mount did not look like empty ownership"

mv "$receipt_path" "$root/managed-receipt.json"
mkfifo "$receipt_path"
reject_ownership fifo-apply --apply "$confirmation"
mv "$receipt_path" "$root/receipt-fifo"
ln -s "$root/receipt-fifo" "$receipt_path"
reject_ownership fifo-link-preview
unlink "$receipt_path"
mv "$root/managed-receipt.json" "$receipt_path"
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE id='old-stale'")" == 1 ]]
echo "PASS: FIFO and linked FIFO receipts were rejected without blocking"

flock -s "$root/locks/execution-receipts.lock" bash -c '
    touch "$1/publishing"
    for ((attempt=0; attempt<200; attempt++)); do
        [[ ! -e "$1/published" ]] || exit 0
        sleep 0.05
    done
    exit 1
' bash "$root" &
publisher=$!
for ((attempt=0; attempt<100; attempt++)); do
    [[ ! -e "$root/publishing" ]] || break
    sleep 0.05
done
[[ -e "$root/publishing" ]]
if prune --apply "$confirmation" >"$root/publisher-apply.log" 2>&1; then
    echo 'FAIL: prune ran while the publisher held the shared receipt lock' >&2
    exit 1
fi
rg -q '无法取得执行回执维护锁' "$root/publisher-apply.log"
touch "$root/published"
wait "$publisher"
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE id='old-stale'")" == 1 ]]
echo "PASS: receipt publication and ledger apply excluded each other"

export DORMANT_TMUX_BIN="$TMUX_BIN" DORMANT_ROAMI_BIN="$binary"
mkdir "$root/adopted-home"
printf 'storage:\n  terminal_log_max_file_mib: 1\n' >"$root/config.yaml"
cat > "$root/delayed-tmux" <<'TMUX'
#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == new-session ]]; then
    touch "$ROAMI_DORMANT_TEST_ROOT/reviving"
    for ((attempt=0; attempt<200; attempt++)); do
        [[ ! -f "$ROAMI_DORMANT_TEST_ROOT/release" ]] || break
        sleep 0.05
    done
    [[ -f "$ROAMI_DORMANT_TEST_ROOT/release" ]]
    created="$("$DORMANT_TMUX_BIN" "$@")"
    tmux_id="${created%%$'\t'*}"
    name="$("$DORMANT_TMUX_BIN" display-message -t "$tmux_id:" -p '#{session_name}')"
    "$DORMANT_ROAMI_BIN" session db set-home "$name" "$ROAMI_DORMANT_TEST_ROOT/adopted-home"
    "$DORMANT_ROAMI_BIN" session ls --backend tmux --json >/dev/null
    printf '%s\n' "$created"
    exit
fi
exec "$DORMANT_TMUX_BIN" "$@"
TMUX
chmod +x "$root/delayed-tmux"
TMUX_BIN="$root/delayed-tmux" "$binary" session db revive old-keep --json >"$root/first.json" &
first=$!
for ((attempt=0; attempt<100; attempt++)); do
    [[ ! -f "$root/reviving" ]] || break
    sleep 0.05
done
[[ -f "$root/reviving" ]]
if prune --apply "$confirmation" >"$root/blocked.log" 2>&1; then
    echo 'FAIL: prune succeeded during revival' >&2
    exit 1
fi
rg -q '无法锁定休眠台账' "$root/blocked.log"
"$binary" session db revive old-keep --json >"$root/second.json" &
second=$!
touch "$root/release"
wait "$first" "$second"
first_id="$(jget 'd["session"]' <"$root/first.json")"
[[ "$(jget 'd["session"]' <"$root/second.json")" == "$first_id" ]]
[[ "$(jget 'd["reused"]' <"$root/second.json")" == True ]]
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE restored_from='old-keep' AND created_by='revive' AND tmux_id<>''")" == 1 ]]
[[ "$(query "SELECT home_dir FROM sessions WHERE restored_from='old-keep'")" == "$root/adopted-home" ]]
[[ "$(query "SELECT initial_cwd FROM sessions WHERE restored_from='old-keep'")" == "$root/old-home" ]]
echo "PASS: revival kept the home pinned by the concurrent writer"
rmdir "$root/old-home"
[[ "$("$binary" session db revive old-keep --json | jget 'd["session"]')" == "$first_id" ]]
echo "PASS: prune blocked during recovery; concurrent and repeated recovery reused one session"

log="$root/logs/$first_id.log"
"$binary" session send "$first_id" 'head -c 1179648 /dev/zero | tr "\000" x; printf "\n%s%s\n" ROAMI_REVIVED _LOG_BOUND' >/dev/null
for ((attempt=0; attempt<200; attempt++)); do
    if [[ -s "$log.1" ]] && rg -aq '^ROAMI_REVIVED_LOG_BOUND\r?$' "$log"; then break; fi
    sleep 0.05
done
rg -aq '^ROAMI_REVIVED_LOG_BOUND\r?$' "$log"
[[ -s "$log.1" && "$(wc -c <"$log.1")" -le 1048576 && "$(wc -c <"$log")" -le 1048576 ]]
echo "PASS: revived session rotated its terminal log at the configured 1 MiB limit in the literal %20 directory"
printf 'prior terminal output\n' >"$root/logs/old-stale.log"

if prune --apply "$confirmation" >"$root/stale.log" 2>&1; then
    echo 'FAIL: stale token accepted after revival' >&2
    exit 1
fi
rg -q '请重新预览' "$root/stale.log"
confirmation="$(prune --json | jget 'd["token"]')"
cat > "$root/probe-tmux" <<'TMUX'
#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == list-sessions ]]; then
    if flock -s -n "$ROAMI_DORMANT_TEST_ROOT/locks/execution-receipts.lock" true; then
        echo 'FAIL: a publisher could enter between ownership scan and delete' >&2
        exit 1
    fi
    printf '%s\n' fenced >>"$ROAMI_DORMANT_TEST_ROOT/publisher-fenced.log"
fi
exec "$DORMANT_TMUX_BIN" "$@"
TMUX
chmod +x "$root/probe-tmux"
receipt="$(TMUX_BIN="$root/probe-tmux" prune --apply "$confirmation" --json)"
[[ "$(wc -l <"$root/publisher-fenced.log")" == 2 ]]
echo "PASS: receipt publication stayed fenced during both tmux observations"
backup="$(jget 'd["backup"]' <<<"$receipt")"
[[ "$(jget 'd["removed"]' <<<"$receipt")" == 1 ]]
[[ "$backup" == "$db".bak-* && -f "$backup" ]]
[[ "$(sqlite3 "$backup" "SELECT COUNT(*) FROM sessions WHERE id='old-stale'")" == 1 ]]
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE id IN ('old-keep','recent','plugin-owned')")" == 3 ]]
echo "PASS: plugin-owned history retained; preview, apply and backup used the literal %20 path"
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE id='managed-owned' AND COALESCE(agent_session_uuid,'')=''")" == 1 ]]
echo "PASS: legacy execution receipt protected a managed session without a provider UUID"
[[ "$(query "SELECT COUNT(*) FROM sessions WHERE id='old-stale'")" == 0 ]]
echo "PASS: fresh preview removed 1 stale ledger row, with its row in the backup"
[[ "$(<"$root/logs/old-stale.log")" == 'prior terminal output' ]]
echo "PASS: pruning the ledger preserved the old terminal log"
[[ "$(prune --apply "$confirmation" --json | jget 'd["removed"]')" == 0 ]]
echo "PASS: repeat apply removed 0 rows"
