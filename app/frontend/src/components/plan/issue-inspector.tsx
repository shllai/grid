import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import {
  ApiError,
  answerPlanIssue,
  chartPlanIssue,
  cleanupPlanIssueWorktree,
  cloneAndRetryPlanIssue,
  getGridOpStatus,
  isAmbiguousPlanOpError,
  movePlanIssue,
  newPlanOpId,
  preflightPlanIssue,
  rejectPlanIssue,
  retryPlanIssue,
  safeHttpUrl,
  type BlockerCard,
  type BlockerOption,
  type PlanAttemptError,
  type PlanDetail,
  type PlanExecutionMode,
  type PlanIssue,
  type PlanLaunchPreflightView,
  type RetryWorktreeMode,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { INPUT_COARSE, INPUT_FOCUS } from "@/components/controls";
import { Markdown } from "@/components/plan-clear-queue/markdown";
import { formatAnswer } from "@/components/plan-clear-queue/sweep";
import { useOccludes } from "@/hooks/use-occludes";
import {
  buildDiscussPrompt,
  extractIssueArtifacts,
  type PlanArtifact,
} from "@/lib/plan-artifacts";
import {
  formatPlanTabLabel,
  resolvePlanTabNavigation,
  type PlanTabAddressInput,
} from "@/lib/plan-address";
import { setComposeText } from "@/lib/compose-draft-store";
import { entryKey } from "@/store/window-store";
import { DAEMON_SERVER } from "@/api/client";
import { ArtifactPreviewModal } from "./artifact-preview-modal";
import { BUCKET_META, describePRPill, KIND_BADGE_CLASS, normalizeBucket } from "./plan-buckets";
import { IssueTimingSummary } from "./plan-timing";
import {
  classifyPlanStateError,
  formatWorkerStillRunningNotice,
  getDirectStateAction,
  type PlanStateMutationErrorInfo,
  resolveReadyLabel,
  transitionSinglePlanIssue,
} from "./plan-state-helpers";
import { StuckPaneTail } from "./stuck-pane-tail";

const BTN = `${controlClass({ variant: "wide" })} min-h-[28px] coarse:min-h-[36px] px-2.5 text-[11px]`;
const CHIP =
  "min-h-[28px] coarse:min-h-[36px] rounded border px-2 py-1 font-mono text-[10.5px] transition-colors";
const MENU_ITEM =
  "flex w-full min-h-[28px] coarse:min-h-[36px] items-center justify-start gap-1.5 rounded px-2 py-1 text-left font-mono text-[11px] transition-colors hover:bg-bg-well";

export function IssueInspector({
  detail,
  issue,
  isDisconnected = false,
  onSelectIssue,
  onOpenClearQueue,
  onMutated,
  onRefreshPlan,
  onOpenRetarget,
  onDiscussWithOperator,
  onPreviewArtifact,
}: {
  detail: PlanDetail;
  issue: PlanIssue;
  isDisconnected?: boolean;
  onSelectIssue: (key: string) => void;
  onOpenClearQueue: (focusKey?: string) => void;
  onMutated?: () => void;
  onRefreshPlan?: () => void;
  onOpenRetarget?: (issueKey: string) => void;
  onDiscussWithOperator?: (issue: PlanIssue, prompt: string) => void;
  onPreviewArtifact?: (artifact: PlanArtifact) => void;
}) {
  const navigate = useNavigate();

  const byKey = useMemo(
    () => new Map(detail.issues.map((i) => [i.identifier, i])),
    [detail.issues],
  );

  const subIssues = useMemo(
    () => detail.issues.filter((i) => i.parent_key === issue.identifier),
    [detail.issues, issue.identifier],
  );

  const bucket = normalizeBucket(issue);
  const isContainer =
    bucket === "CONTAINER" || Boolean(issue.has_sub_issues) || subIssues.length > 0;
  const isTerminal = bucket === "DONE" || bucket === "CANCELED";
  const isGate = issue.kind === "gate";
  const isHitlActionable = bucket === "HITL_ACTIONABLE";
  const card: BlockerCard | undefined = detail.clear_queue.find(
    (c) => c.key === issue.identifier,
  );
  const repoRecovery = issue.repo_recovery ?? card?.repo_recovery ?? null;
  const effectiveMode: PlanExecutionMode | "" =
    issue.execution_mode === "" || issue.execution_mode
      ? issue.execution_mode
      : issue.kind === "decision" || issue.kind === "gate"
        ? "human"
        : issue.kind === "build"
          ? issue.mode === "plain"
            ? "code"
            : "fab"
          : issue.kind === "research" || issue.kind === "prototype"
            ? "agent"
            : "";
  const canAnswer =
    !isContainer &&
    !isTerminal &&
    (effectiveMode === "human" || issue.kind === "decision" || isGate);
  const canReject =
    !isContainer &&
    !isTerminal &&
    (isGate || Boolean(card?.actions.includes("reject")));
  const isEscalated =
    Boolean(repoRecovery) ||
    (Boolean(card) &&
      (card?.actions.includes("retry") ||
        card?.type === "operator_hold" ||
        (card?.type === "stuck_agent" && (issue.actor === "ai" || (effectiveMode !== "" && effectiveMode !== "human")))));

  const inlineOptions: BlockerOption[] = useMemo(() => {
    if (card && card.options.length > 0) return card.options;
    if (isGate) {
      return [
        {
          label: "Approve",
          detail: "Mark gate Done and release downstream work",
          recommended: false,
          source: issue.identifier,
        },
      ];
    }
    return [];
  }, [card, isGate, issue.identifier]);

  const [answerOpen, setAnswerOpen] = useState(() => canAnswer && isHitlActionable);
  const [selectedOptLabel, setSelectedOptLabel] = useState<string | null>(() =>
    canAnswer && isHitlActionable && isGate && inlineOptions.length > 0
      ? inlineOptions[0].label
      : null,
  );
  const [answerNote, setAnswerNote] = useState("");
  const [rejectOpen, setRejectOpen] = useState(false);
  const [rejectReason, setRejectReason] = useState("");
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [moreOpen, setMoreOpen] = useState(false);
  const [localPreviewArtifact, setLocalPreviewArtifact] = useState<PlanArtifact | null>(null);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [cloneUrl, setCloneUrl] = useState(() => repoRecovery?.clone_url ?? "");
  const [cloneGroup, setCloneGroup] = useState("");
  const [pendingOp, setPendingOp] = useState<{
    opId: string;
    signature: string;
    kind: "retry" | "clone_retry";
    ambiguous: boolean;
  } | null>(null);
  const [reconcileNotice, setReconcileNotice] = useState<string | null>(null);
  const [stateError, setStateError] = useState<PlanStateMutationErrorInfo | null>(null);
  const [workerRunningNotice, setWorkerRunningNotice] = useState<string | null>(null);
  const [preflightOverride, setPreflightOverride] = useState<PlanLaunchPreflightView | null>(null);
  const [preflightBusy, setPreflightBusy] = useState(false);
  const [cleanupBusy, setCleanupBusy] = useState(false);
  const [localLaunchError, setLocalLaunchError] = useState<PlanAttemptError | null>(null);
  const [localRetryError, setLocalRetryError] = useState<PlanAttemptError | null>(null);

  const moreRef = useRef<HTMLDivElement>(null);
  const prevIssueIdRef = useRef(issue.identifier);
  const prevDisconnectedRef = useRef(isDisconnected);
  useOccludes("transient", moreOpen);

  // Reset per-issue transient composer state only when switching to another
  // issue — never on initial mount, where useState already initialized the
  // composer and a delayed passive effect would wipe early user input.
  useEffect(() => {
    if (prevIssueIdRef.current === issue.identifier) return;
    prevIssueIdRef.current = issue.identifier;
    const autoOpen = canAnswer && bucket === "HITL_ACTIONABLE";
    setAnswerOpen(autoOpen);
    setSelectedOptLabel(
      autoOpen && isGate && inlineOptions.length > 0 ? inlineOptions[0].label : null,
    );
    setAnswerNote("");
    setRejectOpen(false);
    setRejectReason("");
    setConfirmCancel(false);
    setMoreOpen(false);
    setLocalPreviewArtifact(null);
    setActionError(null);
    setCloneUrl(repoRecovery?.clone_url ?? "");
    setCloneGroup("");
    setPendingOp(null);
    setReconcileNotice(null);
    setStateError(null);
    setWorkerRunningNotice(null);
    setPreflightOverride(null);
    setPreflightBusy(false);
    setCleanupBusy(false);
    setLocalLaunchError(null);
    setLocalRetryError(null);
    // Reset only when switching to another issue.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [issue.identifier]);

  // Reconcile any pending ambiguous retry / clone-and-retry op_id on reconnect.
  useEffect(() => {
    const reconnected = prevDisconnectedRef.current && !isDisconnected;
    prevDisconnectedRef.current = isDisconnected;
    if (!reconnected || !pendingOp || !pendingOp.ambiguous) return;
    let active = true;
    void getGridOpStatus(pendingOp.opId).then(
      (res) => {
        if (!active) return;
        if (res.status === "committed") {
          setPendingOp(null);
          setActionError(null);
          setReconcileNotice(`Reconciled operation ${pendingOp.opId} (already committed on host).`);
          onMutated?.();
        } else if (res.status === "in_flight") {
          setReconcileNotice(`Operation ${pendingOp.opId} is still in progress on host.`);
        } else {
          setReconcileNotice(
            `Previous request did not commit — retrying will reuse ${pendingOp.opId}.`,
          );
        }
      },
      () => {
        // Keep pendingOp intact for manual retry if op lookup fails.
      },
    );
    return () => {
      active = false;
    };
  }, [isDisconnected, onMutated, pendingOp]);

  // Dismiss `⋯ More actions` popover on Escape or outside pointer press.
  useEffect(() => {
    if (!moreOpen) return;
    function onPointerDown(e: PointerEvent) {
      if (moreRef.current && e.target instanceof Node && !moreRef.current.contains(e.target)) {
        setMoreOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setMoreOpen(false);
      }
    }
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown, true);
    };
  }, [moreOpen]);

  const tab = issue.tabs[0];
  const paneTailTabs = useMemo(
    () =>
      card?.type === "stuck_agent" || isEscalated
        ? issue.tabs.filter((t) => Boolean(t.pane_tail))
        : [],
    [card?.type, isEscalated, issue.tabs],
  );
  const prInfo = describePRPill(issue.pr);
  const prHref = issue.pr ? safeHttpUrl(issue.pr.url) : null;
  const issueHref = safeHttpUrl(issue.url);
  const targetServer = detail.workspaces[0];

  const artifacts = useMemo(
    () => extractIssueArtifacts(detail, issue, card),
    [detail, issue, card],
  );

  const openPreview = (artifact: PlanArtifact) => {
    if (onPreviewArtifact) {
      onPreviewArtifact(artifact);
      return;
    }
    setLocalPreviewArtifact(artifact);
  };

  const runMutation = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setActionError(null);
    try {
      await fn();
      setAnswerOpen(false);
      setAnswerNote("");
      setRejectOpen(false);
      setRejectReason("");
      setConfirmCancel(false);
      setMoreOpen(false);
      onMutated?.();
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const formatRetryError = (err: unknown): string => {
    if (err instanceof ApiError) {
      if (err.missing) {
        return err.remediation ? `${err.missing} — ${err.remediation}` : err.missing;
      }
      return err.message;
    }
    return err instanceof Error ? err.message : String(err);
  };

  const handleIdempotentRetry = (worktreeMode: RetryWorktreeMode = "resume") => {
    if (busy || isDisconnected) return;
    const sig = `retry:${detail.project.slug_id}:${issue.identifier}:${worktreeMode}`;
    const opId =
      pendingOp && pendingOp.signature === sig ? pendingOp.opId : newPlanOpId();
    setPendingOp({ opId, signature: sig, kind: "retry", ambiguous: false });
    setReconcileNotice(null);
    setBusy(true);
    setActionError(null);
    void retryPlanIssue(detail.project.slug_id, issue.identifier, {
      worktree_mode: worktreeMode,
      op_id: opId,
    })
      .then(() => {
        setPendingOp(null);
        setLocalRetryError(null);
        onMutated?.();
      })
      .catch((err: unknown) => {
        if (err instanceof ApiError) {
          if (err.launch_error) setLocalLaunchError(err.launch_error);
          if (err.retry_error) setLocalRetryError(err.retry_error);
        }
        if (isAmbiguousPlanOpError(err)) {
          setPendingOp({ opId, signature: sig, kind: "retry", ambiguous: true });
          setActionError(
            `${formatRetryError(err)} — retrying will reuse operation ID ${opId}.`,
          );
        } else {
          setPendingOp(null);
          setActionError(formatRetryError(err));
        }
      })
      .finally(() => setBusy(false));
  };

  const handleSafeCleanup = () => {
    if (cleanupBusy || busy || isDisconnected) return;
    setCleanupBusy(true);
    setActionError(null);
    void cleanupPlanIssueWorktree(detail.project.slug_id, issue.identifier, {
      op_id: newPlanOpId(),
    })
      .then((res) => {
        setReconcileNotice(
          res.removed
            ? `Cleaned up worktree ${res.name || res.path || issue.identifier}.`
            : "Retained worktree was already absent.",
        );
        onMutated?.();
      })
      .catch((err: unknown) => {
        setActionError(formatRetryError(err));
      })
      .finally(() => setCleanupBusy(false));
  };

  const handleRecheckPreflight = () => {
    if (preflightBusy || isDisconnected) return;
    setPreflightBusy(true);
    setActionError(null);
    void preflightPlanIssue(detail.project.slug_id, issue.identifier)
      .then((res) => {
        setPreflightOverride(res.preflight);
      })
      .catch((err: unknown) => {
        setActionError(formatRetryError(err));
      })
      .finally(() => setPreflightBusy(false));
  };

  const handleCloneAndRetry = () => {
    if (busy || isDisconnected) return;
    const trimmedUrl = cloneUrl.trim();
    const trimmedGroup = cloneGroup.trim();
    const targetRepo = repoRecovery?.repo ?? issue.repo ?? "";
    const sig = `clone:${detail.project.slug_id}:${issue.identifier}:${targetRepo}:${trimmedUrl}:${trimmedGroup}`;
    const opId =
      pendingOp && pendingOp.signature === sig ? pendingOp.opId : newPlanOpId();
    setPendingOp({ opId, signature: sig, kind: "clone_retry", ambiguous: false });
    setReconcileNotice(null);
    setBusy(true);
    setActionError(null);
    void cloneAndRetryPlanIssue(detail.project.slug_id, issue.identifier, {
      ...(targetRepo ? { repo: targetRepo } : {}),
      ...(trimmedUrl ? { url: trimmedUrl } : {}),
      ...(trimmedGroup ? { group: trimmedGroup } : {}),
      op_id: opId,
    })
      .then(() => {
        setPendingOp(null);
        onMutated?.();
      })
      .catch((err: unknown) => {
        if (isAmbiguousPlanOpError(err)) {
          setPendingOp({ opId, signature: sig, kind: "clone_retry", ambiguous: true });
          setActionError(
            `${formatRetryError(err)} — retrying will reuse operation ID ${opId}.`,
          );
        } else {
          setPendingOp(null);
          setActionError(formatRetryError(err));
        }
      })
      .finally(() => setBusy(false));
  };

  const handleOpenAnswer = () => {
    setRejectOpen(false);
    setConfirmCancel(false);
    setMoreOpen(false);
    setAnswerOpen(true);
    if (isGate && selectedOptLabel === null && inlineOptions.length > 0) {
      setSelectedOptLabel(inlineOptions[0].label);
    }
  };

  const handleAnswerSubmit = () => {
    const opt = selectedOptLabel
      ? inlineOptions.find((o) => o.label === selectedOptLabel) ?? null
      : null;
    const formatted = formatAnswer(opt, answerNote);
    if (!formatted) {
      setActionError("Enter an answer or choose an option before saving.");
      return;
    }
    void runMutation(() =>
      answerPlanIssue(detail.project.slug_id, issue.identifier, formatted),
    );
  };

  const handleRejectSubmit = () => {
    const trimmed = rejectReason.trim();
    if (!trimmed) {
      setActionError("Enter a denial reason before rejecting this gate.");
      return;
    }
    void runMutation(() =>
      rejectPlanIssue(detail.project.slug_id, issue.identifier, trimmed),
    );
  };

  const handleFocusTab = (targetTab: PlanTabAddressInput) => {
    void navigate(resolvePlanTabNavigation(targetTab));
  };

  const handleChart = () => {
    if (tab) {
      handleFocusTab(tab);
      return;
    }
    if (!targetServer) {
      setActionError("Bind a workspace to chart in tab — Discuss with Operator works now.");
      return;
    }
    void (async () => {
      setBusy(true);
      setActionError(null);
      try {
        const res = await chartPlanIssue(detail.project.slug_id, issue.identifier, {
          server: targetServer,
        });
        handleFocusTab(res);
      } catch (err: unknown) {
        setActionError(err instanceof Error ? err.message : String(err));
      } finally {
        setBusy(false);
      }
    })();
  };

  const handleDiscuss = () => {
    const prompt = buildDiscussPrompt(detail, issue);
    if (onDiscussWithOperator) {
      onDiscussWithOperator(issue, prompt);
      return;
    }
    setComposeText(entryKey(DAEMON_SERVER, "operator"), prompt);
  };

  const blockers = (issue.blocked_by ?? [])
    .map((k) => byKey.get(k))
    .filter((b): b is PlanIssue => Boolean(b));
  const blocks = (issue.blocks ?? [])
    .map((k) => byKey.get(k))
    .filter((b): b is PlanIssue => Boolean(b));
  const relatedKeys = issue.related ?? [];
  const milestoneName =
    issue.milestone_name ||
    (issue.milestone_id
      ? detail.milestones?.find((m) => m.id === issue.milestone_id)?.name
      : undefined);
  const supersededBy = issue.superseded_by?.trim() || "";
  const directStateAction = getDirectStateAction(issue, detail);
  const readyLabel = resolveReadyLabel(detail.team_states);
  const manualDoneExplanation =
    effectiveMode === "human"
      ? "Use Decide now / Approve Gate above to mark Done."
      : effectiveMode === "operator"
        ? "Plan Operator must run grid plan report --pass with evidence."
        : effectiveMode === "fab" || effectiveMode === "code"
          ? "gridd marks Done automatically after verified PR & merge evidence."
          : effectiveMode === "agent"
            ? "gridd marks Done automatically after ## Result & finished worker evidence."
            : "Choose an execution mode before completing this issue.";

  const handleDirectStateChange = () => {
    if (!directStateAction || busy || isDisconnected) return;
    setBusy(true);
    setActionError(null);
    setStateError(null);
    setWorkerRunningNotice(null);
    void transitionSinglePlanIssue(
      detail.project.slug_id,
      issue,
      directStateAction.targetState,
    )
      .then((res) => {
        const notice = formatWorkerStillRunningNotice(issue.identifier, res);
        if (notice) {
          setWorkerRunningNotice(notice);
        }
        onMutated?.();
      })
      .catch((err: unknown) => {
        setStateError(classifyPlanStateError(err));
      })
      .finally(() => {
        setBusy(false);
      });
  };
  const canceledSet = new Set(issue.canceled_blockers ?? []);
  const unmetSet = new Set(issue.unmet_blockers ?? []);
  const doneSubCount = subIssues.filter((s) => normalizeBucket(s) === "DONE").length;
  const kindCls = KIND_BADGE_CLASS[issue.kind] ?? "text-text-secondary border-border bg-bg-inset";

  const hasExplanation = Boolean(
    issue.explanation && (issue.explanation.why || issue.explanation.next_to_run),
  );
  const showDistinctReason =
    Boolean(issue.reason) &&
    (!hasExplanation || issue.reason !== issue.explanation?.why);
  const explanationToneClass =
    canceledSet.size > 0
      ? "text-signal-red"
      : bucket === "WAITING_CAPACITY"
        ? "text-marker-ink"
        : "text-text-primary";

  const canMoveReady = !isContainer && issue.canonical_state === "Backlog";
  const canMoveBacklog = !isContainer && issue.canonical_state === "Ready" && !isTerminal;
  const canCancelIssue = !isContainer && !isTerminal && !isGate;
  const hasMoreItems =
    canMoveReady || canMoveBacklog || Boolean(card) || Boolean(issueHref) || canCancelIssue;
  const isUnboundNoTab = !tab && !targetServer;

  const renderArtifactButtons = () => {
    if (artifacts.length === 0) return null;
    if (artifacts.length === 1) {
      const art = artifacts[0];
      return (
        <button
          type="button"
          data-testid="inspector-preview-artifact-btn"
          title={art.displayPath}
          onClick={() => openPreview(art)}
          className={`${BTN} border-signal-blue/60 text-signal-blue`}
        >
          ↗ Preview Artifact
        </button>
      );
    }
    return (
      <div className="flex flex-wrap gap-1.5">
        {artifacts.map((art) => (
          <button
            key={art.previewUrl}
            type="button"
            title={art.displayPath}
            onClick={() => openPreview(art)}
            className={`${BTN} border-signal-blue/60 text-signal-blue`}
          >
            ↗ Preview {art.label}
          </button>
        ))}
      </div>
    );
  };

  return (
    <div className="flex min-w-0 flex-col gap-3 text-xs">
      {localPreviewArtifact && (
        <ArtifactPreviewModal
          artifact={localPreviewArtifact}
          onClose={() => setLocalPreviewArtifact(null)}
        />
      )}

      {/* Header */}
      <div className="flex items-center justify-between gap-2">
        <strong className="font-mono text-sm text-accent-bright">{issue.identifier}</strong>
        <span
          className={`rounded-full border px-2 py-0.5 font-mono text-[10.5px] font-semibold leading-none ${BUCKET_META[bucket].chipClass}`}
        >
          {bucket}
        </span>
      </div>

      <h2 className="text-sm font-bold leading-snug text-text-primary">{issue.title}</h2>

      {supersededBy && (
        <div
          data-testid="inspector-superseded-banner"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-amber-400/55 bg-amber-400/10 px-2.5 py-1.5 font-mono text-[11px] text-amber-300"
        >
          <span>Superseded by {supersededBy}</span>
          {byKey.has(supersededBy) && (
            <button
              type="button"
              onClick={() => onSelectIssue(supersededBy)}
              className="rounded border border-amber-400/60 bg-bg-primary px-1.5 py-0.5 text-[10px] font-semibold text-amber-200 hover:border-amber-300"
            >
              Inspect {supersededBy} →
            </button>
          )}
        </div>
      )}

      {/* Metadata chips */}
      <div className="flex flex-wrap items-center gap-1.5">
        {milestoneName && (
          <span
            data-testid="inspector-milestone"
            className="rounded-full border border-signal-purple/50 bg-signal-purple/10 px-2 py-0.5 font-mono text-[10px] font-semibold text-signal-purple"
          >
            milestone:{milestoneName}
          </span>
        )}
        {effectiveMode ? (
          <span
            data-testid="inspector-execution-mode"
            className="rounded-full border border-border bg-bg-inset px-2 py-0.5 font-mono text-[10px] font-semibold text-text-primary"
          >
            mode:{effectiveMode}
          </span>
        ) : (
          <span
            data-testid="inspector-execution-mode"
            className="rounded-full border border-signal-yellow/60 bg-signal-yellow/10 px-2 py-0.5 font-mono text-[10px] font-semibold text-signal-yellow"
          >
            Choose execution mode
          </span>
        )}
        {issue.kind && (
          <span className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold ${kindCls}`}>
            kind:{issue.kind}
          </span>
        )}
        {issue.operator_claim && (
          <span
            data-testid="inspector-operator-claim"
            className="rounded-full border border-signal-purple/50 bg-bg-inset px-2 py-0.5 font-mono text-[10px] text-signal-purple"
          >
            claim:{issue.operator_claim.operator_tab_id ?? `released(${issue.operator_claim.released_reason ?? "released"})`}
            {issue.operator_claim.attempt_seq ? ` #${issue.operator_claim.attempt_seq}` : ""}
            {issue.operator_claim.report_status ? ` · ${issue.operator_claim.report_status}` : ""}
          </span>
        )}
        <span className="rounded-full border border-border bg-bg-inset px-2 py-0.5 font-mono text-[10px] text-text-secondary">
          state:{issue.canonical_state}
        </span>
        {issue.repo && (
          <span className="rounded-full border border-border bg-bg-inset px-2 py-0.5 font-mono text-[10px] text-text-secondary">
            repo:{issue.repo}
          </span>
        )}
        {(issue.unlock_count ?? 0) > 0 && (
          <span className="rounded-full border border-signal-yellow/55 bg-signal-yellow/10 px-2 py-0.5 font-mono text-[10px] font-semibold text-signal-yellow">
            unlocks {issue.unlock_count}
          </span>
        )}
        {issue.parent_key && (
          <button
            type="button"
            onClick={() => onSelectIssue(issue.parent_key!)}
            className="rounded border border-signal-purple/50 bg-bg-card px-1.5 py-0.5 font-mono text-[10.5px] text-signal-purple hover:border-signal-purple"
          >
            parent: {issue.parent_key}
          </button>
        )}
      </div>

      {/* Live tabs & PR */}
      {(issue.tabs.length > 0 || prInfo) && (
        <div className="flex flex-wrap items-center gap-1.5">
          {issue.tabs.map((t) => (
            <button
              key={`${t.workspace ?? t.server}-${t.tab_id ?? t.window_id}-${t.surface_id ?? ""}`}
              type="button"
              onClick={() => handleFocusTab(t)}
              className="inline-flex min-h-[28px] coarse:min-h-[36px] items-center gap-1.5 rounded border border-cyan-400/45 bg-bg-inset px-2 py-0.5 font-mono text-[10.5px] font-semibold text-cyan-400 hover:border-cyan-400"
            >
              <span className="h-1.5 w-1.5 rounded-full bg-current" />
              {t.workspace ?? t.server}/{formatPlanTabLabel(t)} · {t.agent_state ?? "live"}
            </button>
          ))}
          {prInfo &&
            (prHref ? (
              <a
                href={prHref}
                target="_blank"
                rel="noopener noreferrer"
                className={`inline-flex min-h-[28px] coarse:min-h-[36px] items-center rounded border px-2 py-0.5 font-mono text-[10.5px] font-semibold hover:underline ${prInfo.toneClass}`}
              >
                {prInfo.text} ↗
              </a>
            ) : (
              <span
                className={`inline-flex min-h-[28px] coarse:min-h-[36px] items-center rounded border px-2 py-0.5 font-mono text-[10.5px] font-semibold ${prInfo.toneClass}`}
              >
                {prInfo.text}
              </span>
            ))}
        </div>
      )}

      {/* Timing summary */}
      <IssueTimingSummary issue={issue} bucket={bucket} />

      {/* Direct Single-Issue Linear State Control */}
      {!isContainer && (
        <div
          data-testid="inspector-state-control"
          className="flex flex-col gap-1.5 rounded-md border border-border bg-bg-inset p-2.5"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
              Linear State
            </span>
            <span
              data-testid="inspector-state-current"
              className="rounded border border-border bg-bg-card px-1.5 py-0.5 font-mono text-[10.5px] font-semibold text-text-primary"
            >
              {issue.state_name || issue.canonical_state}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {directStateAction && (
              <button
                type="button"
                data-testid={
                  directStateAction.targetState === "Backlog"
                    ? "inspector-state-to-backlog"
                    : "inspector-state-to-ready"
                }
                disabled={busy || isDisconnected}
                title={directStateAction.title}
                onClick={handleDirectStateChange}
                className={`${BTN} border-accent/60 text-text-primary hover:border-accent disabled:opacity-45`}
              >
                {busy
                  ? "Updating…"
                  : issue.canonical_state === "Backlog"
                    ? `Move to ${readyLabel}`
                    : "Move to Backlog"}
              </button>
            )}
            <span
              aria-disabled="true"
              data-testid="inspector-state-done-disabled"
              title={manualDoneExplanation}
              className={`${BTN} inline-flex items-center cursor-not-allowed opacity-45 select-none`}
            >
              Done (evidence-gated)
            </span>
            {!isTerminal && onOpenRetarget && (
              <button
                type="button"
                data-testid="inspector-retarget-btn"
                disabled={busy || isDisconnected}
                onClick={() => onOpenRetarget(issue.identifier)}
                className={`${BTN} border-signal-yellow/60 text-signal-yellow disabled:opacity-45`}
              >
                Retarget…
              </button>
            )}
          </div>

          {issue.canonical_state === "In Progress" && (
            <p className="font-mono text-[10px] text-text-secondary">
              Moving In Progress → Backlog stops future dispatch/retries; any live worker keeps running.
            </p>
          )}
          <p className="font-mono text-[10px] text-text-muted">{manualDoneExplanation}</p>

          {stateError && (
            <div
              role="alert"
              data-testid={
                stateError.kind === "stale"
                  ? "inspector-stale-state-alert"
                  : stateError.kind === "permission"
                    ? "inspector-permission-alert"
                    : "inspector-state-error-alert"
              }
              className="flex flex-wrap items-center justify-between gap-2 rounded border border-signal-red/60 bg-signal-red/10 px-2 py-1.5 font-mono text-[10.5px] text-signal-red"
            >
              <span>
                {stateError.kind === "permission" && detail.project.org_slug
                  ? `${stateError.message} (account: ${detail.project.org_slug})`
                  : stateError.message}
              </span>
              {stateError.kind === "stale" && (
                <button
                  type="button"
                  data-testid="inspector-stale-refresh-btn"
                  onClick={() => {
                    setStateError(null);
                    (onRefreshPlan ?? onMutated)?.();
                  }}
                  className="rounded border border-signal-red/60 bg-bg-primary px-2 py-0.5 text-[10px] font-semibold text-text-primary hover:border-accent"
                >
                  Refresh
                </button>
              )}
            </div>
          )}

          {workerRunningNotice && (
            <p
              role="status"
              data-testid="inspector-worker-still-running-notice"
              className="rounded border border-signal-yellow/60 bg-signal-yellow/10 px-2 py-1.5 font-mono text-[10.5px] text-signal-yellow"
            >
              {workerRunningNotice}
            </p>
          )}
        </div>
      )}

      {/* Principle #7 Explainability (why + next_to_run) */}
      {hasExplanation && issue.explanation && (
        <div data-testid="inspector-explanation">
          <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
            Explainability ({detail.project.policy?.merge_mode ?? "default"})
          </div>
          <div className="flex flex-col gap-1 rounded-md border border-border bg-bg-inset px-2.5 py-2 font-mono text-[11px]">
            {issue.explanation.why && (
              <p className={`break-words ${explanationToneClass}`}>
                <span className="text-text-secondary">Why:</span> {issue.explanation.why}
              </p>
            )}
            {issue.explanation.next_to_run && (
              <p className="break-words text-text-primary">
                <span className="text-text-secondary">Next to run:</span>{" "}
                {issue.explanation.next_to_run}
              </p>
            )}
          </div>
        </div>
      )}

      {/* Bucket reason fallback / extra detail */}
      {showDistinctReason && issue.reason && (
        <div>
          <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
            Bucket Reason ({detail.project.policy?.merge_mode ?? "default"})
          </div>
          <div
            className={`rounded-md border border-border bg-bg-inset px-2.5 py-2 font-mono text-[11px] ${explanationToneClass}`}
          >
            {issue.reason}
          </div>
        </div>
      )}

      {actionError && (
        <p role="alert" className="rounded border border-signal-red/60 bg-signal-red/10 px-2.5 py-1.5 text-signal-red">
          {actionError}
        </p>
      )}

      {reconcileNotice && (
        <p
          role="status"
          data-testid="inspector-op-reconcile-notice"
          className="rounded border border-accent-green/60 bg-accent-green/10 px-2.5 py-1.5 font-mono text-[11px] text-accent-green"
        >
          {reconcileNotice}
        </p>
      )}

      {/* Escalated / stuck_agent pane tail, missing-repo recovery & retry */}
      {(paneTailTabs.length > 0 || isEscalated) && (
        <div data-testid="inspector-escalated-section" className="flex flex-col gap-2">
          {paneTailTabs.map((t) => (
            <StuckPaneTail
              key={`${t.server}-${t.window_id}`}
              tab={t}
              onFocusTab={handleFocusTab}
            />
          ))}
          {repoRecovery && (
            <div
              data-testid="inspector-repo-recovery"
              className="flex flex-col gap-2 rounded-md border border-signal-yellow/60 bg-signal-yellow/8 p-2.5"
            >
              <div className="flex flex-wrap items-center justify-between gap-1.5 font-mono text-[10.5px]">
                <strong className="text-signal-yellow">
                  Missing repo/config ({repoRecovery.reason})
                </strong>
                {repoRecovery.host && (
                  <span className="rounded border border-border bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-secondary">
                    host: {repoRecovery.host}
                  </span>
                )}
              </div>
              <p className="text-[11px] text-text-primary">{repoRecovery.missing}</p>
              {repoRecovery.remediation && (
                <p className="font-mono text-[10.5px] text-text-secondary">
                  {repoRecovery.remediation}
                </p>
              )}
              {(repoRecovery.needs_url || !repoRecovery.can_clone_by_name) && (
                <div className="flex flex-col gap-1.5">
                  <input
                    type="text"
                    value={cloneUrl}
                    onChange={(e) => setCloneUrl(e.target.value)}
                    disabled={busy || isDisconnected}
                    data-testid="inspector-clone-url-input"
                    aria-label="Git repository URL to clone"
                    placeholder="https://github.com/org/repo.git or git@github.com:org/repo.git"
                    className={`w-full rounded border border-border bg-bg-primary px-2 py-1 font-mono text-[11px] text-text-primary ${INPUT_COARSE} ${INPUT_FOCUS}`}
                  />
                  <input
                    type="text"
                    value={cloneGroup}
                    onChange={(e) => setCloneGroup(e.target.value)}
                    disabled={busy || isDisconnected}
                    data-testid="inspector-clone-group-input"
                    aria-label="Optional hop group"
                    placeholder="Optional hop group (e.g. work)"
                    className={`w-full rounded border border-border bg-bg-primary px-2 py-1 font-mono text-[11px] text-text-primary ${INPUT_COARSE} ${INPUT_FOCUS}`}
                  />
                </div>
              )}
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  data-testid="inspector-clone-retry-btn"
                  disabled={
                    busy ||
                    isDisconnected ||
                    ((repoRecovery.needs_url || !repoRecovery.can_clone_by_name) &&
                      cloneUrl.trim() === "")
                  }
                  onClick={handleCloneAndRetry}
                  className={`${BTN} border-accent-green/60 text-accent-green disabled:opacity-45`}
                >
                  {busy
                    ? "Cloning…"
                    : repoRecovery.repo && repoRecovery.can_clone_by_name && !cloneUrl.trim()
                      ? `Clone ${repoRecovery.repo} & Retry`
                      : "Clone & Retry"}
                </button>
                {pendingOp?.ambiguous && (
                  <span
                    data-testid="inspector-retained-op-id"
                    className="font-mono text-[10px] text-text-secondary"
                  >
                    op_id: {pendingOp.opId}
                  </span>
                )}
              </div>
            </div>
          )}
          {isEscalated && (
            <div className="flex flex-wrap gap-1.5">
              {tab && paneTailTabs.length === 0 && (
                <button
                  type="button"
                  onClick={() => handleFocusTab(tab)}
                  className={`${BTN} border-signal-blue/60 text-signal-blue`}
                >
                  ↗ Focus {tab.workspace ?? tab.server}/{formatPlanTabLabel(tab)}
                </button>
              )}
              <button
                type="button"
                disabled={busy || isDisconnected}
                onClick={() => handleIdempotentRetry("resume")}
                className={`${BTN} border-signal-blue/60 text-signal-blue disabled:opacity-45`}
              >
                ↺ Retry → Ready
              </button>
            </div>
          )}
        </div>
      )}

      {/* Old-base PR flag & explicit decision callout */}
      {(issue.pr?.base_mismatch || issue.base_branch_mismatch || card?.base_branch_mismatch) && (() => {
        const mm = issue.base_branch_mismatch ?? card?.base_branch_mismatch;
        const prBase = mm?.pr_base || issue.pr?.base_ref_name || "";
        const policyBase =
          mm?.policy_base ||
          issue.pr?.expected_base_branch ||
          detail.project.policy?.base_branch ||
          "";
        const dispBase = mm?.dispatched_base || issue.dispatched_base || "";
        const prNum = mm?.pr_number || issue.pr?.number;
        const prLink = safeHttpUrl(mm?.pr_url || issue.pr?.url || "");
        return (
          <div
            data-testid="inspector-old-base-callout"
            className="flex flex-col gap-1.5 rounded-md border border-signal-yellow/60 bg-signal-yellow/10 p-2.5 font-mono text-[11px]"
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <span className="font-bold text-signal-yellow">
                Old-base PR flagged (never auto-merged or retargeted)
              </span>
              <span className="rounded border border-signal-yellow/60 bg-bg-primary px-1.5 py-0.5 text-[10px] text-signal-yellow">
                base: {prBase} ≠ {policyBase}
              </span>
            </div>
            <div className="text-[10.5px] text-text-primary space-y-0.5">
              {prNum ? (
                <div>
                  PR:{" "}
                  {prLink ? (
                    <a
                      href={prLink}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="text-signal-yellow hover:underline"
                    >
                      #{prNum} ↗
                    </a>
                  ) : (
                    <span>#{prNum}</span>
                  )}
                </div>
              ) : null}
              {dispBase && (
                <div className="text-text-secondary">
                  Dispatched base snapshot: <code className="text-text-primary">{dispBase}</code>
                </div>
              )}
              <div>
                Current PR base: <code className="text-signal-yellow">{prBase}</code> · Plan base_branch:{" "}
                <code className="text-text-primary">{policyBase}</code>
              </div>
            </div>
            <p className="text-[10px] text-text-secondary">
              Retarget the PR base branch on GitHub, merge manually into {prBase}, or retry with a fresh worktree against {policyBase}.
            </p>
          </div>
        );
      })()}

      {/* Separated Original Launch Failure vs Latest Retry Error */}
      {(issue.launch_error ?? localLaunchError) && (() => {
        const le = issue.launch_error ?? localLaunchError!;
        return (
          <div
            data-testid="inspector-launch-error"
            className="flex flex-col gap-1 rounded-md border border-signal-red/60 bg-signal-red/10 p-2.5 font-mono text-[11px]"
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <strong className="text-signal-red">Original launch failure</strong>
              <span className="text-[10px] text-text-muted">
                {le.phase ? `${le.phase}` : "launch"}
                {le.code ? ` · ${le.code}` : ""}
              </span>
            </div>
            <p className="text-[11px] text-text-primary break-words">{le.message}</p>
            <span className="text-[10px] text-text-muted">{le.occurred_at}</span>
          </div>
        );
      })()}

      {(issue.retry_error ?? localRetryError) && (() => {
        const re = issue.retry_error ?? localRetryError!;
        return (
          <div
            data-testid="inspector-retry-error"
            className="flex flex-col gap-1 rounded-md border border-signal-yellow/60 bg-signal-yellow/10 p-2.5 font-mono text-[11px]"
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <strong className="text-signal-yellow">Latest retry error</strong>
              <span className="text-[10px] text-text-muted">
                {re.retry_mode ? `mode: ${re.retry_mode}` : "retry"}
                {re.code ? ` · ${re.code}` : ""}
              </span>
            </div>
            <p className="text-[11px] text-text-primary break-words">{re.message}</p>
            <span className="text-[10px] text-text-muted">{re.occurred_at}</span>
          </div>
        );
      })()}

      {/* Retained Worktree & Recovery (Resume / Fresh worktree / Safe cleanup) */}
      {issue.worktree?.exists && (() => {
        const wt = issue.worktree;
        const canRetryIssue =
          !isContainer &&
          !isTerminal &&
          (effectiveMode === "fab" ||
            effectiveMode === "code" ||
            effectiveMode === "agent" ||
            effectiveMode === "operator");
        return (
          <div
            data-testid="inspector-worktree-section"
            className="flex flex-col gap-2 rounded-md border border-border bg-bg-inset p-2.5 font-mono text-[11px]"
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <span className="text-[10px] font-bold uppercase tracking-wider text-text-secondary">
                Worktree &amp; Recovery
              </span>
              <div className="flex flex-wrap items-center gap-1 text-[10px]">
                {wt.live_worker && (
                  <span className="rounded border border-cyan-400/50 bg-cyan-400/10 px-1.5 py-0.5 text-cyan-400">
                    Live worker
                  </span>
                )}
                {wt.can_safe_cleanup && (
                  <span className="rounded border border-signal-green/50 bg-signal-green/10 px-1.5 py-0.5 text-signal-green">
                    Clean
                  </span>
                )}
                {wt.modified_count > 0 && (
                  <span className="rounded border border-signal-yellow/50 bg-signal-yellow/10 px-1.5 py-0.5 text-signal-yellow">
                    {wt.modified_count} modified
                  </span>
                )}
                {wt.untracked_count > 0 && (
                  <span className="rounded border border-signal-yellow/50 bg-signal-yellow/10 px-1.5 py-0.5 text-signal-yellow">
                    {wt.untracked_count} untracked
                  </span>
                )}
                {wt.unpushed_commits > 0 && (
                  <span className="rounded border border-signal-yellow/50 bg-signal-yellow/10 px-1.5 py-0.5 text-signal-yellow">
                    {wt.unpushed_commits} unpushed
                  </span>
                )}
              </div>
            </div>

            <div className="text-[10.5px] text-text-secondary space-y-0.5">
              {wt.path && (
                <div className="truncate" title={wt.path}>
                  path: <code className="text-text-primary">{wt.name || wt.path}</code>
                </div>
              )}
              {wt.branch && (
                <div className="truncate">
                  branch: <code className="text-text-primary">{wt.branch}</code>
                </div>
              )}
            </div>

            {wt.sample_dirty_files && wt.sample_dirty_files.length > 0 && (
              <ul className="border border-border bg-bg-primary px-2 py-1 text-[10px] text-text-secondary space-y-0.5">
                {wt.sample_dirty_files.map((f) => (
                  <li key={f} className="truncate">
                    {f}
                  </li>
                ))}
              </ul>
            )}

            {wt.cleanup_blocked_reason && (
              <p
                data-testid="inspector-worktree-blocked-reason"
                className="text-[10px] text-signal-yellow"
              >
                {wt.cleanup_blocked_reason}
              </p>
            )}

            <div className="flex flex-wrap items-center gap-1.5">
              {canRetryIssue && (
                <>
                  <button
                    type="button"
                    data-testid="inspector-worktree-resume-btn"
                    disabled={busy || cleanupBusy || isDisconnected}
                    onClick={() => handleIdempotentRetry("resume")}
                    className={`${BTN} border-signal-blue/60 text-signal-blue disabled:opacity-45`}
                  >
                    Resume
                  </button>
                  <button
                    type="button"
                    data-testid="inspector-worktree-fresh-btn"
                    disabled={busy || cleanupBusy || isDisconnected || !wt.can_safe_cleanup}
                    title={
                      wt.cleanup_blocked_reason ||
                      "Delete clean retained worktree and recreate off base_branch"
                    }
                    onClick={() => handleIdempotentRetry("fresh")}
                    className={`${BTN} border-accent/60 text-accent disabled:opacity-45`}
                  >
                    Fresh worktree
                  </button>
                </>
              )}
              <button
                type="button"
                data-testid="inspector-worktree-cleanup-btn"
                disabled={cleanupBusy || busy || isDisconnected || !wt.can_safe_cleanup}
                title={wt.cleanup_blocked_reason || "Delete clean retained worktree"}
                onClick={handleSafeCleanup}
                className={`${BTN} border-border text-text-primary hover:border-signal-red/60 disabled:opacity-45`}
              >
                {cleanupBusy ? "Cleaning…" : "Safe cleanup"}
              </button>
            </div>
          </div>
        );
      })()}

      {/* Launch Preflight */}
      {(preflightOverride ?? issue.preflight) && (() => {
        const pf = preflightOverride ?? issue.preflight!;
        const statusCls =
          pf.status === "error"
            ? "border-signal-red/50 bg-signal-red/10 text-signal-red"
            : pf.status === "warning"
              ? "border-signal-yellow/50 bg-signal-yellow/10 text-signal-yellow"
              : "border-signal-green/50 bg-signal-green/10 text-signal-green";
        return (
          <div
            data-testid="inspector-preflight-section"
            className="flex flex-col gap-2 rounded-md border border-border bg-bg-inset p-2.5 font-mono text-[11px]"
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <div className="flex items-center gap-1.5">
                <span className="text-[10px] font-bold uppercase tracking-wider text-text-secondary">
                  Launch Preflight
                </span>
                <span
                  data-testid="inspector-preflight-status"
                  className={`rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase ${statusCls}`}
                >
                  {pf.status}
                </span>
              </div>
              <button
                type="button"
                data-testid="inspector-preflight-recheck-btn"
                disabled={preflightBusy || isDisconnected}
                onClick={handleRecheckPreflight}
                className="rounded border border-border bg-bg-primary px-2 py-0.5 text-[10px] text-text-secondary hover:border-accent hover:text-text-primary disabled:opacity-45"
              >
                {preflightBusy ? "Checking…" : "Re-check preflight"}
              </button>
            </div>

            <div className="grid grid-cols-2 gap-x-3 gap-y-1 text-[10.5px]">
              <div className="truncate">
                <span className="text-text-muted">repo:</span>{" "}
                <span className="text-text-primary" title={pf.repo_path || pf.repo_name}>
                  {pf.repo_name || "-"}
                </span>
              </div>
              <div className="truncate">
                <span className="text-text-muted">base:</span>{" "}
                <span className="text-text-primary">{pf.base_branch || "default"}</span>
              </div>
              <div className="truncate">
                <span className="text-text-muted">mode:</span>{" "}
                <span className="text-text-primary">{pf.execution_mode || "unset"}</span>
              </div>
              <div className="truncate">
                <span className="text-text-muted">fab/:</span>{" "}
                <span className="text-text-primary">{pf.has_fab ? "present" : "absent"}</span>
              </div>
              <div className="col-span-2 truncate">
                <span className="text-text-muted">worktree init:</span>{" "}
                <span className="text-text-primary">
                  {pf.worktree_init_script || "none"}{" "}
                  <span className="text-text-muted">({pf.worktree_init_source})</span>
                </span>
              </div>
            </div>

            {pf.checks &&
              pf.checks.filter((c) => c.severity !== "ok").length > 0 && (
                <div className="space-y-1">
                  {pf.checks
                    .filter((c) => c.severity !== "ok")
                    .map((chk) => (
                      <div
                        key={chk.code}
                        data-testid={`inspector-preflight-check-${chk.code}`}
                        className={`rounded border px-2 py-1 text-[10.5px] ${
                          chk.severity === "error"
                            ? "border-signal-red/50 bg-signal-red/10 text-signal-red"
                            : "border-signal-yellow/50 bg-signal-yellow/10 text-signal-yellow"
                        }`}
                      >
                        <div>
                          <strong>{chk.code}:</strong> {chk.message}
                        </div>
                        {chk.remediation && (
                          <div className="text-[10px] text-text-secondary mt-0.5">
                            {chk.remediation}
                          </div>
                        )}
                      </div>
                    ))}
                </div>
              )}
          </div>
        );
      })()}

      {/* Path 1: Decide now (inline composer or single non-duplicate trigger) */}
      {canAnswer && !rejectOpen && (
        answerOpen ? (
          <div
            data-testid="inspector-answer-form"
            className="flex flex-col gap-2 rounded-md border border-signal-yellow/60 bg-bg-inset p-2.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <span className="font-mono text-[10px] font-bold uppercase tracking-wider text-signal-yellow">
                {isGate
                  ? artifacts.length > 0
                    ? "REVIEW ARTIFACT & DECIDE"
                    : "REVIEW & DECIDE"
                  : "DECIDE NOW · FINALIZE INLINE"}
              </span>
              {renderArtifactButtons()}
            </div>

            {(inlineOptions.length > 0 || !isGate) && (
              <div className="flex flex-wrap gap-1">
                {inlineOptions.map((opt) => {
                  const active = selectedOptLabel === opt.label;
                  return (
                    <button
                      key={opt.label}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setSelectedOptLabel(active ? null : opt.label)}
                      className={`${CHIP} ${
                        active
                          ? "border-accent-green bg-accent-green/15 text-accent-green"
                          : "border-border bg-bg-card text-text-primary hover:border-accent"
                      }`}
                    >
                      {opt.label}
                      {opt.recommended ? " ★" : ""}
                    </button>
                  );
                })}
                <button
                  type="button"
                  aria-pressed={selectedOptLabel === null}
                  onClick={() => setSelectedOptLabel(null)}
                  className={`${CHIP} ${
                    selectedOptLabel === null
                      ? "border-accent-green bg-accent-green/15 text-accent-green"
                      : "border-border bg-bg-card text-text-primary hover:border-accent"
                  }`}
                >
                  Custom answer
                </button>
              </div>
            )}

            <textarea
              rows={3}
              value={answerNote}
              onChange={(e) => setAnswerNote(e.target.value)}
              placeholder={
                selectedOptLabel
                  ? `Optional note on "${selectedOptLabel}"…`
                  : "Custom answer or rationale (no chip required)…"
              }
              className={`w-full resize-y rounded border border-border bg-bg-primary px-2 py-1.5 text-xs text-text-primary ${INPUT_COARSE} ${INPUT_FOCUS}`}
            />
            <div className="flex flex-wrap gap-1.5">
              <button
                type="button"
                disabled={busy}
                onClick={handleAnswerSubmit}
                className={`${BTN} border-accent-green/60 text-accent-green`}
              >
                {busy
                  ? "Saving…"
                  : isGate
                    ? "✓ Approve Gate → Done"
                    : "✓ Finalize Decision → Done"}
              </button>
              {isGate && canReject && (
                <button
                  type="button"
                  disabled={busy}
                  data-testid="inspector-reject-btn"
                  onClick={() => {
                    setAnswerOpen(false);
                    setConfirmCancel(false);
                    setRejectOpen(true);
                  }}
                  className={`${BTN} border-signal-red/60 text-signal-red`}
                >
                  ✕ Reject → Canceled
                </button>
              )}
              <button
                type="button"
                disabled={busy}
                onClick={() => setAnswerOpen(false)}
                className={BTN}
              >
                Cancel
              </button>
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              disabled={busy}
              data-testid="inspector-decide-trigger"
              onClick={handleOpenAnswer}
              className={`${BTN} border-accent-green/60 text-accent-green`}
            >
              {isGate ? "✓ Approve Gate" : "✓ Decide now"}
            </button>
            {canReject && (
              <button
                type="button"
                disabled={busy}
                data-testid="inspector-reject-btn"
                onClick={() => {
                  setAnswerOpen(false);
                  setConfirmCancel(false);
                  setRejectOpen(true);
                }}
                className={`${BTN} border-signal-red/60 text-signal-red`}
              >
                ✕ Reject → Canceled
              </button>
            )}
            {renderArtifactButtons()}
          </div>
        )
      )}

      {/* Non-answerable card that still allows reject */}
      {!canAnswer && canReject && !rejectOpen && (
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={busy}
            data-testid="inspector-reject-btn"
            onClick={() => {
              setAnswerOpen(false);
              setConfirmCancel(false);
              setRejectOpen(true);
            }}
            className={`${BTN} border-signal-red/60 text-signal-red`}
          >
            ✕ Reject → Canceled
          </button>
          {renderArtifactButtons()}
        </div>
      )}

      {/* Inline Gate Reject Composer */}
      {rejectOpen && canReject && (
        <div
          role="group"
          aria-label="Reject gate"
          data-testid="inspector-reject-form"
          className="flex flex-col gap-2 rounded-md border border-signal-red/60 bg-bg-inset p-2.5"
        >
          <div className="flex flex-wrap items-center justify-between gap-1.5">
            <span className="font-mono text-[10px] font-bold uppercase tracking-wider text-signal-red">
              Reject {issue.identifier} → Canceled
            </span>
            {renderArtifactButtons()}
          </div>
          <p className="text-[11px] text-text-secondary">
            Rejecting sets this gate to <code>Canceled</code> and pauses downstream dependents
            (fail-closed).
          </p>
          <textarea
            rows={2}
            value={rejectReason}
            onChange={(e) => setRejectReason(e.target.value)}
            placeholder="Why is this gate denied?"
            className={`w-full resize-y rounded border border-border bg-bg-primary px-2 py-1.5 text-xs text-text-primary ${INPUT_COARSE} ${INPUT_FOCUS}`}
          />
          <div className="flex flex-wrap gap-1.5">
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                setRejectOpen(false);
                setRejectReason("");
                if (canAnswer && isHitlActionable) {
                  setAnswerOpen(true);
                }
              }}
              className={BTN}
            >
              Keep
            </button>
            <button
              type="button"
              disabled={busy || rejectReason.trim() === ""}
              onClick={handleRejectSubmit}
              className={`${BTN} border-signal-red/60 text-signal-red disabled:opacity-45`}
            >
              {busy ? "Rejecting…" : "Confirm Reject"}
            </button>
          </div>
        </div>
      )}

      {/* 2-step Cancel confirmation */}
      {confirmCancel && canCancelIssue && (
        <div
          role="group"
          aria-label="Confirm cancel"
          className="flex flex-wrap items-center gap-2 rounded-md border border-signal-red/60 bg-bg-inset p-2.5"
        >
          <span className="font-mono text-[11px] text-text-primary">
            Cancel {issue.identifier} in Linear?
          </span>
          <button
            type="button"
            disabled={busy}
            onClick={() => setConfirmCancel(false)}
            className={BTN}
          >
            Keep
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() =>
              void runMutation(() =>
                movePlanIssue(detail.project.slug_id, issue.identifier, "Canceled"),
              )
            }
            className={`${BTN} border-signal-red/60 text-signal-red`}
          >
            Cancel issue
          </button>
        </div>
      )}

      {/* Path 2: Discuss first (never closes the issue) */}
      {!isTerminal && (
        <div data-testid="inspector-discuss-section" className="flex flex-col gap-1.5">
          <div className="font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
            DISCUSS FIRST · DOES NOT CLOSE ISSUE
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              disabled={busy}
              onClick={handleDiscuss}
              className={`${BTN} border-signal-blue/60 text-signal-blue`}
            >
              Discuss with Operator
            </button>
            <button
              type="button"
              disabled={busy || isUnboundNoTab}
              onClick={handleChart}
              className={`${BTN} border-marker-ink/60 text-marker-ink`}
            >
              {tab ? `↗ Focus ${formatPlanTabLabel(tab)}` : "◆ Chart in Tab"}
            </button>
          </div>
          {isUnboundNoTab && (
            <p
              data-testid="inspector-unbound-chart-hint"
              className="font-mono text-[10.5px] text-text-secondary"
            >
              Bind a workspace to chart in tab — Discuss with Operator works now.
            </p>
          )}
        </div>
      )}

      {/* Quiet Utility Footer & ⋯ More actions overflow */}
      {(card || issueHref || hasMoreItems) && (
        <div
          ref={moreRef}
          data-testid="inspector-utility-footer"
          className="relative flex flex-wrap items-center justify-between gap-2 border-t border-border pt-2"
        >
          <div className="flex flex-wrap items-center gap-2 font-mono text-[10.5px] text-text-secondary">
            {issueHref && (
              <a
                href={issueHref}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-h-[28px] coarse:min-h-[36px] items-center hover:text-text-primary hover:underline"
              >
                Linear ↗
              </a>
            )}
            {card && (
              <button
                type="button"
                onClick={() => onOpenClearQueue(issue.identifier)}
                className="inline-flex min-h-[28px] coarse:min-h-[36px] items-center text-signal-yellow hover:underline"
              >
                Clear Queue
              </button>
            )}
          </div>

          {hasMoreItems && (
            <button
              type="button"
              aria-haspopup="menu"
              aria-expanded={moreOpen}
              data-testid="inspector-more-actions-btn"
              onClick={() => setMoreOpen((v) => !v)}
              className={BTN}
            >
              ⋯ More actions
            </button>
          )}

          {moreOpen && (
            <div
              role="menu"
              aria-label="More issue actions"
              data-testid="inspector-more-menu"
              className="absolute bottom-full right-0 z-20 mb-1 flex w-52 max-w-[calc(100vw-2rem)] flex-col gap-0.5 rounded-md border border-accent-green/60 bg-bg-card p-1.5 shadow-xl"
            >
              {canMoveReady && (
                <button
                  type="button"
                  role="menuitem"
                  disabled={busy}
                  onClick={() => {
                    setMoreOpen(false);
                    void runMutation(() =>
                      movePlanIssue(detail.project.slug_id, issue.identifier, "Ready", {
                        ...(issue.updated_at ? { expectedUpdatedAt: issue.updated_at } : {}),
                      }),
                    );
                  }}
                  className={`${MENU_ITEM} text-signal-blue`}
                >
                  ▶ Move → Ready
                </button>
              )}
              {canMoveBacklog && (
                <button
                  type="button"
                  role="menuitem"
                  disabled={busy}
                  onClick={() => {
                    setMoreOpen(false);
                    void runMutation(() =>
                      movePlanIssue(detail.project.slug_id, issue.identifier, "Backlog", {
                        ...(issue.updated_at ? { expectedUpdatedAt: issue.updated_at } : {}),
                      }),
                    );
                  }}
                  className={`${MENU_ITEM} text-text-primary`}
                >
                  ⏸ Ready → Backlog
                </button>
              )}
              {card && (
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMoreOpen(false);
                    onOpenClearQueue(issue.identifier);
                  }}
                  className={`${MENU_ITEM} text-signal-yellow`}
                >
                  ◆ Open Clear Queue
                </button>
              )}
              {issueHref && (
                <a
                  role="menuitem"
                  href={issueHref}
                  target="_blank"
                  rel="noopener noreferrer"
                  onClick={() => setMoreOpen(false)}
                  className={`${MENU_ITEM} text-text-primary`}
                >
                  ↗ Open in Linear
                </a>
              )}
              {canCancelIssue && (
                <button
                  type="button"
                  role="menuitem"
                  disabled={busy}
                  onClick={() => {
                    setMoreOpen(false);
                    setAnswerOpen(false);
                    setRejectOpen(false);
                    setConfirmCancel(true);
                  }}
                  className={`${MENU_ITEM} text-signal-red`}
                >
                  ✕ Cancel issue…
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {/* Sub-issues for CONTAINER */}
      {subIssues.length > 0 && (
        <div>
          <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
            Sub-Issues ({doneSubCount}/{subIssues.length} Done)
          </div>
          <div className="flex flex-col gap-1">
            {subIssues.map((sub) => {
              const subBucket = normalizeBucket(sub);
              return (
                <button
                  key={sub.identifier}
                  type="button"
                  onClick={() => onSelectIssue(sub.identifier)}
                  className="flex w-full min-h-[28px] coarse:min-h-[36px] items-center justify-between gap-2 rounded border border-border bg-bg-inset px-2 py-1 text-left font-mono text-[10.5px] text-text-primary hover:border-accent"
                >
                  <span className="min-w-0 truncate">
                    {sub.identifier} · {sub.title}
                  </span>
                  <span
                    className={`shrink-0 rounded-full border px-1.5 py-0.5 text-[9px] font-semibold leading-none ${BUCKET_META[subBucket].chipClass}`}
                  >
                    {BUCKET_META[subBucket].short}
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* ## Result Handoff */}
      <div>
        <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
          ## Result Handoff
        </div>
        <div className="rounded-md border border-border bg-bg-inset px-2.5 py-2 text-text-primary">
          {issue.result?.body ? (
            <Markdown source={issue.result.body} />
          ) : (
            <span className="text-text-secondary">No ## Result recorded yet</span>
          )}
        </div>
      </div>

      {/* Blocked By */}
      <div>
        <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
          Blocked By ({blockers.length})
        </div>
        <div className="flex flex-wrap gap-1">
          {blockers.length > 0 ? (
            blockers.map((b) => {
              const bBucket = normalizeBucket(b);
              const isCan = canceledSet.has(b.identifier);
              const isUnmet = unmetSet.has(b.identifier);
              return (
                <button
                  key={b.identifier}
                  type="button"
                  onClick={() => onSelectIssue(b.identifier)}
                  className={`min-h-[26px] coarse:min-h-[36px] rounded border px-1.5 py-0.5 font-mono text-[10.5px] transition-colors ${
                    isCan
                      ? "border-signal-red bg-bg-card text-signal-red"
                      : isUnmet
                        ? "border-marker-ink/60 bg-bg-card text-marker-ink"
                        : "border-border bg-bg-card text-text-primary hover:border-accent"
                  }`}
                >
                  {b.identifier} · {BUCKET_META[bBucket].short}
                </button>
              );
            })
          ) : (
            <span className="text-text-secondary">None</span>
          )}
        </div>
      </div>

      {/* Blocks */}
      <div>
        <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
          Blocks ({blocks.length})
        </div>
        <div className="flex flex-wrap gap-1">
          {blocks.length > 0 ? (
            blocks.map((b) => {
              const bBucket = normalizeBucket(b);
              return (
                <button
                  key={b.identifier}
                  type="button"
                  onClick={() => onSelectIssue(b.identifier)}
                  className="min-h-[26px] coarse:min-h-[36px] rounded border border-border bg-bg-card px-1.5 py-0.5 font-mono text-[10.5px] text-text-primary hover:border-accent"
                >
                  {b.identifier} · {BUCKET_META[bBucket].short}
                </button>
              );
            })
          ) : (
            <span className="text-text-secondary">Leaf</span>
          )}
        </div>
      </div>

      {/* Related (context only — no execution arrow) */}
      <div data-testid="inspector-related-section">
        <div className="mb-1 flex items-center justify-between gap-2 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
          <span>Related (context) ({relatedKeys.length})</span>
        </div>
        <div className="flex flex-wrap gap-1">
          {relatedKeys.length > 0 ? (
            relatedKeys.map((relKey) => {
              const target = byKey.get(relKey);
              const relBucket = target ? normalizeBucket(target) : null;
              return target ? (
                <button
                  key={relKey}
                  type="button"
                  data-testid={`inspector-related-link-${relKey}`}
                  onClick={() => onSelectIssue(relKey)}
                  className="min-h-[26px] coarse:min-h-[36px] rounded border border-border bg-bg-card px-1.5 py-0.5 font-mono text-[10.5px] text-text-primary hover:border-accent"
                >
                  {relKey}
                  {relBucket ? ` · ${BUCKET_META[relBucket].short}` : ""}
                </button>
              ) : (
                <span
                  key={relKey}
                  data-testid={`inspector-related-link-${relKey}`}
                  className="min-h-[26px] inline-flex items-center rounded border border-border bg-bg-inset px-1.5 py-0.5 font-mono text-[10.5px] text-text-secondary"
                >
                  {relKey}
                </span>
              );
            })
          ) : (
            <span className="text-text-secondary">None</span>
          )}
        </div>
        {relatedKeys.length > 0 && (
          <p className="mt-1 font-mono text-[10px] text-text-muted">
            Context links only — no execution arrow or blocking semantics.
          </p>
        )}
      </div>

      {/* Description */}
      <div>
        <div className="mb-1 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary">
          Description
        </div>
        <div className="rounded-md border border-border bg-bg-inset px-2.5 py-2 text-text-secondary">
          {issue.description ? (
            <Markdown source={issue.description} />
          ) : (
            <span>No description</span>
          )}
        </div>
      </div>
    </div>
  );
}
