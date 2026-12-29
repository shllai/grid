#!/usr/bin/env bash
set -euo pipefail

# scripts/release.sh — Compute the next Grid release tag, create it, and push it.
#
# CI takes over from the tag push to cross-compile, package, and create
# the GitHub Release (see .github/workflows/release.yml).
#
# This script is tag-driven: it does NOT modify any tracked files
# (no VERSION file write, no commit). The git tag itself is the
# version source of truth. When no stable vMAJOR.MINOR.PATCH tag exists yet
# in the repository, the first release starts at v0.1.0 (patch/minor) or
# v1.0.0 (major), independent of any inherited history or prerelease tags.
#
# Usage: release.sh <patch|minor|major>
#   patch — initial → 0.1.0, then 0.1.0 → 0.1.1
#   minor — initial → 0.1.0, then 0.1.0 → 0.2.0
#   major — initial → 1.0.0, then 0.1.0 → 1.0.0

usage() {
  echo "Usage: release.sh <patch|minor|major>"
  echo ""
  echo "  patch — bump patch version (initial → 0.1.0, then e.g. 0.1.0 → 0.1.1)"
  echo "  minor — bump minor version (initial → 0.1.0, then e.g. 0.1.0 → 0.2.0)"
  echo "  major — bump major version (initial → 1.0.0, then e.g. 0.1.0 → 1.0.0)"
}

# ── Parse arguments ──────────────────────────────────────────────────

bump_type=""

for arg in "$@"; do
  case "$arg" in
    patch|minor|major)
      if [ -n "$bump_type" ]; then
        echo "ERROR: Multiple bump types specified: '$bump_type' and '$arg'." >&2
        echo "" >&2
        usage >&2
        exit 1
      fi
      bump_type="$arg"
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: Unknown argument '$arg'. Use: patch, minor, or major." >&2
      echo "" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [ -z "$bump_type" ]; then
  usage
  if [ $# -gt 0 ]; then
    exit 1
  fi
  exit 0
fi

# ── Resolve repo root (only after we know we have real work to do) ───

repo_root="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"

# ── Pre-flight ───────────────────────────────────────────────────────

if [ -n "$(git -C "$repo_root" status --porcelain)" ]; then
  echo "ERROR: Working tree not clean. Commit or stash changes first." >&2
  exit 1
fi

branch=$(git -C "$repo_root" branch --show-current)
if [ -z "$branch" ]; then
  echo "ERROR: Not on a branch (detached HEAD). Check out branch 'main' before releasing." >&2
  exit 1
fi
if [ "$branch" != "main" ]; then
  echo "ERROR: Grid releases must run from branch 'main' (currently on '$branch')." >&2
  exit 1
fi

# ── Compute current and next version ─────────────────────────────────

tags=$(git -C "$repo_root" tag -l 'v*' --sort=-v:refname)
current=""
while IFS= read -r tag; do
  if [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    current="$tag"
    break
  fi
done <<< "$tags"

if [ -z "$current" ]; then
  case "$bump_type" in
    patch|minor) major=0; minor=1; patch=0 ;;
    major) major=1; minor=0; patch=0 ;;
  esac
  current_display="initial"
else
  current_stripped="${current#v}"
  IFS='.' read -r major minor patch <<< "$current_stripped"

  case "$bump_type" in
    patch) patch=$((patch + 1)) ;;
    minor) minor=$((minor + 1)); patch=0 ;;
    major) major=$((major + 1)); minor=0; patch=0 ;;
  esac
  current_display="$current"
fi

new_version="${major}.${minor}.${patch}"
new_tag="v${new_version}"

if [ -n "$(git -C "$repo_root" tag -l "$new_tag")" ]; then
  echo "ERROR: Tag '$new_tag' already exists." >&2
  exit 1
fi

if [ "$bump_type" != "patch" ]; then
  post_id="${major}.${minor}"
  post_dir="docs/whats-new/$post_id"
  if [ -e "$repo_root/$post_dir/index.html" ]; then
    post_state="$(
      cd "$repo_root/app/backend" &&
      go run ./cmd/whats-new --source "$repo_root/docs/whats-new" --check-post "$post_id"
    )" 2>/dev/null || post_state=unavailable
  else
    post_state=missing
  fi
  case "$post_state" in
    present) ;;
    missing)
      echo "warning: no what's-new post for $post_id ($post_dir/). Releasing anyway." >&2
      ;;
    *)
      echo "warning: could not check for a what's-new post for $post_id ($post_dir/). Releasing anyway." >&2
      ;;
  esac
fi

echo "Releasing $new_tag ($current_display → $new_tag)"

# ── Tag and push ─────────────────────────────────────────────────────

git -C "$repo_root" tag "$new_tag"
git -C "$repo_root" push origin "$new_tag"

echo ""
echo "Done — $new_tag pushed. CI will cross-compile and create the GitHub Release."
