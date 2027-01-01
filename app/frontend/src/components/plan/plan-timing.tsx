import type { PlanBucket, PlanIssue } from "@/api/client";
import { useNow } from "@/hooks/use-now";
import {
  formatAbsoluteTimestamp,
  formatPlanDuration,
  formatRelativeAge,
  resolveIssueInspectorTiming,
  resolvePlanCardTiming,
  type IssueInspectorTiming,
} from "@/lib/plan-timing";

function TickingElapsedBadge({
  startMs,
  tone,
  source,
  testId,
}: {
  startMs: number;
  tone: "running" | "in_review";
  source: "started_at" | "dispatched_at";
  testId?: string;
}) {
  const nowSeconds = useNow();
  const elapsedSec = Math.max(0, Math.floor(nowSeconds - startMs / 1000));
  const toneClass =
    tone === "in_review"
      ? "border-accent-green/35 bg-accent-green/10 text-accent-green"
      : "border-cyan-400/35 bg-cyan-400/10 text-cyan-400";
  const prefix = source === "started_at" ? "Started" : "Dispatched";

  return (
    <span
      data-testid={testId}
      title={`${prefix} ${formatAbsoluteTimestamp(startMs)}`}
      className={`shrink-0 rounded border px-1 py-0.5 font-mono text-[9px] font-semibold leading-none tabular-nums ${toneClass}`}
    >
      {formatPlanDuration(elapsedSec)}
    </span>
  );
}

/** Compact duration badge for DAG canvas and mobile issue cards.
 *  Mounts a `useNow` timer leaf only when the issue is actively ticking. */
export function PlanCardDurationBadge({
  issue,
  bucket,
  testId,
}: {
  issue: PlanIssue;
  bucket: PlanBucket;
  testId?: string;
}) {
  const timing = resolvePlanCardTiming(issue, bucket);
  if (!timing) return null;

  if (timing.kind === "elapsed") {
    return (
      <TickingElapsedBadge
        startMs={timing.startMs}
        tone={timing.tone}
        source={timing.source}
        testId={testId}
      />
    );
  }

  return (
    <span
      data-testid={testId}
      title={`Started ${formatAbsoluteTimestamp(timing.startedMs)} · Completed ${formatAbsoluteTimestamp(timing.completedMs)}`}
      className="shrink-0 rounded border border-indigo-400/35 bg-indigo-400/10 px-1 py-0.5 font-mono text-[9px] font-semibold leading-none text-indigo-400 tabular-nums"
    >
      took {formatPlanDuration(timing.durationSeconds)}
    </span>
  );
}

