import type {
  PlanBucket,
  PlanIssue,
  PlanMilestone,
  PlanProjectPolicy,
} from "@/api/client";
import { normalizeBucket } from "./plan-buckets";

export const NODE_WIDTH = 196;
export const NODE_HEIGHT = 96;
export const WAVE_GAP_X = 236;
export const ROW_GAP_Y = 22;
export const CANVAS_PAD_X = 28;
export const CANVAS_PAD_Y = 44;
export const CONTAINER_HDR_H = 68;
export const CONTAINER_PAD_X = 14;
export const CONTAINER_PAD_BOTTOM = 14;

export const UNASSIGNED_MILESTONE_ID = "__unassigned__";
export const MILESTONE_HDR_H = 44;
export const MILESTONE_PAD_X = 18;
export const MILESTONE_PAD_TOP = 12;
export const MILESTONE_PAD_BOTTOM = 18;
export const MILESTONE_GAP_Y = 26;
export const COLLAPSED_MILESTONE_WIDTH = 276;
export const COLLAPSED_MILESTONE_HEIGHT = 92;

export type DagEdgeStatus = "satisfied" | "stacked" | "canceled" | "pending";

export interface DagNodeLayout {
  issue: PlanIssue;
  bucket: PlanBucket;
  wave: number;
  x: number;
  y: number;
  width: number;
  height: number;
  parentKey?: string;
  milestoneId?: string;
}

export interface DagContainerLayout {
  issue: PlanIssue;
  bucket: PlanBucket;
  minWave: number;
  maxWave: number;
  x: number;
  y: number;
  width: number;
  height: number;
  childKeys: string[];
  doneCount: number;
  totalCount: number;
  milestoneId?: string;
}

export interface DagMilestoneProgress {
  totalCount: number;
  doneCount: number;
  readyCount: number;
  runningCount: number;
  inReviewCount: number;
  waitingCapacityCount: number;
  needsYouCount: number;
  backlogCount: number;
  blockedCount: number;
  canceledCount: number;
}

export interface DagMilestoneLayout {
  id: string;
  name: string;
  description?: string;
  targetDate?: string;
  collapsed: boolean;
  x: number;
  y: number;
  width: number;
  height: number;
  minWave: number;
  maxWave: number;
  issueKeys: string[];
  progress: DagMilestoneProgress;
  incomingBlockerCount?: number;
  outgoingBlockedCount?: number;
}

export interface DagBundledEdgePair {
  fromKey: string;
  toKey: string;
  status: DagEdgeStatus;
}

export interface DagEdgeLayout {
  id: string;
  fromKey: string;
  toKey: string;
  status: DagEdgeStatus;
  d: string;
  midX: number;
  midY: number;
  bundledCount?: number;
  bundledPairs?: DagBundledEdgePair[];
  fromMilestoneId?: string;
  toMilestoneId?: string;
}

export interface DagWaveColumn {
  wave: number;
  x: number;
  nodeKeys: string[];
}

export interface DagLayoutResult {
  nodes: DagNodeLayout[];
  containers: DagContainerLayout[];
  milestones: DagMilestoneLayout[];
  edges: DagEdgeLayout[];
  waves: DagWaveColumn[];
  width: number;
  height: number;
}

export interface ComputeDagLayoutOptions {
  /** When false, hides non-blocking CANCELED issues and canceled-only CONTAINER frames. Defaults to true. */
  showCanceled?: boolean;
  /** Native Linear Project Milestones for 3-layer Milestone -> Parent -> Leaf grouping. */
  milestones?: readonly PlanMilestone[];
  /** Milestone IDs currently collapsed in this Plan view. */
  collapsedMilestoneIds?: ReadonlySet<string>;
}

interface RectBox {
  x: number;
  y: number;
  width: number;
  height: number;
}

const EDGE_STATUS_RANK: Readonly<Record<DagEdgeStatus, number>> = {
  satisfied: 1,
  stacked: 2,
  pending: 3,
  canceled: 4,
};

export function milestoneSummaryTargetKey(milestoneId: string): string {
  return `__ms__:${milestoneId}`;
}

function isOpenNonTerminal(issue: PlanIssue): boolean {
  const bucket = normalizeBucket(issue);
  if (bucket === "DONE" || bucket === "CANCELED") return false;
  return (
    issue.canonical_state !== "Done" &&
    issue.canonical_state !== "Canceled" &&
    issue.canonical_state !== "Duplicate"
  );
}

