import { afterEach, describe, expect, it, vi } from "vitest";
import {
  GRID_API_VERSION_HEADER,
  HostConnectionBlockedError,
  OFFLINE_HOST_SENTINEL,
  checkServerApiCompatibility,
  classifyConnectionError,
  clearAllHostAuthTokensForTest,
  clearHostAuthToken,
  connectToBoundHost,
  getActiveHostConnection,
  getHostAuthToken,
  hostFetch,
  hostKeyForConnection,
  hostStorageKey,
  resetActiveHostConnectionForTest,
  resolveHostHttpUrl,
  resolveHostWsUrl,
  setActiveHostConnection,
  setHostAuthToken,
  submitHostAuthToken,
  type HostConnection,
} from "./host-connection";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  clearAllHostAuthTokensForTest();
  resetActiveHostConnectionForTest();
  vi.restoreAllMocks();
});

function bundledConn(overrides: Partial<HostConnection> = {}): HostConnection {
  return {
    hostId: "h1",
    durableHostId: "host_y8m4k2qx7n3p",
    name: "host-a",
    origin: "http://127.0.0.1:21001",
    wsOrigin: "ws://127.0.0.1:21001",
    canonicalUrl: null,
    mode: "bundled",
    negotiatedApiVersion: 2,
    health: { status: "ok" },
    status: "connected",
    error: null,
    errorCode: null,
    ...overrides,
  };
}

