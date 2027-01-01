#!/usr/bin/env bash
set -euo pipefail

# scripts/test-link.sh — Isolated end-to-end tests for scripts/link.sh.
#
# Exercises all 5 install states (fresh, cli-only, stopped, incompatible, working),
# repeats, shll gridd profile vs verified Grid+gmux artifacts, interrupted downloads,
# artifact/checksum/release failures, supported & unsupported platforms, and gmux
# pin drift against configs/gmux/pinned-version.env.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
link_script="$repo_root/scripts/link.sh"
gmux_pin="$repo_root/configs/gmux/pinned-version.env"
link_gate="$repo_root/configs/pages/link-gate.env"

work_root="$(mktemp -d "${TMPDIR:-/tmp}/test-link.XXXXXXXX")"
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
    fail "$label: expected output to contain '$needle', got:\n$haystack"
  fi
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# Build a minimal PATH with standard POSIX utilities only (never picking up real host grid/shll/xk).
base_path="/usr/bin:/bin"
for extra in /usr/local/bin; do
  if [[ -d "$extra" ]]; then
    # Only add standard dirs if they don't contain real grid/gridd/shll.
    if [[ ! -x "$extra/grid" && ! -x "$extra/gridd" && ! -x "$extra/shll" ]]; then
      base_path="$base_path:$extra"
    fi
  fi
done

# ── Helper: build a stand-in `grid` + `gridd` pair ──────────────────────────
make_standin_grid() {
  local out_dir="$1"
  local ver="$2"
  local gridd_ver="${3:-$ver}"
  local capabilities="${4:-full}" # full | no-supervise | no-hosts-link
  mkdir -p "$out_dir"

  cat >"$out_dir/grid" <<EOF
#!/bin/sh
# STANDIN_GRID_SENTINEL=${ver}
set -eu
LOG_FILE="\${STANDIN_LOG:-/dev/null}"
STATE_FILE="\${STANDIN_STATE:-}"
REG_FILE="\${STANDIN_REGISTERED:-}"
printf 'grid %s\n' "\$*" >> "\$LOG_FILE"

case "\${1:-}" in
  --version)
    printf 'grid version v%s\n' "$ver"
    exit 0
    ;;
  daemon)
    if [ "\${2:-}" = "supervise" ]; then
      if [ "$capabilities" = "no-supervise" ]; then
        printf 'unknown command "supervise"\n' >&2
        exit 1
      fi
      case "\${3:-}" in
        --help|-h)
          printf 'Manage OS supervision for headless gridd\n'
          exit 0
          ;;
        on)
          if [ -n "\$REG_FILE" ]; then printf 'true\n' > "\$REG_FILE"; fi
          for arg in "\$@"; do
            if [ "\$arg" = "--now" ] && [ -n "\$STATE_FILE" ]; then
              printf 'healthy\n' > "\$STATE_FILE"
            fi
          done
          printf 'Supervision on: gridd.service\n'
          exit 0
          ;;
        start)
          if [ -n "\$STATE_FILE" ]; then printf 'healthy\n' > "\$STATE_FILE"; fi
          printf 'Supervision start: gridd.service\n'
          exit 0
          ;;
        status)
          cur="both_down"
          if [ -n "\$STATE_FILE" ] && [ -f "\$STATE_FILE" ]; then
            cur="\$(cat "\$STATE_FILE")"
          fi
          reg="false"
          if [ -n "\$REG_FILE" ] && [ -f "\$REG_FILE" ]; then
            reg="\$(cat "\$REG_FILE")"
          fi
          healthy="false"
          running="false"
          hint=""
          case "\$cur" in
            healthy)
              healthy="true"
              running="true"
              ;;
            store_incompatible)
              hint="Move state.db aside as a backup or upgrade Grid"
              ;;
            store_corrupt)
              hint="Move corrupt state.db aside as a backup"
              ;;
          esac
          printf '{"ok":true,"result":{"classification":"%s","recovery_hint":"%s","server":{"running":%s,"http_healthy":%s,"supervisor_supported":true,"supervisor":{"registered":%s,"stale":false}}}}\n' \
            "\$cur" "\$hint" "\$running" "\$healthy" "\$reg"
          exit 0
          ;;
      esac
    fi
    ;;
  hosts)
    if [ "\${2:-}" = "link" ]; then
      if [ "$capabilities" = "no-hosts-link" ]; then
        printf 'unknown command "link"\n' >&2
        exit 1
      fi
      case "\${3:-}" in
        --help|-h)
          printf 'Link this host to a peer\n'
          exit 0
          ;;
      esac
      shift 2
      printf 'https://standin-target.tail1234.ts.net\n'
      exit 0
    fi
    ;;
