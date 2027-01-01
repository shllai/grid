import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  addHost,
  canAutoSwitchHostUrl,
  dismissRetiredSshHost,
  findHostByIdentity,
  findHostByOrigin,
  hostInfos,
  isHostAccentHex,
  isTsnetOrigin,
  loadHosts,
  localHostKey,
  mergeSettingsTabIntoRoute,
  migrateHostUrl,
  moveHost,
  normalizeOrigin,
  reconcileHostHealth,
  refreshCachedHostName,
  removeHost,
  replaceHostIdentity,
  resolveActiveHost,
  setActiveHost,
  setHostAccentColor,
  setHostCanonicalUrl,
  setHostLastPath,
  setHostName,
  setHostUrl,
  syncHostsWithYaml,
  unverifiedHostKey,
} from "./hosts";
import { loadHostsYaml, saveHostsYaml } from "./hosts-yaml";
import { loadPrefs } from "./prefs";

function makeRig(): { dir: string; yamlPath: string; cleanup: () => void } {
  const dir = mkdtempSync(join(tmpdir(), "grid-desktop-hosts-"));
  const yamlPath = join(dir, "hosts.yaml");
  return {
    dir,
    yamlPath,
    cleanup: () => rmSync(dir, { recursive: true, force: true }),
  };
}

const HOST_A = "host_y8m4k2qx7n3p";
const HOST_B = "host_0123456789ab";
const HOST_C = "host_9876543210cd";
const HOST_LOCAL = "host_abcdef012345";

test("normalizeOrigin normalizes URLs, expands bare *.ts.net to HTTPS, and rejects unsafe inputs", () => {
  assert.deepEqual(normalizeOrigin("https://Build.Tail1234.ts.net:443/tab_123?x=1"), {
    ok: true,
    origin: "https://build.tail1234.ts.net",
  });
  assert.deepEqual(normalizeOrigin("grid-build.tail1234.ts.net"), {
    ok: true,
    origin: "https://grid-build.tail1234.ts.net",
  });
  assert.equal(normalizeOrigin("ftp://example.com").ok, false);
  assert.equal(normalizeOrigin("https://user:pass@build.tail1234.ts.net").ok, false);
  assert.equal(normalizeOrigin("garbage").ok, false);
});

test("zero writes to hosts.json across all host registry mutations", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    const added = addHost(dir, "Build", "https://grid-build.tail1234.ts.net", {
      hostId: HOST_A,
      instanceColor: "blue-3",
      yamlPath,
    });
    assert.equal(added.ok, true);
    if (!added.ok) return;
    assert.equal(added.host.id, HOST_A);
    assert.equal(added.host.verified, true);
    assert.equal(added.host.accentColor, "#1289e7");
    assert.equal(added.host.instanceColor, "blue-3");

    setHostLastPath(dir, HOST_A, "/workspace/ws1", yamlPath);
    setHostName(dir, HOST_A, "Build Primary", yamlPath);
    setHostAccentColor(dir, HOST_A, "green-3", yamlPath);

    // Local loopback entry goes to prefs.json, never hosts.yaml or hosts.json.
    const localAdded = addHost(dir, "My Mac", "http://127.0.0.1:6133", {
      hostId: HOST_LOCAL,
      yamlPath,
    });
    assert.equal(localAdded.ok, true);
    moveHost(dir, HOST_A, 1, yamlPath);
    setActiveHost(dir, HOST_A, yamlPath);

    assert.equal(existsSync(join(dir, "hosts.json")), false, "hosts.json must never be written");
    assert.equal(existsSync(join(dir, "prefs.json")), true, "viewer choices live in prefs.json");
    assert.equal(existsSync(yamlPath), true, "remote registrations live in hosts.yaml");

    const yamlLoaded = loadHostsYaml(yamlPath);
    assert.equal(yamlLoaded.ok, true);
    if (yamlLoaded.ok) {
      assert.equal(yamlLoaded.file.hosts.length, 1);
      assert.equal(yamlLoaded.file.hosts[0].url, "https://grid-build.tail1234.ts.net");
      assert.equal(yamlLoaded.file.hosts[0].host_id, HOST_A);
      assert.equal(yamlLoaded.file.cache?.[HOST_A]?.name, "Build Primary");
      assert.equal(yamlLoaded.file.cache?.[HOST_A]?.instance_color, "green-3");
    }

    const prefs = loadPrefs(dir);
    assert.equal(prefs.hosts?.activeKey, HOST_A);
    assert.equal(prefs.hosts?.lastPaths[HOST_A], "/workspace/ws1");
    assert.deepEqual(prefs.hosts?.order, [HOST_LOCAL, HOST_A]);
  } finally {
    cleanup();
  }
});

