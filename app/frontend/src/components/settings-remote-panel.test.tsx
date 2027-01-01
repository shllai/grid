import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, render, screen, cleanup, fireEvent, waitFor, within } from "@testing-library/react";
import { ThemeProvider } from "@/contexts/theme-context";
import { ToastProvider } from "@/components/toast";
import { SettingsScopeProvider } from "@/components/settings-scope-mark";
import { TipGroup } from "@/components/tip";
import { StandaloneSessionContextProvider } from "@/contexts/session-context";
import { InstanceAccentValueProvider, type InstanceAccent } from "@/contexts/instance-accent-context";
import { InstanceNameValueProvider, type InstanceName } from "@/contexts/instance-name-context";
import { SETTINGS_PLACES, type SettingsAddress } from "@/lib/settings-address";
import { narrowTailscaleSignal, type TailscaleSignal } from "@/lib/tailscale-signal";
import type { ShellServer } from "@/lib/shell";
import { stubMatchMedia } from "@/test-utils/match-media";
import type { RemoteRegistrySlice } from "./settings-remote-this-host";
import { formatLinkPeerTarget } from "./settings-remote-other-hosts";
import { SettingsRemotePanel } from "./settings-remote-panel";

vi.mock("@/api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/client")>();
  return {
    ...actual,
    getTailscaleStatus: vi.fn(),
    postTailscaleLogout: vi.fn(),
    postTailscaleRename: vi.fn(),
    postTailscaleRetry: vi.fn(),
    getHosts: vi.fn(),
    addHost: vi.fn(),
    removeHost: vi.fn(),
    checkHosts: vi.fn(),
    updateHostUrl: vi.fn(),
    probeRemoteHealth: vi.fn(),
    getLinearAuthStatus: vi.fn(),
  };
});

import {
  addHost,
  checkHosts,
  getHosts,
  getLinearAuthStatus,
  getTailscaleStatus,
  postTailscaleLogout,
  postTailscaleRename,
  postTailscaleRetry,
  probeRemoteHealth,
  removeHost,
  updateHostUrl,
} from "@/api/client";

vi.mock("@/lib/clipboard", () => ({
  copyToClipboard: vi.fn().mockResolvedValue(true),
}));
import { copyToClipboard } from "@/lib/clipboard";

function makeRegistry(
  initial: Record<string, unknown> = {},
  commitImpl?: (key: string, value: string | boolean | null) => Promise<void>,
): RemoteRegistrySlice & { values: Record<string, unknown> } {
  const values: Record<string, unknown> = {
    "tailscale.enabled": false,
    "tailscale.hostname": "",
    "tailscale.allow_tailnet_members": false,
    "tailscale.control_url": "",
    ...initial,
  };
  return {
    values,
    entries: Object.entries(values).map(([key, value]) => ({
      key,
      kind: typeof value === "boolean" ? "bool" : "string",
      default: typeof value === "boolean" ? "false" : "",
      description: "",
      category: "connectivity",
      ui: true,
      live: true,
      value,
    })),
    settingValue: (key) => values[key] ?? null,
    commitSetting: vi.fn(async (key, value) => {
      if (commitImpl) await commitImpl(key, value);
      values[key] = value;
    }),
    syncEntryValue: vi.fn((key, value) => {
      values[key] = value;
    }),
  };
}

function makeStatus(overrides: Partial<TailscaleSignal> = {}): TailscaleSignal {
  return narrowTailscaleSignal({
    state: "off",
    enabled: false,
    desiredHostname: "hk-loom",
    allowTailnetMembers: false,
    ...overrides,
  });
}

const DEFAULT_ACCENT: InstanceAccent = {
  color: null,
  isExplicit: false,
  stripeHex: null,
  washHex: null,
  titlebarHex: null,
  setColor: vi.fn(),
};

function renderPanel({
  surface = "browser",
  hostName = "loom",
  tailscale = null,
  hostsGen = 0,
  registry = makeRegistry(),
  address,
  arrival,
  instanceName,
  instanceAccent = DEFAULT_ACCENT,
}: {
  surface?: "browser" | "shell";
  hostName?: string;
  tailscale?: TailscaleSignal | null;
  hostsGen?: number;
  registry?: RemoteRegistrySlice;
  address?: SettingsAddress;
  arrival?: number;
  instanceName?: InstanceName;
  instanceAccent?: InstanceAccent;
} = {}) {
  let content = <SettingsRemotePanel registry={registry} address={address} arrival={arrival} />;
  content = <InstanceAccentValueProvider value={instanceAccent}>{content}</InstanceAccentValueProvider>;
  if (instanceName) {
    content = <InstanceNameValueProvider value={instanceName}>{content}</InstanceNameValueProvider>;
  }
  return render(
    <ThemeProvider>
      <ToastProvider>
        <TipGroup>
          <StandaloneSessionContextProvider value={{}} tailscale={tailscale} hostsGen={hostsGen}>
            <SettingsScopeProvider surface={surface} hostName={hostName} appAvailable={surface === "shell"}>
              {content}
            </SettingsScopeProvider>
          </StandaloneSessionContextProvider>
        </TipGroup>
      </ToastProvider>
    </ThemeProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  stubMatchMedia();
  localStorage.clear();
  delete window.gridShell;
  vi.mocked(getTailscaleStatus).mockResolvedValue(makeStatus());
  vi.mocked(getLinearAuthStatus).mockResolvedValue({
    configured: false,
    oauth_client_id_configured: true,
    accounts: [],
  });
  vi.mocked(getHosts).mockResolvedValue({ self: { hostname: "loom", os: "linux" }, hosts: [] });
  vi.mocked(checkHosts).mockResolvedValue({ results: [] });
  vi.mocked(postTailscaleRename).mockResolvedValue(makeStatus({ desiredHostname: "hk-custom" }));
  vi.mocked(postTailscaleLogout).mockResolvedValue(makeStatus({ state: "off", enabled: false }));
  vi.mocked(postTailscaleRetry).mockResolvedValue(makeStatus({ state: "starting", enabled: true }));
  vi.mocked(addHost).mockResolvedValue({
    host: { name: "box2", url: "https://hk-box2.tail1234.ts.net", transport: "tailnet" },
    probed: true,
    existing: false,
  });
  vi.mocked(removeHost).mockResolvedValue({ removed: true, name: "box2" });
  vi.mocked(updateHostUrl).mockResolvedValue({
    host: {
      name: "box2",
      url: "https://hk-box2-new.tail1234.ts.net",
      canonicalUrl: "https://hk-box2-new.tail1234.ts.net",
      transport: "tailnet",
    },
  });
  vi.mocked(probeRemoteHealth).mockResolvedValue({
    status: "ok",
    hostname: "box2",
    instanceName: "Box Two",
    instanceColor: "teal-2",
    version: "3.26.0",
    os: "linux",
  });
});

afterEach(() => {
  vi.useRealTimers();
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
  delete window.gridShell;
});

