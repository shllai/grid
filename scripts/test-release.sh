#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
test_root="$(mktemp -d)"
trap 'rm -rf -- "$test_root"' EXIT
mkdir -p "$test_root"/{scripts,bin,without-go,app,docs/whats-new}
cp "$repo_root/scripts/release.sh" "$test_root/scripts/"
ln -s "$repo_root/app/backend" "$test_root/app/backend"
cp -R "$repo_root/docs/whats-new/_shared" "$test_root/docs/whats-new/"
export RELEASE_TEST_ROOT="$test_root"
export PATH="$test_root/bin:$PATH"

# All release git operations stay in this fixture, including the simulated tag and push.
cat > "$test_root/bin/git" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1" == "-C" && "$2" == "$RELEASE_TEST_ROOT"* ]]
shift 2
case "$1" in
  rev-parse) echo "$RELEASE_TEST_ROOT" ;;
  status)
    if [[ -n "${RELEASE_TEST_DIRTY:-}" ]]; then
      echo " M README.md"
    fi
    ;;
  branch) printf '%s\n' "${RELEASE_TEST_BRANCH-main}" ;;
  tag)
    if [[ "$2" == "-l" ]]; then
      pattern="${3:-}"
      if [[ "${RELEASE_TEST_TAGS+set}" == "set" ]]; then
        tags="$RELEASE_TEST_TAGS"
      else
        tags="$(
          echo v4.1.0-grid.3
          echo v0.2.4
          # Emit enough tags to exceed the pipe buffer and catch SIGPIPE (exit 141).
          for ((i = 1000; i >= 1; i--)); do
            echo "v0.0.$i"
          done
        )"
      fi
      while IFS= read -r t; do
        [[ -z "$t" ]] && continue
        # shellcheck disable=SC2053
        if [[ -z "$pattern" || "$t" == $pattern ]]; then
          echo "$t"
        fi
      done <<< "$tags"
    else
      echo "$*" >> "$RELEASE_TEST_ROOT/git-calls"
    fi
    ;;
  push) echo "$*" >> "$RELEASE_TEST_ROOT/git-calls" ;;
  *) exit 1 ;;
esac
STUB
cat > "$test_root/without-go/go" <<'STUB'
#!/usr/bin/env bash
echo "go called" >> "$RELEASE_TEST_ROOT/go-calls"
echo "go unavailable" >&2
exit 127
STUB
chmod +x "$test_root/bin/git" "$test_root/without-go/go"

fail() {
  echo "$*" >&2
  exit 1
}

run_case() {
  local bump="$1" version="$2" warning="$3" output warnings
  : > "$test_root/git-calls"
  output="$("$test_root/scripts/release.sh" "$bump" 2>&1)" || fail "$bump release failed: $output"
  warnings="$(sed -n '/^warning:/p' <<< "$output")"
  [[ "$warnings" == "$warning" ]] || fail "$bump release expected warning '${warning}', got: $output"
  [[ "$(cat "$test_root/git-calls")" == "$(printf 'tag v%s\npush origin v%s' "$version" "$version")" ]] ||
    fail "$bump release did not tag and push v$version (got: $(cat "$test_root/git-calls"))"
  echo "Verified $bump release v$version${warning:+ with warning}"
}

run_fail() {
  local expected_substr="$1"
  shift
  : > "$test_root/git-calls"
  local output status=0
  output="$("$test_root/scripts/release.sh" "$@" 2>&1)" || status=$?
  [[ "$status" -ne 0 ]] || fail "expected release.sh $* to fail, but it succeeded: $output"
  [[ "$output" == *"$expected_substr"* ]] || fail "expected failure containing '$expected_substr', got: $output"
  [[ "$output" != *"release-grid"* ]] || fail "unexpected retired release-grid reference in: $output"
  [[ ! -s "$test_root/git-calls" ]] || fail "failed release.sh $* should not tag or push"
  echo "Verified refusal ($*): $expected_substr"
}

write_post() {
  local id="$1"
  local post_dir="$test_root/docs/whats-new/$id"
  mkdir -p "$post_dir"
  cat > "$post_dir/index.html" <<HTML
<!doctype html><html><head>
<title>Test post</title>
<meta name="description" content="A teaser">
<meta name="robots" content="noindex">
<link rel="stylesheet" href="../_shared/banner.css">
<script src="../_shared/banner.js" defer></script>
</head><body></body></html>
HTML
}

# 1. First tag v0.1.0 independent of inherited version (empty repo and prerelease-only tags).
RELEASE_TEST_TAGS="" run_case patch 0.1.0 ""
RELEASE_TEST_TAGS="" run_case minor 0.1.0 "warning: no what's-new post for 0.1 (docs/whats-new/0.1/). Releasing anyway."
RELEASE_TEST_TAGS="" run_case major 1.0.0 "warning: no what's-new post for 1.0 (docs/whats-new/1.0/). Releasing anyway."
RELEASE_TEST_TAGS=$'v4.1.0-grid.3\nv4.0.0-rc1' run_case patch 0.1.0 ""

# 2. Subsequent stable bumps starting from v0.1.0.
RELEASE_TEST_TAGS=$'v0.1.0' run_case patch 0.1.1 ""
RELEASE_TEST_TAGS=$'v0.1.0' run_case minor 0.2.0 "warning: no what's-new post for 0.2 (docs/whats-new/0.2/). Releasing anyway."
RELEASE_TEST_TAGS=$'v0.1.0' run_case major 1.0.0 "warning: no what's-new post for 1.0 (docs/whats-new/1.0/). Releasing anyway."

# 3. What's-new reminder behavior and large tag list (SIGPIPE guard).
minor_warning="warning: no what's-new post for 0.3 (docs/whats-new/0.3/). Releasing anyway."
major_warning="warning: no what's-new post for 1.0 (docs/whats-new/1.0/). Releasing anyway."
check_warning="warning: could not check for a what's-new post for 0.3 (docs/whats-new/0.3/). Releasing anyway."

run_case minor 0.3.0 "$minor_warning"
run_case major 1.0.0 "$major_warning"
write_post 0.3
write_post 1.0
run_case minor 0.3.0 ""
run_case major 1.0.0 ""

write_post 0.2
PATH="$test_root/without-go:$PATH" run_case patch 0.2.5 ""
[[ ! -e "$test_root/go-calls" ]] || fail "patch release called the post checker"
PATH="$test_root/without-go:$PATH" run_case minor 0.3.0 "$check_warning"
[[ -s "$test_root/go-calls" ]] || fail "minor release did not exercise the unavailable checker"

# Non-stable prerelease tags above a stable tag are ignored.
RELEASE_TEST_TAGS=$'v0.3.0-rc.1\nv0.2.0' run_case patch 0.2.1 ""

# 4. Refusals without pushing: wrong branches, detached HEAD, dirty working tree.
RELEASE_TEST_BRANCH=grid run_fail "must run from branch 'main'" patch
RELEASE_TEST_BRANCH=plan-shl-140 run_fail "must run from branch 'main'" patch
RELEASE_TEST_BRANCH="" run_fail "detached HEAD" patch
RELEASE_TEST_DIRTY=1 run_fail "Working tree not clean" patch