esac
printf 'unexpected grid invocation: %s\n' "\$*" >&2
exit 1
EOF
  chmod 0755 "$out_dir/grid"

  if [[ "$gridd_ver" != "none" ]]; then
    cat >"$out_dir/gridd" <<EOF
#!/bin/sh
if [ "\${1:-}" = "--version" ]; then
  printf 'gridd version v%s\n' "$gridd_ver"
  exit 0
fi
exit 0
EOF
    chmod 0755 "$out_dir/gridd"
  fi
}

make_standin_gmux() {
  local out_dir="$1"
  local ver="$2"
  mkdir -p "$out_dir"
  cat >"$out_dir/gmux" <<EOF
#!/bin/sh
printf 'gmux version v%s\n' "$ver"
EOF
  cat >"$out_dir/gmuxd" <<EOF
#!/bin/sh
printf 'gmuxd version v%s\n' "$ver"
EOF
  chmod 0755 "$out_dir/gmux" "$out_dir/gmuxd"
}

make_fake_uname() {
  local bin_dir="$1" os_val="$2" arch_val="$3"
  mkdir -p "$bin_dir"
  cat >"$bin_dir/uname" <<EOF
#!/bin/sh
case "\${1:-}" in
  -s) printf '%s\n' "$os_val" ;;
  -m) printf '%s\n' "$arch_val" ;;
  *)  printf '%s %s\n' "$os_val" "$arch_val" ;;
esac
EOF
  chmod 0755 "$bin_dir/uname"
}

# ── Test 1: Pinned gmux & min Grid version match repo configs ──────────────
echo "test 1: gmux pin and min Grid version match repo configs"
# shellcheck disable=SC1090
source "$gmux_pin"
# shellcheck disable=SC1090
source "$link_gate"
assert_contains "$(cat "$link_script")" "GRID_LINK_DEFAULT_MIN_VERSION=\"$LINK_MIN_RELEASE_VERSION\"" "min version pin"
assert_contains "$(cat "$link_script")" "GRID_LINK_DEFAULT_GMUX_VERSION=\"$GMUX_VERSION\"" "gmux version pin"
assert_contains "$(cat "$link_script")" "GRID_LINK_DEFAULT_GMUX_SHA256_DARWIN_AMD64=\"$SHA256_DARWIN_AMD64\"" "gmux darwin/amd64 sha"
assert_contains "$(cat "$link_script")" "GRID_LINK_DEFAULT_GMUX_SHA256_DARWIN_ARM64=\"$SHA256_DARWIN_ARM64\"" "gmux darwin/arm64 sha"
assert_contains "$(cat "$link_script")" "GRID_LINK_DEFAULT_GMUX_SHA256_LINUX_AMD64=\"$SHA256_LINUX_AMD64\"" "gmux linux/amd64 sha"
assert_contains "$(cat "$link_script")" "GRID_LINK_DEFAULT_GMUX_SHA256_LINUX_ARM64=\"$SHA256_LINUX_ARM64\"" "gmux linux/arm64 sha"

# ── Test 2: Usage, --help, and missing <source> ─────────────────────────────
echo "test 2: argument validation and --help"
help_out="$(sh "$link_script" --help)"
assert_contains "$help_out" "curl -fsSL https://grid.hexokit.com/link | sh -s -- <source>" "--help contract"

rc=0
err_out="$(sh "$link_script" 2>&1)" || rc=$?
[[ "$rc" -eq 2 ]] || fail "missing arg exit=$rc, want 2"
assert_contains "$err_out" "missing required <source>" "missing arg error"

rc=0
err_out="$(sh "$link_script" --one-way 2>&1)" || rc=$?
[[ "$rc" -eq 2 ]] || fail "flag-only exit=$rc, want 2"
assert_contains "$err_out" "missing required <source>" "flag-only error"

# ── Set up local fixture HTTP server for release artifacts ──────────────────
srv_root="$work_root/http"
mkdir -p "$srv_root/grid/v0.2.0" "$srv_root/grid/v0.2.0-missing-gridd" "$srv_root/gmux/v${GMUX_VERSION}" "$srv_root/api"

# Build stand-in Grid v0.2.0 archives for all 4 supported platforms.
stage_grid="$work_root/stage-grid"
make_standin_grid "$stage_grid" "0.2.0" "0.2.0" "full"
mkdir -p "$stage_grid/code-bridge"
printf 'fake-vsix\n' > "$stage_grid/code-bridge/grid-code-bridge.vsix"
printf '0.2.0\n' > "$stage_grid/code-bridge/VERSION"

