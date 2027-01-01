import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { OpenLinkDialog } from "./open-link-dialog";

describe("OpenLinkDialog (paste-to-open for canonical Tab links)", () => {
  afterEach(() => {
    cleanup();
    delete window.gridShell;
  });

  it("opens a registered canonical HTTPS Tab link via gridShell.deeplink.open and closes", async () => {
    const openFn = vi.fn().mockResolvedValue({
      ok: true,
      kind: "canonical_tab",
      hostId: "host_bbbbbbbbbbbb",
      route: "/tab_7kf3m9x2qp4d",
      tabId: "tab_7kf3m9x2qp4d",
      origin: "https://vm-b.tail1234.ts.net",
    });
    window.gridShell = {
      version: "1.0.0",
      platform: "linux",
      deeplink: { open: openFn },
    };

    const onClose = vi.fn();
    render(<OpenLinkDialog open onClose={onClose} />);

    const input = screen.getByTestId("open-link-input");
    fireEvent.change(input, {
      target: { value: "https://vm-b.tail1234.ts.net/tab_7kf3m9x2qp4d" },
    });
    fireEvent.click(screen.getByTestId("open-link-submit"));

    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
    expect(openFn).toHaveBeenCalledWith("https://vm-b.tail1234.ts.net/tab_7kf3m9x2qp4d");
  });

  it("surfaces unregistered origin error inline without closing or falling back", async () => {
    const openFn = vi.fn().mockResolvedValue({
      ok: false,
      reason: "unregistered_origin",
      origin: "https://unknown.tail1234.ts.net",
      message: "Unregistered Grid host origin: https://unknown.tail1234.ts.net",
    });
    window.gridShell = {
      version: "1.0.0",
      platform: "linux",
      deeplink: { open: openFn },
    };

    const onClose = vi.fn();
    render(<OpenLinkDialog open onClose={onClose} />);

    fireEvent.change(screen.getByTestId("open-link-input"), {
      target: { value: "https://unknown.tail1234.ts.net/tab_7kf3m9x2qp4d" },
    });
    fireEvent.click(screen.getByTestId("open-link-submit"));

    expect(await screen.findByTestId("open-link-error")).toHaveTextContent(
      "Unregistered Grid host origin: https://unknown.tail1234.ts.net",
    );
    expect(onClose).not.toHaveBeenCalled();
  });
});