test("offline edits: unverified entry lacks host_id and promotes cleanly to host_<12> on verification", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    // Offline add: no host_id yet -> unverified key.
    const added = addHost(dir, "Build Offline", "https://grid-build.tail1234.ts.net", { yamlPath });
    assert.equal(added.ok, true);
    if (!added.ok) return;
    const unverifiedId = unverifiedHostKey("https://grid-build.tail1234.ts.net");
    assert.equal(added.host.id, unverifiedId);
    assert.equal(added.host.verified, false);
    assert.equal(added.host.name, "Build Offline");

    setHostLastPath(dir, unverifiedId, "/workspace/offline-ws", yamlPath);

    // Offline URL edit keeps unverified state and migrates prefs key.
    const afterUrlEdit = setHostUrl(dir, unverifiedId, "https://grid-build-2.tail1234.ts.net", yamlPath);
    const editedKey = unverifiedHostKey("https://grid-build-2.tail1234.ts.net");
    assert.equal(afterUrlEdit.hosts[0].id, editedKey);
    assert.equal(afterUrlEdit.activeId, editedKey);
    assert.equal(afterUrlEdit.hosts[0].lastPath, undefined); // dropped on URL change

    setHostLastPath(dir, editedKey, "/plan/alpha", yamlPath);

    // Online verification via /api/health promotes unverified key -> durable host_<12>.
    const verified = reconcileHostHealth(
      dir,
      editedKey,
      {
        hostId: HOST_A,
        hostname: "build-vm.internal",
        instanceName: "Build",
        instanceColor: "blue-3",
      },
      yamlPath,
    );
    assert.equal(verified.ok, true);
    if (!verified.ok) return;
    assert.equal(verified.id, HOST_A);
    assert.equal(verified.promotedFrom, editedKey);
    assert.equal(verified.host.verified, true);
    assert.equal(verified.host.name, "Build");
    assert.equal(verified.host.instanceColor, "blue-3");
    assert.equal(verified.host.accentColor, "#1289e7");
    assert.equal(verified.host.lastPath, "/plan/alpha");
    assert.equal(verified.list.activeId, HOST_A);

    const yamlLoaded = loadHostsYaml(yamlPath);
    assert.equal(yamlLoaded.ok, true);
    if (yamlLoaded.ok) {
      assert.equal(yamlLoaded.file.hosts[0].host_id, HOST_A);
      assert.deepEqual(yamlLoaded.file.cache?.[HOST_A], {
        name: "Build",
        instance_color: "blue-3",
      });
    }
  } finally {
    cleanup();
  }
});

test("no cache: deleting cache from hosts.yaml keeps registrations, identity checks, default_host, and viewer prefs intact", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [
        { url: "https://grid-build.tail1234.ts.net", host_id: HOST_A },
        { url: "https://grid-stage.tail1234.ts.net", host_id: HOST_B },
      ],
      default_host: HOST_A,
    });
    setActiveHost(dir, HOST_B, yamlPath);
    setHostLastPath(dir, HOST_B, "/workspace/stage", yamlPath);

    const list = loadHosts(dir, yamlPath);
    assert.equal(list.yamlError, undefined);
    assert.equal(list.defaultHostId, HOST_A);
    assert.equal(list.activeId, HOST_B);
    assert.equal(list.hosts.length, 2);
    assert.equal(list.hosts[0].id, HOST_A);
    assert.equal(list.hosts[0].verified, true);
    assert.equal(list.hosts[0].isDefault, true);
    assert.equal(list.hosts[0].name, "grid-build"); // fallback label from origin
    assert.equal(list.hosts[0].accentColor, undefined);
    assert.equal(list.hosts[1].lastPath, "/workspace/stage");
  } finally {
    cleanup();
  }
});

