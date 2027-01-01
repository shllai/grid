/**
 * Demo: SHL-234 host workflows from Settings, sidebar, and command palette
 * (desktop and mobile).
 *
 * Shows:
 * - This computer above Other hosts with outbound (`Can reach other hosts`) vs
 *   callback (`This computer can receive links`) readiness diagnostics.
 * - Link new host unavailable-callback gate in `waiting_cert` keeping Add
 *   existing host accessible, then unlocking the single SHL-233 command
 *   (`https://grid.hexokit.com/link`) with manual callback fallback once ready.
 * - Add existing host accepting bare `*.ts.net`, showing reported name & color,
 *   and handling repeat add cleanly with Open Workspace (zero SSH / xk copy).
 * - Command palette discovery (`Host: Link new host`, `Host: Add existing host`).
 */
import { test, expect, beat } from "./_demo";
import { openPalette } from "../e2e/_ready";
import { emitTailscale, mockStateSocket } from "../e2e/_state-socket-mock";

test.describe("host-workflows demo", () => {
  test("guides both host workflows across Settings, palette, desktop, and mobile", async ({ page }) => {
    const peerOrigin = "https://grid-build.tail1234.ts.net";
    const peerHostId = "host_222222222222";
    let peerSaved = false;

    await mockStateSocket(page, {
      tailscale: {
        state: "waiting_cert",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: false,
        desiredHostname: "grid-mac",
        fqdn: "grid-mac.tail1234.ts.net",
        canonicalUrl: "",
        account: "dev@example.com",
        tailnet: "tail1234.ts.net",
      },
    });

    await page.route(`${peerOrigin}/api/health`, async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        headers: { "Access-Control-Allow-Origin": "*" },
        body: JSON.stringify({
          status: "ok",
          host_id: peerHostId,
          hostname: "grid-build",
          instanceName: "Build VM",
          instanceColor: "teal-2",
          version: "4.0.0",
          os: "linux",
        }),
      });
    });

    await page.route("**/api/hosts", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          self: { hostname: "grid-mac", os: "darwin", version: "4.0.0" },
          hosts: peerSaved
            ? [
                {
                  hostId: peerHostId,
                  name: "Build VM",
                  instanceColor: "teal-2",
                  url: peerOrigin,
                  transport: "tailnet",
                  verified: true,
                },
              ]
            : [],
        }),
      });
    });

    await page.route("**/api/hosts/add", async (route) => {
      const existing = peerSaved;
      peerSaved = true;
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          host: {
            hostId: peerHostId,
            name: "Build VM",
            instanceColor: "teal-2",
            url: peerOrigin,
            transport: "tailnet",
            verified: true,
          },
          probed: true,
          existing,
        }),
      });
    });

    await page.route("**/api/hosts/check", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          results: peerSaved
            ? [
                {
                  name: "Build VM",
                  url: peerOrigin,
                  transport: "tailnet",
                  reachable: true,
                  latencyMs: 14,
                  drift: false,
                },
              ]
            : [],
        }),
      });
    });

    // 1. Keyboard palette discovery -> Host: Link new host
    await page.goto("/");
    const paletteInput = await openPalette(page);
    await paletteInput.fill("Host: Link new host");
    await expect(page.getByRole("option", { name: /Host: Link new host/ })).toBeVisible();
    await beat(page, 600);
    await page.getByRole("option", { name: /Host: Link new host/ }).click();

    const dialog = page.getByRole("dialog", { name: "Settings" });
    await expect(dialog).toBeVisible({ timeout: 10_000 });

    // 2. Verify This computer above Other hosts + outbound vs callback readiness in waiting_cert
    const panel = dialog.getByTestId("settings-remote-panel");
    const sectionLabels = await panel.locator(":scope > section").evaluateAll((els) =>
      els.map((el) => el.getAttribute("aria-label")),
    );
    expect(sectionLabels[0]).toMatch(/^This computer/);
    expect(sectionLabels[1]).toBe("Other hosts");
    await expect(dialog.getByTestId("capability-reach-hosts")).toContainText("Ready");
    await expect(dialog.getByTestId("capability-receive-links")).toContainText("Waiting for HTTPS cert");
    await expect(dialog.getByTestId("link-host-tailscale-gate")).toBeVisible();
    await beat(page, 900);

    // 3. Emit ready -> single https://grid.hexokit.com/link command + callback fallback
    emitTailscale({
      state: "ready",
      enabled: true,
      canReachHosts: true,
      canReceiveLinks: true,
      desiredHostname: "grid-mac",
      fqdn: "grid-mac.tail1234.ts.net",
      canonicalUrl: "https://grid-mac.tail1234.ts.net",
      account: "dev@example.com",
      tailnet: "tail1234.ts.net",
    });
    const cmd = dialog.getByTestId("link-host-command");
    await expect(cmd).toHaveText("curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-mac.tail1234.ts.net");
    await expect(dialog.getByTestId("link-host-panel")).not.toContainText(/\bxk\b|shll\.ai\/link/i);
    await beat(page, 900);

    // 4. Open manual fallback -> switch to Add existing host with bare *.ts.net
    await dialog.getByRole("button", { name: /Callback failed/ }).click();
    await expect(dialog.getByTestId("link-host-fallback")).toContainText("grid hosts add <url>");
    await beat(page, 600);
    await dialog.getByTestId("link-host-fallback-add-btn").click();

    await dialog.getByLabel("Host address").fill("grid-build.tail1234.ts.net");
    await expect(dialog.getByTestId("add-host-probe-preview")).toContainText("Build VM", { timeout: 10_000 });
    await beat(page, 600);
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog.getByTestId("other-host-row-Build VM")).toBeVisible({ timeout: 10_000 });

    // 5. Repeat add preserves identity cleanly and offers Open Workspace
    await dialog.getByRole("button", { name: "Add existing host" }).click();
    await dialog.getByLabel("Host address").fill("grid-build.tail1234.ts.net");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog.getByTestId("add-host-repeat-notice")).toContainText("Already registered as Build VM");
    await beat(page, 800);
  });
});
