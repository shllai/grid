#!/usr/bin/env bash
# scripts/qualify-hosts.sh — Reproducible SHL-235 host linking & embedded
# Tailscale qualification harness (bounded shards + packaged desktop + real CLI
# + staged Pages /link + two disposable remote gridd instances without system
# Tailscale).
#
# Usage:
#   scripts/qualify-hosts.sh [--output <dir>] [--skip-package] [--quick]
#
# Artifacts written to <output> (default: .qualify/shl-235):
#   summary.md          Per-platform qualification summary & open-gate status
#   results.json        Machine-readable shard timings & platform metadata
#   cli-transcript.txt  Captured CLI onboarding, outage & continuity transcript
#   shell-evidence/     Packaged Grid Desktop screenshots
#   logs/               Per-shard execution logs
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

OUT_DIR="$REPO_ROOT/.qualify/shl-235"
SKIP_PACKAGE=0
QUICK=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/qualify-hosts.sh [options]

Options:
  --output <dir>   Output directory for qualification artifacts (default: .qualify/shl-235)
  --skip-package   Reuse existing packaged desktop binary under app/desktop/release/
  --quick          Skip extended desktop/frontend regression shards (run core SHL-235 shards only)
  -h, --help       Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --output) OUT_DIR="$2"; shift 2 ;;
    --skip-package) SKIP_PACKAGE=1; shift ;;
    --quick) QUICK=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "qualify-hosts: unknown option: $1" >&2; usage; exit 2 ;;
  esac
done

case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$REPO_ROOT/$OUT_DIR" ;;
esac

mkdir -p "$OUT_DIR/logs" "$OUT_DIR/shell-evidence"
cp "$REPO_ROOT/configs/tmux/default.conf" "$REPO_ROOT/app/backend/build/tmux.conf"

HOST_OS="$(uname -s)"
HOST_ARCH="$(uname -m)"
HOST_KERNEL="$(uname -r)"
GO_VER="$(go version | awk '{print $3}')"
NODE_VER="$(node --version)"

TMP_BINS="$(mktemp -d "${TMPDIR:-/tmp}/grid-qualify-bins.XXXXXXXX")"
cleanup() {
  rm -rf -- "$TMP_BINS"
}
trap cleanup EXIT

echo "=== SHL-235 Host Linking & Embedded Tailscale Qualification Harness ==="
echo "Platform:  $HOST_OS/$HOST_ARCH ($HOST_KERNEL) · Go $GO_VER · Node $NODE_VER"
echo "Artifacts: $OUT_DIR"
echo "Boundary:  Isolated rig (simulated tsnet control-plane/WireGuard mesh + synthetic PKI;"
echo "           real packaged desktop, real compiled grid/gridd, real staged Pages /link,"
echo "           real TransportServer/WhoIsMiddleware/TLS/gmux PTY shells, zero system Tailscale)"
echo

# Prebuild grid, gridd (version 9.9.9 for scripts/link.sh compatibility), and whats-new once.
echo "[prep] Building real grid, gridd, and whats-new binaries..."
(
  cd "$REPO_ROOT/app/backend"
  go build -ldflags "-X main.version=9.9.9" -o "$TMP_BINS/grid" ./cmd/grid
  go build -ldflags "-X main.version=9.9.9" -o "$TMP_BINS/gridd" ./cmd/gridd
  go build -o "$TMP_BINS/whats-new" ./cmd/whats-new
)
export GRID_QUAL_GRID_BIN="$TMP_BINS/grid"
export GRID_QUAL_GRIDD_BIN="$TMP_BINS/gridd"
export GRID_QUAL_WHATS_NEW_BIN="$TMP_BINS/whats-new"
export GRID_QUALIFY_TRANSCRIPT_FILE="$OUT_DIR/cli-transcript.txt"
export GRID_QUALIFY_EVIDENCE_DIR="$OUT_DIR/shell-evidence"

declare -a SHARD_NAMES=()
declare -a SHARD_STATUSES=()
declare -a SHARD_DURATIONS=()
OVERALL_RC=0