test("refreshing host health updates name and color including clears", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    addHost(dir, "Build", "https://grid-build.tail1234.ts.net", {
      hostId: HOST_A,
      instanceColor: "blue-3",
      yamlPath,
    });

    // Clear instanceColor and clear instanceName (falls back to shortHostLabel(hostname)).
    const cleared = reconcileHostHealth(
      dir,
      HOST_A,
      {
        hostId: HOST_A,
        hostname: "prod-vm-01.us-east1.internal",
        instanceName: "",
        instanceColor: "",
      },
      yamlPath,
    );
    assert.equal(cleared.ok, true);
    if (!cleared.ok) return;
    assert.equal(cleared.changed, true);
    assert.equal(cleared.host.name, "prod-vm-01");
    assert.equal(cleared.host.instanceColor, undefined);
    assert.equal(cleared.host.accentColor, undefined);

    const yamlAfter = loadHostsYaml(yamlPath);
    assert.equal(yamlAfter.ok, true);
    if (yamlAfter.ok) {
      assert.deepEqual(yamlAfter.file.cache?.[HOST_A], { name: "prod-vm-01" });
    }

    // Re-set via setHostAccentColor and then clear with "".
    const colored = setHostAccentColor(dir, HOST_A, "rose-2", yamlPath);
    assert.equal(colored.hosts[0].accentColor, "#fc7a9d");
    const clearedAgain = setHostAccentColor(dir, HOST_A, "", yamlPath);
    assert.equal(clearedAgain.hosts[0].accentColor, undefined);
    assert.equal(clearedAgain.hosts[0].instanceColor, undefined);
  } finally {
    cleanup();
  }
});

test("malformed and unsupported hosts.yaml files fail soft without overwriting disk and keep local host usable", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    addHost(dir, "This Mac", "http://127.0.0.1:6133", { hostId: HOST_LOCAL, yamlPath });

    const unsupported = "version: 3\nhosts:\n  - url: https://future.tail1234.ts.net\n";
    writeFileSync(yamlPath, unsupported, "utf8");

    const loaded = loadHosts(dir, yamlPath);
    assert.ok(loaded.yamlError?.includes("unsupported hosts.yaml version 3"));
    assert.equal(loaded.hosts.length, 1);
    assert.equal(loaded.hosts[0].id, HOST_LOCAL);
    assert.equal(loaded.hosts[0].isLocal, true);

    // Attempting to add a remote host refuses to clobber the unsupported file.
    const addRes = addHost(dir, "Peer", "https://peer.tail1234.ts.net", { yamlPath });
    assert.equal(addRes.ok, false);
    assert.equal(readFileSync(yamlPath, "utf8"), unsupported);

    // Corrupt YAML likewise fails soft and stays untouched.
    const corrupt = "version: 2\nhosts:\n  - url: https://a.tail1234.ts.net\n    password: nope\n";
    writeFileSync(yamlPath, corrupt, "utf8");
    const syncRes = syncHostsWithYaml(dir, yamlPath, loaded);
    assert.ok(syncRes.yamlError);
    assert.equal(readFileSync(yamlPath, "utf8"), corrupt);
  } finally {
    cleanup();
  }
});

