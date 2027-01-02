import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
  type KeyboardEvent,
} from "react";
import { prGlyphIcon, HeadsetIcon, PlusIcon, GearIcon } from "@/components/sidebar/icons";
import { StatusDot } from "@/components/status-dot";
import { useOptionalToast } from "@/components/toast";
import { copyToClipboard } from "@/lib/clipboard";
import {
  clearActiveGridTabDrag,
  hasGridTabDragPayload,
  readGridTabDragPayload,
  writeGridTabDragPayload,
  type GridTabDragPayload,
  type GridTabDropTargetSpec,
} from "@/lib/grid-v2-tab-drag";
import {
  computeCollapsedPageRollup,
  type GridV2SidebarPageModel,
  type GridV2SidebarTabItem,
} from "@/lib/grid-v2-view-adapters";
import {
  resolveUnreadState,
  syncWindowUnread,
  useAnyWindowUnread,
  useWindowUnread,
} from "@/lib/tab-unread";
import type { TabKind } from "@/types/grid-v2";

export function WorkflowIcon({ size = 14, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <rect width="8" height="8" x="3" y="3" rx="2" />
      <path d="M7 11v4a2 2 0 0 0 2 2h4" />
      <rect width="8" height="8" x="13" y="13" rx="2" />
    </svg>
  );
}

export function GlobeIcon({ size = 14, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <circle cx="12" cy="12" r="10" />
      <path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20" />
      <path d="M2 12h20" />
    </svg>
  );
}

export function ChevronIcon({
  expanded,
  size = 12,
}: {
  expanded: boolean;
  size?: number;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={`transition-transform duration-150 ${expanded ? "rotate-0" : "-rotate-90"}`}
    >
      <path d="m6 9 6 6 6-6" />
    </svg>
  );
}

function MoreDotsIcon({ size = 13 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
    >
      <circle cx="12" cy="12" r="1.7" />
      <circle cx="19" cy="12" r="1.7" />
      <circle cx="5" cy="12" r="1.7" />
    </svg>
  );
}

export function TabKindGlyph({
  item,
  hostKey,
  isCurrent,
  isUnread,
}: {
  item: GridV2SidebarTabItem;
  hostKey: string;
  isCurrent: boolean;
  isUnread: boolean;
}) {
  if (item.kind === "terminal") {
    return (
      <StatusDot
        win={item.windowInfo}
        server={hostKey}
        isSelected={isCurrent}
        unread={isUnread}
      />
    );
  }
  const colorByKind: Record<Exclude<TabKind, "terminal">, string> = {
    plan: "text-signal-purple",
    webview: "text-text-secondary",
    settings: "text-text-secondary",
  };
  return (
    <span
      role="img"
      aria-label={item.kind}
      data-testid={`grid-v2-kind-icon-${item.tabId}`}
      className={`inline-flex items-center justify-center w-[15px] h-[15px] shrink-0 ${colorByKind[item.kind]}`}
    >
      {item.kind === "plan" ? (
        <WorkflowIcon size={14} />
      ) : item.kind === "webview" ? (
        <GlobeIcon size={14} />
      ) : (
        <GearIcon size={14} />
      )}
    </span>
  );
}

export function SidebarPrChip({
  item,
  testId,
}: {
  item: GridV2SidebarTabItem;
  testId: string;
}) {
  if (!item.hasPr || !item.windowInfo.prNumber) return null;
  const { prNumber, prUrl, prState, prIsDraft, prChecks } = item.windowInfo;
  const label = `PR #${prNumber}${prIsDraft ? " (draft)" : ""}${prState ? ` · ${prState}` : ""}${prChecks ? ` · checks ${prChecks}` : ""}`;
  const href = prUrl && (prUrl.startsWith("https://") || prUrl.startsWith("http://")) ? prUrl : undefined;

  return (
    <a
      href={href ?? `#pr-${prNumber}`}
      target={href ? "_blank" : undefined}
      rel={href ? "noopener noreferrer" : undefined}
      draggable={false}
      data-testid={testId}
      title={label}
      aria-label={label}
      onClick={(e) => {
        e.stopPropagation();
        if (!href) e.preventDefault();
      }}
      onDoubleClick={(e) => {
        e.stopPropagation();
      }}
      data-no-dblclick-rename="true"
      onDragStart={(e) => e.preventDefault()}
      className={`relative z-10 inline-flex items-center gap-0.5 shrink-0 rounded px-1 py-px font-mono text-[10px] leading-none hover:bg-bg-well transition-colors ${item.prColorClass}`}
    >
      {prGlyphIcon(item.windowInfo)}
      <span>#{prNumber}</span>
      {item.prOtherOpen.count > 0 && (
        <span className={item.prOtherOpen.failing ? "text-signal-red" : "text-text-secondary"}>
          +{item.prOtherOpen.count}
        </span>
      )}
    </a>
  );
}

