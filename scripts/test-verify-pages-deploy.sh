#!/usr/bin/env bash
set -euo pipefail

# scripts/test-verify-pages-deploy.sh — Isolated tests for
# scripts/verify-pages-deploy.sh covering live activation parity, bounded CDN
# propagation retries, byte mismatch failure + rollback guidance, 404 failure,
# broken feeds, and rollback (--expect-link false) verification.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
verify_script="$repo_root/scripts/verify-pages-deploy.sh"
stage_script="$repo_root/scripts/stage-pages.sh"
link_script="$repo_root/scripts/link.sh"

work_root="$(mktemp -d "${TMPDIR:-/tmp}/test-verify-pages-deploy.XXXXXXXX")"
server_pid=""
cleanup() {
  if [[ -n "$server_pid" ]]; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  rm -rf -- "$work_root"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="$3"
  if [[ "$haystack" != *"$needle"* ]]; then
    fail "$label: expected '$needle', got:\n$haystack"
  fi
}

# Build a real staged Pages artifact WITHOUT --force-link using the repo's
# active configs/pages/link-gate.env so Test 1 exercises real staged output.
whats_new_bin="$work_root/whats-new"
(cd "$repo_root/app/backend" && go build -o "$whats_new_bin" ./cmd/whats-new)
staged_site="$work_root/staged-site"
"$stage_script" \
  --output "$staged_site" \
  --release-tag "v0.1.9" \
  --whats-new-bin "$whats_new_bin" >/dev/null 2>&1

# Start a programmable local HTTP server supporting dynamic /link modes to
# simulate CDN propagation, stale bytes, rollback 404, and broken feeds.
mode_file="$work_root/server.mode"
counter_file="$work_root/link.count"
port_file="$work_root/server.port"
printf 'ok\n' > "$mode_file"
printf '0\n' > "$counter_file"

python3 - "$staged_site" "$mode_file" "$counter_file" "$port_file" <<'PY' &
import http.server, os, sys

root, mode_file, counter_file, port_file = sys.argv[1:5]

class TestPagesHandler(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **kw):
        super().__init__(*a, directory=root, **kw)

    def log_message(self, *a):
        pass

    def _mode(self):
        with open(mode_file, "r", encoding="utf-8") as f:
            return f.read().strip()

    def _bump_link_count(self):
        with open(counter_file, "r", encoding="utf-8") as f:
            n = int(f.read().strip() or "0") + 1
        with open(counter_file, "w", encoding="utf-8") as f:
            f.write(str(n))
        return n

    def do_GET(self):
        mode = self._mode()
        if self.path == "/link":
            n = self._bump_link_count()
            if mode == "404":
                self.send_error(404, "Not Found")
                return
            if mode == "stale":
                body = b"#!/bin/sh\necho stale-version\n"
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            if mode == "cdn-propagate":
                if n == 1:
                    self.send_error(404, "CDN miss")
                    return
                if n == 2:
                    body = b"#!/bin/sh\necho stale-cdn-copy\n"
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                    return
        if mode == "bad-legacy-feed" and self.path == "/index.json":
            body = b'{"posts": []}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        super().do_GET()

httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), TestPagesHandler)
with open(port_file, "w", encoding="utf-8") as f:
    f.write(str(httpd.server_address[1]))
httpd.serve_forever()
PY
server_pid=$!
for _ in $(seq 1 50); do
  [[ -s "$port_file" ]] && break
  sleep 0.05
done
[[ -s "$port_file" ]] || fail "local HTTP server failed to start"
port="$(cat "$port_file")"
origin="http://127.0.0.1:${port}"

# ── Test 1: Immediate PASS on real staged site (without --force-link) ──────
echo "test 1: live verification passes against normal staged Pages artifact + records summary"
summary1="$work_root/summary1.md"
out1="$(
  GITHUB_STEP_SUMMARY="$summary1" GITHUB_SHA="deadbeef1234" \
  "$verify_script" \
    --base-url "$origin" \
    --deployment-url "${origin}/" \
    --link-script "$link_script" \
    --expect-link true \
    --max-attempts 2 \
    --retry-delay 0.05 2>&1
)"
assert_contains "$out1" "PASS on attempt 1/2" "t1 pass"
assert_contains "$out1" "byte-identical" "t1 byte parity"
assert_contains "$(cat "$summary1")" "Grid Pages Post-Deployment Verification (PASS)" "t1 summary"
assert_contains "$(cat "$summary1")" "${origin}/" "t1 summary deployment url"