run_shard() {
  local name="$1"
  shift
  local slug
  slug="$(printf '%s' "$name" | tr ' /:' '---' | tr -cd 'a-zA-Z0-9._-')"
  local log_file="$OUT_DIR/logs/${slug}.log"
  local start_s
  start_s="$(date +%s)"
  echo ">>> [$name] started $(date +%H:%M:%S)"
  local rc=0
  "$@" > >(tee "$log_file") 2>&1 || rc=$?
  local dur=$(( $(date +%s) - start_s ))
  SHARD_NAMES+=("$name")
  SHARD_DURATIONS+=("${dur}s")
  if [[ "$rc" -eq 0 ]]; then
    SHARD_STATUSES+=("PASS")
    echo "<<< [$name] PASS (${dur}s)"
  else
    SHARD_STATUSES+=("FAIL (exit $rc)")
    echo "<<< [$name] FAIL (exit $rc, ${dur}s) — see $log_file" >&2
    OVERALL_RC="$rc"
  fi
  echo
}

# ── Shard 1: Shared Go & Electron Reader Fixtures (Legacy v1 + New v2) ──────
run_shard "01-shared-reader-fixtures" bash -c '
  set -euo pipefail
  echo "-- Go reader: configs/fixtures/hosts-yaml (v2-cases.json + legacy v1) & tailnet-transport --"
  (cd app/backend && go test -race -v ./internal/hosts -run "TestSharedFixtures|TestLoad|TestUpdate|TestConcurrent")
  (cd app/backend && go test -race -v ./internal/tailnet -run "^TestSharedTailnetTransportFixtures$")
  echo "-- Electron reader: configs/fixtures/hosts-yaml (v2-cases.json + legacy v1) & tailnet-transport --"
  scripts/compile-desktop.sh app/desktop
  node --test app/desktop/dist/hosts-yaml.test.js app/desktop/dist/tailnet-transport.test.js app/desktop/dist/tailnet-controller.test.js
'

# ── Shard 2: Staged Pages /link Script & Archive Gate ───────────────────────
run_shard "02-staged-pages-link" bash -c '
  set -euo pipefail
  node scripts/run-check.mjs scripts/test-link.sh
  node scripts/run-check.mjs scripts/test-stage-pages.sh
'

# ── Shard 3: Combined Multi-Node CLI, Staged /link, Plan Targeting & Continuity
run_shard "03a-serverboot-qualification" bash -c '
  set -euo pipefail
  (cd app/backend && node ../../scripts/run-check.mjs go test -race -v -count=1 -timeout 240s ./internal/serverboot -run "^(TestQualification_CombinedOnboardingCLIAndContinuity|TestTailnetFullLifecycleIsolatedRealRoutersNoSystemCLINoEngineLaunch)$")
'

run_shard "03b-cli-transport-and-linking" bash -c '
  set -euo pipefail
  (cd app/backend && node ../../scripts/run-check.mjs go test -race -v -count=1 -timeout 240s ./cmd/grid -run "^(TestCLI_PrivateTransportTargetingAndNoLocalFallback|TestTwoRealV2Routers_MutualHostLinkAndEdgeCases|TestLinkScript_RealBuildAndTwoRealV2Routers)$")
'

run_shard "03c-plan-host-targeting" bash -c '
  set -euo pipefail
  (cd app/backend && node ../../scripts/run-check.mjs go test -race -v -count=1 -timeout 240s ./api -run "^(TestPlanExecutionHost|TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect)")
'

# ── Shard 4: Build Packaged Desktop + Run Packaged Desktop Qualification ────
PACKAGED_EXE=""
case "$HOST_OS" in
  Linux)
    PACKAGED_EXE="$REPO_ROOT/app/desktop/release/linux-unpacked/grid-desktop"
    if [[ "$HOST_ARCH" == "aarch64" || "$HOST_ARCH" == "arm64" ]]; then
      PACKAGED_EXE="$REPO_ROOT/app/desktop/release/linux-arm64-unpacked/grid-desktop"
    fi
    BUILDER_PLATFORM="--linux"
    ;;
  Darwin)
    if [[ "$HOST_ARCH" == "arm64" ]]; then
      PACKAGED_EXE="$REPO_ROOT/app/desktop/release/mac-arm64/Grid.app/Contents/MacOS/Grid"
    else
      PACKAGED_EXE="$REPO_ROOT/app/desktop/release/mac/Grid.app/Contents/MacOS/Grid"
    fi
    BUILDER_PLATFORM="--mac"
    ;;
  *)
    echo "qualify-hosts: unsupported platform for packaged desktop build: $HOST_OS" >&2
    exit 1
    ;;