export interface SidebarRowCallbacks {
  onSelectPage: (pageId: string) => void;
  onSelectTab: (tabId: string) => void;
  onAddTopLeftTab: (pageId: string) => void;
  onRenamePage: (pageId: string, title: string) => void;
  onRenameTab: (tabId: string, title: string) => void;
  onMoveTabToPage: (tabId: string, targetPageId: string) => void;
  onMoveTabToNewPage: (tabId: string) => void;
  onCloseTab: (tabId: string) => void;
  onClosePage: (pageId: string) => void;
  onDragStartTab: (tabId: string, pageId: string) => void;
  onDragEndTab: () => void;
  onDragOverTarget: (e: DragEvent<HTMLElement>, target: GridTabDropTargetSpec) => boolean;
  onDropTarget: (e: DragEvent<HTMLElement>, target: GridTabDropTargetSpec, payload: GridTabDragPayload | null) => void;
}

export function useTabUnreadFlag(
  hostKey: string,
  item: GridV2SidebarTabItem,
  isCurrentOnActiveHost: boolean,
  dismissedUnreadKeys: ReadonlySet<string>,
): boolean {
  const storeUnread = useWindowUnread(hostKey, item.tabId);
  const compositeKey = `${hostKey}:${item.tabId}`;
  const hintUnread =
    !isCurrentOnActiveHost &&
    item.initialUnreadHint &&
    !dismissedUnreadKeys.has(compositeKey);

  useEffect(() => {
    if (item.kind !== "terminal") return;
    syncWindowUnread(hostKey, item.windowInfo, isCurrentOnActiveHost);
  }, [
    hostKey,
    item.kind,
    item.windowInfo,
    item.windowInfo.agentState,
    item.windowInfo.panes?.[0]?.agentResultId,
    isCurrentOnActiveHost,
  ]);

  if (isCurrentOnActiveHost) return false;
  return storeUnread || hintUnread;
}

function RowActionsMenu({
  items,
  menuLabel,
  onClose,
  anchorRef,
}: {
  items: Array<{
    key: string;
    label: string;
    disabled?: boolean;
    title?: string;
    danger?: boolean;
    onSelect: () => void;
  }>;
  menuLabel: string;
  onClose: () => void;
  anchorRef: React.RefObject<HTMLButtonElement | null>;
}) {
  const menuRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null);

  useEffect(() => {
    const rect = anchorRef.current?.getBoundingClientRect();
    if (rect) {
      const maxLeft = Math.max(8, (typeof window !== "undefined" ? window.innerWidth : 1024) - 216);
      const maxTop = Math.max(8, (typeof window !== "undefined" ? window.innerHeight : 768) - 240);
      setPos({
        top: Math.min(rect.bottom + 4, maxTop),
        left: Math.min(Math.max(8, rect.left - 140), maxLeft),
      });
    }
    requestAnimationFrame(() => {
      menuRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]:not(:disabled)')?.focus();
    });
  }, [anchorRef]);

  useEffect(() => {
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        onClose();
        anchorRef.current?.focus();
        return;
      }
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        const buttons = Array.from(
          menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)') ?? [],
        );
        if (buttons.length === 0) return;
        e.preventDefault();
        e.stopPropagation();
        const cur = buttons.indexOf(document.activeElement as HTMLButtonElement);
        const delta = e.key === "ArrowDown" ? 1 : -1;
        const nextIdx = cur < 0 ? 0 : (cur + delta + buttons.length) % buttons.length;
        buttons[nextIdx]?.focus();
      }
    };
    const onPointerDown = (e: MouseEvent) => {
      if (
        menuRef.current &&
        !menuRef.current.contains(e.target as Node) &&
        anchorRef.current &&
        !anchorRef.current.contains(e.target as Node)
      ) {
        onClose();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("mousedown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("mousedown", onPointerDown);
    };
  }, [anchorRef, onClose]);

  return (
    <div
      ref={menuRef}
      role="menu"
      aria-label={menuLabel}
      style={pos ? { position: "fixed", top: pos.top, left: pos.left, zIndex: 80 } : { position: "fixed", top: 40, left: 40, zIndex: 80 }}
      className="min-w-[190px] max-w-[240px] rounded-md border border-border bg-bg-card py-1 shadow-2xl font-mono text-[11px]"
    >
      {items.map((it) => (
        <button
          key={it.key}
          type="button"
          role="menuitem"
          tabIndex={-1}
          disabled={it.disabled}
          title={it.title}
          onClick={(e) => {
            e.stopPropagation();
            if (it.disabled) return;
            onClose();
            it.onSelect();
          }}
          className={`w-full px-2.5 py-1.5 text-left truncate transition-colors flex items-center justify-between gap-2 ${
            it.disabled
              ? "opacity-45 cursor-not-allowed text-text-secondary"
              : it.danger
                ? "text-signal-red hover:bg-bg-chrome-raised"
                : "text-text-primary hover:bg-bg-chrome-raised"
          }`}
        >
          <span className="truncate">{it.label}</span>
        </button>
      ))}
    </div>
  );
}

