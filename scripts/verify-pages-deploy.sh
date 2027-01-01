#!/usr/bin/env bash
set -euo pipefail

# scripts/verify-pages-deploy.sh — Post-deployment verifier for Grid Pages.
#
# Verifies the live public Grid Pages endpoints after GitHub Pages deployment,
# with bounded retries for CDN propagation:
#   - /link: HTTP 200 and exact byte equality with scripts/link.sh (when enabled),
#            or HTTP 404 (when disabled / rolled back)
#   - /: HTTP 200
#   - /release/: HTTP 200
#   - /release/index.json: HTTP 200 and valid What's New JSON feed
#   - /index.json: HTTP 200 and exact parity with /release/index.json
#
# Records deployment URL and verification results (including to
# $GITHUB_STEP_SUMMARY when running in GitHub Actions) and prints the rollback
# procedure promptly on failure.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

base_url="https://grid.hexokit.com"
deployment_url=""
link_script="$repo_root/scripts/link.sh"
expect_link="true"
check_notes="true"
max_attempts=18
retry_delay=10
connect_timeout=10
max_time=20

usage() {
  cat >&2 <<'EOF'
Usage: scripts/verify-pages-deploy.sh [options]

Options:
  --base-url <url>           Public Grid Pages origin (default: https://grid.hexokit.com)
  --deployment-url <url>     Recorded Pages deployment URL (optional; defaults to --base-url)
  --link-script <path>       Expected scripts/link.sh path (default: scripts/link.sh)
  --expect-link <true|false> Whether /link must return 200 + exact bytes (true) or 404 (false)
  --check-notes <true|false> Whether to verify /release/, /release/index.json, /index.json (default: true)
  --max-attempts <N>         Bounded CDN propagation retry attempts (default: 18)
  --retry-delay <seconds>    Delay between retries in seconds (default: 10)
  --connect-timeout <sec>    curl connect timeout in seconds (default: 10)
  --max-time <sec>           curl total timeout per request in seconds (default: 20)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --base-url) base_url="$2"; shift 2 ;;
    --deployment-url) deployment_url="$2"; shift 2 ;;
    --link-script) link_script="$2"; shift 2 ;;
    --expect-link) expect_link="$2"; shift 2 ;;
    --check-notes) check_notes="$2"; shift 2 ;;
    --max-attempts) max_attempts="$2"; shift 2 ;;
    --retry-delay) retry_delay="$2"; shift 2 ;;
    --connect-timeout) connect_timeout="$2"; shift 2 ;;
    --max-time) max_time="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "verify-pages-deploy: unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

base_url="${base_url%/}"
if [[ -z "$deployment_url" ]]; then
  deployment_url="${base_url}/"
fi

if [[ "$expect_link" != "true" && "$expect_link" != "false" ]]; then
  echo "verify-pages-deploy: --expect-link must be 'true' or 'false' (got '$expect_link')" >&2
  exit 2
fi
if [[ "$check_notes" != "true" && "$check_notes" != "false" ]]; then
  echo "verify-pages-deploy: --check-notes must be 'true' or 'false' (got '$check_notes')" >&2
  exit 2
fi
if [[ ! "$max_attempts" =~ ^[1-9][0-9]*$ ]]; then
  echo "verify-pages-deploy: --max-attempts must be a positive integer (got '$max_attempts')" >&2
  exit 2
fi
if [[ "$expect_link" == "true" && ! -f "$link_script" ]]; then
  echo "verify-pages-deploy: expected link script not found: $link_script" >&2
  exit 1
fi

tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/verify-pages-deploy.XXXXXXXX")"
trap 'rm -rf -- "$tmp_dir"' EXIT

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

fetch_endpoint() {
  local url="$1" out_file="$2"
  local code
  code="$(curl -sS -L \
    --connect-timeout "$connect_timeout" \
    --max-time "$max_time" \
    -H 'Cache-Control: no-cache' \
    -H 'Pragma: no-cache' \
    -o "$out_file" \
    -w '%{http_code}' \
    "$url" 2>/dev/null || printf '000')"
  printf '%s\n' "$code"
}

validate_feed_json() {
  local path="$1"
  python3 - "$path" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    doc = json.load(f)
if not isinstance(doc, dict) or not isinstance(doc.get("posts"), list):
    sys.exit(1)
PY
}

print_rollback_guidance() {
  cat >&2 <<'EOF'

Rollback path (disables /link without disturbing /release/ or legacy /index.json):
  1. Set LINK_PUBLISH_ENABLED=false in configs/pages/link-gate.env
     (or `git revert` the enabling commit on main).
  2. Push to main (or trigger .github/workflows/pages.yml via workflow_dispatch).
  3. Confirm https://grid.hexokit.com/link returns HTTP 404 while
     /release/, /release/index.json, and /index.json return HTTP 200.
EOF
}

write_step_summary() {
  local status="$1" attempt="$2" detail="$3" link_info="$4"
  if [[ -z "${GITHUB_STEP_SUMMARY:-}" ]]; then
    return 0
  fi
  {
    echo "### Grid Pages Post-Deployment Verification (${status})"
    echo ""
    echo "| Field | Value |"
    echo "|---|---|"
    echo "| Deployment URL | ${deployment_url} |"
    echo "| Public Origin | ${base_url} |"
    echo "| Commit | ${GITHUB_SHA:-local} |"
    echo "| Expect \`/link\` | \`${expect_link}\` |"
    echo "| Attempts | ${attempt}/${max_attempts} |"
    echo "| \`/link\` Check | ${link_info} |"
    echo "| Notes Check | \`check_notes=${check_notes}\` (\`/release/\`, \`/release/index.json\`, \`/index.json\`) |"
    if [[ -n "$detail" ]]; then
      echo "| Result | ${detail} |"
    fi
    if [[ "$status" != "PASS" ]]; then
      echo ""
      echo "**Rollback path:** set \`LINK_PUBLISH_ENABLED=false\` in \`configs/pages/link-gate.env\` (or revert the enabling commit on \`main\`) and let \`.github/workflows/pages.yml\` redeploy."
    fi
    echo ""
  } >> "$GITHUB_STEP_SUMMARY"
}

