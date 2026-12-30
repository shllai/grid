// Deterministic, auto-discovering runtime-balanced sharder for web E2E specs.
// Replaces Playwright's cumulative test-count sharding (--shard=i/n) in CI,
// which concentrates settings-agents.spec.ts (42 tests) into one heavy shard
// while leaving adjacent shards with 0 tests.
import { readdirSync } from "node:fs";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

export const DEFAULT_SPEC_DIR = "app/frontend/tests/e2e";
export const DEFAULT_WEIGHT_SEC = 15;

// Calibrated single-worker seconds per spec. Unlisted specs are discovered
// automatically and assigned DEFAULT_WEIGHT_SEC so newly added specs are never
// silently dropped.
export const SPEC_WEIGHTS_SEC = Object.freeze({
  "settings-agents.spec.ts": 115,
  "plan-dag.spec.ts": 55,
  "plan-clear-queue.spec.ts": 32,
  "settings-dialog.spec.ts": 26,
  "grid-terminal.spec.ts": 25,
  "grid-workspace.spec.ts": 24,
  "telemetry-notice.spec.ts": 18,
  "settings-remote.spec.ts": 16,
  "host-system-card.spec.ts": 16,
  "announcements.spec.ts": 15,
  "grid-sidebar.spec.ts": 14,
  "grid-surface-polish.spec.ts": 14,
  "present-viewer.spec.ts": 13,
  "workspace-launcher.spec.ts": 12,
  "major-update-confirm.spec.ts": 12,
  "settings-agent-clis.spec.ts": 12,
  "settings-agent-mcp.spec.ts": 11,
  "mobile-layout.spec.ts": 10,
  "grid-chrome-parity.spec.ts": 10,
  "grid-host-overview.spec.ts": 10,
  "tooltips.spec.ts": 9,
  "openai-mcp.spec.ts": 9,
  "linear-auth.spec.ts": 9,
  "update-chip-watch.spec.ts": 9,
  "restart-menu.spec.ts": 8,
  "restart-menu-dev.spec.ts": 8,
  "top-bar-refresh.spec.ts": 8,
  "top-bar-persistence.spec.ts": 8,
  "create-workspace-at-folder.spec.ts": 8,
  "control-gallery.spec.ts": 7,
  "connection-budget.spec.ts": 7,
  "pwa-assets.spec.ts": 6,
  "telemetry.spec.ts": 6,
  "host-health-home.spec.ts": 6,
  "grid-pure-gmux.spec.ts": 6,
  // @perf-tagged: skipped by default grepInvert in CI, kept in partition so
  // 100% of *.spec.ts files are accounted for (and exercised when GRID_E2E_PERF=1).
  "grid-terminal-perf.spec.ts": 1,
});

export function discoverSpecs(specDir = DEFAULT_SPEC_DIR) {
  return readdirSync(resolve(specDir))
    .filter((name) => name.endsWith(".spec.ts"))
    .sort();
}

export function specWeight(name, weights = SPEC_WEIGHTS_SEC, defaultWeight = DEFAULT_WEIGHT_SEC) {
  return Object.prototype.hasOwnProperty.call(weights, name) ? weights[name] : defaultWeight;
}

function compareCodeUnits(a, b) {
  return a < b ? -1 : a > b ? 1 : 0;
}

// Simulate Playwright's file-level worker pool (LPT across `workers` rigs) to
// estimate a shard's wall-clock Playwright duration.
export function estimateMakespan(specNames, workers = 2, weights = SPEC_WEIGHTS_SEC, defaultWeight = DEFAULT_WEIGHT_SEC) {
  const count = Math.max(1, Number(workers) || 1);
  const loads = new Array(count).fill(0);
  const sorted = [...specNames].sort((a, b) => {
    const diff = specWeight(b, weights, defaultWeight) - specWeight(a, weights, defaultWeight);
    return diff !== 0 ? diff : compareCodeUnits(a, b);
  });
  for (const name of sorted) {
    let minIdx = 0;
    for (let i = 1; i < loads.length; i++) {
      if (loads[i] < loads[minIdx]) minIdx = i;
    }
    loads[minIdx] += specWeight(name, weights, defaultWeight);
  }
  return Math.max(0, ...loads);
}

export function parsePositiveInt(raw, label) {
  if (!/^\d+$/.test(String(raw))) {
    throw new Error(`${label} must be a positive integer, got '${raw}'`);
  }
  const value = Number.parseInt(String(raw), 10);
  if (value < 1) {
    throw new Error(`${label} must be >= 1, got '${raw}'`);
  }
  return value;
}

export function parseShardArg(raw) {
  const match = /^(\d+)\/(\d+)$/.exec(String(raw));
  if (!match) {
    throw new Error(`invalid shard '${raw}' (expected <index>/<total>, e.g. 1/5)`);
  }
  const index = Number.parseInt(match[1], 10);
  const total = Number.parseInt(match[2], 10);
  if (total < 1 || index < 1 || index > total) {
    throw new Error(`shard '${raw}' out of range (expected 1 <= index <= total)`);
  }
  return { index, total };
}

