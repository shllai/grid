import {
  useRef,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type RefObject,
} from "react";
import { controlClass } from "@/components/control";
import { OperatorContextChip } from "@/components/operator-context-chip";
import { OperatorStateGlyph } from "@/components/operator-state-glyph";
import type { OperatorSegment } from "@/components/terminal-activity-tabs";
import { Tip, TipGroup } from "@/components/tip";
import {
  classifyComposeEnter,
  composeInsertKeycap,
  composeInsertPill,
  composeSubmitPill,
} from "@/lib/compose-keys";
import {
  insertOperatorMessage,
  sendOperatorBareEnter,
  sendOperatorMessage,
  setOperatorComposeText,
  useOperatorCompose,
  type OperatorWindowTarget,
} from "@/lib/operator-chat";
import { useTextareaAutogrow } from "@/lib/textarea-autogrow";

/** Shared `Current workspace | All` scope toggle for Plan Operator non-terminal segments. */
export function OperatorScopeFilter({
  workspace,
  effectiveScope,
  onSelect,
  className = "px-2 py-1",
  buttonClassName = "",
}: {
  workspace: string | null;
  effectiveScope: "current" | "all";
  onSelect: (scope: "current" | "all") => void;
  className?: string;
  buttonClassName?: string;
}) {
  return (
    <div
      data-testid="operator-scope-filter"
      role="group"
      aria-label="Scope filter"
      className={`flex items-center gap-1 border-b border-border text-xs shrink-0 ${className}`}
    >
      <button
        type="button"
        disabled={!workspace}
        aria-pressed={effectiveScope === "current"}
        data-testid="operator-scope-current"
        onClick={() => onSelect("current")}
        className={controlClass({
          variant: "toggle",
          base: `rounded border px-2 py-0.5 text-[11px] font-mono disabled:opacity-40 disabled:cursor-not-allowed ${buttonClassName}`,
          pressed: effectiveScope === "current",
        })}
      >
        {workspace ? `Current workspace (${workspace})` : "Current workspace"}
      </button>
      <button
        type="button"
        aria-pressed={effectiveScope === "all"}
        data-testid="operator-scope-all"
        onClick={() => onSelect("all")}
        className={controlClass({
          variant: "toggle",
          base: `rounded border px-2 py-0.5 text-[11px] font-mono ${buttonClassName}`,
          pressed: effectiveScope === "all",
        })}
      >
        All
      </button>
    </div>
  );
}

