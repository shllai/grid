import { useLayoutEffect, useRef, useSyncExternalStore } from "react";
import { controlClass } from "@/components/control";
import { scopeAccentStyle } from "@/components/settings-scope-mark";
import { SettingsSurface } from "@/components/settings-surface";
import { useOptionalInstanceAccent } from "@/contexts/instance-accent-context";
import { useSettingsDialog } from "@/contexts/settings-dialog-context";
import { useFocusTrap } from "@/hooks/use-focus-trap";
import { useOccludes } from "@/hooks/use-occludes";
import { count as overlayCount, subscribe as subscribeOverlayPresence } from "@/lib/overlay-presence";
import { restoreWindowFocus } from "@/lib/sidebar-events";

export { SettingsSurface, SETTINGS_TAB_LABELS } from "@/components/settings-surface";

export function SettingsDialog() {
  const { isOpen, closeSettings } = useSettingsDialog();
  if (!isOpen) return null;
  return <SettingsDialogBody onClose={closeSettings} />;
}

/** Thin modal wrapper around the single shared `SettingsSurface`. */
function SettingsDialogBody({ onClose }: { onClose: () => void }) {
  const { address, arrival, quietAddress, cancelArrivalRef, openSettings } = useSettingsDialog();
  const stripeHex = useOptionalInstanceAccent()?.stripeHex ?? null;
  const overlayRef = useRef<HTMLDivElement>(null);
  const restoreFocusRef = useRef<HTMLElement | null>(null);
  const higherModalOpen = useSyncExternalStore(
    subscribeOverlayPresence,
    () => overlayCount("modal") > 1,
    () => false,
  );

  useOccludes("modal", true);
  useFocusTrap(overlayRef, !higherModalOpen, onClose);

  useLayoutEffect(() => {
    const active = document.activeElement;
    if (active instanceof HTMLElement && !overlayRef.current?.contains(active)) {
      restoreFocusRef.current = active;
    }
    return () => {
      const origin = restoreFocusRef.current;
      if (origin?.isConnected && origin !== document.body) {
        origin.focus();
        if (document.activeElement === origin) return;
      }
      requestAnimationFrame(() => {
        if (document.activeElement === document.body) restoreWindowFocus();
      });
    };
  }, []);

  return (
    <div
      ref={overlayRef}
      role="dialog"
      aria-modal="true"
      aria-labelledby="settings-title"
      style={scopeAccentStyle(stripeHex)}
      className="rk-settings-overlay absolute inset-0 z-30 flex flex-col bg-bg-primary text-[11px]"
    >
      <div className="flex shrink-0 items-center border-b border-border px-3 py-2.5">
        <h2 id="settings-title" className="text-xs font-medium">Settings</h2>
        <button
          type="button"
          aria-label="Close settings"
          onClick={onClose}
          className={`ml-auto ${controlClass({ variant: "icon" })}`}
        >
          ✕
        </button>
      </div>
      <SettingsSurface
        mode="dialog"
        address={address}
        onNavigateAddress={openSettings}
        arrival={arrival}
        quietAddress={quietAddress}
        cancelArrivalRef={cancelArrivalRef}
      />
    </div>
  );
}