function IssueTimingSummaryBody({ timing }: { timing: IssueInspectorTiming }) {
  const nowSeconds = useNow();

  const totalElapsedText =
    timing.totalStartMs !== null
      ? formatPlanDuration(Math.max(0, Math.floor(nowSeconds - timing.totalStartMs / 1000)))
      : null;

  const attemptElapsedText =
    timing.attemptStartMs !== null
      ? formatPlanDuration(Math.max(0, Math.floor(nowSeconds - timing.attemptStartMs / 1000)))
      : null;

  const hasHeadline =
    totalElapsedText !== null ||
    attemptElapsedText !== null ||
    timing.inReviewSinceMs !== null ||
    (timing.mode === "done" &&
      (timing.completionDurationSeconds !== null || timing.completedMs !== null));

  const hasTimestamps =
    timing.createdMs !== null || timing.startedMs !== null || timing.completedMs !== null;

  return (
    <div
      data-testid="inspector-timing-summary"
      className="flex flex-col gap-1.5 rounded-md border border-border bg-bg-inset px-2.5 py-2 font-mono text-[10.5px]"
    >
      {hasHeadline && (
        <div className="flex flex-wrap items-center gap-1.5 tabular-nums">
          {totalElapsedText !== null && timing.totalStartMs !== null && (
            <span
              data-testid="inspector-timing-elapsed"
              title={`${timing.totalStartSource === "dispatched_at" ? "Dispatched" : "Started"} ${formatAbsoluteTimestamp(timing.totalStartMs)}`}
              className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-semibold ${
                timing.mode === "in_review"
                  ? "border-accent-green/40 bg-accent-green/10 text-accent-green"
                  : "border-cyan-400/40 bg-cyan-400/10 text-cyan-400"
              }`}
            >
              <span className="text-text-secondary font-normal">Elapsed</span>
              {totalElapsedText}
            </span>
          )}

          {attemptElapsedText !== null && timing.attemptStartMs !== null && (
            <span
              data-testid="inspector-timing-attempt"
              title={`Dispatched ${formatAbsoluteTimestamp(timing.attemptStartMs)}`}
              className="inline-flex items-center gap-1 rounded border border-border bg-bg-card px-1.5 py-0.5 text-[10px] font-semibold text-text-primary"
            >
              <span className="text-text-secondary font-normal">Current attempt</span>
              {attemptElapsedText}
            </span>
          )}

          {timing.inReviewSinceMs !== null && (
            <span
              data-testid="inspector-timing-in-review"
              title={`In review since ${formatAbsoluteTimestamp(timing.inReviewSinceMs)}`}
              className="inline-flex items-center gap-1 rounded border border-accent-green/40 bg-accent-green/10 px-1.5 py-0.5 text-[10px] font-semibold text-accent-green"
            >
              In review since {formatRelativeAge(timing.inReviewSinceMs, nowSeconds)}
            </span>
          )}

          {timing.mode === "done" &&
            (timing.completionDurationSeconds !== null &&
            timing.startedMs !== null &&
            timing.completedMs !== null ? (
              <span
                data-testid="inspector-timing-completed"
                title={`Started ${formatAbsoluteTimestamp(timing.startedMs)} · Completed ${formatAbsoluteTimestamp(timing.completedMs)}`}
                className="inline-flex items-center gap-1 rounded border border-indigo-400/45 bg-indigo-400/10 px-1.5 py-0.5 text-[10px] font-semibold text-indigo-400"
              >
                took {formatPlanDuration(timing.completionDurationSeconds)}
              </span>
            ) : timing.completedMs !== null ? (
              <span
                data-testid="inspector-timing-completed"
                title={`Completed ${formatAbsoluteTimestamp(timing.completedMs)}`}
                className="inline-flex items-center gap-1 rounded border border-indigo-400/45 bg-indigo-400/10 px-1.5 py-0.5 text-[10px] font-semibold text-indigo-400"
              >
                done {formatRelativeAge(timing.completedMs, nowSeconds)}
              </span>
            ) : null)}
        </div>
      )}

      {hasTimestamps && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[10px] text-text-secondary tabular-nums">
          {timing.createdMs !== null && (
            <span
              data-testid="inspector-timing-created"
              title={formatAbsoluteTimestamp(timing.createdMs)}
            >
              Created {formatRelativeAge(timing.createdMs, nowSeconds)}
            </span>
          )}
          {timing.startedMs !== null && (
            <span
              data-testid="inspector-timing-started"
              title={formatAbsoluteTimestamp(timing.startedMs)}
            >
              Started {formatRelativeAge(timing.startedMs, nowSeconds)}
            </span>
          )}
          {timing.completedMs !== null && (
            <span
              data-testid="inspector-timing-completed-at"
              title={formatAbsoluteTimestamp(timing.completedMs)}
            >
              Completed {formatRelativeAge(timing.completedMs, nowSeconds)}
            </span>
          )}
        </div>
      )}
    </div>
  );
}

/** Compact timing summary block for the Issue Inspector. */
export function IssueTimingSummary({
  issue,
  bucket,
}: {
  issue: PlanIssue;
  bucket: PlanBucket;
}) {
  const timing = resolveIssueInspectorTiming(issue, bucket);
  if (!timing.hasAnyTiming) return null;
  return <IssueTimingSummaryBody timing={timing} />;
}
