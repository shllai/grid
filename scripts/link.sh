#!/bin/sh
# Grid host bootstrap and link script — served statically at https://grid.hexokit.com/link
#
# Stable contract:
#   curl -fsSL https://grid.hexokit.com/link | sh -s -- <source>
#
# Detects the local Grid installation state (fresh, cli-only, stopped,
# incompatible, working), installs missing server components using the `gridd`
# profile or SHA256-verified Grid + gmux artifacts, ensures OS supervision, and
# delegates mutual host registration to `grid hosts link <source>`.
#
# Everything executes inside main() invoked on the final line so an interrupted
# `curl | sh` download fails with a syntax error before running any command.

# Minimum compatible stable Grid release (must match configs/pages/link-gate.env).
GRID_LINK_DEFAULT_MIN_VERSION="0.1.9"

# Pinned shllai/gmux release (must match configs/gmux/pinned-version.env).
GRID_LINK_DEFAULT_GMUX_VERSION="0.1.4"
GRID_LINK_DEFAULT_GMUX_SHA256_DARWIN_AMD64="581bc61cfaa1693b60b30364b71b2665d2164fdc7ddbd9b16e21fee5c31648cf"
GRID_LINK_DEFAULT_GMUX_SHA256_DARWIN_ARM64="aeb9637d6e88937ad2e8307f8535a5396191897946474e7b762fb2be6ac6d579"
GRID_LINK_DEFAULT_GMUX_SHA256_LINUX_AMD64="faaccd223a5336d1bdd0e5114b5d375ecaf5fa91dbbd7bb932c2eaf5c559224c"
GRID_LINK_DEFAULT_GMUX_SHA256_LINUX_ARM64="863e9f8edfd6db3e35cb5ec03ed377edeedeec070d602f2785c61797e0fd1e1a"

GRID_LINK_TMP_DIR=""
GRID_LINK_STAGED_FILES=""

link_log() {
  printf 'grid-link: %s\n' "$*" >&2
}

link_err() {
  printf 'grid-link: error: %s\n' "$*" >&2
}

link_usage() {
  cat <<'EOF'
Usage:
  curl -fsSL https://grid.hexokit.com/link | sh -s -- <source> [grid hosts link flags...]

Examples:
  curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-mac.tail1234.ts.net
  curl -fsSL https://grid.hexokit.com/link | sh -s -- https://grid-mac.tail1234.ts.net --one-way

Environment overrides (testing / staging):
  GRID_LINK_BIN                    Explicit path to the grid CLI executable
  GRID_LINK_SHLL_BIN               Explicit path to the shll executable
  GRID_LINK_INSTALL_METHOD         auto (default) | shll | artifacts
  GRID_LINK_INSTALL_DIR            User bin directory for artifact installs
  GRID_LINK_VERSION                Pin Grid release version (MAJOR.MINOR.PATCH)
  GRID_LINK_MIN_VERSION            Minimum compatible Grid version (MAJOR.MINOR.PATCH)
  GRID_LINK_RELEASE_API_URL        GitHub Releases latest API URL override
  GRID_LINK_RELEASE_BASE_URL       Grid release download base URL override
  GRID_LINK_GMUX_RELEASE_BASE_URL  gmux release download base URL override
  GRID_LINK_GMUX_VERSION           Pinned gmux version override
  GRID_LINK_GMUX_SHA256            Pinned gmux SHA256 override for current platform
EOF
}

link_cleanup() {
  if [ -n "${GRID_LINK_STAGED_FILES:-}" ]; then
    for _sf in $GRID_LINK_STAGED_FILES; do
      rm -f -- "$_sf" 2>/dev/null || true
    done
  fi
  if [ -n "${GRID_LINK_TMP_DIR:-}" ] && [ -d "$GRID_LINK_TMP_DIR" ]; then
    rm -rf -- "$GRID_LINK_TMP_DIR" 2>/dev/null || true
  fi
}

link_mktemp_dir() {
  if [ -z "${GRID_LINK_TMP_DIR:-}" ]; then
    GRID_LINK_TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/grid-link.XXXXXXXX")"
    trap 'link_cleanup' EXIT INT TERM
  fi
}

link_detect_platform() {
  _raw_os="$(uname -s 2>/dev/null || true)"
  case "$_raw_os" in
    Linux)  GRID_LINK_OS="linux" ;;
    Darwin) GRID_LINK_OS="darwin" ;;
    *)
      link_err "unsupported operating system: ${_raw_os:-unknown} (supported: Linux, macOS)"
      return 1
      ;;
  esac

  _raw_arch="$(uname -m 2>/dev/null || true)"
  case "$_raw_arch" in
    x86_64|amd64)  GRID_LINK_ARCH="amd64" ;;
    aarch64|arm64) GRID_LINK_ARCH="arm64" ;;
    *)
      link_err "unsupported CPU architecture: ${_raw_arch:-unknown} (supported: amd64, arm64)"
      return 1
      ;;
  esac
}

