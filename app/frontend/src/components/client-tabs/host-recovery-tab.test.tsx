import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  clearAllHostAuthTokensForTest,
  getHostAuthToken,
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import { HostRecoveryTab } from "./host-recovery-tab";

const originalFetch = globalThis.fetch;

afterEach(() => {
  cleanup();
  delete window.gridShell;
  globalThis.fetch = originalFetch;
  localStorage.clear();
  clearAllHostAuthTokensForTest();
  resetActiveHostConnectionForTest();
  vi.restoreAllMocks();
});

function makeConn(overrides: Partial<HostConnection> = {}): HostConnection {
  return {
    hostId: "h1",
    name: "vm-alpha",
    origin: "http://127.0.0.1:21001",
    wsOrigin: "ws://127.0.0.1:21001",
    mode: "bundled",
    negotiatedApiVersion: 2,
    health: null,
    status: "disconnected",
    error: "Connection refused",
    errorCode: "ECONNREFUSED",
    ...overrides,
  };
}

describe("HostRecoveryTab", () => {
  it("handles auth_required (401) with strictly in-memory bearer token submission and immediate input clear", async () => {
    const setAuthToken = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      host: { setAuthToken },
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
    };

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.endsWith("/api/health")) {
        return new Response(
          JSON.stringify({ status: "ok", api: { current: 2, min: 2, max: 2 } }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      const auth = new Headers(init?.headers).get("Authorization");
      if (auth === "Bearer my-secret-tok") {
        return new Response(JSON.stringify({ id: "host_1" }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "unauthorized" }), { status: 401 });
    }) as typeof fetch;

    render(
      <HostRecoveryTab hostConn={makeConn({ status: "auth_required", error: "401" })} />,
    );

    expect(screen.getByTestId("host-recovery-tab")).toHaveAttribute(
      "data-status",
      "auth_required",
    );
    expect(screen.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "auth_required",
    );

    const input = screen.getByTestId(
      "host-recovery-auth-token-input",
    ) as HTMLInputElement;
    expect(input.type).toBe("password");
    expect(input.autocomplete).toBe("off");

    fireEvent.change(input, { target: { value: "my-secret-tok" } });
    fireEvent.submit(screen.getByTestId("host-recovery-auth-form"));

    await waitFor(() => {
      expect(getHostAuthToken("h1")).toBe("my-secret-tok");
    });
    expect(input.value).toBe("");
    expect(setAuthToken).toHaveBeenCalledWith("h1", "my-secret-tok");
    expect(JSON.stringify(localStorage)).not.toContain("my-secret-tok");
  });

  it("stops on id_conflict and requires explicit Replace Host Identity confirmation or confirmed removal", async () => {
    const replaceIdentity = vi.fn().mockResolvedValue({
      ok: true,
      host: {
        id: "host_9876543210cd",
        hostId: "host_9876543210cd",
        verified: true,
        name: "Rebuilt",
        url: "https://vm.tail1234.ts.net",
        active: true,
      },
    });
    const removeConfirmed = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: vi.fn(),
        switch: vi.fn(),
        removeConfirmed,
      },
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        replaceIdentity,
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
    };

    render(
      <HostRecoveryTab
        hostConn={makeConn({
          hostId: "host_y8m4k2qx7n3p",
          expectedHostId: "host_y8m4k2qx7n3p",
          reportedHostId: "host_9876543210cd",
          origin: "https://vm.tail1234.ts.net",
          status: "id_conflict",
          error: "Host reported different identity",
          errorCode: "host_id_mismatch",
        })}
      />,
    );

    expect(screen.getByTestId("host-recovery-tab")).toHaveAttribute(
      "data-status",
      "id_conflict",
    );
    expect(screen.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "id_conflict",
    );
    expect(screen.getByTestId("host-recovery-code")).toHaveTextContent(
      "host_id_mismatch",
    );
    // Guard: replaceIdentity is never called automatically on mount
    expect(replaceIdentity).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("host-recovery-replace-identity"));
    await waitFor(() => {
      expect(replaceIdentity).toHaveBeenCalledWith("host_y8m4k2qx7n3p");
    });

    fireEvent.click(screen.getByTestId("host-recovery-remove-toggle"));
    fireEvent.click(screen.getByTestId("host-recovery-remove-confirm"));
    await waitFor(() => {
      expect(removeConfirmed).toHaveBeenCalledWith("host_y8m4k2qx7n3p");
    });
  });

  it("handles cert_error fail-closed with zero TLS bypass controls", () => {
    render(
      <HostRecoveryTab
        hostConn={makeConn({
          origin: "https://self-signed.example.org",
          status: "cert_error",
          error: "ERR_CERT_AUTHORITY_INVALID",
          errorCode: "ERR_CERT_AUTHORITY_INVALID",
        })}
      />,
    );

    const root = screen.getByTestId("host-recovery-tab");
    expect(root).toHaveAttribute("data-status", "cert_error");
    expect(screen.getByTestId("host-recovery-title")).toHaveTextContent(
      "TLS Certificate Error",
    );
    expect(root.textContent).toMatch(/cannot be bypassed/i);
    // Zero bypass / proceed-anyway / trust-certificate buttons or checkboxes
    expect(screen.queryByRole("checkbox")).toBeNull();
    expect(screen.queryByRole("button", { name: /bypass|ignore|proceed|trust/i })).toBeNull();
    expect(screen.getByTestId("host-recovery-retry")).toBeInTheDocument();
  });

  it("handles version_incompatible with clear API version upgrade guidance and Retry", () => {
    const onRetry = vi.fn();
    render(
      <HostRecoveryTab
        hostConn={makeConn({
          mode: "viewer",
          origin: "https://old-server.example.org",
          status: "version_incompatible",
          error: "Client supports API 2..2, server supports 99..99",
          errorCode: "incompatible_api_version",
        })}
        onRetry={onRetry}
      />,
    );

    expect(screen.getByTestId("host-recovery-tab")).toHaveAttribute(
      "data-status",
      "version_incompatible",
    );
    expect(screen.getByTestId("host-recovery-title")).toHaveTextContent(
      "Incompatible Server Version",
    );
    expect(screen.getByTestId("host-recovery-detail")).toHaveTextContent(
      "Client supports API 2..2",
    );
    fireEvent.click(screen.getByTestId("host-recovery-retry"));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("handles disconnected state with Edit URL, unresolvedTabId notice, local supervised gridd controls, and deduplicated store_incompatible diagnostics", async () => {
    const setUrl = vi.fn().mockResolvedValue({ ok: true, url: "http://127.0.0.1:6133" });
    const summary =
      "Grid server cannot start: the saved workspace is from an older, incompatible Grid";
    const recoveryHint =
      "move /state/grid/state.db to a backup folder, then start again";

    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        setUrl,
        probe: vi.fn(),
        check: vi.fn(),
      },
      localDaemon: {
        status: vi.fn().mockResolvedValue({
          ok: true,
          status: {
            installed: true,
            mode: "supervised",
            state: "stopped",
            version: "0.2.0",
            origin: "http://127.0.0.1:6133",
            classification: "store_incompatible",
            summary,
            recoveryHint,
          },
        }),
        start: vi
          .fn()
          .mockResolvedValue({ ok: false, error: `${summary}\n${recoveryHint}` }),
        restart: vi.fn(),
        stop: vi.fn(),
      },
    };

    render(
      <HostRecoveryTab
        hostConn={makeConn({
          origin: "http://127.0.0.1:6133",
          status: "disconnected",
        })}
        unresolvedTabId="tab_7kf3m9x2qp4d"
      />,
    );

    expect(screen.getByTestId("host-recovery-tab")).toHaveAttribute(
      "data-status",
      "disconnected",
    );
    expect(screen.getByTestId("host-recovery-title")).toHaveTextContent(
      "Can't reach vm-alpha",
    );
    expect(screen.getByTestId("host-recovery-unresolved-tab")).toHaveTextContent(
      "tab_7kf3m9x2qp4d",
    );

    const controls = await screen.findByTestId("host-recovery-local-server-controls");
    expect(controls).toHaveTextContent("store_incompatible");
    expect(controls).toHaveTextContent(summary);
    expect(controls).toHaveTextContent(recoveryHint);

    fireEvent.click(screen.getByTestId("host-recovery-local-start"));
    expect(await screen.findByRole("alert")).toHaveTextContent(summary);
    expect(controls.textContent?.split(summary)).toHaveLength(2);
    expect(controls.textContent?.split(recoveryHint)).toHaveLength(2);

    // Edit URL form
    fireEvent.click(screen.getByTestId("host-recovery-edit-toggle"));
    const editForm = screen.getByTestId("host-recovery-edit-form");
    fireEvent.submit(editForm);
    await waitFor(() => {
      expect(setUrl).toHaveBeenCalledWith("h1", "http://127.0.0.1:6133");
    });
  });

  it("shows consolidated local Tailscale outage banner when local gridd is stopped on a tailnet host disconnect", async () => {
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      tailscale: {
        expectRename: vi.fn(),
        localStatus: vi.fn().mockResolvedValue({
          ok: true,
          localDaemon: {
            installed: true,
            mode: "supervised",
            state: "stopped",
            version: "4.0.0",
            origin: "http://127.0.0.1:6133",
          },
          transportAvailable: false,
          tailscale: null,
        }),
        localEnable: vi.fn(),
        localRetry: vi.fn(),
      },
      hosts: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          hosts: [
            {
              id: "host_vm1",
              name: "Build VM",
              url: "https://grid-build.tail1234.ts.net",
              active: true,
            },
          ],
        }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
    };

    render(
      <HostRecoveryTab
        hostConn={makeConn({
          hostId: "host_vm1",
          name: "Build VM",
          origin: "https://grid-build.tail1234.ts.net",
          status: "disconnected",
          error: "transport_unavailable",
        })}
      />,
    );

    const banner = await screen.findByTestId("local-tailnet-outage-banner");
    expect(banner).toHaveAttribute("data-outage-kind", "local_gridd_stopped");
    expect(banner).toHaveTextContent("Local Grid service is stopped");
  });
});