: > "$srv_root/grid/v0.2.0/checksums.txt"
for pair in "linux amd64" "linux arm64" "darwin amd64" "darwin arm64"; do
  read -r os arch <<<"$pair"
  tar_name="grid-0.2.0-${os}-${arch}.tar.gz"
  tar -czf "$srv_root/grid/v0.2.0/$tar_name" -C "$stage_grid" grid gridd code-bridge/grid-code-bridge.vsix code-bridge/VERSION
  printf '%s  %s\n' "$(sha256_file "$srv_root/grid/v0.2.0/$tar_name")" "$tar_name" >> "$srv_root/grid/v0.2.0/checksums.txt"
done

# Build a corrupt/truncated tarball and a missing-gridd tarball.
printf 'not-a-valid-gzip-truncated' > "$srv_root/grid/v0.2.0/truncated.tar.gz"
mkdir -p "$work_root/stage-no-gridd"
cp "$stage_grid/grid" "$work_root/stage-no-gridd/grid"
tar -czf "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-amd64.tar.gz" -C "$work_root/stage-no-gridd" grid
printf '%s  %s\n' "$(sha256_file "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-amd64.tar.gz")" "grid-0.2.0-linux-amd64.tar.gz" \
  > "$srv_root/grid/v0.2.0-missing-gridd/checksums.txt"
cp "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-amd64.tar.gz" "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-arm64.tar.gz"
printf '%s  %s\n' "$(sha256_file "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-arm64.tar.gz")" "grid-0.2.0-linux-arm64.tar.gz" \
  >> "$srv_root/grid/v0.2.0-missing-gridd/checksums.txt"
cp "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-amd64.tar.gz" "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-darwin-amd64.tar.gz"
printf '%s  %s\n' "$(sha256_file "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-darwin-amd64.tar.gz")" "grid-0.2.0-darwin-amd64.tar.gz" \
  >> "$srv_root/grid/v0.2.0-missing-gridd/checksums.txt"
cp "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-linux-amd64.tar.gz" "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-darwin-arm64.tar.gz"
printf '%s  %s\n' "$(sha256_file "$srv_root/grid/v0.2.0-missing-gridd/grid-0.2.0-darwin-arm64.tar.gz")" "grid-0.2.0-darwin-arm64.tar.gz" \
  >> "$srv_root/grid/v0.2.0-missing-gridd/checksums.txt"

# Build stand-in gmux tarballs for all 4 platforms.
stage_gmux="$work_root/stage-gmux"
make_standin_gmux "$stage_gmux" "$GMUX_VERSION"
for pair in "linux amd64" "linux arm64" "darwin amd64" "darwin arm64"; do
  read -r os arch <<<"$pair"
  tar -czf "$srv_root/gmux/v${GMUX_VERSION}/gmux-${GMUX_VERSION}-${os}-${arch}.tar.gz" -C "$stage_gmux" gmux gmuxd
done
gmux_fixture_sha="$(sha256_file "$srv_root/gmux/v${GMUX_VERSION}/gmux-${GMUX_VERSION}-linux-amd64.tar.gz")"

# API responses.
printf '{"tag_name": "v0.2.0"}\n' > "$srv_root/api/latest.json"
printf '{"tag_name": "v0.2.0-rc1"}\n' > "$srv_root/api/prerelease.json"
cp "$link_script" "$srv_root/link"

# Start local HTTP server on an ephemeral loopback port.
port_file="$work_root/http.port"
python3 - "$srv_root" "$port_file" <<'PY' &
import functools, http.server, os, sys
root, port_file = sys.argv[1], sys.argv[2]
handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=root)
class QuietHandler(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **kw):
        super().__init__(*a, directory=root, **kw)
    def log_message(self, *a):
        pass
httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), QuietHandler)
with open(port_file, "w") as f:
    f.write(str(httpd.server_address[1]))
httpd.serve_forever()
PY
server_pid=$!
for _ in $(seq 1 50); do
  [[ -s "$port_file" ]] && break
  sleep 0.05
done
[[ -s "$port_file" ]] || fail "local fixture HTTP server failed to start"
port="$(cat "$port_file")"
base_http="http://127.0.0.1:${port}"

