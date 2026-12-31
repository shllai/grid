import { Control } from "@/components/control";
import { Dialog } from "@/components/dialog";
import type { ReconciledSurface, Resource, Surface, Tab } from "@/types/grid";

export type GridCloseTarget =
  | {
      kind: "surface";
      surface: Surface;
      resource?: Resource;
      reconciled?: ReconciledSurface;
    }
  | {
      kind: "tab";
      tab: Tab;
      liveTerminalCount: number;
    };

export interface GridCloseDialogProps {
  target: GridCloseTarget | null;
  busy?: boolean;
  onClose: () => void;
  onTerminate: () => void;
}

export function GridCloseDialog({
  target,
  busy = false,
  onClose,
  onTerminate,
}: GridCloseDialogProps) {
  if (!target) return null;

  if (target.kind === "surface") {
    const { surface, resource, reconciled } = target;
    const cwd = reconciled?.terminal?.cwd ?? resource?.terminal?.spawn?.cwd;
    const stateLabel =
      surface.kind === "terminal"
        ? (reconciled?.terminal?.state ?? "unknown")
        : (reconciled?.state ?? "ready");

    return (
      <Dialog title="Terminate Resource?" onClose={onClose}>
        <div className="space-y-3 font-mono text-xs" data-testid="grid-close-dialog">
          <p className="text-text-secondary leading-relaxed">
            {surface.kind === "terminal"
              ? "Closing terminates the backing terminal session and removes the surface from this workspace."
              : "Closing removes this surface from the tab and pushes it to Recently Closed."}
          </p>

          <div className="rounded border border-border bg-bg-inset p-2.5 space-y-1 text-[11px] text-text-muted break-all">
            <div>
              <span className="text-text-secondary">surface:</span>{" "}
              {surface.title || surface.kind} ({surface.id})
            </div>
            <div>
              <span className="text-text-secondary">resource:</span> {surface.resource_id} ·{" "}
              {stateLabel}
            </div>
            {cwd && (
              <div>
                <span className="text-text-secondary">cwd:</span> {cwd}
              </div>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
            <Control
              variant="confirm"
              type="button"
              disabled={busy}
              onClick={onClose}
              className="px-3 py-1"
            >
              Cancel
            </Control>
            <Control
              variant="confirm"
              danger
              type="button"
              disabled={busy}
              onClick={onTerminate}
              data-testid="grid-close-dialog-terminate"
              className="px-3 py-1"
            >
              {busy ? "Terminating…" : "Terminate"}
            </Control>
          </div>
        </div>
      </Dialog>
    );
  }

  const { tab, liveTerminalCount } = target;
  return (
    <Dialog title={`Close Tab "${tab.title}"?`} onClose={onClose}>
      <div className="space-y-3 font-mono text-xs" data-testid="grid-close-dialog">
        <p className="text-text-secondary leading-relaxed">
          {liveTerminalCount > 0
            ? `This tab contains ${liveTerminalCount} live terminal${liveTerminalCount === 1 ? "" : "s"}. Closing this tab will terminate ${liveTerminalCount === 1 ? "that session" : "those sessions"} and record it in Recently Closed.`
            : "Close this tab and record it in Recently Closed?"}
        </p>
        <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
          <Control
            variant="confirm"
            type="button"
            disabled={busy}
            onClick={onClose}
            className="px-3 py-1"
          >
            Cancel
          </Control>
          <Control
            variant="confirm"
            danger
            type="button"
            disabled={busy}
            onClick={onTerminate}
            data-testid="grid-close-dialog-terminate"
            className="px-3 py-1"
          >
            {busy ? "Closing…" : "Terminate Tab"}
          </Control>
        </div>
      </div>
    </Dialog>
  );
}
