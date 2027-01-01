#!/usr/bin/env bash
set -euo pipefail

# scripts/stage-pages.sh — Stage Grid's static GitHub Pages artifact.
#
# Builds:
#   /            reserved Grid root page (index.html)
#   /release/    canonical What's New archive, feed, _shared/, and posts
#   /index.json, /_shared/, /<post-id>/  legacy client compatibility mirrors
#   /link        exact static bytes of scripts/link.sh (gated by configs/pages/link-gate.env)
#
# Automatic workflow runs NEVER pass --force-link, preventing /link from
# activating until LINK_PUBLISH_ENABLED=true AND the latest stable release tag
# meets or exceeds LINK_MIN_RELEASE_VERSION.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

output_dir=""
gate_file="$repo_root/configs/pages/link-gate.env"
link_script="$repo_root/scripts/link.sh"
source_dir="$repo_root/docs/whats-new"
release_tag=""
release_tag_explicit=0
no_release_tag=0
force_link=0
upcoming=0
github_output=""
whats_new_bin=""

usage() {
  cat >&2 <<'EOF'
Usage: scripts/stage-pages.sh --output <dir> [options]

Options:
  --output <dir>         Output directory for the staged Pages artifact (required)
  --gate-file <path>     Activation gate env file (default: configs/pages/link-gate.env)
  --link-script <path>   Static POSIX sh bootstrap script (default: scripts/link.sh)
  --source <dir>         What's new source tree (default: docs/whats-new)
  --release-tag <tag>    Override latest stable release tag (vMAJOR.MINOR.PATCH)
  --no-release-tag       Treat the repo as having no stable release tag yet
  --force-link           Stage /link locally regardless of gate file (never use in CI)
  --upcoming             Include upcoming posts and templates in preview mode
  --whats-new-bin <path> Prebuilt cmd/whats-new binary (default: go run ./cmd/whats-new)
  --github-output <path> Append publish/tag/link_published outputs for GitHub Actions
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --output) output_dir="$2"; shift 2 ;;
    --gate-file) gate_file="$2"; shift 2 ;;
    --link-script) link_script="$2"; shift 2 ;;
    --source) source_dir="$2"; shift 2 ;;
    --release-tag) release_tag="$2"; release_tag_explicit=1; shift 2 ;;
    --no-release-tag) no_release_tag=1; shift ;;
    --force-link) force_link=1; shift ;;
    --upcoming) upcoming=1; shift ;;
    --whats-new-bin) whats_new_bin="$2"; shift 2 ;;
    --github-output) github_output="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "stage-pages: unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

if [[ -z "$output_dir" ]]; then
  echo "stage-pages: --output is required" >&2
  usage
  exit 2
fi

if [[ "$no_release_tag" -eq 1 && "$release_tag_explicit" -eq 1 ]]; then
  echo "stage-pages: --release-tag and --no-release-tag are mutually exclusive" >&2
  exit 2
fi

if [[ ! -f "$gate_file" ]]; then
  echo "stage-pages: activation gate file not found: $gate_file" >&2
  exit 1
fi

LINK_PUBLISH_ENABLED=""
LINK_MIN_RELEASE_VERSION=""
# shellcheck disable=SC1090
source "$gate_file"

if [[ "$LINK_PUBLISH_ENABLED" != "true" && "$LINK_PUBLISH_ENABLED" != "false" ]]; then
  echo "stage-pages: invalid LINK_PUBLISH_ENABLED='$LINK_PUBLISH_ENABLED' in $gate_file (expected true or false)" >&2
  exit 1
fi

semver_gte() {
  local a="$1" b="$2"
  local a1 a2 a3 b1 b2 b3
  IFS=. read -r a1 a2 a3 <<<"$a"
  IFS=. read -r b1 b2 b3 <<<"$b"
  if (( a1 > b1 )); then return 0; fi
  if (( a1 < b1 )); then return 1; fi
  if (( a2 > b2 )); then return 0; fi
  if (( a2 < b2 )); then return 1; fi
  (( a3 >= b3 ))
}

if [[ "$no_release_tag" -eq 1 ]]; then
  release_tag=""
elif [[ "$release_tag_explicit" -eq 0 ]]; then
  release_tag="$("$repo_root/scripts/latest-release-tag.sh" 2>/dev/null || true)"
fi

