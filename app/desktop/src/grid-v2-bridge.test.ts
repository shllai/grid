import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";

import {
  DESKTOP_GRID_V2_ACTIVATION_POINT,
  DESKTOP_GRID_V2_OFFLINE_HOST_ID,
  aggregateDesktopWaitingV2,
  buildDesktopV2Headers,
  buildV2WebGuestIdentity,
  buildV2WebGuestKey,
  emptyDesktopHostV2Registry,
  getDesktopHostV2State,
  negotiateDesktopHostV2,
  parseV2HostStateReport,
  parseV2TabAddressPayload,
  parseV2WebGuestPayload,
  removeDesktopHostV2Everywhere,
  removeDesktopWindowV2,
  switchDesktopWindowHostV2,
  upsertDesktopHostV2State,
  validateV2MoveBridgeRequest,
} from "./grid-v2-bridge.js";

const fixturesDir = join(__dirname, "..", "..", "..", "configs", "fixtures", "grid-v2");

function readFixture<T>(name: string): T {
  return JSON.parse(readFileSync(join(fixturesDir, name), "utf8")) as T;
}

test("negotiateDesktopHostV2 enforces API v2 compatibility, host_<12>, and strict canonical origin", () => {
  const apiFixture = readFixture<{
    server_info: { current: number; min: number; max: number; header: string };
  }>("api-version.json");

  const okWithOrigin = negotiateDesktopHostV2({
    status: "ok",
    host_id: "host_y8m4k2qx7n3p",
    canonical_url: "https://hk-aws-01.bat-ordinal.ts.net",
    api: apiFixture.server_info,
  });
  assert.deepEqual(okWithOrigin, {
    ok: true,
    negotiatedApiVersion: 2,
    durableHostId: "host_y8m4k2qx7n3p",
    canonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
  });

  // Host without registered origin (or non-canonical HTTP origin) degrades canonicalOrigin to null (ID-only fallback)
  const okNoOrigin = negotiateDesktopHostV2({
    status: "ok",
    host_id: "host_9p3n7xq2k4m8",
    canonical_url: "http://127.0.0.1:6133",
    api: apiFixture.server_info,
  });
  assert.deepEqual(okNoOrigin, {
    ok: true,
    negotiatedApiVersion: 2,
    durableHostId: "host_9p3n7xq2k4m8",
    canonicalOrigin: null,
  });

  // v1 server is rejected with 426 incompatible_api_version (no v1 fallback)
  const v1Rejected = negotiateDesktopHostV2({
    status: "ok",
    host_id: "host_y8m4k2qx7n3p",
    api: { current: 1, min: 1, max: 1, header: "X-Grid-Api-Version" },
  });
  assert.equal(v1Rejected.ok, false);
  if (!v1Rejected.ok) {
    assert.equal(v1Rejected.status, 426);
    assert.equal(v1Rejected.code, "incompatible_api_version");
  }

  // Legacy ws_ or missing host_id is rejected
  const badHostId = negotiateDesktopHostV2({
    status: "ok",
    host_id: "ws_y8m4k2qx7n3p",
    api: apiFixture.server_info,
  });
  assert.equal(badHostId.ok, false);
  if (!badHostId.ok) {
    assert.equal(badHostId.status, 400);
    assert.equal(badHostId.code, "invalid_request");
  }

  assert.deepEqual(buildDesktopV2Headers(), { "X-Grid-Api-Version": "2" });
  assert.equal(DESKTOP_GRID_V2_ACTIVATION_POINT.activateIn, "SHL-206");
});

