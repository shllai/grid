import { useMemo } from "react";
import { Dialog } from "@/components/dialog";
import { resolveTabDisplayTitle } from "@/lib/grid-v2-display-name";
import { usePlanQueue } from "@/contexts/plan-context";
import { resolvePlanSlugFromProjectRef } from "@/lib/grid-v2-view-adapters";
import type { WorkspaceDocV2 } from "@/types/grid-v2";

export interface GridV2PlanPickerChoice {
  projectRef: string;
  title: string;
}

export interface GridV2PlanPickerDialogProps {
  open: boolean;
  workspace: WorkspaceDocV2 | null;
  onClose: () => void;
  onSelectPlan: (choice: GridV2PlanPickerChoice) => void;
}

interface CandidatePlan {
  projectRef: string;
  slugId: string;
  title: string;
  bound: boolean;
  operatorTitle?: string;
  openViewCount: number;
}

/**
 * Plan picker dialog for opening first-class `kind: "plan"` Tabs from Pane `+`
 * or Command Palette without ever submitting an empty `project_ref: ""`.
 */
export function GridV2PlanPickerDialog({
  open,
  workspace,
  onClose,
  onSelectPlan,
}: GridV2PlanPickerDialogProps) {
  const planQueue = usePlanQueue();

  const candidates = useMemo<CandidatePlan[]>(() => {
    if (!open) return [];
    const discovered = planQueue?.plans ?? planQueue?.boundPlans ?? [];
    const bindings = workspace?.plan_bindings ?? [];
    const tabs = Object.values(workspace?.tabs ?? {});

    const countOpenViews = (projectRef: string, slugId: string): number =>
      tabs.filter(
        (t) =>
          t.kind === "plan" &&
          t.plan?.project_ref &&
          (t.plan.project_ref === projectRef ||
            resolvePlanSlugFromProjectRef(t.plan.project_ref) === slugId),
      ).length;

    const out: CandidatePlan[] = [];
    const seenSlugs = new Set<string>();
    const seenRefs = new Set<string>();

    for (const b of bindings) {
      const matchedRow = discovered.find(
        (p) =>
          p.slug_id === b.project_slug &&
          (!b.org_slug || !p.org_slug || p.org_slug === b.org_slug),
      );
      const title =
        matchedRow?.name ||
        (b.project_slug === "960a9fcf1722" ? "Grid Pages" : b.project_slug);
      const opTab = b.operator_tab_id ? workspace?.tabs[b.operator_tab_id] : undefined;
      seenRefs.add(b.plan_key);
      seenSlugs.add(b.project_slug);
      out.push({
        projectRef: b.plan_key,
        slugId: b.project_slug,
        title,
        bound: true,
        operatorTitle: opTab ? resolveTabDisplayTitle(opTab) : undefined,
        openViewCount: countOpenViews(b.plan_key, b.project_slug),
      });
    }

    for (const p of discovered) {
      const projectRef = p.org_slug ? `${p.org_slug}:${p.slug_id}` : p.slug_id;
      if (seenRefs.has(projectRef) || seenSlugs.has(p.slug_id)) continue;
      seenRefs.add(projectRef);
      seenSlugs.add(p.slug_id);
      out.push({
        projectRef,
        slugId: p.slug_id,
        title: p.name || p.slug_id,
        bound: p.workspaces.length > 0,
        openViewCount: countOpenViews(projectRef, p.slug_id),
      });
    }

    return out;
  }, [open, planQueue?.boundPlans, planQueue?.plans, workspace?.plan_bindings, workspace?.tabs]);

  if (!open) return null;

  return (
    <Dialog title="Open Plan Tab" onClose={onClose}>
      <div data-testid="grid-v2-plan-picker" className="space-y-2.5 font-mono text-xs">
        <p className="text-[11px] text-text-secondary">
          Select a plan to open in a Tab. Multiple Tabs can view the same plan independently.
        </p>

        {candidates.length === 0 ? (
          <div
            data-testid="grid-v2-plan-picker-empty"
            className="rounded border border-border bg-bg-card p-3 text-center space-y-2"
          >
            <div className="text-text-secondary">No bound or linked plans on this host yet.</div>
            {planQueue?.openLinkPlanDialog && (
              <button
                type="button"
                data-testid="grid-v2-plan-picker-link"
                onClick={() => {
                  onClose();
                  planQueue.openLinkPlanDialog?.();
                }}
                className="rounded border border-accent bg-accent/15 px-2.5 py-1 text-accent hover:bg-accent/25"
              >
                Link Linear project…
              </button>
            )}
          </div>
        ) : (
          <div className="max-h-64 overflow-y-auto space-y-1">
            {candidates.map((c) => (
              <button
                key={c.projectRef}
                type="button"
                data-testid={`grid-v2-plan-picker-option-${c.slugId}`}
                onClick={() => {
                  onSelectPlan({ projectRef: c.projectRef, title: c.title });
                  onClose();
                }}
                className="flex w-full items-center justify-between gap-2 rounded border border-border bg-bg-card px-2.5 py-2 text-left hover:border-accent hover:bg-bg-hover"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <span className="text-accent-green shrink-0" aria-hidden="true">
                      {c.bound ? "◈" : "◇"}
                    </span>
                    <span className="truncate font-semibold text-text-primary">{c.title}</span>
                  </div>
                  <div className="truncate text-[10px] text-text-muted">
                    {c.projectRef}
                    {c.operatorTitle ? ` · OP: ${c.operatorTitle}` : ""}
                  </div>
                </div>
                <span className="shrink-0 rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[10px] text-text-secondary">
                  {c.openViewCount > 0 ? `${c.openViewCount} open · +view` : "Open"}
                </span>
              </button>
            ))}
          </div>
        )}

        <div className="flex items-center justify-between gap-2 pt-1 border-t border-border">
          {candidates.length > 0 && planQueue?.openLinkPlanDialog ? (
            <button
              type="button"
              data-testid="grid-v2-plan-picker-link"
              onClick={() => {
                onClose();
                planQueue.openLinkPlanDialog?.();
              }}
              className="rounded border border-border px-2 py-1 text-[11px] text-text-secondary hover:text-text-primary hover:bg-bg-hover"
            >
              Link Linear project…
            </button>
          ) : (
            <span />
          )}
          <button
            type="button"
            data-testid="grid-v2-plan-picker-cancel"
            onClick={onClose}
            className="rounded border border-border px-2.5 py-1 text-xs hover:bg-bg-hover"
          >
            Cancel
          </button>
        </div>
      </div>
    </Dialog>
  );
}
