#!/usr/bin/env bash
set -euo pipefail

# scripts/test-stage-pages.sh — Isolated tests for Grid Pages staging,
# activation gating, rollback, no-stable-release, script-only changes, and
# HTTP serving of /, /link, /release/, and legacy announcement URLs.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
stage_script="$repo_root/scripts/stage-pages.sh"
link_script="$repo_root/scripts/link.sh"

work_root="$(mktemp -d "${TMPDIR:-/tmp}/test-stage-pages.XXXXXXXX")"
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

# Build cmd/whats-new once so every staging case runs in milliseconds.
whats_new_bin="$work_root/whats-new"
(cd "$repo_root/app/backend" && go build -o "$whats_new_bin" ./cmd/whats-new)

# ── Test 1: Repo default gate (configs/pages/link-gate.env) ────────────────
echo "test 1: default repo gate refuses /link on v0.1.8 and activates exact /link on current release without --force-link"
out1_old="$work_root/site1-old"
gh1_old="$work_root/gh1-old.out"
"$stage_script" \
  --output "$out1_old" \
  --release-tag "v0.1.8" \
  --whats-new-bin "$whats_new_bin" \
  --github-output "$gh1_old" >/dev/null 2>&1
[[ -f "$out1_old/index.html" ]] || fail "t1-old missing reserved /index.html"
[[ -f "$out1_old/release/index.html" && -f "$out1_old/release/index.json" ]] || fail "t1-old missing /release/"
[[ -f "$out1_old/index.json" && -f "$out1_old/welcome/index.html" && -f "$out1_old/_shared/banner.css" ]] || fail "t1-old missing legacy URLs"
[[ ! -e "$out1_old/link" ]] || fail "t1-old default gate unexpectedly published /link for v0.1.8 (< 0.1.9)"
assert_contains "$(cat "$gh1_old")" "publish=true" "t1-old publish output"
assert_contains "$(cat "$gh1_old")" "link_published=false" "t1-old link_published output"

# Normal staging without --force-link against the first verified compatible release v0.1.9:
out1="$work_root/site1"
gh1="$work_root/gh1.out"
"$stage_script" \
  --output "$out1" \
  --release-tag "v0.1.9" \
  --whats-new-bin "$whats_new_bin" \
  --github-output "$gh1" >/dev/null 2>&1
[[ -f "$out1/index.html" ]] || fail "t1 missing reserved /index.html"
[[ -f "$out1/release/index.html" && -f "$out1/release/index.json" ]] || fail "t1 missing /release/"
[[ -f "$out1/index.json" && -f "$out1/welcome/index.html" && -f "$out1/_shared/banner.css" ]] || fail "t1 missing legacy URLs"
cmp -s "$link_script" "$out1/link" || fail "t1 normal staging /link bytes differ from scripts/link.sh"
cmp -s "$out1/release/index.json" "$out1/index.json" || fail "t1 legacy /index.json differs from /release/index.json"
assert_contains "$(cat "$gh1")" "publish=true" "t1 publish output"
assert_contains "$(cat "$gh1")" "link_published=true" "t1 link_published output"

# When full git tags are present (e.g. non-shallow checkout), also verify default tag discovery without --release-tag:
if "$repo_root/scripts/latest-release-tag.sh" >/dev/null 2>&1; then
  out1_auto="$work_root/site1-auto"
  gh1_auto="$work_root/gh1-auto.out"
  "$stage_script" \
    --output "$out1_auto" \
    --whats-new-bin "$whats_new_bin" \
    --github-output "$gh1_auto" >/dev/null 2>&1
  cmp -s "$link_script" "$out1_auto/link" || fail "t1-auto /link bytes differ from scripts/link.sh"
  assert_contains "$(cat "$gh1_auto")" "link_published=true" "t1-auto link_published output"
fi

# ── Test 2: Enabled gate refuses activation against incompatible release ────
echo "test 2: enabled gate refuses /link when latest release < LINK_MIN_RELEASE_VERSION"
gate2="$work_root/gate2.env"
cat >"$gate2" <<'EOF'
LINK_PUBLISH_ENABLED=true
LINK_MIN_RELEASE_VERSION=0.2.0
EOF
out2="$work_root/site2"
gh2="$work_root/gh2.out"
"$stage_script" \
  --output "$out2" \
  --gate-file "$gate2" \
  --release-tag "v0.1.8" \
  --whats-new-bin "$whats_new_bin" \
  --github-output "$gh2" >/dev/null 2>&1
