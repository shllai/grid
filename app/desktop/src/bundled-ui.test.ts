/**
 * node:test suite for bundled-ui pure helpers (run via `just test-desktop-unit`).
 */
import assert from "node:assert/strict";
import test from "node:test";
import { mkdtempSync, mkdirSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  BUNDLED_UI_ORIGIN,
  OFFLINE_HOST_ID,
  OFFLINE_SHELL_ROUTE,
  bundledOfflineRouteUrl,
  bundledUiCspHeader,
  bundledUiRouteUrl,
  hasBundledUiIndex,
  isAllowedBundledOutboundUrl,
  isBoundHostAuthTarget,
  isBundledUiMainFrame,
  isBundledUiOrigin,
  resolveBundledAssetRequest,
  resolveBundledUiDir,
  resolveBundledUiEnabled,
  resolveEffectiveBundledUi,
  shouldStripBundledWsHeaders,
  validateBundledHostBinding,
} from "./bundled-ui";

function makeUiFixture(): { root: string; outsideFile: string } {
  const base = mkdtempSync(join(tmpdir(), "grid-bundled-ui-"));
  const root = join(base, "ui");
  mkdirSync(join(root, "assets"), { recursive: true });
  writeFileSync(join(root, "index.html"), "<!doctype html><html><body>grid</body></html>", "utf8");
  writeFileSync(join(root, "assets", "main-abc.js"), "console.log('ok');", "utf8");
  writeFileSync(join(root, "assets", "main-abc.css"), "body{}", "utf8");

  const outsideFile = join(base, "secret.txt");
  writeFileSync(outsideFile, "TOP_SECRET", "utf8");
  return { root, outsideFile };
}

test("resolveBundledUiEnabled honors CLI > env > pref precedence and resolveEffectiveBundledUi degrades when unstaged", () => {
  assert.equal(resolveBundledUiEnabled([], {}, false), false);
  assert.equal(resolveBundledUiEnabled([], {}, true), true);
  assert.equal(resolveBundledUiEnabled([], { GRID_DESKTOP_BUNDLED_UI: "1" }, false), true);
  assert.equal(resolveBundledUiEnabled([], { GRID_DESKTOP_BUNDLED_UI: "true" }, false), true);
  assert.equal(resolveBundledUiEnabled([], { GRID_DESKTOP_BUNDLED_UI: "0" }, true), false);
  assert.equal(resolveBundledUiEnabled([], { GRID_DESKTOP_BUNDLED_UI: "false" }, true), false);
  assert.equal(resolveBundledUiEnabled(["--bundled-ui"], { GRID_DESKTOP_BUNDLED_UI: "0" }, false), true);
  assert.equal(resolveBundledUiEnabled(["--no-bundled-ui"], { GRID_DESKTOP_BUNDLED_UI: "1" }, true), false);
  assert.equal(resolveBundledUiEnabled(["--bundled-ui", "--no-bundled-ui"], {}, true), false);
  assert.equal(resolveBundledUiEnabled(["--no-bundled-ui", "--bundled-ui"], {}, false), true);

  // resolveEffectiveBundledUi degrades gracefully when unstaged unless forced.
  assert.deepEqual(resolveEffectiveBundledUi([], {}, true, false), {
    enabled: false,
    explicitForce: false,
  });
  assert.deepEqual(resolveEffectiveBundledUi([], {}, true, true), {
    enabled: true,
    explicitForce: false,
  });
  assert.deepEqual(resolveEffectiveBundledUi(["--bundled-ui"], {}, true, false), {
    enabled: true,
    explicitForce: true,
  });
  assert.deepEqual(resolveEffectiveBundledUi(["--no-bundled-ui"], {}, true, true), {
    enabled: false,
    explicitForce: false,
  });
});

test("resolveBundledUiDir honors GRID_DESKTOP_UI_DIR and hasBundledUiIndex checks index.html", () => {
  const { root } = makeUiFixture();
  assert.equal(resolveBundledUiDir("/app/dist", {}), join("/app/dist", "ui"));
  assert.equal(resolveBundledUiDir("/app/dist", { GRID_DESKTOP_UI_DIR: root }), root);
  assert.equal(hasBundledUiIndex(root), true);
  assert.equal(hasBundledUiIndex(join(root, "missing")), false);
});