# ── Test 3: Fresh install via verified Grid + gmux artifacts (piped via curl | sh)
echo "test 3: fresh install via verified artifacts over local HTTP /link"
t3="$work_root/t3"
mkdir -p "$t3/home" "$t3/xdg"
out="$(
  env -i HOME="$t3/home" XDG_DATA_HOME="$t3/xdg" PATH="$base_path" \
    STANDIN_LOG="$t3/grid.log" STANDIN_STATE="$t3/state" STANDIN_REGISTERED="$t3/reg" \
    GRID_LINK_RELEASE_API_URL="$base_http/api/latest.json" \
    GRID_LINK_RELEASE_BASE_URL="$base_http/grid" \
    GRID_LINK_GMUX_RELEASE_BASE_URL="$base_http/gmux" \
    GRID_LINK_GMUX_SHA256="$gmux_fixture_sha" \
    sh -c "curl -fsSL '$base_http/link' | sh -s -- grid-mac.tail1234.ts.net" 2>"$t3/stderr"
)"
[[ "$out" == "https://standin-target.tail1234.ts.net" ]] || fail "t3 stdout=$out"
assert_contains "$(cat "$t3/stderr")" "detected fresh install" "t3 fresh detection"
[[ -x "$t3/xdg/grid/bin/grid" && -x "$t3/xdg/grid/bin/gridd" ]] || fail "t3 grid/gridd missing"
[[ -x "$t3/xdg/grid/bin/gmux" && -x "$t3/xdg/grid/bin/gmuxd" ]] || fail "t3 gmux/gmuxd missing"
[[ -f "$t3/xdg/grid/code-bridge/grid-code-bridge.vsix" ]] || fail "t3 code-bridge vsix missing"
assert_contains "$(cat "$t3/grid.log")" "grid daemon supervise on --now" "t3 supervision"
assert_contains "$(cat "$t3/grid.log")" "grid hosts link grid-mac.tail1234.ts.net" "t3 hosts link delegation"
# Fresh artifact install also persists the install bin dir in the temp HOME login profile (idempotently).
if ! grep -Fq "$t3/xdg/grid/bin" "$t3/home/.zprofile" "$t3/home/.bash_profile" "$t3/home/.profile" "$t3/home/.config/fish/conf.d/grid.fish" 2>/dev/null; then
  fail "t3 fresh artifact install did not add $t3/xdg/grid/bin to login profile in $t3/home"
fi

# ── Test 4: Repeats on working install (idempotent, no reinstall, no restart) ─
echo "test 4: repeat runs detect working install with zero reinstalls or restarts"
: > "$t3/grid.log"
out2="$(
  env -i HOME="$t3/home" XDG_DATA_HOME="$t3/xdg" PATH="$base_path" \
    STANDIN_LOG="$t3/grid.log" STANDIN_STATE="$t3/state" STANDIN_REGISTERED="$t3/reg" \
    GRID_LINK_RELEASE_API_URL="http://127.0.0.1:1/unreachable" \
    sh "$link_script" grid-mac.tail1234.ts.net 2>"$t3/stderr2"
)"
[[ "$out2" == "https://standin-target.tail1234.ts.net" ]] || fail "t4 stdout=$out2"
assert_contains "$(cat "$t3/stderr2")" "detected working Grid installation" "t4 working detection"
if grep -q "daemon supervise on\|daemon supervise start\|daemon supervise restart" "$t3/grid.log"; then
  fail "t4 working repeat unexpectedly restarted or re-enabled supervision:\n$(cat "$t3/grid.log")"
fi
assert_contains "$(cat "$t3/grid.log")" "grid hosts link grid-mac.tail1234.ts.net" "t4 hosts link delegation"

# ── Test 5: Fresh install via shll gridd profile (no HexoKit dependency) ────
echo "test 5: fresh install via shll install gridd profile"
t5="$work_root/t5"
mkdir -p "$t5/home" "$t5/xdg/shll/bin"
cat >"$t5/xdg/shll/bin/shll" <<EOF
#!/bin/sh
set -eu
printf 'shll %s\n' "\$*" >> "$t5/shll.log"
if [ "\${1:-}" = "install" ] && [ "\${2:-}" = "--help" ]; then
  printf '  shll install gridd          headless Grid server\n'
  exit 0
fi
if [ "\${1:-}" = "install" ] && [ "\${2:-}" = "gridd" ]; then
  cp "$stage_grid/grid" "$t5/xdg/shll/bin/grid"
  cp "$stage_grid/gridd" "$t5/xdg/shll/bin/gridd"
  chmod 0755 "$t5/xdg/shll/bin/grid" "$t5/xdg/shll/bin/gridd"
  exit 0
fi
exit 1
EOF
chmod 0755 "$t5/xdg/shll/bin/shll"
out5="$(
  env -i HOME="$t5/home" XDG_DATA_HOME="$t5/xdg" PATH="$t5/xdg/shll/bin:$base_path" \
    STANDIN_LOG="$t5/grid.log" STANDIN_STATE="$t5/state" STANDIN_REGISTERED="$t5/reg" \
    sh "$link_script" https://grid-mac.tail1234.ts.net --one-way 2>"$t5/stderr"
)"
[[ "$out5" == "https://standin-target.tail1234.ts.net" ]] || fail "t5 stdout=$out5"
assert_contains "$(cat "$t5/shll.log")" "shll install gridd --no-shell-setup --no-agent-setup" "t5 shll gridd profile"
assert_contains "$(cat "$t5/grid.log")" "grid daemon supervise on --now" "t5 supervision"
assert_contains "$(cat "$t5/grid.log")" "grid hosts link https://grid-mac.tail1234.ts.net --one-way" "t5 flag forwarding"

