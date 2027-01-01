import { describe, expect, it } from "vitest";
import type { PlanIssue } from "@/api/client";
import {
  formatAbsoluteTimestamp,
  formatPlanDuration,
  formatRelativeAge,
  parseTimestampMs,
  resolveIssueInspectorTiming,
  resolvePlanCardTiming,
} from "./plan-timing";

function makeIssue(overrides: Partial<PlanIssue> = {}): PlanIssue {
  return {
    identifier: "SHL-1",
    title: "Sample issue",
    url: "https://linear.app/shllai/issue/SHL-1",
    kind: "build",
    canonical_state: "Ready",
    bucket: "AI_READY",
    tabs: [],
    pr: null,
    ...overrides,
  };
}

describe("plan-timing formatters", () => {
  it("formats durations cleanly across seconds, minutes, hours, and days", () => {
    expect(formatPlanDuration(-5)).toBe("0s");
    expect(formatPlanDuration(Number.NaN)).toBe("0s");
    expect(formatPlanDuration(0)).toBe("0s");
    expect(formatPlanDuration(42)).toBe("42s");
    expect(formatPlanDuration(60)).toBe("1m");
    expect(formatPlanDuration(14 * 60 + 59)).toBe("14m");
    expect(formatPlanDuration(23 * 60)).toBe("23m");
    expect(formatPlanDuration(3600)).toBe("1h");
    expect(formatPlanDuration(2 * 3600 + 10 * 60)).toBe("2h 10m");
    expect(formatPlanDuration(24 * 3600)).toBe("1d");
    expect(formatPlanDuration(28 * 3600 + 30 * 60)).toBe("1d 4h");
  });

  it("rejects empty, invalid, and Go zero-value timestamps", () => {
    expect(parseTimestampMs(undefined)).toBeNull();
    expect(parseTimestampMs(null)).toBeNull();
    expect(parseTimestampMs("")).toBeNull();
    expect(parseTimestampMs("not-a-date")).toBeNull();
    expect(parseTimestampMs("0001-01-01T00:00:00Z")).toBeNull();
    expect(parseTimestampMs("1970-01-01T00:00:00Z")).toBeNull();
    expect(parseTimestampMs("2026-12-30T10:00:00Z")).toBe(
      Date.parse("2026-12-30T10:00:00Z"),
    );
  });

  it("formats relative ages and deterministic absolute timestamps", () => {
    const startMs = Date.parse("2026-12-30T10:00:00Z");
    const nowSec = Math.floor(startMs / 1000) + 2 * 3600 + 10 * 60;
    expect(formatRelativeAge(startMs, nowSec)).toBe("2h 10m ago");
    expect(formatAbsoluteTimestamp(startMs)).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
  });
});

