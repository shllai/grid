import { describe, expect, it } from "vitest";
import manifestFixture from "@configs/fixtures/grid-v2/manifest.json";
import idsFixture from "@configs/fixtures/grid-v2/ids.json";
import addressesFixture from "@configs/fixtures/grid-v2/addresses.json";
import apiVersionFixture from "@configs/fixtures/grid-v2/api-version.json";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import operationsFixture from "@configs/fixtures/grid-v2/operations.json";
import errorsFixture from "@configs/fixtures/grid-v2/errors.json";

import {
  GRID_V2_API_MAX,
  GRID_V2_API_MIN,
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_ERROR_STATUS,
  GRID_V2_PATHS,
  GRID_V2_PUBLIC_ID_ALPHABET,
  GRID_V2_PUBLIC_ID_BODY_LEN,
  GRID_V2_SCHEMA_VERSION,
  allTabIds,
  checkApiVersionV2Compatibility,
  deriveWorkspaceSelection,
  findPaneByTab,
  formatTabAddress,
  getTabDisplayAddress,
  isCanonicalTabPath,
  isSoloPage,
  isValidOpId,
  isValidPaneId,
  isValidPlanKey,
  isValidPublicId,
  parseCanonicalTabUrl,
  parsePlanKey,
  topLeftPane,
  validateHttpsFqdnOrigin,
  type GridV2ApiError,
  type GridV2ErrorCode,
  type PublicIdKind,
  type ReconciledWorkspaceV2,
} from "./grid-v2";

function collectKeys(value: unknown, out: Set<string>): void {
  if (Array.isArray(value)) {
    for (const item of value) collectKeys(item, out);
    return;
  }
  if (value && typeof value === "object") {
    for (const [k, v] of Object.entries(value)) {
      out.add(k);
      collectKeys(v, out);
    }
  }
}

