import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { Control } from "@/components/control";
import {
  canOpenShellDeepLink,
  openShellDeepLink,
  type OpenShellDeepLinkResult,
} from "@/lib/shell";

export interface OpenLinkDialogProps {
  open: boolean;
  onClose: () => void;
  /** Optional fallback handler when outside the Electron desktop shell. */
  onOpenFallback?: (rawUrl: string) => Promise<{ ok: true } | { ok: false; message: string }>;
}

/**
 * Paste-to-open modal for registered Grid Tab links
 * (`https://<fqdn>[:port]/tab_<12>` or `grid://...`) when an external browser
 * cannot reach a private tailnet origin.
 *
 * Keeps the canonical shared HTTPS URL intact and delegates resolution to
 * Electron's authoritative `deeplink:open` IPC handler (zero active-host
 * fallback on unregistered origins).
 */
export function OpenLinkDialog({ open, onClose, onOpenFallback }: OpenLinkDialogProps) {
  const [rawUrl, setRawUrl] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (!open) return;
    setError(null);
    setRawUrl("");
    const timer = window.setTimeout(() => {
      inputRef.current?.focus();
    }, 0);
    return () => window.clearTimeout(timer);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  const handleSubmit = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      const trimmed = rawUrl.trim();
      if (!trimmed || submitting) return;
      setSubmitting(true);
      setError(null);
      try {
        if (canOpenShellDeepLink()) {
          const result: OpenShellDeepLinkResult = await openShellDeepLink(trimmed);
          if (result.ok) {
            setRawUrl("");
            onClose();
            return;
          }
          setError(
            result.origin
              ? `${result.message} (${result.origin})`
              : result.message,
          );
          return;
        }
        if (onOpenFallback) {
          const res = await onOpenFallback(trimmed);
          if (res.ok) {
            setRawUrl("");
            onClose();
            return;
          }
          setError(res.message);
          return;
        }
        setError("Open link in Grid is available in Grid.app");
      } finally {
        setSubmitting(false);
      }
    },
    [onClose, onOpenFallback, rawUrl, submitting],
  );

  if (!open) return null;

  return (
    <div
      data-testid="open-link-dialog-backdrop"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4"
      onClick={onClose}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Open link in Grid"
        data-testid="open-link-dialog"
        className="w-full max-w-md rounded-md border border-border bg-bg-primary p-4 shadow-2xl font-mono text-xs text-text-primary"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="mb-1 text-sm font-semibold text-text-primary">Open link in Grid</div>
        <p className="mb-3 text-[11px] text-text-secondary">
          Paste a canonical HTTPS Tab link (for example{" "}
          <code>https://host.tail1234.ts.net/tab_7kf3m9x2qp4d</code>) to open it directly in
          Grid without relying on an external browser route.
        </p>

        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3">
          <input
            ref={inputRef}
            type="text"
            value={rawUrl}
            onChange={(e) => {
              setRawUrl(e.target.value);
              if (error) setError(null);
            }}
            data-testid="open-link-input"
            aria-label="Grid Tab URL"
            placeholder="https://host.tail1234.ts.net/tab_..."
            autoComplete="off"
            spellCheck={false}
            className="w-full rounded border border-border bg-bg-inset px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
          />

          {error && (
            <div
              role="alert"
              data-testid="open-link-error"
              className="rounded border border-signal-red/50 bg-signal-red/10 px-2.5 py-1.5 text-[11px] text-signal-red"
            >
              {error}
            </div>
          )}

          <div className="flex items-center justify-end gap-2">
            <Control
              type="button"
              data-testid="open-link-cancel"
              onClick={onClose}
              variant="chip"
            >
              Cancel
            </Control>
            <Control
              type="submit"
              data-testid="open-link-submit"
              disabled={submitting || !rawUrl.trim()}
              variant="chip"
            >
              {submitting ? "Opening…" : "Open Link"}
            </Control>
          </div>
        </form>
      </div>
    </div>
  );
}
