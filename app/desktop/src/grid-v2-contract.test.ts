import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";

import {
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_ERROR_STATUS,
  GRID_V2_PATHS,
  GRID_V2_SCHEMA_VERSION,
  checkApiVersionV2Compatibility,
  formatTabAddress,
  getTabDisplayAddress,
  isCanonicalTabPath,
  isValidOpId,
  isValidPaneId,
  isValidPlanKey,
  isValidPublicId,
  parseCanonicalTabUrl,
  parseCreateHostPagePayload,
  parseCreatePageResponse,
  parseGridV2ErrorBody,
  validateHttpsFqdnOrigin,
  type GridV2ErrorCode,
  type PublicIdKind,
} from "./grid-v2-contract.js";

const fixturesDir = join(__dirname, "..", "..", "..", "configs", "fixtures", "grid-v2");

function readFixture<T>(name: string): T {
  return JSON.parse(readFileSync(join(fixturesDir, name), "utf8")) as T;
}

test("shared cross-language fixtures under configs/fixtures/grid-v2", () => {
  const manifest = readFixture<{
    contract_version: number;
    schema_version: number;
    api_version: { current: number; min: number; max: number; header: string };
  }>("manifest.json");
  assert.equal(manifest.contract_version, GRID_V2_API_VERSION);
  assert.equal(manifest.schema_version, GRID_V2_SCHEMA_VERSION);
  assert.equal(manifest.api_version.header, GRID_V2_API_VERSION_HEADER);

  const ids = readFixture<{
    public_ids: {
      valid: Array<{ kind: PublicIdKind; id: string }>;
      invalid: Array<{ kind: PublicIdKind; id: string; reason: string }>;
    };
    pane_ids: {
      valid: string[];
      invalid: Array<{ id: string; reason: string }>;
    };
    op_ids: {
      valid: string[];
      invalid: Array<{ id: string; reason: string }>;
    };
    plan_keys: {
      valid: Array<{ plan_key: string }>;
      invalid: Array<{ plan_key: string; reason: string }>;
    };
  }>("ids.json");

  for (const tc of ids.public_ids.valid) {
    assert.equal(isValidPublicId(tc.kind, tc.id), true, `valid ${tc.kind}:${tc.id}`);
  }
  for (const tc of ids.public_ids.invalid) {
    assert.equal(isValidPublicId(tc.kind, tc.id), false, `invalid ${tc.kind}:${tc.id} (${tc.reason})`);
  }
  for (const id of ids.pane_ids.valid) {
    assert.equal(isValidPaneId(id), true, `valid pane ${id}`);
  }
  for (const tc of ids.pane_ids.invalid) {
    assert.equal(isValidPaneId(tc.id), false, `invalid pane ${tc.id} (${tc.reason})`);
  }
  for (const id of ids.op_ids.valid) {
    assert.equal(isValidOpId(id), true, `valid op ${id}`);
  }
  for (const tc of ids.op_ids.invalid) {
    assert.equal(isValidOpId(tc.id), false, `invalid op ${tc.id} (${tc.reason})`);
  }
  for (const tc of ids.plan_keys.valid) {
    assert.equal(isValidPlanKey(tc.plan_key), true, `valid plan_key ${tc.plan_key}`);
  }
  for (const tc of ids.plan_keys.invalid) {
    assert.equal(isValidPlanKey(tc.plan_key), false, `invalid plan_key ${tc.plan_key}`);
  }

  const addresses = readFixture<{
    format_valid: Array<{
      name: string;
      origin: string;
      tab_id: string;
      expected_canonical_url: string;
      expected_display: string;
    }>;
    format_invalid: Array<{
      name: string;
      origin: string;
      tab_id: string;
    }>;
    parse_valid: Array<{ url: string; expected_origin: string; expected_tab_id: string }>;
    parse_invalid: Array<{ url: string; reason: string }>;
  }>("addresses.json");

  for (const tc of addresses.parse_valid) {
    assert.deepEqual(parseCanonicalTabUrl(tc.url), {
      origin: tc.expected_origin,
      tab_id: tc.expected_tab_id,
    });
    assert.equal(isCanonicalTabPath(`/${tc.expected_tab_id}`), true);
  }
  for (const tc of addresses.parse_invalid) {
    assert.equal(parseCanonicalTabUrl(tc.url), null, `${tc.url} (${tc.reason})`);
  }
  assert.equal(isCanonicalTabPath("/_grid/tab_7kf3m9x2qp4d"), false);
  assert.equal(isCanonicalTabPath("/tab_7kf3m9x2qp4d/extra"), false);
  for (const tc of addresses.format_valid) {
    const formatted = formatTabAddress(tc.origin, tc.tab_id);
    assert.ok(formatted, tc.name);
    assert.equal(formatted.canonical_url ?? "", tc.expected_canonical_url, tc.name);
    assert.equal(
      getTabDisplayAddress({
        tab_id: tc.tab_id,
        canonical_url: tc.expected_canonical_url || undefined,
      }),
      tc.expected_display,
      tc.name,
    );
  }
  for (const tc of addresses.format_invalid) {
    assert.equal(formatTabAddress(tc.origin, tc.tab_id), null, tc.name);
  }
  assert.equal(validateHttpsFqdnOrigin("HTTPS://Grid.Example.ORG:443"), "https://grid.example.org");
  assert.equal(validateHttpsFqdnOrigin("https://hk-aws-01.bat-ordinal.ts.net:8443"), "https://hk-aws-01.bat-ordinal.ts.net:8443");
  assert.equal(validateHttpsFqdnOrigin("https://short"), null);

  const apiVersion = readFixture<{
    compatibility_cases: Array<{
      name: string;
      client_min: number;
      client_max: number;
      server: { current: number; min: number; max: number; header: string };
      expect_ok: boolean;
      expected_negotiated?: number;
    }>;
  }>("api-version.json");

  for (const tc of apiVersion.compatibility_cases) {
    const res = checkApiVersionV2Compatibility(tc.server, tc.client_min, tc.client_max);
    assert.equal(res.ok, tc.expect_ok, tc.name);
    if (tc.expect_ok) {
      assert.equal(res.negotiated, tc.expected_negotiated, tc.name);
    }
  }

  const errors = readFixture<{
    cases: Array<{ http_status: number; body: { code: GridV2ErrorCode; error: string } }>;
  }>("errors.json");
  for (const tc of errors.cases) {
    assert.equal(GRID_V2_ERROR_STATUS[tc.body.code], tc.http_status, tc.body.code);
  }
  assert.equal(GRID_V2_PATHS.tabMove("tab_7kf3m9x2qp4d"), "/api/grid/tabs/tab_7kf3m9x2qp4d/move");
  assert.equal(GRID_V2_PATHS.workspaceOperator, "/api/grid/workspace/operator");
});

