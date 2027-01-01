import type { PlanBucket, PlanIssue } from "@/api/client";
import { formatLocalDateTime } from "@/lib/format";

/** Parse an ISO-8601/RFC3339 timestamp into epoch milliseconds, rejecting empty,
 *  unparseable, or zero-value (<= Unix epoch, e.g. Go's 0001-01-01T00:00:00Z) strings. */
export function parseTimestampMs(raw: string | null | undefined): number | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const ms = Date.parse(trimmed);
  if (!Number.isFinite(ms) || ms <= 0) return null;
  return ms;
}

/** Compact multi-unit duration for plan issue badges and inspector timing:
 *  `<60s` -> `Ns`, `<1h` -> `Nm`, `<24h` -> `Nh` or `Nh Mm`, `>=24h` -> `Nd` or `Nd Hh`. */
export function formatPlanDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "0s";
  const total = Math.floor(seconds);
  if (total < 60) return `${total}s`;
  if (total < 3600) return `${Math.floor(total / 60)}m`;
  if (total < 86400) {
    const hours = Math.floor(total / 3600);
    const remMin = Math.floor((total % 3600) / 60);
    return remMin > 0 ? `${hours}h ${remMin}m` : `${hours}h`;
  }
  const days = Math.floor(total / 86400);
  const remHours = Math.floor((total % 86400) / 3600);
  return remHours > 0 ? `${days}d ${remHours}h` : `${days}d`;
}

export function formatRelativeAge(timestampMs: number, nowSeconds: number): string {
  const deltaSec = Math.max(0, Math.floor(nowSeconds - timestampMs / 1000));
  return `${formatPlanDuration(deltaSec)} ago`;
}

export function formatAbsoluteTimestamp(timestampMs: number): string {
  return formatLocalDateTime(Math.floor(timestampMs / 1000));
}

export type PlanCardTiming =
  | {
      kind: "elapsed";
      startMs: number;
      tone: "running" | "in_review";
      source: "started_at" | "dispatched_at";
    }
  | {
      kind: "completed";
      durationSeconds: number;
      startedMs: number;
      completedMs: number;
    };

function isInReviewIssue(issue: PlanIssue, bucket: PlanBucket): boolean {
  if (bucket === "DONE" || bucket === "CANCELED" || bucket === "CONTAINER") {
    return false;
  }
  return bucket === "IN_REVIEW" || issue.canonical_state === "In Review";
}

function isActiveRunningIssue(issue: PlanIssue, bucket: PlanBucket): boolean {
  if (
    bucket === "DONE" ||
    bucket === "CANCELED" ||
    bucket === "CONTAINER" ||
    isInReviewIssue(issue, bucket)
  ) {
    return false;
  }
  return bucket === "AI_RUNNING" || issue.canonical_state === "In Progress";
}

/** Resolve the compact duration badge for a DAG / mobile issue card.
 *  - In Progress / Running: ticking elapsed since started_at (fallback dispatched_at)
 *  - In Review: ticking elapsed since started_at (fallback dispatched_at)
 *  - Done: static `took X` from completed_at - started_at only when both exist
 *    and completed_at >= started_at (never falls back to created_at)
 *  - Backlog / Ready / Waiting Capacity / Blocked / Canceled / Container: omitted */
export function resolvePlanCardTiming(
  issue: PlanIssue,
  bucket: PlanBucket,
): PlanCardTiming | null {
  if (bucket === "DONE") {
    const startedMs = parseTimestampMs(issue.started_at);
    const completedMs = parseTimestampMs(issue.completed_at);
    if (startedMs === null || completedMs === null || completedMs < startedMs) {
      return null;
    }
    return {
      kind: "completed",
      durationSeconds: Math.floor((completedMs - startedMs) / 1000),
      startedMs,
      completedMs,
    };
  }

  if (isInReviewIssue(issue, bucket)) {
    const startedMs = parseTimestampMs(issue.started_at);
    if (startedMs !== null) {
      return { kind: "elapsed", startMs: startedMs, tone: "in_review", source: "started_at" };
    }
    const dispatchedMs = parseTimestampMs(issue.dispatched_at);
    if (dispatchedMs !== null) {
      return { kind: "elapsed", startMs: dispatchedMs, tone: "in_review", source: "dispatched_at" };
    }
    return null;
  }

  if (isActiveRunningIssue(issue, bucket)) {
    const startedMs = parseTimestampMs(issue.started_at);
    if (startedMs !== null) {
      return { kind: "elapsed", startMs: startedMs, tone: "running", source: "started_at" };
    }
    const dispatchedMs = parseTimestampMs(issue.dispatched_at);
    if (dispatchedMs !== null) {
      return { kind: "elapsed", startMs: dispatchedMs, tone: "running", source: "dispatched_at" };
    }
    return null;
  }

  return null;
}

export interface IssueInspectorTiming {
  mode: "active" | "in_review" | "done" | "other";
  createdMs: number | null;
  startedMs: number | null;
  completedMs: number | null;
  dispatchedMs: number | null;
  totalStartMs: number | null;
  totalStartSource: "started_at" | "dispatched_at" | null;
  attemptStartMs: number | null;
  inReviewSinceMs: number | null;
  completionDurationSeconds: number | null;
  hasAnyTiming: boolean;
}

export function resolveIssueInspectorTiming(
  issue: PlanIssue,
  bucket: PlanBucket,
): IssueInspectorTiming {
  const createdMs = parseTimestampMs(issue.created_at);
  const startedMs = parseTimestampMs(issue.started_at);
  const completedMs = parseTimestampMs(issue.completed_at);
  const dispatchedMs = parseTimestampMs(issue.dispatched_at);
  const updatedMs = parseTimestampMs(issue.updated_at);

  const mode: IssueInspectorTiming["mode"] =
    bucket === "DONE"
      ? "done"
      : isInReviewIssue(issue, bucket)
        ? "in_review"
        : isActiveRunningIssue(issue, bucket)
          ? "active"
          : "other";

  let totalStartMs: number | null = null;
  let totalStartSource: "started_at" | "dispatched_at" | null = null;
  let attemptStartMs: number | null = null;
  let inReviewSinceMs: number | null = null;
  let completionDurationSeconds: number | null = null;

  if (mode === "active" || mode === "in_review") {
    if (startedMs !== null) {
      totalStartMs = startedMs;
      totalStartSource = "started_at";
    } else if (dispatchedMs !== null) {
      totalStartMs = dispatchedMs;
      totalStartSource = "dispatched_at";
    }
    attemptStartMs = dispatchedMs;
    if (mode === "in_review") {
      inReviewSinceMs = updatedMs;
    }
  } else if (mode === "done") {
    if (startedMs !== null && completedMs !== null && completedMs >= startedMs) {
      completionDurationSeconds = Math.floor((completedMs - startedMs) / 1000);
    }
  }

  const hasAnyTiming =
    createdMs !== null ||
    startedMs !== null ||
    completedMs !== null ||
    totalStartMs !== null ||
    attemptStartMs !== null ||
    inReviewSinceMs !== null;

  return {
    mode,
    createdMs,
    startedMs,
    completedMs,
    dispatchedMs,
    totalStartMs,
    totalStartSource,
    attemptStartMs,
    inReviewSinceMs,
    completionDurationSeconds,
    hasAnyTiming,
  };
}
