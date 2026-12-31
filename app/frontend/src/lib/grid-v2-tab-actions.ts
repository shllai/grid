import type { GridTerminalExportHandle } from "@/components/grid-terminal/grid-terminal";
import { copyToClipboard } from "@/lib/clipboard";
import type { GridV2TabAddressView } from "@/lib/grid-v2-view-adapters";

export interface GridV2ToastNotifier {
  addToast: (message: string, variant?: "error" | "info") => void;
}

export function copyGridV2TabId(
  tabId: string,
  toast: GridV2ToastNotifier | null | undefined,
): void {
  void copyToClipboard(tabId).then((ok) => {
    toast?.addToast(ok ? `Copied Tab ID: ${tabId}` : `Tab ID: ${tabId}`, "info");
  });
}

export function copyGridV2TabLink(
  address: GridV2TabAddressView | null | undefined,
  toast: GridV2ToastNotifier | null | undefined,
): void {
  if (!address?.canCopyLink || !address.canonicalUrl) {
    toast?.addToast(
      address?.linkUnavailableReason ?? "Canonical HTTPS origin unavailable",
      "info",
    );
    return;
  }
  const url = address.canonicalUrl;
  void copyToClipboard(url).then((ok) => {
    toast?.addToast(ok ? `Copied link: ${url}` : `Tab link: ${url}`, "info");
  });
}

export function triggerGridV2TabExport(
  handles: ReadonlyMap<string, GridTerminalExportHandle>,
  tabId: string,
  format: "txt" | "md",
  toast: GridV2ToastNotifier | null | undefined,
): void {
  const handle = handles.get(tabId);
  if (handle) {
    void handle.exportTranscript(format);
  } else {
    toast?.addToast(
      `Export (${format}) requires a live mounted terminal`,
      "info",
    );
  }
}