/** Docked operator compose strip used by `PlanOperatorPane`. */
export function OperatorCompose({
  server,
  target,
  segment,
  focusTerminal,
  compact = false,
  chipCompact = true,
  showHostWide = true,
  inputRef,
  testIdPrefix = "plan-operator-compose",
  errorTestId = "plan-operator-compose-error",
  statusTestId = "plan-operator-compose-status",
  dotTestId,
  ariaLabel = "Ask the operator",
  placeholderWhenEmpty = "Start the operator to compose…",
  placeholderWhenReady = "Ask the operator…",
  sendAriaLabel = "Send text",
  containerClassName = "border-t border-border shrink-0 flex flex-col",
  headerClassName = "flex items-center gap-2 px-2 py-1 text-xs",
  inputClassName = "mx-2 mb-1.5",
  actionsClassName = "flex items-center justify-end gap-1.5 px-2 pb-2",
  sendButtonClassName = "",
}: {
  server: string | null;
  target: OperatorWindowTarget | undefined;
  segment: OperatorSegment;
  focusTerminal?: () => boolean;
  compact?: boolean;
  chipCompact?: boolean;
  showHostWide?: boolean;
  inputRef?: RefObject<HTMLTextAreaElement | null>;
  testIdPrefix?: string;
  errorTestId?: string;
  statusTestId?: string;
  dotTestId?: string;
  ariaLabel?: string;
  placeholderWhenEmpty?: string;
  placeholderWhenReady?: string;
  sendAriaLabel?: string;
  containerClassName?: string;
  headerClassName?: string;
  inputClassName?: string;
  actionsClassName?: string;
  sendButtonClassName?: string;
}) {
  const compose = useOperatorCompose(server, target);
  const internalRef = useRef<HTMLTextAreaElement>(null);
  const textareaRef = inputRef ?? internalRef;
  useTextareaAutogrow(textareaRef, compose.text);
  const noOperator = target === undefined;

  const onKeyDown = (e: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Escape") {
      if (segment === "terminal" && focusTerminal?.()) {
        e.preventDefault();
      }
      return;
    }
    if (noOperator) return;
    const action = classifyComposeEnter(
      {
        key: e.key,
        shiftKey: e.shiftKey,
        metaKey: e.metaKey,
        ctrlKey: e.ctrlKey,
        altKey: e.altKey,
        isComposing: e.nativeEvent.isComposing,
      },
      "strip",
    );
    if (action === "default") return;
    e.preventDefault();
    e.stopPropagation();
    const value = e.currentTarget.value;
    const empty = value.trim() === "";
    if (action === "submit") {
      if (empty) {
        if (segment === "terminal") {
          void sendOperatorBareEnter(server, target);
        }
        return;
      }
      void sendOperatorMessage(server, target, value);
      return;
    }
    if (empty) return;
    void insertOperatorMessage(server, target, value);
  };

  const composerEmpty = compose.text.trim() === "";
  const canInsert = !noOperator && !composerEmpty && !compose.sending;
  const canSubmit = !noOperator && !compose.sending && (!composerEmpty || segment === "terminal");
  const preventFocusSteal = (e: ReactMouseEvent) => e.preventDefault();

  return (
    <div data-testid={testIdPrefix} className={containerClassName}>
      {(compose.error || compose.sending || compose.uploading) && (
        <div className="flex items-center gap-2 px-3 py-1 text-xs">
          {compose.error ? (
            <span role="alert" data-testid={errorTestId} className="text-signal-red">
              {compose.error}
            </span>
          ) : (
            <span data-testid={statusTestId} className="text-text-secondary">
              {compose.sending ? "sending…" : "uploading…"}
            </span>
          )}
        </div>
      )}
      <div className={headerClassName}>
        <span className="flex shrink-0 items-center gap-1 text-text-secondary">
          <OperatorStateGlyph agentState={target?.window.agentState} dotTestId={dotTestId} />
          → operator
        </span>
        <OperatorContextChip
          server={server}
          compact={chipCompact}
          showHostWide={showHostWide}
          showRestore
        />
        {!compact && (
          <span className="ml-auto shrink-0 text-right text-text-secondary text-[10px]">
            {focusTerminal
              ? `Enter sends · ⇧Enter newline · ${composeInsertKeycap()} inserts · Esc back to terminal`
              : `Enter sends · ⇧Enter newline · ${composeInsertKeycap()} inserts`}
          </span>
        )}
      </div>
      <textarea
        ref={textareaRef}
        data-testid={`${testIdPrefix}-input`}
        aria-label={ariaLabel}
        rows={1}
        placeholder={noOperator ? placeholderWhenEmpty : placeholderWhenReady}
        readOnly={noOperator}
        value={compose.text}
        onChange={(e) => setOperatorComposeText(server, target, e.target.value)}
        onKeyDown={onKeyDown}
        autoComplete="off"
        autoCorrect="off"
        autoCapitalize="off"
        spellCheck={false}
        className={`${inputClassName} resize-none rounded border border-border focus:border-accent-green bg-bg-card px-2 py-1.5 font-mono text-xs text-text-primary placeholder:text-text-secondary outline-none`}
      />
      <TipGroup>
        <div className={actionsClassName}>
          {!compact && (
            <Tip label="Append to terminal without sending" kbd={composeInsertKeycap()} placement="top">
              <button
                type="button"
                aria-label="Insert without sending"
                disabled={!canInsert}
                onMouseDown={preventFocusSteal}
                onClick={() => void insertOperatorMessage(server, target, compose.text)}
                data-testid={`${testIdPrefix}-insert`}
                className="rk-glint inline-flex shrink-0 items-center gap-1 rounded border border-transparent px-2 py-1 text-xs text-text-secondary transition-colors hover:border-border disabled:opacity-40 disabled:cursor-not-allowed"
              >
                <span>Insert</span>
                <kbd
                  aria-hidden="true"
                  className="rounded border border-border px-1 text-[10px] leading-4 text-text-secondary"
                >
                  {composeInsertPill()}
                </kbd>
              </button>
            </Tip>
          )}
          <Tip label="Append to terminal and send" kbd="Enter" placement="top">
            <button
              type="button"
              aria-label={sendAriaLabel}
              disabled={!canSubmit}
              onMouseDown={preventFocusSteal}
              onClick={() => {
                if (composerEmpty) {
                  if (segment === "terminal") void sendOperatorBareEnter(server, target);
                  return;
                }
                void sendOperatorMessage(server, target, compose.text);
              }}
              data-testid={`${testIdPrefix}-send`}
              className={controlClass({
                variant: "toggle",
                base: `rk-glint inline-flex shrink-0 items-center gap-1 rounded border px-2.5 py-1 text-xs transition-colors disabled:opacity-40 disabled:cursor-not-allowed ${sendButtonClassName}`,
                pressed: !composerEmpty,
              })}
            >
              <span>{compose.sending ? "Sending…" : "Send"}</span>
              {!compose.sending && !compact && (
                <kbd
                  aria-hidden="true"
                  className="rounded border border-current/25 px-1 text-[10px] leading-4 opacity-80"
                >
                  {composeSubmitPill()}
                </kbd>
              )}
            </button>
          </Tip>
        </div>
      </TipGroup>
    </div>
  );
}
