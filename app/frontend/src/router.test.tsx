import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { router } from "./router";

vi.mock("@/app", async () => {
  const rr = await vi.importActual<typeof import("@tanstack/react-router")>(
    "@tanstack/react-router",
  );
  return {
    RootWrapper: () => <rr.Outlet />,
    AppLayout: () => <rr.Outlet />,
  };
});

vi.mock("@/components/not-found-page", () => ({
  NotFoundPage: () => <div data-testid="not-found-page" />,
}));

vi.mock("@/components/plan/plan-page", () => ({
  PlanPage: () => <div data-testid="plan-page" />,
}));

vi.mock("@/components/grid/v2/grid-v2-entry", () => ({
  GridV2ShellEntry: ({ initialTabId }: { initialTabId?: string }) => (
    <div data-testid="grid-v2-entry" data-initial-tab-id={initialTabId ?? ""} />
  ),
  GridV2HarnessPage: () => <div data-testid="grid-v2-harness" />,
}));

describe("Canonical / and /tab_<12> router matching", () => {
  afterEach(() => {
    cleanup();
  });

  it("routes / directly into GridV2ShellEntry, matches /tab_<12>, and falls back to NotFoundPage on invalid paths", async () => {
    const history = createMemoryHistory({ initialEntries: ["/"] });
    router.update({ history });
    await router.load();
    render(<RouterProvider router={router} />);

    // 1. `/` routes directly into GridV2ShellEntry (retiring separate HostOverviewPage)
    const rootEntry = await screen.findByTestId("grid-v2-entry");
    expect(rootEntry).toBeInTheDocument();
    expect(rootEntry).toHaveAttribute("data-initial-tab-id", "");

    // 2. `/tab_<12>` mounts GridV2ShellEntry with initialTabId
    await router.navigate({ to: "/tab_7kf3m9x2qp4d" as never });
    await waitFor(() => {
      const entry = screen.getByTestId("grid-v2-entry");
      expect(entry).toHaveAttribute("data-initial-tab-id", "tab_7kf3m9x2qp4d");
    });

    // 3. Invalid paths render NotFoundPage
    for (const badPath of [
      "/tab_bad",
      "/tab_7kf3m9x2qp4D",
      "/tab_7kf3m9x2qp4d/extra",
      "/_grid/tab_7kf3m9x2qp4d",
      "/hexokit/12",
      "/board/conductors",
      "/pg_3mx8k4qp9w2d",
    ]) {
      await router.navigate({ to: badPath as never });
      await waitFor(() =>
        expect(screen.getByTestId("not-found-page"), badPath).toBeInTheDocument(),
      );
      expect(screen.queryByTestId("grid-v2-entry"), badPath).toBeNull();
    }
  });
});