describe("SettingsRemotePanel — Section 1 (This host)", () => {
  it("seeds once from GET /api/tailscale/status when useTailscale() is null", async () => {
    vi.mocked(getTailscaleStatus).mockResolvedValueOnce(
      makeStatus({
        state: "ready",
        enabled: true,
        fqdn: "hk-loom.tail1234.ts.net",
        canonicalUrl: "https://hk-loom.tail1234.ts.net",
      }),
    );

    renderPanel({ tailscale: null });
    await waitFor(() => expect(getTailscaleStatus).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId("remote-canonical-url")).toHaveTextContent("https://hk-loom.tail1234.ts.net");
  });

  it("renders all 8 TailscaleState variants and keeps Canonical URL cert-gated", () => {
    const states: Array<{ state: TailscaleSignal["state"]; assert: () => void; extra?: Partial<TailscaleSignal> }> = [
      {
        state: "off",
        assert: () => {
          expect(screen.queryByTestId("tailscale-progress-strip")).not.toBeInTheDocument();
          expect(screen.queryByTestId("remote-canonical-url")).not.toBeInTheDocument();
          expect(screen.getByTestId("tailscale-off-hint")).toBeInTheDocument();
          expect(screen.queryByRole("group", { name: "Access control" })).not.toBeInTheDocument();
          expect(screen.queryByRole("button", { name: /Advanced Tailscale/ })).not.toBeInTheDocument();
        },
      },
      {
        state: "starting",
        extra: { enabled: true },
        assert: () => {
          expect(screen.getByTestId("tailscale-progress-strip")).toHaveAttribute("data-state", "starting");
          expect(screen.queryByTestId("remote-canonical-url")).not.toBeInTheDocument();
        },
      },
      {
        state: "needs_login",
        extra: { enabled: true, authUrl: "https://login.tailscale.com/a/abc123" },
        assert: () => {
          const link = screen.getByRole("link", { name: /Sign in to Tailscale/ });
          expect(link).toHaveAttribute("href", "https://login.tailscale.com/a/abc123");
          expect(link).toHaveAttribute("rel", "noopener noreferrer");
          expect(screen.getByRole("button", { name: "Copy sign-in URL" })).toBeInTheDocument();
        },
      },
      {
        state: "needs_approval",
        extra: { enabled: true },
        assert: () => {
          expect(screen.getByTestId("tailscale-approval-card")).toBeInTheDocument();
          expect(screen.getByRole("link", { name: /Open admin machines/ })).toHaveAttribute(
            "href",
            "https://login.tailscale.com/admin/machines",
          );
        },
      },
      {
        state: "tailnet_lock",
        extra: { enabled: true, lockCommand: "tailscale lock sign nodekey:abc", hint: "Run on a signing node" },
        assert: () => {
          expect(screen.getByTestId("tailscale-lock-command")).toHaveTextContent("tailscale lock sign nodekey:abc");
          expect(screen.getByText("Run on a signing node")).toBeInTheDocument();
        },
      },
      {
        state: "waiting_cert",
        extra: { enabled: true, canReachHosts: true, canReceiveLinks: false, fqdn: "grid-loom.tail1234.ts.net", canonicalUrl: "" },
        assert: () => {
          expect(screen.getByTestId("tailscale-waiting-cert-note")).toHaveTextContent(
            "Provisioning HTTPS certificate…",
          );
          expect(screen.getByTestId("capability-reach-hosts")).toHaveTextContent("Ready");
          expect(screen.getByTestId("capability-receive-links")).toHaveTextContent("Waiting for HTTPS cert");
          expect(screen.queryByTestId("remote-canonical-url")).not.toBeInTheDocument();
          expect(screen.queryByTestId("remote-mcp-endpoint")).not.toBeInTheDocument();
        },
      },
      {
        state: "ready",
        extra: {
          enabled: true,
          fqdn: "hk-loom.tail1234.ts.net",
          canonicalUrl: "https://hk-loom.tail1234.ts.net",
          account: "alice@example.com",
          tailnet: "tail1234.ts.net",
        },
        assert: () => {
          const strip = screen.getByTestId("tailscale-progress-strip");
          expect(within(strip).getByTestId("remote-canonical-url")).toHaveTextContent(
            "https://hk-loom.tail1234.ts.net",
          );
          expect(screen.queryByTestId("remote-mcp-endpoint")).not.toBeInTheDocument();
          expect(screen.getAllByText("MCP endpoint")).toHaveLength(1);
          expect(screen.getByTestId("settings-mcp-endpoint")).toHaveTextContent(
            "https://hk-loom.tail1234.ts.net/mcp",
          );
          expect(screen.getByText("alice@example.com · tail1234.ts.net")).toBeInTheDocument();
        },
      },
      {
        state: "error",
        extra: {
          enabled: true,
          error: "HTTPS certificates disabled on tailnet",
          hint: "Enable MagicDNS and HTTPS certificates",
          docsUrl: "https://tailscale.com/kb/1153/enabling-https",
        },
        assert: () => {
          const card = screen.getByTestId("tailscale-error-card");
          expect(card).toHaveTextContent("HTTPS certificates disabled on tailnet");
          expect(card).toHaveTextContent("Enable MagicDNS and HTTPS certificates");
          expect(within(card).getByRole("link", { name: /Open docs/ })).toHaveAttribute(
            "href",
            "https://tailscale.com/kb/1153/enabling-https",
          );
          expect(within(card).getByRole("button", { name: "Retry" })).toBeInTheDocument();
        },
      },
    ];

    for (const item of states) {
      const registry = makeRegistry({ "tailscale.enabled": item.extra?.enabled ?? false });
      renderPanel({ tailscale: makeStatus({ state: item.state, ...item.extra }), registry });
      item.assert();
      cleanup();
    }
  });

  it("distinguishes outbound connectivity from callback readiness in This computer diagnostics", () => {
    renderPanel({
      tailscale: makeStatus({
        state: "waiting_cert",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: false,
        fqdn: "grid-loom.tail1234.ts.net",
        canonicalUrl: "",
      }),
    });
    expect(screen.getByTestId("capability-reach-hosts")).toHaveTextContent("Can reach other hosts");
    expect(screen.getByTestId("capability-reach-hosts")).toHaveTextContent("Ready");
    expect(screen.getByTestId("capability-receive-links")).toHaveTextContent("This computer can receive links");
    expect(screen.getByTestId("capability-receive-links")).toHaveTextContent("Waiting for HTTPS cert");
  });

  it("moves Tailnet node name into Advanced Tailscale with explicit Change confirmation, blur-does-not-commit, hk- prefix warning, and Desktop Shell handoff", async () => {
    vi.mocked(postTailscaleRename)
      .mockRejectedValueOnce(new Error("invalid DNS label"))
      .mockResolvedValueOnce(
        makeStatus({
          state: "ready",
          enabled: true,
          desiredHostname: "hk-custom",
          assignedHostname: "hk-custom-1",
          hostnameSuffixed: true,
          fqdn: "hk-custom-1.tail1234.ts.net",
          tailnet: "tail1234.ts.net",
          canonicalUrl: "https://hk-custom-1.tail1234.ts.net",
        }),
      );

    const registry = makeRegistry({ "tailscale.enabled": true });
    renderPanel({
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        desiredHostname: "hk-loom",
        assignedHostname: "hk-loom-1",
        hostnameSuffixed: true,
        fqdn: "hk-loom-1.tail1234.ts.net",
        tailnet: "tail1234.ts.net",
        canonicalUrl: "https://hk-loom-1.tail1234.ts.net",
      }),
      registry,
    });

    // Strip shows concise collision notice; Advanced Tailscale starts collapsed with node summary.
    expect(screen.getByTestId("tailscale-strip-suffixed")).toHaveTextContent("hk-loom-1");
    expect(screen.queryByTestId("tailscale-active-node-name")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Advanced Tailscale/ }));
    expect(screen.getByTestId("tailscale-active-node-name")).toHaveTextContent("hk-loom-1");
    expect(screen.getByTestId("tailscale-hostname-suffixed")).toHaveTextContent("hk-loom-1");

    fireEvent.click(screen.getByRole("button", { name: "Change…" }));
    const input = screen.getByLabelText("Tailnet node name");
    expect(input).toHaveValue("hk-loom");
    expect(screen.getByRole("button", { name: "Rename & reconnect" })).toBeDisabled();

    // Non-hk- draft shows collision warning and blur MUST NOT commit.
    fireEvent.change(input, { target: { value: "aws-02" } });
    expect(screen.getByTestId("tailscale-prefix-warning")).toHaveTextContent("aws-02-1");
    fireEvent.blur(input);
    expect(postTailscaleRename).not.toHaveBeenCalled();

    // Escape cancels inline edit panel cleanly.
    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByTestId("tailscale-rename-panel")).not.toBeInTheDocument();
    expect(postTailscaleRename).not.toHaveBeenCalled();

    // Re-open, submit invalid label -> shows error inline.
    fireEvent.click(screen.getByRole("button", { name: "Change…" }));
    const retryInput = screen.getByLabelText("Tailnet node name");
    fireEvent.change(retryInput, { target: { value: "Bad_Host" } });
    fireEvent.click(screen.getByRole("button", { name: "Rename & reconnect" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("invalid DNS label");
    expect(retryInput).toHaveValue("Bad_Host");

    // Submit valid hk- name -> calls postTailscaleRename and syncs registry.
    fireEvent.change(retryInput, { target: { value: "hk-custom" } });
    fireEvent.click(screen.getByRole("button", { name: "Rename & reconnect" }));
    await waitFor(() => expect(postTailscaleRename).toHaveBeenLastCalledWith("hk-custom"));
    expect(registry.syncEntryValue).toHaveBeenCalledWith("tailscale.hostname", "hk-custom");
  });

  it("calls expectShellTailscaleRename before postTailscaleRename when renaming in Desktop Shell", async () => {
    const callOrder: string[] = [];
    const expectRename = vi.fn().mockImplementation(async () => {
      callOrder.push("expectRename");
      return { ok: true };
    });
    vi.mocked(postTailscaleRename).mockImplementationOnce(async (hostname) => {
      callOrder.push("postTailscaleRename");
      return makeStatus({
        state: "waiting_cert",
        enabled: true,
        desiredHostname: hostname ?? "hk-build-02",
        tailnet: "bat-ordinal.ts.net",
      });
    });

    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: async () => ({
          ok: true,
          servers: [
            {
              id: "remote-self",
              name: "aws-02",
              url: "https://hk-aws-02.bat-ordinal.ts.net",
              active: true,
              current: true,
            },
          ],
        }),
        onChanged: () => () => {},
      },
      tailscale: { expectRename },
    };

    const registry = makeRegistry({ "tailscale.enabled": true });
    renderPanel({
      surface: "shell",
      hostName: "aws-02",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        desiredHostname: "hk-aws-02",
        assignedHostname: "hk-aws-02",
        fqdn: "hk-aws-02.bat-ordinal.ts.net",
        tailnet: "bat-ordinal.ts.net",
        canonicalUrl: "https://hk-aws-02.bat-ordinal.ts.net",
      }),
      registry,
    });

    fireEvent.click(screen.getByRole("button", { name: /Advanced Tailscale/ }));
    fireEvent.click(screen.getByRole("button", { name: "Change…" }));
    fireEvent.change(screen.getByLabelText("Tailnet node name"), { target: { value: "hk-build-02" } });
    fireEvent.click(screen.getByRole("button", { name: "Rename & reconnect" }));

    await waitFor(() => expect(postTailscaleRename).toHaveBeenCalledWith("hk-build-02"));
    expect(expectRename).toHaveBeenCalledWith("https://hk-build-02.bat-ordinal.ts.net");
    expect(callOrder).toEqual(["expectRename", "postTailscaleRename"]);
  });

  it("skips expectShellTailscaleRename when clearing a custom hostname or when target matches assigned/desired hostname", async () => {
    const expectRename = vi.fn().mockResolvedValue({ ok: true });
    vi.mocked(postTailscaleRename).mockResolvedValueOnce(
      makeStatus({
        state: "waiting_cert",
        enabled: true,
        desiredHostname: "hk-aws-02",
        tailnet: "bat-ordinal.ts.net",
      }),
    );

    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: async () => ({
          ok: true,
          servers: [
            {
              id: "remote-self",
              name: "aws-02",
              url: "https://hk-custom.bat-ordinal.ts.net",
              active: true,
              current: true,
            },
          ],
        }),
        onChanged: () => () => {},
      },
      tailscale: { expectRename },
    };

    const registry = makeRegistry({
      "tailscale.enabled": true,
      "tailscale.hostname": "hk-custom",
    });
    renderPanel({
      surface: "shell",
      hostName: "aws-02",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        desiredHostname: "hk-custom",
        assignedHostname: "hk-custom",
        fqdn: "hk-custom.bat-ordinal.ts.net",
        tailnet: "bat-ordinal.ts.net",
        canonicalUrl: "https://hk-custom.bat-ordinal.ts.net",
      }),
      registry,
    });

    fireEvent.click(screen.getByRole("button", { name: /Advanced Tailscale/ }));
    fireEvent.click(screen.getByRole("button", { name: "Change…" }));
    fireEvent.change(screen.getByLabelText("Tailnet node name"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Rename & reconnect" }));

    await waitFor(() => expect(postTailscaleRename).toHaveBeenCalledWith(null));
    expect(expectRename).not.toHaveBeenCalled();
  });

  it("retries failed Tailscale state and handles access control + collapsed Advanced + confirmed Sign out", async () => {
    const registry = makeRegistry({ "tailscale.enabled": true, "tailscale.control_url": "" });
    renderPanel({
      tailscale: makeStatus({
        state: "error",
        enabled: true,
        account: "alice@example.com",
        tagged: true,
        error: "transient failure",
      }),
      registry,
    });

    expect(
      screen.getByText("This node is tagged — Tailscale ACLs govern access regardless of this setting."),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Tailnet ACLs" }));
    await waitFor(() =>
      expect(registry.commitSetting).toHaveBeenCalledWith("tailscale.allow_tailnet_members", true),
    );

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(postTailscaleRetry).toHaveBeenCalledTimes(1));

    // Advanced disclosure is collapsed by default.
    expect(screen.queryByLabelText("Control server URL")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Advanced/ }));

    const controlInput = screen.getByLabelText("Control server URL");
    // Expanded Advanced rows are siblings, never nested inside another ScopeRow.
    expect(controlInput.closest("[data-setting-scope]")?.parentElement?.closest("[data-setting-scope]")).toBeNull();
    fireEvent.change(controlInput, { target: { value: "https://hs.example.com" } });
    fireEvent.keyDown(controlInput, { key: "Enter" });
    await waitFor(() =>
      expect(registry.commitSetting).toHaveBeenCalledWith("tailscale.control_url", "https://hs.example.com"),
    );

    // Sign out requires inline confirmation.
    fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
    expect(postTailscaleLogout).not.toHaveBeenCalled();
    expect(screen.getByText("Sign out and clear node keys?")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Confirm sign out" }));
    await waitFor(() => expect(postTailscaleLogout).toHaveBeenCalledTimes(1));
    expect(registry.syncEntryValue).toHaveBeenCalledWith("tailscale.enabled", false);
  });

  it("never renders unsafe javascript: authUrl in needs_login while still explaining login + cert readiness", () => {
    renderPanel({
      tailscale: makeStatus({
        state: "needs_login",
        enabled: true,
        authUrl: "javascript:alert(1)",
      }),
    });
    const card = screen.getByTestId("tailscale-login-card");
    expect(within(card).queryByRole("link")).not.toBeInTheDocument();
    expect(card).toHaveTextContent("Signing in alone does not make an HTTPS endpoint ready");
    const thisHostRegion = screen.getByRole("region", { name: /^This computer/ });
    for (const row of thisHostRegion.querySelectorAll("[data-setting-scope]")) {
      expect(row.textContent?.trim() ?? "").not.toBe("");
    }
  });

  it("renders Owner only and Tailnet ACLs copy for untagged hosts in both states", () => {
    const ownerOnlyRegistry = makeRegistry({
      "tailscale.enabled": true,
      "tailscale.allow_tailnet_members": false,
    });
    const { rerender } = renderPanel({
      tailscale: makeStatus({ state: "ready", enabled: true, tagged: false, allowTailnetMembers: false }),
      registry: ownerOnlyRegistry,
    });
    expect(screen.getByRole("button", { name: "Owner only" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Tailnet ACLs" })).toHaveAttribute("aria-pressed", "false");
    expect(
      screen.getByText(
        "Only untagged devices signed in to your Tailscale account can connect. Your own tagged devices require Tailnet ACLs here or tagging this host in Tailscale.",
      ),
    ).toBeInTheDocument();

    const aclRegistry = makeRegistry({
      "tailscale.enabled": true,
      "tailscale.allow_tailnet_members": true,
    });
    rerender(
      <ThemeProvider>
        <ToastProvider>
          <TipGroup>
            <StandaloneSessionContextProvider
              value={{}}
              tailscale={makeStatus({ state: "ready", enabled: true, tagged: false, allowTailnetMembers: true })}
            >
              <SettingsScopeProvider surface="browser" hostName="loom" appAvailable={false}>
                <InstanceAccentValueProvider value={DEFAULT_ACCENT}>
                  <SettingsRemotePanel registry={aclRegistry} />
                </InstanceAccentValueProvider>
              </SettingsScopeProvider>
            </StandaloneSessionContextProvider>
          </TipGroup>
        </ToastProvider>
      </ThemeProvider>,
    );
    expect(screen.getByRole("button", { name: "Owner only" })).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByRole("button", { name: "Tailnet ACLs" })).toHaveAttribute("aria-pressed", "true");
    expect(
      screen.getByText("Any member or tagged device permitted by your Tailscale ACLs can connect."),
    ).toBeInTheDocument();
  });

  it("renders Host color inside This computer with host scope", () => {
    renderPanel();
    const thisHost = screen.getByRole("region", { name: /^This computer/ });
    const grid = within(thisHost).getByRole("radiogroup", { name: "Host color" });
    expect(grid.closest("[data-setting-scope]")).toHaveAttribute("data-setting-scope", "host");
    expect(within(thisHost).getByText("instance_color")).toBeInTheDocument();
  });
});

