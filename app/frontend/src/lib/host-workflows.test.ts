import { describe, expect, it } from "vitest";
import {
  buildLinkHostCommand,
  classifyLocalOutage,
  defaultTailnetNodeName,
  deriveLocalCapabilities,
  formatLinkPeerTarget,
  GRID_LINK_SCRIPT_URL,
  isTailnetHostAddress,
  normalizeAddHostAddress,
} from "./host-workflows";
import { narrowTailscaleSignal } from "./tailscale-signal";

describe("host-workflows", () => {
  it("builds the single SHL-233 link command using https://grid.hexokit.com/link with zero xk/shll.ai copy", () => {
    expect(GRID_LINK_SCRIPT_URL).toBe("https://grid.hexokit.com/link");
    expect(buildLinkHostCommand("https://grid-mac.tail1234.ts.net")).toBe(
      "curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-mac.tail1234.ts.net",
    );
    expect(buildLinkHostCommand("https://grid.example.com:8443")).toBe(
      "curl -fsSL https://grid.hexokit.com/link | sh -s -- https://grid.example.com:8443",
    );
    expect(formatLinkPeerTarget("https://Grid-Mac.tail1234.ts.net:443")).toBe(
      "grid-mac.tail1234.ts.net",
    );
  });

  it("normalizes bare *.ts.net names to HTTPS and rejects remote HTTP or embedded credentials", () => {
    expect(normalizeAddHostAddress("grid-build.tail1234.ts.net")).toBe(
      "https://grid-build.tail1234.ts.net",
    );
    expect(normalizeAddHostAddress("Grid-Build.tail1234.ts.net.")).toBe(
      "https://grid-build.tail1234.ts.net",
    );
    expect(normalizeAddHostAddress("https://grid.example.com/workspace/")).toBe(
      "https://grid.example.com",
    );
    expect(normalizeAddHostAddress("http://127.0.0.1:6133")).toBe("http://127.0.0.1:6133");
    expect(() => normalizeAddHostAddress("http://build.example.com")).toThrow(/https:\/\//i);
    expect(() => normalizeAddHostAddress("https://user:pass@grid.example.com")).toThrow(/credentials/i);
    expect(() => normalizeAddHostAddress("")).toThrow();

    expect(isTailnetHostAddress("grid-build.tail1234.ts.net")).toBe(true);
    expect(isTailnetHostAddress("https://grid-build.tail1234.ts.net")).toBe(true);
    expect(isTailnetHostAddress("https://grid.example.com")).toBe(false);
    expect(isTailnetHostAddress("ts.net")).toBe(false);
  });

  it("distinguishes outbound connectivity (canReachHosts) from callback readiness (canReceiveLinks)", () => {
    const waitingCert = narrowTailscaleSignal({
      state: "waiting_cert",
      enabled: true,
      canReachHosts: true,
      canReceiveLinks: false,
      fqdn: "grid-mac.tail1234.ts.net",
      canonicalUrl: "",
    });
    const waitCaps = deriveLocalCapabilities({ installed: true, state: "running" }, waitingCert);
    expect(waitCaps.canReachHosts).toBe(true);
    expect(waitCaps.canReceiveLinks).toBe(false);
    expect(waitCaps.reachLabel).toBe("Ready");
    expect(waitCaps.receiveLabel).toBe("Waiting for HTTPS cert");

    const ready = narrowTailscaleSignal({
      state: "ready",
      enabled: true,
      canReachHosts: true,
      canReceiveLinks: true,
      fqdn: "grid-mac.tail1234.ts.net",
      canonicalUrl: "https://grid-mac.tail1234.ts.net",
    });
    const readyCaps = deriveLocalCapabilities({ installed: true, state: "running" }, ready);
    expect(readyCaps.canReachHosts).toBe(true);
    expect(readyCaps.canReceiveLinks).toBe(true);

    const missingCaps = deriveLocalCapabilities({ installed: false }, null);
    expect(missingCaps.canReachHosts).toBe(false);
    expect(missingCaps.canReceiveLinks).toBe(false);
    expect(missingCaps.reachLabel).toBe("Needs local gridd");
  });

  it("classifies local gridd/tailnet outages separately from isolated offline remote VMs", () => {
    const ready = narrowTailscaleSignal({
      state: "ready",
      enabled: true,
      canReachHosts: true,
      canReceiveLinks: true,
      canonicalUrl: "https://grid-mac.tail1234.ts.net",
    });

    // Local transport healthy + remote VM unreachable -> NO local outage banner.
    expect(
      classifyLocalOutage({
        localDaemon: { installed: true, state: "running" },
        tailscale: ready,
        transportAvailable: true,
        hasTailnetHosts: true,
        failureClasses: ["remote_peer_unreachable"],
      }),
    ).toBeNull();

    // Local gridd stopped -> single local outage banner.
    expect(
      classifyLocalOutage({
        localDaemon: { installed: true, state: "stopped" },
        tailscale: null,
        transportAvailable: false,
        hasTailnetHosts: true,
      })?.kind,
    ).toBe("local_gridd_stopped");

    // Local gridd missing -> single local outage banner with install command.
    expect(
      classifyLocalOutage({
        localDaemon: { installed: false },
        tailscale: null,
        transportAvailable: false,
        hasTailnetHosts: true,
      })?.kind,
    ).toBe("local_gridd_missing");

    // Local transport restarted/dropped -> single local outage banner.
    expect(
      classifyLocalOutage({
        localDaemon: { installed: true, state: "running" },
        tailscale: ready,
        transportAvailable: false,
        hasTailnetHosts: true,
        failureClasses: ["local_transport_unavailable"],
      })?.kind,
    ).toBe("local_transport_down");

    // Tailscale off while tailnet hosts exist -> single local outage banner.
    expect(
      classifyLocalOutage({
        localDaemon: { installed: true, state: "running" },
        tailscale: narrowTailscaleSignal({ state: "off", enabled: false }),
        transportAvailable: true,
        hasTailnetHosts: true,
      })?.kind,
    ).toBe("local_tailnet_off");
  });

  it("derives grid- prefixed default tailnet node names", () => {
    expect(defaultTailnetNodeName("Studio Mac")).toBe("grid-studio-mac");
    expect(defaultTailnetNodeName("!!!")).toBe("grid-host");
  });
});
