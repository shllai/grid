/**
 * Lightweight Grid Pages v2 sidebar for HostOverviewPage and PlanPage (`SHL-206`).
 * Full multi-host sidebar tree, drag-and-drop, and footer polish remain in `SHL-200`.
 */

import { useMemo } from "react";
import { PlansSection } from "@/components/sidebar/plans-section";
import { gridV2PageToSidebarModel } from "@/lib/grid-v2-view-adapters";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";

export interface GridV2SidebarProps {
  workspaceData: ReconciledWorkspaceV2 | null;
  activePlanId?: string;
  mutating?: boolean;
  onSelectPage: (pageId: string, focusedTabId?: string | null) => void;
  onCreatePage?: () => void;
  onOpenPlan?: (slugId: string) => void;
  onOpenPlanQueue?: (slugId: string) => void;
  onOpenWorkspace?: (hostId: string) => void;
  onSidebarResizeStart?: (e: React.PointerEvent) => void;
}

export function GridV2Sidebar({
  workspaceData,
  activePlanId,
  mutating,
  onSelectPage,
  onCreatePage,
  onOpenPlan,
  onOpenPlanQueue,
  onOpenWorkspace,
  onSidebarResizeStart,
}: GridV2SidebarProps) {
  const ws = workspaceData?.workspace ?? null;
  const pageModels = useMemo(() => {
    if (!ws) return [];
    const sel = workspaceData?.selection ?? {
      selected_page_id: ws.selected_page_id ?? "",
      focused_tab_id: "",
      visible_tab_ids: [],
    };
    return ws.page_order
      .map((pageId) => {
        const page = ws.pages[pageId];
        if (!page) return null;
        return {
          page,
          model: gridV2PageToSidebarModel(page, ws, workspaceData?.tabs, sel),
        };
      })
      .filter((m): m is NonNullable<typeof m> => m !== null);
  }, [ws, workspaceData?.tabs, workspaceData?.selection]);

  return (
    <div
      data-testid="grid-v2-sidebar"
      className="flex h-full flex-col bg-bg-sidebar text-text-primary text-xs font-mono select-none"
    >
      <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-border">
        <span className="truncate font-semibold text-text-primary">
          {ws?.name || ws?.host_id || "Host Workspace"}
        </span>
        {onCreatePage && (
          <button
            type="button"
            disabled={mutating}
            onClick={onCreatePage}
            className="shrink-0 border border-border rounded px-1.5 py-0.5 text-[11px] text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors"
            title="New Page"
          >
            + Page
          </button>
        )}
      </div>

      <div className="flex-1 overflow-y-auto px-2 py-2 flex flex-col gap-1">
        {pageModels.length === 0 ? (
          <div className="px-2 py-1 text-text-secondary opacity-75">No Pages yet</div>
        ) : (
          pageModels.map(({ page, model }) => (
            <button
              key={model.pageId}
              type="button"
              onClick={() => onSelectPage(model.pageId, page.focused_tab_id || model.tabs[0]?.tabId || null)}
              className="flex items-center justify-between gap-2 w-full rounded px-2 py-1.5 text-left hover:bg-bg-card transition-colors"
            >
              <span className="truncate text-text-primary">{model.title}</span>
              <span className="shrink-0 text-[10px] text-text-secondary">
                {model.isSolo ? "solo" : `${model.tabs.length}`}
              </span>
            </button>
          ))
        )}
      </div>

      <div className="border-t border-border">
        <PlansSection
          activePlanId={activePlanId ?? null}
          onOpenPlan={onOpenPlan ?? (() => {})}
          onOpenPlanQueue={onOpenPlanQueue ?? (() => {})}
          onOpenWorkspace={onOpenWorkspace ?? (() => {})}
          onSidebarResizeStart={onSidebarResizeStart}
        />
      </div>
    </div>
  );
}
