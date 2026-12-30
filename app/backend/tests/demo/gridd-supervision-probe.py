#!/usr/bin/env python3
"""Isolated survival & server-loss vs engine-loss probe for gridd-supervision.demo."""

import json
import os
import pathlib
import signal
import subprocess
import sys
import time
import urllib.request


def wait_health(base: str) -> dict:
    for _ in range(60):
        try:
            with urllib.request.urlopen(f"{base}/api/health", timeout=0.5) as resp:
                return json.loads(resp.read())
        except Exception:
            time.sleep(0.1)
    raise RuntimeError(f"timed out waiting for {base}/api/health")


def post_json(url: str, body: dict) -> dict:
    req = urllib.request.Request(
        url,
        data=json.dumps(body).encode("utf-8"),
        headers={"Content-Type": "application/json", "X-Grid-Api-Version": "1"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=5.0) as resp:
        return json.loads(resp.read())


def get_json(url: str) -> dict:
    with urllib.request.urlopen(url, timeout=5.0) as resp:
        return json.loads(resp.read())


def run_diagnose(port: str) -> dict:
    env = dict(os.environ)
    env["GRID_HOST"] = "127.0.0.1"
    env["GRID_PORT"] = port
    out = subprocess.check_output(["grid", "daemon", "supervise", "diagnose", "--json"], env=env, text=True)
    return json.loads(out)["result"]


def start_gridd(port: str, log_path: pathlib.Path, gmux_bin: str) -> subprocess.Popen:
    env = dict(os.environ)
    env["GRID_HOST"] = "127.0.0.1"
    env["GRID_PORT"] = port
    env["GRID_DAEMON_LOG"] = str(log_path)
    if gmux_bin:
        env["PATH"] = f"{gmux_bin}:{env.get('PATH', '')}"
    return subprocess.Popen(["gridd"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def resolve_gmux_bin() -> str:
    return os.environ.get("DEMO_GMUX_DIR", "").strip()


def stop_proc(proc: subprocess.Popen | None, sig: int) -> None:
    if proc is None or proc.poll() is not None:
        return
    proc.send_signal(sig)
    try:
        proc.wait(timeout=5.0)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=2.0)


def main() -> int:
    port = os.environ["DEMO_LINEAR_PORT"]
    base = f"http://127.0.0.1:{port}"
    home = pathlib.Path(os.environ["HOME"])
    work = pathlib.Path(os.environ["PWD"])
    log_path = home / "gridd.log"

    gridd_proc = None
    gmuxd_pid = None
    gmux_bin = resolve_gmux_bin()
    try:
        # 1. Start gridd with zero workspaces.
        gridd_proc = start_gridd(port, log_path, gmux_bin)
        health = wait_health(base)
        print("zero_workspace.serverMode =", health["serverMode"], "host_id_prefix =", health["host"]["id"][:5])

        # 2. Create workspace + live terminal with foreground sleep child.
        ws_resp = post_json(f"{base}/api/grid/workspaces", {"expected_rev": 0, "slug": "demo-ws", "name": "Demo WS"})
        ws = ws_resp["workspace"]
        post_json(
            f"{base}/api/grid/workspaces/{ws['id']}/tabs",
            {
                "expected_rev": ws["rev"],
                "title": "agent",
                "surface": {
                    "kind": "terminal",
                    "terminal": {"cwd": str(work), "argv": ["/bin/sh", "-i", "-c", "sleep 30"]},
                },
            },
        )

        # Wait for live terminal with shell_pid & foreground_pid.
        term_info = None
        for _ in range(50):
            rec = get_json(f"{base}/api/grid/workspaces/{ws['id']}")
            for sfc in rec.get("surfaces", {}).values():
                t = sfc.get("terminal")
                if t and t.get("state") == "live" and t.get("shell_pid") and t.get("foreground_pid"):
                    dh = rec["daemons"][t["mux_id"]]
                    gmuxd_pid = dh["pid"]
                    term_info = (t["mux_id"], t["terminal_id"], t["incarnation"], t["shell_pid"], t["foreground_pid"])
                    break
            if term_info:
                break
            time.sleep(0.1)
        assert term_info is not None and gmuxd_pid, "terminal never became live"
        print("initial_live =", json.dumps({"gmuxd_pid": gmuxd_pid, "mux_id": term_info[0], "terminal_id": term_info[1], "incarnation": term_info[2], "shell_pid": term_info[3], "foreground_pid": term_info[4]}))

        # 3. Stop gridd (server loss only) and diagnose offline.
        stop_proc(gridd_proc, signal.SIGTERM)
        gridd_proc = None
        diag_stop = run_diagnose(port)
        eng_stop = diag_stop["engines"][0]
        t_stop = eng_stop["terminals"][0]
        same_pids = (
            eng_stop["pid"] == gmuxd_pid
            and t_stop["terminal_id"] == term_info[1]
            and t_stop["incarnation"] == term_info[2]
            and t_stop["shell_pid"] == term_info[3]
            and t_stop["foreground_pid"] == term_info[4]
        )
        print("after_server_stop.classification =", diag_stop["classification"], "unchanged_pids =", same_pids)

        # 4. Restart gridd -> healthy with identical PIDs.
        gridd_proc = start_gridd(port, log_path, gmux_bin)
        wait_health(base)
        diag_re = run_diagnose(port)
        print("after_server_restart.classification =", diag_re["classification"], "gmuxd_pid =", diag_re["engines"][0]["pid"])

        # 5. SIGKILL gmuxd (real engine loss) while gridd is running -> server_up_engine_lost.
        os.kill(gmuxd_pid, signal.SIGKILL)
        for _ in range(30):
            try:
                os.kill(gmuxd_pid, 0)
                time.sleep(0.05)
            except ProcessLookupError:
                break
        diag_lost = run_diagnose(port)
        print("after_engine_kill.classification =", diag_lost["classification"], "engine_status =", diag_lost["engines"][0]["status"])
        gmuxd_pid = None
        return 0
    finally:
        stop_proc(gridd_proc, signal.SIGTERM)
        if gmuxd_pid:
            try:
                os.kill(gmuxd_pid, signal.SIGKILL)
            except ProcessLookupError:
                pass


if __name__ == "__main__":
    raise SystemExit(main())