test("local deduplication collapses remote hosts.yaml entry matching local canonicalUrl or host_id into one loopback entry", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    addHost(dir, "My Mac", "http://localhost:6133", {
      hostId: HOST_LOCAL,
      canonicalUrl: "https://my-mac.tail1234.ts.net",
      yamlPath,
    });
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [
        // Matches local host by canonicalUrl (even unverified) AND another by host_id.
        { url: "https://my-mac.tail1234.ts.net", host_id: HOST_LOCAL },
        { url: "https://peer.tail1234.ts.net", host_id: HOST_B },
      ],
      default_host: HOST_LOCAL,
      cache: {
        [HOST_B]: { name: "Peer", instance_color: "teal-3" },
      },
    });

    const list = loadHosts(dir, yamlPath);
    assert.equal(list.hosts.length, 2, "local host must appear exactly once");
    const local = list.hosts.find((h) => h.isLocal);
    assert.ok(local);
    assert.equal(local.url, "http://localhost:6133", "local traffic must stay on loopback");
    assert.equal(local.canonicalUrl, "https://my-mac.tail1234.ts.net");
    assert.equal(local.isDefault, true);

    // Attempting to add the local machine's HTTPS address as a remote host is rejected.
    const dupAdd = addHost(dir, "Dup Mac", "https://my-mac.tail1234.ts.net", {
      hostId: HOST_LOCAL,
      yamlPath,
    });
    assert.equal(dupAdd.ok, false);
    if (!dupAdd.ok) {
      assert.equal(dupAdd.conflict?.reason, "matches_local");
    }
  } finally {
    cleanup();
  }
});

test("ID conflicts: mismatched host_id stops without overwriting, blocks wrong-ID address changes, and supports explicit replacement", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [
        { url: "https://grid-build.tail1234.ts.net", host_id: HOST_A },
        { url: "https://grid-stage.tail1234.ts.net" },
      ],
      default_host: HOST_A,
      cache: {
        [HOST_A]: { name: "Build", instance_color: "blue-3" },
      },
    });

    // 1. Address reports a DIFFERENT host_id -> STOP!
    const mismatch = reconcileHostHealth(
      dir,
      HOST_A,
      {
        hostId: HOST_C,
        hostname: "impostor",
        instanceName: "Impostor",
        instanceColor: "red-3",
      },
      yamlPath,
    );
    assert.equal(mismatch.ok, false);
    if (!mismatch.ok) {
      assert.equal(mismatch.conflict.reason, "mismatch");
      assert.equal(mismatch.conflict.expectedHostId, HOST_A);
      assert.equal(mismatch.conflict.reportedHostId, HOST_C);
    }
    // Verify hosts.yaml and cache were NOT touched.
    const yamlAfterMismatch = loadHostsYaml(yamlPath);
    assert.equal(yamlAfterMismatch.ok, true);
    if (yamlAfterMismatch.ok) {
      assert.equal(yamlAfterMismatch.file.hosts[0].host_id, HOST_A);
      assert.equal(yamlAfterMismatch.file.default_host, HOST_A);
      assert.equal(yamlAfterMismatch.file.cache?.[HOST_A]?.name, "Build");
      assert.equal(yamlAfterMismatch.file.cache?.[HOST_C], undefined);
    }

    // 2. Unverified entry reporting an already-registered host_id -> duplicate conflict!
    const dupVerify = reconcileHostHealth(
      dir,
      unverifiedHostKey("https://grid-stage.tail1234.ts.net"),
      { hostId: HOST_A, hostname: "build-clone" },
      yamlPath,
    );
    assert.equal(dupVerify.ok, false);
    if (!dupVerify.ok) {
      assert.equal(dupVerify.conflict.reason, "duplicate");
      assert.equal(dupVerify.conflict.existingUrl, "https://grid-build.tail1234.ts.net");
    }

    // 3. Address change (migrateHostUrl) with mismatched host_id is rejected!
    const badMigrate = migrateHostUrl(
      dir,
      HOST_A,
      "https://grid-build-new.tail1234.ts.net",
      yamlPath,
      "https://grid-build-new.tail1234.ts.net",
      HOST_C,
    );
    assert.equal(badMigrate.ok, false);
    if (!badMigrate.ok) {
      assert.equal(badMigrate.conflict?.reason, "mismatch");
    }

    // 4. Address change with SAME host_id succeeds and preserves default_host + cache!
    const goodMigrate = migrateHostUrl(
      dir,
      HOST_A,
      "https://grid-build-renamed.tail1234.ts.net",
      yamlPath,
      "https://grid-build-renamed.tail1234.ts.net",
      HOST_A,
    );
    assert.equal(goodMigrate.ok, true);
    if (goodMigrate.ok) {
      assert.equal(goodMigrate.host.url, "https://grid-build-renamed.tail1234.ts.net");
      assert.equal(goodMigrate.host.id, HOST_A);
    }

    // 5. Explicit user-confirmed identity replacement updates host_id and clears old default_host!
    setActiveHost(dir, HOST_A, yamlPath);
    setHostLastPath(dir, HOST_A, "/workspace/old", yamlPath);
    const replaced = replaceHostIdentity(
      dir,
      HOST_A,
      {
        hostId: HOST_C,
        hostname: "rebuilt-box",
        instanceName: "Rebuilt",
        instanceColor: "amber-2",
      },
      yamlPath,
    );
    assert.equal(replaced.ok, true);
    if (!replaced.ok) return;
    assert.equal(replaced.previousId, HOST_A);
    assert.equal(replaced.host.id, HOST_C);
    assert.equal(replaced.host.name, "Rebuilt");
    assert.equal(replaced.list.activeId, HOST_C);
    assert.equal(replaced.host.lastPath, "/workspace/old");

    const yamlAfterReplace = loadHostsYaml(yamlPath);
    assert.equal(yamlAfterReplace.ok, true);
    if (yamlAfterReplace.ok) {
      assert.equal(yamlAfterReplace.file.hosts[0].host_id, HOST_C);
      assert.equal(yamlAfterReplace.file.default_host, undefined, "old default_host must be cleared");
      assert.equal(yamlAfterReplace.file.cache?.[HOST_A], undefined);
      assert.deepEqual(yamlAfterReplace.file.cache?.[HOST_C], {
        name: "Rebuilt",
        instance_color: "amber-2",
      });
    }
  } finally {
    cleanup();
  }
});