/**
 * Filter plan issues for display when CANCELED issues are hidden.
 * Retains any CANCELED issue blocking an open non-terminal issue (fail-closed
 * `canceled_edge`) and prunes CONTAINER parents whose only children in the
 * graph are hidden canceled issues.
 */
export function filterVisiblePlanIssues(
  issues: readonly PlanIssue[],
  showCanceled: boolean,
): PlanIssue[] {
  if (showCanceled || issues.length === 0) {
    return [...issues];
  }

  const byKey = new Map<string, PlanIssue>();
  for (const issue of issues) {
    byKey.set(issue.identifier, issue);
  }

  const retainedCanceledKeys = new Set<string>();
  for (const issue of issues) {
    if (!isOpenNonTerminal(issue)) continue;
    for (const blockerKey of issue.blocked_by ?? []) {
      const blocker = byKey.get(blockerKey);
      if (blocker && normalizeBucket(blocker) === "CANCELED") {
        retainedCanceledKeys.add(blockerKey);
      }
    }
    for (const blockerKey of issue.canceled_blockers ?? []) {
      const blocker = byKey.get(blockerKey);
      if (blocker && normalizeBucket(blocker) === "CANCELED") {
        retainedCanceledKeys.add(blockerKey);
      }
    }
  }

  const hiddenKeys = new Set<string>();
  for (const issue of issues) {
    if (normalizeBucket(issue) === "CANCELED" && !retainedCanceledKeys.has(issue.identifier)) {
      hiddenKeys.add(issue.identifier);
    }
  }

  const rawChildrenByParent = new Map<string, PlanIssue[]>();
  for (const issue of issues) {
    if (issue.parent_key && byKey.has(issue.parent_key) && issue.parent_key !== issue.identifier) {
      const list = rawChildrenByParent.get(issue.parent_key) ?? [];
      list.push(issue);
      rawChildrenByParent.set(issue.parent_key, list);
    }
  }

  let changed = true;
  while (changed) {
    changed = false;
    for (const [parentKey, children] of rawChildrenByParent.entries()) {
      if (hiddenKeys.has(parentKey)) continue;
      if (children.length > 0 && children.every((child) => hiddenKeys.has(child.identifier))) {
        hiddenKeys.add(parentKey);
        changed = true;
      }
    }
  }

  return issues.filter((issue) => !hiddenKeys.has(issue.identifier));
}

type Interval = [number, number];

function effectiveRepo(issue: PlanIssue, policy?: PlanProjectPolicy): string {
  return (issue.repo || policy?.default_repo || "").trim().toLowerCase();
}

/** Mirrors Go's `linear.blockerSatisfied` semantics for edge styling. */
export function classifyBlockerEdge(
  blocker: PlanIssue,
  dependent: PlanIssue,
  policy?: PlanProjectPolicy,
): DagEdgeStatus {
  if (blocker.canonical_state === "Canceled" || blocker.canonical_state === "Duplicate") {
    return "canceled";
  }
  if (blocker.canonical_state === "Done") {
    return "satisfied";
  }
  if (
    blocker.canonical_state === "In Review" &&
    blocker.kind === "build" &&
    dependent.kind === "build"
  ) {
    const br = effectiveRepo(blocker, policy);
    const dr = effectiveRepo(dependent, policy);
    const mode = (dependent.mode || policy?.merge_mode || "cherry-pick-ladder").toLowerCase();
    if (br && dr && br === dr && (mode === "stacked-prs" || mode === "cherry-pick-ladder")) {
      return "stacked";
    }
  }
  return "pending";
}

function findFreeY(
  occupiedByWave: Map<number, Interval[]>,
  startWave: number,
  endWave: number,
  height: number,
  minY: number = CANVAS_PAD_Y,
): number {
  let y = minY;
  const intervals: Interval[] = [];
  for (let w = startWave; w <= endWave; w++) {
    const list = occupiedByWave.get(w);
    if (list) intervals.push(...list);
  }
  intervals.sort((a, b) => a[0] - b[0]);
  for (const [oy1, oy2] of intervals) {
    if (y + height + ROW_GAP_Y <= oy1) break;
    if (y < oy2 + ROW_GAP_Y) {
      y = oy2 + ROW_GAP_Y;
    }
  }
  return y;
}

