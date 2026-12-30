import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, statSync, utimesSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  HOSTS_YAML_MAX_NAME_LENGTH,
  WLOCK_OWNER_FILE,
  WLOCK_SUFFIX,
  acquireHostsYamlWlock,
  loadHostsYaml,
  mutateHostsYaml,
  normalizeStrictOrigin,
  parseHostsYaml,
  resolveHostsYamlPath,
  sanitizeYamlHostName,
  saveHostsYaml,
  serializeHostsYaml,
  shortHostLabel,
  validateStrictOrigin,
  validateYamlHostName,
} from "./hosts-yaml";

function tmpDir(): string {
  return mkdtempSync(join(tmpdir(), "rk-desktop-hosts-yaml-"));
}

test("resolveHostsYamlPath honors GRID_CONFIG_DIR over HOME and XDG_CONFIG_HOME", () => {
  const path = resolveHostsYamlPath(
    { GRID_CONFIG_DIR: "  /tmp/e2e-config  ", XDG_CONFIG_HOME: "/tmp/custom-xdg" },
    "/Users/tester",
    () => false,
  );
  assert.equal(path, join("/tmp/e2e-config", "hosts.yaml"));
});

test("resolveHostsYamlPath resolves ~/.config/grid/hosts.yaml and ignores XDG_CONFIG_HOME and foreign homes", () => {
  const home = "/Users/tester";
  const gridDir = join(home, ".config", "grid");
  const hexokitDir = join(home, ".config", "hexokit");
  const legacyDir = join(home, ".config", "run-kit");
  const env = { XDG_CONFIG_HOME: "/tmp/custom-xdg" };

  assert.equal(
    resolveHostsYamlPath(env, home, () => false),
    join(gridDir, "hosts.yaml"),
  );
  assert.equal(
    resolveHostsYamlPath(env, home, (p) => p === legacyDir || p === hexokitDir),
    join(gridDir, "hosts.yaml"),
  );
  assert.equal(
    resolveHostsYamlPath(env, home, (p) => p === gridDir || p === legacyDir),
    join(gridDir, "hosts.yaml"),
  );
});

test("normalizeStrictOrigin normalizes valid URLs and rejects invalid or credentialed inputs", () => {
  const valid: [string, string][] = [
    ["https://hk-loom2.tail1234.ts.net", "https://hk-loom2.tail1234.ts.net"],
    ["HTTPS://HK-Loom2.tail1234.ts.net:443/api/health?x=1#frag", "https://hk-loom2.tail1234.ts.net"],
    ["  http://127.0.0.1:80/mcp  ", "http://127.0.0.1"],
    ["http://127.0.0.1:6123/some/path", "http://127.0.0.1:6123"],
    ["https://[::1]:443/api", "https://[::1]"],
    ["https://[2001:DB8::1]:8443/", "https://[2001:db8::1]:8443"],
  ];
  for (const [raw, want] of valid) {
    assert.deepEqual(normalizeStrictOrigin(raw), { ok: true, origin: want }, raw);
  }

  const invalid = [
    "",
    "   ",
    "ssh://box",
    "ftp://box.local",
    "box.local:6123",
    "https://user:pass@box.ts.net",
    "https://user@box.ts.net",
    "https://:@box.ts.net",
    "https://box.ts.net/foo bar",
    "https://box\t.ts.net",
    "https://box\n.ts.net",
    "https://box.ts.net:0",
    "https://box.ts.net:70000",
    "https://box.ts.net:abc",
  ];
  for (const raw of invalid) {
    assert.equal(normalizeStrictOrigin(raw).ok, false, raw);
  }
});

test("validateStrictOrigin rejects non-canonical origins", () => {
  assert.equal(validateStrictOrigin("https://hk-loom2.tail1234.ts.net"), "");
  assert.equal(validateStrictOrigin("http://[::1]:6123"), "");
  for (const nonCanonical of [
    "",
    " https://box.ts.net",
    "https://BOX.ts.net",
    "https://box.ts.net:443",
    "http://box.local:80",
    "https://box.ts.net/",
    "https://box.ts.net/api",
    "https://box.ts.net?",
    "https://box.ts.net#",
    "https://u:p@box.ts.net",
  ]) {
    assert.notEqual(validateStrictOrigin(nonCanonical), "", nonCanonical);
  }
});