test("legacy SSH-only record in hosts.json NEVER becomes localhost and surfaces retiredSshHosts notice", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    const legacyJson = JSON.stringify({
      version: 1,
      activeId: "ssh-only-1",
      hosts: [
        {
          id: "ssh-only-1",
          name: "Prod GPU VM",
          url: "http://127.0.0.1:6133",
          sshTunnel: { target: "ubuntu@gpu-vm", remotePort: 6133 },
          canonicalUrl: "https://gpu-vm.tail1234.ts.net",
        },
        {
          id: "ssh-only-2",
          name: "Bastion",
          url: "http://127.0.0.1:6134",
          sshTunnel: { target: "ops@bastion", remotePort: 6134, sshPort: 2222 },
        },
      ],
    });
    const legacyPath = join(dir, "hosts.json");
    writeFileSync(legacyPath, legacyJson, "utf8");

    const list = loadHosts(dir, yamlPath);
    assert.equal(list.hosts.length, 0, "SSH-only records must NEVER become localhost or remote hosts");
    assert.equal(list.activeId, null, "activeId must be null, never localhost");
    assert.equal(existsSync(yamlPath), false, "hosts.yaml must not receive SSH records");
    assert.equal(readFileSync(legacyPath, "utf8"), legacyJson, "hosts.json must never be written");

    assert.deepEqual(list.retiredSshHosts, [
      {
        name: "Prod GPU VM",
        target: "ubuntu@gpu-vm",
        suggestedUrl: "https://gpu-vm.tail1234.ts.net",
      },
      {
        name: "Bastion",
        target: "ops@bastion",
      },
    ]);

    // Dismissing one notice keeps the other; dismissing all clears the list.
    const afterOne = dismissRetiredSshHost(dir, "ubuntu@gpu-vm", yamlPath);
    assert.deepEqual(afterOne.retiredSshHosts, [{ name: "Bastion", target: "ops@bastion" }]);
    const afterAll = dismissRetiredSshHost(dir, undefined, yamlPath);
    assert.equal(afterAll.retiredSshHosts, undefined);
  } finally {
    cleanup();
  }
});

