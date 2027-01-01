/**
 * Shell demo: SHL-234 Desktop Shell host workflows — This computer above
 * Other hosts, Link new host gate, Add existing host offline save & repeat
 * add, and zero SSH/xk copy in `hosts.yaml` v2.
 *
 * Runs under `just demo host-workflows` on an isolated rig.
 */
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { hostOrigins } from "../e2e/_shell";
import { beat, expect, pace, READY_TIMEOUT, test } from "./_demo";

test("Desktop Shell guides This computer above Other hosts, Link new host, and Add existing host", async ({
  app,
  configHome,
  hostPage: page,
}) => {
  const { a } = hostOrigins();
  const buildOrigin = "https://grid-build.tail1234.ts.net";
  writeFileSync(
    join(configHome, "hosts.yaml"),
    [
      "version: 2",
      "hosts:",
      `  - url: ${buildOrigin}`,
      "    host_id: host_222222222222",
      "cache:",
      "  host_222222222222:",
      "    name: Build VM",
      "    instance_color: teal-2",
      "",
    ].join("\n"),
    "utf8",
  );
  await app.evaluate(({ BrowserWindow }) => {
    BrowserWindow.getAllWindows()[0]?.emit("focus");
  });

  await page.getByRole("button", { name: "Open settings" }).click();
  await pace(page);
  const settings = page.getByRole("dialog", { name: "Settings" });
  await settings.getByRole("tab", { name: "Hosts" }).click();
  await beat(page, 900);

  // Verify This computer is above Other hosts.
  const panel = settings.getByTestId("settings-remote-panel");
  const sectionLabels = await panel.locator(":scope > section").evaluateAll((els) =>
    els.map((el) => el.getAttribute("aria-label")),
  );
  expect(sectionLabels[0]).toMatch(/^This computer/);
  expect(sectionLabels[1]).toBe("Other hosts");
  await expect(settings.getByTestId("other-host-row-Build VM")).toBeVisible({ timeout: READY_TIMEOUT });
  await beat(page, 800);

  // Open Link new host and verify setup gate keeps Add existing host available (no SSH/xk copy).
  await settings.getByRole("button", { name: "Link new host" }).click();
  await expect(settings.getByTestId("link-host-panel")).toBeVisible();
  await expect(settings.getByTestId("link-host-panel")).not.toContainText(/\bssh\b|\bxk\b/i);
  await beat(page, 900);

  // Transition directly into Add existing host and verify repeat add preserves identity cleanly.
  const switchToAdd = settings.getByTestId("link-host-switch-to-add");
  if (await switchToAdd.isVisible()) {
    await switchToAdd.click();
  } else {
    await settings.getByRole("button", { name: "Done" }).click();
    await settings.getByRole("button", { name: "Add existing host" }).click();
  }
  await settings.getByLabel("Host address").fill("grid-build.tail1234.ts.net");
  await settings.getByRole("button", { name: /^Save/ }).click();
  await expect(settings.getByTestId("add-host-repeat-notice")).toContainText("Already registered as Build VM");
  await expect(page.url()).toContain(a);
  await beat(page, 900);
});
