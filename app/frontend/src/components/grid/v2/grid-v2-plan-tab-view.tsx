import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  getPlan,
  newPlanOpId,
  pausePlan,
  type PlanBucket,
  type PlanDetail,
  type PlanIssue,
  type PlanRow,
  type QuietActionKind,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { LogoSpinner } from "@/components/logo-spinner";
import { ArtifactPreviewModal } from "@/components/plan/artifact-preview-modal";
import {
  DagCanvas,
  type DagViewportChangeReason,
  type DagViewportTransform,
  type DagZoomCommand,
} from "@/components/plan/dag-canvas";
import { computeDagLayout, filterVisiblePlanIssues } from "@/components/plan/dag-layout";
import { IssueInspector } from "@/components/plan/issue-inspector";
import { PlanAuthorityModal } from "@/components/plan/plan-authority-modal";
import { PlanBaseBranchModal } from "@/components/plan/plan-base-branch-modal";
import { PlanQuietBanner } from "@/components/plan/plan-quiet-banner";
import { PlanRetargetModal } from "@/components/plan/plan-retarget-modal";
import {
  BUCKET_META,
  KIND_BADGE_CLASS,
  PLAN_BUCKETS_ORDER,
  describePRPill,
  normalizeBucket,
} from "@/components/plan/plan-buckets";
import { useOptionalToast } from "@/components/toast";
import { usePlanQueue } from "@/contexts/plan-context";
import { usePlanDetail } from "@/hooks/use-plan";
import { setComposeText } from "@/lib/compose-draft-store";
import { resolveTabDisplayTitle } from "@/lib/grid-v2-display-name";
import {
  adaptGridV2PlanView,
  gridV2TabAddressView,
  serializePlanViewportFilters,
} from "@/lib/grid-v2-view-adapters";
import {
  buildMilestoneListGroups,
  classifyPlanStateError,
  formatWorkerStillRunningNotice,
  getDirectStateAction,
  type PlanStateMutationErrorInfo,
  transitionSinglePlanIssue,
} from "@/components/plan/plan-state-helpers";
import type { PlanArtifact } from "@/lib/plan-artifacts";
import type {
  PlanBinding,
  PlanTabViewport,
  TabV2,
  WorkspaceDocV2,
  WorkspaceSelection,
} from "@/types/grid-v2";

const VIEWPORT_DEBOUNCE_MS = 250;
const WIDE_INSPECTOR_MIN_WIDTH = 720;

export const PLAN_TAB_COMMAND_EVENT = "grid:plan-tab-command";

export interface PlanActionCommand {
  id: number;
  type: "toggle_pause" | "retarget" | "edit_authority" | "edit_base_branch";
  issueKey?: string;
}

export interface PlanTabSummary {
  done: number;
  total: number;
  zoom: number;
  paused?: boolean;
  authority?: string;
  baseBranch?: string;
}

export interface GridV2PlanTabViewProps {
  tab: TabV2;
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  liveViews?: boolean;
  zoomCommand?: DagZoomCommand | null;
  actionCommand?: PlanActionCommand | null;
  onFocusTab: (tabId: string) => void;
  onSelectTab?: (tabId: string) => void;
  onUpdateViewport?: (tabId: string, viewport: PlanTabViewport) => void;
  onPlanSummaryChange?: (tabId: string, summary: PlanTabSummary | null) => void;
}