link_extract_semver() {
  printf '%s\n' "$1" | awk '{
    if (match($0, /[0-9]+\.[0-9]+\.[0-9]+/)) {
      print substr($0, RSTART, RLENGTH)
      exit
    }
  }'
}

link_is_valid_semver() {
  printf '%s\n' "$1" | awk '/^[0-9]+\.[0-9]+\.[0-9]+$/ { ok=1 } END { exit(ok ? 0 : 1) }'
}

link_is_valid_sha256() {
  printf '%s\n' "$1" | awk '/^[0-9a-f]{64}$/ { ok=1 } END { exit(ok ? 0 : 1) }'
}

link_semver_gte() {
  _a_maj="$(printf '%s' "$1" | cut -d. -f1)"
  _a_min="$(printf '%s' "$1" | cut -d. -f2)"
  _a_pat="$(printf '%s' "$1" | cut -d. -f3)"
  _b_maj="$(printf '%s' "$2" | cut -d. -f1)"
  _b_min="$(printf '%s' "$2" | cut -d. -f2)"
  _b_pat="$(printf '%s' "$2" | cut -d. -f3)"
  if [ "$_a_maj" -gt "$_b_maj" ]; then return 0; fi
  if [ "$_a_maj" -lt "$_b_maj" ]; then return 1; fi
  if [ "$_a_min" -gt "$_b_min" ]; then return 0; fi
  if [ "$_a_min" -lt "$_b_min" ]; then return 1; fi
  [ "$_a_pat" -ge "$_b_pat" ]
}

link_json_get_string() {
  printf '%s' "$1" | tr '\r\n' '  ' | awk -v key="$2" '{
    pat = "\"" key "\"[ \t]*:[ \t]*\"[^\"]*\""
    if (match($0, pat)) {
      s = substr($0, RSTART, RLENGTH)
      sub("^.*:[ \t]*\"", "", s)
      sub("\"$", "", s)
      print s
      exit
    }
  }'
}

link_json_get_bool() {
  printf '%s' "$1" | tr '\r\n' '  ' | awk -v key="$2" '{
    pat = "\"" key "\"[ \t]*:[ \t]*(true|false)"
    if (match($0, pat)) {
      s = substr($0, RSTART, RLENGTH)
      sub("^.*:[ \t]*", "", s)
      print s
      exit
    }
  }'
}

link_sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print tolower($1)}'
  else
    link_err "neither sha256sum nor shasum found — cannot verify downloaded artifacts"
    return 1
  fi
}

link_lookup_checksum() {
  awk -v target="$2" '{
    hash = tolower($1)
    file = $2
    sub(/^\*/, "", file)
    sub(/^\.\//, "", file)
    if (file == target) {
      print hash
      exit
    }
  }' "$1"
}

link_require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    link_err "required command not found on PATH: $1"
    return 1
  fi
}

link_default_install_dir() {
  if [ -n "${GRID_LINK_INSTALL_DIR:-}" ]; then
    printf '%s\n' "$GRID_LINK_INSTALL_DIR"
    return 0
  fi
  _xdg_data="${XDG_DATA_HOME:-$HOME/.local/share}"
  printf '%s/grid/bin\n' "$_xdg_data"
}

link_shll_bin_dir() {
  _xdg_data="${XDG_DATA_HOME:-$HOME/.local/share}"
  printf '%s/shll/bin\n' "$_xdg_data"
}

link_prepend_path() {
  case ":$PATH:" in
    *":$1:"*) ;;
    *) PATH="$1:$PATH"; export PATH ;;
  esac
}

link_resolve_login_shell() {
  _luser="$(id -un 2>/dev/null || printf '%s' "${USER:-}")"
  _lshell=""
  if [ "${GRID_LINK_OS:-}" = "darwin" ] && [ -n "$_luser" ] && command -v dscl >/dev/null 2>&1; then
    _lshell="$(dscl . -read "/Users/$_luser" UserShell 2>/dev/null | awk '/UserShell:/ { print $2; exit }' || true)"
  elif [ -n "$_luser" ] && command -v getent >/dev/null 2>&1; then
    _lshell="$(getent passwd "$_luser" 2>/dev/null | awk -F: 'NF>=7 { print $7; exit }' || true)"
  fi
  if [ -z "$_lshell" ]; then
    _lshell="${SHELL:-/bin/sh}"
  fi
  printf '%s\n' "$_lshell"
}

