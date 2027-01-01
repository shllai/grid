import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  applyPlanRetarget,
  newPlanOpId,
  previewPlanRetarget,
  type PlanExecutionMode,
  type PlanRetargetApplyResponse,
  type PlanRetargetPreviewResponse,
  type RetargetIssuePreview,
  type RetargetStrategy,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { INPUT_COARSE, INPUT_FOCUS } from "@/components/controls";
import { LogoSpinner } from "@/components/logo-spinner";
import { useFocusTrap } from "@/hooks/use-focus-trap";
import { useOccludes } from "@/hooks/use-occludes";
import { classifyPlanStateError } from "./plan-state-helpers";

const BTN = `${controlClass({ variant: "wide" })} min-h-[28px] coarse:min-h-[36px] px-2.5 text-[11px]`;
const EXEC_MODES: readonly PlanExecutionMode[] = ["fab", "code", "agent", "operator", "human"];

function isPlanExecutionMode(raw: string | undefined): raw is PlanExecutionMode {
  return raw !== undefined && EXEC_MODES.some((m) => m === raw);
}

interface TargetDraft {
  selected: boolean;
  strategy: RetargetStrategy;
  targetState: "Backlog" | "Todo";
  reason: string;
  replacementTitle: string;
  replacementRepo: string;
  replacementMode: PlanExecutionMode;
}

function buildInitialDrafts(
  issues: readonly RetargetIssuePreview[],
): Record<string, TargetDraft> {
  const out: Record<string, TargetDraft> = {};
  for (const iss of issues) {
    const mode: PlanExecutionMode = isPlanExecutionMode(iss.execution_mode)
      ? iss.execution_mode
      : "code";
    out[iss.identifier] = {
      selected: true,
      strategy: iss.recommended_strategy,
      targetState: "Backlog",
      reason: "",
      replacementTitle: iss.title,
      replacementRepo: iss.repo ?? "",
      replacementMode: mode,
    };
  }
  return out;
}

export interface PlanRetargetModalProps {
  open: boolean;
  slug: string;
  initialIssueKeys?: string[];
  isDisconnected?: boolean;
  onClose: () => void;
  onApplied: (res: PlanRetargetApplyResponse) => void;
  onSelectIssue?: (key: string) => void;
}

