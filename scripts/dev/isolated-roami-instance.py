#!/usr/bin/env python3
"""Bind development commands to a private Roami instance."""

import fcntl
import os
import signal
import sqlite3
import subprocess
import sys
import tempfile
import time
from pathlib import Path


def stop_term_hosts(root):
    db_path = root / "session-host.db"
    if not db_path.exists():
        return
    try:
        conn = sqlite3.connect(str(db_path))
        rows = conn.execute("SELECT pid FROM host_registry WHERE pid > 0").fetchall()
        conn.close()
    except sqlite3.Error:
        return
    root_str = str(root)
    targets = []
    for (host_pid,) in rows:
        cmdline = ""
        proc_cmd = Path("/proc") / str(host_pid) / "cmdline"
        if proc_cmd.exists():
            try:
                cmdline = proc_cmd.read_bytes().decode("utf-8", errors="ignore")
            except OSError:
                continue
        else:
            res = subprocess.run(
                ["ps", "-p", str(host_pid), "-o", "args="],
                check=False,
                capture_output=True,
                text=True,
                timeout=5,
            )
            if res.returncode != 0:
                continue
            cmdline = res.stdout
        if ("roami-term" not in cmdline and "roami-sessiond" not in cmdline) or root_str not in cmdline:
            continue
        targets.append(host_pid)
    # First SIGTERM enters draining; a second SIGTERM triggers immediate host.Shutdown().
    for host_pid in targets:
        try:
            os.kill(host_pid, signal.SIGTERM)
        except ProcessLookupError:
            pass
    if targets:
        time.sleep(0.1)
        for host_pid in targets:
            try:
                os.kill(host_pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
        deadline = time.monotonic() + 3.5
        remaining = set(targets)
        while remaining and time.monotonic() < deadline:
            for host_pid in list(remaining):
                try:
                    os.kill(host_pid, 0)
                except ProcessLookupError:
                    remaining.discard(host_pid)
            if remaining:
                time.sleep(0.1)
        for host_pid in remaining:
            try:
                os.kill(host_pid, signal.SIGKILL)
            except ProcessLookupError:
                pass


def main():
    if len(sys.argv) < 3:
        raise ValueError(
            "Usage: isolated-roami.sh <instance-directory> <command...|--stop>"
        )
    requested = Path(sys.argv[1]).absolute()
    if requested.is_symlink():
        raise ValueError("Instance directory must not be a symlink")
    root = requested.resolve()
    production = Path.home() / ".roami"
    if (
        root in (Path("/"), Path.home(), Path(tempfile.gettempdir()))
        or root == production
        or production in root.parents
    ):
        raise ValueError("Use a dedicated test directory outside the production home")
    root.mkdir(parents=True, exist_ok=True, mode=0o700)
    if root.stat().st_uid != os.getuid():
        raise ValueError("Instance directory belongs to another user")
    root.chmod(0o700)
    if (root / "tmux-instance.json").exists():
        raise ValueError("An older test instance already owns this directory")
    stopping = sys.argv[2:] == ["--stop"]
    verifying = sys.argv[2:] == ["--verify"]
    env = dict(os.environ)
    for prefix in ("ROAMI", "ROAM", "TTMUX"):
        for suffix in ("HOME", "DATA", "CONFIG", "DATABASE_DIR", "BACKUP_DIR"):
            env.pop(prefix + "_" + suffix, None)
    for key in ("TMUX", "TMUX_PANE", "TMUX_TMPDIR", "TMUX_BIN", "TTMUX_BIN", "ROAMI_ISOLATED_TMUX"):
        env.pop(key, None)
    env.update(
        ROAMI_HOME=str(root),
        ROAMI_DATA=str(root),
        ROAMI_CONFIG=str(root / "config.yaml"),
        ROAMI_DATABASE_DIR=str(root / "database"),
        ROAMI_BACKUP_DIR=str(root / "backups"),
    )
    marker = root / "native-instance"
    with (root / "native-instance.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if marker.is_symlink():
            raise ValueError("Native instance marker must not be a symlink")
        if marker.exists():
            if marker.read_text() != str(root):
                raise ValueError("Native instance marker does not match this directory")
        elif stopping or verifying:
            raise ValueError("No recorded native test instance")
        else:
            marker.write_text(str(root))
            marker.chmod(0o600)
        if stopping:
            stop_term_hosts(root)
            print("Stopped recorded native test instance: " + str(root))
            return
        if verifying:
            print("Verified recorded native test instance: " + str(root))
            return
    os.execvpe(sys.argv[2], sys.argv[2:], env)


if __name__ == "__main__":
    try:
        main()
    except (
        OSError,
        ValueError,
        KeyError,
        RuntimeError,
        subprocess.SubprocessError,
    ) as error:
        print("isolated-roami: " + str(error), file=sys.stderr)
        sys.exit(1)