if [[ -n "$release_tag" && ! "$release_tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "stage-pages: invalid release tag '$release_tag' (expected vMAJOR.MINOR.PATCH)" >&2
  exit 1
fi

include_link="false"
if [[ "$force_link" -eq 1 ]]; then
  include_link="true"
  echo "stage-pages: --force-link set — staging /link locally for inspection." >&2
elif [[ "$LINK_PUBLISH_ENABLED" != "true" ]]; then
  echo "stage-pages: /link activation gate is closed (LINK_PUBLISH_ENABLED=false) — omitting /link." >&2
else
  min_ver="${LINK_MIN_RELEASE_VERSION#v}"
  if [[ ! "$min_ver" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "stage-pages: LINK_PUBLISH_ENABLED=true requires a valid MAJOR.MINOR.PATCH LINK_MIN_RELEASE_VERSION in $gate_file" >&2
    exit 1
  fi
  if [[ -z "$release_tag" ]]; then
    echo "stage-pages: no stable release tag found (< minimum v${min_ver}) — refusing to activate /link." >&2
  else
    cur_ver="${release_tag#v}"
    if semver_gte "$cur_ver" "$min_ver"; then
      include_link="true"
      echo "stage-pages: release ${release_tag} satisfies minimum v${min_ver} — staging /link." >&2
    else
      echo "stage-pages: release ${release_tag} is below minimum compatible v${min_ver} — refusing to activate /link." >&2
    fi
  fi
fi

notes_enabled="false"
if [[ -n "$release_tag" || "$upcoming" -eq 1 ]]; then
  notes_enabled="true"
fi

write_github_outputs() {
  local pub="$1"
  if [[ -n "$github_output" ]]; then
    {
      echo "publish=$pub"
      echo "tag=$release_tag"
      echo "link_published=$include_link"
    } >> "$github_output"
  fi
}

if [[ "$notes_enabled" != "true" && "$include_link" != "true" ]]; then
  echo "stage-pages: no stable release tag found and /link gate is closed — skipping Pages build." >&2
  write_github_outputs "false"
  exit 0
fi

# Resolve relative paths against caller's working directory before cd'ing into app/backend.
case "$output_dir" in
  /*) abs_output="$output_dir" ;;
  *)  abs_output="$PWD/$output_dir" ;;
esac
case "$source_dir" in
  /*) abs_source="$source_dir" ;;
  *)  abs_source="$PWD/$source_dir" ;;
esac
case "$link_script" in
  /*) abs_link="$link_script" ;;
  *)  abs_link="$PWD/$link_script" ;;
esac

args=(--output "$abs_output")
if [[ "$notes_enabled" == "true" ]]; then
  args+=(--source "$abs_source")
  if [[ "$upcoming" -eq 1 ]]; then
    args+=(--upcoming)
  fi
  if [[ -n "$release_tag" ]]; then
    args+=(--released-through "$release_tag")
  fi
else
  args+=(--skip-notes)
fi

if [[ "$include_link" == "true" ]]; then
  args+=(--link-script "$abs_link")
fi

if [[ -n "$whats_new_bin" ]]; then
  "$whats_new_bin" "${args[@]}"
else
  (cd "$repo_root/app/backend" && go run ./cmd/whats-new "${args[@]}")
fi

# Post-build verification invariants.
if [[ ! -f "$abs_output/index.html" ]]; then
  echo "stage-pages: verification failed — reserved /index.html missing" >&2
  exit 1
fi
if [[ "$include_link" == "true" ]]; then
  if [[ ! -f "$abs_output/link" ]] || ! cmp -s "$abs_link" "$abs_output/link"; then
    echo "stage-pages: verification failed — /link does not match exact bytes of $abs_link" >&2
    exit 1
  fi
else
  if [[ -e "$abs_output/link" ]]; then
    echo "stage-pages: verification failed — /link must be absent when gate is closed" >&2
    exit 1
  fi
fi
if [[ "$notes_enabled" == "true" ]]; then
  for required in "release/index.html" "release/index.json" "index.json"; do
    if [[ ! -f "$abs_output/$required" ]]; then
      echo "stage-pages: verification failed — missing $required" >&2
      exit 1
    fi
  done
fi

write_github_outputs "true"
echo "stage-pages: staged $abs_output (tag=${release_tag:-none}, notes=$notes_enabled, link=$include_link)" >&2