link_ensure_login_path() {
  _dir="$1"
  if [ -z "$_dir" ] || [ -z "${HOME:-}" ] || [ ! -d "$HOME" ]; then
    return 0
  fi
  case "$_dir" in
    /usr/local/sbin|/usr/local/bin|/usr/sbin|/usr/bin|/sbin|/bin)
      return 0
      ;;
  esac

  _lshell="$(link_resolve_login_shell)"
  _sbase="$(basename "$_lshell" 2>/dev/null || printf 'sh')"
  _sq="$(printf '%s' "$_dir" | sed "s/'/'\\\\''/g")"

  if [ "$_sbase" = "fish" ]; then
    _fish_conf="$HOME/.config/fish/conf.d/grid.fish"
    if [ -f "$_fish_conf" ] && grep -Fq -- "$_dir" "$_fish_conf" 2>/dev/null; then
      return 0
    fi
    if mkdir -p "$HOME/.config/fish/conf.d" 2>/dev/null \
      && printf "# Added by Grid link installer (https://grid.hexokit.com/link)\nfish_add_path -p '%s'\n" "$_sq" >> "$_fish_conf" 2>/dev/null; then
      link_log "added $_dir to $_fish_conf for supervised gridd"
    else
      link_log "warning: could not update $_fish_conf; ensure $_dir is exported on your login shell PATH"
    fi
    return 0
  fi

  case "$_sbase" in
    zsh)
      _profile="$HOME/.zprofile"
      ;;
    bash)
      if [ -f "$HOME/.bash_profile" ]; then
        _profile="$HOME/.bash_profile"
      elif [ -f "$HOME/.bash_login" ]; then
        _profile="$HOME/.bash_login"
      else
        _profile="$HOME/.profile"
      fi
      ;;
    *)
      _profile="$HOME/.profile"
      ;;
  esac

  if [ -f "$_profile" ] && grep -Fq -- "$_dir" "$_profile" 2>/dev/null; then
    return 0
  fi

  if {
    printf '\n# Added by Grid link installer (https://grid.hexokit.com/link)\n'
    printf 'case ":$PATH:" in\n'
    printf "  *':%s:'*) ;;\n" "$_sq"
    printf "  *) PATH='%s':\"\$PATH\"; export PATH ;;\n" "$_sq"
    printf 'esac\n'
  } >> "$_profile" 2>/dev/null; then
    link_log "added $_dir to $_profile for supervised gridd"
  else
    link_log "warning: could not update $_profile; ensure $_dir is exported on your login shell PATH"
  fi
}

link_find_grid() {
  if [ -n "${GRID_LINK_BIN:-}" ]; then
    if [ -f "$GRID_LINK_BIN" ] && [ -x "$GRID_LINK_BIN" ]; then
      printf '%s\n' "$GRID_LINK_BIN"
      return 0
    fi
    link_err "GRID_LINK_BIN is not an executable file: $GRID_LINK_BIN"
    return 1
  fi

  _found="$(command -v grid 2>/dev/null || true)"
  if [ -n "$_found" ] && [ -x "$_found" ]; then
    printf '%s\n' "$_found"
    return 0
  fi

  _shll_dir="$(link_shll_bin_dir)"
  _inst_dir="$(link_default_install_dir)"
  for _cand in \
    "$_shll_dir/grid" \
    "$_inst_dir/grid" \
    "$HOME/.local/bin/grid"
  do
    if [ -f "$_cand" ] && [ -x "$_cand" ]; then
      printf '%s\n' "$_cand"
      return 0
    fi
  done
  return 0
}