// LPT bin-packing across `total` shards by total spec weight (ties broken by
// spec count, then shard index). Each shard's output list is sorted by
// descending weight (then lexicographically) so Playwright schedules the
// heaviest spec file first on Worker 0.
export function partitionSpecs(specs, total, options = {}) {
  const {
    workers = 2,
    weights = SPEC_WEIGHTS_SEC,
    defaultWeight = DEFAULT_WEIGHT_SEC,
  } = options;
  const totalShards = parsePositiveInt(total, "total shards");
  const uniqueSpecs = [...new Set(specs)];
  if (uniqueSpecs.length !== specs.length) {
    throw new Error("duplicate spec names in input");
  }
  if (totalShards > uniqueSpecs.length) {
    throw new Error(`total shards (${totalShards}) exceeds spec count (${uniqueSpecs.length})`);
  }

  const ordered = uniqueSpecs.sort((a, b) => {
    const diff = specWeight(b, weights, defaultWeight) - specWeight(a, weights, defaultWeight);
    return diff !== 0 ? diff : compareCodeUnits(a, b);
  });

  const shards = Array.from({ length: totalShards }, (_, idx) => ({
    index: idx + 1,
    specs: [],
    totalWeight: 0,
    estimatedMakespan: 0,
  }));

  for (const name of ordered) {
    const w = specWeight(name, weights, defaultWeight);
    let best = shards[0];
    for (let i = 1; i < shards.length; i++) {
      const candidate = shards[i];
      if (
        candidate.totalWeight < best.totalWeight ||
        (candidate.totalWeight === best.totalWeight && candidate.specs.length < best.specs.length)
      ) {
        best = candidate;
      }
    }
    best.specs.push(name);
    best.totalWeight += w;
  }

  for (const shard of shards) {
    shard.estimatedMakespan = estimateMakespan(shard.specs, workers, weights, defaultWeight);
  }
  return shards;
}

export function verifyPartition(specs, total, options = {}) {
  const shards = partitionSpecs(specs, total, options);
  const seen = new Set();
  for (const shard of shards) {
    if (shard.specs.length === 0) {
      throw new Error(`shard ${shard.index}/${total} is empty`);
    }
    for (const name of shard.specs) {
      if (seen.has(name)) {
        throw new Error(`spec '${name}' duplicated across shards`);
      }
      seen.add(name);
    }
  }
  const missing = specs.filter((name) => !seen.has(name));
  if (missing.length > 0) {
    throw new Error(`missing specs from partition: ${missing.join(", ")}`);
  }
  return shards;
}

function main(argv) {
  const [flag, value, ...rest] = argv;
  let specDir = DEFAULT_SPEC_DIR;
  let workers = 2;
  for (let i = 0; i < rest.length; i++) {
    if (rest[i] === "--dir" && rest[i + 1]) {
      specDir = rest[++i];
    } else if (rest[i] === "--workers" && rest[i + 1]) {
      workers = parsePositiveInt(rest[++i], "--workers");
    } else {
      throw new Error(`unknown argument '${rest[i]}'`);
    }
  }

  const specs = discoverSpecs(specDir);
  if (flag === "--list") {
    const { index, total } = parseShardArg(value);
    const shards = verifyPartition(specs, total, { workers });
    for (const name of shards[index - 1].specs) {
      console.log(`tests/e2e/${name}`);
    }
    return;
  }

  if (flag === "--summary") {
    const total = parsePositiveInt(value, "total shards");
    const shards = verifyPartition(specs, total, { workers });
    const makespans = shards.map((s) => s.estimatedMakespan);
    for (const s of shards) {
      console.log(
        `shard ${s.index}/${total}: ${String(s.specs.length).padStart(2)} specs · ` +
          `weight ${String(s.totalWeight).padStart(3)}s · ` +
          `est ${String(s.estimatedMakespan).padStart(3)}s (${workers}w) · ${s.specs.join(", ")}`,
      );
    }
    console.log(
      `total=${specs.length} specs · max=${Math.max(...makespans)}s · min=${Math.min(...makespans)}s · ` +
        `sum_makespan=${makespans.reduce((a, b) => a + b, 0)}s`,
    );
    return;
  }

  if (flag === "--verify") {
    const total = parsePositiveInt(value, "total shards");
    const shards = verifyPartition(specs, total, { workers });
    console.log(`verified ${specs.length} specs across ${shards.length} non-empty disjoint shards`);
    return;
  }

  throw new Error(
    "usage: node scripts/e2e-shard.mjs (--list <i/n> | --summary <n> | --verify <n>) [--dir <path>] [--workers <w>]",
  );
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    main(process.argv.slice(2));
  } catch (err) {
    console.error(`[e2e-shard] ${err.message}`);
    process.exit(1);
  }
}