[[ ! -e "$out2/link" ]] || fail "t2 activated /link against incompatible v0.1.8"
[[ -f "$out2/release/index.json" && -f "$out2/index.json" ]] || fail "t2 broke notes"
assert_contains "$(cat "$gh2")" "publish=true" "t2 publish output"
assert_contains "$(cat "$gh2")" "link_published=false" "t2 link_published output"

# ── Test 3: Enabled gate with missing LINK_MIN_RELEASE_VERSION fails closed ─
echo "test 3: enabled gate without LINK_MIN_RELEASE_VERSION fails closed"
gate3="$work_root/gate3.env"
cat >"$gate3" <<'EOF'
LINK_PUBLISH_ENABLED=true
LINK_MIN_RELEASE_VERSION=
EOF
rc=0
err3="$("$stage_script" --output "$work_root/site3" --gate-file "$gate3" --release-tag "v0.2.0" --whats-new-bin "$whats_new_bin" 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "t3 empty min version unexpectedly succeeded"
assert_contains "$err3" "requires a valid MAJOR.MINOR.PATCH" "t3 error message"
[[ ! -e "$work_root/site3" ]] || fail "t3 created site despite invalid gate"

# ── Test 4: Enabled gate activates /link on compatible release + rollback ───
echo "test 4: compatible release activates exact /link bytes; rollback removes /link cleanly"
out4="$work_root/site4"
gh4="$work_root/gh4.out"
"$stage_script" \
  --output "$out4" \
  --gate-file "$gate2" \
  --release-tag "v0.2.0" \
  --whats-new-bin "$whats_new_bin" \
  --github-output "$gh4" >/dev/null 2>&1
cmp -s "$link_script" "$out4/link" || fail "t4 /link bytes differ from scripts/link.sh"
assert_contains "$(cat "$gh4")" "link_published=true" "t4 link_published output"

# Rollback: flip LINK_PUBLISH_ENABLED=false
gate4_rb="$work_root/gate4-rb.env"
cat >"$gate4_rb" <<'EOF'
LINK_PUBLISH_ENABLED=false
LINK_MIN_RELEASE_VERSION=0.2.0
EOF
out4_rb="$work_root/site4-rb"
"$stage_script" \
  --output "$out4_rb" \
  --gate-file "$gate4_rb" \
  --release-tag "v0.2.0" \
  --whats-new-bin "$whats_new_bin" >/dev/null 2>&1
[[ ! -e "$out4_rb/link" ]] || fail "t4 rollback left /link behind"
[[ -f "$out4_rb/release/index.json" && -f "$out4_rb/index.json" ]] || fail "t4 rollback broke notes"

# ── Test 5: No stable release tag (closed gate skips; --force-link stages / + /link)
echo "test 5: no stable release tag skips live deploy and stages / + /link independently with --force-link"
out5a="$work_root/site5a"
gh5a="$work_root/gh5a.out"
"$stage_script" \
  --output "$out5a" \
  --gate-file "$gate2" \
  --no-release-tag \
  --whats-new-bin "$whats_new_bin" \
  --github-output "$gh5a" >/dev/null 2>&1
[[ ! -e "$out5a" ]] || fail "t5a should skip output when no release tag exists"
assert_contains "$(cat "$gh5a")" "publish=false" "t5a publish=false"
assert_contains "$(cat "$gh5a")" "link_published=false" "t5a link_published=false"

out5b="$work_root/site5b"
gh5b="$work_root/gh5b.out"
"$stage_script" \
  --output "$out5b" \
  --no-release-tag \
  --force-link \
  --whats-new-bin "$whats_new_bin" \
  --github-output "$gh5b" >/dev/null 2>&1
[[ -f "$out5b/index.html" ]] || fail "t5b missing reserved /index.html"
cmp -s "$link_script" "$out5b/link" || fail "t5b /link bytes differ from scripts/link.sh"
[[ ! -e "$out5b/release" && ! -e "$out5b/index.json" ]] || fail "t5b unexpectedly generated notes without release tag"
assert_contains "$(cat "$gh5b")" "publish=true" "t5b publish=true"
assert_contains "$(cat "$gh5b")" "link_published=true" "t5b link_published=true"