describe("SettingsRemotePanel — Section 2 (Other hosts) & Peers on remote shell host", () => {
  it("runs live probe in + Add host, previews name + color swatch, and saves in browser mode", async () => {
    vi.mocked(getHosts)
      .mockResolvedValueOnce({ self: { hostname: "loom", os: "linux" }, hosts: [] })
      .mockResolvedValueOnce({
        self: { hostname: "loom", os: "linux" },
        hosts: [
          {
            name: "box2",
            url: "https://hk-box2.tail1234.ts.net",
            transport: "tailnet",
          },
        ],
      });

    renderPanel({ surface: "browser", tailscale: makeStatus() });
    await waitFor(() => expect(getHosts).toHaveBeenCalledTimes(1));

    const otherHostsSection = screen.getByRole("region", { name: "Other hosts" });
    expect(within(otherHostsSection).getByRole("img", { name: /Stored on loom/ })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Add existing host" }));
    expect(screen.getByTestId("add-host-form")).toHaveTextContent(/grid whoami/);
    expect(screen.getByTestId("add-host-form")).not.toHaveTextContent(/\bxk\b/i);
    fireEvent.change(screen.getByLabelText("Host address"), {
      target: { value: "grid-box2.tail1234.ts.net" },
    });

    await waitFor(() => expect(probeRemoteHealth).toHaveBeenCalledWith("https://grid-box2.tail1234.ts.net", expect.any(AbortSignal)), {
      timeout: 2_000,
    });
    const preview = await screen.findByTestId("add-host-probe-preview");
    expect(preview).toHaveTextContent("Box Two");
    expect(screen.getByLabelText("Name (optional)")).toHaveAttribute("placeholder", "Box Two");

    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(addHost).toHaveBeenCalledWith({ url: "https://grid-box2.tail1234.ts.net" }),
    );
    await waitFor(() => expect(screen.getByTestId("other-host-row-box2")).toBeInTheDocument());
  });

  it("derives short label before first dot in Add existing host placeholder and probe preview when peer has no instanceName", async () => {
    vi.mocked(probeRemoteHealth).mockResolvedValueOnce({
      status: "ok",
      hostname: "dev-ws-sahil-04.asia-south1-a.c.dev2-k8s.internal",
      os: "linux",
      version: "4.0.2",
    });

    renderPanel({ surface: "browser", tailscale: makeStatus() });
    fireEvent.click(screen.getByRole("button", { name: "Add existing host" }));
    fireEvent.change(screen.getByLabelText("Host address"), {
      target: { value: "https://grid-dev-ws-sahil-04.bat-ordinal.ts.net" },
    });

    const preview = await screen.findByTestId("add-host-probe-preview");
    expect(preview).toHaveTextContent("dev-ws-sahil-04");
    expect(preview).not.toHaveTextContent("asia-south1-a");
    expect(preview).toHaveTextContent("linux · 4.0.2");
    expect(screen.getByLabelText("Name (optional)")).toHaveAttribute("placeholder", "dev-ws-sahil-04");
  });

  it("shows unreachable fallback, Set up Grid Tailscale prompt, and offline save in Add existing host", async () => {
    vi.mocked(probeRemoteHealth).mockRejectedValue(new Error("connect ECONNREFUSED"));
    vi.mocked(addHost).mockRejectedValueOnce(new Error("save offline failed"));

    renderPanel({ surface: "browser", tailscale: makeStatus({ state: "off", enabled: false }) });
    fireEvent.click(screen.getByRole("button", { name: "Add existing host" }));
    fireEvent.change(screen.getByLabelText("Host address"), {
      target: { value: "grid-offline.tail1234.ts.net" },
    });

    const unreachable = await screen.findByTestId("add-host-probe-unreachable");
    expect(unreachable).toHaveTextContent("connect ECONNREFUSED");
    expect(within(unreachable).getByTestId("add-host-setup-tailscale")).toHaveTextContent("Set up Grid Tailscale");
    fireEvent.click(screen.getByRole("button", { name: "Save offline" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("save offline failed");
  });

  it("renders browser host list with single URL, single Copy, reachability, opt-in drift Use this URL, Configure host, and Remove", async () => {
    vi.mocked(getHosts).mockResolvedValue({
      self: { hostname: "loom", os: "linux" },
      hosts: [
        {
          name: "corp",
          url: "https://rk.company.com",
          canonicalUrl: "https://hk-corp.tail1234.ts.net",
          transport: "https",
        },
        {
          name: "deadbox",
          url: "https://hk-dead.tail1234.ts.net",
          transport: "tailnet",
        },
      ],
    });
    vi.mocked(checkHosts).mockResolvedValue({
      results: [
        {
          name: "corp",
          url: "https://rk.company.com",
          transport: "https",
          reachable: true,
          canonicalUrl: "https://hk-corp.tail1234.ts.net",
          drift: true,
          latencyMs: 12,
        },
        {
          name: "deadbox",
          url: "https://hk-dead.tail1234.ts.net",
          transport: "tailnet",
          reachable: false,
          drift: false,
          error: "connection refused",
        },
      ],
    });

    renderPanel({ surface: "browser", tailscale: makeStatus() });
    const corpRow = await screen.findByTestId("other-host-row-corp");
    const deadRow = await screen.findByTestId("other-host-row-deadbox");

    expect(within(corpRow).getByLabelText("Reachable")).toBeInTheDocument();
    // Strictly one URL and one Copy button per row (no duplicate canonicalUrl line).
    expect(within(corpRow).queryByTestId("other-host-canonical-corp")).not.toBeInTheDocument();
    expect(within(corpRow).queryByRole("button", { name: "Copy canonical URL for corp" })).not.toBeInTheDocument();
    expect(within(corpRow).getByRole("button", { name: "Copy address for corp" })).toBeInTheDocument();

    const driftEl = within(corpRow).getByTestId("host-drift-corp");
    expect(driftEl).toHaveTextContent("Canonical URL: https://hk-corp.tail1234.ts.net");
    expect(within(driftEl).getByRole("button", { name: "Use this URL" })).toBeInTheDocument();
    expect(within(corpRow).getByRole("link", { name: "Open Workspace" })).toHaveAttribute(
      "href",
      "https://rk.company.com",
    );

    fireEvent.click(within(corpRow).getByRole("button", { name: "Copy address for corp" }));
    await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith("https://rk.company.com"));

    // Opt-in Use this URL failure shows inline row error, then retry succeeds and refreshes.
    vi.mocked(updateHostUrl)
      .mockRejectedValueOnce(new Error("could not reach https://hk-corp.tail1234.ts.net/api/health"))
      .mockResolvedValueOnce({
        host: {
          name: "corp",
          url: "https://hk-corp.tail1234.ts.net",
          canonicalUrl: "https://hk-corp.tail1234.ts.net",
          transport: "tailnet",
        },
      });
    fireEvent.click(within(driftEl).getByRole("button", { name: "Use this URL" }));
    expect(await within(corpRow).findByRole("alert")).toHaveTextContent(
      "could not reach https://hk-corp.tail1234.ts.net/api/health",
    );

    vi.mocked(getHosts).mockResolvedValueOnce({
      self: { hostname: "loom", os: "linux" },
      hosts: [
        {
          name: "corp",
          url: "https://hk-corp.tail1234.ts.net",
          canonicalUrl: "https://hk-corp.tail1234.ts.net",
          transport: "tailnet",
        },
        {
          name: "deadbox",
          url: "https://hk-dead.tail1234.ts.net",
          transport: "tailnet",
        },
      ],
    });
    vi.mocked(checkHosts).mockResolvedValueOnce({
      results: [
        {
          name: "corp",
          url: "https://hk-corp.tail1234.ts.net",
          transport: "tailnet",
          reachable: true,
          canonicalUrl: "https://hk-corp.tail1234.ts.net",
          drift: false,
        },
        {
          name: "deadbox",
          url: "https://hk-dead.tail1234.ts.net",
          transport: "tailnet",
          reachable: false,
          drift: false,
          error: "connection refused",
        },
      ],
    });
    fireEvent.click(within(driftEl).getByRole("button", { name: "Use this URL" }));
    await waitFor(() =>
      expect(updateHostUrl).toHaveBeenLastCalledWith({
        name: "corp",
        url: "https://hk-corp.tail1234.ts.net",
      }),
    );
    await waitFor(() => expect(within(corpRow).queryByTestId("host-drift-corp")).not.toBeInTheDocument());

    expect(within(deadRow).getByLabelText("Unreachable")).toBeInTheDocument();
    expect(within(deadRow).getByRole("button", { name: "Remove" })).toBeInTheDocument();

    fireEvent.click(within(corpRow).getByRole("button", { name: "Remove" }));
    fireEvent.click(within(corpRow).getByRole("button", { name: "Confirm remove" }));
    await waitFor(() => expect(removeHost).toHaveBeenCalledWith("corp"));

    // Peers subsection never renders in browser mode.
    expect(screen.queryByTestId("remote-host-peers")).not.toBeInTheDocument();
  });

  it("uses scope=app in Desktop Shell and omits Peers on local host", async () => {
    const switchFn = vi.fn().mockResolvedValue({ ok: true });
    const addDirectFn = vi.fn().mockResolvedValue({ ok: true });
    const removeConfirmedFn = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          servers: [
            { id: "local-id", name: "MacBook", url: "http://127.0.0.1:6123", active: true, current: true },
            {
              id: "remote-id",
              name: "Loom 2",
              url: "https://hk-loom2.tail1234.ts.net",
              active: false,
              current: false,
              accentColor: "#14b8a6",
            },
          ],
        }),
        switch: switchFn,
        addDirect: addDirectFn,
        removeConfirmed: removeConfirmedFn,
      },
    };

    renderPanel({ surface: "shell", hostName: "MacBook", tailscale: makeStatus() });
    const remoteRow = await screen.findByTestId("other-host-row-Loom 2");
    expect(within(remoteRow).getByText("tailnet")).toBeInTheDocument();

    const otherHostsSection = screen.getByRole("region", { name: "Other hosts" });
    expect(within(otherHostsSection).getByRole("img", { name: /Stored in Grid Desktop/ })).toBeInTheDocument();

    // Local shell host must NOT render Peers subsection.
    expect(screen.queryByTestId("remote-host-peers")).not.toBeInTheDocument();

    // Clicking Open Workspace switches directly via servers.switch.
    fireEvent.click(within(remoteRow).getByRole("button", { name: "Open Workspace" }));
    await waitFor(() => expect(switchFn).toHaveBeenCalledWith("remote-id"));

    fireEvent.click(within(remoteRow).getByRole("button", { name: "Remove" }));
    fireEvent.click(within(remoteRow).getByRole("button", { name: "Confirm remove" }));
    await waitFor(() => expect(removeConfirmedFn).toHaveBeenCalledWith("remote-id"));
  });

  it("handles Desktop Shell + Add host via addDirect (both error and success)", async () => {
    const serversList = [
      { id: "local-id", name: "MacBook", url: "http://127.0.0.1:6123", active: true, current: true },
    ];
    const listFn = vi.fn().mockImplementation(async () => ({ ok: true, servers: [...serversList] }));
    const addDirectFn = vi
      .fn()
      .mockResolvedValueOnce({ ok: false, error: "Could not reach /api/health" })
      .mockImplementationOnce(async (name: string, url: string) => {
        serversList.push({ id: "box3-id", name: name || "Box 3", url, active: false, current: false });
        return { ok: true };
      });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: listFn,
        switch: vi.fn().mockResolvedValue({ ok: true }),
        addDirect: addDirectFn,
      },
    };

    renderPanel({ surface: "shell", hostName: "MacBook", tailscale: makeStatus() });
    await waitFor(() => expect(listFn).toHaveBeenCalled());

    fireEvent.click(screen.getByRole("button", { name: "Add existing host" }));
    fireEvent.change(screen.getByLabelText("Host address"), {
      target: { value: "https://grid-box3.tail1234.ts.net" },
    });
    fireEvent.change(screen.getByLabelText("Name (optional)"), {
      target: { value: "Box 3" },
    });

    // First attempt fails -> inline error rendered and form stays open with typed inputs.
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not reach /api/health");
    expect(screen.getByTestId("add-host-form")).toBeInTheDocument();
    expect(screen.getByLabelText("Host address")).toHaveValue("https://grid-box3.tail1234.ts.net");

    // Second attempt succeeds -> refreshes shell servers, renders new row, and closes form.
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(addDirectFn).toHaveBeenLastCalledWith("Box 3", "https://grid-box3.tail1234.ts.net"));
    expect(await screen.findByTestId("other-host-row-Box 3")).toBeInTheDocument();
    expect(screen.queryByTestId("add-host-form")).not.toBeInTheDocument();
  });

  it("renders Peers on {hostName} with + Share from this computer ONLY when Desktop Shell views a remote host", async () => {
    let onChanged: (() => void) | null = null;
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          servers: [
            {
              id: "remote-self",
              name: "Loom 2",
              url: "https://hk-loom2.tail1234.ts.net",
              active: true,
              current: true,
            },
            {
              id: "local-mac",
              name: "MacBook",
              url: "http://127.0.0.1:6123",
              active: false,
              current: false,
            },
            {
              id: "peer-box3",
              name: "Box 3",
              url: "https://hk-box3.tail1234.ts.net",
              active: false,
              current: false,
            },
            {
              id: "already-peer",
              name: "Existing",
              url: "https://hk-existing.tail1234.ts.net",
              active: false,
              current: false,
            },
          ],
        }),
        switch: vi.fn().mockResolvedValue({ ok: true }),
        onChanged: (cb: () => void) => {
          onChanged = cb;
          return () => {};
        },
      },
    };

    vi.mocked(getHosts).mockResolvedValue({
      self: { hostname: "loom2", os: "linux" },
      hosts: [
        {
          name: "Existing",
          url: "https://hk-existing.tail1234.ts.net",
          transport: "tailnet",
        },
      ],
    });

    renderPanel({ surface: "shell", hostName: "Loom 2", tailscale: makeStatus() });
    const peersSection = await screen.findByTestId("remote-host-peers");
    const peersToggle = within(peersSection).getByRole("button", { name: /Peer hosts on Loom 2/ });
    expect(peersToggle).toHaveAttribute("aria-expanded", "false");
    expect(within(peersSection).queryByText("Existing")).not.toBeInTheDocument();

    fireEvent.click(peersToggle);
    expect(peersToggle).toHaveAttribute("aria-expanded", "true");
    await within(peersSection).findByText("Existing");

    fireEvent.click(within(peersSection).getByRole("button", { name: "+ Share from this computer" }));
    // Excludes self (Loom 2), loopback local-only (MacBook), and already-present (Existing); keeps Box 3.
    expect(within(peersSection).getByText("Box 3")).toBeInTheDocument();
    expect(within(peersSection).queryByText("MacBook")).not.toBeInTheDocument();

    fireEvent.click(within(peersSection).getByRole("button", { name: "Share" }));
    await waitFor(() =>
      expect(addHost).toHaveBeenCalledWith({
        url: "https://hk-box3.tail1234.ts.net",
        name: "Box 3",
      }),
    );
    expect(onChanged).not.toBeNull();
  });

  it("uses gridShell.hosts for probe, offline-warning add, duplicate error, and reachability/drift", async () => {
    const hostList: ShellServer[] = [
      {
        id: "local-id",
        name: "MacBook",
        url: "http://127.0.0.1:6123",
        canonicalUrl: "https://hk-mac.tail1234.ts.net",
        active: true,
        current: true,
      },
      {
        id: "loom2-id",
        name: "loom2",
        url: "https://hk-loom2.tail1234.ts.net",
        canonicalUrl: "https://hk-loom2.tail1234.ts.net",
        active: false,
        current: false,
      },
      {
        id: "lan-id",
        name: "gpu-lan",
        url: "http://10.0.0.50:6123",
        active: false,
        current: false,
      },
    ];
    const probeFn = vi.fn().mockResolvedValue({
      ok: true,
      origin: "https://hk-box3.tail1234.ts.net",
      hostname: "box3",
      instanceName: "Box Three",
      version: "3.27.0",
      os: "linux",
      latencyMs: 11,
    });
    const addFn = vi
      .fn()
      .mockResolvedValueOnce({
        ok: false,
        error: 'Already registered as "MacBook" (http://127.0.0.1:6123)',
      })
      .mockImplementationOnce(async ({ url, name }: { url: string; name?: string }) => {
        const entry = { id: "box3-id", name: name || "box3", url, active: false, current: false };
        hostList.push(entry);
        return { ok: true, host: entry, warning: "Added offline — timeout" };
      });
    const checkFn = vi.fn().mockResolvedValue({
      ok: true,
      results: [
        {
          id: "loom2-id",
          name: "loom2",
          url: "https://hk-loom2.tail1234.ts.net",
          reachable: true,
          latencyMs: 15,
          canonicalUrl: "https://hk-loom2-new.tail1234.ts.net",
          drift: true,
        },
        {
          id: "lan-id",
          name: "gpu-lan",
          url: "http://10.0.0.50:6123",
          reachable: false,
          error: "connection refused",
        },
      ],
    });
    const removeFn = vi.fn().mockImplementation(async (id: string) => {
      const idx = hostList.findIndex((h) => h.id === id);
      if (idx >= 0) hostList.splice(idx, 1);
      return { ok: true };
    });

    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockImplementation(async () => ({ ok: true, hosts: [...hostList] })),
        add: addFn,
        remove: removeFn,
        switch: vi.fn().mockResolvedValue({ ok: true }),
        probe: probeFn,
        check: checkFn,
        onChanged: () => () => {},
      },
    };

    renderPanel({ surface: "shell", hostName: "MacBook", tailscale: makeStatus() });

    const loom2Row = await screen.findByTestId("other-host-row-loom2");
    const lanRow = await screen.findByTestId("other-host-row-gpu-lan");

    expect(within(loom2Row).getByLabelText("Reachable")).toBeInTheDocument();
    expect(within(loom2Row).getByTestId("host-drift-loom2")).toHaveTextContent(
      "https://hk-loom2-new.tail1234.ts.net",
    );
    expect(within(lanRow).getByText("http")).toBeInTheDocument();
    expect(within(lanRow).getByLabelText("Unreachable")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Check reachability" })).toBeInTheDocument();

    // Add existing host probes through main-process gridShell.hosts.probe (not fetch probeRemoteHealth).
    fireEvent.click(screen.getByRole("button", { name: "Add existing host" }));
    fireEvent.change(screen.getByLabelText("Host address"), {
      target: { value: "https://hk-box3.tail1234.ts.net" },
    });
    await waitFor(() => expect(probeFn).toHaveBeenCalledWith("https://hk-box3.tail1234.ts.net"), {
      timeout: 2_000,
    });
    expect(probeRemoteHealth).not.toHaveBeenCalled();
    expect(await screen.findByTestId("add-host-probe-preview")).toHaveTextContent("Box Three");

    // Duplicate/self error surfaces inline.
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      'Already registered as "MacBook" (http://127.0.0.1:6123)',
    );

    // Explicit name + offline warning succeeds and shows status banner.
    fireEvent.change(screen.getByLabelText("Name (optional)"), { target: { value: "box3" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText("Added offline — timeout")).toBeInTheDocument(),
    );
    expect(await screen.findByTestId("other-host-row-box3")).toBeInTheDocument();

    // Remove deletes via gridShell.hosts.remove.
    const box3Row = screen.getByTestId("other-host-row-box3");
    fireEvent.click(within(box3Row).getByRole("button", { name: "Remove" }));
    fireEvent.click(within(box3Row).getByRole("button", { name: "Confirm remove" }));
    await waitFor(() => expect(removeFn).toHaveBeenCalledWith("box3-id"));
  });

  it("retains canonicalUrl silently on local entry for self-dedupe and Share from this computer while keeping one URL + Copy per row", async () => {
    const switchFn = vi.fn().mockResolvedValue({ ok: true });
    const setUrlFn = vi.fn().mockResolvedValue({ ok: true, url: "https://hk-corp.tail1234.ts.net" });
    const hostList: ShellServer[] = [
      {
        id: "remote-self",
        name: "loom2",
        url: "https://hk-loom2.tail1234.ts.net",
        canonicalUrl: "https://hk-loom2.tail1234.ts.net",
        active: true,
        current: true,
      },
      {
        id: "local-mac",
        name: "macbook",
        url: "http://127.0.0.1:6123",
        canonicalUrl: "https://hk-macbook.tail1234.ts.net",
        active: false,
        current: false,
      },
      {
        id: "peer-dup",
        name: "box3",
        url: "http://100.100.1.5:6123",
        canonicalUrl: "https://hk-box3.tail1234.ts.net",
        active: false,
        current: false,
      },
      {
        id: "corp-id",
        name: "corp",
        url: "https://rk.company.com",
        active: false,
        current: false,
      },
    ];
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockImplementation(async () => ({ ok: true, hosts: [...hostList] })),
        add: vi.fn(),
        remove: vi.fn(),
        switch: switchFn,
        configure: vi.fn().mockResolvedValue({ ok: true }),
        setUrl: setUrlFn,
        probe: vi.fn(),
        check: vi.fn().mockResolvedValue({
          ok: true,
          results: [
            {
              id: "corp-id",
              name: "corp",
              url: "https://rk.company.com",
              reachable: true,
              canonicalUrl: "https://hk-corp.tail1234.ts.net",
              drift: true,
            },
          ],
        }),
        onChanged: () => () => {},
      },
    };

    vi.mocked(getHosts).mockResolvedValue({
      self: { hostname: "loom2", os: "linux" },
      hosts: [
        {
          name: "box3",
          url: "https://hk-box3.tail1234.ts.net",
          transport: "tailnet",
        },
      ],
    });

    renderPanel({ surface: "shell", hostName: "loom2", tailscale: makeStatus() });
    // Local macbook stays under "This computer" above "Other hosts" even when viewing remote loom2!
    const thisComputer = await screen.findByRole("region", { name: "This computer (macbook)" });
    expect(within(thisComputer).getByTestId("this-computer-remote-view-banner")).toHaveTextContent(
      "Currently viewing loom2",
    );
    expect(within(thisComputer).getByTestId("remote-canonical-url")).toHaveTextContent(
      "https://hk-macbook.tail1234.ts.net",
    );
    fireEvent.click(within(thisComputer).getByRole("button", { name: "Open local Workspace" }));
    await waitFor(() => expect(switchFn).toHaveBeenCalledWith("local-mac"));

    // Custom-domain drift in Desktop Shell invokes hosts.setUrl(id, canonicalUrl).
    const corpRow = await screen.findByTestId("other-host-row-corp");
    const driftEl = within(corpRow).getByTestId("host-drift-corp");
    fireEvent.click(within(driftEl).getByRole("button", { name: "Use this URL" }));
    await waitFor(() => expect(setUrlFn).toHaveBeenCalledWith("corp-id", "https://hk-corp.tail1234.ts.net"));

    const peersSection = await screen.findByTestId("remote-host-peers");
    fireEvent.click(within(peersSection).getByRole("button", { name: /Peer hosts on loom2/ }));
    fireEvent.click(within(peersSection).getByRole("button", { name: "+ Share from this computer" }));

    // box3 is deduped by canonicalUrl (appears only once, in the existing peers list, not the share picker);
    // macbook is offered with its canonicalUrl instead of 127.0.0.1.
    expect(within(peersSection).getAllByText("box3")).toHaveLength(1);
    expect(within(peersSection).getByText("macbook")).toBeInTheDocument();
    expect(within(peersSection).getByText("https://hk-macbook.tail1234.ts.net")).toBeInTheDocument();

    fireEvent.click(within(peersSection).getAllByRole("button", { name: "Share" })[0]);
    await waitFor(() =>
      expect(addHost).toHaveBeenCalledWith({
        url: "https://hk-macbook.tail1234.ts.net",
        name: "macbook",
      }),
    );
  });
});

