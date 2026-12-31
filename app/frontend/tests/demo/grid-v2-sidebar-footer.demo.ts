/**
 * Demo: Multi-host Page sidebar, status rows, collapsed Page rollups,
 * same-host Tab drag-and-drop, cross-host refusal, and compact footer
 * (`just demo grid-v2-sidebar-footer`).
 */

import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  V2_HOST_C_OFFLINE_ID,
  installGridV2RouteMock,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("multi-host sidebar, collapsed rollups, same-host drags, cross-host refusal, and footer", async ({
  page,
}, testInfo) => {
  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");

  const shell = page.getByTestId("grid-v2-shell");
  await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });
  const footer = page.getByTestId("grid-v2-footer");
  await beat(page, 600);

  if (testInfo.project.name === "mobile") {
    // Compact single-row mobile footer at 375x812
    await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("aws-01");
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText("Release/Operator");
    await beat(page, 600);

    // Open mobile drawer below TopBar & inspect collapsed rollup
    await page.getByRole("button", { name: "Toggle navigation" }).click();
    const drawer = page.getByRole("dialog", { name: "Navigation" });
    await expect(drawer).toBeVisible();
    await beat(page, 500);

    await drawer.getByTestId("grid-v2-page-fold-pg_4kn9p2xr7m5q").click();
    await beat(page, 600);

    // One-action cross-host switch to MacBook Desktop links -> drawer dismisses & footer updates
    await drawer
      .getByTestId(`grid-v2-host-section-${V2_HOST_B_ID}`)
      .getByTestId("grid-v2-select-page-pg_8st5vw2yz4ab")
      .click();
    await expect(drawer).toHaveCount(0);
    await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("MacBook");
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText(
      "Desktop links/Desktop links",
    );
    await beat(page, 700);
    return;
  }

  const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
  const hostBSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_B_ID}`);
  const hostCSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_C_OFFLINE_ID}`);

  await expect(hostCSection.getByTestId(`grid-v2-host-status-${V2_HOST_C_OFFLINE_ID}`)).toHaveText(
    "Offline",
  );
  await beat(page, 500);

  // Collapse Plan engine -> promotes waiting (Pi), PR #23, count 2, and unread pip
  await hostASection.getByTestId("grid-v2-page-fold-pg_4kn9p2xr7m5q").click();
  await page.mouse.move(700, 300);
  await expect(hostASection.getByTestId("grid-v2-page-rollup-pr-pg_4kn9p2xr7m5q")).toContainText(
    "#23",
  );
  await beat(page, 700);

  // Expand & click SHL-190 to clear unread while preserving waiting badge & PR #23
  await hostASection.getByTestId("grid-v2-page-fold-pg_4kn9p2xr7m5q").click();
  await hostASection.getByTestId("grid-v2-select-tab-tab_6gh3jk9mn2pq").click();
  await expect(footer.getByTestId("grid-v2-footer-branch")).toHaveText("feat/shl-190");
  await beat(page, 600);

  // Drag Operator onto Scratch on aws-01
  const opRow = hostASection.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
  const scratchRow = hostASection.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c");
  await opRow.dragTo(scratchRow);
  await expect(scratchRow.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")).toBeVisible();
  await beat(page, 600);

  // Drag Operator onto aws-01 + button -> creates a new solo Page
  const movedOpRow = scratchRow.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
  const hostAAddBtn = hostASection.getByTestId(`grid-v2-host-add-page-${V2_HOST_A_ID}`);
  await movedOpRow.dragTo(hostAAddBtn);
  await beat(page, 600);

  // Cross-host drop attempt onto MacBook -> shows "Tabs stay on aws-01"
  const macPage = hostBSection.getByTestId("grid-v2-page-row-pg_2bc4df6gh8jk");
  await macPage.evaluate((el, hostId) => {
    const dt = new DataTransfer();
    dt.setData(
      "application/x-grid-tab+json",
      JSON.stringify({ host_id: hostId, tab_id: "tab_7kf3m9x2qp4d" }),
    );
    el.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt }));
    el.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
  }, V2_HOST_A_ID);
  await expect(page.getByTestId("grid-v2-drag-notice")).toHaveText("Tabs stay on aws-01");
  await beat(page, 800);

  // One-click switch to MacBook Desktop links -> footer updates live
  await hostBSection.getByTestId("grid-v2-select-page-pg_8st5vw2yz4ab").click();
  await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("MacBook");
  await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText(
    "Desktop links/Desktop links",
  );
  await beat(page, 700);
});
