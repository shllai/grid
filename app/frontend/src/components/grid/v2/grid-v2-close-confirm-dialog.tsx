import { Dialog } from "@/components/dialog";
import type { PendingCloseConfirmation } from "@/contexts/grid-v2-workspace-context";

export interface GridV2CloseConfirmDialogProps {
  confirmation: PendingCloseConfirmation | null;
  mutating?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}

/**
 * Unified modal confirmation for closing a terminal Tab or Page with active
 * work (`SHL-199`).
 *
 * Built on `<Dialog>` (`useFocusTrap` + `useOccludes("modal", true)`) and
 * offers `Cancel` or `Terminate` ONLY — never a detach option.
 */
export function GridV2CloseConfirmDialog({
  confirmation,
  mutating = false,
  onCancel,
  onConfirm,
}: GridV2CloseConfirmDialogProps) {
  if (!confirmation) return null;

  const title =
    confirmation.kind === "tab"
      ? `Terminate ${confirmation.title}?`
      : `Terminate active work on ${confirmation.title}?`;

  const hasOperator =
    confirmation.kind === "tab"
      ? confirmation.isOperator
      : confirmation.activeTabs.some((t) => t.isOperator);

  const hasHostOperator =
    confirmation.kind === "tab"
      ? Boolean(confirmation.isHostOperator)
      : confirmation.activeTabs.some((t) => Boolean(t.isHostOperator));

  const hasPlanOperator =
    confirmation.kind === "tab"
      ? confirmation.operatorPlanKeys.length > 0 ||
        (confirmation.isOperator && !confirmation.isHostOperator)
      : confirmation.activeTabs.some(
          (t) => (t.operatorPlanKeys?.length ?? 0) > 0 || (t.isOperator && !t.isHostOperator),
        );

  const operatorRoleDescription =
    hasHostOperator && hasPlanOperator
      ? "Host Operator and Plan Operator"
      : hasHostOperator
        ? "Host Operator"
        : "Plan Operator";

  return (
    <Dialog title={title} onClose={onCancel}>
      <div
        data-testid="grid-v2-close-confirm"
        className="space-y-3 font-mono text-xs text-text-primary"
      >
        {confirmation.kind === "tab" ? (
          <div className="space-y-2">
            <p className="text-text-secondary">
              Closing this Tab terminates its terminal session on{" "}
              <span className="text-text-primary font-semibold">
                {confirmation.hostName}
              </span>
              . Other terminals stay open.
            </p>
            <div className="rounded border border-border bg-bg-card px-2.5 py-2 space-y-1 text-[11px]">
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium truncate">{confirmation.title}</span>
                <span className="text-text-muted shrink-0">{confirmation.tabId}</span>
              </div>
              {confirmation.cwd && (
                <div className="text-text-secondary truncate">
                  cwd: {confirmation.cwd}
                </div>
              )}
              {confirmation.command && (
                <div className="text-text-secondary truncate">
                  cmd: {confirmation.command}
                </div>
              )}
            </div>
          </div>
        ) : (
          <div className="space-y-2">
            <p className="text-text-secondary">
              Closing Page{" "}
              <span className="text-text-primary font-semibold">
                {confirmation.title}
              </span>{" "}
              on{" "}
              <span className="text-text-primary font-semibold">
                {confirmation.hostName}
              </span>{" "}
              terminates the active terminal session(s) below. Terminals on other
              Pages stay open.
            </p>
            <div className="rounded border border-border bg-bg-card px-2.5 py-2 space-y-1.5 text-[11px] max-h-40 overflow-y-auto">
              {confirmation.activeTabs.map((t) => (
                <div key={t.tabId} className="space-y-0.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium truncate">
                      {t.title}
                      {t.isHostOperator && (t.operatorPlanKeys?.length ?? 0) > 0
                        ? " · Host + Plan Operator"
                        : t.isHostOperator
                          ? " · Host Operator"
                          : t.isOperator
                            ? " · Plan Operator"
                            : ""}
                    </span>
                    <span className="text-text-muted shrink-0">{t.tabId}</span>
                  </div>
                  {(t.cwd || t.command) && (
                    <div className="text-text-secondary truncate">
                      {[t.command, t.cwd].filter(Boolean).join(" · ")}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </div>
        )}

        {hasOperator && (
          <div
            data-testid="grid-v2-close-operator-warning"
            className="rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-200"
          >
            This Tab is assigned as {operatorRoleDescription}. Closing it clears
            its Operator role binding while leaving plans and sibling Tabs running.
          </div>
        )}

        <div className="flex items-center justify-end gap-2 pt-1">
          <button
            type="button"
            data-testid="grid-v2-close-cancel"
            onClick={onCancel}
            className="rounded border border-border px-3 py-1.5 text-xs text-text-secondary hover:text-text-primary hover:bg-bg-hover"
          >
            Cancel
          </button>
          <button
            type="button"
            data-testid="grid-v2-close-confirm-terminate"
            disabled={mutating}
            onClick={onConfirm}
            className="rounded border border-signal-red bg-signal-red/20 px-3 py-1.5 text-xs font-medium text-signal-red hover:bg-signal-red/30 disabled:opacity-50"
          >
            {mutating ? "Terminating…" : "Terminate"}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
