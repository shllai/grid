import assert from "node:assert/strict";
import test from "node:test";
import { extractDeepLinkFromArgv, resolveDeepLink, validateSpaDeepLinkRoute } from "./deep-link";
import type { HostList } from "./hosts";

const HOSTS: HostList = {
  version: 1,
  activeId: "h1",
  hosts: [
    {
      id: "h1",
      name: "alpha",
      url: "https://alpha.tail1234.ts.net",
      canonicalUrl: "https://alpha-canon.tail1234.ts.net",
    },
    {
      id: "h2",
      name: "beta-vm",
      url: "http://127.0.0.1:41001",
    },
  ],
};

test("validateSpaDeepLinkRoute accepts pure-Grid SPA routes and rejects unsafe paths", () => {
  assert.equal(validateSpaDeepLinkRoute("/"), "/");
  assert.equal(validateSpaDeepLinkRoute("/workspace/ws_1"), "/workspace/ws_1");
  assert.equal(
    validateSpaDeepLinkRoute("/workspace/ws_1/tab_1?settings=general#sfc_01"),
    "/workspace/ws_1/tab_1?settings=general#sfc_01",
  );
  assert.equal(validateSpaDeepLinkRoute("/plan/shl-175"), "/plan/shl-175");
  assert.equal(validateSpaDeepLinkRoute("/?settings=hosts"), "/?settings=hosts");

  for (const bad of [
    "",
    "workspace/ws_1",
    "//evil.example/workspace/ws_1",
    "/workspace/..\\etc",
    "/workspace/../admin",
    "/workspace/%2e%2e/admin",
    "/workspace/ws_1\x00",
    "/workspace/ws 1",
    "/api/health",
    "/unknown/route",
  ]) {
    assert.equal(validateSpaDeepLinkRoute(bad), null, bad);
  }
});

test("resolveDeepLink handles grid://host, grid://open, and canonical HTTP(S) URLs", () => {
  assert.deepEqual(
    resolveDeepLink("grid://host/alpha/workspace/ws_1/tab_2#sfc_1", HOSTS),
    { hostId: "h1", route: "/workspace/ws_1/tab_2#sfc_1" },
  );

  assert.deepEqual(
    resolveDeepLink("grid://host/h2/workspace/ws_9?settings=appearance", HOSTS),
    { hostId: "h2", route: "/workspace/ws_9?settings=appearance" },
  );

  assert.deepEqual(
    resolveDeepLink(
      "grid://open?url=https%3A%2F%2Falpha-canon.tail1234.ts.net%2Fworkspace%2Fws_3%2Ftab_4",
      HOSTS,
    ),
    { hostId: "h1", route: "/workspace/ws_3/tab_4" },
  );

  assert.deepEqual(
    resolveDeepLink("https://alpha.tail1234.ts.net/plan/plan-1?settings=hosts", HOSTS),
    { hostId: "h1", route: "/plan/plan-1?settings=hosts" },
  );
});

test("resolveDeepLink rejects unknown schemes, unregistered hosts, credentials, and traversal", () => {
  for (const bad of [
    "javascript:alert(1)",
    "file:///etc/passwd",
    "vscode://file/tmp/a",
    "https://unknown.example/workspace/ws_1",
    "https://user:pass@alpha.tail1234.ts.net/workspace/ws_1",
    "grid://host/missing/workspace/ws_1",
    "grid://host/alpha//evil.com",
    "grid://host/alpha/workspace/../secret",
    "grid://open?url=file:///etc/passwd",
    "grid://open?url=https://unknown.example/workspace/ws_1",
    "grid://unknown/foo",
  ]) {
    assert.equal(resolveDeepLink(bad, HOSTS), null, bad);
  }
});

test("extractDeepLinkFromArgv returns first grid:// argument and ignores flags", () => {
  assert.equal(
    extractDeepLinkFromArgv(["/usr/bin/grid-desktop", "--bundled-ui", "grid://host/alpha/workspace/ws_1"]),
    "grid://host/alpha/workspace/ws_1",
  );
  assert.equal(
    extractDeepLinkFromArgv(["/usr/bin/grid-desktop", "--no-sandbox"]),
    null,
  );
});