function occupyY(
  occupiedByWave: Map<number, Interval[]>,
  startWave: number,
  endWave: number,
  y1: number,
  y2: number,
): void {
  for (let w = startWave; w <= endWave; w++) {
    const list = occupiedByWave.get(w) ?? [];
    list.push([y1, y2]);
    occupiedByWave.set(w, list);
  }
}

function compareIdentifiers(a: string, b: string): number {
  return a.localeCompare(b, undefined, { numeric: true });
}

function buildEdgeGeometry(from: RectBox, to: RectBox): { d: string; midX: number; midY: number } {
  const x1 = from.x + from.width;
  const y1 = from.y + from.height / 2;
  const x2 = to.x - 2;
  const y2 = to.y + to.height / 2;
  if (x2 >= x1) {
    const dx = Math.max(24, (x2 - x1) * 0.44);
    const c1x = x1 + dx;
    const c2x = x2 - dx;
    // Cubic Bézier midpoint at t = 0.5
    const midX = 0.125 * x1 + 0.375 * c1x + 0.375 * c2x + 0.125 * x2;
    const midY = 0.5 * (y1 + y2);
    return {
      d: `M ${x1} ${y1} C ${c1x} ${y1}, ${c2x} ${y2}, ${x2} ${y2}`,
      midX,
      midY,
    };
  }
  // Back-edge or cross-lane reverse edge: loop cleanly above so arrowheads remain legible.
  const loopOffset = 48;
  const ctrlY = Math.min(y1, y2) - loopOffset;
  const c1x = x1 + 36;
  const c2x = x2 - 36;
  const midX = 0.125 * x1 + 0.375 * c1x + 0.375 * c2x + 0.125 * x2;
  const midY = 0.125 * y1 + 0.375 * ctrlY + 0.375 * ctrlY + 0.125 * y2;
  return {
    d: `M ${x1} ${y1} C ${c1x} ${ctrlY}, ${c2x} ${ctrlY}, ${x2} ${y2}`,
    midX,
    midY,
  };
}

function computeMilestoneProgress(
  issues: readonly PlanIssue[],
  containerKeys: ReadonlySet<string>,
): DagMilestoneProgress {
  const progress: DagMilestoneProgress = {
    totalCount: 0,
    doneCount: 0,
    readyCount: 0,
    runningCount: 0,
    inReviewCount: 0,
    waitingCapacityCount: 0,
    needsYouCount: 0,
    backlogCount: 0,
    blockedCount: 0,
    canceledCount: 0,
  };
  for (const iss of issues) {
    if (containerKeys.has(iss.identifier)) continue;
    progress.totalCount++;
    const bk = normalizeBucket(iss);
    if (bk === "DONE") progress.doneCount++;
    else if (bk === "AI_READY") progress.readyCount++;
    else if (bk === "AI_RUNNING") progress.runningCount++;
    else if (bk === "IN_REVIEW") progress.inReviewCount++;
    else if (bk === "WAITING_CAPACITY") progress.waitingCapacityCount++;
    else if (bk === "HITL_ACTIONABLE") progress.needsYouCount++;
    else if (bk === "BACKLOG") progress.backlogCount++;
    else if (bk === "BLOCKED") progress.blockedCount++;
    else if (bk === "CANCELED") progress.canceledCount++;
  }
  return progress;
}

