import assert from "node:assert/strict";
import test from "node:test";

import {
  buildTransportApproveRequest,
  buildTransportRevokeRequest,
  buildTransportStatusRequest,
  classifyHostProbeFailure,
  classifyHostRoute,
  deriveLocalTransportStatus,
  descriptorIdentity,
  isAuthorizedTransportLogin,
  parseTransportDaemonStatus,
  resolveExtraTailnetSuffix,
  resolveTransportDescriptorPath,
  shouldBlockTailnetWithoutTransport,
  type HostTransportState,
} from "./tailnet-controller";
import type { TransportDescriptor } from "./tailnet-transport";

const SAMPLE_DESC: TransportDescriptor = {
  version: 1,
  protocol: "http-connect",
  address: "127.0.0.1:54321",
  proxyUrl: "http://127.0.0.1:54321",
  username: "grid-local",
  token: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  pid: 4242,
  daemonOrigin: "http://127.0.0.1:6133",
  startedAt: "2027-01-01T00:00:00Z",
  host: "127.0.0.1",
  port: 54321,
};

test("classifyHostRoute distinguishes loopback, tailnet, and direct independent HTTPS", () => {
  assert.equal(classifyHostRoute("http://127.0.0.1:6133"), "loopback");
  assert.equal(classifyHostRoute("http://localhost:6133"), "loopback");
  assert.equal(classifyHostRoute("https://vm-a.tail1234.ts.net"), "tailnet");
  assert.equal(classifyHostRoute("wss://vm-a.tail1234.ts.net/ws/grid/terminals"), "tailnet");
  assert.equal(classifyHostRoute("https://direct.example.org"), "direct");
  assert.equal(classifyHostRoute("https://vm-a.corp.internal", "corp.internal"), "tailnet");
});

test("shouldBlockTailnetWithoutTransport fails closed on tailnet when descriptor is absent while preserving direct HTTPS and loopback", () => {
  assert.equal(shouldBlockTailnetWithoutTransport("https://vm-a.tail1234.ts.net/api/health", null), true);
  assert.equal(shouldBlockTailnetWithoutTransport("wss://vm-a.tail1234.ts.net/ws/grid/terminals", null), true);
  assert.equal(shouldBlockTailnetWithoutTransport("https://direct.example.org/api/health", null), false);
  assert.equal(shouldBlockTailnetWithoutTransport("http://127.0.0.1:6133/api/health", null), false);
  assert.equal(shouldBlockTailnetWithoutTransport("grid-app://ui/", null), false);
  assert.equal(shouldBlockTailnetWithoutTransport("https://vm-a.tail1234.ts.net/api/health", SAMPLE_DESC), false);
});

test("descriptorIdentity detects port, token, and PID rotations", () => {
  assert.equal(descriptorIdentity(null), "");
  const id1 = descriptorIdentity(SAMPLE_DESC);
  const id2 = descriptorIdentity({ ...SAMPLE_DESC, port: 54322, address: "127.0.0.1:54322" });
  const id3 = descriptorIdentity({ ...SAMPLE_DESC, token: "f".repeat(64) });
  assert.notEqual(id1, id2);
  assert.notEqual(id1, id3);
});

test("buildTransportApproveRequest, Revoke, and Status emit API v2 + token headers without browser headers", () => {
  const approve = buildTransportApproveRequest(SAMPLE_DESC, "https://new-vm.tail1234.ts.net", "health_verify", 30);
  assert.ok(approve);
  assert.equal(approve.url, "http://127.0.0.1:6133/api/tailscale/transport/approve");
  assert.equal(approve.headers["X-Grid-Api-Version"], "2");
  assert.equal(approve.headers["X-Grid-Transport-Token"], SAMPLE_DESC.token);
  assert.equal("Origin" in approve.headers, false);
  assert.equal("Sec-Fetch-Site" in approve.headers, false);
  assert.deepEqual(JSON.parse(approve.body), {
    origin: "https://new-vm.tail1234.ts.net",
    purpose: "health_verify",
    ttl_seconds: 30,
  });

  const revoke = buildTransportRevokeRequest(SAMPLE_DESC, "https://new-vm.tail1234.ts.net");
  assert.ok(revoke);
  assert.equal(revoke.url, "http://127.0.0.1:6133/api/tailscale/transport/revoke");
  assert.equal(revoke.headers["X-Grid-Transport-Token"], SAMPLE_DESC.token);

  const statusReq = buildTransportStatusRequest(SAMPLE_DESC);
  assert.ok(statusReq);
  assert.equal(statusReq.url, "http://127.0.0.1:6133/api/tailscale/transport/status");
  assert.equal(statusReq.headers["X-Grid-Api-Version"], "2");

  assert.equal(buildTransportApproveRequest({ ...SAMPLE_DESC, daemonOrigin: undefined }, "https://a.ts.net"), null);
});

test("isAuthorizedTransportLogin denies guests and offline views while authorizing trusted host views and main process", () => {
  const authInfo = { isProxy: true, host: "127.0.0.1", port: 54321 };
  assert.equal(
    isAuthorizedTransportLogin(authInfo, SAMPLE_DESC, {
      isGuest: true,
      isMainProcess: false,
      hostId: "host_aaaaaaaaaaaa",
      offlineHostId: "__offline__",
    }),
    null,
  );
  assert.equal(
    isAuthorizedTransportLogin(authInfo, SAMPLE_DESC, {
      isGuest: false,
      isMainProcess: false,
      hostId: "__offline__",
      offlineHostId: "__offline__",
    }),
    null,
  );
  assert.deepEqual(
    isAuthorizedTransportLogin(authInfo, SAMPLE_DESC, {
      isGuest: false,
      isMainProcess: false,
      hostId: "host_aaaaaaaaaaaa",
      offlineHostId: "__offline__",
    }),
    { username: SAMPLE_DESC.username, password: SAMPLE_DESC.token },
  );
  assert.deepEqual(
    isAuthorizedTransportLogin(authInfo, SAMPLE_DESC, {
      isGuest: false,
      isMainProcess: true,
      hostId: null,
      offlineHostId: "__offline__",
    }),
    { username: SAMPLE_DESC.username, password: SAMPLE_DESC.token },
  );
});

