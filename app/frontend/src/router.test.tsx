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

vi.mock("@/components/host-overview-page", () => ({
  HostOverviewPage: () => <div data-testid="host-overview-page" />,
}));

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

describe("Canonical /tab_<12> router matching", () => {
  afterEach(() => {
    cleanup();
  });

  it("mounts GridV2ShellEntry on exact /tab_<12> and NotFoundPage on invalid paths", async () => {
    const history = createMemoryHistory({ initialEntries: ["/tab_7kf3m9x2qp4d"] });
    router.update({ history });
    await router.load();
    render(<RouterProvider router={router} />);

    const entry = await screen.findByTestId("grid-v2-entry");
    expect(entry).toHaveAttribute("data-initial-tab-id", "tab_7kf3m9x2qp4d");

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