function placeIssueSubset(params: {
  subset: readonly PlanIssue[];
  containerKeys: ReadonlySet<string>;
  childrenByParent: ReadonlyMap<string, PlanIssue[]>;
  waveMemo: ReadonlyMap<string, number>;
  startY: number;
  milestoneId?: string;
}): {
  nodes: DagNodeLayout[];
  containers: DagContainerLayout[];
  minX: number;
  maxRight: number;
  maxBottom: number;
  minWave: number;
  maxWave: number;
} {
  const { subset, containerKeys, childrenByParent, waveMemo, startY, milestoneId } = params;
  const subsetKeySet = new Set(subset.map((i) => i.identifier));
  const occupiedByWave = new Map<number, Interval[]>();
  const containers: DagContainerLayout[] = [];
  const nodes: DagNodeLayout[] = [];
  const nodeByKey = new Map<string, DagNodeLayout>();

  const sortedContainers = subset
    .filter((i) => containerKeys.has(i.identifier))
    .sort((a, b) => {
      const aKids = (childrenByParent.get(a.identifier) ?? []).filter((k) =>
        subsetKeySet.has(k.identifier),
      );
      const bKids = (childrenByParent.get(b.identifier) ?? []).filter((k) =>
        subsetKeySet.has(k.identifier),
      );
      const aMin =
        aKids.length > 0
          ? Math.min(...aKids.map((k) => waveMemo.get(k.identifier) ?? 0))
          : waveMemo.get(a.identifier) ?? 0;
      const bMin =
        bKids.length > 0
          ? Math.min(...bKids.map((k) => waveMemo.get(k.identifier) ?? 0))
          : waveMemo.get(b.identifier) ?? 0;
      return aMin - bMin || compareIdentifiers(a.identifier, b.identifier);
    });

  for (const parent of sortedContainers) {
    const kids = (childrenByParent.get(parent.identifier) ?? []).filter(
      (k) => subsetKeySet.has(k.identifier) && !containerKeys.has(k.identifier),
    );
    if (kids.length === 0) {
      const w = waveMemo.get(parent.identifier) ?? 0;
      const frameW = NODE_WIDTH + CONTAINER_PAD_X * 2;
      const frameH = CONTAINER_HDR_H + 28;
      const y = findFreeY(occupiedByWave, w, w, frameH, startY);
      const x = CANVAS_PAD_X + w * WAVE_GAP_X - CONTAINER_PAD_X;
      occupyY(occupiedByWave, w, w, y, y + frameH);
      containers.push({
        issue: parent,
        bucket: normalizeBucket(parent),
        minWave: w,
        maxWave: w,
        x,
        y,
        width: frameW,
        height: frameH,
        childKeys: [],
        doneCount: 0,
        totalCount: 0,
        ...(milestoneId ? { milestoneId } : {}),
      });
      continue;
    }

    const kidsByWave = new Map<number, PlanIssue[]>();
    let minWave = Infinity;
    let maxWave = -Infinity;
    for (const kid of kids) {
      const w = waveMemo.get(kid.identifier) ?? 0;
      if (w < minWave) minWave = w;
      if (w > maxWave) maxWave = w;
      const arr = kidsByWave.get(w) ?? [];
      arr.push(kid);
      kidsByWave.set(w, arr);
    }

    let maxKidsInWave = 1;
    for (const arr of kidsByWave.values()) {
      arr.sort((a, b) => compareIdentifiers(a.identifier, b.identifier));
      if (arr.length > maxKidsInWave) maxKidsInWave = arr.length;
    }

    const frameW = (maxWave - minWave) * WAVE_GAP_X + NODE_WIDTH + CONTAINER_PAD_X * 2;
    const frameH =
      CONTAINER_HDR_H +
      maxKidsInWave * NODE_HEIGHT +
      Math.max(0, maxKidsInWave - 1) * ROW_GAP_Y +
      CONTAINER_PAD_BOTTOM;
    const frameY = findFreeY(occupiedByWave, minWave, maxWave, frameH, startY);
    const frameX = CANVAS_PAD_X + minWave * WAVE_GAP_X - CONTAINER_PAD_X;
    occupyY(occupiedByWave, minWave, maxWave, frameY, frameY + frameH);

    for (const [w, arr] of kidsByWave.entries()) {
      arr.forEach((kid, idx) => {
        const node: DagNodeLayout = {
          issue: kid,
          bucket: normalizeBucket(kid),
          wave: w,
          x: CANVAS_PAD_X + w * WAVE_GAP_X,
          y: frameY + CONTAINER_HDR_H + idx * (NODE_HEIGHT + ROW_GAP_Y),
          width: NODE_WIDTH,
          height: NODE_HEIGHT,
          parentKey: parent.identifier,
          ...(milestoneId ? { milestoneId } : {}),
        };
        nodes.push(node);
        nodeByKey.set(kid.identifier, node);
      });
    }

    const doneCount = kids.filter((k) => normalizeBucket(k) === "DONE").length;
    containers.push({
      issue: parent,
      bucket: normalizeBucket(parent),
      minWave,
      maxWave,
      x: frameX,
      y: frameY,
      width: frameW,
      height: frameH,
      childKeys: kids.map((k) => k.identifier),
      doneCount,
      totalCount: kids.length,
      ...(milestoneId ? { milestoneId } : {}),
    });
  }

  const standaloneLeaves = subset
    .filter((i) => !containerKeys.has(i.identifier) && !nodeByKey.has(i.identifier))
    .sort((a, b) => {
      const wa = waveMemo.get(a.identifier) ?? 0;
      const wb = waveMemo.get(b.identifier) ?? 0;
      if (wa !== wb) return wa - wb;
      const ua = a.unlock_count ?? 0;
      const ub = b.unlock_count ?? 0;
      if (ua !== ub) return ub - ua;
      return compareIdentifiers(a.identifier, b.identifier);
    });

  for (const leaf of standaloneLeaves) {
    const w = waveMemo.get(leaf.identifier) ?? 0;
    const y = findFreeY(occupiedByWave, w, w, NODE_HEIGHT, startY);
    const x = CANVAS_PAD_X + w * WAVE_GAP_X;
    occupyY(occupiedByWave, w, w, y, y + NODE_HEIGHT);
    const node: DagNodeLayout = {
      issue: leaf,
      bucket: normalizeBucket(leaf),
      wave: w,
      x,
      y,
      width: NODE_WIDTH,
      height: NODE_HEIGHT,
      parentKey:
        leaf.parent_key && containerKeys.has(leaf.parent_key) ? leaf.parent_key : undefined,
      ...(milestoneId ? { milestoneId } : {}),
    };
    nodes.push(node);
    nodeByKey.set(leaf.identifier, node);
  }

  let minX = Infinity;
  let maxRight = 0;
  let maxBottom = startY;
  let minWave = Infinity;
  let maxWave = 0;

  for (const n of nodes) {
    minX = Math.min(minX, n.x);
    maxRight = Math.max(maxRight, n.x + n.width);
    maxBottom = Math.max(maxBottom, n.y + n.height);
    minWave = Math.min(minWave, n.wave);
    maxWave = Math.max(maxWave, n.wave);
  }
  for (const c of containers) {
    minX = Math.min(minX, c.x);
    maxRight = Math.max(maxRight, c.x + c.width);
    maxBottom = Math.max(maxBottom, c.y + c.height);
    minWave = Math.min(minWave, c.minWave);
    maxWave = Math.max(maxWave, c.maxWave);
  }
  if (!Number.isFinite(minX)) minX = CANVAS_PAD_X;
  if (!Number.isFinite(minWave)) minWave = 0;

  return { nodes, containers, minX, maxRight, maxBottom, minWave, maxWave };
}

