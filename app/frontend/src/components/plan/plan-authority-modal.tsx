import { useCallback, useEffect, useRef, useState } from "react";
import {
  previewPlanPolicy,
  updatePlanPolicy,
  type PlanAuthority,
  type PlanPolicyPreview,
  type PlanPolicyResponse,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { LogoSpinner } from "@/components/logo-spinner";
import { useFocusTrap } from "@/hooks/use-focus-trap";
import { useOccludes } from "@/hooks/use-occludes";
import { classifyPlanStateError } from "./plan-state-helpers";

const BTN = `${controlClass({ variant: "wide" })} min-h-[28px] coarse:min-h-[36px] px-2.5 text-[11px]`;

const AUTHORITY_OPTIONS: {
  value: PlanAuthority;
  label: string;
  summary: string;
}[] = [
  {
    value: "explore",
    label: "explore",
    summary: "Research & prototype tasks only; PR-producing builds are held in Needs You.",
  },
  {
    value: "build",
    label: "build",
    summary: "Dispatch AI workers and open PRs; humans review and merge PRs.",
  },
  {
    value: "deliver",
    label: "deliver",
    summary: "Auto-ready completed drafts and auto-merge eligible green PRs (release stays separate).",
  },
];

export interface PlanAuthorityModalProps {
  open: boolean;
  slug: string;
  currentAuthority?: string;
  currentMergeMode?: string;
  currentBaseBranch?: string;
  isDisconnected?: boolean;
  onClose: () => void;
  onUpdated: (res: PlanPolicyResponse) => void;
}

export function PlanAuthorityModal({
  open,
  slug,
  currentAuthority = "build",
  currentMergeMode,
  currentBaseBranch,
  isDisconnected = false,
  onClose,
  onUpdated,
}: PlanAuthorityModalProps) {
  const dialogRef = useRef<HTMLDivElement>(null);
  useOccludes("modal", open);
  useFocusTrap(dialogRef, open, onClose);

  const normalizedCur: PlanAuthority =
    currentAuthority === "explore" || currentAuthority === "deliver"
      ? currentAuthority
      : "build";

  const [selected, setSelected] = useState<PlanAuthority>(normalizedCur);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [preview, setPreview] = useState<PlanPolicyPreview | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  const loadDeliverPreview = useCallback(() => {
    if (!slug) return;
    setPreviewLoading(true);
    setPreviewError(null);
    void previewPlanPolicy(slug, { authority: "deliver" })
      .then((res) => {
        setPreview(res);
      })
      .catch((err: unknown) => {
        setPreviewError(classifyPlanStateError(err).message);
      })
      .finally(() => {
        setPreviewLoading(false);
      });
  }, [slug]);

  useEffect(() => {
    if (!open) return;
    setSelected(normalizedCur);
    setPreview(null);
    setPreviewError(null);
    setSaveError(null);
    setSaving(false);
    if (normalizedCur === "deliver") {
      loadDeliverPreview();
    }
  }, [open, normalizedCur, loadDeliverPreview]);

  useEffect(() => {
    if (!open) return;
    if (selected === "deliver") {
      loadDeliverPreview();
    }
  }, [open, selected, loadDeliverPreview]);

  if (!open) return null;

  const unchanged = selected === normalizedCur;
  const confirmDisabled =
    isDisconnected ||
    saving ||
    unchanged ||
    (selected === "deliver" && (previewLoading || previewError !== null));

  const handleConfirm = () => {
    if (confirmDisabled) return;
    setSaving(true);
    setSaveError(null);
    void updatePlanPolicy(slug, { authority: selected })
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
      aria-label="Change plan authority"
      data-testid="plan-authority-modal"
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
              Plan Authority
            </h2>
            <p className="text-[11px] text-text-muted mt-0.5">
              Current: <code className="text-text-secondary">{normalizedCur}</code>
              {currentMergeMode ? (
                <>
                  {" · "}
                  merge_mode: <code className="text-text-secondary">{currentMergeMode}</code>
                </>
              ) : null}
              {currentBaseBranch ? (
                <>
                  {" · "}
                  base: <code className="text-text-secondary">{currentBaseBranch}</code>
                </>
              ) : null}
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={saving}
            className="text-xs text-text-muted hover:text-text-primary px-1.5 py-0.5"
            aria-label="Close authority dialog"
          >
            ✕
          </button>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto px-4 py-3 space-y-3 text-xs">
          <div className="space-y-1.5" role="radiogroup" aria-label="Authority options">
            {AUTHORITY_OPTIONS.map((opt) => {
              const active = selected === opt.value;
              return (
                <label
                  key={opt.value}
                  data-testid={`plan-authority-option-${opt.value}`}
                  className={`flex items-start gap-2.5 border p-2.5 cursor-pointer ${
                    active
                      ? "border-accent bg-accent/10"
                      : "border-border bg-bg-primary hover:border-border-hover"
                  }`}
                >
                  <input
                    type="radio"
                    name="plan-authority"
                    value={opt.value}
                    checked={active}
                    onChange={() => setSelected(opt.value)}
                    disabled={saving}
                    className="mt-0.5 accent-[var(--accent)]"
                  />
                  <div className="min-w-0">
                    <div className="font-mono font-semibold text-text-primary flex items-center gap-1.5">
                      <span>{opt.label}</span>
                      {opt.value === normalizedCur && (
                        <span className="text-[10px] font-normal text-text-muted border border-border px-1">
                          current
                        </span>
                      )}
                    </div>
                    <p className="text-[11px] text-text-secondary mt-0.5">{opt.summary}</p>
                  </div>
                </label>
              );
            })}
          </div>

          {selected === "deliver" && (
            <div
              className="border border-border bg-bg-primary p-3 space-y-2.5"
              data-testid="plan-authority-deliver-preview"
            >
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Deliver Auto-Merge Preview
                </span>
                {previewLoading && (
                  <span className="inline-flex items-center gap-1 text-[11px] text-text-muted">
                    <LogoSpinner size={12} /> Checking open PRs…
                  </span>
                )}
              </div>

              {previewError && (
                <div className="border border-signal-red/40 bg-signal-red/10 px-2.5 py-2 text-[11px] text-signal-red">
                  Could not preview immediate merges: {previewError}
                </div>
              )}

              {preview && (
                <>
                  <div className="border border-accent/30 bg-accent/5 px-2.5 py-2 text-[11px] text-text-secondary">
                    {preview.authority_preview.release_authorization_note}
                  </div>

                  <div>
                    <div className="text-[11px] font-semibold text-text-primary mb-1">
                      Eligible to merge immediately (
                      {preview.authority_preview.eligible_immediate_merges.length})
                    </div>
                    {preview.authority_preview.eligible_immediate_merges.length === 0 ? (
                      <p className="text-[11px] text-text-muted">
                        No open PRs currently satisfy auto-merge criteria.
                      </p>
                    ) : (
                      <ul className="space-y-1">
                        {preview.authority_preview.eligible_immediate_merges.map((item) => (
                          <li
                            key={item.issue_key}
                            data-testid={`deliver-eligible-${item.issue_key}`}
                            className="flex flex-wrap items-center justify-between gap-2 border border-signal-green/35 bg-signal-green/5 px-2 py-1 text-[11px]"
                          >
                            <div className="min-w-0">
                              <span className="font-mono font-semibold text-text-primary">
                                {item.issue_key}
                              </span>{" "}
                              <a
                                href={item.pr_url}
                                target="_blank"
                                rel="noreferrer"
                                className="text-signal-green hover:underline font-mono"
                              >
                                PR #{item.pr_number}
                              </a>
                              {item.title ? (
                                <span className="text-text-secondary"> · {item.title}</span>
                              ) : null}
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0 font-mono text-[10px]">
                              {item.base_ref_name && (
                                <span className="border border-border px-1 text-text-muted">
                                  base: {item.base_ref_name}
                                </span>
                              )}
                              {item.would_ready_draft && (
                                <span className="border border-signal-yellow/50 bg-signal-yellow/10 px-1 text-signal-yellow">
                                  will ready draft
                                </span>
                              )}
                            </div>
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>

                  {preview.authority_preview.ineligible_open_prs.length > 0 && (
                    <div>
                      <div className="text-[11px] font-semibold text-text-secondary mb-1">
                        Open PRs NOT auto-merged (
                        {preview.authority_preview.ineligible_open_prs.length})
                      </div>
                      <ul className="space-y-1">
                        {preview.authority_preview.ineligible_open_prs.map((item) => (
                          <li
                            key={item.issue_key}
                            className="border border-border bg-bg-secondary px-2 py-1 text-[11px] flex flex-wrap items-center justify-between gap-2"
                          >
                            <span className="font-mono text-text-primary">
                              {item.issue_key} PR #{item.pr_number}
                            </span>
                            <span className="text-text-muted">{item.reason}</span>
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}

                  <div className="text-[11px] text-text-muted">
                    Backlog issues unchanged:{" "}
                    <span className="font-mono text-text-secondary">
                      {preview.authority_preview.backlog_unchanged_count}
                    </span>
                  </div>
                </>
              )}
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
            data-testid="plan-authority-confirm"
            onClick={handleConfirm}
            disabled={confirmDisabled}
            className={`${BTN} ${
              selected === "deliver"
                ? "!border-signal-green/60 !bg-signal-green/15 !text-signal-green"
                : "!border-accent/60 !bg-accent/15 !text-accent"
            }`}
          >
            {saving
              ? "Updating…"
              : selected === "deliver"
                ? "Enable deliver"
                : `Apply ${selected}`}
          </button>
        </div>
      </div>
    </div>
  );
}