export function PlanRetargetModal({
  open,
  slug,
  initialIssueKeys,
  isDisconnected = false,
  onClose,
  onApplied,
  onSelectIssue,
}: PlanRetargetModalProps) {
  const dialogRef = useRef<HTMLDivElement>(null);
  useOccludes("modal", open);
  useFocusTrap(dialogRef, open, onClose);

  const [loading, setLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [preview, setPreview] = useState<PlanRetargetPreviewResponse | null>(null);
  const [drafts, setDrafts] = useState<Record<string, TargetDraft>>({});
  const [pauseDispatch, setPauseDispatch] = useState(true);
  const [keepLaterWavesBacklog, setKeepLaterWavesBacklog] = useState(true);
  const [applying, setApplying] = useState(false);
  const [applyError, setApplyError] = useState<string | null>(null);
  const [receipt, setReceipt] = useState<PlanRetargetApplyResponse | null>(null);

  const initialKeysSig = (initialIssueKeys ?? []).join(",");

  const loadPreview = useCallback(() => {
    if (!slug) return;
    setLoading(true);
    setPreviewError(null);
    setApplyError(null);
    setReceipt(null);
    void previewPlanRetarget(slug, {
      ...(initialIssueKeys && initialIssueKeys.length > 0
        ? { issue_keys: initialIssueKeys }
        : {}),
      keep_later_waves_backlog: true,
    })
      .then((res) => {
        setPreview(res);
        setDrafts(buildInitialDrafts(res.affected_issues));
      })
      .catch((err: unknown) => {
        setPreviewError(classifyPlanStateError(err).message);
      })
      .finally(() => {
        setLoading(false);
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [slug, initialKeysSig]);

  useEffect(() => {
    if (!open) return;
    setPauseDispatch(true);
    setKeepLaterWavesBacklog(true);
    loadPreview();
  }, [open, loadPreview]);

  const selectedCount = useMemo(() => {
    if (!preview) return 0;
    return preview.affected_issues.filter((i) => drafts[i.identifier]?.selected).length;
  }, [drafts, preview]);

  const updateDraft = (key: string, patch: Partial<TargetDraft>) => {
    setDrafts((prev) => {
      const cur = prev[key];
      if (!cur) return prev;
      return { ...prev, [key]: { ...cur, ...patch } };
    });
  };

  const handleConfirm = () => {
    if (!preview || applying || isDisconnected || selectedCount === 0) return;
    const targets = preview.affected_issues
      .filter((iss) => drafts[iss.identifier]?.selected)
      .map((iss) => {
        const d = drafts[iss.identifier]!;
        if (d.strategy === "replace_issue") {
          return {
            issue_key: iss.identifier,
            strategy: "replace_issue" as const,
            expected_updated_at: iss.updated_at || undefined,
            replacement_title: d.replacementTitle.trim() || iss.title,
            replacement_repo: d.replacementRepo.trim() || undefined,
            replacement_mode: d.replacementMode,
            replacement_state: "Backlog" as const,
            reason: d.reason.trim() || undefined,
          };
        }
        return {
          issue_key: iss.identifier,
          strategy: "keep_issue" as const,
          expected_updated_at: iss.updated_at || undefined,
          target_state: d.targetState,
          reason: d.reason.trim() || undefined,
        };
      });

    setApplying(true);
    setApplyError(null);
    void applyPlanRetarget(slug, {
      op_id: newPlanOpId(),
      pause_dispatch: pauseDispatch,
      keep_later_waves_backlog: keepLaterWavesBacklog,
      targets,
    })
      .then((res) => {
        setReceipt(res);
        onApplied(res);
      })
      .catch((err: unknown) => {
        setApplyError(classifyPlanStateError(err).message);
      })
      .finally(() => {
        setApplying(false);
      });
  };

  if (!open) return null;

  return (
    <div
      data-testid="plan-retarget-backdrop"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-3 backdrop-blur-xs"
      onClick={(e) => {
        if (e.target === e.currentTarget && !applying) onClose();
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label="Retarget Active Plan"
        data-testid="plan-retarget-modal"
        tabIndex={-1}
        className="flex max-h-[88vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-border bg-bg-card font-mono text-xs text-text-primary shadow-2xl outline-none"
      >
        <header className="flex items-center justify-between gap-2 border-b border-border bg-bg-chrome px-4 py-2.5">
          <div className="min-w-0">
            <h2 className="truncate text-sm font-bold text-text-primary">
              Retarget Active Plan{preview ? ` · ${preview.project_name}` : ""}
            </h2>
            <p className="text-[10.5px] text-text-secondary">
              Inspect live workers, branches, PRs, dirty/unpushed worktrees, and downstream blockers before mutating Linear.
            </p>
          </div>
          <button
            type="button"
            aria-label="Close retarget modal"
            disabled={applying}
            onClick={onClose}
            className="rounded border border-border px-2 py-1 text-[11px] text-text-secondary hover:text-text-primary"
          >
            ✕
          </button>
        </header>

        <div className="min-h-0 flex-1 overflow-y-auto p-4 space-y-4">
          {loading ? (
            <div className="flex flex-col items-center justify-center gap-2 py-10 text-text-secondary">
              <LogoSpinner size={28} />
              <span>Inspecting worktrees, PRs, and downstream blockers…</span>
            </div>
          ) : previewError ? (
            <div
              role="alert"
              data-testid="retarget-preview-error"
              className="flex flex-col gap-2 rounded border border-signal-red/60 bg-signal-red/10 p-3 text-signal-red"
            >
              <span>{previewError}</span>
              <div>
                <button type="button" onClick={loadPreview} className={BTN}>
                  Retry Preview
                </button>
              </div>
            </div>
          ) : receipt ? (
            <div data-testid="retarget-receipt" className="space-y-3">
              <div className="rounded-md border border-accent-green/60 bg-accent-green/10 p-3 text-accent-green">
                <strong>Retarget applied</strong> —{" "}
                {receipt.paused ? "new dispatch is paused" : "dispatch remains active"},{" "}
                {receipt.live_workers} live worker{receipt.live_workers === 1 ? "" : "s"} left running untouched.
              </div>
              <div className="space-y-2">
                {receipt.outcomes.map((o) => (
                  <div
                    key={o.issue_key}
                    data-testid={`retarget-outcome-${o.issue_key}`}
                    className="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-bg-inset p-2.5"
                  >
                    <div>
                      <strong>{o.issue_key}</strong> → <span>{o.state}</span>
                      {o.replacement_key && (
                        <span className="ml-2 text-amber-300">
                          Superseded by{" "}
                          {onSelectIssue ? (
                            <button
                              type="button"
                              onClick={() => {
                                onSelectIssue(o.replacement_key!);
                                onClose();
                              }}
                              className="underline hover:text-amber-200"
                            >
                              {o.replacement_key}
                            </button>
                          ) : (
                            o.replacement_key
                          )}{" "}
                          ({o.replacement_state ?? "Backlog"})
                        </span>
                      )}
                    </div>
                    {o.rewired_outgoing && o.rewired_outgoing.length > 0 && (
                      <span className="text-[10.5px] text-text-secondary">
                        Rewired blocks → {o.rewired_outgoing.join(", ")}
                      </span>
                    )}
                  </div>
                ))}
              </div>
              {receipt.deferred_to_backlog.length > 0 && (
                <div
                  data-testid="retarget-deferred-receipt"
                  className="rounded border border-border bg-bg-inset p-2.5 text-[11px] text-text-secondary"
                >
                  Moved later waves to Backlog:{" "}
                  <strong className="text-text-primary">
                    {receipt.deferred_to_backlog.join(", ")}
                  </strong>
                </div>
              )}
            </div>
          ) : preview ? (
            <>
              {/* Preview summary strip */}
              <div
                data-testid="retarget-summary-strip"
                className="flex flex-wrap items-center gap-2 rounded-md border border-border bg-bg-inset p-2.5 text-[10.5px]"
              >
                <span className="rounded border border-border bg-bg-card px-2 py-0.5">
                  Affected: <strong>{preview.affected_issues.length}</strong>
                </span>
                <span className="rounded border border-border bg-bg-card px-2 py-0.5">
                  Live workers: <strong>{preview.summary.live_worker_count}</strong>
                </span>
                <span className="rounded border border-border bg-bg-card px-2 py-0.5">
                  Open PRs: <strong>{preview.summary.open_pr_count}</strong>
                </span>
                <span
                  className={`rounded border px-2 py-0.5 ${
                    preview.summary.dirty_worktree_count > 0
                      ? "border-signal-yellow/60 bg-signal-yellow/10 text-signal-yellow"
                      : "border-border bg-bg-card"
                  }`}
                >
                  Dirty worktrees: <strong>{preview.summary.dirty_worktree_count}</strong>
                </span>
                <span
                  className={`rounded border px-2 py-0.5 ${
                    preview.summary.unpushed_worktree_count > 0
                      ? "border-signal-yellow/60 bg-signal-yellow/10 text-signal-yellow"
                      : "border-border bg-bg-card"
                  }`}
                >
                  Unpushed commits: <strong>{preview.summary.unpushed_worktree_count}</strong>
                </span>
                <span className="rounded border border-border bg-bg-card px-2 py-0.5">
                  Downstream blockers: <strong>{preview.summary.downstream_count}</strong>
                </span>
              </div>

              {preview.affected_issues.length === 0 ? (
                <div className="rounded border border-border bg-bg-inset p-4 text-center text-text-secondary">
                  No active or ready non-container issues to retarget.
                </div>
              ) : (
                <div className="space-y-3">
                  {preview.affected_issues.map((iss) => {
                    const draft = drafts[iss.identifier];
                    if (!draft) return null;
                    const wtDirtyOrUnpushed =
                      iss.worktree.dirty || iss.worktree.unpushed_commits > 0;
                    return (
                      <section
                        key={iss.identifier}
                        data-testid={`retarget-issue-card-${iss.identifier}`}
                        className={`rounded-md border p-3 space-y-2.5 ${
                          draft.selected
                            ? "border-border bg-bg-inset"
                            : "border-border/50 bg-bg-primary opacity-60"
                        }`}
                      >
                        <div className="flex flex-wrap items-start justify-between gap-2">
                          <label className="flex items-start gap-2 cursor-pointer">
                            <input
                              type="checkbox"
                              checked={draft.selected}
                              onChange={(e) =>
                                updateDraft(iss.identifier, { selected: e.target.checked })
                              }
                              className="mt-0.5"
                            />
                            <div>
                              <div className="flex flex-wrap items-center gap-1.5">
                                <strong className="text-accent-bright">{iss.identifier}</strong>
                                <span className="font-semibold text-text-primary">
                                  {iss.title}
                                </span>
                                <span className="rounded border border-border bg-bg-card px-1.5 py-0.5 text-[10px]">
                                  {iss.state_name}
                                </span>
                                {iss.milestone_name && (
                                  <span className="rounded border border-signal-purple/40 bg-signal-purple/10 px-1.5 py-0.5 text-[10px] text-signal-purple">
                                    {iss.milestone_name}
                                  </span>
                                )}
                              </div>
                            </div>
                          </label>
                        </div>

                        {/* Branch, PR, Live Tabs & Worktree warnings */}
                        <div className="flex flex-wrap items-center gap-1.5 text-[10.5px]">
                          {iss.live_tabs.map((t, idx) => (
                            <span
                              key={`${t.tab_id ?? t.name}-${idx}`}
                              className="rounded border border-cyan-400/45 bg-bg-card px-1.5 py-0.5 text-cyan-400"
                            >
                              ● Tab: {t.name} ({t.agent_state || "live"})
                            </span>
                          ))}
                          {iss.branch && (
                            <span className="rounded border border-border bg-bg-card px-1.5 py-0.5 text-text-secondary">
                              branch: {iss.branch}
                            </span>
                          )}
                          {iss.pr && (
                            <span className="rounded border border-signal-blue/50 bg-signal-blue/10 px-1.5 py-0.5 text-signal-blue">
                              PR #{iss.pr.number} ({iss.pr.state})
                            </span>
                          )}
                          {wtDirtyOrUnpushed && (
                            <span
                              data-testid={`retarget-worktree-warning-${iss.identifier}`}
                              className="rounded border border-signal-yellow/60 bg-signal-yellow/10 px-1.5 py-0.5 font-semibold text-signal-yellow"
                            >
                              ⚠ Worktree:{" "}
                              {iss.worktree.modified_count > 0
                                ? `${iss.worktree.modified_count} modified`
                                : ""}
                              {iss.worktree.modified_count > 0 && iss.worktree.untracked_count > 0
                                ? ", "
                                : ""}
                              {iss.worktree.untracked_count > 0
                                ? `${iss.worktree.untracked_count} untracked`
                                : ""}
                              {(iss.worktree.modified_count > 0 ||
                                iss.worktree.untracked_count > 0) &&
                              iss.worktree.unpushed_commits > 0
                                ? ", "
                                : ""}
                              {iss.worktree.unpushed_commits > 0
                                ? `${iss.worktree.unpushed_commits} unpushed commit${iss.worktree.unpushed_commits === 1 ? "" : "s"}`
                                : ""}
                            </span>
                          )}
                          {iss.worktree.path && !iss.worktree.exists && (
                            <span className="rounded border border-border bg-bg-card px-1.5 py-0.5 text-text-muted">
                              Worktree path absent on disk
                            </span>
                          )}
                        </div>

                        {draft.selected && (
                          <div className="space-y-2 border-t border-border/70 pt-2">
                            <div className="flex flex-wrap gap-1.5">
                              <button
                                type="button"
                                data-testid={`retarget-strategy-keep-${iss.identifier}`}
                                aria-pressed={draft.strategy === "keep_issue"}
                                onClick={() =>
                                  updateDraft(iss.identifier, { strategy: "keep_issue" })
                                }
                                className={`${BTN} ${
                                  draft.strategy === "keep_issue"
                                    ? "border-accent bg-accent/15 text-accent font-semibold"
                                    : ""
                                }`}
                              >
                                Keep same issue (new attempt)
                              </button>
                              <button
                                type="button"
                                data-testid={`retarget-strategy-replace-${iss.identifier}`}
                                aria-pressed={draft.strategy === "replace_issue"}
                                onClick={() =>
                                  updateDraft(iss.identifier, { strategy: "replace_issue" })
                                }
                                className={`${BTN} ${
                                  draft.strategy === "replace_issue"
                                    ? "border-accent bg-accent/15 text-accent font-semibold"
                                    : ""
                                }`}
                              >
                                Create linked replacement issue
                              </button>
                            </div>

                            {draft.strategy === "replace_issue" ? (
                              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                                <label className="flex flex-col gap-1 sm:col-span-2">
                                  <span className="text-[10px] text-text-secondary">
                                    Replacement title
                                  </span>
                                  <input
                                    type="text"
                                    data-testid={`retarget-repl-title-${iss.identifier}`}
                                    value={draft.replacementTitle}
                                    onChange={(e) =>
                                      updateDraft(iss.identifier, {
                                        replacementTitle: e.target.value,
                                      })
                                    }
                                    className={`rounded border border-border bg-bg-primary px-2 py-1 text-xs ${INPUT_COARSE} ${INPUT_FOCUS}`}
                                  />
                                </label>
                                <label className="flex flex-col gap-1">
                                  <span className="text-[10px] text-text-secondary">Repo</span>
                                  <input
                                    type="text"
                                    data-testid={`retarget-repl-repo-${iss.identifier}`}
                                    value={draft.replacementRepo}
                                    onChange={(e) =>
                                      updateDraft(iss.identifier, {
                                        replacementRepo: e.target.value,
                                      })
                                    }
                                    className={`rounded border border-border bg-bg-primary px-2 py-1 text-xs ${INPUT_COARSE} ${INPUT_FOCUS}`}
                                  />
                                </label>
                                <label className="flex flex-col gap-1">
                                  <span className="text-[10px] text-text-secondary">Mode</span>
                                  <select
                                    data-testid={`retarget-repl-mode-${iss.identifier}`}
                                    value={draft.replacementMode}
                                    onChange={(e) => {
                                      const val = e.target.value;
                                      if (isPlanExecutionMode(val)) {
                                        updateDraft(iss.identifier, {
                                          replacementMode: val,
                                        });
                                      }
                                    }}
                                    className={`rounded border border-border bg-bg-primary px-2 py-1 text-xs ${INPUT_COARSE} ${INPUT_FOCUS}`}
                                  >
                                    {EXEC_MODES.map((m) => (
                                      <option key={m} value={m}>
                                        {m}
                                      </option>
                                    ))}
                                  </select>
                                </label>
                                <label className="flex flex-col gap-1 sm:col-span-2">
                                  <span className="text-[10px] text-text-secondary">
                                    Reason (recorded on superseded {iss.identifier} & replacement)
                                  </span>
                                  <input
                                    type="text"
                                    data-testid={`retarget-reason-${iss.identifier}`}
                                    value={draft.reason}
                                    placeholder="Why is this task being replaced?"
                                    onChange={(e) =>
                                      updateDraft(iss.identifier, { reason: e.target.value })
                                    }
                                    className={`rounded border border-border bg-bg-primary px-2 py-1 text-xs ${INPUT_COARSE} ${INPUT_FOCUS}`}
                                  />
                                </label>
                                <div className="sm:col-span-2 text-[10px] text-text-secondary">
                                  Preserves evidence links, creates symmetric <code>related</code> link, marks{" "}
                                  <code>{iss.identifier}</code> Superseded (Canceled)
                                  {iss.direct_dependents.length > 0
                                    ? `, and rewires blocks → ${iss.direct_dependents.join(", ")}`
                                    : ""}
                                  .
                                </div>
                              </div>
                            ) : (
                              <div className="grid grid-cols-1 gap-2 sm:grid-cols-[140px_1fr]">
                                <label className="flex flex-col gap-1">
                                  <span className="text-[10px] text-text-secondary">
                                    Move to state
                                  </span>
                                  <select
                                    data-testid={`retarget-keep-state-${iss.identifier}`}
                                    value={draft.targetState}
                                    onChange={(e) =>
                                      updateDraft(iss.identifier, {
                                        targetState:
                                          e.target.value === "Todo" ? "Todo" : "Backlog",
                                      })
                                    }
                                    className={`rounded border border-border bg-bg-primary px-2 py-1 text-xs ${INPUT_COARSE} ${INPUT_FOCUS}`}
                                  >
                                    <option value="Backlog">Backlog</option>
                                    <option value="Todo">Todo</option>
                                  </select>
                                </label>
                                <label className="flex flex-col gap-1">
                                  <span className="text-[10px] text-text-secondary">
                                    Retarget reason
                                  </span>
                                  <input
                                    type="text"
                                    data-testid={`retarget-reason-${iss.identifier}`}
                                    value={draft.reason}
                                    placeholder="Why is this attempt being retargeted?"
                                    onChange={(e) =>
                                      updateDraft(iss.identifier, { reason: e.target.value })
                                    }
                                    className={`rounded border border-border bg-bg-primary px-2 py-1 text-xs ${INPUT_COARSE} ${INPUT_FOCUS}`}
                                  />
                                </label>
                              </div>
                            )}
                          </div>
                        )}
                      </section>
                    );
                  })}
                </div>
              )}

              {/* Downstream blockers preview */}
              <div
                data-testid="retarget-downstream-section"
                className="rounded-md border border-border bg-bg-inset p-3 space-y-1.5"
              >
                <div className="text-[10.5px] font-bold uppercase tracking-wider text-text-secondary">
                  Downstream Blockers ({preview.downstream_blockers.length})
                </div>
                {preview.downstream_blockers.length === 0 ? (
                  <p className="text-[11px] text-text-secondary">
                    No open downstream issues blocked by these targets.
                  </p>
                ) : (
                  <div className="space-y-1">
                    {preview.downstream_blockers.map((d) => (
                      <div
                        key={d.identifier}
                        className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/70 bg-bg-card px-2 py-1 text-[11px]"
                      >
                        <span>
                          <strong>{d.identifier}</strong> · {d.title}{" "}
                          <span className="text-text-secondary">
                            (blocked by {d.blocked_by_targets.join(", ")})
                          </span>
                        </span>
                        {keepLaterWavesBacklog && d.would_move_to_backlog && (
                          <span className="rounded border border-signal-yellow/50 bg-signal-yellow/10 px-1.5 py-0.5 text-[9.5px] text-signal-yellow">
                            → Backlog
                          </span>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>

              {/* Options */}
              <div className="flex flex-col gap-2 rounded-md border border-border bg-bg-inset p-3">
                <label className="flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    data-testid="retarget-pause-checkbox"
                    checked={pauseDispatch}
                    onChange={(e) => setPauseDispatch(e.target.checked)}
                  />
                  <span>
                    Pause new dispatch (running workers continue untouched)
                  </span>
                </label>
                <label className="flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    data-testid="retarget-keep-backlog-checkbox"
                    checked={keepLaterWavesBacklog}
                    onChange={(e) => setKeepLaterWavesBacklog(e.target.checked)}
                  />
                  <span>
                    Keep later waves in Backlog until resumed and promoted
                  </span>
                </label>
              </div>

              {applyError && (
                <p
                  role="alert"
                  data-testid="retarget-error-alert"
                  className="rounded border border-signal-red/60 bg-signal-red/10 px-3 py-2 text-signal-red"
                >
                  {applyError}
                </p>
              )}
            </>
          ) : null}
        </div>

        <footer className="flex items-center justify-end gap-2 border-t border-border bg-bg-chrome px-4 py-2.5">
          {receipt ? (
            <button
              type="button"
              data-testid="retarget-done-btn"
              onClick={onClose}
              className={`${BTN} border-accent-green/60 text-accent-green`}
            >
              Done
            </button>
          ) : (
            <>
              <button
                type="button"
                disabled={applying}
                onClick={onClose}
                className={BTN}
              >
                Cancel
              </button>
              <button
                type="button"
                data-testid="retarget-confirm-btn"
                disabled={loading || applying || isDisconnected || selectedCount === 0 || !preview}
                onClick={handleConfirm}
                className={`${BTN} border-signal-yellow/60 text-signal-yellow disabled:opacity-45`}
              >
                {applying
                  ? "Applying Retarget…"
                  : `Apply Retarget (${selectedCount})`}
              </button>
            </>
          )}
        </footer>
      </div>
    </div>
  );
}