# ── Test 2: Bounded retries handle CDN propagation (404 -> stale -> 200 ok) ─
echo "test 2: bounded retries wait out CDN propagation (404 -> stale bytes -> exact match)"
printf 'cdn-propagate\n' > "$mode_file"
printf '0\n' > "$counter_file"
out2="$(
  "$verify_script" \
    --base-url "$origin" \
    --link-script "$link_script" \
    --expect-link true \
    --max-attempts 4 \
    --retry-delay 0.05 2>&1
)"
assert_contains "$out2" "attempt 1/4 pending/failed: GET ${origin}/link returned HTTP 404" "t2 retry 1"
assert_contains "$out2" "attempt 2/4 pending/failed: GET ${origin}/link bytes differ" "t2 retry 2"
assert_contains "$out2" "PASS on attempt 3/4" "t2 pass on attempt 3"

# ── Test 3: Byte mismatch fails promptly with rollback guidance ────────────
echo "test 3: persistent byte mismatch fails after bounded retries and prints rollback path"
printf 'stale\n' > "$mode_file"
summary3="$work_root/summary3.md"
rc=0
out3="$(
  GITHUB_STEP_SUMMARY="$summary3" \
  "$verify_script" \
    --base-url "$origin" \
    --link-script "$link_script" \
    --expect-link true \
    --max-attempts 2 \
    --retry-delay 0.05 2>&1
)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "t3 stale bytes unexpectedly passed"
assert_contains "$out3" "FAIL after 2 attempts" "t3 fail banner"
assert_contains "$out3" "bytes differ" "t3 byte diff"
assert_contains "$out3" "LINK_PUBLISH_ENABLED=false" "t3 rollback guidance"
assert_contains "$(cat "$summary3")" "Grid Pages Post-Deployment Verification (FAIL)" "t3 summary fail"

# ── Test 4: Persistent HTTP 404 when enabled fails with rollback guidance ──
echo "test 4: persistent HTTP 404 when enabled fails with rollback guidance"
printf '404\n' > "$mode_file"
rc=0
out4="$(
  "$verify_script" \
    --base-url "$origin" \
    --link-script "$link_script" \
    --expect-link true \
    --max-attempts 2 \
    --retry-delay 0.05 2>&1
)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "t4 404 unexpectedly passed"
assert_contains "$out4" "returned HTTP 404 (want 200)" "t4 404 error"
assert_contains "$out4" "Rollback path" "t4 rollback guidance"

# ── Test 5: Legacy /index.json divergence fails closed ─────────────────────
echo "test 5: legacy /index.json divergence from /release/index.json fails"
printf 'bad-legacy-feed\n' > "$mode_file"
rc=0
out5="$(
  "$verify_script" \
    --base-url "$origin" \
    --link-script "$link_script" \
    --expect-link true \
    --max-attempts 1 \
    --retry-delay 0.05 2>&1
)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "t5 feed divergence unexpectedly passed"
assert_contains "$out5" "/index.json differs from" "t5 feed mismatch"

# ── Test 6: Rollback mode (--expect-link false) verifies 404 + healthy notes ─
echo "test 6: rollback verification confirms /link is 404 while /release/ and feeds remain 200"
printf '404\n' > "$mode_file"
out6a="$(
  "$verify_script" \
    --base-url "$origin" \
    --link-script "$link_script" \
    --expect-link false \
    --max-attempts 2 \
    --retry-delay 0.05 2>&1
)"
assert_contains "$out6a" "PASS on attempt 1/2" "t6a rollback pass"
assert_contains "$out6a" "HTTP 404 (disabled)" "t6a rollback status"

printf 'ok\n' > "$mode_file"
rc=0
out6b="$(
  "$verify_script" \
    --base-url "$origin" \
    --link-script "$link_script" \
    --expect-link false \
    --max-attempts 1 \
    --retry-delay 0.05 2>&1
)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "t6b rollback mode unexpectedly passed when /link returned 200"
assert_contains "$out6b" "returned HTTP 200 (want 404 while disabled)" "t6b rollback fail"

echo "PASS: all scripts/verify-pages-deploy.sh tests passed"
