import type { PlanQuietSummary, QuietActionKind, QuietPlanState } from "@/api/client";

const STATE_BADGE: Record<QuietPlanState, { label: string; cls: string }> = {
  complete: {
    label: "COMPLETE",
    cls: "border-signal-green/40 bg-signal-green/10 text-signal-green",
  },
  paused: {
    label: "PAUSED",
    cls: "border-signal-yellow/50 bg-signal-yellow/15 text-signal-yellow",
  },
  active: {
    label: "ACTIVE",
    cls: "border-accent/50 bg-accent/10 text-accent",
  },
  quiet: {
    label: "QUIET",
    cls: "border-border bg-bg-primary text-text-secondary",
  },
};

const ACTION_LABEL: Partial<Record<QuietActionKind, string>> = {
  resume_dispatch: "Resume",
  open_needs_you: "Needs You",
  promote_authority: "Authority…",
  review_old_base_prs: "Review Old Base",
  assign_operator: "Operator…",
  bind_host: "Execution Host…",
  promote_backlog: "Inspect",
  inspect_issue: "Inspect",
};

export interface PlanQuietBannerProps {
  summary?: PlanQuietSummary | null;
  isDisconnected?: boolean;
  onAction?: (kind: QuietActionKind, targetIssueKey?: string) => void;
}

export function PlanQuietBanner({
  summary,
  isDisconnected = false,
  onAction,
}: PlanQuietBannerProps) {
  if (!summary) return null;
  const badge = STATE_BADGE[summary.state] ?? STATE_BADGE.quiet;
  const actionLabel = ACTION_LABEL[summary.next_action_kind];
  const showAction =
    Boolean(onAction) &&
    summary.next_action_kind !== "none" &&
    Boolean(actionLabel);

  return (
    <div
      data-testid="plan-quiet-banner"
      className="flex items-center justify-between gap-2 border-b border-border bg-bg-secondary/70 px-3 py-1 text-[11px] min-w-0"
    >
      <div className="flex items-center gap-2 min-w-0 flex-1 overflow-hidden">
        <span
          className={`shrink-0 border px-1.5 py-0.5 font-mono text-[9px] font-semibold tracking-wider ${badge.cls}`}
        >
          {badge.label}
        </span>
        <span className="truncate text-text-primary" title={`${summary.why} ${summary.next_action}`}>
          <span className="font-medium">{summary.why}</span>
          {summary.next_action ? (
            <span className="text-text-muted"> · Next: {summary.next_action}</span>
          ) : null}
        </span>
      </div>
      {showAction && (
        <button
          type="button"
          data-testid="plan-quiet-banner-action"
          disabled={isDisconnected && summary.next_action_kind === "resume_dispatch"}
          onClick={() => onAction?.(summary.next_action_kind, summary.target_issue_key)}
          className="shrink-0 rounded border border-border bg-bg-primary px-2 py-0.5 font-mono text-[10px] font-semibold text-accent hover:border-accent/60 hover:bg-accent/10 disabled:opacity-50"
        >
          {actionLabel}
        </button>
      )}
    </div>
  );
}
