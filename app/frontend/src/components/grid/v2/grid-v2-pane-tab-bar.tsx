import { useState } from "react";
import {
  FloatingPortal,
  autoUpdate,
  flip,
  offset,
  shift,
  useClick,
  useDismiss,
  useFloating,
  useInteractions,
  useRole,
} from "@floating-ui/react";
import { Control, controlClass } from "@/components/control";
import { HeadsetIcon } from "@/components/sidebar/icons";
import { TileCloseGlyph } from "@/components/top-bar-icons";
import { useOccludes } from "@/hooks/use-occludes";
import { pinDragImage } from "@/lib/drag-image";
import { resolveTabDisplayTitle } from "@/lib/grid-v2-display-name";
import { tabKindMeta } from "@/lib/grid-v2-layout";
import {
  clearActiveGridTabDrag,
  writeGridV2TabDragData,
} from "@/lib/grid-v2-tab-drag";
import type {
  LayoutPaneNode,
  ReconciledTabV2,
  TabKind,
  TabV2,
  WorkspaceDocV2,
} from "@/types/grid-v2";

export interface GridV2PaneTabBarProps {
  pane: LayoutPaneNode;
  workspace: WorkspaceDocV2;
  reconciledTabs: Record<string, ReconciledTabV2>;
  onSelectTab: (tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onCreateTabInPane: (anchorTabId: string, kind: TabKind) => void;
  onDragStartTab?: (tabId: string) => void;
  onDragEndTab?: () => void;
}

const TAB_KIND_CHOICES: ReadonlyArray<{ kind: TabKind; label: string }> = [
  { kind: "terminal", label: "Terminal" },
  { kind: "webview", label: "Webview" },
  { kind: "plan", label: "Plan" },
  { kind: "settings", label: "Settings" },
];

export interface OperatorBadgeMeta {
  isOperator: boolean;
  isHostOperator: boolean;
  operatorPlanKeys: string[];
  roleKind: "none" | "plan" | "host" | "both";
  shortLabel: string;
  label: string;
}

export function getOperatorBadgeMeta(
  tab: TabV2,
  workspace: WorkspaceDocV2,
): OperatorBadgeMeta {
  const isHostOperator = workspace.host_operator_tab_id === tab.id;
  const operatorPlanKeys = workspace.plan_bindings
    .filter((b) => b.operator_tab_id === tab.id)
    .map((b) => b.plan_key);
  const isPlanOperator = operatorPlanKeys.length > 0;
  const isOperator = isHostOperator || isPlanOperator;

  if (isHostOperator && isPlanOperator) {
    const planSuffix =
      operatorPlanKeys.length > 0 ? ` (${operatorPlanKeys.join(", ")})` : "";
    return {
      isOperator: true,
      isHostOperator: true,
      operatorPlanKeys,
      roleKind: "both",
      shortLabel: "Host + Plan OP",
      label: `Host Operator · Plan Operator${planSuffix}`,
    };
  }
  if (isHostOperator) {
    return {
      isOperator: true,
      isHostOperator: true,
      operatorPlanKeys,
      roleKind: "host",
      shortLabel: "Host OP",
      label: "Host Operator",
    };
  }
  if (isPlanOperator) {
    const planSuffix =
      operatorPlanKeys.length > 0 ? ` (${operatorPlanKeys.join(", ")})` : "";
    return {
      isOperator: true,
      isHostOperator: false,
      operatorPlanKeys,
      roleKind: "plan",
      shortLabel: "Plan OP",
      label: `Plan Operator${planSuffix}`,
    };
  }
  return {
    isOperator: false,
    isHostOperator: false,
    operatorPlanKeys: [],
    roleKind: "none",
    shortLabel: "",
    label: "",
  };
}

export function isOperatorTab(tab: TabV2, workspace: WorkspaceDocV2): boolean {
  return getOperatorBadgeMeta(tab, workspace).isOperator;
}

/**
 * Multi-Tab Pane Tab Bar (`pane.tab_ids.length >= 2`).
 *
 * Never renders for solo Panes (`pane.tab_ids.length < 2`). Keeps internal
 * `pane_<ULID>` IDs strictly out of the DOM and public callbacks.
 */
export function GridV2PaneTabBar({
  pane,
  workspace,
  reconciledTabs,
  onSelectTab,
  onCloseTab,
  onCreateTabInPane,
  onDragStartTab,
  onDragEndTab,
}: GridV2PaneTabBarProps) {
  const [chooserOpen, setChooserOpen] = useState(false);

  const { refs, floatingStyles, context } = useFloating({
    open: chooserOpen,
    onOpenChange: setChooserOpen,
    placement: "bottom-start",
    whileElementsMounted: autoUpdate,
    middleware: [offset(4), flip(), shift({ padding: 8 })],
  });
  const click = useClick(context);
  const dismiss = useDismiss(context);
  const role = useRole(context, { role: "menu" });
  const { getReferenceProps, getFloatingProps } = useInteractions([click, dismiss, role]);
  useOccludes("transient", chooserOpen);

  if (pane.tab_ids.length < 2) {
    return null;
  }

  return (
    <div
      data-testid={`grid-v2-pane-tab-bar-${pane.active_tab_id}`}
      role="tablist"
      aria-label="Pane tabs"
      className="flex items-center gap-1 px-1.5 h-9 coarse:h-12 border-b border-border/70 bg-bg-card/80 shrink-0 min-w-0 overflow-x-auto select-none"
    >
      {pane.tab_ids.map((tid) => {
        const t = workspace.tabs[tid];
        if (!t) return null;
        const rec = reconciledTabs[tid];
        const active = tid === pane.active_tab_id;
        const opMeta = getOperatorBadgeMeta(t, workspace);
        const operator = opMeta.isOperator;
        const hasUnreadOrWaiting = Boolean(
          t.kind === "terminal" &&
            (rec?.terminal?.agent?.state === "waiting" || rec?.terminal?.active_work),
        );
        const kindMeta = tabKindMeta(t.kind);
        const tabTitle = resolveTabDisplayTitle(t, rec);

        return (
          <div
            key={tid}
            role="tab"
            tabIndex={active ? 0 : -1}
            aria-selected={active}
            data-testid={`grid-v2-pane-pill-${tid}`}
            data-drag-source="pane-pill"
            data-active={String(active)}
            draggable
            onDragStart={(e) => {
              if (
                e.target instanceof HTMLElement &&
                e.target.closest("[data-pill-close='true']")
              ) {
                e.preventDefault();
                return;
              }
              pinDragImage(e);
              writeGridV2TabDragData(
                e.dataTransfer,
                {
                  host_id: workspace.host_id,
                  tab_id: t.id,
                },
                { hostName: workspace.name ?? workspace.host_id },
              );
              onDragStartTab?.(t.id);
            }}
            onDragEnd={() => {
              clearActiveGridTabDrag();
              onDragEndTab?.();
            }}
            onClick={() => onSelectTab(t.id)}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                onSelectTab(t.id);
              }
            }}
            title={`${tabTitle} · Drag to move`}
            className={`group inline-flex items-center gap-1.5 rounded px-2 text-[11px] font-mono max-w-[190px] min-w-0 shrink-0 cursor-pointer transition-colors ${controlClass({
              variant: "icon",
              box: "height",
              glint: false,
            })} ${
              active
                ? "bg-accent/20 text-text-primary border border-accent/60"
                : "text-text-secondary hover:bg-bg-hover hover:text-text-primary border border-transparent"
            }`}
          >
            <span aria-hidden="true" className="text-text-muted shrink-0">
              {kindMeta.glyph}
            </span>
            <span className="truncate">{tabTitle}</span>
            {operator && (
              <span
                data-testid={`grid-v2-pane-pill-operator-${t.id}`}
                data-operator-role={opMeta.roleKind}
                title={opMeta.label}
                aria-label={opMeta.label}
                className={`inline-flex items-center shrink-0 ${
                  opMeta.roleKind === "host"
                    ? "text-accent-green"
                    : "text-accent"
                }`}
              >
                <HeadsetIcon />
              </span>
            )}
            {hasUnreadOrWaiting && (
              <span
                data-testid={`grid-v2-pane-pill-activity-${t.id}`}
                aria-label="Active or waiting"
                className="inline-block h-1.5 w-1.5 rounded-full bg-accent-green shrink-0"
              />
            )}
            <button
              type="button"
              data-pill-close="true"
              data-testid={`grid-v2-pane-pill-close-${t.id}`}
              aria-label={`Close ${tabTitle}`}
              title={`Close ${tabTitle}`}
              draggable={false}
              onDragStart={(e) => {
                e.preventDefault();
                e.stopPropagation();
              }}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onCloseTab(t.id);
              }}
              className="ml-0.5 inline-flex h-5 w-5 coarse:h-7 coarse:w-7 items-center justify-center rounded text-text-muted hover:text-signal-red hover:bg-bg-primary/60 shrink-0"
            >
              <TileCloseGlyph />
            </button>
          </div>
        );
      })}

      <Control
        ref={refs.setReference}
        variant="icon"
        open={chooserOpen}
        data-testid={`grid-v2-pane-add-${pane.active_tab_id}`}
        aria-label="New Tab in this Pane"
        title="New Tab in this Pane"
        aria-expanded={chooserOpen}
        {...getReferenceProps({
          onMouseDown: (e) => e.stopPropagation(),
        })}
        className="text-xs font-mono hover:text-text-primary"
      >
        +
      </Control>

      {chooserOpen && (
        <FloatingPortal>
          <div
            ref={refs.setFloating}
            style={floatingStyles}
            data-testid={`grid-v2-pane-add-menu-${pane.active_tab_id}`}
            className="z-50 min-w-[160px] rounded border border-border bg-bg-card p-1 shadow-xl font-mono text-xs"
            {...getFloatingProps()}
          >
            <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-muted">
              New Tab
            </div>
            {TAB_KIND_CHOICES.map((choice) => {
              const meta = tabKindMeta(choice.kind);
              return (
                <Control
                  key={choice.kind}
                  variant="menu-row"
                  role="menuitem"
                  data-testid={`grid-v2-pane-add-choice-${choice.kind}`}
                  onClick={() => {
                    setChooserOpen(false);
                    onCreateTabInPane(pane.active_tab_id, choice.kind);
                  }}
                  className="rounded text-text-primary hover:bg-bg-hover"
                >
                  <span aria-hidden="true" className="text-text-muted w-4 text-center">
                    {meta.glyph}
                  </span>
                  <span>{choice.label}</span>
                </Control>
              );
            })}
          </div>
        </FloatingPortal>
      )}
    </div>
  );
}