test("legacy hosts.json upgrade preserves direct HTTPS entries, local loopback entries, and viewer choices without rewriting hosts.json", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    const legacyJson = JSON.stringify({
      version: 1,
      activeId: "legacy-remote",
      hosts: [
        {
          id: "legacy-local",
          name: "Studio Mac",
          url: "http://127.0.0.1:6133",
          lastPath: "/workspace/local-ws",
          accentColor: "#1289e7",
        },
        {
          id: "legacy-ssh",
          name: "Old SSH",
          url: "http://127.0.0.1:6133",
          sshTunnel: { target: "dev@old-box", remotePort: 6133 },
        },
        {
          id: "legacy-remote",
          name: "Build VM",
          url: "https://grid-build.tail1234.ts.net",
          lastPath: "/plan/shl-226",
        },
      ],
    });
    writeFileSync(join(dir, "hosts.json"), legacyJson, "utf8");

    const list = loadHosts(dir, yamlPath);
    assert.equal(list.hosts.length, 2);
    assert.equal(list.hosts[0].id, localHostKey("http://127.0.0.1:6133"));
    assert.equal(list.hosts[0].isLocal, true);
    assert.equal(list.hosts[0].lastPath, "/workspace/local-ws");
    assert.equal(list.hosts[0].accentColor, "#1289e7");

    const remoteKey = unverifiedHostKey("https://grid-build.tail1234.ts.net");
    assert.equal(list.hosts[1].id, remoteKey);
    assert.equal(list.hosts[1].verified, false);
    assert.equal(list.hosts[1].name, "Build VM");
    assert.equal(list.hosts[1].lastPath, "/plan/shl-226");
    assert.equal(list.activeId, remoteKey, "viewer active selection preserved");
    assert.deepEqual(list.retiredSshHosts, [{ name: "Old SSH", target: "dev@old-box" }]);
    assert.equal(readFileSync(join(dir, "hosts.json"), "utf8"), legacyJson);

    const yamlLoaded = loadHostsYaml(yamlPath);
    assert.equal(yamlLoaded.ok, true);
    if (yamlLoaded.ok) {
      assert.deepEqual(yamlLoaded.file, {
        version: 2,
        hosts: [{ url: "https://grid-build.tail1234.ts.net" }],
      });
    }
  } finally {
    cleanup();
  }
});

test("CLI default_host is preserved across viewer switches/reorders and cleared when removing default host", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [
        { url: "https://a.tail1234.ts.net", host_id: HOST_A },
        { url: "https://b.tail1234.ts.net", host_id: HOST_B },
      ],
      default_host: HOST_A,
      cache: {
        [HOST_A]: { name: "Alpha", instance_color: "blue-3" },
        [HOST_B]: { name: "Beta", instance_color: "green-3" },
      },
    });

    setActiveHost(dir, HOST_B, yamlPath);
    moveHost(dir, HOST_B, 0, yamlPath);
    const afterViewer = loadHostsYaml(yamlPath);
    assert.equal(afterViewer.ok, true);
    if (afterViewer.ok) {
      assert.equal(afterViewer.file.default_host, HOST_A, "viewer actions must never alter CLI default_host");
    }

    // Removing non-default preserves default_host.
    removeHost(dir, HOST_B, yamlPath);
    const afterRemoveB = loadHostsYaml(yamlPath);
    assert.equal(afterRemoveB.ok, true);
    if (afterRemoveB.ok) {
      assert.equal(afterRemoveB.file.default_host, HOST_A);
      assert.equal(afterRemoveB.file.cache?.[HOST_B], undefined);
    }

    // Removing default host clears default_host and prunes its cache.
    const afterRemoveA = removeHost(dir, HOST_A, yamlPath);
    assert.equal(afterRemoveA.hosts.length, 0);
    assert.equal(afterRemoveA.activeId, null);
    const yamlAfterRemoveA = loadHostsYaml(yamlPath);
    assert.equal(yamlAfterRemoveA.ok, true);
    if (yamlAfterRemoveA.ok) {
      assert.equal(yamlAfterRemoveA.file.default_host, undefined);
      assert.equal(yamlAfterRemoveA.file.cache, undefined);
    }
  } finally {
    cleanup();
  }
});

