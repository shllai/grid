import { useEffect } from "react";

/**
 * Sets document.title based on route params and hostname.
 *
 * Dashboard: "Grid — {hostname}", or "Grid" if hostname is empty.
 * Terminal:  "{session}/{window} — {hostname}" or "{session}/{window}" if empty.
 * `override` (the popout window's tab/session/server title) wins outright when present.
 */
export function useBrowserTitle(
  sessionName: string | undefined,
  windowIndex: string | undefined,
  hostname: string,
  override?: string,
): void {
  useEffect(() => {
    if (override !== undefined) {
      document.title = override;
      return;
    }
    const suffix = hostname ? ` \u2014 ${hostname}` : "";
    if (sessionName && windowIndex) {
      document.title = `${sessionName}/${windowIndex}${suffix}`;
    } else {
      document.title = `Grid${suffix}`;
    }
  }, [sessionName, windowIndex, hostname, override]);
}