describe("SettingsRemotePanel — Link new host", () => {
  it("opens Link new host directly into Run on remote machine without any SSH tab strip across browser and Desktop Shell", async () => {
    // 1. Browser on local host with Tailscale off -> Link new host shows Tailscale gate directly, no SSH tab.
    renderPanel({ surface: "browser", tailscale: makeStatus() });
    await waitFor(() => expect(getHosts).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole("button", { name: "Add via SSH" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    expect(screen.queryByTestId("link-host-tab-command")).not.toBeInTheDocument();
    expect(screen.queryByTestId("link-host-tab-ssh")).not.toBeInTheDocument();
    expect(screen.queryByTestId("add-ssh-host-form")).not.toBeInTheDocument();
    expect(screen.getByTestId("link-host-tailscale-gate")).toBeInTheDocument();
    cleanup();

    // 2. Browser on remote Tailscale origin with ready canonicalUrl -> shows command directly, no tab strip.
    const origLocation = window.location;
    vi.stubGlobal("location", { ...origLocation, origin: "https://hk-loom.tail1234.ts.net", hostname: "hk-loom.tail1234.ts.net" });
    renderPanel({
      surface: "browser",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        canonicalUrl: "https://hk-loom.tail1234.ts.net",
      }),
    });
    await waitFor(() => expect(getHosts).toHaveBeenCalledTimes(2));
    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    expect(screen.queryByTestId("link-host-tab-command")).not.toBeInTheDocument();
    expect(screen.queryByTestId("link-host-tab-ssh")).not.toBeInTheDocument();
    expect(screen.queryByTestId("add-ssh-host-form")).not.toBeInTheDocument();
    expect(screen.getByTestId("link-host-command")).toBeInTheDocument();
    vi.unstubAllGlobals();
    stubMatchMedia();
    cleanup();

    // 3. Desktop Shell -> opens directly without any tab strip or SSH form.
    window.gridShell = {
      version: "1.0.0",
      platform: "linux",
      hosts: {
        list: async () => ({ ok: true, hosts: [] }),
        add: async () => ({ ok: false, error: "unused" }),
        remove: async () => ({ ok: true }),
        switch: async () => ({ ok: true }),
        probe: async () => ({ ok: false, error: "unused" }),
        check: async () => ({ ok: true, results: [] }),
      },
    };
    renderPanel({ surface: "shell", tailscale: makeStatus() });
    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    expect(screen.queryByTestId("link-host-tab-command")).not.toBeInTheDocument();
    expect(screen.queryByTestId("link-host-tab-ssh")).not.toBeInTheDocument();
    expect(screen.queryByTestId("add-ssh-host-form")).not.toBeInTheDocument();
    expect(screen.getByTestId("link-host-tailscale-gate")).toBeInTheDocument();
  });

  it("shows single copyable https://grid.hexokit.com/link command when canonicalUrl is ready (no xk/shll.ai/SSH copy)", async () => {
    renderPanel({
      surface: "browser",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: true,
        canonicalUrl: "https://grid-loom2.tail1234.ts.net",
      }),
    });
    await waitFor(() => expect(getHosts).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    const panel = screen.getByTestId("link-host-panel");
    expect(within(panel).queryByTestId("link-host-tab-command")).not.toBeInTheDocument();
    expect(within(panel).queryByTestId("link-host-tab-ssh")).not.toBeInTheDocument();
    expect(within(panel).queryByTestId("add-ssh-host-form")).not.toBeInTheDocument();
    expect(within(panel).queryByTestId("link-host-tailscale-gate")).not.toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "Already installed" })).not.toBeInTheDocument();

    const singleCmd = "curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-loom2.tail1234.ts.net";
    const cmdEl = within(panel).getByTestId("link-host-command");
    expect(cmdEl).toHaveTextContent(singleCmd);
    expect(panel).not.toHaveTextContent(/\bxk\b|shll\.ai\/link/i);

    fireEvent.click(within(panel).getByRole("button", { name: "Copy command" }));
    await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith(singleCmd));

    // Manual fallback guidance & direct transition to Add existing host.
    fireEvent.click(within(panel).getByRole("button", { name: /Callback failed/ }));
    expect(within(panel).getByTestId("link-host-fallback")).toHaveTextContent("grid hosts add <url>");

    fireEvent.click(within(panel).getByRole("button", { name: "Done" }));
    expect(screen.queryByTestId("link-host-panel")).not.toBeInTheDocument();
  });

  it("formatLinkPeerTarget strips https:// only for default-port *.ts.net URLs", () => {
    expect(formatLinkPeerTarget("https://hk-mac-mini.bat-ordinal.ts.net")).toBe("hk-mac-mini.bat-ordinal.ts.net");
    expect(formatLinkPeerTarget("https://HK-Mac-Mini.bat-ordinal.ts.net:443")).toBe("hk-mac-mini.bat-ordinal.ts.net");
    expect(formatLinkPeerTarget("https://hk-mac-mini.bat-ordinal.ts.net:8443")).toBe(
      "https://hk-mac-mini.bat-ordinal.ts.net:8443",
    );
    expect(formatLinkPeerTarget("http://hk-mac-mini.bat-ordinal.ts.net")).toBe(
      "http://hk-mac-mini.bat-ordinal.ts.net",
    );
    expect(formatLinkPeerTarget("https://hexokit.example.com")).toBe("https://hexokit.example.com");
    expect(formatLinkPeerTarget("https://ts.net")).toBe("https://ts.net");
    expect(formatLinkPeerTarget("not-a-url")).toBe("not-a-url");
  });

  it("strictly gates Run on remote machine when canonicalUrl is empty and supports 1-click Enable Built-in Tailscale", async () => {
    const registry = makeRegistry({ "tailscale.enabled": false });
    const { rerender } = renderPanel({
      surface: "browser",
      tailscale: makeStatus({ state: "off", enabled: false, canonicalUrl: "" }),
      registry,
    });
    await waitFor(() => expect(getHosts).toHaveBeenCalledTimes(1));

    // When gated, opens directly to the strict gate with no copyable command and no SSH tab.
    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    const panel = screen.getByTestId("link-host-panel");
    expect(within(panel).queryByTestId("link-host-tab-ssh")).not.toBeInTheDocument();
    expect(within(panel).queryByTestId("add-ssh-host-form")).not.toBeInTheDocument();

    const gate = within(panel).getByTestId("link-host-tailscale-gate");
    expect(within(panel).queryByTestId("link-host-command")).not.toBeInTheDocument();
    expect(gate).toHaveTextContent("Enable Grid Tailscale on this computer to get a reachable HTTPS address");
    // Add existing host remains directly accessible from the gate.
    expect(within(gate).getByTestId("link-host-switch-to-add")).toBeInTheDocument();

    fireEvent.click(within(gate).getByTestId("link-host-enable-tailscale"));
    await waitFor(() => expect(registry.commitSetting).toHaveBeenCalledWith("tailscale.enabled", true));

    // Once tailscale.enabled is true (still waiting for cert), distinguishes outbound vs callback readiness.
    rerender(
      <ThemeProvider>
        <ToastProvider>
          <TipGroup>
            <StandaloneSessionContextProvider
              value={{}}
              tailscale={makeStatus({
                state: "waiting_cert",
                enabled: true,
                canReachHosts: true,
                canReceiveLinks: false,
                canonicalUrl: "",
              })}
            >
              <SettingsScopeProvider surface="browser" hostName="loom" appAvailable={false}>
                <InstanceAccentValueProvider value={DEFAULT_ACCENT}>
                  <SettingsRemotePanel registry={registry} />
                </InstanceAccentValueProvider>
              </SettingsScopeProvider>
            </StandaloneSessionContextProvider>
          </TipGroup>
        </ToastProvider>
      </ThemeProvider>,
    );
    const gateWaiting = screen.getByTestId("link-host-tailscale-gate");
    expect(gateWaiting).toHaveTextContent("Waiting for HTTPS certificate on this computer");
    expect(gateWaiting).toHaveTextContent("This computer can reach other hosts now");
    expect(within(gateWaiting).queryByTestId("link-host-enable-tailscale")).not.toBeInTheDocument();

    // Once canonicalUrl arrives and canReceiveLinks is true, unlocks the single copyable command automatically.
    rerender(
      <ThemeProvider>
        <ToastProvider>
          <TipGroup>
            <StandaloneSessionContextProvider
              value={{}}
              tailscale={makeStatus({
                state: "ready",
                enabled: true,
                canReachHosts: true,
                canReceiveLinks: true,
                canonicalUrl: "https://grid-loom.tail1234.ts.net",
              })}
            >
              <SettingsScopeProvider surface="browser" hostName="loom" appAvailable={false}>
                <InstanceAccentValueProvider value={DEFAULT_ACCENT}>
                  <SettingsRemotePanel registry={registry} />
                </InstanceAccentValueProvider>
              </SettingsScopeProvider>
            </StandaloneSessionContextProvider>
          </TipGroup>
        </ToastProvider>
      </ThemeProvider>,
    );
    expect(screen.queryByTestId("link-host-tailscale-gate")).not.toBeInTheDocument();
    expect(screen.getByTestId("link-host-command")).toHaveTextContent(
      "curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-loom.tail1234.ts.net",
    );
  });

  it("derives linkTargetCanonicalUrl from local shell entry when Desktop Shell views a remote host", async () => {
    const hostList: ShellServer[] = [
      {
        id: "remote-self",
        name: "loom2",
        url: "https://grid-loom2.tail1234.ts.net",
        canonicalUrl: "https://grid-loom2.tail1234.ts.net",
        active: true,
        current: true,
      },
      {
        id: "local-mac",
        name: "macbook",
        url: "http://127.0.0.1:6123",
        canonicalUrl: "",
        active: false,
        current: false,
      },
    ];
    const listFn = vi.fn().mockImplementation(async () => ({ ok: true, hosts: [...hostList] }));
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: listFn,
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn().mockResolvedValue({ ok: true, results: [] }),
      },
    };

    // Even when the viewed remote host has a ready canonicalUrl, local macbook has none -> gated.
    renderPanel({
      surface: "shell",
      hostName: "loom2",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: true,
        canonicalUrl: "https://grid-loom2.tail1234.ts.net",
      }),
    });

    await waitFor(() => expect(listFn).toHaveBeenCalled());
    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    const panel = screen.getByTestId("link-host-panel");
    expect(within(panel).queryByTestId("link-host-tab-ssh")).not.toBeInTheDocument();

    const gate = within(panel).getByTestId("link-host-tailscale-gate");
    expect(gate).toHaveTextContent("Link new host requires an active HTTPS endpoint on this computer");
    expect(gate).toHaveTextContent("Add existing host");
    expect(gate).not.toHaveTextContent("Run over SSH");
    expect(within(gate).queryByTestId("link-host-enable-tailscale")).not.toBeInTheDocument();
  });

  it("refreshes browser and local Desktop Shell host lists automatically when hostsGen increments", async () => {
    vi.mocked(getHosts)
      .mockResolvedValueOnce({ self: { hostname: "loom", os: "linux" }, hosts: [] })
      .mockResolvedValueOnce({
        self: { hostname: "loom", os: "linux" },
        hosts: [{ name: "newbox", url: "https://hk-newbox.tail1234.ts.net", transport: "tailnet" }],
      });
    const registry = makeRegistry();
    const { rerender } = renderPanel({ surface: "browser", hostsGen: 0, registry });
    await waitFor(() => expect(getHosts).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId("other-host-row-newbox")).not.toBeInTheDocument();

    rerender(
      <ThemeProvider>
        <ToastProvider>
          <TipGroup>
            <StandaloneSessionContextProvider value={{}} tailscale={null} hostsGen={1}>
              <SettingsScopeProvider surface="browser" hostName="loom" appAvailable={false}>
                <InstanceAccentValueProvider value={DEFAULT_ACCENT}>
                  <SettingsRemotePanel registry={registry} />
                </InstanceAccentValueProvider>
              </SettingsScopeProvider>
            </StandaloneSessionContextProvider>
          </TipGroup>
        </ToastProvider>
      </ThemeProvider>,
    );
    expect(await screen.findByTestId("other-host-row-newbox")).toBeInTheDocument();
    expect(checkHosts).toHaveBeenCalledTimes(2);
    cleanup();

    // Local Desktop Shell calls listShellHosts() when hostsGen increments.
    const shellList: ShellServer[] = [
      { id: "local", name: "macbook", url: "http://127.0.0.1:6123", active: true, current: true },
    ];
    const listFn = vi.fn().mockImplementation(async () => ({ ok: true, hosts: [...shellList] }));
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: listFn,
        add: vi.fn(),
        remove: vi.fn(),
        switch: vi.fn(),
        probe: vi.fn(),
        check: vi.fn().mockResolvedValue({ ok: true, results: [] }),
      },
    };
    const shellView = renderPanel({ surface: "shell", hostName: "macbook", hostsGen: 0, registry });
    await waitFor(() => expect(listFn).toHaveBeenCalledTimes(1));

    shellList.push({
      id: "newbox",
      name: "newbox",
      url: "https://hk-newbox.tail1234.ts.net",
      active: false,
      current: false,
    });
    shellView.rerender(
      <ThemeProvider>
        <ToastProvider>
          <TipGroup>
            <StandaloneSessionContextProvider value={{}} tailscale={null} hostsGen={1}>
              <SettingsScopeProvider surface="shell" hostName="macbook" appAvailable>
                <InstanceAccentValueProvider value={DEFAULT_ACCENT}>
                  <SettingsRemotePanel registry={registry} />
                </InstanceAccentValueProvider>
              </SettingsScopeProvider>
            </StandaloneSessionContextProvider>
          </TipGroup>
        </ToastProvider>
      </ThemeProvider>,
    );
    expect(await screen.findByTestId("other-host-row-newbox")).toBeInTheDocument();
  });

  it("renders the Connections topic with the MCP endpoint and collapsed ChatGPT connector disclosure", () => {
    renderPanel();
    const connections = screen.getByRole("region", { name: "Connections" });
    const mcpEndpoint = within(connections).getByTestId("settings-mcp-endpoint");
    expect(mcpEndpoint).toHaveTextContent(`${window.location.origin}/mcp`);
    expect(mcpEndpoint.closest("[data-setting-scope]")).toHaveAttribute("data-setting-scope", "host");

    const disclosure = within(connections).getByTestId("settings-openai-mcp-disclosure");
    expect(disclosure).toHaveAttribute("aria-expanded", "false");
    expect(within(connections).queryByRole("switch", { name: "ChatGPT connector" })).not.toBeInTheDocument();

    fireEvent.click(disclosure);
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    expect(within(connections).getByRole("switch", { name: "ChatGPT connector" })).toBeInTheDocument();
  });
});

