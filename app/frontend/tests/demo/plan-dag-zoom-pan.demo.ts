/**
 * Demo: Plan DAG canvas two-finger trackpad scroll panning (unmodified `wheel`
 * with `deltaX` + `deltaY`), cursor-anchored trackpad pinch zoom (`ctrlKey`),
 * viewport-center `+`/`−` button zoom, container-body drag-panning, and
 * container title-bar selection.
 *
 * Runs under `just demo plan-dag-zoom-pan --before --desktop-only`
 * (playwright.demo.config.ts). Desktop-only because `DagCanvas` renders on
 * desktop while mobile renders `MobilePlanView` unchanged.
 *
 * Shared setup: fully mocked by `mockPlanDag` (`../e2e/_plan-dag-mock.ts`) so
 * no live Linear API key or external workspace is touched. Uses identical
 * gestures on both Before (base, where unmodified two-finger wheel mistakenly
 * zooms) and After (PR, where unmodified two-finger wheel pans while pinch
 * zooms around the cursor).
 */
import { expect, test, beat } from "./_demo";
import { mockPlanDag, PLAN_ID } from "../e2e/_plan-dag-mock";

const READY_TIMEOUT = 30_000;

/**
 * Proves: on desktop `/plan/$id`, unmodified two-finger trackpad scroll pans
 * the DAG canvas along both X and Y without changing zoom scale, trackpad pinch
 * (`ctrlKey: true`) zooms smoothly anchored under the cursor, `+`/`Fit` buttons
 * zoom around the viewport center, dragging inside `SHL-9`'s container body
 * pans without selecting `SHL-9`, and clicking the `▭ SHL-9` title bar selects
 * `SHL-9` in the Issue Inspector.
 *
 * Steps:
 * 1. Open `/plan/573761b6c268` and select `SHL-22` so the Inspector shows a
 *    distinct leaf issue prior to canvas gestures.
 * 2. Move the cursor over `SHL-16` and send 10 unmodified diagonal two-finger
 *    wheel ticks (`deltaX = 18, deltaY = -14`) then 10 return ticks (`-18, 14`)
 *    — pans smoothly on After, mistakenly zooms on Before — then click `Fit`.
 * 3. Dispatch 10 trackpad pinch-in ticks (`ctrlKey: true, deltaY = -10`) over
 *    `SHL-16` and 10 pinch-out ticks (`ctrlKey: true, deltaY = 10`) to show
 *    cursor-anchored pinch zoom, then click `Fit`.
 * 4. Click `+` twice to demonstrate viewport-center button zoom, then `Fit`.
 * 5. Drag `+90px, +50px` starting from the empty interior bottom strip of
 *    `container-frame-SHL-9` to demonstrate container-body panning, then click
 *    the `▭ SHL-9` title bar to select the container in the Inspector.
 */
test("plan DAG two-finger wheel pan, pinch zoom, and container-body drag pan", async ({ page }) => {
  await mockPlanDag(page);
  await page.goto(`/plan/${PLAN_ID}`);

  const viewport = page.getByTestId("dag-viewport");
  const containerFrame = page.getByTestId("container-frame-SHL-9");
  await expect(containerFrame).toBeVisible({ timeout: READY_TIMEOUT });
  await page.getByTestId("dag-node-SHL-22").click();
  await expect(page.getByTestId("issue-inspector")).toContainText("SHL-22");
  await beat(page, 1_000);

  // 1. Unmodified two-finger trackpad scroll over SHL-16 (pans on After; mistakenly zooms on Before)
  const nodeBox = await page.getByTestId("dag-node-SHL-16").boundingBox();
  expect(nodeBox).not.toBeNull();
  const hoverX = nodeBox!.x + nodeBox!.width / 2;
  const hoverY = nodeBox!.y + nodeBox!.height / 2;
  await page.mouse.move(hoverX, hoverY, { steps: 8 });
  await beat(page, 500);

  for (let i = 0; i < 10; i++) {
    await page.mouse.wheel(18, -14);
    await page.waitForTimeout(70);
  }
  await beat(page, 1_200);

  for (let i = 0; i < 10; i++) {
    await page.mouse.wheel(-18, 14);
    await page.waitForTimeout(70);
  }
  await beat(page, 1_000);

  await page.getByRole("button", { name: "Fit DAG" }).click();
  await beat(page, 600);

  // 2. Trackpad pinch zoom (ctrlKey: true) anchored at SHL-16
  const dispatchPinch = (deltaY: number) =>
    viewport.evaluate(
      (el, init) => {
        el.dispatchEvent(
          new WheelEvent("wheel", {
            deltaY: init.deltaY,
            deltaMode: 0,
            clientX: init.clientX,
            clientY: init.clientY,
            ctrlKey: true,
            bubbles: true,
            cancelable: true,
          }),
        );
      },
      { deltaY, clientX: hoverX, clientY: hoverY },
    );

  for (let i = 0; i < 10; i++) {
    await dispatchPinch(-10);
    await page.waitForTimeout(70);
  }
  await beat(page, 1_200);

  for (let i = 0; i < 10; i++) {
    await dispatchPinch(10);
    await page.waitForTimeout(70);
  }
  await beat(page, 900);

  // 3. Viewport-center button zoom, then Fit
  await page.getByRole("button", { name: "Fit DAG" }).click();
  await beat(page, 500);
  await page.getByRole("button", { name: "Zoom in" }).click();
  await beat(page, 500);
  await page.getByRole("button", { name: "Zoom in" }).click();
  await beat(page, 800);
  await page.getByRole("button", { name: "Fit DAG" }).click();
  await beat(page, 600);

  // 4. Drag from inside container-frame-SHL-9's empty lower body
  const frameBox = await containerFrame.boundingBox();
  expect(frameBox).not.toBeNull();
  const bodyX = frameBox!.x + frameBox!.width * 0.5;
  const bodyY = frameBox!.y + frameBox!.height - 4;
  await page.mouse.move(bodyX, bodyY, { steps: 6 });
  await page.mouse.down();
  await page.mouse.move(bodyX + 90, bodyY + 50, { steps: 12 });
  await page.mouse.up();
  await beat(page, 1_200);

  // 5. Select container via its title bar
  await containerFrame.getByText("▭ SHL-9").click();
  await expect(page.getByTestId("issue-inspector")).toContainText("Sub-Issues (1/2 Done)");
  await beat(page, 1_200);
});