test("validateYamlHostName enforces length and identifier characters", () => {
  assert.equal(validateYamlHostName("loom2"), "");
  assert.equal(validateYamlHostName("hk-loom_2"), "");
  assert.equal(validateYamlHostName("a".repeat(HOSTS_YAML_MAX_NAME_LENGTH)), "");

  for (const bad of [
    "",
    "-leading",
    "has space",
    "has.dot",
    "has:colon",
    "has/slash",
    "a".repeat(HOSTS_YAML_MAX_NAME_LENGTH + 1),
  ]) {
    assert.notEqual(validateYamlHostName(bad), "", bad);
  }
});

test("shortHostLabel strips FQDN suffixes while preserving IPv4, leading-dot, and plain labels", () => {
  assert.equal(
    shortHostLabel("dev-ws-sahil-04.asia-south1-a.c.dev2-k8s.internal"),
    "dev-ws-sahil-04",
  );
  assert.equal(shortHostLabel("MacBook-Pro.local"), "MacBook-Pro");
  assert.equal(shortHostLabel("  loom2  "), "loom2");
  assert.equal(shortHostLabel("10.0.0.1"), "10.0.0.1");
  assert.equal(shortHostLabel(".local"), ".local");
  assert.equal(shortHostLabel("   "), "");
});

test("sanitizeYamlHostName slugifies, falls back to origin hostname, and resolves collisions", () => {
  const empty = new Set<string>();
  assert.equal(sanitizeYamlHostName("My.Box/1!", "https://1.2.3.4", empty), "my-box-1");
  assert.equal(sanitizeYamlHostName("   ", "https://hk-loom2.tail1234.ts.net", empty), "hk-loom2");
  assert.equal(sanitizeYamlHostName("---", "http://127.0.0.1:6123", empty), "127-0-0-1");

  const existing = new Set(["loom", "loom-2"]);
  assert.equal(sanitizeYamlHostName("loom", "https://loom.ts.net", existing), "loom-3");

  const long = "a".repeat(HOSTS_YAML_MAX_NAME_LENGTH);
  const longExisting = new Set([long]);
  const suffixed = sanitizeYamlHostName(long, "https://a.ts.net", longExisting);
  assert.equal(suffixed.length, HOSTS_YAML_MAX_NAME_LENGTH);
  assert.equal(suffixed.endsWith("-2"), true);
  assert.equal(validateYamlHostName(suffixed), "");
});

test("parseHostsYaml accepts Go yaml.v3 4-space output and round-trips cleanly", () => {
  const goYaml = [
    "version: 1",
    "hosts:",
    "    - name: loom2",
    "      url: https://hk-loom2.tail1234.ts.net",
    "      canonical_url: https://hk-loom2.tail1234.ts.net",
    "    - name: studio_mac",
    "      url: http://100.101.2.3:6123",
    "",
  ].join("\n");
  const parsed = parseHostsYaml(goYaml);
  assert.equal(parsed.ok, true);
  if (!parsed.ok) return;
  assert.deepEqual(parsed.file, {
    version: 1,
    hosts: [
      {
        name: "loom2",
        url: "https://hk-loom2.tail1234.ts.net",
        canonical_url: "https://hk-loom2.tail1234.ts.net",
      },
      {
        name: "studio_mac",
        url: "http://100.101.2.3:6123",
      },
    ],
  });

  const reserialized = serializeHostsYaml(parsed.file);
  assert.deepEqual(parseHostsYaml(reserialized), parsed);
});

