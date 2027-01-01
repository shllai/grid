import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  acquireHostsYamlWlock,
  HOSTS_YAML_VERSION,
  isValidHostId,
  loadHostsYaml,
  lookupHostsYamlDefault,
  lookupHostsYamlTarget,
  mutateHostsYaml,
  normalizeHostAddressInput,
  normalizeStrictOrigin,
  parseHostsYaml,
  pruneYamlCache,
  resolveHostsYamlPath,
  saveHostsYaml,
  serializeHostsYaml,
  setYamlCacheEntry,
  shortHostLabel,
  validateHostId,
  validateStrictOrigin,
  validateYamlHostName,
  WLOCK_OWNER_FILE,
  WLOCK_SUFFIX,
  type HostsYamlFile,
} from "./hosts-yaml";

function tmpDir(): string {
  return mkdtempSync(join(tmpdir(), "grid-desktop-hosts-yaml-"));
}

test("resolveHostsYamlPath honors GRID_CONFIG_DIR over HOME and XDG_CONFIG_HOME", () => {
  const path = resolveHostsYamlPath(
    { GRID_CONFIG_DIR: "/custom/grid-cfg", XDG_CONFIG_HOME: "/ignored/xdg" },
    "/home/alice",
    () => false,
  );
  assert.equal(path, join("/custom/grid-cfg", "hosts.yaml"));

  const whitespace = resolveHostsYamlPath(
    { GRID_CONFIG_DIR: "   ", XDG_CONFIG_HOME: "/ignored/xdg" },
    "/home/alice",
    () => false,
  );
  assert.equal(whitespace, join("/home/alice", ".config", "grid", "hosts.yaml"));
});

test("resolveHostsYamlPath resolves ~/.config/grid/hosts.yaml and ignores XDG_CONFIG_HOME", () => {
  const path = resolveHostsYamlPath(
    { XDG_CONFIG_HOME: "/custom/xdg" },
    "/home/alice",
    () => true,
  );
  assert.equal(path, join("/home/alice", ".config", "grid", "hosts.yaml"));
});

test("normalizeStrictOrigin and normalizeHostAddressInput normalize valid inputs and reject unsafe ones", () => {
  assert.deepEqual(normalizeStrictOrigin("HTTPS://VM.Tail1234.ts.net:443/a?b=1#c"), {
    ok: true,
    origin: "https://vm.tail1234.ts.net",
  });
  assert.deepEqual(normalizeStrictOrigin("http://10.0.0.12:6133/foo"), {
    ok: true,
    origin: "http://10.0.0.12:6133",
  });
  assert.deepEqual(normalizeStrictOrigin("http://[::1]:6133/"), {
    ok: true,
    origin: "http://[::1]:6133",
  });

  // Bare *.ts.net normalization to HTTPS per docs/specs/hosts.md.
  assert.deepEqual(normalizeHostAddressInput("grid-build.tail1234.ts.net"), {
    ok: true,
    origin: "https://grid-build.tail1234.ts.net",
  });
  assert.deepEqual(normalizeHostAddressInput("  GRID-MAC.Tail1234.TS.NET  "), {
    ok: true,
    origin: "https://grid-mac.tail1234.ts.net",
  });
  assert.equal(normalizeHostAddressInput("ts.net").ok, false);
  assert.equal(normalizeHostAddressInput("not-tailscale.example.com").ok, false);

  for (const bad of [
    "",
    "   ",
    "ftp://host:21",
    "https://user:pass@vm.tail1234.ts.net",
    "https://token@vm.tail1234.ts.net",
    "https://@vm.tail1234.ts.net",
    "http://host with space:6133",
    "http://host\n:6133",
    "http://host:0",
    "http://host:70000",
  ]) {
    assert.equal(normalizeStrictOrigin(bad).ok, false, `expected reject for ${JSON.stringify(bad)}`);
  }
});

test("validateStrictOrigin rejects non-canonical origins", () => {
  assert.equal(validateStrictOrigin("https://vm.tail1234.ts.net"), "");
  assert.equal(validateStrictOrigin("http://10.0.0.12:6133"), "");
  assert.notEqual(validateStrictOrigin("https://vm.tail1234.ts.net/"), "");
  assert.notEqual(validateStrictOrigin("https://vm.tail1234.ts.net:443"), "");
  assert.notEqual(validateStrictOrigin("HTTPS://vm.tail1234.ts.net"), "");
  assert.notEqual(validateStrictOrigin(" https://vm.tail1234.ts.net"), "");
});