# ── Test 6: Script-only change updates /link bytes with unchanged notes ─────
echo "test 6: script-only change updates /link bytes while preserving /release/ notes"
script_v2="$work_root/link-v2.sh"
cp "$link_script" "$script_v2"
printf '# script-only-revision-2\n' >> "$script_v2"
out6="$work_root/site6"
"$stage_script" \
  --output "$out6" \
  --gate-file "$gate2" \
  --link-script "$script_v2" \
  --release-tag "v0.2.0" \
  --whats-new-bin "$whats_new_bin" >/dev/null 2>&1
cmp -s "$script_v2" "$out6/link" || fail "t6 /link did not reflect script-only change"
! cmp -s "$out4/link" "$out6/link" || fail "t6 /link should differ from prior script version"
# Compare post IDs between out4 and out6 (ignoring generated_at timestamp):
python3 - "$out4/release/index.json" "$out6/release/index.json" <<'PY'
import json, sys
a = json.load(open(sys.argv[1]))["posts"]
b = json.load(open(sys.argv[2]))["posts"]
assert a == b, f"posts changed on script-only rebuild: {a} != {b}"
PY

# ── Test 7: Inspect locally served _site over HTTP (old & new clients + /link)
echo "test 7: local HTTP inspection of /, /link, /release/, and legacy announcement URLs"
port_file="$work_root/serve.port"
python3 - "$out4" "$port_file" <<'PY' &
import http.server, sys
root, port_file = sys.argv[1], sys.argv[2]
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **kw):
        super().__init__(*a, directory=root, **kw)
    def log_message(self, *a):
        pass
httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), H)
open(port_file, "w").write(str(httpd.server_address[1]))
httpd.serve_forever()
PY
server_pid=$!
for _ in $(seq 1 50); do
  [[ -s "$port_file" ]] && break
  sleep 0.05
done
[[ -s "$port_file" ]] || fail "t7 HTTP server failed to start"
port="$(cat "$port_file")"
origin="http://127.0.0.1:${port}"

# Reserved root /
root_body="$(curl -fsSL "$origin/")"
assert_contains "$root_body" "<title>Grid</title>" "t7 GET /"
assert_contains "$root_body" 'href="release/"' "t7 GET / links to release/"

# Exact bytes at /link
curl -fsSL "$origin/link" -o "$work_root/fetched-link"
cmp -s "$link_script" "$work_root/fetched-link" || fail "t7 GET /link bytes differ from scripts/link.sh"

# New announcement client (/release/)
new_archive="$(curl -fsSL "$origin/release/")"
assert_contains "$new_archive" "What's new in Grid" "t7 GET /release/"
new_feed="$(curl -fsSL "$origin/release/index.json")"
assert_contains "$new_feed" '"id": "welcome"' "t7 GET /release/index.json"
new_welcome="$(curl -fsSL "$origin/release/welcome/")"
assert_contains "$new_welcome" "../_shared/banner.css" "t7 GET /release/welcome/"
curl -fsSL "$origin/release/_shared/banner.css" >/dev/null
curl -fsSL "$origin/release/_shared/banner.js" >/dev/null

# Old announcement client (legacy root URLs)
old_feed="$(curl -fsSL "$origin/index.json")"
[[ "$old_feed" == "$new_feed" ]] || fail "t7 legacy /index.json differs from /release/index.json"
old_welcome="$(curl -fsSL "$origin/welcome/")"
[[ "$old_welcome" == "$new_welcome" ]] || fail "t7 legacy /welcome/ differs from /release/welcome/"
curl -fsSL "$origin/_shared/banner.css" >/dev/null
curl -fsSL "$origin/_shared/banner.js" >/dev/null

# Pipe the locally served /link into sh --help to prove raw executability over HTTP
served_help="$(curl -fsSL "$origin/link" | sh -s -- --help)"
assert_contains "$served_help" "curl -fsSL https://grid.hexokit.com/link | sh -s -- <source>" "t7 served /link --help"

echo "PASS: all scripts/stage-pages.sh tests passed"