test("parseHostsYaml handles 2-space indent, comments, quoted scalars, CRLF, and empty lists", () => {
  const handEdited = [
    "# Shared hosts file",
    "version: 1 # schema",
    "hosts:",
    "  - url: 'https://hk-box.tail1234.ts.net' # url first",
    '    name: "hk_box"',
    "    canonical_url: https://hk-box.tail1234.ts.net",
    "",
  ].join("\r\n");
  const parsed = parseHostsYaml(handEdited);
  assert.equal(parsed.ok, true);
  if (!parsed.ok) return;
  assert.deepEqual(parsed.file.hosts, [
    {
      name: "hk_box",
      url: "https://hk-box.tail1234.ts.net",
      canonical_url: "https://hk-box.tail1234.ts.net",
    },
  ]);

  assert.deepEqual(parseHostsYaml("version: 1\nhosts: []\n"), {
    ok: true,
    file: { version: 1, hosts: [] },
  });
  assert.deepEqual(parseHostsYaml("version: 1\nhosts:\n"), {
    ok: true,
    file: { version: 1, hosts: [] },
  });
  assert.equal(serializeHostsYaml({ version: 1, hosts: [] }), "version: 1\nhosts: []\n");
});

test("parseHostsYaml rejects corrupt, unsupported-version, credentialed, or duplicate entries", () => {
  const badDocs = [
    "version: 2\nhosts: []\n",
    "hosts: []\n",
    "version: 1\nhosts:\n\t- name: a\n\t  url: https://a.ts.net\n",
    "version: 1\nhosts:\n  - name: a\n    url: https://u:p@box.ts.net\n",
    "version: 1\nhosts:\n  - name: dup\n    url: https://a.ts.net\n  - name: dup\n    url: https://b.ts.net\n",
    "version: 1\nhosts:\n  - name: -bad\n    url: https://a.ts.net\n",
    "version: 1\nhosts:\n  - name: a\n    url: https://a.ts.net/path\n",
  ];
  for (const doc of badDocs) {
    assert.equal(parseHostsYaml(doc).ok, false, doc);
  }
});

test("loadHostsYaml, saveHostsYaml, and mutateHostsYaml persist atomically and never clobber corrupt files", () => {
  const dir = tmpDir();
  const yamlPath = join(dir, "nested", "hosts.yaml");

  const missing = loadHostsYaml(yamlPath);
  assert.deepEqual(missing, {
    ok: true,
    file: { version: 1, hosts: [] },
    missing: true,
  });

  saveHostsYaml(yamlPath, {
    version: 1,
    hosts: [{ name: "loom2", url: "https://hk-loom2.tail1234.ts.net" }],
  });
  assert.deepEqual(readdirSync(join(dir, "nested")), ["hosts.yaml"]);
  if (process.platform !== "win32") {
    assert.equal(statSync(yamlPath).mode & 0o777, 0o644);
  }

  // No-op mutation leaves file byte-identical.
  const beforeNoop = readFileSync(yamlPath, "utf8");
  const noop = mutateHostsYaml(yamlPath, () => false);
  assert.equal(noop.ok, true);
  assert.equal(readFileSync(yamlPath, "utf8"), beforeNoop);

  // Corrupt file is rejected without overwriting disk contents.
  const corruptContent = "version: 2\nhosts:\n  - name: broken\n";
  writeFileSync(yamlPath, corruptContent, "utf8");
  const loadedCorrupt = loadHostsYaml(yamlPath);
  assert.equal(loadedCorrupt.ok, false);
  const mutatedCorrupt = mutateHostsYaml(yamlPath, (f) => {
    f.hosts.push({ name: "added", url: "https://added.ts.net" });
    return true;
  });
  assert.equal(mutatedCorrupt.ok, false);
  assert.equal(readFileSync(yamlPath, "utf8"), corruptContent);
});

test("resolveHostsYamlPath with channel=grid options resolves grid and skips run-kit fallback", () => {
  const home = "/Users/tester";
  const legacyDir = join(home, ".config", "run-kit");
  const gridDir = join(home, ".config", "grid");
  const opts = { homeName: "grid", useLegacyFallback: false };

  assert.equal(
    resolveHostsYamlPath({}, home, (p) => p === legacyDir, opts),
    join(gridDir, "hosts.yaml"),
  );
  assert.equal(
    resolveHostsYamlPath({ GRID_CONFIG_DIR: "/tmp/custom" }, home, () => false, opts),
    join("/tmp/custom", "hosts.yaml"),
  );
});