# ── Test 6: CLI-only install adds matching gridd without overwriting grid ───
echo "test 6: cli-only install adds matching gridd + gmux without overwriting CLI"
t6="$work_root/t6"
mkdir -p "$t6/home" "$t6/xdg" "$t6/userbin"
make_standin_grid "$t6/userbin" "0.2.0" "none" "full"
printf '# PRESERVED_EXISTING_CLI_MARKER\n' >> "$t6/userbin/grid"
out6="$(
  env -i HOME="$t6/home" XDG_DATA_HOME="$t6/xdg" PATH="$t6/userbin:$base_path" \
    STANDIN_LOG="$t6/grid.log" STANDIN_STATE="$t6/state" STANDIN_REGISTERED="$t6/reg" \
    GRID_LINK_RELEASE_BASE_URL="$base_http/grid" \
    GRID_LINK_GMUX_RELEASE_BASE_URL="$base_http/gmux" \
    GRID_LINK_GMUX_SHA256="$gmux_fixture_sha" \
    sh "$link_script" grid-mac.tail1234.ts.net 2>"$t6/stderr"
)"
[[ "$out6" == "https://standin-target.tail1234.ts.net" ]] || fail "t6 stdout=$out6"
assert_contains "$(cat "$t6/stderr")" "detected CLI-only install" "t6 cli-only detection"
[[ -x "$t6/userbin/gridd" && -x "$t6/userbin/gmux" && -x "$t6/userbin/gmuxd" ]] || fail "t6 gridd/gmux missing"
grep -q "PRESERVED_EXISTING_CLI_MARKER" "$t6/userbin/grid" || fail "t6 overwrote existing grid CLI"
assert_contains "$(cat "$t6/grid.log")" "grid daemon supervise on --now" "t6 supervision"
assert_contains "$(cat "$t6/grid.log")" "grid hosts link grid-mac.tail1234.ts.net" "t6 hosts link"

# ── Test 7: Stopped installs (registered -> start; unregistered -> on --now) ─
echo "test 7: stopped installs start supervision without reinstalling"
t7a="$work_root/t7a"
mkdir -p "$t7a/home" "$t7a/xdg" "$t7a/bin"
make_standin_grid "$t7a/bin" "0.2.0" "0.2.0" "full"
printf 'both_down\n' > "$t7a/state"
printf 'true\n' > "$t7a/reg"
env -i HOME="$t7a/home" XDG_DATA_HOME="$t7a/xdg" PATH="$t7a/bin:$base_path" \
  STANDIN_LOG="$t7a/grid.log" STANDIN_STATE="$t7a/state" STANDIN_REGISTERED="$t7a/reg" \
  sh "$link_script" grid-mac.tail1234.ts.net >/dev/null 2>"$t7a/stderr"
assert_contains "$(cat "$t7a/stderr")" "detected stopped Grid server" "t7a stopped detection"
assert_contains "$(cat "$t7a/grid.log")" "grid daemon supervise start" "t7a start registered supervisor"
assert_contains "$(cat "$t7a/grid.log")" "grid hosts link grid-mac.tail1234.ts.net" "t7a hosts link"

t7b="$work_root/t7b"
mkdir -p "$t7b/home" "$t7b/xdg" "$t7b/bin"
make_standin_grid "$t7b/bin" "0.2.0" "0.2.0" "full"
printf 'idle\n' > "$t7b/state"
printf 'false\n' > "$t7b/reg"
env -i HOME="$t7b/home" XDG_DATA_HOME="$t7b/xdg" PATH="$t7b/bin:$base_path" \
  STANDIN_LOG="$t7b/grid.log" STANDIN_STATE="$t7b/state" STANDIN_REGISTERED="$t7b/reg" \
  sh "$link_script" grid-mac.tail1234.ts.net >/dev/null 2>"$t7b/stderr"
assert_contains "$(cat "$t7b/grid.log")" "grid daemon supervise on --now" "t7b enable unregistered supervisor"
assert_contains "$(cat "$t7b/grid.log")" "grid hosts link grid-mac.tail1234.ts.net" "t7b hosts link"