test("parseCreateHostPagePayload validates narrowly typed terminal payloads and rejects URL/method/extra keys", () => {
  assert.deepEqual(
    parseCreateHostPagePayload({
      hostId: "host_9p3n7xq2k4m8",
      tab: { kind: "terminal" },
    }),
    {
      hostId: "host_9p3n7xq2k4m8",
      select: true,
      tab: { kind: "terminal" },
    },
  );

  assert.deepEqual(
    parseCreateHostPagePayload({
      hostId: " host_9p3n7xq2k4m8 ",
      title: "AWS shell",
      select: false,
      tab: {
        kind: "terminal",
        title: "zsh",
        terminal: {
          spawn: {
            cwd: "/home/ubuntu",
            argv: ["zsh", "-l"],
            env: { TERM: "xterm-256color" },
            cols: 120,
            rows: 40,
          },
        },
      },
    }),
    {
      hostId: "host_9p3n7xq2k4m8",
      title: "AWS shell",
      select: false,
      tab: {
        kind: "terminal",
        title: "zsh",
        terminal: {
          spawn: {
            cwd: "/home/ubuntu",
            argv: ["zsh", "-l"],
            env: { TERM: "xterm-256color" },
            cols: 120,
            rows: 40,
          },
        },
      },
    },
  );

  const rejected: unknown[] = [
    null,
    "host_9p3n7xq2k4m8",
    [],
    { hostId: "", tab: { kind: "terminal" } },
    { hostId: "__offline__", tab: { kind: "terminal" } },
    { hostId: "host/bad", tab: { kind: "terminal" } },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "webview" } },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "settings" } },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal" }, url: "http://127.0.0.1:9999/api/grid/pages" },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal" }, path: "/api/grid/pages" },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal" }, method: "DELETE" },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal", extra: true } },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal", terminal: { extra: true } } },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal", terminal: { spawn: { argv: ["ok", 42] } } } },
    { hostId: "host_9p3n7xq2k4m8", tab: { kind: "terminal", terminal: { spawn: { cols: 0 } } } },
    { hostId: "host_9p3n7xq2k4m8", select: "yes", tab: { kind: "terminal" } },
    { hostId: "host_9p3n7xq2k4m8", title: "bad\0title", tab: { kind: "terminal" } },
  ];
  for (const bad of rejected) {
    assert.equal(parseCreateHostPagePayload(bad), null, `expected null for ${JSON.stringify(bad)}`);
  }
});

test("parseGridV2ErrorBody and parseCreatePageResponse validate backend responses", () => {
  assert.deepEqual(
    parseGridV2ErrorBody(
      JSON.stringify({ code: "rev_conflict", error: "stale rev", current_rev: 7 }),
      409,
      "fallback",
    ),
    { errorCode: "rev_conflict", error: "stale rev", currentRev: 7 },
  );
  assert.deepEqual(parseGridV2ErrorBody("<html>502</html>", 502, "Upstream failed"), {
    errorCode: "HTTP_502",
    error: "Upstream failed",
  });

  const validResp = parseCreatePageResponse(
    JSON.stringify({
      page: { id: "pg_3mx8k4qp9w2d", title: "" },
      tab: { id: "tab_7kf3m9x2qp4d", kind: "terminal" },
      workspace: { host_id: "host_9p3n7xq2k4m8", rev: 2 },
      selection: { selected_page_id: "pg_3mx8k4qp9w2d", focused_tab_id: "tab_7kf3m9x2qp4d" },
    }),
  );
  assert.equal(validResp.ok, true);
  if (validResp.ok) {
    assert.equal(validResp.page.id, "pg_3mx8k4qp9w2d");
    assert.equal(validResp.tab.id, "tab_7kf3m9x2qp4d");
    assert.equal(validResp.workspace.host_id, "host_9p3n7xq2k4m8");
    assert.equal(validResp.workspace.rev, 2);
  }

  assert.equal(parseCreatePageResponse("not json").ok, false);
  assert.equal(
    parseCreatePageResponse(
      JSON.stringify({
        page: { id: "bad_page" },
        tab: { id: "tab_7kf3m9x2qp4d" },
        workspace: { host_id: "host_9p3n7xq2k4m8", rev: 2 },
      }),
    ).ok,
    false,
  );
  assert.equal(
    parseCreatePageResponse(
      JSON.stringify({
        page: { id: "pg_3mx8k4qp9w2d" },
        tab: { id: "tab_bad" },
        workspace: { host_id: "host_9p3n7xq2k4m8", rev: 2 },
      }),
    ).ok,
    false,
  );
});