test("shared cross-language fixtures under configs/fixtures/hosts-yaml", () => {
  const fixturesDir = join(__dirname, "..", "..", "..", "configs", "fixtures", "hosts-yaml");
  interface FixtureHost {
    name: string;
    url: string;
    canonical_url?: string;
  }
  interface FixtureExpected {
    version: 1;
    default_host: string;
    hosts: FixtureHost[];
  }
  interface FixtureSuite {
    parse_valid: Array<{
      name: string;
      file?: string;
      yaml?: string;
      expected: FixtureExpected;
    }>;
    parse_invalid: Array<{
      name: string;
      yaml: string;
    }>;
    mutations: Array<{
      name: string;
      initial_yaml: string;
      op: string;
      args: Record<string, string>;
      expect_ok: boolean;
      expected?: FixtureExpected;
    }>;
  }

  const suite = JSON.parse(readFileSync(join(fixturesDir, "cases.json"), "utf8")) as FixtureSuite;

  const normalizeExpected = (exp: FixtureExpected) => ({
    version: exp.version,
    ...(exp.default_host !== "" ? { default_host: exp.default_host } : {}),
    hosts: exp.hosts,
  });

  for (const tc of suite.parse_valid) {
    const content = tc.file ? readFileSync(join(fixturesDir, tc.file), "utf8") : (tc.yaml ?? "");
    const parsed = parseHostsYaml(content);
    assert.equal(parsed.ok, true, `valid/${tc.name}: ${parsed.ok ? "" : parsed.error}`);
    if (!parsed.ok) continue;
    assert.deepEqual(parsed.file, normalizeExpected(tc.expected), `valid/${tc.name}`);

    const reserialized = serializeHostsYaml(parsed.file);
    assert.deepEqual(parseHostsYaml(reserialized), parsed, `roundtrip/${tc.name}`);
  }

  for (const tc of suite.parse_invalid) {
    const dir = tmpDir();
    const yamlPath = join(dir, "hosts.yaml");
    writeFileSync(yamlPath, tc.yaml, "utf8");
    const res = loadHostsYaml(yamlPath);
    assert.equal(res.ok, false, `invalid/${tc.name} should fail`);
    assert.equal(readFileSync(yamlPath, "utf8"), tc.yaml, `invalid/${tc.name} must not mutate disk`);
  }

  for (const tc of suite.mutations) {
    const dir = tmpDir();
    const yamlPath = join(dir, "hosts.yaml");
    writeFileSync(yamlPath, tc.initial_yaml, "utf8");
    const res = mutateHostsYaml(yamlPath, (file) => {
      if (tc.op === "add") {
        if (file.hosts.some((h) => h.name === tc.args.name)) {
          throw new Error("name collision");
        }
        file.hosts.push({
          name: tc.args.name,
          url: tc.args.url,
          ...(tc.args.canonical_url ? { canonical_url: tc.args.canonical_url } : {}),
        });
        return true;
      }
      if (tc.op === "edit_url") {
        const idx = file.hosts.findIndex((h) => h.name === tc.args.name);
        if (idx < 0) throw new Error("host not found");
        const normNew = normalizeStrictOrigin(tc.args.url);
        if (!normNew.ok) throw new Error(normNew.error);
        for (let i = 0; i < file.hosts.length; i++) {
          if (i === idx) continue;
          if (file.hosts[i].url === normNew.origin || file.hosts[i].canonical_url === normNew.origin) {
            throw new Error("url collision");
          }
        }
        file.hosts[idx].url = normNew.origin;
        if (tc.args.canonical_url) {
          file.hosts[idx].canonical_url = tc.args.canonical_url;
        }
        return true;
      }
      if (tc.op === "rename") {
        const idx = file.hosts.findIndex((h) => h.name === tc.args.name);
        if (idx < 0) throw new Error("host not found");
        if (file.hosts.some((h, i) => i !== idx && h.name === tc.args.new_name)) {
          throw new Error("name collision");
        }
        const oldName = file.hosts[idx].name;
        file.hosts[idx].name = tc.args.new_name;
        if (file.default_host === oldName) {
          file.default_host = tc.args.new_name;
        }
        return true;
      }
      if (tc.op === "remove") {
        const idx = file.hosts.findIndex((h) => h.name === tc.args.name);
        if (idx < 0) throw new Error("host not found");
        const [removed] = file.hosts.splice(idx, 1);
        if (removed && file.default_host === removed.name) {
          delete file.default_host;
        }
        return true;
      }
      throw new Error(`unknown op ${tc.op}`);
    });

    assert.equal(res.ok, tc.expect_ok, `mutation/${tc.name}`);
    if (tc.expect_ok && tc.expected && res.ok) {
      assert.deepEqual(res.file, normalizeExpected(tc.expected), `mutation/${tc.name}`);
      const reloaded = loadHostsYaml(yamlPath);
      assert.equal(reloaded.ok, true);
      if (reloaded.ok) {
        assert.deepEqual(reloaded.file, normalizeExpected(tc.expected));
      }
    } else if (!tc.expect_ok) {
      assert.equal(
        readFileSync(yamlPath, "utf8"),
        tc.initial_yaml,
        `mutation/${tc.name} failed write must leave disk untouched`,
      );
    }
  }
});