esac

if [[ "$SKIP_PACKAGE" -eq 0 || ! -x "$PACKAGED_EXE" ]]; then
  run_shard "04a-package-desktop" bash -c "
    set -euo pipefail
    scripts/compile-desktop.sh app/desktop
    scripts/stage-desktop-ui.sh --build
    cd app/desktop
    CSC_IDENTITY_AUTO_DISCOVERY=false pnpm exec electron-builder $BUILDER_PLATFORM dir --publish never --config.extraMetadata.version=0.0.0-qual --config.mac.notarize=false
  "
fi

if [[ ! -x "$PACKAGED_EXE" ]]; then
  echo "qualify-hosts: expected packaged desktop binary at $PACKAGED_EXE" >&2
  exit 1
fi
export GRID_DESKTOP_EXECUTABLE="$PACKAGED_EXE"
export GRID_DESKTOP_REQUIRE_PACKAGED=1

run_with_display() {
  if [[ "$HOST_OS" == "Linux" && -z "${DISPLAY:-}" ]] && command -v xvfb-run >/dev/null 2>&1; then
    xvfb-run -a "$@"
  else
    "$@"
  fi
}

run_shard "04b-packaged-desktop-qualification" \
  run_with_display node scripts/run-check.mjs pnpm --dir app/desktop exec playwright test tests/e2e/host-qualification.spec.ts --retries=0 --reporter=list

# ── Shard 5: Extended Desktop Transport/Registry E2E & Frontend Host Workflows
if [[ "$QUICK" -eq 0 ]]; then
  run_shard "05-desktop-transport-registry-e2e" \
    run_with_display node scripts/run-check.mjs pnpm --dir app/desktop exec playwright test \
      tests/e2e/tailnet-desktop-integration.spec.ts \
      tests/e2e/registry-v2-cutover.spec.ts \
      --retries=0 --reporter=list

  run_shard "06-frontend-host-workflows" bash -c '
    set -euo pipefail
    cd app/frontend
    pnpm exec tsc --noEmit
    pnpm exec vitest run \
      src/components/settings-remote-panel.test.tsx \
      src/lib/host-workflows.test.ts \
      src/components/desktop-shell/bundled-host-status.test.tsx \
      src/contexts/grid-v2-workspace-context.test.tsx \
      src/components/desktop-shell/open-link-dialog.test.tsx \
      src/components/grid/v2/grid-v2-entry.test.tsx \
      src/lib/gmux/grid-mux.test.ts
  '
fi

# ── Emit Per-Platform Summary Markdown & JSON ───────────────────────────────
MISSING_MACOS="true"
MISSING_LINUX="false"
if [[ "$HOST_OS" == "Darwin" ]]; then
  MISSING_MACOS="false"
  MISSING_LINUX="true"
fi

