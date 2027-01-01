import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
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

  it("shows retired SSH notice so former SSH users can add the HTTPS address and dismiss", async () => {
    const add = vi.fn().mockResolvedValue({
      ok: true,
      host: {
        id: "host_y8m4k2qx7n3p",
        hostId: "host_y8m4k2qx7n3p",
        verified: true,
        name: "Prod GPU VM",
        url: "https://gpu-vm.tail1234.ts.net",
        active: true,
      },
    });
    const dismissRetiredSsh = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          hosts: [],
          retiredSshHosts: [
            {
              name: "Prod GPU VM",
              target: "ubuntu@gpu-vm",
              suggestedUrl: "https://gpu-vm.tail1234.ts.net",
            },
          ],
        }),
        add,
        dismissRetiredSsh,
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

    // SSH tunnel tabs/forms are retired.
    expect(screen.queryByTestId("bundled-add-mode-ssh")).toBeNull();
    expect(await screen.findByTestId("bundled-retired-ssh-notice")).toBeInTheDocument();

    // Clicking "Add HTTPS address" pre-fills the URL and name in the Add Host form.
    fireEvent.click(screen.getByTestId("retired-ssh-add-ubuntu@gpu-vm"));
    expect((screen.getByLabelText("Host URL") as HTMLInputElement).value).toBe(
      "https://gpu-vm.tail1234.ts.net",
    );
    expect((screen.getByLabelText("Host name") as HTMLInputElement).value).toBe("Prod GPU VM");

    fireEvent.click(screen.getByTestId("bundled-add-direct-submit"));
    await waitFor(() => {
      expect(add).toHaveBeenCalledWith({
        url: "https://gpu-vm.tail1234.ts.net",
        name: "Prod GPU VM",
        switchToHost: true,
      });
    });

    fireEvent.click(screen.getByTestId("retired-ssh-dismiss-ubuntu@gpu-vm"));
    await waitFor(() => {
      expect(dismissRetiredSsh).toHaveBeenCalledWith("ubuntu@gpu-vm");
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

  it("stops on id_conflict and offers explicit Replace Host Identity and confirmed removal", async () => {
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
      <BundledHostStatus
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

    expect(screen.getByTestId("bundled-id-conflict-title")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("bundled-host-replace-identity"));
    await waitFor(() => {
      expect(replaceIdentity).toHaveBeenCalledWith("host_y8m4k2qx7n3p");
    });

    fireEvent.click(screen.getByTestId("bundled-host-remove-toggle"));
    fireEvent.click(screen.getByTestId("bundled-host-remove-confirm"));
    await waitFor(() => {
      expect(removeConfirmed).toHaveBeenCalledWith("host_y8m4k2qx7n3p");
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

  it("guides first launch with This computer above Other hosts, Link new host single command, bare *.ts.net add, and no SSH/xk copy", async () => {
    const addFn = vi.fn().mockResolvedValue({ ok: true });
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
            state: "running",
            version: "4.0.0",
            origin: "http://127.0.0.1:6133",
            hostname: "macbook",
            sessions: 0,
          },
          transportAvailable: true,
          tailscale: {
            state: "ready",
            enabled: true,
            canReachHosts: true,
            canReceiveLinks: true,
            canonicalUrl: "https://grid-macbook.tail1234.ts.net",
          },
        }),
        localEnable: vi.fn(),
        localRetry: vi.fn(),
      },
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: addFn,
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn().mockResolvedValue({ ok: false, error: "offline" }),
        check: vi.fn(),
      },
    };

    const { container } = render(
      <BundledHostStatus hostConn={makeConn({ hostId: null, origin: "", status: "offline" })} />,
    );

    const thisComputer = await screen.findByTestId("bundled-this-computer");
    const otherHosts = screen.getByTestId("bundled-other-hosts");
    expect(thisComputer.compareDocumentPosition(otherHosts) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Link new host shows single SHL-233 command using verified source.
    fireEvent.click(screen.getByTestId("bundled-link-host-toggle"));
    expect(screen.getByTestId("bundled-link-host-command")).toHaveTextContent(
      "curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-macbook.tail1234.ts.net",
    );

    // Add existing host normalizes bare *.ts.net to https://.
    fireEvent.change(screen.getByLabelText("Host URL"), {
      target: { value: "grid-build.tail1234.ts.net" },
    });
    fireEvent.click(screen.getByTestId("bundled-add-direct-submit"));
    await waitFor(() =>
      expect(addFn).toHaveBeenCalledWith({
        url: "https://grid-build.tail1234.ts.net",
        switchToHost: true,
      }),
    );

    // No SSH or xk copy on first launch.
    expect(container.textContent).not.toMatch(/\bssh\b|\bxk\b/i);
  });

  it("shows one local connectivity outage banner when local gridd is stopped on a tailnet host disconnect", async () => {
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
            { id: "host_vm1", name: "Build VM", url: "https://grid-build.tail1234.ts.net", active: true },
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
      <BundledHostStatus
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

  it("reflects live local daemon lifecycle events (starting -> failed with recovery hints)", async () => {
    const listenerHolder: { cb: ((payload: unknown) => void) | null } = { cb: null };
    (window as unknown as { gridShell?: unknown }).gridShell = {
      version: "0.2.0",
      platform: "linux",
      localDaemon: {
        status: vi.fn().mockResolvedValue({
          ok: true,
          status: {
            installed: true,
            mode: "supervised",
            state: "stopped",
            version: "0.2.0",
            origin: "http://127.0.0.1:6133",
            classification: "idle",
          },
        }),
        start: vi.fn(),
        restart: vi.fn(),
        stop: vi.fn(),
        lifecycle: vi.fn().mockResolvedValue({
          ok: true,
          lifecycle: {
            phase: "starting",
            autoStart: true,
            origin: "http://127.0.0.1:6133",
            timestamp: 1000,
          },
        }),
        onLifecycle: (cb: (payload: unknown) => void) => {
          listenerHolder.cb = cb;
          return () => {};
        },
      },
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn(),
      },
    };

    render(<BundledHostStatus hostConn={makeConn({ hostId: null, origin: "", status: "offline" })} />);

    const controls = await screen.findByTestId("bundled-local-server-controls");
    expect(controls).toHaveAttribute("data-lifecycle-phase", "starting");
    expect(await screen.findByTestId("bundled-local-starting-hint")).toHaveTextContent(
      "Starting local Grid server automatically…",
    );
    expect(screen.getByTestId("bundled-local-start")).toBeDisabled();

    listenerHolder.cb?.({
      phase: "failed",
      autoStart: true,
      origin: "http://127.0.0.1:6133",
      classification: "store_incompatible",
      error: "Grid server cannot open its saved workspace",
      recoveryHint: "Move state.db to a backup folder",
      timestamp: 2000,
    });

    await waitFor(() => {
      expect(controls).toHaveAttribute("data-lifecycle-phase", "failed");
    });
    const alert = controls.querySelector('[role="alert"]');
    expect(alert?.textContent).toContain("Grid server cannot open its saved workspace");
    expect(alert?.textContent).toContain("Move state.db to a backup folder");
  });

  it("never promotes Open link in Grid as a startup hero button while keeping File-menu prompt IPC wired", async () => {
    let openPromptCb: (() => void) | null = null;
    (window as { gridShell?: unknown }).gridShell = {
      version: "4.1.0",
      platform: "darwin",
      deeplink: {
        open: vi.fn(),
        onError: () => () => {},
        onPromptOpen: (cb: () => void) => {
          openPromptCb = cb;
          return () => {
            openPromptCb = null;
          };
        },
      },
    };

    render(
      <BundledHostStatus
        hostConn={makeConn({
          hostId: null,
          name: null,
          origin: "",
          status: "offline",
          error: null,
          errorCode: null,
        })}
      />,
    );

    expect(screen.queryByTestId("bundled-open-link-trigger")).toBeNull();
    expect(screen.queryByRole("button", { name: "Open link in Grid" })).toBeNull();

    // Desktop File menu IPC still opens OpenLinkDialog cleanly
    act(() => {
      openPromptCb?.();
    });
    expect(await screen.findByTestId("open-link-dialog")).toBeInTheDocument();
  });
});