test("validateHostId enforces host_<12> Crockford Base32", () => {
  assert.equal(isValidHostId("host_y8m4k2qx7n3p"), true);
  assert.equal(validateHostId("host_0123456789ab"), "");
  for (const bad of [
    "",
    "vm-prod",
    "host_",
    "host_short",
    "host_y8m4k2qx7n3p9",
    "host_Y8M4K2QX7N3P",
    "host_i8m4k2qx7n3p", // 'i' excluded from Crockford Base32
    "host_l8m4k2qx7n3p", // 'l' excluded
    "host_o8m4k2qx7n3p", // 'o' excluded
    "host_u8m4k2qx7n3p", // 'u' excluded
    "pg_y8m4k2qx7n3p",
    "tab_y8m4k2qx7n3p",
  ]) {
    assert.equal(isValidHostId(bad), false, `expected invalid host_id: ${bad}`);
    assert.notEqual(validateHostId(bad), "");
  }
});

test("shortHostLabel and validateYamlHostName retain legacy helper behavior", () => {
  assert.equal(shortHostLabel("dev-ws-sahil-04.asia-south1-a.c.dev2-k8s.internal"), "dev-ws-sahil-04");
  assert.equal(shortHostLabel("10.0.0.12"), "10.0.0.12");
  assert.equal(shortHostLabel(".leading"), ".leading");
  assert.equal(validateYamlHostName("vm-prod_1"), "");
  assert.notEqual(validateYamlHostName("-bad"), "");
});

test("shared spec example in docs/specs/hosts.md parses and round-trips byte-for-byte", () => {
  const specExample = [
    "version: 2",
    "hosts:",
    "  - url: https://grid-build.tail1234.ts.net",
    "    host_id: host_y8m4k2qx7n3p",
    "default_host: host_y8m4k2qx7n3p",
    "cache:",
    "  host_y8m4k2qx7n3p:",
    "    name: Build",
    "    instance_color: blue-3",
    "",
  ].join("\n");

  const parsed = parseHostsYaml(specExample);
  assert.equal(parsed.ok, true);
  if (!parsed.ok) return;
  assert.equal(parsed.sourceVersion, 2);
  assert.deepEqual(parsed.file, {
    version: HOSTS_YAML_VERSION,
    hosts: [
      {
        url: "https://grid-build.tail1234.ts.net",
        host_id: "host_y8m4k2qx7n3p",
      },
    ],
    default_host: "host_y8m4k2qx7n3p",
    cache: {
      host_y8m4k2qx7n3p: {
        name: "Build",
        instance_color: "blue-3",
      },
    },
  });

  assert.equal(serializeHostsYaml(parsed.file), specExample);
});

test("parseHostsYaml handles Go 4-space output, unverified entries, no cache, comments, CRLF, and empty lists", () => {
  const goOutput = [
    "# Shared Grid hosts registry",
    "version: 2",
    "hosts:",
    "    - url: https://grid-build.tail1234.ts.net",
    "      host_id: host_y8m4k2qx7n3p",
    "    - url: https://grid-offline.tail1234.ts.net # unverified offline add",
    "default_host: host_y8m4k2qx7n3p",
    "cache:",
    "    host_y8m4k2qx7n3p:",
    "        name: \"Build Box\"",
    "        instance_color: 'green-3'",
    "",
  ].join("\r\n");

  const parsed = parseHostsYaml(goOutput);
  assert.equal(parsed.ok, true);
  if (!parsed.ok) return;
  assert.equal(parsed.file.hosts.length, 2);
  assert.equal(parsed.file.hosts[0].host_id, "host_y8m4k2qx7n3p");
  assert.equal(parsed.file.hosts[1].host_id, undefined);
  assert.equal(parsed.file.cache?.host_y8m4k2qx7n3p?.name, "Build Box");
  assert.equal(parsed.file.cache?.host_y8m4k2qx7n3p?.instance_color, "green-3");

  // No cache at all is valid; deleting cache keeps registrations & default_host intact.
  const noCache = parseHostsYaml(
    "version: 2\nhosts:\n  - url: https://grid-build.tail1234.ts.net\n    host_id: host_y8m4k2qx7n3p\ndefault_host: host_y8m4k2qx7n3p\n",
  );
  assert.equal(noCache.ok, true);
  if (noCache.ok) {
    assert.equal(noCache.file.cache, undefined);
    assert.equal(noCache.file.default_host, "host_y8m4k2qx7n3p");
  }

  // Empty hosts and empty cache.
  const empty = parseHostsYaml("version: 2\nhosts: []\ncache: {}\n");
  assert.equal(empty.ok, true);
  if (empty.ok) {
    assert.deepEqual(empty.file, { version: 2, hosts: [] });
  }
});