test("syncHostsWithYaml detects external CLI/server edits and removals cleanly", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [{ url: "https://a.tail1234.ts.net", host_id: HOST_A }],
      cache: { [HOST_A]: { name: "Alpha", instance_color: "blue-3" } },
    });
    const before = loadHosts(dir, yamlPath);

    // No-op sync reports changed: false.
    const noop = syncHostsWithYaml(dir, yamlPath, before);
    assert.equal(noop.changed, false);
    assert.deepEqual(noop.removedIds, []);

    // External CLI adds HOST_B and updates HOST_A cache.
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [
        { url: "https://a.tail1234.ts.net", host_id: HOST_A },
        { url: "https://b.tail1234.ts.net", host_id: HOST_B },
      ],
      cache: {
        [HOST_A]: { name: "Alpha Renamed", instance_color: "violet-3" },
        [HOST_B]: { name: "Beta" },
      },
    });
    const addedSync = syncHostsWithYaml(dir, yamlPath, before);
    assert.equal(addedSync.changed, true);
    assert.deepEqual(addedSync.removedIds, []);
    assert.equal(addedSync.list.hosts.length, 2);
    assert.equal(addedSync.list.hosts[0].name, "Alpha Renamed");

    // External CLI removes HOST_A.
    saveHostsYaml(yamlPath, {
      version: 2,
      hosts: [{ url: "https://b.tail1234.ts.net", host_id: HOST_B }],
      cache: { [HOST_B]: { name: "Beta" } },
    });
    const removedSync = syncHostsWithYaml(dir, yamlPath, addedSync.list);
    assert.equal(removedSync.changed, true);
    assert.deepEqual(removedSync.removedIds, [HOST_A]);
    assert.equal(removedSync.list.hosts.length, 1);
  } finally {
    cleanup();
  }
});

test("utility helpers: hostInfos, resolveActiveHost, findHostByOrigin, findHostByIdentity, isTsnetOrigin, canAutoSwitchHostUrl, mergeSettingsTabIntoRoute", () => {
  const { dir, yamlPath, cleanup } = makeRig();
  try {
    addHost(dir, "Local", "http://127.0.0.1:6133", {
      hostId: HOST_LOCAL,
      canonicalUrl: "https://local.tail1234.ts.net",
      yamlPath,
    });
    addHost(dir, "Build", "https://build.tail1234.ts.net", {
      hostId: HOST_A,
      instanceColor: "blue-3",
      yamlPath,
    });
    const list = loadHosts(dir, yamlPath);
    assert.equal(resolveActiveHost(list)?.id, HOST_A);
    assert.equal(findHostByOrigin(list, "http://127.0.0.1:6133")?.id, HOST_LOCAL);
    assert.equal(findHostByIdentity(list, "https://local.tail1234.ts.net")?.id, HOST_LOCAL);
    assert.equal(findHostByIdentity(list, "https://other.example.com", undefined, HOST_A)?.id, HOST_A);

    const infos = hostInfos(list);
    assert.equal(infos.length, 2);
    assert.equal(infos[1].verified, true);
    assert.equal(infos[1].hostId, HOST_A);
    assert.equal(infos[1].accentColor, "#1289e7");

    assert.equal(isHostAccentHex("#1289e7"), true);
    assert.equal(isHostAccentHex("blue-3"), false);
    assert.equal(isTsnetOrigin("https://build.tail1234.ts.net"), true);
    assert.equal(isTsnetOrigin("https://ts.net"), false);
    assert.equal(canAutoSwitchHostUrl(list.hosts[1], "https://build-2.tail1234.ts.net"), true);
    assert.equal(canAutoSwitchHostUrl(list.hosts[0], "https://local-2.tail1234.ts.net"), false);
    assert.equal(mergeSettingsTabIntoRoute("/workspace/a?foo=1", "hosts"), "/workspace/a?foo=1&settings=hosts");

    const refreshed = refreshCachedHostName(dir, HOST_A, "Build Two", yamlPath);
    assert.equal(refreshed.changed, true);
    assert.equal(refreshed.name, "Build Two");

    const clearedCanon = setHostCanonicalUrl(dir, HOST_LOCAL, "", yamlPath);
    assert.equal(clearedCanon.hosts.find((h) => h.id === HOST_LOCAL)?.canonicalUrl, undefined);
  } finally {
    cleanup();
  }
});