# ── Test 8: Incompatible installs fail closed with zero destructive upgrades ─
echo "test 8: incompatible installs fail closed without destructive upgrades"
run_incompat_case() {
  local name="$1" bin_dir="$2" expect="$3"
  shift 3
  local log_f="$bin_dir/grid.log"
  local rc=0
  local err=""
  err="$(env -i HOME="$bin_dir/home" XDG_DATA_HOME="$bin_dir/xdg" PATH="$bin_dir:$base_path" \
    STANDIN_LOG="$log_f" "$@" sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
  [[ "$rc" -ne 0 ]] || fail "incompat/$name unexpectedly succeeded"
  assert_contains "$err" "detected incompatible Grid installation" "incompat/$name label"
  assert_contains "$err" "$expect" "incompat/$name detail"
  if [[ -f "$log_f" ]] && grep -v -- "--help" "$log_f" | grep -q "hosts link\|supervise on\|supervise start"; then
    fail "incompat/$name invoked mutating command:\n$(cat "$log_f")"
  fi
}

t8a="$work_root/t8a"; mkdir -p "$t8a/home" "$t8a/xdg"
make_standin_grid "$t8a" "0.1.0" "0.1.0" "no-supervise"
run_incompat_case "no-supervise" "$t8a" "does not support 'grid daemon supervise'"

t8b="$work_root/t8b"; mkdir -p "$t8b/home" "$t8b/xdg"
make_standin_grid "$t8b" "0.1.0" "0.1.0" "no-hosts-link"
run_incompat_case "no-hosts-link" "$t8b" "does not support 'grid hosts link'"

t8c="$work_root/t8c"; mkdir -p "$t8c/home" "$t8c/xdg"
make_standin_grid "$t8c" "0.2.0" "0.1.8" "full"
run_incompat_case "version-skew" "$t8c" "version mismatch between grid"

t8d="$work_root/t8d"; mkdir -p "$t8d/home" "$t8d/xdg"
make_standin_grid "$t8d" "0.1.8" "0.1.8" "full"
run_incompat_case "below-default-min-version" "$t8d" "older than required minimum v${LINK_MIN_RELEASE_VERSION}"
run_incompat_case "below-min-version" "$t8d" "older than required minimum" GRID_LINK_MIN_VERSION=0.2.0

t8e="$work_root/t8e"; mkdir -p "$t8e/home" "$t8e/xdg"
make_standin_grid "$t8e" "0.2.0" "0.2.0" "full"
printf 'store_incompatible\n' > "$t8e/state"
run_incompat_case "store-incompatible" "$t8e" "store_incompatible" STANDIN_STATE="$t8e/state"

t8f="$work_root/t8f"; mkdir -p "$t8f/home" "$t8f/xdg"
make_standin_grid "$t8f" "0.2.0" "0.2.0" "full"
printf 'store_corrupt\n' > "$t8f/state"
run_incompat_case "store-corrupt" "$t8f" "store_corrupt" STANDIN_STATE="$t8f/state"

t8g="$work_root/t8g"; mkdir -p "$t8g/home" "$t8g/xdg"
make_standin_grid "$t8g" "0.2.0" "0.2.0" "full"
rm -f "$t8g/grid"
run_incompat_case "orphan-gridd" "$t8g" "without a matching grid CLI"

# ── Test 9: Interrupted downloads (truncated script & truncated tarball) ────
echo "test 9: interrupted downloads execute zero commands and leave zero partials"
total_bytes="$(wc -c < "$link_script" | tr -d ' ')"
for pct in 25 50 90; do
  cut_bytes=$(( total_bytes * pct / 100 ))
  t9="$work_root/t9-$pct"
  mkdir -p "$t9/home" "$t9/xdg"
  rc=0
  head -c "$cut_bytes" "$link_script" | env -i HOME="$t9/home" XDG_DATA_HOME="$t9/xdg" PATH="$base_path" \
    STANDIN_LOG="$t9/should-not-exist.log" \
    sh -s -- grid-mac.tail1234.ts.net >/dev/null 2>&1 || rc=$?
  [[ "$rc" -ne 0 ]] || fail "truncated script ($pct%) unexpectedly exited 0"
  [[ ! -e "$t9/should-not-exist.log" ]] || fail "truncated script ($pct%) executed commands"
  [[ ! -e "$t9/xdg/grid" ]] || fail "truncated script ($pct%) created install dir"
done
# Also truncate everything except the final `main "$@"` line:
t9last="$work_root/t9-last"
mkdir -p "$t9last/home" "$t9last/xdg"
sed '$d' "$link_script" | env -i HOME="$t9last/home" XDG_DATA_HOME="$t9last/xdg" PATH="$base_path" \
  sh -s -- grid-mac.tail1234.ts.net >/dev/null 2>&1
[[ ! -e "$t9last/xdg/grid" ]] || fail "script without final main call created files"