describe("host-connection", () => {
  it("resolves HTTP and WS URLs per host while preserving viewer-mode relative paths", () => {
    const viewer = getActiveHostConnection();
    expect(viewer.mode).toBe("viewer");
    expect(resolveHostHttpUrl("/api/health", viewer)).toBe("/api/health");

    const hostA = bundledConn({ hostId: "h1", origin: "http://127.0.0.1:21001", wsOrigin: "ws://127.0.0.1:21001" });
    const hostB = bundledConn({ hostId: "h2", origin: "https://host-b.ts.net", wsOrigin: "wss://host-b.ts.net" });

    expect(resolveHostHttpUrl("/api/grid/workspace", hostA)).toBe("http://127.0.0.1:21001/api/grid/workspace");
    expect(resolveHostHttpUrl("/api/grid/workspace", hostB)).toBe("https://host-b.ts.net/api/grid/workspace");
    expect(resolveHostWsUrl("/ws/grid/terminals", hostA)).toBe("ws://127.0.0.1:21001/ws/grid/terminals");
    expect(resolveHostWsUrl("/ws/state", hostB)).toBe("wss://host-b.ts.net/ws/state");

    expect(hostKeyForConnection(hostA)).toBe("h1");
    expect(hostKeyForConnection(hostB)).toBe("h2");
    expect(hostStorageKey("grid-server", viewer)).toBe("grid-server");
    expect(hostStorageKey("grid-server", hostA)).toBe("grid:host:h1:grid-server");
    expect(hostStorageKey("grid-server", hostB)).toBe("grid:host:h2:grid-server");
  });

  it("negotiates API v2 and rejects legacy v1 and mismatched servers", () => {
    expect(checkServerApiCompatibility({ current: 2, min: 2, max: 2 })).toEqual({
      ok: true,
      negotiated: 2,
    });
    expect(checkServerApiCompatibility(undefined).ok).toBe(false);
    expect(checkServerApiCompatibility({ current: 1, min: 1, max: 1 }).ok).toBe(false);
    expect(checkServerApiCompatibility({ current: 99, min: 99, max: 99 }).ok).toBe(false);
  });

  it("classifies TLS cert errors and fails closed in connectToBoundHost", async () => {
    expect(
      classifyConnectionError(
        Object.assign(new TypeError("fetch failed"), {
          cause: Object.assign(new Error("self-signed certificate"), {
            code: "DEPTH_ZERO_SELF_SIGNED_CERT",
          }),
        }),
      ).status,
    ).toBe("cert_error");

    globalThis.fetch = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
    const conn = await connectToBoundHost(
      {
        mode: "bundled",
        hostId: "h-tls",
        name: "tls-bad",
        origin: "https://127.0.0.1:29999",
      },
      async () => ({
        ok: false,
        certError: true,
        errorCode: "ERR_CERT_AUTHORITY_INVALID",
        error: "TLS certificate untrusted (ERR_CERT_AUTHORITY_INVALID)",
      }),
    );

    expect(conn.status).toBe("cert_error");
    expect(conn.errorCode).toBe("ERR_CERT_AUTHORITY_INVALID");
    await expect(hostFetch("/api/grid/workspace", undefined, conn)).rejects.toBeInstanceOf(
      HostConnectionBlockedError,
    );
  });

  it("handles offline bindings and incompatible /api/health versions fail-closed", async () => {
    const offline = await connectToBoundHost({
      mode: "bundled",
      hostId: OFFLINE_HOST_SENTINEL,
      name: null,
      origin: null,
    });
    expect(offline.status).toBe("offline");
    await expect(hostFetch("/api/health", undefined, offline)).rejects.toBeInstanceOf(
      HostConnectionBlockedError,
    );

    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          status: "ok",
          hostname: "host-future",
          api: { current: 99, min: 99, max: 99, header: GRID_API_VERSION_HEADER },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    const incompat = await connectToBoundHost({
      mode: "bundled",
      hostId: "h-future",
      name: "future",
      origin: "http://127.0.0.1:21009",
    });
    expect(incompat.status).toBe("version_incompatible");
    expect(incompat.negotiatedApiVersion).toBeNull();
    await expect(hostFetch("/api/grid/pages", { method: "POST" }, incompat)).rejects.toBeInstanceOf(
      HostConnectionBlockedError,
    );
  });

  it("injects X-Grid-Api-Version on POST /api/* and transitions to version_incompatible on HTTP 426", async () => {
    const conn = bundledConn();
    setActiveHostConnection(conn);

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          error: "incompatible client API version 1",
          code: "incompatible_api_version",
        }),
        { status: 426, headers: { "Content-Type": "application/json" } },
      ),
    );
    globalThis.fetch = fetchMock;

    const res = await hostFetch(
      "/api/grid/pages",
      { method: "POST", body: JSON.stringify({ title: "S", expected_rev: 1 }) },
      conn,
    );
    expect(res.status).toBe(426);

    const sentHeaders = new Headers((fetchMock.mock.calls[0]?.[1] as RequestInit).headers);
    expect(sentHeaders.get(GRID_API_VERSION_HEADER)).toBe("2");
    expect(getActiveHostConnection().status).toBe("version_incompatible");
    expect(getActiveHostConnection().errorCode).toBe("incompatible_api_version");
  });

  it("handles HTTP 401 auth_required recovery with strictly in-memory host-scoped bearer tokens", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.endsWith("/api/health")) {
        return new Response(JSON.stringify({ status: "ok", api: { current: 2, min: 2, max: 2 } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      const auth = new Headers(init?.headers).get("Authorization");
      if (auth === "Bearer secret-token-A") {
        return new Response(JSON.stringify({ id: "host_a" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "authentication required" }), { status: 401 });
    });
    globalThis.fetch = fetchMock as typeof fetch;

    const connA = await connectToBoundHost({
      mode: "bundled",
      hostId: "hA",
      name: "host-a",
      origin: "http://127.0.0.1:21001",
    });
    expect(connA.status).toBe("auth_required");
    await expect(hostFetch("/api/grid/workspace", undefined, connA)).rejects.toBeInstanceOf(
      HostConnectionBlockedError,
    );

    const recovered = await submitHostAuthToken("secret-token-A", connA);
    expect(recovered.status).toBe("connected");
    expect(getHostAuthToken("hA")).toBe("secret-token-A");
    expect(getHostAuthToken("hB")).toBeNull();

    // Token is never leaked to another host origin.
    const hostBConn = bundledConn({ hostId: "hB", origin: "http://127.0.0.1:21002" });
    await hostFetch("/api/grid/workspace", undefined, hostBConn);
    const lastCallInit = fetchMock.mock.calls[fetchMock.mock.calls.length - 1]?.[1] as RequestInit | undefined;
    expect(new Headers(lastCallInit?.headers).get("Authorization")).toBeNull();

    // Clearing removes token from memory.
    clearHostAuthToken("hA");
    expect(getHostAuthToken("hA")).toBeNull();
  });
});