function isInteractiveRenameExclusion(target: EventTarget | null): boolean {
  return (
    target instanceof HTMLElement &&
    Boolean(
      target.closest(
        "a, input, textarea, [role='menu'], .rk-row-actions, [data-no-dblclick-rename='true']",
      ),
    )
  );
}

export interface GridV2TabRowProps {
  hostKey: string;
  hostId: string;
  hostName: string;
  hostAvailable: boolean;
  canMutate: boolean;
  isActiveHost: boolean;
  pageModel: GridV2SidebarPageModel;
  item: GridV2SidebarTabItem;
  otherPages: GridV2SidebarPageModel[];
  isSolo: boolean;
  dismissedUnreadKeys: ReadonlySet<string>;
  dropOverKey: string | null;
  onDropKeyChange: (key: string | null) => void;
  callbacks: SidebarRowCallbacks;
}

export function GridV2TabRow({
  hostKey,
  hostId,
  hostName,
  hostAvailable,
  canMutate,
  isActiveHost,
  pageModel,
  item,
  otherPages,
  isSolo,
  dismissedUnreadKeys,
  dropOverKey,
  onDropKeyChange,
  callbacks,
}: GridV2TabRowProps) {
  const toast = useOptionalToast();
  const displayTitle = isSolo && pageModel.hasCustomTitle ? pageModel.title : item.title;
  const isTitleCustom = isSolo && pageModel.hasCustomTitle ? true : item.hasCustomTitle;
  const [editing, setEditing] = useState(false);
  const [draftTitle, setDraftTitle] = useState(displayTitle);
  const [menuOpen, setMenuOpen] = useState(false);
  const [moveSubmenuOpen, setMoveSubmenuOpen] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const moreBtnRef = useRef<HTMLButtonElement>(null);
  const editDoneRef = useRef(false);

  const isCurrent = isActiveHost && item.isFocused;
  const isLit = isActiveHost && !item.isFocused && item.isVisible;
  const tabState = isCurrent ? "current" : isLit ? "lit" : "idle";
  const isUnread = useTabUnreadFlag(hostKey, item, isCurrent, dismissedUnreadKeys);

  useEffect(() => {
    if (!editing) {
      setDraftTitle(displayTitle);
    }
  }, [displayTitle, editing]);

  useEffect(() => {
    if (editing) {
      editDoneRef.current = false;
      inputRef.current?.focus();
      inputRef.current?.select();
    }
  }, [editing]);

  const startEditing = useCallback(() => {
    if (!canMutate || !hostAvailable || editing) return;
    editDoneRef.current = false;
    setMenuOpen(false);
    setMoveSubmenuOpen(false);
    setDraftTitle(displayTitle);
    setEditing(true);
  }, [canMutate, displayTitle, editing, hostAvailable]);

  const commitRename = useCallback(
    (source: "enter" | "blur") => {
      if (editDoneRef.current) return;
      editDoneRef.current = true;
      const trimmed = draftTitle.trim();
      setEditing(false);
      if (
        !trimmed ||
        (source === "blur" && trimmed === displayTitle) ||
        (isTitleCustom && trimmed === displayTitle)
      ) {
        setDraftTitle(displayTitle);
        return;
      }
      if (isSolo && pageModel.hasCustomTitle) {
        callbacks.onRenamePage(pageModel.pageId, trimmed);
      } else {
        callbacks.onRenameTab(item.tabId, trimmed);
      }
    },
    [
      callbacks,
      displayTitle,
      draftTitle,
      isSolo,
      isTitleCustom,
      item.tabId,
      pageModel.hasCustomTitle,
      pageModel.pageId,
    ],
  );

  const onEditKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      commitRename("enter");
    } else if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      editDoneRef.current = true;
      setDraftTitle(displayTitle);
      setEditing(false);
    }
  };

  const dropSpec: GridTabDropTargetSpec = useMemo(
    () =>
      isSolo
        ? { kind: "page", targetHostId: hostId, targetPageId: pageModel.pageId }
        : {
            kind: "tab",
            targetHostId: hostId,
            targetPageId: pageModel.pageId,
            targetTabId: item.tabId,
          },
    [hostId, isSolo, item.tabId, pageModel.pageId],
  );
  const dropKey = isSolo ? `page:${hostId}:${pageModel.pageId}` : `tab:${hostId}:${item.tabId}`;
  const isDropOver = dropOverKey === dropKey;

  const rowBgClass = isDropOver
    ? "bg-accent/25 ring-1 ring-inset ring-accent text-text-primary"
    : tabState === "current"
      ? "bg-accent/20 text-text-primary border-l-2 border-accent"
      : tabState === "lit"
        ? "bg-bg-chrome-raised/85 text-text-primary border-l-2 border-accent/45"
        : "text-text-secondary hover:bg-bg-chrome-raised hover:text-text-primary";

  const selectTestId = isSolo
    ? `grid-v2-select-page-${pageModel.pageId}`
    : `grid-v2-select-tab-${item.tabId}`;

  const menuItems = useMemo(() => {
    if (moveSubmenuOpen && canMutate) {
      return [
        {
          key: "back",
          label: "← Back",
          onSelect: () => {
            setMoveSubmenuOpen(false);
            setMenuOpen(true);
          },
        },
        ...otherPages.map((dest) => ({
          key: `move:${dest.pageId}`,
          label: `Page: ${dest.title}`,
          onSelect: () => callbacks.onMoveTabToPage(item.tabId, dest.pageId),
        })),
        {
          key: "move:new",
          label: "+ New Page",
          onSelect: () => callbacks.onMoveTabToNewPage(item.tabId),
        },
      ];
    }

    const copyItems = [
      {
        key: "copy-id",
        label: "Copy Tab ID",
        onSelect: () => {
          void copyToClipboard(item.tabId).then((ok) =>
            toast?.addToast(ok ? `Copied ${item.tabId}` : "Copy failed", ok ? "info" : "error"),
          );
        },
      },
      {
        key: "copy-link",
        label: item.address.canCopyLink ? "Copy Link" : "Copy Link (unavailable)",
        disabled: !item.address.canCopyLink,
        title: item.address.linkUnavailableReason,
        onSelect: () => {
          if (!item.address.canonicalUrl) return;
          void copyToClipboard(item.address.canonicalUrl).then((ok) =>
            toast?.addToast(
              ok ? `Copied ${item.address.canonicalUrl}` : "Copy failed",
              ok ? "info" : "error",
            ),
          );
        },
      },
    ];

    if (!canMutate) {
      return copyItems;
    }

    return [
      {
        key: "move",
        label: "Move to Page…",
        disabled: !hostAvailable,
        onSelect: () => {
          setMoveSubmenuOpen(true);
          setMenuOpen(true);
        },
      },
      {
        key: "rename",
        label: "Rename",
        disabled: !hostAvailable,
        onSelect: () => startEditing(),
      },
      ...copyItems,
      {
        key: "close",
        label: "Close",
        disabled: !hostAvailable,
        danger: true,
        onSelect: () => callbacks.onCloseTab(item.tabId),
      },
    ];
  }, [
    callbacks,
    canMutate,
    hostAvailable,
    item.address,
    item.tabId,
    item.title,
    moveSubmenuOpen,
    otherPages,
    startEditing,
    toast,
  ]);

  return (
    <div
      data-testid={isSolo ? `grid-v2-page-row-${pageModel.pageId}` : `grid-v2-tab-row-${item.tabId}`}
      data-page-solo={isSolo ? "true" : undefined}
      data-page-selected={isSolo ? String(pageModel.isSelected) : undefined}
      data-tab-id={item.tabId}
      data-tab-state={tabState}
      data-tab-focused={String(item.isFocused)}
      data-tab-visible={String(item.isVisible)}
      data-drop-page-id={pageModel.pageId}
      data-drop-tab-id={item.tabId}
      data-drop-over={String(isDropOver)}
      draggable={canMutate && !editing && hostAvailable}
      onDoubleClick={(e) => {
        if (!canMutate || !hostAvailable || editing) return;
        if (isInteractiveRenameExclusion(e.target)) return;
        e.preventDefault();
        e.stopPropagation();
        startEditing();
      }}
      onDragStart={(e) => {
        if (!canMutate || editing || !hostAvailable) {
          e.preventDefault();
          return;
        }
        e.stopPropagation();
        writeGridTabDragPayload(
          e.dataTransfer,
          { host_id: hostId, tab_id: item.tabId },
          { hostName },
        );
        callbacks.onDragStartTab(item.tabId, pageModel.pageId);
      }}
      onDragEnd={() => {
        clearActiveGridTabDrag();
        onDropKeyChange(null);
        callbacks.onDragEndTab();
      }}
      onDragOver={(e) => {
        const allowed = callbacks.onDragOverTarget(e, dropSpec);
        onDropKeyChange(allowed ? dropKey : null);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          if (dropOverKey === dropKey) onDropKeyChange(null);
        }
      }}
      onDrop={(e) => {
        if (!canMutate || !hasGridTabDragPayload(e.dataTransfer)) return;
        e.preventDefault();
        e.stopPropagation();
        onDropKeyChange(null);
        const payload = readGridTabDragPayload(e.dataTransfer);
        clearActiveGridTabDrag();
        callbacks.onDropTarget(e, dropSpec, payload);
      }}
      className={`group/row relative flex items-center gap-1 rounded px-1.5 min-h-[28px] coarse:min-h-[36px] text-xs transition-colors ${rowBgClass}`}
    >
      {editing ? (
        <div className="flex items-center gap-1.5 flex-1 min-w-0 py-0.5">
          <TabKindGlyph
            item={item}
            hostKey={hostKey}
            isCurrent={isCurrent}
            isUnread={isUnread}
          />
          <input
            ref={inputRef}
            type="text"
            aria-label={`Rename ${displayTitle}`}
            data-testid={`grid-v2-rename-input-${item.tabId}`}
            value={draftTitle}
            onChange={(e) => setDraftTitle(e.target.value)}
            onClick={(e) => e.stopPropagation()}
            onDoubleClick={(e) => e.stopPropagation()}
            onKeyDown={onEditKeyDown}
            onBlur={() => commitRename("blur")}
            className="flex-1 min-w-0 rounded border border-accent bg-bg-inset px-1.5 py-0.5 text-xs text-text-primary outline-none"
          />
        </div>
      ) : (
        <button
          type="button"
          data-testid={selectTestId}
          data-page-title={isSolo && isActiveHost ? pageModel.title : undefined}
          data-tab-state={tabState}
          onClick={() => callbacks.onSelectTab(item.tabId)}
          title={`${displayTitle}${isUnread ? " · unread" : ""}`}
          className="flex items-center gap-1.5 flex-1 min-w-0 text-left py-1 pr-1 cursor-pointer"
        >
          <TabKindGlyph
            item={item}
            hostKey={hostKey}
            isCurrent={isCurrent}
            isUnread={isUnread}
          />
          <span
            className={`truncate ${
              isUnread || isCurrent ? "font-semibold text-text-primary" : "font-normal"
            }`}
          >
            {displayTitle}
          </span>
          {item.isOperator && (
            <span
              title={
                item.isHostOperator && item.operatorPlanKeys.length > 0
                  ? `Host Operator · Plan Operator (${item.operatorPlanKeys.join(", ")})`
                  : item.isHostOperator
                    ? "Host Operator"
                    : item.operatorPlanKeys.length > 0
                      ? `Plan Operator (${item.operatorPlanKeys.join(", ")})`
                      : "Plan Operator"
              }
              aria-label={
                item.isHostOperator && item.operatorPlanKeys.length > 0
                  ? "Host + Plan Operator"
                  : item.isHostOperator
                    ? "Host Operator"
                    : "Plan Operator"
              }
              data-testid={`grid-v2-operator-badge-${item.tabId}`}
              data-operator-role={
                item.isHostOperator && item.operatorPlanKeys.length > 0
                  ? "both"
                  : item.isHostOperator
                    ? "host"
                    : "plan"
              }
              className={`inline-flex items-center gap-0.5 shrink-0 text-[9px] font-medium ${
                item.isHostOperator ? "text-accent-green" : "text-signal-purple"
              }`}
            >
              <HeadsetIcon size={12} />
              <span>
                {item.isHostOperator && item.operatorPlanKeys.length > 0
                  ? "Host+Plan"
                  : item.isHostOperator
                    ? "Host OP"
                    : "Plan OP"}
              </span>
            </span>
          )}
        </button>
      )}

      {/* PR chip + Unread pip (right-aligned independent channels) */}
      <div className="flex items-center gap-1 shrink-0 group-hover/row:pr-10 group-has-[.rk-row-actions:focus-within]/row:pr-10">
        {item.hasPr && (
          <SidebarPrChip item={item} testId={`grid-v2-pr-chip-${item.tabId}`} />
        )}
        <span
          className="w-3.5 h-4 flex items-center justify-center shrink-0 group-hover/row:invisible group-has-[.rk-row-actions:focus-within]/row:invisible"
          aria-hidden={!isUnread}
        >
          {isUnread && (
            <span
              data-testid={`grid-v2-unread-pip-${item.tabId}`}
              role="img"
              aria-label="Unread activity"
              title="Unread activity"
              className="inline-block w-1.5 h-1.5 rounded-full bg-accent-green"
            />
          )}
        </span>
      </div>

      {/* Hover & focus-within accessible row actions */}
      {!editing && (
        <div
          data-no-dblclick-rename="true"
          onDoubleClick={(e) => e.stopPropagation()}
          className={`rk-row-actions absolute right-1 top-1/2 -translate-y-1/2 flex items-center gap-0.5 rounded bg-bg-chrome-raised/95 px-0.5 transition-opacity ${
            menuOpen
              ? "opacity-100 pointer-events-auto"
              : "opacity-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 pointer-events-auto"
          }`}
        >
          {isSolo && canMutate && (
            <button
              type="button"
              disabled={!hostAvailable}
              title="Add Tab"
              aria-label={`Add Tab to ${pageModel.title}`}
              data-testid={`grid-v2-page-add-top-left-${pageModel.pageId}`}
              onClick={(e) => {
                e.stopPropagation();
                callbacks.onAddTopLeftTab(pageModel.pageId);
              }}
              className="w-5 h-5 coarse:w-7 coarse:h-7 rounded flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-bg-well disabled:opacity-40"
            >
              <PlusIcon size={11} />
            </button>
          )}
          <button
            ref={moreBtnRef}
            type="button"
            aria-label={`Actions for ${displayTitle}`}
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            data-testid={`grid-v2-row-actions-btn-${item.tabId}`}
            onClick={(e) => {
              e.stopPropagation();
              setMoveSubmenuOpen(false);
              setMenuOpen((v) => !v);
            }}
            className="w-5 h-5 coarse:w-7 coarse:h-7 rounded flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-bg-well"
          >
            <MoreDotsIcon size={12} />
          </button>
        </div>
      )}

      {menuOpen && (
        <RowActionsMenu
          items={menuItems}
          menuLabel={`Actions for ${displayTitle}`}
          anchorRef={moreBtnRef}
          onClose={() => {
            setMenuOpen(false);
            setMoveSubmenuOpen(false);
          }}
        />
      )}
    </div>
  );
}

