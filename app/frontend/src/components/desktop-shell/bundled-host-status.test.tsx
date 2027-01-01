import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { BundledHostStatus } from "./bundled-host-status";
import {
  clearAllHostAuthTokensForTest,
  getHostAuthToken,
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";

const originalFetch = globalThis.fetch;

afterEach(() => {
  cleanup();
  delete window.gridShell;
  globalThis.fetch = originalFetch;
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
    negotiatedApiVersion: 1,
    health: null,
    status: "disconnected",
    error: "Connection refused",
    errorCode: "ECONNREFUSED",
    ...overrides,
  };
}

describe("BundledHostStatus", () => {
  it("renders masked auth_required login recovery, submits token in memory, and clears input immediately", async () => {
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
        return new Response(JSON.stringify({ status: "ok", api: { current: 1, min: 1, max: 1 } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      const auth = new Headers(init?.headers).get("Authorization");
      if (auth === "Bearer my-secret-tok") {
        return new Response(JSON.stringify({ id: "host_1" }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "unauthorized" }), { status: 401 });
    }) as typeof fetch;

    render(<BundledHostStatus hostConn={makeConn({ status: "auth_required", error: "401" })} />);
    expect(screen.getByTestId("bundled-auth-title")).toBeInTheDocument();

    const input = screen.getByTestId("bundled-auth-token-input") as HTMLInputElement;
    expect(input.type).toBe("password");
    fireEvent.change(input, { target: { value: "my-secret-tok" } });
    fireEvent.submit(screen.getByTestId("bundled-auth-form"));

    await waitFor(() => {
      expect(getHostAuthToken("h1")).toBe("my-secret-tok");
    });
    expect(input.value).toBe("");
    expect(setAuthToken).toHaveBeenCalledWith("h1", "my-secret-tok");
  });

  it("supports SSH tunnel add form with prerequisites, test, and connect", async () => {
    const testSsh = vi.fn().mockResolvedValue({ ok: true, instanceName: "remote-box", latencyMs: 12 });
    const addSsh = vi.fn().mockResolvedValue({
      ok: true,
      host: { id: "h-ssh", name: "remote-box", url: "http://127.0.0.1:6133", active: true },
    });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        addSsh,
        updateSsh: vi.fn(),
        reconnectTunnel: vi.fn(),
        testSsh,
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
    };

    render(
      <BundledHostStatus
        hostConn={makeConn({ hostId: null, name: null, origin: "", status: "offline", error: null, errorCode: null })}
      />,
    );

    fireEvent.click(screen.getByTestId("bundled-add-mode-ssh"));
    expect(screen.getByTestId("bundled-ssh-prerequisites")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("SSH target"), { target: { value: "ubuntu@vm.internal" } });
    fireEvent.change(screen.getByLabelText("Remote port"), { target: { value: "6133" } });
    fireEvent.click(screen.getByTestId("bundled-test-ssh-btn"));

    await waitFor(() => {
      expect(screen.getByTestId("bundled-ssh-test-ok")).toHaveTextContent("remote-box");
    });
    expect(testSsh).toHaveBeenCalledWith({ target: "ubuntu@vm.internal", remotePort: 6133 });

    fireEvent.click(screen.getByTestId("bundled-add-ssh-submit"));
    await waitFor(() => {
      expect(addSsh).toHaveBeenCalledWith({
        sshTunnel: { target: "ubuntu@vm.internal", remotePort: 6133 },
        switchToHost: true,
      });
    });
  });

  it("renders supervised gridd local controls when installed and hides them cleanly when uninstalled", async () => {
    const ldStart = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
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
            classification: "server_down_engines_alive",
            summary: "gridd is down while 1 gmuxd engine remains alive",
          },
        }),
        start: ldStart,
        restart: vi.fn(),
        stop: vi.fn(),
      },
    };

    const { rerender } = render(
      <BundledHostStatus hostConn={makeConn({ origin: "http://127.0.0.1:6133", status: "disconnected" })} />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("bundled-local-server-controls")).toBeInTheDocument();
    });
    fireEvent.click(screen.getByTestId("bundled-local-start"));
    await waitFor(() => {
      expect(ldStart).toHaveBeenCalledTimes(1);
    });

    // Clean Mac without local install: no blocking local error, optional notice only.
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
      localDaemon: {
        status: vi.fn().mockResolvedValue({ ok: true, status: { installed: false } }),
        start: vi.fn(),
        restart: vi.fn(),
        stop: vi.fn(),
      },
    };
    rerender(
      <BundledHostStatus hostConn={makeConn({ hostId: "h2", origin: "http://127.0.0.1:6134", status: "disconnected" })} />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("bundled-local-not-installed")).toBeInTheDocument();
    });
    expect(screen.queryByTestId("bundled-local-server-controls")).toBeNull();
  });

  it("shows why the local store blocks gridd, once, before and after a failed Start", async () => {
    const summary = "Grid server cannot start: the saved workspace is from an older, incompatible Grid";
    const recoveryHint = "move /state/grid/state.db to a backup folder, then start again";
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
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
        start: vi.fn().mockResolvedValue({ ok: false, error: `${summary}\n${recoveryHint}` }),
        restart: vi.fn(),
        stop: vi.fn(),
      },
    };

    render(<BundledHostStatus hostConn={makeConn({ origin: "http://127.0.0.1:6133", status: "disconnected" })} />);
    const controls = await screen.findByTestId("bundled-local-server-controls");
    expect(controls).toHaveTextContent(summary);
    expect(controls).toHaveTextContent(recoveryHint);

    fireEvent.click(screen.getByTestId("bundled-local-start"));
    expect(await screen.findByRole("alert")).toHaveTextContent(summary);
    expect(controls.textContent?.split(summary)).toHaveLength(2);
    expect(controls.textContent?.split(recoveryHint)).toHaveLength(2);
  });

  it("allows confirmed host removal and reconnect tunnel on disconnected SSH hosts", async () => {
    const reconnectTunnel = vi.fn().mockResolvedValue({ ok: true });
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
        addSsh: vi.fn(),
        updateSsh: vi.fn(),
        reconnectTunnel,
        testSsh: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
    };

    render(
      <BundledHostStatus
        hostConn={makeConn({
          sshTunnel: { target: "ubuntu@vm", remotePort: 6133 },
          error: "Permission denied",
          errorCode: "auth_failed",
        })}
      />,
    );

    fireEvent.click(screen.getByTestId("bundled-host-reconnect-tunnel"));
    await waitFor(() => {
      expect(reconnectTunnel).toHaveBeenCalledWith("h1");
    });

    fireEvent.click(screen.getByTestId("bundled-host-remove-toggle"));
    fireEvent.click(screen.getByTestId("bundled-host-remove-confirm"));
    await waitFor(() => {
      expect(removeConfirmed).toHaveBeenCalledWith("h1");
    });
  });

  it("renders Restart and Stop Local Server controls when supervised gridd is running", async () => {
    const stop = vi.fn().mockResolvedValue({ ok: true });
    const restart = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
      localDaemon: {
        status: vi.fn().mockResolvedValue({
          ok: true,
          status: {
            installed: true,
            mode: "supervised",
            state: "running",
            version: "0.2.0",
            origin: "http://127.0.0.1:6133",
          },
        }),
        start: vi.fn(),
        restart,
        stop,
      },
    };

    render(<BundledHostStatus hostConn={makeConn({ origin: "http://127.0.0.1:6133", status: "disconnected" })} />);

    await waitFor(() => {
      expect(screen.getByTestId("bundled-local-stop")).toBeInTheDocument();
    });
    expect(screen.getByTestId("bundled-local-restart")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("bundled-local-stop"));
    await waitFor(() => {
      expect(stop).toHaveBeenCalledOnce();
    });
  });
});
