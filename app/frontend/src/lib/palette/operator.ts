import { ApiError, postOperatorWake, startOperator, type OperatorStartResult } from "@/api/client";

export type OperatorPaletteAction = {
  id: string;
  label: string;
  shortcut?: string;
  onSelect: () => void;
};

/**
 * The `Operator: Check now` palette action.
 */
export function buildOperatorCheckNowAction(
  server: string,
  onQueued: () => void,
  onError: (message: string) => void,
): OperatorPaletteAction {
  return {
    id: "operator-check-now",
    label: "Operator: Check now",
    onSelect: () => {
      void postOperatorWake(server)
        .then(onQueued)
        .catch((err: unknown) => onError(err instanceof Error ? err.message : "Check now failed"));
    },
  };
}

/**
 * The `Operator: Start operator` palette action.
 */
export function buildOperatorStartAction(
  server: string,
  viewedWindow: string | undefined,
  onStarted: (result: OperatorStartResult) => void,
  onError: (message: string) => void,
): OperatorPaletteAction {
  return {
    id: "operator-start",
    label: "Operator: Start operator",
    onSelect: () => {
      void startOperator(server, viewedWindow)
        .then(onStarted)
        .catch((err: unknown) => {
          if (err instanceof ApiError && err.code === "operator_exists" && err.windowId) {
            onStarted({ windowId: err.windowId, server });
            return;
          }
          onError(err instanceof Error ? err.message : "Operator start failed");
        });
    },
  };
}
