import { useEffect, useMemo, useRef, useState } from "react";
import {
  previewPlanPolicy,
  updatePlanPolicy,
  type PlanPolicyPreview,
  type PlanPolicyResponse,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { INPUT_COARSE, INPUT_FOCUS } from "@/components/controls";
import { LogoSpinner } from "@/components/logo-spinner";
import { useFocusTrap } from "@/hooks/use-focus-trap";
import { useOccludes } from "@/hooks/use-occludes";
import { classifyPlanStateError } from "./plan-state-helpers";

const BTN = `${controlClass({ variant: "wide" })} min-h-[28px] coarse:min-h-[36px] px-2.5 text-[11px]`;

export function validateBaseBranchInput(raw: string): string | null {
  const s = raw.trim();
  if (s === "") return null;
  if (/\s/.test(s)) return "Base branch must not contain whitespace.";
  if (s.startsWith("-") || s.startsWith("/") || s.endsWith("/") || s.endsWith(".")) {
    return "Base branch cannot start with '-' or '/' or end with '/' or '.'.";
  }
  if (s.includes("..") || s.includes("//") || s.includes("@{") || s.endsWith(".lock")) {
    return "Base branch contains invalid git ref sequence ('..', '//', '@{', or '.lock').";
  }
  if (/[~^:?*[\\`"'$]/.test(s)) {
    return "Base branch contains forbidden characters.";
  }
  return null;
}

export interface PlanBaseBranchModalProps {
  open: boolean;
  slug: string;
  currentBaseBranch?: string;
  isDisconnected?: boolean;
  onClose: () => void;
  onUpdated: (res: PlanPolicyResponse) => void;
}

export function PlanBaseBranchModal({
  open,
  slug,
  currentBaseBranch = "",
  isDisconnected = false,
  onClose,
  onUpdated,
}: PlanBaseBranchModalProps) {
  const dialogRef = useRef<HTMLDivElement>(null);
  useOccludes("modal", open);
  useFocusTrap(dialogRef, open, onClose);

  const [draft, setDraft] = useState(currentBaseBranch);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [preview, setPreview] = useState<PlanPolicyPreview | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setDraft(currentBaseBranch);
    setPreview(null);
    setPreviewError(null);
    setSaveError(null);
    setSaving(false);
  }, [open, currentBaseBranch]);

  const trimmed = draft.trim();
  const validationError = useMemo(() => validateBaseBranchInput(trimmed), [trimmed]);
  const unchanged = trimmed === currentBaseBranch.trim();

  useEffect(() => {
    if (!open || !slug || validationError !== null || unchanged) {
      setPreviewLoading(false);
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(() => {
      setPreviewLoading(true);
      setPreviewError(null);
      void previewPlanPolicy(slug, { base_branch: trimmed })
        .then((res) => {
          if (!cancelled) setPreview(res);
        })
        .catch((err: unknown) => {
          if (!cancelled) setPreviewError(classifyPlanStateError(err).message);
        })
        .finally(() => {
          if (!cancelled) setPreviewLoading(false);
        });
    }, 150);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, slug, trimmed, validationError, unchanged]);

  if (!open) return null;

  const confirmDisabled =
    isDisconnected || saving || validationError !== null || unchanged;

  const handleSave = () => {
    if (confirmDisabled) return;
    setSaving(true);
    setSaveError(null);
    void updatePlanPolicy(slug, { base_branch: trimmed })
      .then((res) => {
        onUpdated(res);
        onClose();
      })
      .catch((err: unknown) => {
        setSaveError(classifyPlanStateError(err).message);
      })
      .finally(() => {
        setSaving(false);
      });
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-3"
      role="dialog"
      aria-modal="true"
      aria-label="Edit forward-only base branch"
      data-testid="plan-base-branch-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget && !saving) onClose();
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        className="w-full max-w-xl max-h-[90vh] flex flex-col border border-border bg-bg-secondary shadow-2xl outline-none"
      >
        <div className="flex items-center justify-between gap-2 border-b border-border px-4 py-3">
          <div className="min-w-0">
            <h2 className="text-sm font-semibold text-text-primary">
              Forward-Only Base Branch
            </h2>
            <p className="text-[11px] text-text-muted mt-0.5">
              Current:{" "}
              <code className="text-text-secondary">
                {currentBaseBranch || "(repo default)"}
              </code>
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={saving}
            className="text-xs text-text-muted hover:text-text-primary px-1.5 py-0.5"
            aria-label="Close base branch dialog"
          >
            ✕
          </button>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto px-4 py-3 space-y-3 text-xs">
          <div className="border border-accent/30 bg-accent/5 px-2.5 py-2 text-[11px] text-text-secondary">
            Edits apply to future dispatches only. In-flight workers keep their
            snapshotted base; open PRs targeting the old base are flagged for an
            explicit decision and never silently retargeted or merged.
          </div>

          <div>
            <label
              htmlFor="plan-base-branch-input"
              className="block text-[11px] font-semibold text-text-primary mb-1"
            >
              Target base_branch
            </label>
            <div className="flex items-center gap-2">
              <input
                id="plan-base-branch-input"
                data-testid="plan-base-branch-input"
                type="text"
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                placeholder="e.g. main or release/v0.2 (empty = repo default)"
                disabled={saving}
                className={`flex-1 min-w-0 border border-border bg-bg-primary px-2.5 py-1.5 font-mono text-xs text-text-primary ${INPUT_COARSE} ${INPUT_FOCUS}`}
              />
              {draft.trim() !== "" && (
                <button
                  type="button"
                  data-testid="plan-base-branch-clear"
                  onClick={() => setDraft("")}
                  disabled={saving}
                  className={BTN}
                >
                  Use default
                </button>
              )}
            </div>
            {validationError && (
              <p className="text-[11px] text-signal-red mt-1">{validationError}</p>
            )}
          </div>

          {previewLoading && (
            <div className="inline-flex items-center gap-1.5 text-[11px] text-text-muted">
              <LogoSpinner size={12} /> Checking in-flight workers and open PRs…
            </div>
          )}

          {previewError && (
            <div className="border border-signal-red/40 bg-signal-red/10 px-2.5 py-2 text-[11px] text-signal-red">
              Could not preview base_branch impact: {previewError}
            </div>
          )}

          {preview && !unchanged && (
            <div
              className="border border-border bg-bg-primary p-3 space-y-2.5"
              data-testid="plan-base-branch-preview"
            >
              <div>
                <div className="text-[11px] font-semibold text-text-primary mb-1">
                  Open PRs targeting old base (
                  {preview.base_branch_preview.old_base_open_prs.length})
                </div>
                {preview.base_branch_preview.old_base_open_prs.length === 0 ? (
                  <p className="text-[11px] text-text-muted">
                    No open PRs target a different base branch.
                  </p>
                ) : (
                  <ul className="space-y-1">
                    {preview.base_branch_preview.old_base_open_prs.map((pr) => (
                      <li
                        key={pr.issue_key}
                        data-testid={`old-base-pr-${pr.issue_key}`}
                        className="border border-signal-yellow/40 bg-signal-yellow/10 px-2 py-1 text-[11px] flex flex-wrap items-center justify-between gap-2"
                      >
                        <span className="font-mono text-text-primary">
                          {pr.issue_key}{" "}
                          <a
                            href={pr.pr_url}
                            target="_blank"
                            rel="noreferrer"
                            className="text-signal-yellow hover:underline"
                          >
                            PR #{pr.pr_number}
                          </a>
                        </span>
                        <span className="font-mono text-[10px] text-signal-yellow">
                          {pr.pr_base} ≠ {pr.proposed_base} (will flag in Needs You)
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>

              <div>
                <div className="text-[11px] font-semibold text-text-secondary mb-1">
                  In-flight workers keeping snapshotted base (
                  {preview.base_branch_preview.in_flight_workers_unchanged.length})
                </div>
                {preview.base_branch_preview.in_flight_workers_unchanged.length === 0 ? (
                  <p className="text-[11px] text-text-muted">
                    No active workers currently running.
                  </p>
                ) : (
                  <ul className="space-y-1">
                    {preview.base_branch_preview.in_flight_workers_unchanged.map((w) => (
                      <li
                        key={w.issue_key}
                        className="border border-border bg-bg-secondary px-2 py-1 text-[11px] flex items-center justify-between gap-2"
                      >
                        <span className="font-mono text-text-primary">{w.issue_key}</span>
                        <span className="font-mono text-[10px] text-text-muted">
                          snapshot: {w.dispatched_base || "(repo default)"}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </div>
          )}

          {saveError && (
            <div className="border border-signal-red/40 bg-signal-red/10 px-2.5 py-2 text-[11px] text-signal-red">
              {saveError}
            </div>
          )}
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-border px-4 py-2.5">
          <button type="button" onClick={onClose} disabled={saving} className={BTN}>
            Cancel
          </button>
          <button
            type="button"
            data-testid="plan-base-branch-confirm"
            onClick={handleSave}
            disabled={confirmDisabled}
            className={`${BTN} !border-accent/60 !bg-accent/15 !text-accent`}
          >
            {saving
              ? "Saving…"
              : trimmed === ""
                ? "Clear base branch"
                : "Save base branch"}
          </button>
        </div>
      </div>
    </div>
  );
}