test("parseHostsYaml rejects unsupported versions, malformed YAML, credentials, loopback, and duplicates", () => {
  const invalidCases: Array<[string, string]> = [
    ["missing-version", "hosts: []\n"],
    ["version-0", "version: 0\nhosts: []\n"],
    ["version-3-unsupported", "version: 3\nhosts: []\n"],
    ["tab-indent", "version: 2\nhosts:\n\t- url: https://a.tail1234.ts.net\n"],
    ["cr-only", "version: 2\rhosts: []\r"],
    ["url-userinfo", "version: 2\nhosts:\n  - url: https://user:pass@a.tail1234.ts.net\n"],
    ["top-level-secret", "version: 2\nsecret: xyz\nhosts: []\n"],
    ["entry-token", "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n    token: abc\n"],
    [
      "cache-token",
      "version: 2\nhosts: []\ncache:\n  host_y8m4k2qx7n3p:\n    token: abc\n",
    ],
    [
      "cache-key-secret",
      "version: 2\nhosts: []\ncache:\n  password:\n    name: bad\n",
    ],
    [
      "invalid-host-id",
      "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n    host_id: not-a-host-id\n",
    ],
    [
      "invalid-default-host",
      "version: 2\ndefault_host: vm-prod\nhosts: []\n",
    ],
    [
      "duplicate-url",
      "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n  - url: https://a.tail1234.ts.net\n",
    ],
    [
      "duplicate-host-id",
      "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n    host_id: host_y8m4k2qx7n3p\n  - url: https://b.tail1234.ts.net\n    host_id: host_y8m4k2qx7n3p\n",
    ],
    [
      "loopback-in-v2",
      "version: 2\nhosts:\n  - url: http://127.0.0.1:6133\n",
    ],
    [
      "localhost-in-v2",
      "version: 2\nhosts:\n  - url: http://localhost:6133\n",
    ],
    [
      "unknown-top-key",
      "version: 2\nfuture_field: true\nhosts: []\n",
    ],
    [
      "unknown-host-key",
      "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n    name: legacy\n",
    ],
    [
      "invalid-cache-color",
      "version: 2\nhosts: []\ncache:\n  host_y8m4k2qx7n3p:\n    instance_color: not-a-color\n",
    ],
  ];

  for (const [label, yaml] of invalidCases) {
    const res = parseHostsYaml(yaml);
    assert.equal(res.ok, false, `expected parseHostsYaml to reject ${label}`);
  }
});

test("setYamlCacheEntry refreshes name and instance_color including clears and prunes empty entries", () => {
  const file: HostsYamlFile = {
    version: 2,
    hosts: [{ url: "https://build.tail1234.ts.net", host_id: "host_y8m4k2qx7n3p" }],
    default_host: "host_y8m4k2qx7n3p",
  };

  assert.equal(
    setYamlCacheEntry(file, "host_y8m4k2qx7n3p", { name: "Build", instanceColor: "blue-3" }),
    true,
  );
  assert.deepEqual(file.cache, {
    host_y8m4k2qx7n3p: { name: "Build", instance_color: "blue-3" },
  });

  // Identical refresh is a no-op.
  assert.equal(
    setYamlCacheEntry(file, "host_y8m4k2qx7n3p", { name: "Build", instanceColor: "blue-3" }),
    false,
  );

  // Clearing instance_color drops instance_color while preserving name.
  assert.equal(
    setYamlCacheEntry(file, "host_y8m4k2qx7n3p", { name: "Build", instanceColor: "" }),
    true,
  );
  assert.deepEqual(file.cache, {
    host_y8m4k2qx7n3p: { name: "Build" },
  });

  // Clearing both name and color removes the cache block entirely.
  assert.equal(
    setYamlCacheEntry(file, "host_y8m4k2qx7n3p", { name: "", instanceColor: undefined }),
    true,
  );
  assert.equal(file.cache, undefined);

  // Prune helper removes a specific host's cache cleanly.
  setYamlCacheEntry(file, "host_y8m4k2qx7n3p", { name: "Build" });
  assert.equal(pruneYamlCache(file, "host_y8m4k2qx7n3p"), true);
  assert.equal(file.cache, undefined);
  assert.equal(pruneYamlCache(file, "host_y8m4k2qx7n3p"), false);
});

