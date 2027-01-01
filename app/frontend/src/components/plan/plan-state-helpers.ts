import {
  ApiError,
  movePlanIssue,
  type PlanDetail,
  type PlanIssue,
  type PlanMilestone,
  type PlanStateResponse,
  type PlanTargetState,
  type PlanWorkflowState,
} from "@/api/client";
import { UNASSIGNED_MILESTONE_ID } from "./dag-layout";
import { normalizeBucket } from "./plan-buckets";

/**
 * Resolve the team-native Ready/Todo state label from `detail.team_states`,
 * preferring `Todo` when present and falling back to `Ready`.
 */
export function resolveReadyLabel(teamStates?: readonly PlanWorkflowState[]): string {
  if (teamStates?.some((s) => s.name.trim().toLowerCase() === "todo")) {
    return "Todo";
  }
  if (teamStates?.some((s) => s.name.trim().toLowerCase() === "ready")) {
    return "Ready";
  }
  return "Ready";
}

export function resolveReadyTarget(teamStates?: readonly PlanWorkflowState[]): PlanTargetState {
  return resolveReadyLabel(teamStates) === "Todo" ? "Todo" : "Ready";
}

export interface SingleIssueStateAction {
  targetState: PlanTargetState;
  label: string;
  title?: string;
}

/**
 * Compute the allowed direct single-issue state transition for a leaf issue
 * (`Backlog <-> Todo/Ready` and non-interrupting `In Progress -> Backlog`).
 * Containers and terminal (`Done`, `Canceled`, `Duplicate`) issues return null.
 */
export function getDirectStateAction(
  issue: PlanIssue,
  detail: Pick<PlanDetail, "issues" | "team_states">,
): SingleIssueStateAction | null {
  const bucket = normalizeBucket(issue);
  const hasChildren =
    Boolean(issue.has_sub_issues) ||
    detail.issues.some((other) => other.parent_key === issue.identifier);
  if (bucket === "CONTAINER" || hasChildren) return null;
  if (
    bucket === "DONE" ||
    bucket === "CANCELED" ||
    issue.canonical_state === "Done" ||
    issue.canonical_state === "Canceled" ||
    issue.canonical_state === "Duplicate"
  ) {
    return null;
  }

  const readyLabel = resolveReadyLabel(detail.team_states);
  const readyTarget = resolveReadyTarget(detail.team_states);

  if (issue.canonical_state === "Backlog") {
    return {
      targetState: readyTarget,
      label: `→ ${readyLabel}`,
      title: `Promote ${issue.identifier} from Backlog to ${readyLabel}`,
    };
  }
  if (issue.canonical_state === "Ready") {
    return {
      targetState: "Backlog",
      label: "→ Backlog",
      title: `Move ${issue.identifier} to Backlog`,
    };
  }
  if (issue.canonical_state === "In Progress") {
    return {
      targetState: "Backlog",
      label: "→ Backlog",
      title: "Stops future dispatch/retries while any live worker continues running",
    };
  }
  return null;
}

export interface PlanStateMutationErrorInfo {
  kind: "stale" | "permission" | "other";
  message: string;
  currentState?: string;
  currentUpdatedAt?: string;
}

export function classifyPlanStateError(err: unknown): PlanStateMutationErrorInfo {
  if (err instanceof ApiError) {
    if (err.code === "stale_issue" || err.status === 409) {
      if (err.code === "stale_issue") {
        const liveState = err.current_state || err.current_canonical_state || "unknown";
        const liveAt = err.current_updated_at ? ` at ${err.current_updated_at}` : "";
        return {
          kind: "stale",
          message: `Stale edit: issue changed in Linear (now ${liveState}${liveAt}). Refresh and retry.`,
          currentState: liveState,
          currentUpdatedAt: err.current_updated_at,
        };
      }
    }
    if (err.code === "linear_permission_denied" || err.status === 403) {
      return {
        kind: "permission",
        message: `Linear permission denied: ${err.message}. Check your connected Linear account's team write access.`,
      };
    }
    return { kind: "other", message: err.message };
  }
  return {
    kind: "other",
    message: err instanceof Error ? err.message : String(err),
  };
}

export async function transitionSinglePlanIssue(
  slug: string,
  issue: PlanIssue,
  targetState: PlanTargetState,
): Promise<PlanStateResponse> {
  return movePlanIssue(slug, issue.identifier, targetState, {
    ...(issue.updated_at ? { expectedUpdatedAt: issue.updated_at } : {}),
  });
}

export function formatWorkerStillRunningNotice(
  issueKey: string,
  res: PlanStateResponse,
): string | null {
  if (!res.worker_still_running) return null;
  const tabCount = res.live_tabs ?? 1;
  return `${issueKey} moved to Backlog — future dispatch/retries stopped while ${tabCount} live worker ${tabCount === 1 ? "Tab continues" : "Tabs continue"} running.`;
}

export interface MilestoneListGroup {
  id: string;
  name: string;
  targetDate?: string;
  issues: PlanIssue[];
  doneCount: number;
  totalCount: number;
}

export function buildMilestoneListGroups(
  issues: readonly PlanIssue[],
  milestones: readonly PlanMilestone[],
  allIssues: readonly PlanIssue[] = issues,
): MilestoneListGroup[] {
  if (milestones.length === 0) return [];
  const ordered = [...milestones].sort((a, b) => {
    const sa = a.sort_order ?? 0;
    const sb = b.sort_order ?? 0;
    if (sa !== sb) return sa - sb;
    if (a.name !== b.name) return a.name.localeCompare(b.name);
    return a.id.localeCompare(b.id);
  });
  const knownIds = new Set(ordered.map((m) => m.id));
  const containerKeys = new Set<string>();
  for (const iss of allIssues) {
    if (normalizeBucket(iss) === "CONTAINER" || iss.has_sub_issues) {
      containerKeys.add(iss.identifier);
    }
    if (iss.parent_key) containerKeys.add(iss.parent_key);
  }

  const byMs = new Map<string, PlanIssue[]>();
  const unassigned: PlanIssue[] = [];
  for (const iss of issues) {
    if (iss.milestone_id && knownIds.has(iss.milestone_id)) {
      const arr = byMs.get(iss.milestone_id) ?? [];
      arr.push(iss);
      byMs.set(iss.milestone_id, arr);
    } else {
      unassigned.push(iss);
    }
  }

  const countGroup = (list: readonly PlanIssue[]) => {
    let total = 0;
    let done = 0;
    for (const iss of list) {
      if (containerKeys.has(iss.identifier)) continue;
      total++;
      if (normalizeBucket(iss) === "DONE") done++;
    }
    return { doneCount: done, totalCount: total };
  };

  const groups: MilestoneListGroup[] = [];
  for (const m of ordered) {
    const list = byMs.get(m.id) ?? [];
    if (list.length === 0) continue;
    const counts = countGroup(list);
    groups.push({
      id: m.id,
      name: m.name,
      targetDate: m.target_date,
      issues: list,
      ...counts,
    });
  }
  if (unassigned.length > 0) {
    const counts = countGroup(unassigned);
    groups.push({
      id: UNASSIGNED_MILESTONE_ID,
      name: "No milestone",
      issues: unassigned,
      ...counts,
    });
  }
  return groups;
}