describe("Grid Pages API v2 shared contract fixtures", () => {
  it("matches manifest constants and path builders", () => {
    expect(manifestFixture.contract_version).toBe(GRID_V2_API_VERSION);
    expect(manifestFixture.schema_version).toBe(GRID_V2_SCHEMA_VERSION);
    expect(manifestFixture.api_version).toEqual({
      current: GRID_V2_API_VERSION,
      min: GRID_V2_API_MIN,
      max: GRID_V2_API_MAX,
      header: GRID_V2_API_VERSION_HEADER,
    });
    expect(manifestFixture.public_id_alphabet).toBe(GRID_V2_PUBLIC_ID_ALPHABET);
    expect(manifestFixture.public_id_body_length).toBe(GRID_V2_PUBLIC_ID_BODY_LEN);

    expect(GRID_V2_PATHS.pageUpdate("pg_3mx8k4qp9w2d")).toBe("/api/grid/pages/pg_3mx8k4qp9w2d/update");
    expect(GRID_V2_PATHS.pageLayoutWeights("pg_3mx8k4qp9w2d")).toBe("/api/grid/pages/pg_3mx8k4qp9w2d/layout/weights");
    expect(GRID_V2_PATHS.pageClose("pg_3mx8k4qp9w2d")).toBe("/api/grid/pages/pg_3mx8k4qp9w2d/close");
    expect(GRID_V2_PATHS.tabMove("tab_7kf3m9x2qp4d")).toBe("/api/grid/tabs/tab_7kf3m9x2qp4d/move");
    expect(GRID_V2_PATHS.tabSplit("tab_7kf3m9x2qp4d")).toBe("/api/grid/tabs/tab_7kf3m9x2qp4d/split");
    expect(GRID_V2_PATHS.tabClose("tab_7kf3m9x2qp4d")).toBe("/api/grid/tabs/tab_7kf3m9x2qp4d/close");
  });

  it("validates public IDs, internal pane ULIDs, op IDs, and qualified plan keys", () => {
    for (const tc of idsFixture.public_ids.valid) {
      expect(isValidPublicId(tc.kind as PublicIdKind, tc.id), `${tc.kind}:${tc.id}`).toBe(true);
    }
    for (const tc of idsFixture.public_ids.invalid) {
      expect(isValidPublicId(tc.kind as PublicIdKind, tc.id), `${tc.kind}:${tc.id} (${tc.reason})`).toBe(false);
    }
    for (const id of idsFixture.pane_ids.valid) {
      expect(isValidPaneId(id), id).toBe(true);
    }
    for (const tc of idsFixture.pane_ids.invalid) {
      expect(isValidPaneId(tc.id), `${tc.id} (${tc.reason})`).toBe(false);
    }
    for (const id of idsFixture.op_ids.valid) {
      expect(isValidOpId(id), id).toBe(true);
    }
    for (const tc of idsFixture.op_ids.invalid) {
      expect(isValidOpId(tc.id), `${tc.id} (${tc.reason})`).toBe(false);
    }
    for (const tc of idsFixture.plan_keys.valid) {
      expect(isValidPlanKey(tc.plan_key), tc.plan_key).toBe(true);
      expect(parsePlanKey(tc.plan_key)).toEqual({
        org_slug: tc.org_slug,
        project_slug: tc.project_slug,
      });
    }
    for (const tc of idsFixture.plan_keys.invalid) {
      expect(isValidPlanKey(tc.plan_key), `${tc.plan_key} (${tc.reason})`).toBe(false);
    }
  });

  it("validates canonical Tab addresses and server-formatted display fallback", () => {
    for (const tc of addressesFixture.parse_valid) {
      expect(parseCanonicalTabUrl(tc.url), tc.url).toEqual({
        origin: tc.expected_origin,
        tab_id: tc.expected_tab_id,
      });
      expect(isCanonicalTabPath(`/${tc.expected_tab_id}`)).toBe(true);
    }
    for (const tc of addressesFixture.parse_invalid) {
      expect(parseCanonicalTabUrl(tc.url), `${tc.url} (${tc.reason})`).toBeNull();
    }
    expect(isCanonicalTabPath("/_grid/tab_7kf3m9x2qp4d")).toBe(false);
    expect(isCanonicalTabPath("/tab_7kf3m9x2qp4d/extra")).toBe(false);
    for (const tc of addressesFixture.format_valid) {
      const formatted = formatTabAddress(tc.origin, tc.tab_id);
      expect(formatted, tc.name).not.toBeNull();
      expect(formatted?.canonical_url ?? "", tc.name).toBe(tc.expected_canonical_url);
      const display = getTabDisplayAddress({
        id: tc.tab_id,
        canonical_url: tc.expected_canonical_url || undefined,
      });
      expect(display, tc.name).toBe(tc.expected_display);
    }
    for (const tc of addressesFixture.format_invalid) {
      expect(formatTabAddress(tc.origin, tc.tab_id), tc.name).toBeNull();
    }
    expect(validateHttpsFqdnOrigin("HTTPS://Grid.Example.ORG:443")).toBe("https://grid.example.org");
    expect(validateHttpsFqdnOrigin("https://hk-aws-01.bat-ordinal.ts.net:8443")).toBe(
      "https://hk-aws-01.bat-ordinal.ts.net:8443",
    );
    expect(validateHttpsFqdnOrigin("https://short")).toBeNull();
  });

  it("verifies API v2 client-server compatibility matrix", () => {
    for (const tc of apiVersionFixture.compatibility_cases) {
      const res = checkApiVersionV2Compatibility(tc.server, tc.client_min, tc.client_max);
      expect(res.ok, tc.name).toBe(tc.expect_ok);
      if (tc.expect_ok) {
        expect(res.negotiated, tc.name).toBe(tc.expected_negotiated);
      }
    }
  });

  it("verifies workspace snapshot, layout helpers, no-origin fallback, and zero private keys", () => {
    const withOrigin = workspaceFixture.with_origin as ReconciledWorkspaceV2;
    const withoutOrigin = workspaceFixture.without_origin as ReconciledWorkspaceV2;

    const keys = new Set<string>();
    collectKeys(withOrigin, keys);
    collectKeys(withoutOrigin, keys);
    for (const forbidden of workspaceFixture.forbidden_private_keys) {
      expect(keys.has(forbidden), `forbidden key ${forbidden}`).toBe(false);
    }

    expect(withOrigin.workspace).toBeDefined();
    const doc = withOrigin.workspace!;
    expect(deriveWorkspaceSelection(doc)).toEqual(withOrigin.selection);

    const releasePage = doc.pages["pg_3mx8k4qp9w2d"];
    expect(isSoloPage(releasePage)).toBe(false);
    expect(topLeftPane(releasePage.layout)?.id).toBe("pane_01JXYZ00000000000000000001");
    expect(allTabIds(releasePage.layout)).toHaveLength(4);
    expect(findPaneByTab(releasePage.layout, "tab_5dq9g4k8ns3a")?.id).toBe("pane_01JXYZ00000000000000000002");

    const scratchPage = doc.pages["pg_6rv2t8yn4h5c"];
    expect(isSoloPage(scratchPage)).toBe(true);

    // Without origin exposes only the bare Tab ID.
    const localTab = withoutOrigin.workspace!.tabs["tab_7kf3m9x2qp4d"];
    expect(localTab.canonical_url).toBeUndefined();
    expect(getTabDisplayAddress(localTab)).toBe("tab_7kf3m9x2qp4d");
  });

  it("verifies operations fixtures and closed error status table", () => {
    expect(operationsFixture.create_tab_top_left.path).toBe(GRID_V2_PATHS.tabs);
    expect(operationsFixture.move_tab_to_page_top_left.path).toBe(
      GRID_V2_PATHS.tabMove("tab_7kf3m9x2qp4d"),
    );
    expect(operationsFixture.bind_plan.path).toBe(GRID_V2_PATHS.planBindingsBind);
    expect(operationsFixture.unbind_plan.path).toBe(GRID_V2_PATHS.planBindingsUnbind);
    expect(operationsFixture.set_plan_operator.path).toBe(GRID_V2_PATHS.planBindingsOperator);
    expect(operationsFixture.set_host_operator.path).toBe(GRID_V2_PATHS.workspaceOperator);
    expect(operationsFixture.clear_host_operator.path).toBe(GRID_V2_PATHS.workspaceOperator);

    const seen = new Set<string>();
    for (const tc of errorsFixture.cases) {
      const body = tc.body as GridV2ApiError;
      expect(GRID_V2_ERROR_STATUS[body.code], body.code).toBe(tc.http_status);
      seen.add(body.code);
    }
    for (const code of Object.keys(GRID_V2_ERROR_STATUS) as GridV2ErrorCode[]) {
      expect(seen.has(code), `missing error fixture for ${code}`).toBe(true);
    }
  });
});