export interface GridV2PageGroupProps {
  hostKey: string;
  hostId: string;
  hostName: string;
  hostAvailable: boolean;
  canMutate: boolean;
  isActiveHost: boolean;
  pageModel: GridV2SidebarPageModel;
  otherPages: GridV2SidebarPageModel[];
  expanded: boolean;
  onToggleExpand: () => void;
  dismissedUnreadKeys: ReadonlySet<string>;
  dropOverKey: string | null;
  onDropKeyChange: (key: string | null) => void;
  callbacks: SidebarRowCallbacks;
}

export function GridV2PageGroup({
  hostKey,
  hostId,
  hostName,
  hostAvailable,
  canMutate,
  isActiveHost,
  pageModel,
  otherPages,
  expanded,
  onToggleExpand,
  dismissedUnreadKeys,
  dropOverKey,
  onDropKeyChange,
  callbacks,
}: GridV2PageGroupProps) {
  const childTabIds = useMemo(() => pageModel.tabs.map((t) => t.tabId), [pageModel.tabs]);
  const storeChildUnread = useAnyWindowUnread(hostKey, childTabIds);
  const [editing, setEditing] = useState(false);

  // Sync terminal child unread transitions into the unread store while collapsed
  // (child Tab rows are unmounted while collapsed).
  useEffect(() => {
    if (expanded) return;
    for (const t of pageModel.tabs) {
      if (t.kind !== "terminal") continue;
      const isCurrent = isActiveHost && t.isFocused;
      syncWindowUnread(hostKey, t.windowInfo, isCurrent);
    }
  }, [expanded, hostKey, isActiveHost, pageModel.tabs]);
  const [draftTitle, setDraftTitle] = useState(pageModel.title);
  const [menuOpen, setMenuOpen] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const moreBtnRef = useRef<HTMLButtonElement>(null);
  const editDoneRef = useRef(false);

  useEffect(() => {
    if (!editing) {
      setDraftTitle(pageModel.title);
    }
  }, [editing, pageModel.title]);

  useEffect(() => {
    if (editing) {
      editDoneRef.current = false;
      inputRef.current?.focus();
      inputRef.current?.select();
    }
  }, [editing]);

  const startEditing = useCallback(() => {
    if (!canMutate || !hostAvailable || editing) return;
    editDoneRef.current = false;
    setMenuOpen(false);
    setDraftTitle(pageModel.title);
    setEditing(true);
  }, [canMutate, editing, hostAvailable, pageModel.title]);

  const commitRename = useCallback(
    (source: "enter" | "blur") => {
      if (editDoneRef.current) return;
      editDoneRef.current = true;
      const trimmed = draftTitle.trim();
      setEditing(false);
      if (
        !trimmed ||
        (source === "blur" && trimmed === pageModel.title) ||
        (pageModel.hasCustomTitle && trimmed === pageModel.title)
      ) {
        setDraftTitle(pageModel.title);
        return;
      }
      callbacks.onRenamePage(pageModel.pageId, trimmed);
    },
    [callbacks, draftTitle, pageModel.hasCustomTitle, pageModel.pageId, pageModel.title],
  );

  const isTabUnreadForRollup = useCallback(
    (tabId: string) => {
      const tabItem = pageModel.tabs.find((t) => t.tabId === tabId);
      const isCurrent = isActiveHost && Boolean(tabItem?.isFocused);
      if (isCurrent) return false;
      const hint =
        Boolean(tabItem?.initialUnreadHint) &&
        !dismissedUnreadKeys.has(`${hostKey}:${tabId}`);
      // Check live unread store directly for non-hook aggregation
      return (
        hint ||
        (tabItem?.kind === "terminal" &&
          resolveUnreadState(hostKey, tabItem.windowInfo, undefined))
      );
    },
    [dismissedUnreadKeys, hostKey, isActiveHost, pageModel.tabs],
  );

  const rollup = useMemo(
    () =>
      expanded
        ? null
        : computeCollapsedPageRollup(pageModel.tabs, isTabUnreadForRollup),
    [expanded, isTabUnreadForRollup, pageModel.tabs, storeChildUnread],
  );

  const dropSpec: GridTabDropTargetSpec = useMemo(
    () => ({ kind: "page", targetHostId: hostId, targetPageId: pageModel.pageId }),
    [hostId, pageModel.pageId],
  );
  const dropKey = `page:${hostId}:${pageModel.pageId}`;
  const isDropOver = dropOverKey === dropKey;

  const isCollapsedSelected = isActiveHost && pageModel.isSelected && !expanded;
  const headerClass = isDropOver
    ? "bg-accent/25 ring-1 ring-inset ring-accent text-text-primary"
    : isCollapsedSelected
      ? "bg-accent/20 text-text-primary"
      : isActiveHost && pageModel.isSelected
        ? "text-text-primary font-medium"
        : "text-text-secondary hover:bg-bg-chrome-raised hover:text-text-primary";

  const pageMenuItems = useMemo(
    () => [
      {
        key: "add-top-left",
        label: "+ Add Tab",
        disabled: !hostAvailable,
        onSelect: () => callbacks.onAddTopLeftTab(pageModel.pageId),
      },
      {
        key: "rename-page",
        label: "Rename Page",
        disabled: !hostAvailable,
        onSelect: () => startEditing(),
      },
      {
        key: "close-page",
        label: "Close Page",
        disabled: !hostAvailable,
        danger: true,
        onSelect: () => callbacks.onClosePage(pageModel.pageId),
      },
    ],
    [callbacks, hostAvailable, pageModel.pageId, startEditing],
  );

  return (
    <div
      data-testid={`grid-v2-page-row-${pageModel.pageId}`}
      data-page-solo="false"
      data-page-selected={String(isActiveHost && pageModel.isSelected)}
      data-page-expanded={String(expanded)}
      data-drop-page-id={pageModel.pageId}
      data-drop-over={String(isDropOver)}
      onDragOver={(e) => {
        const allowed = callbacks.onDragOverTarget(e, dropSpec);
        onDropKeyChange(allowed ? dropKey : null);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          if (dropOverKey === dropKey) onDropKeyChange(null);
        }
      }}
      onDrop={(e) => {
        if (!canMutate || !hasGridTabDragPayload(e.dataTransfer)) return;
        e.preventDefault();
        e.stopPropagation();
        onDropKeyChange(null);
        const payload = readGridTabDragPayload(e.dataTransfer);
        clearActiveGridTabDrag();
        callbacks.onDropTarget(e, dropSpec, payload);
      }}
      className="space-y-0.5"
    >
      <div
        onDoubleClick={(e) => {
          if (!canMutate || !hostAvailable || editing) return;
          if (isInteractiveRenameExclusion(e.target)) return;
          e.preventDefault();
          e.stopPropagation();
          startEditing();
        }}
        className={`group/row relative flex items-center gap-0.5 rounded px-1 min-h-[28px] coarse:min-h-[36px] text-xs transition-colors ${headerClass}`}
      >
        <button
          type="button"
          aria-expanded={expanded}
          aria-label={`${expanded ? "Collapse" : "Expand"} ${pageModel.title}`}
          data-testid={`grid-v2-page-fold-${pageModel.pageId}`}
          data-no-dblclick-rename="true"
          onClick={(e) => {
            e.stopPropagation();
            onToggleExpand();
          }}
          onDoubleClick={(e) => e.stopPropagation()}
          className="w-5 h-5 coarse:w-7 coarse:h-7 shrink-0 flex items-center justify-center rounded text-text-secondary hover:text-text-primary"
        >
          <ChevronIcon expanded={expanded} size={12} />
        </button>

        {editing ? (
          <input
            ref={inputRef}
            type="text"
            aria-label={`Rename Page ${pageModel.title}`}
            data-testid={`grid-v2-rename-page-input-${pageModel.pageId}`}
            value={draftTitle}
            onChange={(e) => setDraftTitle(e.target.value)}
            onClick={(e) => e.stopPropagation()}
            onDoubleClick={(e) => e.stopPropagation()}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                e.stopPropagation();
                commitRename("enter");
              } else if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                editDoneRef.current = true;
                setDraftTitle(pageModel.title);
                setEditing(false);
              }
            }}
            onBlur={() => commitRename("blur")}
            className="flex-1 min-w-0 rounded border border-accent bg-bg-inset px-1.5 py-0.5 text-xs text-text-primary outline-none"
          />
        ) : (
          <button
            type="button"
            data-testid={`grid-v2-select-page-${pageModel.pageId}`}
            data-page-title={isActiveHost ? pageModel.title : undefined}
            onClick={() => callbacks.onSelectPage(pageModel.pageId)}
            className="flex items-center gap-1.5 flex-1 min-w-0 text-left py-1 pr-1"
          >
            {/* Collapsed-only highest-priority execution status glyph */}
            {!expanded && rollup?.statusTab && (
              <span
                data-testid={`grid-v2-page-rollup-status-${pageModel.pageId}`}
                className="shrink-0 inline-flex items-center"
              >
                <StatusDot
                  win={rollup.statusTab.windowInfo}
                  server={hostKey}
                  isSelected={false}
                  unread={false}
                />
              </span>
            )}
            <span className="truncate flex-1">{pageModel.title}</span>
            <span
              data-testid={`grid-v2-page-count-${pageModel.pageId}`}
              className="shrink-0 text-[10.5px] text-text-secondary tabular-nums"
            >
              {pageModel.tabs.length}
            </span>
          </button>
        )}

        {/* Collapsed-only PR chip + unread pip */}
        {!expanded && rollup && (
          <div
            className={`flex items-center gap-1 shrink-0 ${
              canMutate ? "group-hover/row:pr-11 group-has-[.rk-row-actions:focus-within]/row:pr-11" : ""
            }`}
          >
            {rollup.prTab && (
              <SidebarPrChip
                item={rollup.prTab}
                testId={`grid-v2-page-rollup-pr-${pageModel.pageId}`}
              />
            )}
            <span
              className={`w-3.5 h-4 flex items-center justify-center shrink-0 ${
                canMutate ? "group-hover/row:invisible group-has-[.rk-row-actions:focus-within]/row:invisible" : ""
              }`}
              aria-hidden={!rollup.unread}
            >
              {rollup.unread && (
                <span
                  data-testid={`grid-v2-page-rollup-unread-${pageModel.pageId}`}
                  role="img"
                  aria-label="Unread child activity"
                  title="Unread child activity"
                  className="inline-block w-1.5 h-1.5 rounded-full bg-accent-green"
                />
              )}
            </span>
          </div>
        )}

        {/* Expanded state reserves action space cleanly on hover/focus-within */}
        {expanded && canMutate && (
          <div className="w-3.5 shrink-0 group-hover/row:w-11 group-has-[.rk-row-actions:focus-within]/row:w-11 transition-all" />
        )}

        {/* Hover & focus-within Page actions (+ top-left, more menu) */}
        {canMutate && !editing && (
          <div
            data-no-dblclick-rename="true"
            onDoubleClick={(e) => e.stopPropagation()}
            className={`rk-row-actions absolute right-1 top-1/2 -translate-y-1/2 flex items-center gap-0.5 rounded bg-bg-chrome-raised/95 px-0.5 transition-opacity ${
              menuOpen
                ? "opacity-100 pointer-events-auto"
                : "opacity-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 pointer-events-auto"
            }`}
          >
            <button
              type="button"
              disabled={!hostAvailable}
              title="Add Tab"
              aria-label={`Add Tab to ${pageModel.title}`}
              data-testid={`grid-v2-page-add-top-left-${pageModel.pageId}`}
              onClick={(e) => {
                e.stopPropagation();
                callbacks.onAddTopLeftTab(pageModel.pageId);
              }}
              className="w-5 h-5 coarse:w-7 coarse:h-7 rounded flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-bg-well disabled:opacity-40"
            >
              <PlusIcon size={11} />
            </button>
            <button
              ref={moreBtnRef}
              type="button"
              aria-label={`Actions for Page ${pageModel.title}`}
              aria-haspopup="menu"
              aria-expanded={menuOpen}
              data-testid={`grid-v2-page-actions-btn-${pageModel.pageId}`}
              onClick={(e) => {
                e.stopPropagation();
                setMenuOpen((v) => !v);
              }}
              className="w-5 h-5 coarse:w-7 coarse:h-7 rounded flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-bg-well"
            >
              <MoreDotsIcon size={12} />
            </button>
          </div>
        )}

        {canMutate && menuOpen && (
          <RowActionsMenu
            items={pageMenuItems}
            menuLabel={`Actions for Page ${pageModel.title}`}
            anchorRef={moreBtnRef}
            onClose={() => setMenuOpen(false)}
          />
        )}
      </div>

      {expanded && (
        <div
          data-testid={`grid-v2-page-children-${pageModel.pageId}`}
          className="ml-3 pl-2 border-l border-border/60 space-y-0.5"
        >
          {pageModel.tabs.map((tabItem) => (
            <GridV2TabRow
              key={tabItem.tabId}
              hostKey={hostKey}
              hostId={hostId}
              hostName={hostName}
              hostAvailable={hostAvailable}
              canMutate={canMutate}
              isActiveHost={isActiveHost}
              pageModel={pageModel}
              item={tabItem}
              otherPages={otherPages}
              isSolo={false}
              dismissedUnreadKeys={dismissedUnreadKeys}
              dropOverKey={dropOverKey}
              onDropKeyChange={onDropKeyChange}
              callbacks={callbacks}
            />
          ))}
        </div>
      )}
    </div>
  );
}