describe("SettingsRemotePanel — This computer above Other hosts, remote view, rename/recolor, deep links, and outage diagnostics", () => {
  it("renders sections in order (This computer → Other hosts → Connections) and shows raw hostname hint", () => {
    renderPanel({
      surface: "browser",
      hostName: "loom",
      instanceName: {
        hostname: "loom-box.local",
        instanceName: "My Loom",
        displayName: "My Loom",
        setInstanceName: vi.fn(),
      },
    });
    const panel = screen.getByTestId("settings-remote-panel");
    const sections = within(panel).getAllByRole("region");
    expect(sections.map((s) => s.getAttribute("aria-label"))).toEqual([
      "This computer (My Loom)",
      "Other hosts",
      "Connections",
    ]);
    const thisComputer = sections[0];
    expect(within(thisComputer).getByText("loom-box.local")).toBeInTheDocument();
    const sshInput = within(thisComputer).getByLabelText("SSH host");
    const allAnchorEls = Array.from(thisComputer.querySelectorAll("[data-settings-anchor], .settings-scope-row"));
    expect(allAnchorEls[allAnchorEls.length - 1]).toContainElement(sshInput);

    // Rename button in This computer header opens the Rename this computer dialog.
    expect(screen.queryByRole("dialog", { name: "Rename this computer" })).not.toBeInTheDocument();
    fireEvent.click(within(thisComputer).getByRole("button", { name: "Rename" }));
    expect(screen.getByRole("dialog", { name: "Rename this computer" })).toBeInTheDocument();

    // Connections MCP row has zero SSH / xk copy.
    const connections = sections[2];
    expect(connections).not.toHaveTextContent(/\bssh\b|\bxk\b/i);
  });

  it("renders short default label on This computer heading and Rename placeholder while preserving rawHostname when instanceName is unset", () => {
    const fqdn = "dev-ws-sahil-04.asia-south1-a.c.dev2-k8s.internal";
    renderPanel({
      surface: "browser",
      hostName: fqdn,
      instanceName: {
        hostname: fqdn,
        instanceName: null,
        displayName: "dev-ws-sahil-04",
        setInstanceName: vi.fn(),
      },
    });

    const panel = screen.getByTestId("settings-remote-panel");
    const sections = within(panel).getAllByRole("region");
    expect(sections.map((s) => s.getAttribute("aria-label"))).toEqual([
      "This computer (dev-ws-sahil-04)",
      "Other hosts",
      "Connections",
    ]);

    const thisComputer = sections[0];
    expect(within(thisComputer).getByText(fqdn)).toBeInTheDocument();

    fireEvent.click(within(thisComputer).getByRole("button", { name: "Rename" }));
    const editDialog = screen.getByRole("dialog", { name: "Rename this computer" });
    expect(within(editDialog).getByLabelText("Name")).toHaveAttribute("placeholder", "dev-ws-sahil-04");
  });

  it("renames and recolors through the owning host (local and remote views) and keeps non-owning Edit URL read-only for Name", async () => {
    const setColor = vi.fn();
    const setInstanceName = vi.fn();
    const renameFn = vi.fn().mockResolvedValue({ ok: true });
    const setUrlFn = vi.fn().mockResolvedValue({ ok: true, url: "https://grid-loom2-v2.tail1234.ts.net" });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      servers: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          servers: [
            { id: "self-id", name: "macbook", url: "http://127.0.0.1:6123", active: true, current: true },
            { id: "peer-id", name: "loom2", url: "https://grid-loom2.tail1234.ts.net", active: false, current: false },
          ],
        }),
        switch: vi.fn().mockResolvedValue({ ok: true }),
        rename: renameFn,
      },
      hosts: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          hosts: [
            { id: "self-id", name: "macbook", url: "http://127.0.0.1:6123", active: true, current: true },
            { id: "peer-id", name: "loom2", url: "https://grid-loom2.tail1234.ts.net", active: false, current: false },
          ],
        }),
        add: vi.fn(),
        remove: vi.fn().mockResolvedValue({ ok: true }),
        switch: vi.fn().mockResolvedValue({ ok: true }),
        setUrl: setUrlFn,
        probe: vi.fn(),
        check: vi.fn().mockResolvedValue({ ok: true, results: [] }),
        onChanged: () => () => {},
      },
    };

    renderPanel({
      surface: "shell",
      hostName: "macbook",
      instanceName: {
        hostname: "macbook.local",
        instanceName: "Mac Studio",
        displayName: "Mac Studio",
        setInstanceName,
      },
      instanceAccent: {
        color: "teal-2",
        isExplicit: true,
        stripeHex: "#14b8a6",
        washHex: "#14b8a6",
        titlebarHex: "#14b8a6",
        setColor,
      },
    });

    const thisComputer = await screen.findByRole("region", { name: "This computer (Mac Studio)" });

    // Recolor through the owning host's HostColorControl.
    fireEvent.click(within(thisComputer).getAllByRole("radio")[2]);
    expect(setColor).toHaveBeenCalled();

    // Rename through the owning host updates instance_name and syncs shell registration label.
    fireEvent.click(within(thisComputer).getByRole("button", { name: "Rename" }));
    const editSelfDialog = screen.getByRole("dialog", { name: "Rename this computer" });
    fireEvent.change(within(editSelfDialog).getByRole("textbox", { name: "Name" }), {
      target: { value: "Mac Mini" },
    });
    fireEvent.click(within(editSelfDialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(setInstanceName).toHaveBeenCalledWith("Mac Mini"));
    await waitFor(() => expect(renameFn).toHaveBeenCalledWith("self-id", "Mac Mini"));

    // Edit URL on non-owning remote host keeps Name disabled with ownership guidance and updates URL only.
    const peerRow = await screen.findByTestId("other-host-row-loom2");
    fireEvent.click(within(peerRow).getByRole("button", { name: "Edit URL" }));
    const editPeerDialog = screen.getByRole("dialog", { name: "Edit host URL" });
    expect(within(editPeerDialog).getByRole("textbox", { name: "Name" })).toBeDisabled();
    expect(editPeerDialog).toHaveTextContent("Owned by loom2 — open that host to rename or recolor it.");
    fireEvent.change(within(editPeerDialog).getByRole("textbox", { name: "URL" }), {
      target: { value: "https://grid-loom2-v2.tail1234.ts.net" },
    });
    fireEvent.click(within(editPeerDialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(setUrlFn).toHaveBeenCalledWith("peer-id", "https://grid-loom2-v2.tail1234.ts.net"));
  });

  it("auto-expands Add existing host on SETTINGS_PLACES.addHost and Link new host on SETTINGS_PLACES.linkHost", () => {
    renderPanel({
      surface: "browser",
      hostName: "loom",
      address: SETTINGS_PLACES.addHost,
      arrival: 1,
    });
    expect(screen.getByTestId("add-host-form")).toBeInTheDocument();
    cleanup();

    renderPanel({
      surface: "browser",
      hostName: "loom",
      address: SETTINGS_PLACES.linkHost,
      arrival: 2,
    });
    expect(screen.getByTestId("link-host-panel")).toBeInTheDocument();
  });

  it("puts This computer above Other hosts in a remote view, offers local gridd setup, and distinguishes local outage vs offline VM", async () => {
    const startDaemon = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      localDaemon: {
        status: vi.fn().mockResolvedValue({
          ok: true,
          status: { installed: true, state: "stopped", version: "4.0.0", origin: "http://127.0.0.1:6133" },
        }),
        start: startDaemon,
        restart: vi.fn().mockResolvedValue({ ok: true }),
        stop: vi.fn().mockResolvedValue({ ok: true }),
      },
      tailscale: {
        expectRename: vi.fn(),
        localStatus: vi.fn().mockResolvedValue({
          ok: true,
          localDaemon: { installed: true, state: "stopped", version: "4.0.0", origin: "http://127.0.0.1:6133" },
          transportAvailable: false,
          tailscale: null,
        }),
        localEnable: vi.fn().mockResolvedValue({ ok: true }),
        localRetry: vi.fn().mockResolvedValue({ ok: true }),
      },
      hosts: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          hosts: [
            { id: "remote-1", name: "Build VM", url: "https://grid-build.tail1234.ts.net", active: true, current: true },
            { id: "remote-2", name: "GPU VM", url: "https://grid-gpu.tail1234.ts.net", active: false, current: false },
          ],
        }),
        add: vi.fn(),
        remove: vi.fn().mockResolvedValue({ ok: true }),
        switch: vi.fn().mockResolvedValue({ ok: true }),
        probe: vi.fn(),
        check: vi.fn().mockResolvedValue({
          ok: true,
          results: [
            {
              id: "remote-1",
              name: "Build VM",
              url: "https://grid-build.tail1234.ts.net",
              reachable: false,
              failureClass: "local_transport_unavailable",
              error: "transport_unavailable",
            },
            {
              id: "remote-2",
              name: "GPU VM",
              url: "https://grid-gpu.tail1234.ts.net",
              reachable: false,
              failureClass: "local_transport_unavailable",
              error: "transport_unavailable",
            },
          ],
        }),
        onChanged: () => () => {},
      },
    };

    renderPanel({ surface: "shell", hostName: "Build VM", tailscale: makeStatus() });
    const panel = screen.getByTestId("settings-remote-panel");

    // This computer is FIRST, Other hosts SECOND, Viewing host THIRD, Connections FOURTH.
    await waitFor(() => {
      const labels = within(panel).getAllByRole("region").map((r) => r.getAttribute("aria-label"));
      expect(labels[0]).toMatch(/^This computer/);
      expect(labels[1]).toBe("Other hosts");
      expect(labels[2]).toBe("Viewing host (Build VM)");
      expect(labels[3]).toBe("Connections");
    });

    // Stopped local gridd offers Start local server under This computer and shows ONE local outage banner.
    expect(await screen.findByTestId("this-computer-start-gridd")).toBeInTheDocument();
    const outageBanner = await screen.findByTestId("local-tailnet-outage-banner");
    expect(outageBanner).toHaveAttribute("data-outage-kind", "local_gridd_stopped");
    expect(outageBanner).toHaveTextContent("Local Grid service is stopped");

    fireEvent.click(screen.getByTestId("this-computer-start-gridd"));
    await waitFor(() => expect(startDaemon).toHaveBeenCalledTimes(1));
  });

  it("shows isolated offline VM error without blaming local connectivity when local gridd & Tailscale are ready", async () => {
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      tailscale: {
        expectRename: vi.fn(),
        localStatus: vi.fn().mockResolvedValue({
          ok: true,
          localDaemon: { installed: true, state: "running", version: "4.0.0", origin: "http://127.0.0.1:6133", hostname: "macbook", sessions: 0 },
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
        list: vi.fn().mockResolvedValue({
          ok: true,
          hosts: [
            { id: "local", name: "macbook", url: "http://127.0.0.1:6133", active: true, current: true },
            { id: "vm-up", name: "Build VM", url: "https://grid-build.tail1234.ts.net", active: false, current: false },
            { id: "vm-down", name: "Sleeping VM", url: "https://grid-sleep.tail1234.ts.net", active: false, current: false },
          ],
        }),
        add: vi.fn(),
        remove: vi.fn().mockResolvedValue({ ok: true }),
        switch: vi.fn().mockResolvedValue({ ok: true }),
        probe: vi.fn(),
        check: vi.fn().mockResolvedValue({
          ok: true,
          results: [
            { id: "vm-up", name: "Build VM", url: "https://grid-build.tail1234.ts.net", reachable: true, latencyMs: 22 },
            {
              id: "vm-down",
              name: "Sleeping VM",
              url: "https://grid-sleep.tail1234.ts.net",
              reachable: false,
              failureClass: "remote_peer_unreachable",
              error: "tailnet_dial_failed",
            },
          ],
        }),
        onChanged: () => () => {},
      },
    };

    renderPanel({
      surface: "shell",
      hostName: "macbook",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: true,
        canonicalUrl: "https://grid-macbook.tail1234.ts.net",
      }),
    });

    const sleepRow = await screen.findByTestId("other-host-row-Sleeping VM");
    expect(within(sleepRow).getByTestId("host-offline-reason-Sleeping VM")).toHaveTextContent(
      "Host offline or unreachable",
    );
    expect(screen.queryByTestId("local-tailnet-outage-banner")).not.toBeInTheDocument();
  });

  it("detects automatic registration inside Link new host and offers Open Workspace", async () => {
    const switchFn = vi.fn().mockResolvedValue({ ok: true });
    const shellList: ShellServer[] = [
      { id: "local", name: "macbook", url: "http://127.0.0.1:6133", active: true, current: true },
    ];
    let onChangedCb: (() => void) | null = null;
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockImplementation(async () => ({ ok: true, hosts: [...shellList] })),
        add: vi.fn(),
        remove: vi.fn(),
        switch: switchFn,
        probe: vi.fn(),
        check: vi.fn().mockImplementation(async () => ({
          ok: true,
          results: shellList
            .filter((h) => h.id !== "local")
            .map((h) => ({ id: h.id, name: h.name, url: h.url, reachable: true, latencyMs: 18 })),
        })),
        onChanged: (cb: () => void) => {
          onChangedCb = cb;
          return () => {};
        },
      },
    };

    renderPanel({
      surface: "shell",
      hostName: "macbook",
      tailscale: makeStatus({
        state: "ready",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: true,
        canonicalUrl: "https://grid-macbook.tail1234.ts.net",
      }),
    });

    fireEvent.click(screen.getByRole("button", { name: "Link new host" }));
    expect(screen.getByTestId("link-host-command")).toHaveTextContent(
      "curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-macbook.tail1234.ts.net",
    );

    // Remote machine registers back -> hosts:changed fires -> linked card + Open Workspace appears!
    shellList.push({
      id: "host_newvm1234567",
      hostId: "host_newvm1234567",
      verified: true,
      name: "New VM",
      url: "https://grid-newvm.tail1234.ts.net",
      active: false,
      current: false,
    });
    act(() => {
      onChangedCb?.();
    });

    const linkedCard = await screen.findByTestId("link-host-linked-card");
    expect(linkedCard).toHaveTextContent("Host registered automatically");
    expect(linkedCard).toHaveTextContent("New VM");
    fireEvent.click(within(linkedCard).getByTestId("link-host-open-workspace"));
    await waitFor(() => expect(switchFn).toHaveBeenCalledWith("host_newvm1234567"));
  });

  it("handles repeat add cleanly without duplicates and offers Open Workspace", async () => {
    vi.mocked(getHosts).mockResolvedValue({
      self: { hostname: "loom", os: "linux" },
      hosts: [
        {
          hostId: "host_repeat123456",
          name: "Build VM",
          url: "https://grid-build.tail1234.ts.net",
          transport: "tailnet",
          verified: true,
        },
      ],
    });
    vi.mocked(addHost).mockResolvedValueOnce({
      host: {
        hostId: "host_repeat123456",
        name: "Build VM",
        url: "https://grid-build.tail1234.ts.net",
        transport: "tailnet",
        verified: true,
      },
      probed: true,
      existing: true,
    });

    renderPanel({ surface: "browser", tailscale: makeStatus() });
    await screen.findByTestId("other-host-row-Build VM");

    fireEvent.click(screen.getByRole("button", { name: "Add existing host" }));
    fireEvent.change(screen.getByLabelText("Host address"), {
      target: { value: "grid-build.tail1234.ts.net" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    const repeatNotice = await screen.findByTestId("add-host-repeat-notice");
    expect(repeatNotice).toHaveTextContent("Already registered as Build VM");
    expect(within(repeatNotice).getByTestId("add-host-repeat-open")).toHaveTextContent("Open Workspace");
  });

  it("shows retired SSH notice with Add HTTPS address and handles host ID conflict replacement in shell mode", async () => {
    const replaceIdentity = vi.fn().mockResolvedValue({ ok: true });
    const dismissRetiredSsh = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "1.0.0",
      platform: "darwin",
      hosts: {
        list: vi.fn().mockResolvedValue({
          ok: true,
          hosts: [
            {
              id: "host_local123456",
              hostId: "host_local123456",
              verified: true,
              name: "loom",
              url: "http://127.0.0.1:6133",
              active: true,
              current: true,
            },
            {
              id: "host_y8m4k2qx7n3p",
              hostId: "host_y8m4k2qx7n3p",
              verified: true,
              name: "Build",
              url: "https://build.tail1234.ts.net",
              active: false,
            },
          ],
          retiredSshHosts: [
            {
              name: "Old GPU",
              target: "ubuntu@gpu",
              suggestedUrl: "https://gpu.tail1234.ts.net",
            },
          ],
        }),
        add: vi.fn().mockResolvedValue({ ok: true }),
        remove: vi.fn().mockResolvedValue({ ok: true }),
        switch: vi.fn().mockResolvedValue({ ok: true }),
        probe: vi.fn().mockResolvedValue({ ok: false, error: "offline" }),
        check: vi.fn().mockResolvedValue({
          ok: true,
          results: [
            {
              id: "host_y8m4k2qx7n3p",
              name: "Build",
              url: "https://build.tail1234.ts.net",
              reachable: false,
              idConflict: {
                url: "https://build.tail1234.ts.net",
                expectedHostId: "host_y8m4k2qx7n3p",
                reportedHostId: "host_9876543210cd",
                reason: "mismatch",
              },
              error: "Host ID mismatch",
            },
          ],
        }),
        replaceIdentity,
        dismissRetiredSsh,
        onChanged: () => () => {},
      },
    };

    renderPanel({ surface: "shell", hostName: "loom", tailscale: makeStatus() });

    const notice = await screen.findByTestId("settings-retired-ssh-notice");
    expect(notice).toHaveTextContent("ubuntu@gpu");

    // Clicking "Add HTTPS address" opens AddHostForm prefilled with suggestedUrl and no SSH tab.
    fireEvent.click(within(notice).getByRole("button", { name: "Add HTTPS address" }));
    expect(screen.queryByRole("tab", { name: "SSH Tunnel" })).toBeNull();
    expect((screen.getByLabelText("Host address") as HTMLInputElement).value).toBe(
      "https://gpu.tail1234.ts.net",
    );

    // Dismissing calls dismissRetiredSsh.
    fireEvent.click(within(notice).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(dismissRetiredSsh).toHaveBeenCalledWith("ubuntu@gpu"));

    // ID conflict banner offers Confirm replacement.
    const conflict = await screen.findByTestId("host-id-conflict-Build");
    fireEvent.click(within(conflict).getByRole("button", { name: "Confirm replacement" }));
    await waitFor(() => expect(replaceIdentity).toHaveBeenCalledWith("host_y8m4k2qx7n3p"));

    // Editor link ssh_host setting is still preserved.
    expect(screen.getByLabelText(/SSH host/i)).toBeInTheDocument();
  });
});