test("legacy v1 hosts.yaml safely imports direct HTTPS entries and surfaces unresolved defaults & non-HTTPS entries", () => {
  const legacyV1 = [
    "version: 1",
    "default_host: vm-prod",
    "hosts:",
    "  - name: vm-prod",
    "    url: https://vm-prod.tail1234.ts.net",
    "    canonical_url: https://vm-prod.tail1234.ts.net",
    "  - name: vm-stage",
    "    url: http://100.64.0.20:6133",
    "  - name: local-oops",
    "    url: http://127.0.0.1:6133",
    "",
  ].join("\n");

  const parsed = parseHostsYaml(legacyV1);
  assert.equal(parsed.ok, true);
  if (!parsed.ok) return;
  assert.equal(parsed.sourceVersion, 1);
  assert.deepEqual(parsed.file, {
    version: 2,
    hosts: [{ url: "https://vm-prod.tail1234.ts.net" }],
  });
  assert.equal(parsed.file.default_host, undefined);
  assert.equal(parsed.legacyImport?.unresolvedDefaultName, "vm-prod");
  assert.equal(parsed.legacyImport?.unresolvedDefaultUrl, "https://vm-prod.tail1234.ts.net");
  assert.equal(parsed.legacyImport?.legacyNamesByUrl["https://vm-prod.tail1234.ts.net"], "vm-prod");
  assert.equal(parsed.legacyImport?.skippedEntries.length, 2);
  assert.deepEqual(
    parsed.legacyImport?.skippedEntries.map((e) => e.name),
    ["vm-stage", "local-oops"],
  );
});

test("loadHostsYaml, saveHostsYaml, and mutateHostsYaml persist atomically and never overwrite corrupt or unsupported files", () => {
  const dir = tmpDir();
  const path = join(dir, "hosts.yaml");

  const missing = loadHostsYaml(path);
  assert.equal(missing.ok, true);
  if (missing.ok) {
    assert.equal(missing.missing, true);
    assert.deepEqual(missing.file, { version: 2, hosts: [] });
  }

  saveHostsYaml(path, {
    version: 2,
    hosts: [{ url: "https://grid-build.tail1234.ts.net", host_id: "host_y8m4k2qx7n3p" }],
    default_host: "host_y8m4k2qx7n3p",
    cache: {
      host_y8m4k2qx7n3p: { name: "Build", instance_color: "blue-3" },
    },
  });
  assert.deepEqual(readdirSync(dir), ["hosts.yaml"]);

  // Mutation preserves unrelated entries and default_host.
  const mutated = mutateHostsYaml(path, (file) => {
    file.hosts.push({ url: "https://grid-stage.tail1234.ts.net" });
    return true;
  });
  assert.equal(mutated.ok, true);
  if (mutated.ok) {
    assert.equal(mutated.file.default_host, "host_y8m4k2qx7n3p");
    assert.equal(mutated.file.hosts.length, 2);
  }

  // Unsupported version 3 file MUST NOT be overwritten on mutate.
  const futureYaml = "version: 3\nhosts:\n  - url: https://future.tail1234.ts.net\n";
  writeFileSync(path, futureYaml, "utf8");
  const rejectedFuture = mutateHostsYaml(path, (file) => {
    file.hosts.push({ url: "https://added.tail1234.ts.net" });
    return true;
  });
  assert.equal(rejectedFuture.ok, false);
  assert.equal(readFileSync(path, "utf8"), futureYaml);

  // Corrupt / credential-bearing file MUST NOT be overwritten on mutate.
  const corruptYaml = "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n    token: leaked\n";
  writeFileSync(path, corruptYaml, "utf8");
  const rejectedCorrupt = mutateHostsYaml(path, () => true);
  assert.equal(rejectedCorrupt.ok, false);
  assert.equal(readFileSync(path, "utf8"), corruptYaml);
});