# Truncated/corrupt tarball download leaves zero partial files in install dir:
mkdir -p "$srv_root/grid-corrupt/v0.2.0"
for pair in "linux amd64" "linux arm64" "darwin amd64" "darwin arm64"; do
  read -r os arch <<<"$pair"
  tar_name="grid-0.2.0-${os}-${arch}.tar.gz"
  cp "$srv_root/grid/v0.2.0/truncated.tar.gz" "$srv_root/grid-corrupt/v0.2.0/$tar_name"
  printf '%s  %s\n' "$(sha256_file "$srv_root/grid-corrupt/v0.2.0/$tar_name")" "$tar_name" >> "$srv_root/grid-corrupt/v0.2.0/checksums.txt"
done
t9tar="$work_root/t9-tar"
mkdir -p "$t9tar/home" "$t9tar/xdg"
rc=0
err="$(env -i HOME="$t9tar/home" XDG_DATA_HOME="$t9tar/xdg" PATH="$base_path" \
  GRID_LINK_VERSION="0.2.0" GRID_LINK_RELEASE_BASE_URL="$base_http/grid-corrupt" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "truncated tarball succeeded"
assert_contains "$err" "failed to extract" "truncated tarball extract failure"
[[ ! -e "$t9tar/xdg/grid" ]] || fail "truncated tarball left partial files"

# ── Test 10: Artifact failures & no stable release ──────────────────────────
echo "test 10: artifact checksum, missing binary, HTTP 404, and no stable release fail closed"
# 10a: Bad Grid checksum
mkdir -p "$srv_root/grid-badsha/v0.2.0"
cp "$srv_root/grid/v0.2.0/grid-0.2.0-linux-amd64.tar.gz" "$srv_root/grid-badsha/v0.2.0/"
cp "$srv_root/grid/v0.2.0/grid-0.2.0-linux-arm64.tar.gz" "$srv_root/grid-badsha/v0.2.0/"
cp "$srv_root/grid/v0.2.0/grid-0.2.0-darwin-amd64.tar.gz" "$srv_root/grid-badsha/v0.2.0/"
cp "$srv_root/grid/v0.2.0/grid-0.2.0-darwin-arm64.tar.gz" "$srv_root/grid-badsha/v0.2.0/"
cat >"$srv_root/grid-badsha/v0.2.0/checksums.txt" <<'EOF'
0000000000000000000000000000000000000000000000000000000000000000  grid-0.2.0-linux-amd64.tar.gz
0000000000000000000000000000000000000000000000000000000000000000  grid-0.2.0-linux-arm64.tar.gz
0000000000000000000000000000000000000000000000000000000000000000  grid-0.2.0-darwin-amd64.tar.gz
0000000000000000000000000000000000000000000000000000000000000000  grid-0.2.0-darwin-arm64.tar.gz
EOF
t10a="$work_root/t10a"; mkdir -p "$t10a/home" "$t10a/xdg"
rc=0
err="$(env -i HOME="$t10a/home" XDG_DATA_HOME="$t10a/xdg" PATH="$base_path" \
  GRID_LINK_VERSION="0.2.0" GRID_LINK_RELEASE_BASE_URL="$base_http/grid-badsha" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "10a bad Grid sha succeeded"
assert_contains "$err" "SHA256 mismatch" "10a bad Grid sha"
[[ ! -e "$t10a/xdg/grid" ]] || fail "10a installed files despite bad checksum"

# 10b: Bad gmux checksum
t10b="$work_root/t10b"; mkdir -p "$t10b/home" "$t10b/xdg"
rc=0
err="$(env -i HOME="$t10b/home" XDG_DATA_HOME="$t10b/xdg" PATH="$base_path" \
  GRID_LINK_VERSION="0.2.0" GRID_LINK_RELEASE_BASE_URL="$base_http/grid" \
  GRID_LINK_GMUX_RELEASE_BASE_URL="$base_http/gmux" \
  GRID_LINK_GMUX_SHA256="ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "10b bad gmux sha succeeded"
assert_contains "$err" "SHA256 mismatch" "10b bad gmux sha"
[[ ! -e "$t10b/xdg/grid/bin/gmuxd" ]] || fail "10b installed gmuxd despite bad checksum"

# 10c: Tarball missing gridd
mkdir -p "$srv_root/grid-nogridd/v0.2.0"
cp "$srv_root/grid/v0.2.0-missing-gridd/"* "$srv_root/grid-nogridd/v0.2.0/"
t10c="$work_root/t10c"; mkdir -p "$t10c/home" "$t10c/xdg"
rc=0
err="$(env -i HOME="$t10c/home" XDG_DATA_HOME="$t10c/xdg" PATH="$base_path" \
  GRID_LINK_VERSION="0.2.0" GRID_LINK_RELEASE_BASE_URL="$base_http/grid-nogridd" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "10c missing gridd succeeded"