describe("resolvePlanCardTiming", () => {
  it("uses started_at for AI_RUNNING and falls back to dispatched_at when started_at is absent", () => {
    const running = makeIssue({
      canonical_state: "In Progress",
      bucket: "AI_RUNNING",
      started_at: "2026-12-30T10:00:00Z",
      dispatched_at: "2026-12-30T11:30:00Z",
    });
    expect(resolvePlanCardTiming(running, "AI_RUNNING")).toEqual({
      kind: "elapsed",
      startMs: Date.parse("2026-12-30T10:00:00Z"),
      tone: "running",
      source: "started_at",
    });

    const fallback = makeIssue({
      canonical_state: "In Progress",
      bucket: "AI_RUNNING",
      dispatched_at: "2026-12-30T11:30:00Z",
    });
    expect(resolvePlanCardTiming(fallback, "AI_RUNNING")).toEqual({
      kind: "elapsed",
      startMs: Date.parse("2026-12-30T11:30:00Z"),
      tone: "running",
      source: "dispatched_at",
    });
  });

  it("continues showing elapsed since started_at for IN_REVIEW", () => {
    const review = makeIssue({
      canonical_state: "In Review",
      bucket: "IN_REVIEW",
      started_at: "2026-12-30T09:45:00Z",
      updated_at: "2026-12-30T11:45:00Z",
    });
    expect(resolvePlanCardTiming(review, "IN_REVIEW")).toEqual({
      kind: "elapsed",
      startMs: Date.parse("2026-12-30T09:45:00Z"),
      tone: "in_review",
      source: "started_at",
    });
  });

  it("computes completed duration for DONE only when started_at and completed_at are valid and ordered", () => {
    const done = makeIssue({
      canonical_state: "Done",
      bucket: "DONE",
      created_at: "2026-12-30T08:00:00Z",
      started_at: "2026-12-30T10:00:00Z",
      completed_at: "2026-12-30T10:23:00Z",
    });
    expect(resolvePlanCardTiming(done, "DONE")).toEqual({
      kind: "completed",
      durationSeconds: 23 * 60,
      startedMs: Date.parse("2026-12-30T10:00:00Z"),
      completedMs: Date.parse("2026-12-30T10:23:00Z"),
    });

    // Instant-Done: started_at absent — MUST omit (never fall back to completed_at - created_at).
    const instantDone = makeIssue({
      canonical_state: "Done",
      bucket: "DONE",
      created_at: "2026-12-30T08:00:00Z",
      completed_at: "2026-12-30T10:23:00Z",
    });
    expect(resolvePlanCardTiming(instantDone, "DONE")).toBeNull();

    // Skewed clock where completed_at < started_at — omit.
    const skewedDone = makeIssue({
      canonical_state: "Done",
      bucket: "DONE",
      started_at: "2026-12-30T11:00:00Z",
      completed_at: "2026-12-30T10:23:00Z",
    });
    expect(resolvePlanCardTiming(skewedDone, "DONE")).toBeNull();
  });

  it("omits duration badge for Backlog, Ready, Waiting Capacity, Blocked, and Canceled", () => {
    const ts = {
      created_at: "2026-12-30T08:00:00Z",
      started_at: "2026-12-30T09:00:00Z",
      completed_at: "2026-12-30T10:00:00Z",
      dispatched_at: "2026-12-30T09:15:00Z",
    };
    expect(resolvePlanCardTiming(makeIssue({ ...ts, canonical_state: "Backlog", bucket: "BACKLOG" }), "BACKLOG")).toBeNull();
    expect(resolvePlanCardTiming(makeIssue({ ...ts, canonical_state: "Ready", bucket: "AI_READY" }), "AI_READY")).toBeNull();
    expect(resolvePlanCardTiming(makeIssue({ ...ts, canonical_state: "Ready", bucket: "WAITING_CAPACITY" }), "WAITING_CAPACITY")).toBeNull();
    expect(resolvePlanCardTiming(makeIssue({ ...ts, canonical_state: "Ready", bucket: "BLOCKED" }), "BLOCKED")).toBeNull();
    expect(resolvePlanCardTiming(makeIssue({ ...ts, canonical_state: "Canceled", bucket: "CANCELED" }), "CANCELED")).toBeNull();
  });
});

describe("resolveIssueInspectorTiming", () => {
  it("resolves total elapsed and current attempt elapsed for retried active issues", () => {
    const issue = makeIssue({
      canonical_state: "In Progress",
      bucket: "AI_RUNNING",
      created_at: "2026-12-30T08:00:00Z",
      started_at: "2026-12-30T09:50:00Z",
      dispatched_at: "2026-12-30T11:46:00Z",
    });
    const res = resolveIssueInspectorTiming(issue, "AI_RUNNING");
    expect(res.mode).toBe("active");
    expect(res.totalStartMs).toBe(Date.parse("2026-12-30T09:50:00Z"));
    expect(res.attemptStartMs).toBe(Date.parse("2026-12-30T11:46:00Z"));
    expect(res.hasAnyTiming).toBe(true);
  });

  it("resolves In Review timing including inReviewSinceMs from updated_at", () => {
    const issue = makeIssue({
      canonical_state: "In Review",
      bucket: "IN_REVIEW",
      created_at: "2026-12-30T08:00:00Z",
      started_at: "2026-12-30T10:00:00Z",
      updated_at: "2026-12-30T11:40:00Z",
    });
    const res = resolveIssueInspectorTiming(issue, "IN_REVIEW");
    expect(res.mode).toBe("in_review");
    expect(res.totalStartMs).toBe(Date.parse("2026-12-30T10:00:00Z"));
    expect(res.inReviewSinceMs).toBe(Date.parse("2026-12-30T11:40:00Z"));
  });

  it("distinguishes normal Done vs instant-Done (null started_at)", () => {
    const normal = resolveIssueInspectorTiming(
      makeIssue({
        canonical_state: "Done",
        bucket: "DONE",
        started_at: "2026-12-30T10:00:00Z",
        completed_at: "2026-12-30T10:23:00Z",
      }),
      "DONE",
    );
    expect(normal.completionDurationSeconds).toBe(23 * 60);

    const instant = resolveIssueInspectorTiming(
      makeIssue({
        canonical_state: "Done",
        bucket: "DONE",
        created_at: "2026-12-30T08:00:00Z",
        completed_at: "2026-12-30T10:23:00Z",
      }),
      "DONE",
    );
    expect(instant.completionDurationSeconds).toBeNull();
    expect(instant.completedMs).toBe(Date.parse("2026-12-30T10:23:00Z"));
  });
});