/**
 * Deterministic left-to-right topological wave layout with optional 3-layer
 * native Linear Milestone grouping (collapsible with cross-milestone `blocks`
 * edge bundling), dashed Parent CONTAINER frames, and cycle-safe longest-path
 * wave assignment. `issue.related` links are strictly excluded from edges.
 */
export function computeDagLayout(
  issues: readonly PlanIssue[],
  policy?: PlanProjectPolicy,
  options?: ComputeDagLayoutOptions,
): DagLayoutResult {
  const visibleIssues = filterVisiblePlanIssues(issues, options?.showCanceled ?? true);
  if (visibleIssues.length === 0) {
    return {
      nodes: [],
      containers: [],
      milestones: [],
      edges: [],
      waves: [],
      width: 0,
      height: 0,
    };
  }

  const byKey = new Map<string, PlanIssue>();
  for (const issue of visibleIssues) {
    byKey.set(issue.identifier, issue);
  }

  const childrenByParent = new Map<string, PlanIssue[]>();
  for (const issue of visibleIssues) {
    if (issue.parent_key && byKey.has(issue.parent_key) && issue.parent_key !== issue.identifier) {
      const list = childrenByParent.get(issue.parent_key) ?? [];
      list.push(issue);
      childrenByParent.set(issue.parent_key, list);
    }
  }

  const containerKeys = new Set<string>();
  for (const issue of visibleIssues) {
    const bucket = normalizeBucket(issue);
    if (
      bucket === "CONTAINER" ||
      issue.has_sub_issues ||
      (childrenByParent.get(issue.identifier)?.length ?? 0) > 0
    ) {
      containerKeys.add(issue.identifier);
    }
  }

  // Topological waves strictly follow `blocked_by` (`blocks` edges), never `related`.
  const waveMemo = new Map<string, number>();
  const visiting = new Set<string>();

  const computeWave = (key: string): number => {
    const cached = waveMemo.get(key);
    if (cached !== undefined) return cached;
    if (visiting.has(key)) return 0; // Break cycle safely.
    const issue = byKey.get(key);
    if (!issue) return 0;
    visiting.add(key);
    let maxParentWave = -1;
    for (const blockerKey of issue.blocked_by ?? []) {
      if (blockerKey === key || !byKey.has(blockerKey)) continue;
      if (visiting.has(blockerKey)) continue;
      const w = computeWave(blockerKey);
      if (w > maxParentWave) maxParentWave = w;
    }
    visiting.delete(key);
    const wave = maxParentWave + 1;
    waveMemo.set(key, wave);
    return wave;
  };

  for (const issue of visibleIssues) {
    computeWave(issue.identifier);
  }

  const rawMilestones = options?.milestones ?? [];
  const collapsedSet = options?.collapsedMilestoneIds ?? new Set<string>();

  // ── 2-layer fallback when project defines zero native Milestones ─────────
  if (rawMilestones.length === 0) {
    const placed = placeIssueSubset({
      subset: visibleIssues,
      containerKeys,
      childrenByParent,
      waveMemo,
      startY: CANVAS_PAD_Y,
    });
    const nodeByKey = new Map(placed.nodes.map((n) => [n.issue.identifier, n]));

    const edges: DagEdgeLayout[] = [];
    for (const depNode of placed.nodes) {
      for (const blockerKey of depNode.issue.blocked_by ?? []) {
        const fromNode = nodeByKey.get(blockerKey);
        if (!fromNode) continue;
        const geom = buildEdgeGeometry(fromNode, depNode);
        edges.push({
          id: `${blockerKey}->${depNode.issue.identifier}`,
          fromKey: blockerKey,
          toKey: depNode.issue.identifier,
          status: classifyBlockerEdge(fromNode.issue, depNode.issue, policy),
          ...geom,
        });
      }
    }

    const waves = buildWaveColumns(placed.nodes, placed.containers);
    return {
      nodes: placed.nodes,
      containers: placed.containers,
      milestones: [],
      edges,
      waves,
      width: placed.maxRight + CANVAS_PAD_X,
      height: placed.maxBottom + CANVAS_PAD_Y,
    };
  }

  // ── 3-layer layout (Milestone -> Parent CONTAINER -> Leaf) ───────────────
  const milestoneMetaById = new Map<string, PlanMilestone>();
  const orderedMilestones = [...rawMilestones].sort((a, b) => {
    const sa = a.sort_order ?? 0;
    const sb = b.sort_order ?? 0;
    if (sa !== sb) return sa - sb;
    if (a.name !== b.name) return a.name.localeCompare(b.name);
    return a.id.localeCompare(b.id);
  });
  for (const m of orderedMilestones) {
    milestoneMetaById.set(m.id, m);
  }

  const issuesByMsId = new Map<string, PlanIssue[]>();
  const issueMsIdByKey = new Map<string, string>();
  const unassigned: PlanIssue[] = [];

  for (const iss of visibleIssues) {
    const msId = iss.milestone_id && milestoneMetaById.has(iss.milestone_id)
      ? iss.milestone_id
      : UNASSIGNED_MILESTONE_ID;
    issueMsIdByKey.set(iss.identifier, msId);
    if (msId === UNASSIGNED_MILESTONE_ID) {
      unassigned.push(iss);
    } else {
      const list = issuesByMsId.get(msId) ?? [];
      list.push(iss);
      issuesByMsId.set(msId, list);
    }
  }

  const groups: Array<{
    id: string;
    name: string;
    description?: string;
    targetDate?: string;
    issues: PlanIssue[];
  }> = [];

  for (const m of orderedMilestones) {
    const list = issuesByMsId.get(m.id) ?? [];
    if (list.length === 0) continue;
    groups.push({
      id: m.id,
      name: m.name,
      description: m.description,
      targetDate: m.target_date,
      issues: list,
    });
  }
  if (unassigned.length > 0) {
    groups.push({
      id: UNASSIGNED_MILESTONE_ID,
      name: "No milestone",
      issues: unassigned,
    });
  }

  const allNodes: DagNodeLayout[] = [];
  const allContainers: DagContainerLayout[] = [];
  const milestonesLayout: DagMilestoneLayout[] = [];
  const msBoxById = new Map<string, DagMilestoneLayout>();
  const nodeByKey = new Map<string, DagNodeLayout>();

  let nextMsY = CANVAS_PAD_Y;

  for (const grp of groups) {
    const collapsed = collapsedSet.has(grp.id);
    const progress = computeMilestoneProgress(grp.issues, containerKeys);
    const waveValues = grp.issues.map((i) => waveMemo.get(i.identifier) ?? 0);
    const grpMinWave = waveValues.length > 0 ? Math.min(...waveValues) : 0;
    const grpMaxWave = waveValues.length > 0 ? Math.max(...waveValues) : 0;

    if (collapsed) {
      const x = Math.max(
        MILESTONE_PAD_X,
        CANVAS_PAD_X + grpMinWave * WAVE_GAP_X - MILESTONE_PAD_X,
      );
      const y = nextMsY;
      const msLayout: DagMilestoneLayout = {
        id: grp.id,
        name: grp.name,
        description: grp.description,
        targetDate: grp.targetDate,
        collapsed: true,
        x,
        y,
        width: COLLAPSED_MILESTONE_WIDTH,
        height: COLLAPSED_MILESTONE_HEIGHT,
        minWave: grpMinWave,
        maxWave: grpMaxWave,
        issueKeys: grp.issues.map((i) => i.identifier),
        progress,
        incomingBlockerCount: 0,
        outgoingBlockedCount: 0,
      };
      milestonesLayout.push(msLayout);
      msBoxById.set(grp.id, msLayout);
      nextMsY = y + COLLAPSED_MILESTONE_HEIGHT + MILESTONE_GAP_Y;
      continue;
    }

    const innerStartY = nextMsY + MILESTONE_HDR_H + MILESTONE_PAD_TOP;
    const placed = placeIssueSubset({
      subset: grp.issues,
      containerKeys,
      childrenByParent,
      waveMemo,
      startY: innerStartY,
      milestoneId: grp.id,
    });

    const msX = Math.max(8, placed.minX - MILESTONE_PAD_X);
    const msY = nextMsY;
    const msW = Math.max(
      COLLAPSED_MILESTONE_WIDTH,
      placed.maxRight - msX + MILESTONE_PAD_X,
    );
    const msH = placed.maxBottom - msY + MILESTONE_PAD_BOTTOM;

    const msLayout: DagMilestoneLayout = {
      id: grp.id,
      name: grp.name,
      description: grp.description,
      targetDate: grp.targetDate,
      collapsed: false,
      x: msX,
      y: msY,
      width: msW,
      height: msH,
      minWave: placed.minWave,
      maxWave: placed.maxWave,
      issueKeys: grp.issues.map((i) => i.identifier),
      progress,
    };
    milestonesLayout.push(msLayout);
    msBoxById.set(grp.id, msLayout);

    for (const n of placed.nodes) {
      allNodes.push(n);
      nodeByKey.set(n.issue.identifier, n);
    }
    allContainers.push(...placed.containers);
    nextMsY = msY + msH + MILESTONE_GAP_Y;
  }

  // Build edges, hiding internal edges of collapsed milestones and bundling
  // cross-milestone edges anchored to collapsed summary cards.
  interface EdgeBundleAcc {
    id: string;
    fromKey: string;
    toKey: string;
    fromBox: RectBox;
    toBox: RectBox;
    status: DagEdgeStatus;
    pairs: DagBundledEdgePair[];
    fromMilestoneId: string;
    toMilestoneId: string;
  }
  const bundleMap = new Map<string, EdgeBundleAcc>();

  for (const depIssue of visibleIssues) {
    if (containerKeys.has(depIssue.identifier)) continue;
    const toMsId = issueMsIdByKey.get(depIssue.identifier) ?? UNASSIGNED_MILESTONE_ID;
    const toCollapsed = collapsedSet.has(toMsId);
    const toBox: RectBox | undefined = toCollapsed
      ? msBoxById.get(toMsId)
      : nodeByKey.get(depIssue.identifier);
    if (!toBox) continue;
    const effectiveToId = toCollapsed
      ? milestoneSummaryTargetKey(toMsId)
      : depIssue.identifier;

    for (const blockerKey of depIssue.blocked_by ?? []) {
      const blockerIssue = byKey.get(blockerKey);
      if (!blockerIssue || containerKeys.has(blockerKey)) continue;
      const fromMsId = issueMsIdByKey.get(blockerKey) ?? UNASSIGNED_MILESTONE_ID;

      // Hide strictly internal edges inside a collapsed Milestone.
      if (fromMsId === toMsId && collapsedSet.has(fromMsId)) {
        continue;
      }

      const fromCollapsed = collapsedSet.has(fromMsId);
      const fromBox: RectBox | undefined = fromCollapsed
        ? msBoxById.get(fromMsId)
        : nodeByKey.get(blockerKey);
      if (!fromBox) continue;
      const effectiveFromId = fromCollapsed
        ? milestoneSummaryTargetKey(fromMsId)
        : blockerKey;

      const edgeStatus = classifyBlockerEdge(blockerIssue, depIssue, policy);
      const bundleKey = `${effectiveFromId}->${effectiveToId}`;
      const existing = bundleMap.get(bundleKey);
      if (existing) {
        existing.pairs.push({
          fromKey: blockerKey,
          toKey: depIssue.identifier,
          status: edgeStatus,
        });
        if (EDGE_STATUS_RANK[edgeStatus] > EDGE_STATUS_RANK[existing.status]) {
          existing.status = edgeStatus;
        }
      } else {
        bundleMap.set(bundleKey, {
          id: bundleKey,
          fromKey: effectiveFromId,
          toKey: effectiveToId,
          fromBox,
          toBox,
          status: edgeStatus,
          pairs: [{ fromKey: blockerKey, toKey: depIssue.identifier, status: edgeStatus }],
          fromMilestoneId: fromMsId,
          toMilestoneId: toMsId,
        });
      }
    }
  }

  const edges: DagEdgeLayout[] = [];
  for (const acc of bundleMap.values()) {
    const geom = buildEdgeGeometry(acc.fromBox, acc.toBox);
    if (collapsedSet.has(acc.fromMilestoneId)) {
      const ms = msBoxById.get(acc.fromMilestoneId);
      if (ms) ms.outgoingBlockedCount = (ms.outgoingBlockedCount ?? 0) + acc.pairs.length;
    }
    if (collapsedSet.has(acc.toMilestoneId)) {
      const ms = msBoxById.get(acc.toMilestoneId);
      if (ms) ms.incomingBlockerCount = (ms.incomingBlockerCount ?? 0) + acc.pairs.length;
    }
    edges.push({
      id: acc.id,
      fromKey: acc.fromKey,
      toKey: acc.toKey,
      status: acc.status,
      ...geom,
      ...(acc.pairs.length > 1 ||
      collapsedSet.has(acc.fromMilestoneId) ||
      collapsedSet.has(acc.toMilestoneId)
        ? { bundledCount: acc.pairs.length, bundledPairs: acc.pairs }
        : {}),
      fromMilestoneId: acc.fromMilestoneId,
      toMilestoneId: acc.toMilestoneId,
    });
  }

  const waves = buildWaveColumns(allNodes, allContainers, milestonesLayout);

  let maxRight = 0;
  let maxBottom = 0;
  for (const ms of milestonesLayout) {
    maxRight = Math.max(maxRight, ms.x + ms.width);
    maxBottom = Math.max(maxBottom, ms.y + ms.height);
  }
  for (const n of allNodes) {
    maxRight = Math.max(maxRight, n.x + n.width);
    maxBottom = Math.max(maxBottom, n.y + n.height);
  }
  for (const c of allContainers) {
    maxRight = Math.max(maxRight, c.x + c.width);
    maxBottom = Math.max(maxBottom, c.y + c.height);
  }

  return {
    nodes: allNodes,
    containers: allContainers,
    milestones: milestonesLayout,
    edges,
    waves,
    width: maxRight + CANVAS_PAD_X,
    height: maxBottom + CANVAS_PAD_Y,
  };
}

function buildWaveColumns(
  nodes: readonly DagNodeLayout[],
  containers: readonly DagContainerLayout[],
  milestones: readonly DagMilestoneLayout[] = [],
): DagWaveColumn[] {
  const waveKeysMap = new Map<number, string[]>();
  let maxWaveIndex = 0;
  for (const n of nodes) {
    if (n.wave > maxWaveIndex) maxWaveIndex = n.wave;
    const list = waveKeysMap.get(n.wave) ?? [];
    list.push(n.issue.identifier);
    waveKeysMap.set(n.wave, list);
  }
  for (const c of containers) {
    if (c.maxWave > maxWaveIndex) maxWaveIndex = c.maxWave;
  }
  for (const ms of milestones) {
    if (ms.maxWave > maxWaveIndex) maxWaveIndex = ms.maxWave;
  }

  const waves: DagWaveColumn[] = [];
  for (let w = 0; w <= maxWaveIndex; w++) {
    waves.push({
      wave: w,
      x: CANVAS_PAD_X + w * WAVE_GAP_X,
      nodeKeys: waveKeysMap.get(w) ?? [],
    });
  }
  return waves;
}