test("DesktopHostV2Registry preserves per-host Page/Tab selection across host switches and windows", () => {
  const wsFixture = readFixture<{
    with_origin: {
      workspace: { host_id: string; canonical_origin: string };
      selection: { selected_page_id: string; focused_tab_id: string; visible_tab_ids: string[] };
    };
    without_origin: {
      workspace: { host_id: string };
      selection: { selected_page_id: string; focused_tab_id: string; visible_tab_ids: string[] };
    };
  }>("workspace.json");

  let reg = emptyDesktopHostV2Registry();

  // Window 1 reports Host A (with origin, split page showing two visible tabs)
  const parsedA = parseV2HostStateReport("desktop-host-a", {
    hostId: "desktop-host-a",
    durableHostId: wsFixture.with_origin.workspace.host_id,
    canonicalOrigin: wsFixture.with_origin.workspace.canonical_origin,
    selectedPageId: wsFixture.with_origin.selection.selected_page_id,
    focusedTabId: wsFixture.with_origin.selection.focused_tab_id,
    visibleTabIds: wsFixture.with_origin.selection.visible_tab_ids,
    activeWorkTabCount: 1,
    waitingCount: 2,
  });
  assert.equal(parsedA.ok, true);
  if (!parsedA.ok) return;
  reg = upsertDesktopHostV2State(reg, 1, parsedA.value.hostId, parsedA.value.report);

  // Switch Window 1 to Host B (without origin, solo page)
  const swToB = switchDesktopWindowHostV2(reg, 1, "desktop-host-b");
  reg = swToB.registry;
  assert.equal(swToB.previousHostId, "desktop-host-a");
  assert.equal(swToB.incomingState, null);

  const parsedB = parseV2HostStateReport("desktop-host-b", {
    durableHostId: wsFixture.without_origin.workspace.host_id,
    canonicalOrigin: null,
    selectedPageId: wsFixture.without_origin.selection.selected_page_id,
    focusedTabId: wsFixture.without_origin.selection.focused_tab_id,
    visibleTabIds: wsFixture.without_origin.selection.visible_tab_ids,
    activeWorkTabCount: 0,
    waitingCount: 1,
  });
  assert.equal(parsedB.ok, true);
  if (!parsedB.ok) return;
  reg = upsertDesktopHostV2State(reg, 1, parsedB.value.hostId, parsedB.value.report);

  // Switch Window 1 back to Host A -> Host A's Page, focused Tab, and visible split Tabs survived intact!
  const swBackToA = switchDesktopWindowHostV2(reg, 1, "desktop-host-a");
  reg = swBackToA.registry;
  assert.equal(swBackToA.previousHostId, "desktop-host-b");
  assert.deepEqual(swBackToA.incomingState?.selectedPageId, "pg_3mx8k4qp9w2d");
  assert.deepEqual(swBackToA.incomingState?.focusedTabId, "tab_7kf3m9x2qp4d");
  assert.deepEqual(swBackToA.incomingState?.visibleTabIds, [
    "tab_7kf3m9x2qp4d",
    "tab_8cj5t3b7hm2e",
  ]);

  // Host B's state also remains intact in the registry
  const hostBState = getDesktopHostV2State(reg, 1, "desktop-host-b");
  assert.equal(hostBState?.selectedPageId, "pg_2bc4df6gh8jk");
  assert.equal(hostBState?.canonicalOrigin, null);

  // Window 2 showing Host A + Window 1 showing Host A dedupes waiting count (2, not 4)
  reg = upsertDesktopHostV2State(reg, 2, "desktop-host-a", parsedA.value.report);
  assert.equal(aggregateDesktopWaitingV2(reg), 2);

  // Window 2 switches to Host B -> aggregate counts distinct active hosts (2 + 1 = 3)
  reg = upsertDesktopHostV2State(reg, 2, "desktop-host-b", parsedB.value.report);
  reg = switchDesktopWindowHostV2(reg, 2, "desktop-host-b").registry;
  assert.equal(aggregateDesktopWaitingV2(reg), 3);

  // Teardown
  reg = removeDesktopWindowV2(reg, 2);
  assert.equal(aggregateDesktopWaitingV2(reg), 2);
  reg = removeDesktopHostV2Everywhere(reg, "desktop-host-a");
  assert.equal(getDesktopHostV2State(reg, 1, "desktop-host-a"), null);
});

test("parseV2HostStateReport rejects pane_<ULID>, legacy prefixes, offline senders, and cross-host spoofing", () => {
  // Offline view rejected
  const offline = parseV2HostStateReport(DESKTOP_GRID_V2_OFFLINE_HOST_ID, {
    visibleTabIds: ["tab_7kf3m9x2qp4d"],
  });
  assert.equal(offline.ok, false);

  // Cross-host spoofing rejected with 422 foreign_tab
  const spoof = parseV2HostStateReport("desktop-host-a", {
    hostId: "desktop-host-b",
    visibleTabIds: ["tab_7kf3m9x2qp4d"],
  });
  assert.equal(spoof.ok, false);
  if (!spoof.ok) {
    assert.equal(spoof.status, 422);
    assert.equal(spoof.code, "foreign_tab");
  }

  // Explicit pane field rejected
  const paneField = parseV2HostStateReport("desktop-host-a", {
    focusedPaneId: "pane_01JXYZ00000000000000000001",
    visibleTabIds: ["tab_7kf3m9x2qp4d"],
  });
  assert.equal(paneField.ok, false);

  // Pane ID smuggled into focusedTabId or visibleTabIds rejected
  const paneAsTab = parseV2HostStateReport("desktop-host-a", {
    focusedTabId: "pane_01JXYZ00000000000000000001",
    visibleTabIds: ["pane_01JXYZ00000000000000000001"],
  });
  assert.equal(paneAsTab.ok, false);

  // Legacy sfc_/stk_/ws_ prefixes rejected
  const legacyPage = parseV2HostStateReport("desktop-host-a", {
    selectedPageId: "ws_3mx8k4qp9w2d",
    visibleTabIds: ["tab_7kf3m9x2qp4d"],
  });
  assert.equal(legacyPage.ok, false);

  // focusedTabId not in visibleTabIds rejected
  const hiddenFocus = parseV2HostStateReport("desktop-host-a", {
    focusedTabId: "tab_4vn8p2w6ry9z",
    visibleTabIds: ["tab_7kf3m9x2qp4d"],
  });
  assert.equal(hiddenFocus.ok, false);
});