test("resolveBundledAssetRequest serves index.html, SPA routes, and hashed assets", () => {
  const { root } = makeUiFixture();

  const rootRes = resolveBundledAssetRequest(root, "grid-app://ui/");
  assert.equal(rootRes.kind, "file");
  if (rootRes.kind === "file") {
    assert.equal(rootRes.mimeType, "text/html; charset=utf-8");
    assert.equal(rootRes.isHtml, true);
    assert.equal(rootRes.cacheControl, "no-store");
  }

  const spaRes = resolveBundledAssetRequest(root, "grid-app://ui/workspace/shared-ws/dev");
  assert.equal(spaRes.kind, "file");
  if (spaRes.kind === "file") {
    assert.equal(spaRes.isHtml, true);
    assert.equal(spaRes.cacheControl, "no-store");
  }

  const tabRes = resolveBundledAssetRequest(root, "grid-app://ui/tab_7kf3m9x2qp4d");
  assert.equal(tabRes.kind, "file");
  if (tabRes.kind === "file") {
    assert.equal(tabRes.isHtml, true);
    assert.equal(tabRes.cacheControl, "no-store");
  }

  const badTabRes = resolveBundledAssetRequest(root, "grid-app://ui/_grid/tab_7kf3m9x2qp4d");
  assert.equal(badTabRes.kind, "error");

  const jsRes = resolveBundledAssetRequest(root, "grid-app://ui/assets/main-abc.js", "HEAD");
  assert.equal(jsRes.kind, "file");
  if (jsRes.kind === "file") {
    assert.equal(jsRes.mimeType, "application/javascript; charset=utf-8");
    assert.equal(jsRes.isHtml, false);
    assert.match(jsRes.cacheControl, /immutable/);
  }
});

test("resolveBundledAssetRequest blocks traversal, symlinks, non-GET/HEAD, and virtual backend paths", () => {
  const { root, outsideFile } = makeUiFixture();
  symlinkSync(outsideFile, join(root, "assets", "escape.js"));

  for (const badUrl of [
    "grid-app://ui/../../etc/passwd",
    "grid-app://ui/etc/passwd",
    "grid-app://ui/%2e%2e/%2e%2e/secret.txt",
    "grid-app://ui/assets/../index.html",
    "grid-app://ui/assets\\main-abc.js",
    "grid-app://ui/assets/escape.js",
    "grid-app://ui/assets/missing.js",
    "grid-app://ui/favicon.png",
    "grid-app://ui/api/health",
    "grid-app://ui/api/grid/workspace",
    "grid-app://ui/ws/state",
    "grid-app://ui/ws/grid/terminals",
    "grid-app://ui/proxy/123",
    "grid-app://ui/code/foo",
    "grid-app://ui/present/ws/hash",
    "grid-app://ui/files/readme.md",
    "grid-app://ui/mcp",
    "grid-app://other/index.html",
    "https://ui/index.html",
  ]) {
    const res = resolveBundledAssetRequest(root, badUrl);
    assert.equal(res.kind, "error", `expected error for ${badUrl}`);
    if (res.kind === "error") assert.equal(res.status, 404);
  }

  const postRes = resolveBundledAssetRequest(root, "grid-app://ui/", "POST");
  assert.equal(postRes.kind, "error");
  if (postRes.kind === "error") assert.equal(postRes.status, 405);
});

test("CSP and origin/main-frame checks enforce strict bundled boundary", () => {
  const offlineCsp = bundledUiCspHeader();
  assert.match(offlineCsp, /script-src 'self'/);
  assert.doesNotMatch(offlineCsp, /unsafe-eval/);
  assert.match(offlineCsp, /frame-src 'none'/);

  const boundCsp = bundledUiCspHeader({ allowHostFrames: true });
  assert.match(boundCsp, /script-src 'self'/);
  assert.match(boundCsp, /frame-src http: https:/);

  assert.equal(bundledUiRouteUrl("/workspace/a"), `${BUNDLED_UI_ORIGIN}/workspace/a`);
  assert.equal(isBundledUiOrigin("grid-app://ui/workspace/a"), true);
  assert.equal(isBundledUiOrigin("grid-app://other/"), false);
  assert.equal(isBundledUiOrigin("https://example.com/"), false);
  assert.equal(isBundledUiMainFrame("grid-app://ui/", true), true);
  assert.equal(isBundledUiMainFrame("grid-app://ui/", false), false);
  assert.equal(isBundledUiMainFrame("https://evil.test/", true), false);
});

test("validateBundledHostBinding enforces view host binding and blocks offline host-scoped writes", () => {
  assert.deepEqual(validateBundledHostBinding("h1", "h1", { requireExplicitHostId: true }), {
    ok: true,
    hostId: "h1",
  });
  assert.equal(validateBundledHostBinding("h1", "h2", { requireExplicitHostId: true }).ok, false);
  assert.equal(validateBundledHostBinding("h1", undefined, { requireExplicitHostId: true }).ok, false);
  assert.equal(validateBundledHostBinding(null, "h1").ok, false);
  assert.equal(validateBundledHostBinding(OFFLINE_HOST_ID, OFFLINE_HOST_ID).ok, false);
  assert.deepEqual(
    validateBundledHostBinding(OFFLINE_HOST_ID, undefined, { allowOffline: true }),
    { ok: true, hostId: OFFLINE_HOST_ID },
  );
});

