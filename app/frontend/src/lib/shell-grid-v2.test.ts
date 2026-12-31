import { afterEach, describe, expect, it, vi } from "vitest";
import {
  canShellGridV2,
  reportShellGridV2State,
  reportShellGridV2TabAddress,
} from "./shell-grid-v2";

describe("shell-grid-v2 renderer bridge wrapper", () => {
  afterEach(() => {
    delete window.gridShell;
  });

  it("degrades safely when window.gridShell.gridV2 is absent", async () => {
    expect(canShellGridV2()).toBe(false);
    expect(
      await reportShellGridV2State({
        selection: {
          selected_page_id: "pg_3mx8k4qp9w2d",
          focused_tab_id: "tab_7kf3m9x2qp4d",
          visible_tab_ids: ["tab_7kf3m9x2qp4d"],
        },
      }),
    ).toBe(false);
    expect(await reportShellGridV2TabAddress({ tabId: "tab_7kf3m9x2qp4d" })).toBe(false);
  });

  it("sanitizes internal pane_ IDs out of IPC state reports and validates Tab addresses", async () => {
    const setState = vi.fn().mockResolvedValue({ ok: true });
    const setTabAddress = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "4.1.0",
      platform: "linux",
      gridV2: { setState, setTabAddress },
    };

    expect(canShellGridV2()).toBe(true);

    const ok = await reportShellGridV2State({
      hostId: "desktop-host-a",
      durableHostId: "host_y8m4k2qx7n3p",
      canonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
      selection: {
        selected_page_id: "pg_3mx8k4qp9w2d",
        focused_tab_id: "tab_7kf3m9x2qp4d",
        visible_tab_ids: [
          "tab_7kf3m9x2qp4d",
          "pane_01JXYZ00000000000000000001",
          "tab_8cj5t3b7hm2e",
        ],
      },
      activeWorkTabCount: 1,
    });
    expect(ok).toBe(true);
    expect(setState).toHaveBeenCalledWith({
      hostId: "desktop-host-a",
      durableHostId: "host_y8m4k2qx7n3p",
      canonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
      selectedPageId: "pg_3mx8k4qp9w2d",
      focusedTabId: "tab_7kf3m9x2qp4d",
      visibleTabIds: ["tab_7kf3m9x2qp4d", "tab_8cj5t3b7hm2e"],
      activeWorkTabCount: 1,
    });

    // Rejects pane_ as tabId
    expect(
      await reportShellGridV2TabAddress({ tabId: "pane_01JXYZ00000000000000000001" }),
    ).toBe(false);
    expect(setTabAddress).not.toHaveBeenCalled();

    // Canonical URL present
    expect(
      await reportShellGridV2TabAddress({
        hostId: "desktop-host-a",
        tabId: "tab_7kf3m9x2qp4d",
        canonicalUrl: "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      }),
    ).toBe(true);
    expect(setTabAddress).toHaveBeenLastCalledWith({
      hostId: "desktop-host-a",
      tabId: "tab_7kf3m9x2qp4d",
      canonicalUrl: "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      displayAddress: "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    });

    // Without origin -> bare Tab ID fallback
    expect(
      await reportShellGridV2TabAddress({
        hostId: "desktop-host-b",
        tabId: "tab_7kf3m9x2qp4d",
      }),
    ).toBe(true);
    expect(setTabAddress).toHaveBeenLastCalledWith({
      hostId: "desktop-host-b",
      tabId: "tab_7kf3m9x2qp4d",
      displayAddress: "tab_7kf3m9x2qp4d",
    });
  });
});
