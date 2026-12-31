#!/usr/bin/env python3
"""Isolated probe for gridd-negotiation.demo."""

import json
import os
import pathlib
import sys
import time
import urllib.error
import urllib.request


def wait_health(base: str) -> dict:
    for _ in range(60):
        try:
            with urllib.request.urlopen(f"{base}/api/health", timeout=0.5) as resp:
                return json.loads(resp.read())
        except Exception:
            time.sleep(0.1)
    raise RuntimeError(f"timed out waiting for {base}/api/health")


def post_json(url: str, body: dict, headers: dict | None = None) -> tuple[int, dict]:
    req_headers = {"Content-Type": "application/json"}
    if headers:
        req_headers.update(headers)
    req = urllib.request.Request(
        url,
        data=json.dumps(body).encode("utf-8"),
        headers=req_headers,
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=2.0) as resp:
            return resp.status, json.loads(resp.read())
    except urllib.error.HTTPError as err:
        return err.code, json.loads(err.read())


def main() -> int:
    phase = sys.argv[1]
    base = f"http://127.0.0.1:{os.environ['DEMO_LINEAR_PORT']}"
    home = pathlib.Path(os.environ["HOME"])

    health = wait_health(base)
    if phase == "gridd":
        print("gridd.serverMode =", health["serverMode"])
        print("gridd.api =", json.dumps(health["api"], sort_keys=True))
        print("gridd.capabilities =", json.dumps(health["capabilities"], sort_keys=True))
        assert health["host"]["id"].startswith("host_"), health["host"]
        (home / "gridd_host_id").write_text(health["host"]["id"])

        try:
            urllib.request.urlopen(f"{base}/", timeout=2.0)
            raise AssertionError("expected HTTP 404 on headless GET /")
        except urllib.error.HTTPError as err:
            err_body = json.loads(err.read())
            print("gridd GET / ->", err.code, err_body["code"])

        status1, created = post_json(
            f"{base}/api/grid/pages",
            {"expected_rev": 1, "title": "Alpha"},
            {"X-Grid-Api-Version": "2"},
        )
        assert status1 == 200, (status1, created)
        page_id = created["page"]["id"]
        (home / "page_id").write_text(page_id)
        print("gridd POST v2 page title =", created["page"]["title"], "rev =", created["workspace"]["rev"])

        status99, refused = post_json(
            f"{base}/api/grid/pages",
            {"expected_rev": 2, "title": "Blocked"},
            {"X-Grid-Api-Version": "99"},
        )
        print(
            "gridd POST v99 ->",
            status99,
            refused["code"],
            f"supported={refused['api']['min']}..{refused['api']['max']}",
        )

        with urllib.request.urlopen(f"{base}/api/grid/workspace", timeout=2.0) as resp:
            ws_after = json.loads(resp.read())["workspace"]
        print("gridd workspace rev after refusal =", ws_after["rev"], "pages =", len(ws_after["pages"]))
        return 0

    if phase == "serve":
        prev_host_id = (home / "gridd_host_id").read_text().strip()
        prev_page_id = (home / "page_id").read_text().strip()
        print("serve.serverMode =", health["serverMode"])
        print("serve.capabilities =", json.dumps(health["capabilities"], sort_keys=True))
        print("host.id preserved =", health["host"]["id"] == prev_host_id)

        with urllib.request.urlopen(f"{base}/api/grid/workspace", timeout=2.0) as resp:
            ws_doc = json.loads(resp.read())["workspace"]
        pg = ws_doc["pages"][prev_page_id]
        print("page preserved =", pg["id"] == prev_page_id and pg["title"] == "Alpha" and ws_doc["rev"] == 2)
        return 0

    raise ValueError(f"unknown phase {phase!r}")


if __name__ == "__main__":
    raise SystemExit(main())