link_find_gridd() {
  _grid_path="${1:-}"
  if [ -n "$_grid_path" ]; then
    _sibling_dir="$(dirname "$_grid_path")"
    if [ -f "$_sibling_dir/gridd" ] && [ -x "$_sibling_dir/gridd" ]; then
      printf '%s\n' "$_sibling_dir/gridd"
      return 0
    fi
    if [ -L "$_grid_path" ] && command -v readlink >/dev/null 2>&1; then
      _target="$(readlink "$_grid_path" 2>/dev/null || true)"
      case "$_target" in
        /*) _target_dir="$(dirname "$_target")" ;;
        ?*) _target_dir="$(dirname "$_sibling_dir/$_target")" ;;
        *)  _target_dir="" ;;
      esac
      if [ -n "$_target_dir" ] && [ -f "$_target_dir/gridd" ] && [ -x "$_target_dir/gridd" ]; then
        printf '%s\n' "$_target_dir/gridd"
        return 0
      fi
    fi
  fi

  _found="$(command -v gridd 2>/dev/null || true)"
  if [ -n "$_found" ] && [ -x "$_found" ]; then
    printf '%s\n' "$_found"
    return 0
  fi

  _shll_dir="$(link_shll_bin_dir)"
  _inst_dir="$(link_default_install_dir)"
  for _cand in \
    "$_shll_dir/gridd" \
    "$_inst_dir/gridd" \
    "$HOME/.local/bin/gridd"
  do
    if [ -f "$_cand" ] && [ -x "$_cand" ]; then
      printf '%s\n' "$_cand"
      return 0
    fi
  done
  return 0
}

link_find_shll() {
  if [ -n "${GRID_LINK_SHLL_BIN:-}" ]; then
    if [ -f "$GRID_LINK_SHLL_BIN" ] && [ -x "$GRID_LINK_SHLL_BIN" ]; then
      printf '%s\n' "$GRID_LINK_SHLL_BIN"
      return 0
    fi
    return 0
  fi

  _found="$(command -v shll 2>/dev/null || true)"
  if [ -n "$_found" ] && [ -x "$_found" ]; then
    printf '%s\n' "$_found"
    return 0
  fi

  _shll_dir="$(link_shll_bin_dir)"
  if [ -f "$_shll_dir/shll" ] && [ -x "$_shll_dir/shll" ]; then
    printf '%s\n' "$_shll_dir/shll"
    return 0
  fi
  return 0
}

link_shll_supports_gridd() {
  _shll_path="$1"
  [ -n "$_shll_path" ] && "$_shll_path" install --help 2>/dev/null | grep -q 'shll install gridd'
}

link_should_use_shll() {
  _method="${GRID_LINK_INSTALL_METHOD:-auto}"
  case "$_method" in
    artifacts) return 1 ;;
    shll)
      _shll_cand="$(link_find_shll)"
      if [ -z "$_shll_cand" ] || ! link_shll_supports_gridd "$_shll_cand"; then
        link_err "GRID_LINK_INSTALL_METHOD=shll requested, but shll with the gridd profile was not found"
        return 2
      fi
      GRID_LINK_RESOLVED_SHLL="$_shll_cand"
      return 0
      ;;
    auto)
      if [ -n "${GRID_LINK_VERSION:-}" ] || [ -n "${GRID_LINK_RELEASE_BASE_URL:-}" ] || [ -n "${GRID_LINK_RELEASE_API_URL:-}" ]; then
        return 1
      fi
      _shll_cand="$(link_find_shll)"
      if [ -n "$_shll_cand" ] && link_shll_supports_gridd "$_shll_cand"; then
        GRID_LINK_RESOLVED_SHLL="$_shll_cand"
        return 0
      fi
      return 1
      ;;
    *)
      link_err "invalid GRID_LINK_INSTALL_METHOD: $_method (expected auto, shll, or artifacts)"
      return 2
      ;;
  esac
}

link_check_cli_compat() {
  _gbin="$1"
  if ! _gver_out="$("$_gbin" --version 2>/dev/null)"; then
    GRID_LINK_INCOMPAT_REASON="existing grid CLI ($_gbin) failed '--version'"
    return 1
  fi
  if ! "$_gbin" daemon supervise --help >/dev/null 2>&1; then
    GRID_LINK_INCOMPAT_REASON="existing grid CLI ($_gbin) does not support 'grid daemon supervise'"
    return 1
  fi
  if ! "$_gbin" hosts link --help >/dev/null 2>&1; then
    GRID_LINK_INCOMPAT_REASON="existing grid CLI ($_gbin) does not support 'grid hosts link'"
    return 1
  fi

  GRID_LINK_CLI_SEMVER="$(link_extract_semver "$_gver_out")"
  _effective_min_ver="${GRID_LINK_MIN_VERSION:-$GRID_LINK_DEFAULT_MIN_VERSION}"
  if [ -n "$_effective_min_ver" ]; then
    _min_ver="${_effective_min_ver#v}"
    if ! link_is_valid_semver "$_min_ver"; then
      GRID_LINK_INCOMPAT_REASON="invalid GRID_LINK_MIN_VERSION: $_effective_min_ver"
      return 1
    fi
    if [ -n "$GRID_LINK_CLI_SEMVER" ] && ! link_semver_gte "$GRID_LINK_CLI_SEMVER" "$_min_ver"; then
      GRID_LINK_INCOMPAT_REASON="installed grid CLI v$GRID_LINK_CLI_SEMVER is older than required minimum v$_min_ver"
      return 1
    fi
  fi
  return 0
}

link_check_gridd_compat() {
  _gbin="$1"
  _dbin="$2"
  if ! _dver_out="$("$_dbin" --version 2>/dev/null)"; then
    GRID_LINK_INCOMPAT_REASON="existing gridd binary ($_dbin) failed '--version'"
    return 1
  fi
  _dsem="$(link_extract_semver "$_dver_out")"
  if [ -n "${GRID_LINK_CLI_SEMVER:-}" ] && [ -n "$_dsem" ] && [ "$GRID_LINK_CLI_SEMVER" != "$_dsem" ]; then
    GRID_LINK_INCOMPAT_REASON="version mismatch between grid (v$GRID_LINK_CLI_SEMVER at $_gbin) and gridd (v$_dsem at $_dbin)"
    return 1
  fi
  return 0
}

link_probe_supervise_status() {
  _gbin="$1"
  _status_json="$("$_gbin" daemon supervise status --json 2>/dev/null || true)"
  GRID_LINK_STATUS_JSON="$_status_json"
  GRID_LINK_CLASSIFICATION="$(link_json_get_string "$_status_json" "classification")"
  GRID_LINK_HTTP_HEALTHY="$(link_json_get_bool "$_status_json" "http_healthy")"
  GRID_LINK_SERVER_RUNNING="$(link_json_get_bool "$_status_json" "running")"
  GRID_LINK_SUPERVISOR_SUPPORTED="$(link_json_get_bool "$_status_json" "supervisor_supported")"
  GRID_LINK_SUPERVISOR_REGISTERED="$(link_json_get_bool "$_status_json" "registered")"
  GRID_LINK_SUPERVISOR_STALE="$(link_json_get_bool "$_status_json" "stale")"
  GRID_LINK_LEGACY_TMUX="$(link_json_get_bool "$_status_json" "legacy_tmux_running")"
  GRID_LINK_RECOVERY_HINT="$(link_json_get_string "$_status_json" "recovery_hint")"
}

link_resolve_grid_version() {
  if [ -n "${GRID_LINK_VERSION:-}" ]; then
    _pin="${GRID_LINK_VERSION#v}"
    if ! link_is_valid_semver "$_pin"; then
      link_err "invalid GRID_LINK_VERSION: $GRID_LINK_VERSION (expected MAJOR.MINOR.PATCH)"
      return 1
    fi
    printf '%s\n' "$_pin"
    return 0
  fi

  link_require_cmd curl
  _api_url="${GRID_LINK_RELEASE_API_URL:-https://api.github.com/repos/shllai/grid/releases/latest}"
  link_mktemp_dir
  _api_file="$GRID_LINK_TMP_DIR/latest-release.json"
  if ! curl -fsSL --retry 2 --connect-timeout 15 --max-time 30 \
    -H "Accept: application/vnd.github+json" \
    "$_api_url" -o "$_api_file" 2>/dev/null; then
    link_err "no stable Grid release could be resolved from $_api_url"
    return 1
  fi
  _api_body="$(cat "$_api_file")"
  _tag="$(link_json_get_string "$_api_body" "tag_name")"
  case "$_tag" in
    v*) _ver="${_tag#v}" ;;
    *)  _ver="" ;;
  esac
  if [ -z "$_ver" ] || ! link_is_valid_semver "$_ver"; then
    link_err "no stable Grid release tag found (got '${_tag:-empty}' from $_api_url)"
    return 1
  fi
  printf '%s\n' "$_ver"
}

link_default_gmux_sha256() {
  if [ -n "${GRID_LINK_GMUX_SHA256:-}" ]; then
    printf '%s\n' "$GRID_LINK_GMUX_SHA256" | awk '{print tolower($1)}'
    return 0
  fi
  case "${GRID_LINK_OS}_${GRID_LINK_ARCH}" in
    darwin_amd64) printf '%s\n' "$GRID_LINK_DEFAULT_GMUX_SHA256_DARWIN_AMD64" ;;
    darwin_arm64) printf '%s\n' "$GRID_LINK_DEFAULT_GMUX_SHA256_DARWIN_ARM64" ;;
    linux_amd64)  printf '%s\n' "$GRID_LINK_DEFAULT_GMUX_SHA256_LINUX_AMD64" ;;
    linux_arm64)  printf '%s\n' "$GRID_LINK_DEFAULT_GMUX_SHA256_LINUX_ARM64" ;;
    *) return 1 ;;
  esac
}

link_atomic_install_bin() {
  _src="$1"
  _dst_dir="$2"
  _name="$3"
  mkdir -p "$_dst_dir"
  _staged="$_dst_dir/.${_name}.tmp.$$"
  GRID_LINK_STAGED_FILES="${GRID_LINK_STAGED_FILES:+$GRID_LINK_STAGED_FILES }$_staged"
  cp "$_src" "$_staged"
  chmod 0755 "$_staged"
  mv -f "$_staged" "$_dst_dir/$_name"
}

link_install_gmux_if_missing() {
  _dst_dir="$1"
  _has_gmux=0
  _has_gmuxd=0
  if [ -x "$_dst_dir/gmux" ] || command -v gmux >/dev/null 2>&1; then _has_gmux=1; fi
  if [ -x "$_dst_dir/gmuxd" ] || command -v gmuxd >/dev/null 2>&1; then _has_gmuxd=1; fi
  if [ "$_has_gmux" -eq 1 ] && [ "$_has_gmuxd" -eq 1 ]; then
    return 0
  fi

  link_require_cmd curl
  link_require_cmd tar
  link_mktemp_dir

  _gmux_ver="${GRID_LINK_GMUX_VERSION:-$GRID_LINK_DEFAULT_GMUX_VERSION}"
  _gmux_sha="$(link_default_gmux_sha256)"
  if ! link_is_valid_sha256 "$_gmux_sha"; then
    link_err "invalid pinned SHA256 for gmux (${GRID_LINK_OS}/${GRID_LINK_ARCH})"
    return 1
  fi

  _gmux_base="${GRID_LINK_GMUX_RELEASE_BASE_URL:-https://github.com/shllai/gmux/releases/download}"
  _gmux_base="${_gmux_base%/}"
  _gmux_tar="gmux-${_gmux_ver}-${GRID_LINK_OS}-${GRID_LINK_ARCH}.tar.gz"
  _gmux_url="${_gmux_base}/v${_gmux_ver}/${_gmux_tar}"
  _gmux_archive="$GRID_LINK_TMP_DIR/$_gmux_tar"

  link_log "downloading verified gmux v${_gmux_ver} (${GRID_LINK_OS}/${GRID_LINK_ARCH})..."
  if ! curl -fsSL --retry 2 --connect-timeout 15 --max-time 120 "$_gmux_url" -o "$_gmux_archive"; then
    link_err "failed to download gmux artifact from $_gmux_url"
    return 1
  fi

  _actual_sha="$(link_sha256_file "$_gmux_archive")"
  if [ "$_actual_sha" != "$_gmux_sha" ]; then
    link_err "SHA256 mismatch for $_gmux_tar (got $_actual_sha, expected $_gmux_sha)"
    return 1
  fi

  _gmux_extract="$GRID_LINK_TMP_DIR/gmux-extract"
  mkdir -p "$_gmux_extract"
  if ! tar -xzf "$_gmux_archive" -C "$_gmux_extract"; then
    link_err "failed to extract $_gmux_tar"
    return 1
  fi

  if [ -f "$_gmux_extract/gmuxd" ] && [ -f "$_gmux_extract/gmux" ]; then
    _gmux_bin_dir="$_gmux_extract"
  elif [ -f "$_gmux_extract/bin/gmuxd" ] && [ -f "$_gmux_extract/bin/gmux" ]; then
    _gmux_bin_dir="$_gmux_extract/bin"
  else
    link_err "archive $_gmux_tar does not contain gmux and gmuxd"
    return 1
  fi

  chmod 0755 "$_gmux_bin_dir/gmux" "$_gmux_bin_dir/gmuxd"
  if ! "$_gmux_bin_dir/gmuxd" --version >/dev/null 2>&1 || ! "$_gmux_bin_dir/gmux" --version >/dev/null 2>&1; then
    link_err "extracted gmux/gmuxd binaries failed verification"
    return 1
  fi

  link_atomic_install_bin "$_gmux_bin_dir/gmux" "$_dst_dir" "gmux"
  link_atomic_install_bin "$_gmux_bin_dir/gmuxd" "$_dst_dir" "gmuxd"
}

link_install_grid_artifacts() {
  # $1 = mode ("fresh" or "cli-only")
  # $2 = existing grid path (for cli-only)
  # $3 = preferred target version (optional, e.g. matching cli-only version)
  _inst_mode="$1"
  _existing_grid="${2:-}"
  _preferred_ver="${3:-}"

  link_require_cmd curl
  link_require_cmd tar
  link_mktemp_dir

  if [ -n "${GRID_LINK_VERSION:-}" ]; then
    _ver="$(link_resolve_grid_version)"
  elif [ -n "$_preferred_ver" ] && link_is_valid_semver "$_preferred_ver"; then
    _ver="$_preferred_ver"
  else
    _ver="$(link_resolve_grid_version)"
  fi

  _base="${GRID_LINK_RELEASE_BASE_URL:-https://github.com/shllai/grid/releases/download}"
  _base="${_base%/}"
  _tarball="grid-${_ver}-${GRID_LINK_OS}-${GRID_LINK_ARCH}.tar.gz"
  _tar_url="${_base}/v${_ver}/${_tarball}"
  _sum_url="${_base}/v${_ver}/checksums.txt"

  _archive="$GRID_LINK_TMP_DIR/$_tarball"
  _sums="$GRID_LINK_TMP_DIR/checksums.txt"

  link_log "downloading verified Grid v${_ver} (${GRID_LINK_OS}/${GRID_LINK_ARCH})..."
  if ! curl -fsSL --retry 2 --connect-timeout 15 --max-time 60 "$_sum_url" -o "$_sums"; then
    link_err "failed to download checksums from $_sum_url"
    return 1
  fi
  _expected_sha="$(link_lookup_checksum "$_sums" "$_tarball")"
  if [ -z "$_expected_sha" ] || ! link_is_valid_sha256 "$_expected_sha"; then
    link_err "missing or invalid SHA256 entry for $_tarball in $_sum_url"
    return 1
  fi

  if ! curl -fsSL --retry 2 --connect-timeout 15 --max-time 180 "$_tar_url" -o "$_archive"; then
    link_err "failed to download Grid artifact from $_tar_url"
    return 1
  fi

  _actual_sha="$(link_sha256_file "$_archive")"
  if [ "$_actual_sha" != "$_expected_sha" ]; then
    link_err "SHA256 mismatch for $_tarball (got $_actual_sha, expected $_expected_sha)"
    return 1
  fi

  _extract="$GRID_LINK_TMP_DIR/grid-extract"
  mkdir -p "$_extract"
  if ! tar -xzf "$_archive" -C "$_extract"; then
    link_err "failed to extract $_tarball"
    return 1
  fi

  if [ ! -f "$_extract/grid" ] || [ ! -f "$_extract/gridd" ]; then
    link_err "archive $_tarball is missing required grid or gridd binary"
    return 1
  fi

  chmod 0755 "$_extract/grid" "$_extract/gridd"
  if ! "$_extract/grid" --version >/dev/null 2>&1 || ! "$_extract/gridd" --version >/dev/null 2>&1; then
    link_err "extracted grid/gridd binaries failed verification"
    return 1
  fi

  _dst_dir="$(link_default_install_dir)"
  if [ "$_inst_mode" = "cli-only" ] && [ -n "$_existing_grid" ]; then
    _existing_dir="$(dirname "$_existing_grid")"
    if [ -w "$_existing_dir" ]; then
      # Add sibling gridd without overwriting the user's existing grid CLI.
      link_atomic_install_bin "$_extract/gridd" "$_existing_dir" "gridd"
      _dst_dir="$_existing_dir"
    else
      # Existing CLI lives in a non-writable directory: install matched pair in user dir.
      link_atomic_install_bin "$_extract/grid" "$_dst_dir" "grid"
      link_atomic_install_bin "$_extract/gridd" "$_dst_dir" "gridd"
    fi
  else
    link_atomic_install_bin "$_extract/grid" "$_dst_dir" "grid"
    link_atomic_install_bin "$_extract/gridd" "$_dst_dir" "gridd"
  fi

  if [ -d "$_extract/code-bridge" ]; then
    _cb_parent="$(dirname "$_dst_dir")"
    if [ -w "$_cb_parent" ] || mkdir -p "$_cb_parent/code-bridge" 2>/dev/null; then
      mkdir -p "$_cb_parent/code-bridge"
      if [ -f "$_extract/code-bridge/grid-code-bridge.vsix" ]; then
        cp "$_extract/code-bridge/grid-code-bridge.vsix" "$_cb_parent/code-bridge/grid-code-bridge.vsix"
      fi
      if [ -f "$_extract/code-bridge/VERSION" ]; then
        cp "$_extract/code-bridge/VERSION" "$_cb_parent/code-bridge/VERSION"
      fi
    fi
  fi

  link_install_gmux_if_missing "$_dst_dir"
  link_prepend_path "$_dst_dir"
  link_ensure_login_path "$_dst_dir"
}

link_install_via_shll_or_artifacts() {
  _mode="$1"
  _existing_grid="${2:-}"
  _preferred_ver="${3:-}"

  _shll_rc=0
  link_should_use_shll || _shll_rc=$?
  if [ "$_shll_rc" -eq 2 ]; then
    return 1
  fi
  if [ "$_shll_rc" -eq 0 ]; then
    link_log "installing headless Grid server via 'shll install gridd'..."
    "$GRID_LINK_RESOLVED_SHLL" install gridd --no-shell-setup --no-agent-setup >&2
    link_prepend_path "$(link_shll_bin_dir)"
    return 0
  fi

  link_install_grid_artifacts "$_mode" "$_existing_grid" "$_preferred_ver"
}

link_ensure_supervised_running() {
  _gbin="$1"
  _state="$2"

  case "$_state" in
    working)
      if [ "${GRID_LINK_SUPERVISOR_SUPPORTED:-}" = "true" ] \
        && [ "${GRID_LINK_SUPERVISOR_REGISTERED:-}" = "false" ] \
        && [ "${GRID_LINK_LEGACY_TMUX:-}" != "true" ]; then
        link_log "registering OS supervision for gridd without restarting..."
        if ! "$_gbin" daemon supervise on >&2; then
          link_log "warning: could not register OS supervision (continuing with running gridd; run 'grid daemon supervise on' later if needed)"
        fi
      fi
      return 0
      ;;
    stopped)
      if [ "${GRID_LINK_SUPERVISOR_REGISTERED:-}" = "true" ] && [ "${GRID_LINK_SUPERVISOR_STALE:-}" != "true" ]; then
        link_log "starting supervised gridd..."
        "$_gbin" daemon supervise start >&2
      else
        link_log "enabling and starting OS supervision for gridd..."
        "$_gbin" daemon supervise on --now >&2
      fi
      ;;
    fresh|cli-only)
      link_log "enabling and starting OS supervision for gridd..."
      "$_gbin" daemon supervise on --now >&2
      ;;
  esac

  _tries=0
  while [ "$_tries" -lt 10 ]; do
    link_probe_supervise_status "$_gbin"
    if [ "$GRID_LINK_CLASSIFICATION" = "store_incompatible" ] || [ "$GRID_LINK_CLASSIFICATION" = "store_corrupt" ]; then
      link_err "gridd cannot start because state.db is ${GRID_LINK_CLASSIFICATION}"
      if [ -n "${GRID_LINK_RECOVERY_HINT:-}" ]; then
        link_err "recovery: $GRID_LINK_RECOVERY_HINT"
      fi
      return 1
    fi
    if [ "$GRID_LINK_HTTP_HEALTHY" = "true" ] || [ "$GRID_LINK_CLASSIFICATION" = "healthy" ]; then
      return 0
    fi
    _tries=$((_tries + 1))
    sleep 1
  done

  link_err "gridd supervision was requested, but gridd did not become healthy (status: ${GRID_LINK_CLASSIFICATION:-unknown})"
  if [ -n "${GRID_LINK_RECOVERY_HINT:-}" ]; then
    link_err "hint: $GRID_LINK_RECOVERY_HINT"
  fi
  return 1
}

link_has_source_arg() {
  _expect_val=0
  for _arg in "$@"; do
    if [ "$_expect_val" -eq 1 ]; then
      _expect_val=0
      continue
    fi
    case "$_arg" in
      --) continue ;;
      --name|--timeout) _expect_val=1 ;;
      -*) continue ;;
      ?*) return 0 ;;
    esac
  done
  return 1
}

main() {
  set -eu

  if [ "$#" -eq 0 ]; then
    link_err "missing required <source> host argument"
    link_usage >&2
    exit 2
  fi

  for _arg in "$@"; do
    case "$_arg" in
      -h|--help)
        link_usage
        exit 0
        ;;
    esac
  done

  if ! link_has_source_arg "$@"; then
    link_err "missing required <source> host argument"
    link_usage >&2
    exit 2
  fi

  link_detect_platform

  _grid_bin="$(link_find_grid)"
  _gridd_bin="$(link_find_gridd "$_grid_bin")"

  _state=""
  GRID_LINK_INCOMPAT_REASON=""
  GRID_LINK_CLI_SEMVER=""

  if [ -z "$_grid_bin" ] && [ -z "$_gridd_bin" ]; then
    _state="fresh"
  elif [ -z "$_grid_bin" ] && [ -n "$_gridd_bin" ]; then
    _state="incompatible"
    GRID_LINK_INCOMPAT_REASON="found gridd at $_gridd_bin without a matching grid CLI"
  elif [ -n "$_grid_bin" ] && [ -z "$_gridd_bin" ]; then
    if link_check_cli_compat "$_grid_bin"; then
      _state="cli-only"
    else
      _state="incompatible"
    fi
  else
    if ! link_check_cli_compat "$_grid_bin"; then
      _state="incompatible"
    elif ! link_check_gridd_compat "$_grid_bin" "$_gridd_bin"; then
      _state="incompatible"
    else
      link_probe_supervise_status "$_grid_bin"
      if [ "$GRID_LINK_CLASSIFICATION" = "store_incompatible" ] || [ "$GRID_LINK_CLASSIFICATION" = "store_corrupt" ]; then
        _state="incompatible"
        GRID_LINK_INCOMPAT_REASON="local Grid store reported '${GRID_LINK_CLASSIFICATION}'"
      elif [ "$GRID_LINK_HTTP_HEALTHY" = "true" ] || [ "$GRID_LINK_CLASSIFICATION" = "healthy" ]; then
        _state="working"
      else
        _state="stopped"
      fi
    fi
  fi

  case "$_state" in
    incompatible)
      link_err "detected incompatible Grid installation: $GRID_LINK_INCOMPAT_REASON"
      if [ -n "${GRID_LINK_RECOVERY_HINT:-}" ]; then
        link_err "recovery: $GRID_LINK_RECOVERY_HINT"
      else
        link_err "refusing unrequested upgrade; upgrade or repair Grid explicitly, then re-run this link command"
      fi
      exit 1
      ;;
    fresh)
      link_log "detected fresh install — installing Grid server (gridd)..."
      link_install_via_shll_or_artifacts "fresh" "" ""
      _grid_bin="$(link_find_grid)"
      _gridd_bin="$(link_find_gridd "$_grid_bin")"
      if [ -z "$_grid_bin" ] || [ -z "$_gridd_bin" ]; then
        link_err "installation completed, but grid/gridd binaries were not found"
        exit 1
      fi
      if ! link_check_cli_compat "$_grid_bin" || ! link_check_gridd_compat "$_grid_bin" "$_gridd_bin"; then
        link_err "installed Grid binaries are incompatible: $GRID_LINK_INCOMPAT_REASON"
        exit 1
      fi
      ;;
    cli-only)
      link_log "detected CLI-only install ($_grid_bin) — installing gridd server components..."
      link_install_via_shll_or_artifacts "cli-only" "$_grid_bin" "$GRID_LINK_CLI_SEMVER"
      _grid_bin="$(link_find_grid)"
      _gridd_bin="$(link_find_gridd "$_grid_bin")"
      if [ -z "$_grid_bin" ] || [ -z "$_gridd_bin" ]; then
        link_err "server installation completed, but gridd was not found"
        exit 1
      fi
      if ! link_check_cli_compat "$_grid_bin" || ! link_check_gridd_compat "$_grid_bin" "$_gridd_bin"; then
        link_err "installed Grid server is incompatible with CLI: $GRID_LINK_INCOMPAT_REASON"
        exit 1
      fi
      ;;
    stopped)
      link_log "detected stopped Grid server ($_gridd_bin) — starting supervised gridd..."
      ;;
    working)
      link_log "detected working Grid installation ($_grid_bin) — reusing running gridd..."
      ;;
  esac

  link_prepend_path "$(dirname "$_grid_bin")"
  link_ensure_supervised_running "$_grid_bin" "$_state"

  link_log "delegating host registration to 'grid hosts link'..."
  "$_grid_bin" hosts link "$@"
}

main "$@"
