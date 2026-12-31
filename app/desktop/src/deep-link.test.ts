import assert from "node:assert/strict";
import test from "node:test";
import {
  extractDeepLinkFromArgv,
  resolveDeepLink,
  resolveDeepLinkOutcome,
  validateSpaDeepLinkRoute,
} from "./deep-link";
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
      url: "https://beta.example.org:8443",
    },
  ],
};

test("validateSpaDeepLinkRoute accepts pure-Grid SPA routes and rejects unsafe paths", () => {
  assert.equal(validateSpaDeepLinkRoute("/"), "/");
  assert.equal(validateSpaDeepLinkRoute("/tab_7kf3m9x2qp4d"), "/tab_7kf3m9x2qp4d");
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
    "/_grid/tab_7kf3m9x2qp4d",
    "/tab_short",
    "/tab_7kf3m9x2qp4d/extra",
    "/board/conductors",
  ]) {
    assert.equal(validateSpaDeepLinkRoute(bad), null, bad);
  }
});

test("resolveDeepLink handles canonical HTTPS Tab URLs, strict grid://open, and internal SPA routes", () => {
  assert.deepEqual(
    resolveDeepLink("https://alpha-canon.tail1234.ts.net/tab_7kf3m9x2qp4d", HOSTS),
    { hostId: "h1", route: "/tab_7kf3m9x2qp4d" },
  );

  assert.deepEqual(
    resolveDeepLink("https://beta.example.org:8443/tab_4vn8p2w6ry9z", HOSTS),
    { hostId: "h2", route: "/tab_4vn8p2w6ry9z" },
  );

  assert.deepEqual(
    resolveDeepLink(
      "grid://open?url=https%3A%2F%2Falpha-canon.tail1234.ts.net%2Ftab_7kf3m9x2qp4d",
      HOSTS,
    ),
    { hostId: "h1", route: "/tab_7kf3m9x2qp4d" },
  );

  assert.deepEqual(
    resolveDeepLink(
      "grid://open?url=https%3A%2F%2Fbeta.example.org%3A8443%2Ftab_4vn8p2w6ry9z",
      HOSTS,
    ),
    { hostId: "h2", route: "/tab_4vn8p2w6ry9z" },
  );

  assert.deepEqual(
    resolveDeepLink("grid://host/alpha/workspace/ws_1/tab_2#sfc_1", HOSTS),
    { hostId: "h1", route: "/workspace/ws_1/tab_2#sfc_1" },
  );

  assert.deepEqual(
    resolveDeepLink("https://alpha.tail1234.ts.net/plan/plan-1?settings=hosts", HOSTS),
    { hostId: "h1", route: "/plan/plan-1?settings=hosts" },
  );
});

test("resolveDeepLinkOutcome distinguishes unregistered origins vs invalid targets without active-host fallback", () => {
  const unregOpen = resolveDeepLinkOutcome(
    "grid://open?url=https%3A%2F%2Funknown.example.org%2Ftab_7kf3m9x2qp4d",
    HOSTS,
  );
  assert.equal(unregOpen.ok, false);
  if (!unregOpen.ok) {
    assert.equal(unregOpen.reason, "unregistered_origin");
    assert.equal(unregOpen.origin, "https://unknown.example.org");
  }

  const unregHttps = resolveDeepLinkOutcome("https://external.example.com/tab_7kf3m9x2qp4d", HOSTS);
  assert.equal(unregHttps.ok, false);
  if (!unregHttps.ok) {
    assert.equal(unregHttps.reason, "unregistered_origin");
    assert.equal(unregHttps.origin, "https://external.example.com");
  }

  for (const bad of [
    "javascript:alert(1)",
    "file:///etc/passwd",
    "vscode://file/tmp/a",
    "https://user:pass@alpha.tail1234.ts.net/tab_7kf3m9x2qp4d",
    "grid://host/alpha//evil.com",
    "grid://host/alpha/workspace/../secret",
    "grid://open?url=file%3A%2F%2F%2Fetc%2Fpasswd",
    "grid://open?url=javascript%3Aalert(1)",
    "grid://open?url=http%3A%2F%2Falpha.tail1234.ts.net%2Ftab_7kf3m9x2qp4d",
    "grid://open?url=https%3A%2F%2Falpha.tail1234.ts.net%2Fworkspace%2Fws_1",
    "grid://open?url=https%3A%2F%2Falpha.tail1234.ts.net%2F_grid%2Ftab_7kf3m9x2qp4d",
    "grid://open?url=https%3A%2F%2Fshort%2Ftab_7kf3m9x2qp4d",
    "grid://open?url=https%3A%2F%2F10.0.0.5%2Ftab_7kf3m9x2qp4d",
    "grid://open?url=https%3A%2F%2Falpha.tail1234.ts.net%2Ftab_7kf3m9x2qp4d&redirect=https%3A%2F%2Fevil.example.com",
    "grid://open/extra?url=https%3A%2F%2Falpha.tail1234.ts.net%2Ftab_7kf3m9x2qp4d",
    "grid://open?url=https%3A%2F%2Falpha.tail1234.ts.net%2Ftab_7kf3m9x2qp4d#frag",
    "grid://unknown/foo",
  ]) {
    const out = resolveDeepLinkOutcome(bad, HOSTS);
    assert.equal(out.ok, false, bad);
    if (!out.ok) {
      assert.equal(out.reason, "invalid_url", bad);
    }
    assert.equal(resolveDeepLink(bad, HOSTS), null, bad);
  }
});

test("extractDeepLinkFromArgv returns first grid:// or canonical Tab URL argument and ignores flags", () => {
  assert.equal(
    extractDeepLinkFromArgv([
      "/usr/bin/grid-desktop",
      "--bundled-ui",
      "grid://open?url=https%3A%2F%2Falpha.tail1234.ts.net%2Ftab_7kf3m9x2qp4d",
    ]),
    "grid://open?url=https%3A%2F%2Falpha.tail1234.ts.net%2Ftab_7kf3m9x2qp4d",
  );
  assert.equal(
    extractDeepLinkFromArgv([
      "/usr/bin/grid-desktop",
      "https://alpha.tail1234.ts.net/tab_7kf3m9x2qp4d",
    ]),
    "https://alpha.tail1234.ts.net/tab_7kf3m9x2qp4d",
  );
  assert.equal(
    extractDeepLinkFromArgv(["/usr/bin/grid-desktop", "--no-sandbox"]),
    null,
  );
});
