/**
 * Demo: configuring `plan.max_workers` live in Settings → All (SHL-257).
 *
 * Runs only under `just demo plan-max-workers` against the throwaway e2e rig.
 * Exercises the live `/api/settings` endpoint on the isolated config root:
 * verifies default `3`, inline 400 validation on out-of-range `99`, live save
 * to `5`, and reset back to `3`.
 */
import { test, expect, beat } from "./_demo";

test.describe("plan.max_workers demo", () => {
  test("configures plan.max_workers live in Settings → All", async ({ page }) => {
    await page.goto("/");
    const gear = page.getByRole("button", { name: "Open settings" });
    await expect(gear).toBeVisible({ timeout: 10_000 });
    await beat(page, 600);

    await gear.click();
    const dialog = page.getByRole("dialog", { name: "Settings" });
    await expect(dialog).toBeVisible();
    await dialog.getByRole("tab", { name: "All settings" }).click();

    const panel = page.getByTestId("settings-all-panel");
    await expect(panel).toBeVisible();
    await panel.getByRole("searchbox", { name: "Search settings" }).fill("plan.max_workers");

    const row = panel.getByTestId("setting-row-plan.max_workers");
    await expect(row).toBeVisible();
    const input = row.getByLabel("plan.max_workers");
    await expect(input).toHaveValue("3");
    await beat(page, 900);

    // Out-of-range value rejected inline by backend validation.
    await input.fill("99");
    await input.press("Enter");
    await expect(row.getByRole("alert")).toContainText("1-16");
    await beat(page, 900);

    // Valid live update persists without restarting gridd.
    await input.fill("5");
    await input.press("Enter");
    await expect(row.getByRole("alert")).toHaveCount(0);
    await expect(input).toHaveValue("5");
    await beat(page, 900);

    // Clear resets to default 3 via null patch.
    await input.fill("");
    await input.press("Enter");
    await expect(input).toHaveValue("3");
    await beat(page, 800);
  });
});