test("shared fixtures under configs/fixtures/hosts-yaml (and v2-cases.json when present)", () => {
  const defaultFixturesDir = join(__dirname, "..", "..", "..", "configs", "fixtures", "hosts-yaml");
  const fixturesDir = process.env.HOSTS_YAML_V2_FIXTURES_DIR?.trim() || defaultFixturesDir;
  const v2SuitePath = join(fixturesDir, "v2-cases.json");

  if (existsSync(v2SuitePath)) {
    const suite = JSON.parse(readFileSync(v2SuitePath, "utf8")) as {
      version: number;
      parse_valid: Array<{ name: string; file?: string; yaml?: string; expected: HostsYamlFile & { default_host?: string } }>;
      parse_invalid: Array<{ name: string; file?: string; yaml?: string }>;
      legacy_import: Array<{
        name: string;
        file?: string;
        yaml?: string;
        expect_ok: boolean;
        expected_hosts?: Array<{ url: string }>;
        expected_default_host?: string;
        expected_legacy_default?: string;
        expected_issue_kinds?: string[];
      }>;
      lookups: Array<{
        name: string;
        file?: string;
        yaml?: string;
        selector?: string;
        default_lookup?: boolean;
        expect_error?: string;
        expected_url?: string;
        expected_host_id?: string;
      }>;
      mutations: Array<{
        name: string;
        initial_yaml: string;
        op: string;
        args: Record<string, string>;
        expect_ok: boolean;
        expected?: HostsYamlFile & { default_host?: string };
      }>;
    };
    const readYaml = (c: { file?: string; yaml?: string }): string =>
      c.file ? readFileSync(join(fixturesDir, c.file), "utf8") : (c.yaml ?? "");
    const normalizeExpected = (exp: HostsYamlFile & { default_host?: string }): HostsYamlFile => {
      const out: HostsYamlFile = {
        version: 2,
        hosts: exp.hosts.map((h) => ({ url: h.url, ...(h.host_id ? { host_id: h.host_id } : {}) })),
      };
      if (exp.default_host) out.default_host = exp.default_host;
      if (exp.cache && Object.keys(exp.cache).length > 0) out.cache = exp.cache;
      return out;
    };

    for (const c of suite.parse_valid) {
      const parsed = parseHostsYaml(readYaml(c));
      assert.equal(parsed.ok, true, `parse_valid ${c.name}: ${parsed.ok ? "" : parsed.error}`);
      if (parsed.ok) {
        assert.deepEqual(parsed.file, normalizeExpected(c.expected), `parse_valid ${c.name}`);
      }
    }

    for (const c of suite.parse_invalid) {
      const parsed = parseHostsYaml(readYaml(c));
      assert.equal(parsed.ok, false, `parse_invalid ${c.name} must be rejected`);
    }

    for (const c of suite.legacy_import) {
      const parsed = parseHostsYaml(readYaml(c));
      assert.equal(parsed.ok, c.expect_ok, `legacy_import ${c.name}`);
      if (parsed.ok && c.expect_ok) {
        assert.equal(parsed.sourceVersion, 1, `legacy_import ${c.name} sourceVersion`);
        assert.deepEqual(parsed.file.hosts, c.expected_hosts ?? [], `legacy_import ${c.name} hosts`);
        assert.equal(parsed.file.default_host ?? "", c.expected_default_host ?? "", `legacy_import ${c.name} default_host`);
        assert.equal(
          parsed.legacyImport?.unresolvedDefaultName ?? "",
          c.expected_legacy_default ?? "",
          `legacy_import ${c.name} legacy_default`,
        );
        assert.deepEqual(
          parsed.legacyImport?.issues.map((i) => i.kind) ?? [],
          c.expected_issue_kinds ?? [],
          `legacy_import ${c.name} issue kinds`,
        );
      }
    }

    for (const c of suite.lookups) {
      const parsed = parseHostsYaml(readYaml(c));
      assert.equal(parsed.ok, true, `lookups ${c.name} parse`);
      if (!parsed.ok) continue;
      const res = c.default_lookup
        ? lookupHostsYamlDefault(parsed.file, parsed.legacyImport)
        : lookupHostsYamlTarget(parsed.file, c.selector ?? "");
      if (c.expect_error) {
        assert.equal(res.ok, false, `lookups ${c.name} expected error ${c.expect_error}`);
        if (!res.ok) {
          assert.equal(res.code, c.expect_error, `lookups ${c.name} error code`);
        }
      } else {
        assert.equal(res.ok, true, `lookups ${c.name}: ${res.ok ? "" : res.error}`);
        if (res.ok) {
          assert.equal(res.entry.url, c.expected_url, `lookups ${c.name} url`);
          assert.equal(res.entry.host_id, c.expected_host_id, `lookups ${c.name} host_id`);
        }
      }
    }

    for (const c of suite.mutations) {
      const d = tmpDir();
      const p = join(d, "hosts.yaml");
      writeFileSync(p, c.initial_yaml, "utf8");
      const res = mutateHostsYaml(p, (file) => {
        switch (c.op) {
          case "add_offline": {
            const norm = normalizeHostAddressInput(c.args.url);
            if (!norm.ok) throw new Error(norm.error);
            if (file.hosts.some((h) => h.url === norm.origin)) throw new Error("duplicate url");
            file.hosts.push({ url: norm.origin });
            return true;
          }
          case "upsert_verified": {
            const norm = normalizeHostAddressInput(c.args.url);
            if (!norm.ok) throw new Error(norm.error);
            const idx = file.hosts.findIndex((h) => h.url === norm.origin);
            const otherId = file.hosts.find((h, i) => i !== idx && h.host_id === c.args.host_id);
            if (otherId) throw new Error("duplicate host_id");
            if (idx >= 0) {
              if (file.hosts[idx].host_id && file.hosts[idx].host_id !== c.args.host_id) {
                throw new Error("host_id mismatch");
              }
              file.hosts[idx].host_id = c.args.host_id;
            } else {
              file.hosts.push({ url: norm.origin, host_id: c.args.host_id });
            }
            setYamlCacheEntry(file, c.args.host_id, {
              name: c.args.name,
              instanceColor: c.args.instance_color,
            });
            return true;
          }
          case "replace_identity": {
            const norm = normalizeHostAddressInput(c.args.url);
            if (!norm.ok) throw new Error(norm.error);
            const idx = file.hosts.findIndex((h) => h.url === norm.origin);
            if (idx < 0) throw new Error("not found");
            const oldId = file.hosts[idx].host_id;
            file.hosts[idx].host_id = c.args.host_id;
            if (oldId && file.default_host === oldId) delete file.default_host;
            if (oldId) pruneYamlCache(file, oldId);
            setYamlCacheEntry(file, c.args.host_id, {
              name: c.args.name,
              instanceColor: c.args.instance_color,
            });
            return true;
          }
          case "update_url_by_id": {
            const norm = normalizeHostAddressInput(c.args.url);
            if (!norm.ok) throw new Error(norm.error);
            const idx = file.hosts.findIndex((h) => h.host_id === c.args.host_id);
            if (idx < 0) throw new Error("not found");
            if (file.hosts.some((h, i) => i !== idx && h.url === norm.origin)) {
              throw new Error("duplicate url");
            }
            file.hosts[idx].url = norm.origin;
            if (c.args.name !== undefined || c.args.instance_color !== undefined) {
              setYamlCacheEntry(file, c.args.host_id, {
                name: c.args.name,
                instanceColor: c.args.instance_color,
              });
            }
            return true;
          }
          case "refresh_cache": {
            return setYamlCacheEntry(file, c.args.host_id, {
              name: c.args.name,
              instanceColor: c.args.instance_color,
            });
          }
          case "remove_by_id": {
            const idx = file.hosts.findIndex((h) => h.host_id === c.args.host_id);
            if (idx < 0) return false;
            const [removed] = file.hosts.splice(idx, 1);
            if (removed?.host_id) {
              if (file.default_host === removed.host_id) delete file.default_host;
              pruneYamlCache(file, removed.host_id);
            }
            return true;
          }
          case "set_default": {
            if (!file.hosts.some((h) => h.host_id === c.args.host_id)) {
              throw new Error("unregistered host_id");
            }
            file.default_host = c.args.host_id;
            return true;
          }
          default:
            throw new Error(`unknown op ${c.op}`);
        }
      });
      assert.equal(res.ok, c.expect_ok, `mutations ${c.name}: ${res.ok ? "" : res.error}`);
      if (c.expect_ok && c.expected) {
        const reloaded = loadHostsYaml(p);
        assert.equal(reloaded.ok, true, `mutations ${c.name} reload`);
        if (reloaded.ok) {
          assert.deepEqual(reloaded.file, normalizeExpected(c.expected), `mutations ${c.name}`);
        }
      } else if (!c.expect_ok) {
        assert.equal(readFileSync(p, "utf8"), c.initial_yaml, `mutations ${c.name} disk untouched`);
      }
      rmSync(d, { recursive: true, force: true });
    }
    return;
  }

  // Fallback when v2-cases.json has not yet landed in this branch: exercise legacy v1 cases.json.
  const suite = JSON.parse(readFileSync(join(fixturesDir, "cases.json"), "utf8")) as {
    version: number;
    parse_valid?: Array<{ name: string; file?: string; yaml?: string; expected?: unknown }>;
    parse_invalid?: Array<{ name: string; file?: string; yaml?: string }>;
  };

  const readCaseYaml = (c: { file?: string; yaml?: string }): string =>
    c.file ? readFileSync(join(fixturesDir, c.file), "utf8") : (c.yaml ?? "");

  for (const c of suite.parse_valid ?? []) {
    const parsed = parseHostsYaml(readCaseYaml(c));
    assert.equal(parsed.ok, true, `v1 fixture ${c.name} should safely import`);
    if (parsed.ok) {
      assert.equal(parsed.sourceVersion, 1);
      assert.equal(parsed.file.version, 2);
      for (const h of parsed.file.hosts) {
        assert.ok(h.url.startsWith("https://"), `${c.name}: imported ${h.url} must be HTTPS`);
        assert.equal(h.host_id, undefined, `${c.name}: legacy import must remain unverified`);
      }
    }
  }
  for (const c of suite.parse_invalid ?? []) {
    if (c.name === "unsupported-version" || c.name === "duplicate-names") continue;
    const parsed = parseHostsYaml(readCaseYaml(c));
    assert.equal(parsed.ok, false, `invalid fixture ${c.name} must be rejected`);
  }
});