last_error=""
link_summary=""

verify_once() {
  local root_body="$tmp_dir/root.html"
  local link_body="$tmp_dir/link.sh"
  local rel_body="$tmp_dir/release.html"
  local rel_feed="$tmp_dir/release-index.json"
  local legacy_feed="$tmp_dir/legacy-index.json"
  local code

  # 1. Reserved Grid root /
  code="$(fetch_endpoint "${base_url}/" "$root_body")"
  if [[ "$code" != "200" ]]; then
    last_error="GET ${base_url}/ returned HTTP ${code} (want 200)"
    return 1
  fi

  # 2. /link endpoint (enabled -> HTTP 200 + exact byte match; disabled -> HTTP 404)
  code="$(fetch_endpoint "${base_url}/link" "$link_body")"
  if [[ "$expect_link" == "true" ]]; then
    if [[ "$code" != "200" ]]; then
      last_error="GET ${base_url}/link returned HTTP ${code} (want 200)"
      return 1
    fi
    if ! cmp -s "$link_script" "$link_body"; then
      local want_sha got_sha want_bytes got_bytes
      want_sha="$(sha256_file "$link_script")"
      got_sha="$(sha256_file "$link_body")"
      want_bytes="$(wc -c < "$link_script" | tr -d ' ')"
      got_bytes="$(wc -c < "$link_body" | tr -d ' ')"
      last_error="GET ${base_url}/link bytes differ from ${link_script} (got ${got_bytes}B sha256=${got_sha}, want ${want_bytes}B sha256=${want_sha})"
      return 1
    fi
    local help_out
    if ! help_out="$(sh -s -- --help < "$link_body" 2>&1)" \
      || [[ "$help_out" != *"curl -fsSL https://grid.hexokit.com/link | sh -s -- <source>"* ]]; then
      last_error="GET ${base_url}/link failed raw POSIX sh --help sanity check"
      return 1
    fi
    local verified_sha verified_bytes
    verified_sha="$(sha256_file "$link_body")"
    verified_bytes="$(wc -c < "$link_body" | tr -d ' ')"
    link_summary="HTTP 200, byte-identical (${verified_bytes}B, sha256 \`${verified_sha}\`)"
  else
    if [[ "$code" != "404" ]]; then
      last_error="GET ${base_url}/link returned HTTP ${code} (want 404 while disabled)"
      return 1
    fi
    link_summary="HTTP 404 (disabled)"
  fi

  # 3. /release/, /release/index.json, and legacy /index.json
  if [[ "$check_notes" == "true" ]]; then
    code="$(fetch_endpoint "${base_url}/release/" "$rel_body")"
    if [[ "$code" != "200" ]]; then
      last_error="GET ${base_url}/release/ returned HTTP ${code} (want 200)"
      return 1
    fi

    code="$(fetch_endpoint "${base_url}/release/index.json" "$rel_feed")"
    if [[ "$code" != "200" ]]; then
      last_error="GET ${base_url}/release/index.json returned HTTP ${code} (want 200)"
      return 1
    fi
    if ! validate_feed_json "$rel_feed"; then
      last_error="GET ${base_url}/release/index.json is not a valid What's New JSON feed"
      return 1
    fi

    code="$(fetch_endpoint "${base_url}/index.json" "$legacy_feed")"
    if [[ "$code" != "200" ]]; then
      last_error="GET ${base_url}/index.json returned HTTP ${code} (want 200)"
      return 1
    fi
    if ! validate_feed_json "$legacy_feed"; then
      last_error="GET ${base_url}/index.json is not a valid What's New JSON feed"
      return 1
    fi
    if ! cmp -s "$rel_feed" "$legacy_feed"; then
      last_error="GET ${base_url}/index.json differs from ${base_url}/release/index.json"
      return 1
    fi
  fi

  return 0
}

echo "verify-pages-deploy: verifying ${base_url} (deployment=${deployment_url}, expect_link=${expect_link}, max_attempts=${max_attempts})" >&2
if [[ "${deployment_url%/}" != "$base_url" ]]; then
  echo "verify-pages-deploy: note: recorded deployment URL (${deployment_url}) differs from public origin (${base_url})" >&2
fi

attempt=1
while [[ "$attempt" -le "$max_attempts" ]]; do
  if verify_once; then
    echo "verify-pages-deploy: PASS on attempt ${attempt}/${max_attempts}"
    echo "  deployment_url: ${deployment_url}"
    echo "  public_origin:  ${base_url}"
    echo "  /link:          ${link_summary}"
    if [[ "$check_notes" == "true" ]]; then
      echo "  /release/:      HTTP 200"
      echo "  /release/index.json & /index.json: HTTP 200 (valid JSON, identical)"
    fi
    write_step_summary "PASS" "$attempt" "All live endpoint checks passed." "$link_summary"
    exit 0
  fi

  echo "verify-pages-deploy: attempt ${attempt}/${max_attempts} pending/failed: ${last_error}" >&2
  if [[ "$attempt" -lt "$max_attempts" ]]; then
    sleep "$retry_delay"
  fi
  attempt=$((attempt + 1))
done

echo "verify-pages-deploy: FAIL after ${max_attempts} attempts: ${last_error}" >&2
write_step_summary "FAIL" "$max_attempts" "$last_error" "${link_summary:-failed}"
print_rollback_guidance
exit 1
