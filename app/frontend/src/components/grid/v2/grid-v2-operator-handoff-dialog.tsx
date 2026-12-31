import { useEffect, useState } from "react";
import { Dialog } from "@/components/dialog";

export type PendingOperatorTakeover =
  | {
      role: "plan";
      planKey: string;
      fromTabId: string;
      fromTabTitle: string;
      toTabId: string;
      toTabTitle: string;
    }
  | {
      role: "host";
      fromTabId: string;
      fromTabTitle: string;
      toTabId: string;
      toTabTitle: string;
    };

export interface GridV2OperatorHandoffDialogProps {
  takeover: PendingOperatorTakeover | null;
  mutating?: boolean;
  onCancel: () => void;
  onConfirm: (opts: { handoffNote: string; deliverHandoff: boolean }) => void;
}

/**
 * Atomic Operator takeover & handoff confirmation modal.
 *
 * Explicitly states that the current Operator Tab will be demoted without
 * being killed, collects an optional handoff note, and submits CAS takeover
 * with `expected_operator_tab_id`.
 */
export function GridV2OperatorHandoffDialog({
  takeover,
  mutating = false,
  onCancel,
  onConfirm,
}: GridV2OperatorHandoffDialogProps) {
  const [handoffNote, setHandoffNote] = useState("");
  const [deliverHandoff, setDeliverHandoff] = useState(true);

  const takeoverPlanKey = takeover?.role === "plan" ? takeover.planKey : "";
  useEffect(() => {
    if (takeover) {
      setHandoffNote("");
      setDeliverHandoff(true);
    }
  }, [takeover?.role, takeoverPlanKey, takeover?.fromTabId, takeover?.toTabId]);

  if (!takeover) return null;

  const isPlan = takeover.role === "plan";
  const dialogTitle = isPlan
    ? `Take over Plan Operator (${takeover.planKey})?`
    : "Take over Host Operator?";
  const roleLabel = isPlan
    ? `Plan Operator (${takeover.planKey})`
    : "Host Operator";

  return (
    <Dialog title={dialogTitle} onClose={onCancel}>
      <form
        data-testid="grid-v2-operator-handoff-dialog"
        className="space-y-3 font-mono text-xs text-text-primary"
        onSubmit={(e) => {
          e.preventDefault();
          if (mutating) return;
          onConfirm({
            handoffNote: handoffNote.trim(),
            deliverHandoff,
          });
        }}
      >
        <div className="rounded border border-border bg-bg-card px-2.5 py-2 space-y-1.5 text-[11px]">
          <div className="flex items-center justify-between gap-2">
            <span className="text-text-muted">Role</span>
            <span className="font-semibold text-accent">{roleLabel}</span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-text-muted">Current (demoted)</span>
            <span className="truncate">
              {takeover.fromTabTitle}{" "}
              <span className="text-text-muted">({takeover.fromTabId})</span>
            </span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-text-muted">New Operator</span>
            <span className="truncate font-semibold text-text-primary">
              {takeover.toTabTitle}{" "}
              <span className="text-text-muted">({takeover.toTabId})</span>
            </span>
          </div>
        </div>

        <p
          data-testid="grid-v2-handoff-demote-notice"
          className="text-[11px] text-text-secondary"
        >
          {takeover.fromTabTitle} ({takeover.fromTabId}) will be demoted without
          being killed — its terminal process and scrollback stay intact.
        </p>

        <label className="block space-y-1">
          <span className="text-[11px] text-text-secondary">
            Handoff note (optional)
          </span>
          <input
            type="text"
            data-testid="grid-v2-handoff-note-input"
            value={handoffNote}
            onChange={(e) => setHandoffNote(e.target.value)}
            placeholder="Context for the incoming Operator…"
            maxLength={500}
            className="w-full rounded border border-border bg-bg-primary px-2 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
          />
        </label>

        <label className="flex items-center gap-2 text-[11px] text-text-secondary cursor-pointer select-none">
          <input
            type="checkbox"
            data-testid="grid-v2-handoff-deliver-checkbox"
            checked={deliverHandoff}
            onChange={(e) => setDeliverHandoff(e.target.checked)}
            className="rounded border-border"
          />
          <span>Deliver compact handoff summary if target Tab is idle</span>
        </label>

        <div className="flex items-center justify-end gap-2 pt-1">
          <button
            type="button"
            data-testid="grid-v2-handoff-cancel"
            onClick={onCancel}
            className="rounded border border-border px-3 py-1.5 text-xs text-text-secondary hover:text-text-primary hover:bg-bg-hover"
          >
            Cancel
          </button>
          <button
            type="submit"
            data-testid="grid-v2-handoff-confirm"
            disabled={mutating}
            className="rounded border border-accent bg-accent/20 px-3 py-1.5 text-xs font-medium text-accent hover:bg-accent/30 disabled:opacity-50"
          >
            {mutating ? "Handing off…" : "Confirm Takeover"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