assert_contains "$err" "missing required grid or gridd binary" "10c missing gridd"
[[ ! -e "$t10c/xdg/grid" ]] || fail "10c installed partial files"

# 10d: HTTP 404 on release download
t10d="$work_root/t10d"; mkdir -p "$t10d/home" "$t10d/xdg"
rc=0
err="$(env -i HOME="$t10d/home" XDG_DATA_HOME="$t10d/xdg" PATH="$base_path" \
  GRID_LINK_VERSION="9.9.9" GRID_LINK_RELEASE_BASE_URL="$base_http/grid" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "10d HTTP 404 succeeded"
assert_contains "$err" "failed to download checksums" "10d HTTP 404"

# 10e: No stable release (API 404 and prerelease-only tag)
t10e="$work_root/t10e"; mkdir -p "$t10e/home" "$t10e/xdg"
rc=0
err="$(env -i HOME="$t10e/home" XDG_DATA_HOME="$t10e/xdg" PATH="$base_path" \
  GRID_LINK_RELEASE_API_URL="$base_http/api/does-not-exist.json" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "10e API 404 succeeded"
assert_contains "$err" "no stable Grid release" "10e API 404"

rc=0
err="$(env -i HOME="$t10e/home" XDG_DATA_HOME="$t10e/xdg" PATH="$base_path" \
  GRID_LINK_RELEASE_API_URL="$base_http/api/prerelease.json" \
  sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
[[ "$rc" -ne 0 ]] || fail "10e prerelease tag succeeded"
assert_contains "$err" "no stable Grid release tag found" "10e prerelease rejected"

# ── Test 11: Supported & unsupported platforms ──────────────────────────────
echo "test 11: supported platforms (linux/darwin x amd64/arm64) & unsupported fail closed"
for spec in "Linux x86_64 linux amd64" "Linux aarch64 linux arm64" "Darwin x86_64 darwin amd64" "Darwin arm64 darwin arm64"; do
  read -r uname_s uname_m want_os want_arch <<<"$spec"
  tp="$work_root/plat-${want_os}-${want_arch}"
  mkdir -p "$tp/home" "$tp/xdg" "$tp/fakebin"
  make_fake_uname "$tp/fakebin" "$uname_s" "$uname_m"
  plat_gmux_sha="$(sha256_file "$srv_root/gmux/v${GMUX_VERSION}/gmux-${GMUX_VERSION}-${want_os}-${want_arch}.tar.gz")"
  env -i HOME="$tp/home" XDG_DATA_HOME="$tp/xdg" PATH="$tp/fakebin:$base_path" \
    STANDIN_LOG="$tp/grid.log" STANDIN_STATE="$tp/state" STANDIN_REGISTERED="$tp/reg" \
    GRID_LINK_VERSION="0.2.0" \
    GRID_LINK_RELEASE_BASE_URL="$base_http/grid" \
    GRID_LINK_GMUX_RELEASE_BASE_URL="$base_http/gmux" \
    GRID_LINK_GMUX_SHA256="$plat_gmux_sha" \
    sh "$link_script" grid-mac.tail1234.ts.net >/dev/null 2>"$tp/stderr"
  assert_contains "$(cat "$tp/stderr")" "(${want_os}/${want_arch})" "platform ${want_os}/${want_arch}"
  [[ -x "$tp/xdg/grid/bin/grid" && -x "$tp/xdg/grid/bin/gridd" ]] || fail "platform ${want_os}/${want_arch} install failed"
done

for bad in "FreeBSD x86_64 unsupported operating system" "MINGW64_NT-10.0 x86_64 unsupported operating system" "Linux armv7l unsupported CPU architecture" "Linux i686 unsupported CPU architecture"; do
  read -r uname_s uname_m want_msg <<<"$bad"
  tp="$work_root/bad-${uname_s}-${uname_m}"
  mkdir -p "$tp/home" "$tp/xdg" "$tp/fakebin"
  make_fake_uname "$tp/fakebin" "$uname_s" "$uname_m"
  rc=0
  err="$(env -i HOME="$tp/home" XDG_DATA_HOME="$tp/xdg" PATH="$tp/fakebin:$base_path" \
    sh "$link_script" grid-mac.tail1234.ts.net 2>&1)" || rc=$?
  [[ "$rc" -ne 0 ]] || fail "unsupported platform $uname_s/$uname_m succeeded"
  assert_contains "$err" "$want_msg" "unsupported $uname_s/$uname_m"
  [[ ! -e "$tp/xdg/grid" ]] || fail "unsupported platform created files"
done

echo "PASS: all scripts/link.sh tests passed"