test("acquireHostsYamlWlock serializes writers, reaps stale .wlock directories, and times out on live lock", async () => {
  const dir = tmpDir();
  const hostsPath = join(dir, "hosts.yaml");
  const wlockDir = `${hostsPath}${WLOCK_SUFFIX}`;

  // Stale lock reaping.
  mkdirSync(wlockDir, { mode: 0o700 });
  writeFileSync(
    join(wlockDir, WLOCK_OWNER_FILE),
    JSON.stringify({ pid: 99999, ts: Date.now() - 60_000, token: "stale-tok" }),
  );
  const unlockReaped = acquireHostsYamlWlock(hostsPath, { waitMs: 500, pollMs: 10, staleMs: 5000 });
  assert.equal(existsSync(wlockDir), true);
  unlockReaped();
  assert.equal(existsSync(wlockDir), false);

  // Live lock causes timeout.
  const unlockLive = acquireHostsYamlWlock(hostsPath, { waitMs: 500, pollMs: 10, staleMs: 60_000 });
  try {
    assert.throws(
      () => acquireHostsYamlWlock(hostsPath, { waitMs: 80, pollMs: 15, staleMs: 60_000 }),
      /Timed out waiting for hosts\.yaml write lock/,
    );
  } finally {
    unlockLive();
  }

  // Concurrent child writers preserve every entry via .wlock.
  saveHostsYaml(hostsPath, { version: 2, hosts: [] });
  const modulePath = join(__dirname, "hosts-yaml.js");
  const spawnWriter = (idx: number): Promise<void> =>
    new Promise((resolvePromise, reject) => {
      const script = `
        const { mutateHostsYaml } = require(${JSON.stringify(modulePath)});
        const res = mutateHostsYaml(${JSON.stringify(hostsPath)}, (file) => {
          file.hosts.push({ url: "https://peer-${idx}.tail1234.ts.net" });
          return true;
        });
        if (!res.ok) { console.error(res.error); process.exit(1); }
      `;
      const child = spawn(process.execPath, ["-e", script], { stdio: "inherit" });
      child.on("exit", (code) => {
        if (code === 0) resolvePromise();
        else reject(new Error(`writer ${idx} exited with code ${code}`));
      });
    });

  await Promise.all([spawnWriter(1), spawnWriter(2), spawnWriter(3), spawnWriter(4)]);
  const loaded = loadHostsYaml(hostsPath);
  assert.equal(loaded.ok, true);
  if (loaded.ok) {
    assert.equal(loaded.file.hosts.length, 4);
    assert.deepEqual(
      loaded.file.hosts.map((h) => h.url).sort(),
      [
        "https://peer-1.tail1234.ts.net",
        "https://peer-2.tail1234.ts.net",
        "https://peer-3.tail1234.ts.net",
        "https://peer-4.tail1234.ts.net",
      ],
    );
  }
  rmSync(dir, { recursive: true, force: true });
});
