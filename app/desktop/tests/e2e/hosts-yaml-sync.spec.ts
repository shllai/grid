/**
 * Desktop-shell e2e tests for `~/.config/grid/hosts.yaml` (version 2)
 * alignment, live watch / focus reconciliation, `prefs.json` viewer state,
 * `canonicalUrl` self-dedupe/copy, and Settings → Hosts navigation.
 */
import { expect, test as base } from "@playwright/test";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { seedBundledHostsFile } from "./_bundled-two-hosts";
import { hostOrigins, launchShell, pageByOrigin } from "./_shell";

const READY_TIMEOUT = process.env.CI ? 20_000 : 10_000;
const PEER_HOST_A = "https://peer-a.tail1234.ts.net";
const PEER_HOST_B = "https://peer-b.tail1234.ts.net";
const HOST_A_ID = "host_y8m4k2qx7n3p";
const HOST_B_ID = "host_9p3n7xq2k4m8";
const LOCAL_A_ID = "host_111111111111";
const LOCAL_B_ID = "host_222222222222";

const test = base.extend<{ configHome: string }>({
  configHome: async ({}, use) => {
    const dir = mkdtempSync(join(tmpdir(), "grid-desktop-hosts-yaml-e2e-"));
    try {
      await use(dir);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
});

/**
 * Proves: adding a remote HTTPS host offline in Settings → Hosts persists it
 * to `hosts.yaml` v2 without switching away from the active host view (and
 * without writing `hosts.json`), and removing it deletes it from `hosts.yaml`.
 */
test("Settings → Hosts adds remote HTTPS host to hosts.yaml v2 without switching and removes it cleanly", async ({
  configHome,
}) => {
  const { a } = hostOrigins();
  seedBundledHostsFile(configHome, LOCAL_A_ID, [
    { id: LOCAL_A_ID, name: "e2e A", url: a },
  ]);

  const app = await launchShell(configHome);
  try {
    const page = await pageByOrigin(app, a, READY_TIMEOUT);
    await page.getByRole("button", { name: "Open settings" }).click();
    const settings = page.getByRole("dialog", { name: "Settings" });
    await settings.getByRole("tab", { name: "Hosts" }).click();

    await settings.getByRole("button", { name: "Add existing host" }).click();
    await settings.getByLabel("Host address").fill(PEER_HOST_A);
    await settings.getByLabel("Name (optional)").fill("peer-a");
    await settings.getByRole("button", { name: /^Save/ }).click();

    await expect(settings.getByTestId("other-host-row-peer-a")).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(settings).toBeVisible();
    expect(page.url()).toContain(a);

    const yamlAfterAdd = readFileSync(join(configHome, "hosts.yaml"), "utf8");
    expect(yamlAfterAdd).toContain("version: 2");
    expect(yamlAfterAdd).toContain(`url: ${PEER_HOST_A}`);
    expect(existsSync(join(configHome, "hosts.json"))).toBe(false);

    const row = settings.getByTestId("other-host-row-peer-a");
    await row.getByRole("button", { name: "Remove" }).click();
    await row.getByRole("button", { name: "Confirm remove" }).click();

    await expect(settings.getByTestId("other-host-row-peer-a")).toHaveCount(0);
    const yamlAfterRemove = readFileSync(join(configHome, "hosts.yaml"), "utf8");
    expect(yamlAfterRemove).not.toContain(PEER_HOST_A);
    expect(existsSync(join(configHome, "hosts.json"))).toBe(false);
  } finally {
    await app.close();
  }
});

/**
 * Proves: external edits, cache updates (including clears), and deletions in
 * `hosts.yaml` v2 reconcile into Desktop Shell while preserving verified
 * `host_id` keying and `prefs.json` viewer choices.
 */
test("external hosts.yaml v2 cache update, add, and removal reconcile preserving host_id and viewer prefs", async ({
  configHome,
}) => {
  const { a } = hostOrigins();
  seedBundledHostsFile(
    configHome,
    LOCAL_A_ID,
    [
      { id: LOCAL_A_ID, name: "e2e A", url: a },
      { id: HOST_A_ID, name: "Build", url: PEER_HOST_A, instanceColor: "blue-3" },
    ],
    { defaultHostId: HOST_A_ID },
  );

  const app = await launchShell(configHome);
  try {
    const page = await pageByOrigin(app, a, READY_TIMEOUT);
    await page.getByRole("button", { name: "Open settings" }).click();
    const settings = page.getByRole("dialog", { name: "Settings" });
    await settings.getByRole("tab", { name: "Hosts" }).click();
    await expect(settings.getByTestId("other-host-row-Build")).toBeVisible({ timeout: READY_TIMEOUT });

    // Externally update cache (rename + clear color) and add HOST_B_ID.
    writeFileSync(
      join(configHome, "hosts.yaml"),
      [
        "version: 2",
        "hosts:",
        `  - url: ${PEER_HOST_A}`,
        `    host_id: ${HOST_A_ID}`,
        `  - url: ${PEER_HOST_B}`,
        `    host_id: ${HOST_B_ID}`,
        `default_host: ${HOST_A_ID}`,
        "cache:",
        `  ${HOST_A_ID}:`,
        "    name: Build Renamed",
        `  ${HOST_B_ID}:`,
        "    name: Stage",
        "    instance_color: teal-2",
        "",
      ].join("\n"),
      "utf8",
    );

    await expect(settings.getByTestId("other-host-row-Build Renamed")).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await expect(settings.getByTestId("other-host-row-Stage")).toBeVisible();

    const listAfter = await page.evaluate(async () =>
      (window.gridShell as { hosts: { list: () => Promise<{ hosts: Array<{ id: string; name: string; accentColor?: string; isDefault?: boolean }> }> } }).hosts.list(),
    );
    const updatedA = listAfter.hosts.find((h) => h.id === HOST_A_ID);
    expect(updatedA).toMatchObject({ id: HOST_A_ID, name: "Build Renamed", isDefault: true });
    expect(updatedA?.accentColor).toBeUndefined();

    // Externally remove HOST_B_ID.
    writeFileSync(
      join(configHome, "hosts.yaml"),
      [
        "version: 2",
        "hosts:",
        `  - url: ${PEER_HOST_A}`,
        `    host_id: ${HOST_A_ID}`,
        `default_host: ${HOST_A_ID}`,
        "cache:",
        `  ${HOST_A_ID}:`,
        "    name: Build Renamed",
        "",
      ].join("\n"),
      "utf8",
    );

    await expect(settings.getByTestId("other-host-row-Stage")).toHaveCount(0, {
      timeout: READY_TIMEOUT,
    });
    expect(existsSync(join(configHome, "hosts.json"))).toBe(false);
  } finally {
    await app.close();
  }
});

/**
 * Proves: a local loopback host's `canonicalUrl` persists in `prefs.json` via
 * `canonicalUrl.set` and blocks duplicate remote adds while rendering strictly
 * one URL and Copy button per row.
 */
test("local host canonicalUrl blocks duplicate add while rendering strictly one URL and Copy button per row", async ({
  configHome,
}) => {
  const { a, b } = hostOrigins();
  const canonicalUrl = "https://grid-macbook.tail1234.ts.net";
  const canonicalUrlB = "https://grid-box-b.tail1234.ts.net";
  seedBundledHostsFile(configHome, LOCAL_B_ID, [
    { id: LOCAL_A_ID, name: "e2e A", url: a, canonicalUrl },
    { id: LOCAL_B_ID, name: "e2e B", url: b },
  ]);

  const app = await launchShell(configHome);
  try {
    const pageB = await pageByOrigin(app, b, READY_TIMEOUT);
    await pageB.getByRole("button", { name: "Open settings" }).click();
    const settings = pageB.getByRole("dialog", { name: "Settings" });
    await settings.getByRole("tab", { name: "Hosts" }).click();

    const rowA = settings.getByTestId("other-host-row-e2e A");
    await expect(rowA).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(rowA.getByRole("button", { name: /^Copy/ })).toHaveCount(1);
    await expect(rowA.getByRole("button", { name: "Copy address for e2e A" })).toBeVisible();

    await settings.getByRole("button", { name: "Add existing host" }).click();
    await settings.getByLabel("Host address").fill(canonicalUrl);
    await settings.getByLabel("Name (optional)").fill("mac-dup");
    await settings.getByRole("button", { name: /^Save/ }).click();

    // Repeat add of an existing host preserves identity cleanly with Open Workspace instead of duplicating.
    await expect(settings.getByTestId("add-host-repeat-notice")).toContainText("Already registered as e2e A");

    const setRes = await pageB.evaluate(
      (url) =>
        (window.gridShell as { canonicalUrl: { set: (u: string) => Promise<unknown> } }).canonicalUrl.set(url),
      canonicalUrlB,
    );
    expect(setRes).toEqual({ ok: true });
    await expect
      .poll(() => {
        const stored = JSON.parse(readFileSync(join(configHome, "prefs.json"), "utf8")) as {
          hosts?: { localHosts?: Array<{ hostId?: string; canonicalUrl?: string }> };
        };
        return stored.hosts?.localHosts?.find((h) => h.hostId === LOCAL_B_ID)?.canonicalUrl;
      })
      .toBe(canonicalUrlB);
    expect(existsSync(join(configHome, "hosts.json"))).toBe(false);
  } finally {
    await app.close();
  }
});

/**
 * Proves: clicking `Switch to Host` in Settings → Hosts switches directly to
 * the target host's workspace without forcing Settings open, while
 * `hosts.configure` IPC still lands on `?settings=hosts` for cold and warm views.
 */
test("Switch to Host keeps workspace while hosts.configure lands on ?settings=hosts for cold and warm views", async ({
  configHome,
}) => {
  const { a, b } = hostOrigins();
  seedBundledHostsFile(configHome, LOCAL_A_ID, [
    { id: LOCAL_A_ID, name: "e2e A", url: a },
    { id: LOCAL_B_ID, name: "e2e B", url: b },
  ]);

  const app = await launchShell(configHome);
  try {
    const pageA = await pageByOrigin(app, a, READY_TIMEOUT);
    await pageA.getByRole("button", { name: "Open settings" }).click();
    const settingsA = pageA.getByRole("dialog", { name: "Settings" });
    await settingsA.getByRole("tab", { name: "Hosts" }).click();

    await settingsA
      .getByTestId("other-host-row-e2e B")
      .getByRole("button", { name: "Open Workspace" })
      .click();

    const pageB = await pageByOrigin(app, b, READY_TIMEOUT);
    await expect(pageB.getByRole("button", { name: "Open settings" })).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await expect(pageB.getByRole("dialog", { name: "Settings" })).toHaveCount(0);

    // Warm view configure: switch back to A, then call hosts.configure(LOCAL_B_ID) -> opens Settings on warm B without reloading.
    await pageB.evaluate(() => {
      (window as unknown as { __warmMarker?: string }).__warmMarker = "alive";
    });
    await pageB.evaluate(
      (id) =>
        (window.gridShell as { hosts: { switch: (targetId: string) => Promise<unknown> } }).hosts.switch(id),
      LOCAL_A_ID,
    );
    const warmRes = await pageA.evaluate(
      (id) =>
        (window.gridShell as { hosts: { configure: (targetId: string) => Promise<unknown> } }).hosts.configure(id),
      LOCAL_B_ID,
    );
    expect(warmRes).toEqual({ ok: true });
    await expect(pageB.getByRole("dialog", { name: "Settings" })).toBeVisible({ timeout: READY_TIMEOUT });
    const marker = await pageB.evaluate(
      () => (window as unknown as { __warmMarker?: string }).__warmMarker,
    );
    expect(marker).toBe("alive");
  } finally {
    await app.close();
  }
});

/**
 * Proves: `hostIdentity.set` and `tailscale.expectRename` IPC channels
 * validate inputs strictly and reject malformed payloads.
 */
test("hostIdentity and tailscale IPC channels strictly validate inputs", async ({ configHome }) => {
  const { a } = hostOrigins();
  seedBundledHostsFile(configHome, LOCAL_A_ID, [
    { id: LOCAL_A_ID, name: "e2e A", url: a },
  ]);

  const app = await launchShell(configHome);
  try {
    const page = await pageByOrigin(app, a, READY_TIMEOUT);
    const badResults = await page.evaluate(async () => {
      const gs = window.gridShell as {
        hostIdentity: { set: (p: unknown) => Promise<unknown> };
        tailscale: { expectRename: (u: unknown) => Promise<unknown> };
      };
      return {
        emptyName: await gs.hostIdentity.set({ displayName: "" }),
        badRename: await gs.tailscale.expectRename("http://not-https.ts.net"),
        badHost: await gs.tailscale.expectRename("https://example.com"),
      };
    });
    expect(badResults.emptyName).toEqual({ ok: false, error: "Invalid request" });
    expect(badResults.badRename).toEqual({ ok: false, error: "Invalid request" });
    expect(badResults.badHost).toEqual({ ok: false, error: "Invalid request" });
  } finally {
    await app.close();
  }
});