test("deriveLocalTransportStatus reports single local failure for tailnet hosts while keeping direct HTTPS and isolated peer outages separate", () => {
  const hosts = [
    { id: "host_a", url: "https://vm-a.tail1234.ts.net" },
    { id: "host_b", url: "https://vm-b.tail1234.ts.net" },
    { id: "host_direct", url: "https://direct.example.org" },
    { id: "host_local", url: "http://127.0.0.1:6133" },
  ];

  // 1. Local gridd down -> ONE local failure, affects only the 2 tailnet hosts, never leaks token.
  const down = deriveLocalTransportStatus({
    descriptor: null,
    daemonStatus: null,
    restarting: false,
    generation: 1,
    hosts,
    hostStates: new Map(),
  });
  assert.equal(down.phase, "unavailable");
  assert.equal(down.available, false);
  assert.equal(down.affectedHostCount, 2);
  assert.equal(down.hosts.host_a.status, "local_unavailable");
  assert.equal(down.hosts.host_b.status, "local_unavailable");
  assert.equal(down.hosts.host_direct.status, "connected");
  assert.equal(down.hosts.host_local.status, "connected");
  assert.equal(JSON.stringify(down).includes(SAMPLE_DESC.token), false);

  // 2. Local gridd ready, Host B has an isolated VM outage -> phase stays "ready", Host A stays "connected".
  const hostStates = new Map<string, HostTransportState>([
    [
      "host_a",
      { hostId: "host_a", url: hosts[0].url, route: "tailnet", status: "connected", generation: 2 },
    ],
    [
      "host_b",
      {
        hostId: "host_b",
        url: hosts[1].url,
        route: "tailnet",
        status: "disconnected",
        failureClass: "remote_peer_unreachable",
        error: "Host B unreachable",
        generation: 2,
      },
    ],
  ]);
  const readyDaemon = parseTransportDaemonStatus({
    available: true,
    ready: true,
    can_reach_hosts: true,
    can_receive_links: false,
    tailscale_state: "ready",
  });
  const isolated = deriveLocalTransportStatus({
    descriptor: SAMPLE_DESC,
    daemonStatus: readyDaemon,
    restarting: false,
    generation: 2,
    hosts,
    hostStates,
  });
  assert.equal(isolated.phase, "ready");
  assert.equal(isolated.canReachHosts, true);
  assert.equal(isolated.canReceiveLinks, false);
  assert.equal(isolated.affectedHostCount, 0);
  assert.equal(isolated.hosts.host_a.status, "connected");
  assert.equal(isolated.hosts.host_b.status, "disconnected");
  assert.equal(isolated.hosts.host_b.failureClass, "remote_peer_unreachable");
  assert.equal(JSON.stringify(isolated).includes(SAMPLE_DESC.token), false);

  // 3. Local gridd restarting -> single restarting phase, tailnet hosts reconnecting, direct unaffected.
  const restarting = deriveLocalTransportStatus({
    descriptor: SAMPLE_DESC,
    daemonStatus: readyDaemon,
    restarting: true,
    generation: 3,
    hosts,
    hostStates,
  });
  assert.equal(restarting.phase, "restarting");
  assert.equal(restarting.affectedHostCount, 2);
  assert.equal(restarting.hosts.host_a.status, "reconnecting");
  assert.equal(restarting.hosts.host_b.status, "reconnecting");
  assert.equal(restarting.hosts.host_direct.status, "connected");
});

test("resolveTransportDescriptorPath, resolveExtraTailnetSuffix, and classifyHostProbeFailure", () => {
  assert.equal(
    resolveTransportDescriptorPath({ GRID_TAILNET_TRANSPORT_PATH: "/tmp/custom.json" }, "/home/u"),
    "/tmp/custom.json",
  );
  assert.equal(
    resolveTransportDescriptorPath({ XDG_STATE_HOME: "/tmp/st" }, "/home/u"),
    "/tmp/st/grid/tailnet-transport.json",
  );
  assert.equal(resolveExtraTailnetSuffix({ GRID_TAILNET_EXTRA_SUFFIX: "corp.ts" }), "corp.ts");

  assert.deepEqual(
    classifyHostProbeFailure("ERR_PROXY_CONNECTION_FAILED", "tailnet", true),
    { status: "local_unavailable", failureClass: "local_transport_unavailable", isLocalFailure: true },
  );
  assert.deepEqual(
    classifyHostProbeFailure("ERR_TUNNEL_CONNECTION_FAILED", "tailnet", true),
    { status: "disconnected", failureClass: "remote_peer_unreachable", isLocalFailure: false },
  );
  assert.deepEqual(
    classifyHostProbeFailure("ERR_CERT_AUTHORITY_INVALID", "tailnet", true),
    { status: "cert_error", failureClass: "tls_certificate_error", isLocalFailure: false },
  );
  assert.deepEqual(
    classifyHostProbeFailure("ECONNREFUSED", "direct", false),
    { status: "disconnected", failureClass: "local_transport_unavailable", isLocalFailure: false },
  );
});
