import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ClientTabsProvider } from "@/contexts/client-tabs-context";
import { ToastProvider } from "@/components/toast";
import {
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import { subscribeWorkspaceLauncher } from "@/lib/workspace-launcher";
import { WelcomeTab, type WelcomeTabProps } from "./welcome-tab";

afterEach(() => {
  cleanup();
  delete window.gridShell;
  resetActiveHostConnectionForTest();
  vi.restoreAllMocks();
});

function makeOfflineConn(overrides: Partial<HostConnection> = {}): HostConnection {
  return {
    hostId: null,
    durableHostId: null,
    name: null,
    origin: "",
    wsOrigin: "",
    canonicalUrl: null,
    mode: "bundled",
    negotiatedApiVersion: null,
    health: null,
    status: "offline",
    error: null,
    errorCode: null,
    ...overrides,
  };
}

function renderWelcome(props: WelcomeTabProps = {}) {
  return render(
    <ToastProvider>
      <ClientTabsProvider>
        <WelcomeTab {...props} />
      </ClientTabsProvider>
    </ToastProvider>,
  );
}

describe("WelcomeTab", () => {
  describe("State A — Auto-starting local gridd", () => {
    it("shows non-blocking boot progress while auto-starting and transitions to diagnostics + Retry on failure", async () => {
      const start = vi.fn().mockResolvedValue({ ok: true });
      const onOpenSettings = vi.fn();
      let lifecycleCb: ((payload: unknown) => void) | null = null;

      window.gridShell = {
        version: "0.2.0",
        platform: "darwin",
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
              summary: "Grid server is stopped",
            },
          }),
          start,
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
            lifecycleCb = cb;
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

      renderWelcome({
        hostConn: makeOfflineConn(),
        connected: false,
        onOpenSettings,
      });

      const card = await screen.findByTestId("welcome-autostart-card");
      expect(screen.getByTestId("welcome-tab")).toHaveAttribute(
        "data-welcome-state",
        "autostart",
      );
      expect(card).toHaveAttribute("data-lifecycle-phase", "starting");
      expect(screen.getByTestId("welcome-autostart-title")).toHaveTextContent(
        "Starting Grid on this computer…",
      );
      // No Retry or error diagnostics while starting cleanly
      expect(screen.queryByTestId("welcome-autostart-retry")).toBeNull();
      expect(screen.queryByTestId("welcome-autostart-diagnostics")).toBeNull();
      // Settings remains immediately usable during boot
      fireEvent.click(screen.getByTestId("welcome-autostart-settings"));
      expect(onOpenSettings).toHaveBeenCalledWith("general");

      // Auto-start fails -> surfaces diagnostics + Retry
      act(() => {
        lifecycleCb?.({
          phase: "failed",
          autoStart: true,
          origin: "http://127.0.0.1:6133",
          classification: "store_incompatible",
          error: "Grid server cannot open its saved workspace",
          recoveryHint: "Move state.db to a backup folder",
          timestamp: 2000,
        });
      });

      await waitFor(() => {
        expect(card).toHaveAttribute("data-lifecycle-phase", "failed");
      });
      const diag = screen.getByTestId("welcome-autostart-diagnostics");
      expect(diag).toHaveTextContent("Grid server cannot open its saved workspace");
      expect(diag).toHaveTextContent("Move state.db to a backup folder");

      fireEvent.click(screen.getByTestId("welcome-autostart-retry"));
      await waitFor(() => {
        expect(start).toHaveBeenCalledTimes(1);
      });

      // User can switch straight to Connect a remote host card without waiting
      fireEvent.click(screen.getByTestId("welcome-autostart-remote"));
      expect(screen.getByTestId("welcome-tab")).toHaveAttribute(
        "data-welcome-state",
        "zero-hosts",
      );
      expect(screen.getByTestId("welcome-card-remote-host")).toBeInTheDocument();
    });
  });

  describe("State B — Zero hosts / client-only desktop", () => {
    it("renders two balanced cards with Start when installed & stopped, zero internal daemon jargon, and no Open link in Grid hero button", async () => {
      const start = vi.fn().mockResolvedValue({ ok: true });
      window.gridShell = {
        version: "0.2.0",
        platform: "darwin",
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
              summary: "idle: Grid server is stopped",
            },
          }),
          start,
          restart: vi.fn(),
          stop: vi.fn(),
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

      const { container } = renderWelcome({
        hostConn: makeOfflineConn(),
        connected: false,
      });

      expect(screen.getByTestId("welcome-tab")).toHaveAttribute(
        "data-welcome-state",
        "zero-hosts",
      );
      const thisComputer = screen.getByTestId("welcome-card-this-computer");
      const remoteHost = screen.getByTestId("welcome-card-remote-host");
      expect(thisComputer).toBeInTheDocument();
      expect(remoteHost).toBeInTheDocument();

      const startBtn = await screen.findByTestId("welcome-local-start");
      fireEvent.click(startBtn);
      await waitFor(() => {
        expect(start).toHaveBeenCalledTimes(1);
      });

      // Zero internal daemon jargon (`idle: Grid server is stopped`)
      expect(container.textContent).not.toMatch(/idle:\s*Grid server is stopped/i);
      expect(container.textContent).not.toMatch(/\bssh\b|\bxk\b/i);
      // Zero Open link in Grid hero button
      expect(screen.queryByRole("button", { name: /Open link in Grid/i })).toBeNull();
    });

    it("shows copyable shll install gridd when local gridd is absent", async () => {
      window.gridShell = {
        version: "0.2.0",
        platform: "darwin",
        localDaemon: {
          status: vi.fn().mockResolvedValue({ ok: true, status: { installed: false } }),
          start: vi.fn(),
          restart: vi.fn(),
          stop: vi.fn(),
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

      renderWelcome({ hostConn: makeOfflineConn(), connected: false });

      const notInstalled = await screen.findByTestId("welcome-local-not-installed");
      expect(notInstalled).toHaveTextContent("shll install gridd");
      expect(screen.getByTestId("welcome-install-gridd-command")).toHaveTextContent(
        "shll install gridd",
      );
      expect(screen.queryByTestId("welcome-local-start")).toBeNull();
    });

    it("supports Add existing host with bare *.ts.net normalization and Link new host single command", async () => {
      const addFn = vi.fn().mockResolvedValue({ ok: true });
      window.gridShell = {
        version: "0.2.0",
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

      const { container } = renderWelcome({
        hostConn: makeOfflineConn(),
        connected: false,
      });

      await screen.findByTestId("welcome-local-stop");

      fireEvent.click(screen.getByTestId("welcome-link-host-toggle"));
      expect(screen.getByTestId("welcome-link-host-command")).toHaveTextContent(
        "curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-macbook.tail1234.ts.net",
      );

      fireEvent.change(screen.getByLabelText("Host URL"), {
        target: { value: "grid-build.tail1234.ts.net" },
      });
      fireEvent.click(screen.getByTestId("welcome-add-host-submit"));
      await waitFor(() =>
        expect(addFn).toHaveBeenCalledWith({
          url: "https://grid-build.tail1234.ts.net",
          switchToHost: true,
        }),
      );

      expect(container.textContent).not.toMatch(/\bssh\b|\bxk\b/i);
    });

    it("surfaces retired SSH host migration notice with pre-fill and dismiss", async () => {
      const add = vi.fn().mockResolvedValue({ ok: true });
      const dismissRetiredSsh = vi.fn().mockResolvedValue({ ok: true });
      window.gridShell = {
        version: "0.2.0",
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

      renderWelcome({ hostConn: makeOfflineConn(), connected: false });

      expect(await screen.findByTestId("welcome-retired-ssh-notice")).toBeInTheDocument();
      fireEvent.click(screen.getByTestId("retired-ssh-add-ubuntu@gpu-vm"));
      expect((screen.getByLabelText("Host URL") as HTMLInputElement).value).toBe(
        "https://gpu-vm.tail1234.ts.net",
      );
      expect((screen.getByLabelText("Host name") as HTMLInputElement).value).toBe(
        "Prod GPU VM",
      );

      fireEvent.click(screen.getByTestId("welcome-add-host-submit"));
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
  });

  describe("State C — Connected host with 0 Pages (Get Started)", () => {
    it("renders all 4 action-oriented Get Started cards, essential shortcuts, and dispatches every action", () => {
      const onNewTerminal = vi.fn();
      const onOpenPlan = vi.fn();
      const onOpenSettings = vi.fn();
      const launcherSpy = vi.fn();
      const unsub = subscribeWorkspaceLauncher(launcherSpy);

      try {
        renderWelcome({
          hostConn: makeOfflineConn({
            hostId: "host_1",
            name: "aws-01",
            origin: "https://aws-01.example.org",
            status: "connected",
          }),
          connected: true,
          connectedHostName: "aws-01",
          onNewTerminal,
          onOpenPlan,
          onOpenSettings,
        });

        expect(screen.getByTestId("welcome-tab")).toHaveAttribute(
          "data-welcome-state",
          "connected",
        );
        expect(screen.getByTestId("welcome-get-started-title")).toHaveTextContent(
          "Get started",
        );
        expect(screen.getByTestId("welcome-connected-host-badge")).toHaveTextContent(
          "aws-01",
        );

        // Card 1: New Terminal or Agent
        const newTerm = screen.getByTestId("welcome-action-new-terminal");
        expect(newTerm).toHaveTextContent("New Terminal or Agent");
        fireEvent.click(newTerm);
        expect(onNewTerminal).toHaveBeenCalledTimes(1);

        // Card 2: Open a Repo (hop)
        const openRepo = screen.getByTestId("welcome-action-open-repo");
        expect(openRepo).toHaveTextContent("Open a Repo");
        expect(openRepo).toHaveTextContent("hop");
        fireEvent.click(openRepo);
        expect(launcherSpy).toHaveBeenCalledTimes(1);

        // Card 3: Open a Linear Plan
        const openPlan = screen.getByTestId("welcome-action-open-plan");
        expect(openPlan).toHaveTextContent("Open a Linear Plan");
        fireEvent.click(openPlan);
        expect(onOpenPlan).toHaveBeenCalledTimes(1);

        // Card 4: Link Another Machine
        const linkMachine = screen.getByTestId("welcome-action-link-machine");
        expect(linkMachine).toHaveTextContent("Link Another Machine");
        fireEvent.click(linkMachine);
        expect(onOpenSettings).toHaveBeenCalledWith("hosts/list/link");

        // Essential keyboard shortcuts section
        const shortcuts = screen.getByTestId("welcome-shortcuts-grid");
        expect(shortcuts).toHaveTextContent("Command Palette");
        expect(shortcuts).toHaveTextContent("New Terminal Tab");
        expect(shortcuts).toHaveTextContent("Settings");

        // Zero Open link in Grid hero button
        expect(screen.queryByRole("button", { name: /Open link in Grid/i })).toBeNull();
      } finally {
        unsub();
      }
    });
  });
});