{
  echo "# SHL-235 Host Linking & Embedded Tailscale Qualification Report"
  echo
  echo "- **Date (UTC):** $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "- **Platform:** \`$HOST_OS/$HOST_ARCH\` (kernel \`$HOST_KERNEL\`)"
  echo "- **Toolchains:** Go \`$GO_VER\`, Node \`$NODE_VER\`"
  echo "- **Packaged Desktop Binary:** \`$PACKAGED_EXE\`"
  echo "- **Overall Status:** $([[ "$OVERALL_RC" -eq 0 ]] && echo "PASS (isolated rig; full qualification remains OPEN pending missing runs below)" || echo "FAIL (exit $OVERALL_RC)")"
  echo
  echo "## Shard Results"
  echo
  echo "| Shard | Status | Duration |"
  echo "|---|---|---|"
  for i in "${!SHARD_NAMES[@]}"; do
    printf '| `%s` | %s | %s |\n' "${SHARD_NAMES[$i]}" "${SHARD_STATUSES[$i]}" "${SHARD_DURATIONS[$i]}"
  done
  echo
  echo "## Real vs Simulated Boundary"
  echo
  echo "- **Real:** Packaged Grid Desktop binary (\`app.isPackaged === true\`), compiled \`grid\` CLI and \`gridd\` binaries, staged Grid Pages \`/link\` script (\`scripts/stage-pages.sh --force-link\`), SHA256-verified Grid + pinned \`gmux\` archives, isolated \`serverboot.Run\` OS processes, \`tailnet.Manager\`, \`WhoIsMiddleware\`, \`TransportServer\` HTTP \`CONNECT\` proxy, 0600 \`tailnet-transport.json\` rotation, \`DestinationPolicy\`, end-to-end TLS/SNI/x509 verification, \`hosts.yaml\` v2 locking, real \`gmux\` PTY shells, and trap \`tailscale\` binary on \`PATH\` confirming zero system Tailscale calls."
  echo "- **Simulated:** \`qualSimulatedTailnetBackend\` simulates only the embedded \`tsnet\` control-plane/WireGuard transport over local TCP with a synthetic test PKI CA for \`*.tail1234.ts.net\` (no live credentials or production tailnet enrollment)."
  echo
  echo "## Missing Runs (Full Qualification Gate Remains Open)"
  echo
  echo "- [ ] **Real disposable tailnet run:** Two separate VMs + desktop host on an approved disposable tailnet via real \`tsnet\`, Tailscale control plane, and Let's Encrypt HTTPS certs with system Tailscale uninstalled on all machines."
  if [[ "$MISSING_MACOS" == "true" ]]; then
    echo "- [ ] **Packaged macOS desktop run:** \`Grid.app\` / DMG on macOS (arm64/x64) with launchd supervision, macOS \`userData\` paths, and \`grid://\` handoff."
  fi
  if [[ "$MISSING_LINUX" == "true" ]]; then
    echo "- [ ] **Packaged Linux desktop run:** \`grid-desktop\` AppImage/unpacked package on Linux with systemd user supervision."
  fi
  echo
  echo "## Evidence Artifacts"
  echo
  echo "- CLI Transcript: \`$OUT_DIR/cli-transcript.txt\`"
  echo "- Shell Screenshots: \`$OUT_DIR/shell-evidence/\`"
  echo "- Shard Logs: \`$OUT_DIR/logs/\`"
} > "$OUT_DIR/summary.md"

HOST_OS="$HOST_OS" HOST_ARCH="$HOST_ARCH" HOST_KERNEL="$HOST_KERNEL" \
  GO_VER="$GO_VER" NODE_VER="$NODE_VER" PACKAGED_EXE="$PACKAGED_EXE" \
  MISSING_MACOS="$MISSING_MACOS" MISSING_LINUX="$MISSING_LINUX" \
  OVERALL_RC="$OVERALL_RC" OUT_DIR="$OUT_DIR" \
  node -e '
  const fs = require("fs");
  const names = process.argv[1].split("\n").filter(Boolean);
  const statuses = process.argv[2].split("\n").filter(Boolean);
  const durations = process.argv[3].split("\n").filter(Boolean);
  const report = {
    issue: "SHL-235",
    timestampUtc: new Date().toISOString(),
    platform: {
      os: process.env.HOST_OS,
      arch: process.env.HOST_ARCH,
      kernel: process.env.HOST_KERNEL,
      go: process.env.GO_VER,
      node: process.env.NODE_VER,
    },
    packagedDesktopExecutable: process.env.PACKAGED_EXE,
    simulatedComponents: ["tsnet control-plane / WireGuard mesh (qualSimulatedTailnetBackend + synthetic PKI)"],
    missingRunsKeepingQualificationOpen: [
      "real_disposable_tailnet",
      ...(process.env.MISSING_MACOS === "true" ? ["packaged_macos_desktop"] : []),
      ...(process.env.MISSING_LINUX === "true" ? ["packaged_linux_desktop"] : []),
    ],
    overallPass: process.env.OVERALL_RC === "0",
    shards: names.map((name, i) => ({ name, status: statuses[i], duration: durations[i] })),
  };
  fs.writeFileSync(process.env.OUT_DIR + "/results.json", JSON.stringify(report, null, 2) + "\n");
' "$(printf '%s\n' "${SHARD_NAMES[@]}")" \
  "$(printf '%s\n' "${SHARD_STATUSES[@]}")" \
  "$(printf '%s\n' "${SHARD_DURATIONS[@]}")"

echo "=== Summary written to $OUT_DIR/summary.md ==="
cat "$OUT_DIR/summary.md"
exit "$OVERALL_RC"