test("acquireHostsYamlWlock serializes writers, reaps stale .wlock directories, and times out on live lock", async () => {
  const dir = tmpDir();
  const yamlPath = join(dir, "hosts.yaml");
  saveHostsYaml(yamlPath, { version: 1, default_host: "alpha", hosts: [{ name: "alpha", url: "https://alpha.ts.net" }] });

  // Stale .wlock with expired owner.json ts is reaped without corrupting hosts.yaml.
  const wlockDir = `${yamlPath}${WLOCK_SUFFIX}`;
  mkdirSync(wlockDir, { mode: 0o700 });
  writeFileSync(
    join(wlockDir, WLOCK_OWNER_FILE),
    JSON.stringify({ pid: 999999, ts: Date.now() - 60_000, token: "crashed" }),
    "utf8",
  );
  const res1 = mutateHostsYaml(yamlPath, (file) => {
    file.hosts.push({ name: "beta", url: "https://beta.ts.net" });
    return true;
  });
  assert.equal(res1.ok, true);

  // Stale empty .wlock with old mtime is also reaped.
  mkdirSync(wlockDir, { mode: 0o700 });
  const past = new Date(Date.now() - 60_000);
  utimesSync(wlockDir, past, past);
  const res2 = mutateHostsYaml(yamlPath, (file) => {
    file.hosts.push({ name: "gamma", url: "https://gamma.ts.net" });
    return true;
  });
  assert.equal(res2.ok, true);

  // Live lock held by another process causes bounded timeout when not stale.
  const unlock = acquireHostsYamlWlock(yamlPath, { waitMs: 500, pollMs: 10, staleMs: 30_000 });
  try {
    const blocked = mutateHostsYaml(
      yamlPath,
      (file) => {
        file.hosts.push({ name: "blocked", url: "https://blocked.ts.net" });
        return true;
      },
      { waitMs: 80, pollMs: 10, staleMs: 30_000 },
    );
    assert.equal(blocked.ok, false);
  } finally {
    unlock();
  }

  // Parallel child processes mutating concurrently via mutateHostsYaml preserve all entries.
  const workerScript = `
    const { mutateHostsYaml } = require(${JSON.stringify(join(__dirname, "hosts-yaml.js"))});
    const [yamlPath, name, url] = process.argv.slice(1);
    const res = mutateHostsYaml(yamlPath, (f) => {
      if (!f.hosts.some((h) => h.name === name)) {
        f.hosts.push({ name, url });
        return true;
      }
      return false;
    });
    if (!res.ok) process.exit(1);
  `;
  const children = Array.from({ length: 6 }, (_, i) =>
    new Promise<void>((resolve, reject) => {
      const child = spawn(
        process.execPath,
        ["-e", workerScript, yamlPath, `worker-${i}`, `https://worker-${i}.ts.net`],
        { stdio: "inherit" },
      );
      child.on("exit", (code) => (code === 0 ? resolve() : reject(new Error(`exit ${code}`))));
      child.on("error", reject);
    }),
  );
  await Promise.all(children);

  const final = loadHostsYaml(yamlPath);
  assert.equal(final.ok, true);
  if (!final.ok) return;
  assert.equal(final.file.default_host, "alpha");
  assert.equal(final.file.hosts.length, 9);
});