test("parseV2TabAddressPayload validates canonical URLs against shared address fixtures and enforces ID-only fallback", () => {
  const addresses = readFixture<{
    parse_valid: Array<{ url: string; expected_origin: string; expected_tab_id: string }>;
    parse_invalid: Array<{ url: string; reason: string }>;
  }>("addresses.json");

  for (const tc of addresses.parse_valid) {
    const res = parseV2TabAddressPayload(
      { tabId: tc.expected_tab_id, canonicalUrl: tc.url },
      tc.expected_origin,
    );
    assert.equal(res.ok, true, tc.url);
    if (res.ok) {
      assert.equal(res.value.displayAddress, tc.url);
      assert.equal(res.value.canCopyLink, true);
    }
  }

  for (const tc of addresses.parse_invalid) {
    const res = parseV2TabAddressPayload({
      tabId: "tab_7kf3m9x2qp4d",
      canonicalUrl: tc.url,
    });
    assert.equal(res.ok, false, `${tc.url} (${tc.reason})`);
  }

  // Missing canonicalUrl falls back cleanly to bare tab_<12>
  const idOnly = parseV2TabAddressPayload({ tabId: "tab_7kf3m9x2qp4d" }, null);
  assert.deepEqual(idOnly, {
    ok: true,
    value: {
      tabId: "tab_7kf3m9x2qp4d",
      displayAddress: "tab_7kf3m9x2qp4d",
      canCopyLink: false,
    },
  });

  // Origin mismatch with bound host rejected with 422 foreign_tab
  const wrongOrigin = parseV2TabAddressPayload(
    {
      tabId: "tab_7kf3m9x2qp4d",
      canonicalUrl: "https://other.example.org/tab_7kf3m9x2qp4d",
    },
    "https://hk-aws-01.bat-ordinal.ts.net",
  );
  assert.equal(wrongOrigin.ok, false);
  if (!wrongOrigin.ok) {
    assert.equal(wrongOrigin.status, 422);
    assert.equal(wrongOrigin.code, "foreign_tab");
  }
});

test("v2 web-guest scoping and cross-host move guard enforce strict host boundaries and Tab IDs", () => {
  assert.equal(
    buildV2WebGuestKey("desktop-host-a", "tab_4vn8p2w6ry9z"),
    "v2:desktop-host-a:tab_4vn8p2w6ry9z",
  );
  assert.equal(
    buildV2WebGuestIdentity("desktop-host-a", "tab_4vn8p2w6ry9z"),
    "grid-v2:desktop-host-a:tab_4vn8p2w6ry9z",
  );
  assert.equal(buildV2WebGuestKey(DESKTOP_GRID_V2_OFFLINE_HOST_ID, "tab_4vn8p2w6ry9z"), null);
  assert.equal(buildV2WebGuestKey("desktop-host-a", "pane_01JXYZ00000000000000000001"), null);

  const guestOk = parseV2WebGuestPayload("desktop-host-a", {
    hostId: "desktop-host-a",
    tabId: "tab_4vn8p2w6ry9z",
  });
  assert.equal(guestOk.ok, true);

  const guestCrossHost = parseV2WebGuestPayload("desktop-host-a", {
    hostId: "desktop-host-b",
    tabId: "tab_4vn8p2w6ry9z",
  });
  assert.equal(guestCrossHost.ok, false);
  if (!guestCrossHost.ok) assert.equal(guestCrossHost.code, "foreign_tab");

  const moveSameHost = validateV2MoveBridgeRequest("host_y8m4k2qx7n3p", {
    tabId: "tab_7kf3m9x2qp4d",
    targetHostId: "host_y8m4k2qx7n3p",
  });
  assert.equal(moveSameHost.ok, true);

  const moveCrossHost = validateV2MoveBridgeRequest("host_y8m4k2qx7n3p", {
    tabId: "tab_7kf3m9x2qp4d",
    targetHostId: "host_9p3n7xq2k4m8",
  });
  assert.equal(moveCrossHost.ok, false);
  if (!moveCrossHost.ok) {
    assert.equal(moveCrossHost.status, 422);
    assert.equal(moveCrossHost.code, "cross_host_move_forbidden");
  }
});