test("outbound confinement and WS header stripping scope strictly to the view's bound host", () => {
  const hostA = "http://127.0.0.1:21001";
  const hostACanonical = "https://host-a.ts.net";

  assert.equal(isAllowedBundledOutboundUrl("grid-app://ui/assets/main.js", hostA), true);
  assert.equal(isAllowedBundledOutboundUrl("http://127.0.0.1:21001/api/health", hostA), true);
  assert.equal(isAllowedBundledOutboundUrl("ws://127.0.0.1:21001/ws/grid/terminals", hostA), true);
  assert.equal(isAllowedBundledOutboundUrl("https://host-a.ts.net/api/health", hostA, hostACanonical), true);

  // Another host or offline view is blocked fail-closed.
  assert.equal(isAllowedBundledOutboundUrl("http://127.0.0.1:21002/api/health", hostA), false);
  assert.equal(isAllowedBundledOutboundUrl("ws://127.0.0.1:21002/ws/state", hostA), false);
  assert.equal(isAllowedBundledOutboundUrl("http://127.0.0.1:21001/api/health", null), false);

  // WS header strip applies only to bound host's state/terminal/gui WS paths, never /ws/tunnel or other hosts.
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21001/ws/state", hostA), true);
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21001/ws/grid/terminals", hostA), true);
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21001/ws/terminals", hostA), true);
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21001/ws/gui/host", hostA), true);
  assert.equal(shouldStripBundledWsHeaders("wss://host-a.ts.net/ws/state", hostA, hostACanonical), true);
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21001/ws/tunnel", hostA), false);
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21002/ws/state", hostA), false);
  assert.equal(shouldStripBundledWsHeaders("http://127.0.0.1:21001/api/health", hostA), false);
  assert.equal(shouldStripBundledWsHeaders("ws://127.0.0.1:21001/ws/state", null), false);

  assert.equal(isBoundHostAuthTarget("http://127.0.0.1:21001/api/grid/workspace", hostA, hostACanonical), true);
  assert.equal(isBoundHostAuthTarget("https://host-a.ts.net/api/grid/workspace", hostA, hostACanonical), true);
  assert.equal(isBoundHostAuthTarget("ws://127.0.0.1:21001/ws/state", hostA, hostACanonical), true);
  assert.equal(isBoundHostAuthTarget("http://127.0.0.1:21002/api/grid/workspace", hostA, hostACanonical), false);
  assert.equal(isBoundHostAuthTarget("grid-app://ui/", hostA, hostACanonical), false);
  assert.equal(isBoundHostAuthTarget("http://127.0.0.1:21001/api/grid/workspace", null), false);
});

test("offline shell boot routes to /workspace while preserving fail-closed isolation and CSP", () => {
  const { root } = makeUiFixture();

  assert.equal(OFFLINE_SHELL_ROUTE, "/workspace");
  assert.equal(bundledOfflineRouteUrl(), `${BUNDLED_UI_ORIGIN}/workspace`);
  assert.equal(bundledOfflineRouteUrl("/"), `${BUNDLED_UI_ORIGIN}/workspace`);
  assert.equal(bundledOfflineRouteUrl("/workspace"), `${BUNDLED_UI_ORIGIN}/workspace`);
  assert.equal(bundledOfflineRouteUrl("/?settings=remote"), `${BUNDLED_UI_ORIGIN}/workspace?settings=remote`);
  assert.equal(bundledOfflineRouteUrl("/workspace?settings=remote"), `${BUNDLED_UI_ORIGIN}/workspace?settings=remote`);

  // /workspace resolves to bundled index.html cleanly on offline boot.
  const wsRes = resolveBundledAssetRequest(root, bundledOfflineRouteUrl());
  assert.equal(wsRes.kind, "file");
  if (wsRes.kind === "file") {
    assert.equal(wsRes.mimeType, "text/html; charset=utf-8");
    assert.equal(wsRes.isHtml, true);
    assert.equal(wsRes.cacheControl, "no-store");
  }

  const wsQueryRes = resolveBundledAssetRequest(root, bundledOfflineRouteUrl("/workspace?settings=remote"));
  assert.equal(wsQueryRes.kind, "file");

  // Offline /workspace keeps fail-closed CSP, outbound network blocking, and host-scoped IPC denial.
  assert.match(bundledUiCspHeader({ allowHostFrames: false }), /frame-src 'none'/);
  assert.equal(isAllowedBundledOutboundUrl("grid-app://ui/workspace", null), true);
  assert.equal(isAllowedBundledOutboundUrl("grid-app://ui/assets/main-abc.js", null), true);
  assert.equal(isAllowedBundledOutboundUrl("http://127.0.0.1:6133/api/health", null), false);
  assert.equal(isAllowedBundledOutboundUrl("https://remote.ts.net/api/grid/workspace", null), false);
  assert.equal(isAllowedBundledOutboundUrl("ws://127.0.0.1:6133/ws/state", null), false);
  assert.equal(validateBundledHostBinding(OFFLINE_HOST_ID, OFFLINE_HOST_ID).ok, false);
  assert.deepEqual(
    validateBundledHostBinding(OFFLINE_HOST_ID, undefined, { allowOffline: true }),
    { ok: true, hostId: OFFLINE_HOST_ID },
  );
});
