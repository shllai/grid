import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { ToastProvider } from "@/components/toast";
import { StandaloneSessionContextProvider, type OpenURLNotice } from "@/contexts/session-context";
import type { TopBarSlot } from "@/contexts/top-bar-slot-context";
import { useAgentLinkNotice } from "./use-agent-link-notice";

const { navigate, resolveGridV2Target } = vi.hoisted(() => ({
  navigate: vi.fn(),
  resolveGridV2Target: vi.fn(),
}));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => navigate }));
vi.mock("@/api/grid-v2-client", () => ({ resolveGridV2Target }));

const link: OpenURLNotice = {
  server: "work",
  windowId: "@12",
  tabName: "Agent workspace",
  host: "example.test",
};

function mount(currentWindow: string, slot?: TopBarSlot) {
  let receive: ((notice: OpenURLNotice) => void) | undefined;
  const unsubscribe = vi.fn();
  function Probe() {
    const action = useAgentLinkNotice("work", currentWindow, slot);
    return action && <button onClick={action.onSelect}>{action.label}</button>;
  }
  const view = render(
    <StandaloneSessionContextProvider
      value={{
        subscribeOpenURL: (handler) => {
          receive = handler;
          return unsubscribe;
        },
      }}
    >
      <ToastProvider>
        <Probe />
      </ToastProvider>
    </StandaloneSessionContextProvider>,
  );
  return { emit: (notice: OpenURLNotice) => act(() => receive?.(notice)), unsubscribe, ...view };
}

beforeEach(() => {
  navigate.mockClear();
  resolveGridV2Target.mockReset().mockResolvedValue({
    host_id: "host_y8m4k2qx7n3p",
    page_id: "pg_3mx8k4qp9w2d",
    tab_id: "tab_7kf3m9x2qp4d",
    kind: "terminal",
    title: "Agent",
  });
});

describe("agent link notice", () => {
  it("shares a Grid destination between the Show toast button and palette action", async () => {
    const view = mount("@8");
    expect(screen.queryByText("Link: Show last agent link")).toBeNull();
    view.emit(link);
    expect(screen.getByText("Agent opened example.test in Agent workspace")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /^Show$/ }));
    fireEvent.click(screen.getByRole("button", { name: "Link: Show last agent link" }));
    const destination = {
      to: "/workspace/$workspace/$tab",
      params: { workspace: "host_y8m4k2qx7n3p", tab: "tab_7kf3m9x2qp4d" },
    };
    await waitFor(() => expect(navigate.mock.calls).toEqual([[destination], [destination]]));
    view.unmount();
    expect(view.unsubscribe).toHaveBeenCalledOnce();
  });

  it("falls back to /workspace/$workspace when Grid target resolution fails", async () => {
    resolveGridV2Target.mockRejectedValueOnce(new Error("not found"));
    const view = mount("@8");
    view.emit(link);
    fireEvent.click(screen.getByRole("button", { name: /^Show$/ }));
    await waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: "/workspace/$workspace",
        params: { workspace: "work" },
      }),
    );
    view.unmount();
  });

  it("uses the existing tab switcher to follow a same-server link", () => {
    const onNavigate = vi.fn();
    const view = mount("@8", {
      server: "work",
      sessions: [],
      currentSession: null,
      currentWindow: null,
      sessionName: "",
      windowName: "",
      sidebarOpen: false,
      onToggleSidebar: vi.fn(),
      onNavigate,
    });
    view.emit(link);
    fireEvent.click(screen.getByRole("button", { name: /^Show$/ }));
    expect(onNavigate).toHaveBeenCalledWith("@12");
    expect(navigate).not.toHaveBeenCalled();
    view.unmount();
  });

  it("leaves the calling tab quiet unless its web strip is full", () => {
    const view = mount("@12");
    view.emit(link);
    expect(screen.queryByText("Agent opened example.test in Agent workspace")).toBeNull();
    view.emit({ ...link, fullUrl: "https://example.test/report" });
    expect(screen.getByText(/Web strip is full.*https:\/\/example.test\/report/)).toBeVisible();
    view.unmount();
  });
});