function buildFallbackPlanDetail(
  projectRef: string,
  slugId: string,
  tab: TabV2,
  workspace: WorkspaceDocV2,
  binding: PlanBinding | null,
  planRow?: PlanRow | null,
): PlanDetail {
  const orgSlug = binding?.org_slug || planRow?.org_slug || "shllai";
  const name = planRow?.name || tab.title || slugId || "Plan";
  const issues: PlanIssue[] = [
    {
      identifier: "SHL-188",
      title: "First-class Plan & Settings Tabs",
      url: `https://linear.app/${orgSlug}/issue/SHL-188`,
      description: "Promote Plan DAG and Settings into first-class Grid Tabs.",
      kind: "build",
      actor: "ai",
      repo: "grid",
      canonical_state: "In Progress",
      bucket: "AI_RUNNING",
      unlock_count: 1,
      reason: "Active worker executing in workspace",
      blocks: ["SHL-192"],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-192",
      title: "Role-based Operator handoff",
      url: `https://linear.app/${orgSlug}/issue/SHL-192`,
      description: "Bind Host & Plan Operator roles to terminal Tabs.",
      kind: "build",
      actor: "ai",
      repo: "grid",
      canonical_state: "Done",
      bucket: "DONE",
      unlock_count: 0,
      reason: "",
      blocks: [],
      blocked_by: ["SHL-188"],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-199",
      title: "Adaptive Pane Tab Bar & Toolbar",
      url: `https://linear.app/${orgSlug}/issue/SHL-199`,
      description: "Project kind-specific controls into the shared toolbar.",
      kind: "decision",
      actor: "human",
      repo: "grid",
      canonical_state: "Needs Input",
      bucket: "HITL_ACTIONABLE",
      unlock_count: 2,
      reason: "Awaiting confirmation on toolbar folding breakpoints",
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-159",
      title: "Deprecated onboarding detour",
      url: `https://linear.app/${orgSlug}/issue/SHL-159`,
      description: "Superseded by workspace Tabs.",
      kind: "research",
      actor: "ai",
      repo: "grid",
      canonical_state: "Canceled",
      bucket: "CANCELED",
      unlock_count: 0,
      reason: "Canceled",
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
  ];

  return {
    project: {
      slug_id: slugId,
      name,
      url: `https://linear.app/${orgSlug}/project/${slugId}`,
      org_slug: orgSlug,
      org_name: planRow?.org_name,
      policy: {
        authority: "build",
        merge_mode: "cherry-pick-ladder",
        review_cap: 3,
      },
    },
    workspaces: [workspace.host_id],
    issues,
    human_queue: ["SHL-199"],
    clear_queue: [],
    hitl_quiescent: false,
    plan_complete: false,
  };
}

/**
 * Interactive first-class `kind: "plan"` Tab body.
 *
 * Keyed strictly by `tab.id` so multiple open Plan Tabs referencing the same
 * `project_ref` maintain independent `mode`, `pan_x`, `pan_y`, `zoom`,
 * `filters`, and `selectedKey` state while sharing live server plan data.
 */
export function GridV2PlanTabView({
  tab,
  workspace,
  selection,
  liveViews = false,
  zoomCommand = null,
  actionCommand = null,
  onFocusTab,
  onSelectTab,
  onUpdateViewport,
  onPlanSummaryChange,
}: GridV2PlanTabViewProps) {
  const toast = useOptionalToast();
  const planQueue = usePlanQueue();
  const address = gridV2TabAddressView(tab);
  const view = adaptGridV2PlanView(tab, workspace, selection);
  const { projectRef, slugId, viewport, filters, binding } = view;
  const mode = viewport.mode ?? "dag";

  const rootRef = useRef<HTMLDivElement | null>(null);
  const [containerWidth, setContainerWidth] = useState<number>(800);
  useEffect(() => {
    const el = rootRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const measure = () => {
      const w = Math.round(el.getBoundingClientRect().width || el.clientWidth);
      if (w > 0) setContainerWidth(w);
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const livePlan = usePlanDetail(slugId || null, {
    enabled: liveViews && Boolean(slugId),
  });

  const matchingRow = useMemo(() => {
    if (!slugId) return null;
    const list = planQueue?.plans ?? planQueue?.boundPlans ?? [];
    return (
      list.find(
        (p) =>
          p.slug_id === slugId ||
          (binding?.org_slug && p.slug_id === binding.project_slug && p.org_slug === binding.org_slug),
      ) ?? null
    );
  }, [binding?.org_slug, binding?.project_slug, planQueue?.boundPlans, planQueue?.plans, slugId]);

  const queueMatchedDetail =
    planQueue?.detail && planQueue.detail.project.slug_id === slugId
      ? planQueue.detail
      : null;

  const fallbackDetail = useMemo(
    () =>
      !liveViews && slugId
        ? buildFallbackPlanDetail(projectRef, slugId, tab, workspace, binding, matchingRow)
        : null,
    [binding, liveViews, matchingRow, projectRef, slugId, tab, workspace],
  );

  const detail: PlanDetail | null = livePlan.detail ?? queueMatchedDetail ?? fallbackDetail;
  const isDisconnected = livePlan.disconnected;

  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [narrowInspectorOpen, setNarrowInspectorOpen] = useState(false);
  const [wideInspectorOpen, setWideInspectorOpen] = useState(true);
  const [previewArtifact, setPreviewArtifact] = useState<PlanArtifact | null>(null);
  const [listBusyKey, setListBusyKey] = useState<string | null>(null);
  const [listStateError, setListStateError] = useState<PlanStateMutationErrorInfo | null>(null);
  const [listStateNotice, setListStateNotice] = useState<string | null>(null);
  const [retargetOpen, setRetargetOpen] = useState(false);
  const [retargetKeys, setRetargetKeys] = useState<string[] | undefined>(undefined);
  const [authorityOpen, setAuthorityOpen] = useState(false);
  const [baseBranchOpen, setBaseBranchOpen] = useState(false);
  const [pauseBusy, setPauseBusy] = useState(false);
  const [liveZoom, setLiveZoom] = useState<number>(
    typeof viewport.zoom === "number" && viewport.zoom > 0 ? viewport.zoom : 1,
  );

  useEffect(() => {
    if (typeof viewport.zoom === "number" && viewport.zoom > 0) {
      setLiveZoom(viewport.zoom);
    }
  }, [viewport.zoom]);

  useEffect(() => {
    setPreviewArtifact(null);
  }, [selectedKey]);

  const onFocusTabRef = useRef(onFocusTab);
  onFocusTabRef.current = onFocusTab;
  const isFocusedRef = useRef(view.focused);
  isFocusedRef.current = view.focused;
  const requestFocusIfNeeded = useCallback(() => {
    if (!isFocusedRef.current) {
      onFocusTabRef.current(tab.id);
    }
  }, [tab.id]);

  // Keep latest persisted viewport ref so debounced pan/zoom writes never clobber
  // newer discrete `mode` or `filters` mutations made from the toolbar.
  const persistedViewportRef = useRef<PlanTabViewport>(viewport);
  persistedViewportRef.current = viewport;
  const pendingTransformRef = useRef<DagViewportTransform | null>(null);
  const pendingDirtyRef = useRef(false);
  const debounceTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const onUpdateViewportRef = useRef(onUpdateViewport);
  onUpdateViewportRef.current = onUpdateViewport;

  const commitTransform = useCallback(
    (next: DagViewportTransform) => {
      const base = persistedViewportRef.current;
      const merged: PlanTabViewport = {
        ...base,
        mode: base.mode ?? "dag",
        pan_x: Math.round(next.x * 100) / 100,
        pan_y: Math.round(next.y * 100) / 100,
        zoom: Math.round(next.scale * 1000) / 1000,
      };
      pendingDirtyRef.current = false;
      pendingTransformRef.current = null;
      onUpdateViewportRef.current?.(tab.id, merged);
    },
    [tab.id],
  );

  // Flush any pending continuous pan/zoom write when this Tab unmounts.
  useEffect(() => {
    return () => {
      if (debounceTimerRef.current !== null) {
        clearTimeout(debounceTimerRef.current);
        debounceTimerRef.current = null;
      }
      if (pendingDirtyRef.current && pendingTransformRef.current) {
        commitTransform(pendingTransformRef.current);
      }
    };
  }, [commitTransform]);

  const handleCanvasViewportChange = useCallback(
    (next: DagViewportTransform, reason: DagViewportChangeReason) => {
      setLiveZoom(next.scale);
      if (reason === "zoom" || reason === "fit") {
        if (debounceTimerRef.current !== null) {
          clearTimeout(debounceTimerRef.current);
          debounceTimerRef.current = null;
        }
        commitTransform(next);
        return;
      }
      pendingTransformRef.current = next;
      pendingDirtyRef.current = true;
      if (debounceTimerRef.current !== null) {
        clearTimeout(debounceTimerRef.current);
      }
      debounceTimerRef.current = setTimeout(() => {
        debounceTimerRef.current = null;
        if (pendingDirtyRef.current && pendingTransformRef.current) {
          commitTransform(pendingTransformRef.current);
        }
      }, VIEWPORT_DEBOUNCE_MS);
    },
    [commitTransform],
  );

  const visibleIssues = useMemo(
    () => filterVisiblePlanIssues(detail?.issues ?? [], filters.showCanceled),
    [detail?.issues, filters.showCanceled],
  );

  const filteredIssues = useMemo(() => {
    if (filters.bucket === "ALL") return visibleIssues;
    return visibleIssues.filter((i) => normalizeBucket(i) === filters.bucket);
  }, [filters.bucket, visibleIssues]);

  const collapsedMilestoneIds = useMemo(
    () => new Set(filters.collapsedMilestones ?? []),
    [filters.collapsedMilestones],
  );

  const handleToggleMilestone = useCallback(
    (milestoneId: string) => {
      const baseViewport = persistedViewportRef.current;
      const nextSet = new Set(filters.collapsedMilestones ?? []);
      if (nextSet.has(milestoneId)) nextSet.delete(milestoneId);
      else nextSet.add(milestoneId);
      const nextCollapsed = Array.from(nextSet).sort();
      const nextFilters = serializePlanViewportFilters(
        {
          ...filters,
          collapsedMilestones: nextCollapsed,
        },
        baseViewport.filters,
      );
      onUpdateViewportRef.current?.(tab.id, {
        ...baseViewport,
        filters: nextFilters,
      });
    },
    [filters, tab.id],
  );

  const layout = useMemo(
    () =>
      computeDagLayout(detail?.issues ?? [], detail?.project?.policy, {
        showCanceled: filters.showCanceled,
        milestones: detail?.milestones,
        collapsedMilestoneIds,
      }),
    [collapsedMilestoneIds, detail?.issues, detail?.milestones, detail?.project?.policy, filters.showCanceled],
  );

  const hiddenCanceledCount = filters.showCanceled
    ? 0
    : Math.max(0, (detail?.issues.length ?? 0) - visibleIssues.length);

  const selectedIssue = useMemo(() => {
    if (!detail || visibleIssues.length === 0) return null;
    if (selectedKey) {
      const exact = visibleIssues.find((i) => i.identifier === selectedKey);
      if (exact) return exact;
    }
    const firstQueueKey = detail.clear_queue[0]?.key ?? detail.human_queue?.[0];
    if (firstQueueKey) {
      const queued = visibleIssues.find((i) => i.identifier === firstQueueKey);
      if (queued) return queued;
    }
    return filteredIssues[0] ?? visibleIssues[0] ?? null;
  }, [detail, filteredIssues, selectedKey, visibleIssues]);

  const doneCount = useMemo(
    () => (detail?.issues ?? []).filter((i) => normalizeBucket(i) === "DONE").length,
    [detail?.issues],
  );
  const totalCount = detail?.issues.length ?? 0;

  const isPaused = Boolean(detail?.project?.paused);
  const authority = detail?.project?.policy?.authority;
  const baseBranch = detail?.project?.policy?.base_branch;

  useEffect(() => {
    onPlanSummaryChange?.(
      tab.id,
      detail
        ? {
            done: doneCount,
            total: totalCount,
            zoom: liveZoom,
            paused: isPaused,
            authority,
            baseBranch,
          }
        : null,
    );
  }, [authority, baseBranch, detail, doneCount, isPaused, liveZoom, onPlanSummaryChange, tab.id, totalCount]);

  useEffect(() => {
    return () => {
      onPlanSummaryChange?.(tab.id, null);
    };
  }, [onPlanSummaryChange, tab.id]);

  const handleSelectIssue = useCallback(
    (key: string) => {
      setSelectedKey(key);
      if (containerWidth < WIDE_INSPECTOR_MIN_WIDTH) {
        setNarrowInspectorOpen(true);
      } else {
        setWideInspectorOpen(true);
      }
    },
    [containerWidth],
  );

  const refetchQuietly = useCallback(() => {
    if (!slugId) return;
    void getPlan(slugId).then(
      (fresh) => livePlan.setDetail(fresh),
      () => {},
    );
  }, [livePlan, slugId]);

  const handleTogglePause = useCallback(() => {
    if (!detail || pauseBusy || isDisconnected) return;
    const nextPaused = !detail.project.paused;
    setPauseBusy(true);
    void pausePlan(detail.project.slug_id, nextPaused, { op_id: newPlanOpId() })
      .then((res) => {
        toast?.addToast(
          res.paused
            ? "Plan dispatch paused (running workers continue)."
            : "Plan dispatch resumed.",
          "info",
        );
        refetchQuietly();
      })
      .catch((err: unknown) => {
        toast?.addToast(classifyPlanStateError(err).message, "error");
      })
      .finally(() => {
        setPauseBusy(false);
      });
  }, [detail, isDisconnected, pauseBusy, refetchQuietly, toast]);

  const handleOpenRetarget = useCallback((issueKey?: string) => {
    setRetargetKeys(issueKey ? [issueKey] : undefined);
    setRetargetOpen(true);
  }, []);

  const lastActionCmdIdRef = useRef<number>(0);
  useEffect(() => {
    if (!actionCommand || actionCommand.id === lastActionCmdIdRef.current) return;
    lastActionCmdIdRef.current = actionCommand.id;
    if (actionCommand.type === "toggle_pause") {
      handleTogglePause();
    } else if (actionCommand.type === "retarget") {
      handleOpenRetarget(actionCommand.issueKey);
    } else if (actionCommand.type === "edit_authority") {
      setAuthorityOpen(true);
    } else if (actionCommand.type === "edit_base_branch") {
      setBaseBranchOpen(true);
    }
  }, [actionCommand, handleOpenRetarget, handleTogglePause]);

  useEffect(() => {
    const onPlanCmd = (ev: Event) => {
      if (!(ev instanceof CustomEvent)) return;
      if (ev.detail?.tabId !== tab.id) return;
      if (ev.detail?.type === "toggle_pause") {
        handleTogglePause();
      } else if (ev.detail?.type === "retarget") {
        handleOpenRetarget(typeof ev.detail?.issueKey === "string" ? ev.detail.issueKey : undefined);
      } else if (ev.detail?.type === "edit_authority") {
        setAuthorityOpen(true);
      } else if (ev.detail?.type === "edit_base_branch") {
        setBaseBranchOpen(true);
      }
    };
    document.addEventListener(PLAN_TAB_COMMAND_EVENT, onPlanCmd);
    return () => document.removeEventListener(PLAN_TAB_COMMAND_EVENT, onPlanCmd);
  }, [handleOpenRetarget, handleTogglePause, tab.id]);

  const handleListStateAction = useCallback(
    (iss: PlanIssue) => {
      if (!detail || listBusyKey || isDisconnected) return;
      const action = getDirectStateAction(iss, detail);
      if (!action) return;
      setListBusyKey(iss.identifier);
      setListStateError(null);
      setListStateNotice(null);
      void transitionSinglePlanIssue(detail.project.slug_id, iss, action.targetState)
        .then((res) => {
          const notice = formatWorkerStillRunningNotice(iss.identifier, res);
          if (notice) {
            setListStateNotice(notice);
            toast?.addToast(notice, "info");
          }
          refetchQuietly();
        })
        .catch((err: unknown) => {
          setListStateError(classifyPlanStateError(err));
        })
        .finally(() => {
          setListBusyKey(null);
        });
    },
    [detail, isDisconnected, listBusyKey, refetchQuietly, toast],
  );

  const handleOpenClearQueue = useCallback(
    (focusKey?: string) => {
      planQueue?.openQueue(focusKey);
    },
    [planQueue],
  );

  const handleQuietAction = useCallback(
    (kind: QuietActionKind, targetIssueKey?: string) => {
      switch (kind) {
        case "resume_dispatch":
          handleTogglePause();
          return;
        case "promote_authority":
          setAuthorityOpen(true);
          return;
        case "open_needs_you":
          if (targetIssueKey) handleSelectIssue(targetIssueKey);
          handleOpenClearQueue(targetIssueKey);
          return;
        case "assign_operator": {
          const pill = document.querySelector<HTMLElement>(
            `[data-testid="grid-v2-plan-operator-pill-${tab.id}"]`,
          );
          if (pill) {
            pill.focus();
            pill.click();
          } else {
            toast?.addToast("Assign a Plan Operator Tab from the toolbar OP pill.", "info");
          }
          return;
        }
        case "bind_host":
          toast?.addToast(
            "No execution host bound — select an execution host from the Plans sidebar or Execution Host menu.",
            "info",
          );
          return;
        case "review_old_base_prs":
        case "promote_backlog":
        case "inspect_issue":
          if (targetIssueKey) handleSelectIssue(targetIssueKey);
          return;
        case "none":
          return;
      }
    },
    [handleOpenClearQueue, handleSelectIssue, handleTogglePause, tab.id, toast],
  );

  const handleDiscussIssue = useCallback(
    (_issue: PlanIssue, prompt: string) => {
      const targetOpTabId =
        binding?.operator_tab_id ?? workspace.host_operator_tab_id ?? null;
      if (targetOpTabId && workspace.tabs[targetOpTabId]) {
        setComposeText(`grid-v2:${workspace.host_id}:${targetOpTabId}`, prompt);
        onSelectTab?.(targetOpTabId);
        toast?.addToast(
          `Loaded prompt into ${resolveTabDisplayTitle(workspace.tabs[targetOpTabId])}`,
          "info",
        );
        return;
      }
      toast?.addToast("Assign a Plan or Host Operator terminal Tab to discuss", "info");
    },
    [binding?.operator_tab_id, onSelectTab, toast, workspace.host_id, workspace.host_operator_tab_id, workspace.tabs],
  );

  const initialDagViewport = useMemo(
    () => ({
      x: viewport.pan_x,
      y: viewport.pan_y,
      scale: viewport.zoom,
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [tab.id],
  );

  const milestoneListGroups = useMemo(
    () => buildMilestoneListGroups(filteredIssues, detail?.milestones ?? [], detail?.issues ?? []),
    [detail?.issues, detail?.milestones, filteredIssues],
  );

  const groupedListBuckets = useMemo(() => {
    const byBucket = new Map<PlanBucket, PlanIssue[]>();
    for (const iss of filteredIssues) {
      const bk = normalizeBucket(iss);
      const arr = byBucket.get(bk);
      if (arr) arr.push(iss);
      else byBucket.set(bk, [iss]);
    }
    return PLAN_BUCKETS_ORDER.map((bk) => ({
      bucket: bk,
      issues: byBucket.get(bk) ?? [],
    })).filter((g) => g.issues.length > 0);
  }, [filteredIssues]);

  const renderListRow = (iss: PlanIssue) => {
    const bucket = normalizeBucket(iss);
    const selected = iss.identifier === selectedIssue?.identifier;
    const prInfo = describePRPill(iss.pr);
    const kindCls =
      KIND_BADGE_CLASS[iss.kind] ?? "text-text-secondary border-border bg-bg-inset";
    const stateAction = detail ? getDirectStateAction(iss, detail) : null;
    const rowBusy = listBusyKey === iss.identifier;
    const supersededBy = iss.superseded_by?.trim();

    return (
      <div
        key={iss.identifier}
        data-testid={`grid-v2-plan-list-row-${tab.id}-${iss.identifier}`}
        onClick={(e) => {
          e.stopPropagation();
          handleSelectIssue(iss.identifier);
        }}
        className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded border px-2.5 py-1.5 transition-colors ${
          selected
            ? "border-accent bg-accent/10 text-text-primary"
            : "border-border bg-bg-card text-text-secondary hover:border-accent/60 hover:text-text-primary"
        }`}
      >
        <button
          type="button"
          aria-pressed={selected}
          onClick={(e) => {
            e.stopPropagation();
            handleSelectIssue(iss.identifier);
          }}
          className="flex flex-1 items-center gap-2 min-w-0 text-left"
        >
          <span className="font-bold text-text-primary shrink-0">{iss.identifier}</span>
          <span
            className={`truncate ${
              supersededBy
                ? "italic text-text-secondary"
                : bucket === "CANCELED"
                  ? "line-through"
                  : ""
            }`}
          >
            {iss.title}
          </span>
        </button>
        <span className="flex items-center gap-1 shrink-0">
          {supersededBy && (
            <span
              data-testid={`grid-v2-plan-list-superseded-${tab.id}-${iss.identifier}`}
              className="rounded-full border border-amber-400/50 bg-amber-400/10 px-1.5 py-0.5 text-[9px] font-semibold leading-none text-amber-300"
            >
              Superseded → {supersededBy}
            </span>
          )}
          {iss.kind && (
            <span
              className={`rounded-full border px-1.5 py-0.5 text-[9px] font-semibold leading-none ${kindCls}`}
            >
              {iss.kind}
            </span>
          )}
          {prInfo && (
            <span
              className={`rounded border px-1 py-0.5 text-[9px] font-semibold leading-none ${prInfo.toneClass}`}
            >
              {prInfo.text}
            </span>
          )}
          {(iss.pr?.base_mismatch || iss.base_branch_mismatch) && (
            <span
              data-testid={`grid-v2-plan-list-old-base-${tab.id}-${iss.identifier}`}
              className="rounded border border-signal-yellow/60 bg-signal-yellow/15 px-1 py-0.5 text-[9px] font-semibold leading-none text-signal-yellow"
            >
              Old base
            </span>
          )}
          {stateAction && (
            <button
              type="button"
              data-testid={`grid-v2-plan-list-state-btn-${tab.id}-${iss.identifier}`}
              disabled={Boolean(listBusyKey) || isDisconnected}
              title={stateAction.title}
              onClick={(e) => {
                e.stopPropagation();
                handleListStateAction(iss);
              }}
              className="rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[9.5px] font-semibold text-text-primary hover:border-accent disabled:opacity-45"
            >
              {rowBusy ? "…" : stateAction.label}
            </button>
          )}
        </span>
      </div>
    );
  };

  const isWide = containerWidth >= WIDE_INSPECTOR_MIN_WIDTH;
  const showInspector = isWide ? wideInspectorOpen : narrowInspectorOpen;

  return (
    <div
      ref={rootRef}
      data-testid={`grid-v2-tab-view-${tab.id}`}
      data-tab-id={tab.id}
      data-tab-kind="plan"
      data-tab-visible={String(view.visible)}
      data-tab-focused={String(view.focused)}
      data-plan-mode={mode}
      data-plan-project={projectRef}
      data-plan-zoom={String(Math.round(liveZoom * 100) / 100)}
      data-plan-bucket={filters.bucket}
      data-plan-show-canceled={String(filters.showCanceled)}
      data-tab-address={address.displayAddress}
      data-can-copy-link={String(address.canCopyLink)}
      onMouseDown={requestFocusIfNeeded}
      className="flex flex-col h-full min-h-0 min-w-0 bg-bg-primary text-text-primary font-mono text-xs overflow-hidden"
    >
      {!projectRef ? (
        <div
          data-testid={`grid-v2-plan-empty-${tab.id}`}
          className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-xs text-text-secondary"
        >
          <div className="text-sm font-medium text-text-primary">No plan selected</div>
          <div>Open a Plan Tab from the Plans sidebar or Pane + picker.</div>
        </div>
      ) : liveViews && livePlan.loading && !detail ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-xs text-text-secondary">
          <LogoSpinner size={30} />
          <span>Loading plan {slugId}…</span>
        </div>
      ) : !detail ? (
        <div
          role="alert"
          data-testid={`grid-v2-plan-error-${tab.id}`}
          className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center text-xs"
        >
          <p className="font-semibold text-signal-red">Could not load plan {slugId}</p>
          {livePlan.error && (
            <p className="max-w-md text-text-secondary">{livePlan.error}</p>
          )}
          <button
            type="button"
            onClick={() => void livePlan.refresh()}
            className={`${controlClass({ variant: "wide" })} px-3`}
          >
            Retry
          </button>
        </div>
      ) : (
        <>
          {isDisconnected && (
            <div
              role="status"
              data-testid={`grid-v2-plan-stale-${tab.id}`}
              className="flex items-center justify-between gap-2 border-b border-signal-yellow/60 bg-signal-yellow/10 px-3 py-1 text-[11px] text-signal-yellow shrink-0"
            >
              <span>◷ Disconnected · stale</span>
              <span className="text-[10px] text-text-secondary">Reconnecting…</span>
            </div>
          )}

          {detail.project?.paused && (
            <div
              role="status"
              data-testid={`grid-v2-plan-paused-${tab.id}`}
              className="flex items-center justify-between gap-2 border-b border-signal-yellow/60 bg-signal-yellow/10 px-3 py-1 text-[11px] text-signal-yellow shrink-0"
            >
              <span>⏸ Dispatch paused — running workers continue; no new launches.</span>
              <button
                type="button"
                disabled={pauseBusy || isDisconnected}
                onClick={handleTogglePause}
                className="rounded border border-signal-yellow/60 bg-bg-primary px-1.5 py-0.5 text-[10px] font-semibold text-signal-yellow hover:border-signal-yellow disabled:opacity-45"
              >
                ▶ Resume
              </button>
            </div>
          )}

          <PlanQuietBanner
            summary={detail.quiet_summary}
            isDisconnected={isDisconnected}
            onAction={handleQuietAction}
          />

          <div
            className={`relative flex-1 min-h-0 min-w-0 ${
              isWide && showInspector
                ? "grid grid-cols-[minmax(0,1fr)_300px]"
                : "flex flex-col"
            }`}
          >
            <div className="relative flex flex-1 min-h-0 min-w-0 flex-col overflow-hidden">
              {mode === "dag" ? (
                <DagCanvas
                  layout={layout}
                  selectedKey={selectedIssue?.identifier ?? null}
                  filterBucket={filters.bucket}
                  onSelectIssue={handleSelectIssue}
                  onToggleMilestone={handleToggleMilestone}
                  hiddenCanceledCount={hiddenCanceledCount}
                  initialViewport={initialDagViewport}
                  zoomCommand={zoomCommand}
                  onViewportChange={handleCanvasViewportChange}
                  compact
                />
              ) : (
                <div
                  data-testid={`grid-v2-plan-list-${tab.id}`}
                  className="flex-1 min-h-0 overflow-y-auto p-3 space-y-3"
                >
                  {listStateError && (
                    <div
                      role="alert"
                      data-testid={`grid-v2-plan-list-error-${tab.id}`}
                      className="flex flex-wrap items-center justify-between gap-2 rounded border border-signal-red/60 bg-signal-red/10 px-2.5 py-1.5 text-[11px] text-signal-red"
                    >
                      <span>{listStateError.message}</span>
                      {listStateError.kind === "stale" && (
                        <button
                          type="button"
                          onClick={() => {
                            setListStateError(null);
                            refetchQuietly();
                          }}
                          className="rounded border border-signal-red/60 bg-bg-primary px-2 py-0.5 text-[10px] font-semibold text-text-primary hover:border-accent"
                        >
                          Refresh
                        </button>
                      )}
                    </div>
                  )}
                  {listStateNotice && (
                    <div
                      role="status"
                      data-testid={`grid-v2-plan-list-notice-${tab.id}`}
                      className="rounded border border-signal-yellow/60 bg-signal-yellow/10 px-2.5 py-1.5 text-[11px] text-signal-yellow"
                    >
                      {listStateNotice}
                    </div>
                  )}

                  {filteredIssues.length === 0 ? (
                    <div className="flex h-full min-h-[160px] items-center justify-center text-xs text-text-secondary">
                      {hiddenCanceledCount > 0
                        ? "All issues in this plan are canceled. Enable Show canceled to view them."
                        : "No issues match the current filter."}
                    </div>
                  ) : milestoneListGroups.length > 0 ? (
                    milestoneListGroups.map((grp) => {
                      const collapsed = collapsedMilestoneIds.has(grp.id);
                      const allDone = grp.totalCount > 0 && grp.doneCount === grp.totalCount;
                      return (
                        <section
                          key={grp.id}
                          data-testid={`grid-v2-plan-list-milestone-${tab.id}-${grp.id}`}
                          className="space-y-1.5 rounded-md border border-border/80 bg-bg-card/40 p-2"
                        >
                          <div className="flex items-center gap-2 text-[11px] font-bold text-text-primary">
                            <button
                              type="button"
                              data-testid={`grid-v2-plan-list-milestone-toggle-${tab.id}-${grp.id}`}
                              aria-expanded={!collapsed}
                              onClick={() => handleToggleMilestone(grp.id)}
                              className="inline-flex h-5 w-5 items-center justify-center rounded border border-border bg-bg-primary text-[10px] text-text-secondary hover:border-accent hover:text-text-primary"
                            >
                              {collapsed ? "▸" : "▾"}
                            </button>
                            <span className="truncate">{grp.name}</span>
                            {grp.targetDate && (
                              <span className="rounded border border-border px-1 py-0.5 text-[9.5px] font-normal text-text-muted">
                                {grp.targetDate}
                              </span>
                            )}
                            <span
                              className={`ml-auto text-[10px] tabular-nums ${
                                allDone ? "text-accent-green" : "text-text-secondary"
                              }`}
                            >
                              {grp.doneCount}/{grp.totalCount}
                              {allDone ? " ✓" : ""}
                            </span>
                          </div>
                          {!collapsed && (
                            <div className="space-y-1 pl-1">
                              {grp.issues.map((iss) => renderListRow(iss))}
                            </div>
                          )}
                        </section>
                      );
                    })
                  ) : (
                    groupedListBuckets.map(({ bucket, issues }) => {
                      const meta = BUCKET_META[bucket];
                      return (
                        <section
                          key={bucket}
                          data-testid={`grid-v2-plan-list-group-${tab.id}-${bucket}`}
                          className="space-y-1"
                        >
                          <div className="flex items-center gap-2 text-[10.5px] font-bold uppercase tracking-wider text-text-secondary">
                            <span
                              className="h-2 w-2 rounded-full shrink-0"
                              style={{ background: meta.color }}
                            />
                            <span>{meta.label}</span>
                            <span className="text-text-muted">({issues.length})</span>
                          </div>
                          <div className="space-y-1">
                            {issues.map((iss) => renderListRow(iss))}
                          </div>
                        </section>
                      );
                    })
                  )}
                </div>
              )}

              {/* Compact inspector toggle pill when hidden */}
              {!showInspector && selectedIssue && (
                <button
                  type="button"
                  data-testid={`grid-v2-plan-inspector-open-${tab.id}`}
                  onClick={() =>
                    isWide ? setWideInspectorOpen(true) : setNarrowInspectorOpen(true)
                  }
                  className="absolute bottom-2.5 right-2.5 z-15 rounded border border-border bg-bg-card/95 px-2 py-1 text-[10.5px] text-text-primary shadow hover:border-accent"
                >
                  Inspect {selectedIssue.identifier}
                </button>
              )}
            </div>

            {showInspector && (
              <aside
                aria-label="Issue Inspector"
                data-testid={`grid-v2-plan-inspector-${tab.id}`}
                className={`overflow-y-auto bg-bg-card p-3 ${
                  isWide
                    ? "border-l border-border min-h-0"
                    : "border-t border-border max-h-[48%] shrink-0"
                }`}
              >
                <div className="mb-2 flex items-center justify-between gap-2 border-b border-border/60 pb-1.5">
                  <span className="text-[10px] font-bold uppercase tracking-wider text-text-secondary">
                    Issue Inspector
                  </span>
                  <button
                    type="button"
                    data-testid={`grid-v2-plan-inspector-close-${tab.id}`}
                    aria-label="Close issue inspector"
                    onClick={() =>
                      isWide ? setWideInspectorOpen(false) : setNarrowInspectorOpen(false)
                    }
                    className="rounded border border-border px-1.5 py-0.5 text-[10px] text-text-secondary hover:text-text-primary hover:bg-bg-hover"
                  >
                    ✕
                  </button>
                </div>
                {selectedIssue ? (
                  <IssueInspector
                    detail={detail}
                    issue={selectedIssue}
                    isDisconnected={isDisconnected}
                    onSelectIssue={handleSelectIssue}
                    onOpenClearQueue={handleOpenClearQueue}
                    onMutated={refetchQuietly}
                    onRefreshPlan={() => void livePlan.refresh()}
                    onOpenRetarget={handleOpenRetarget}
                    onDiscussWithOperator={handleDiscussIssue}
                    onPreviewArtifact={setPreviewArtifact}
                  />
                ) : (
                  <p className="text-xs text-text-secondary">Select an issue to inspect.</p>
                )}
              </aside>
            )}
          </div>
        </>
      )}

      {detail && (
        <>
          <PlanRetargetModal
            open={retargetOpen}
            slug={detail.project.slug_id}
            initialIssueKeys={retargetKeys}
            isDisconnected={isDisconnected}
            onClose={() => setRetargetOpen(false)}
            onApplied={() => refetchQuietly()}
            onSelectIssue={handleSelectIssue}
          />
          <PlanAuthorityModal
            open={authorityOpen}
            slug={detail.project.slug_id}
            currentAuthority={detail.project.policy?.authority}
            currentMergeMode={detail.project.policy?.merge_mode}
            currentBaseBranch={detail.project.policy?.base_branch}
            isDisconnected={isDisconnected}
            onClose={() => setAuthorityOpen(false)}
            onUpdated={(res) => {
              livePlan.setDetail({
                ...detail,
                project: { ...detail.project, policy: res.policy },
              });
              toast?.addToast(`Updated authority → ${res.policy.authority}`, "info");
              refetchQuietly();
            }}
          />
          <PlanBaseBranchModal
            open={baseBranchOpen}
            slug={detail.project.slug_id}
            currentBaseBranch={detail.project.policy?.base_branch}
            isDisconnected={isDisconnected}
            onClose={() => setBaseBranchOpen(false)}
            onUpdated={(res) => {
              livePlan.setDetail({
                ...detail,
                project: { ...detail.project, policy: res.policy },
              });
              toast?.addToast(
                res.policy.base_branch
                  ? `Updated base_branch → ${res.policy.base_branch}`
                  : "Cleared base_branch (using repo default)",
                "info",
              );
              refetchQuietly();
            }}
          />
        </>
      )}

      {previewArtifact && (
        <ArtifactPreviewModal
          artifact={previewArtifact}
          onClose={() => setPreviewArtifact(null)}
        />
      )}
    </div>
  );
}
