import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ChromeProvider } from "@/contexts/chrome-context";
import {
  GridV2WorkspaceProvider,
  useGridV2Workspace,
  type GridV2WorkspaceContextValue,
} from "@/contexts/grid-v2-workspace-context";
import { ToastProvider } from "@/components/toast";
import { dispatchComposeStripAttach } from "@/lib/compose-strip-events";
import { resetActiveHostConnectionForTest, type HostConnection } from "@/lib/host-connection";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import { GridV2PageCompose, revalidateGridV2ComposeTarget } from "./grid-v2-page-compose";
import {
  clearGridV2TerminalRegistryForTests,
  registerGridV2Terminal,
} from "./grid-v2-terminal-registry";

const navigateMock = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigateMock,
}));

const HOST_A: HostConnection = {
  hostId: "host_y8m4k2qx7n3p",
  durableHostId: "host_y8m4k2qx7n3p",
  name: "aws-01",
  origin: "https://hk-aws-01.bat-ordinal.ts.net",
  wsOrigin: "wss://hk-aws-01.bat-ordinal.ts.net",
  canonicalUrl: "https://hk-aws-01.bat-ordinal.ts.net",
  mode: "bundled",
  negotiatedApiVersion: 2,
  health: null,
  status: "connected",
  error: null,
  errorCode: null,
};

function renderComposeHarness() {
  let latestCtx!: GridV2WorkspaceContextValue;
  function Probe() {
    latestCtx = useGridV2Workspace();
    return null;
  }
  const utils = render(
    <ToastProvider>
      <ChromeProvider>
        <GridV2WorkspaceProvider connection={HOST_A}>
          <Probe />
          <GridV2PageCompose />
        </GridV2WorkspaceProvider>
      </ChromeProvider>
    </ToastProvider>,
  );
  return {
    get ctx() {
      return latestCtx;
    },
    ...utils,
  };
}

describe("GridV2PageCompose", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    localStorage.clear();
    resetActiveHostConnectionForTest();
    clearGridV2TerminalRegistryForTests();
    mockServer = new GridV2MockServer();
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    clearGridV2TerminalRegistryForTests();
    resetActiveHostConnectionForTest();
  });

  it("stays mounted when Plan Tab gains focus, tracks last-focused terminal, scopes drafts per target, and hides at 0 visible terminals", async () => {
    const h = renderComposeHarness();
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-page-compose")).toBeInTheDocument(),
    );

    // Initially targets focused visible terminal `tab_7kf3m9x2qp4d` (Operator)
    expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveTextContent("Operator");
    expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveAttribute(
      "data-target-tab-id",
      "tab_7kf3m9x2qp4d",
    );

    // Type draft for Operator
    const input = screen.getByTestId("compose-strip-input") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "status check" } });
    expect(input.value).toBe("status check");

    // Focus sibling Plan Tab (`tab_8cj5t3b7hm2e`): ComposeStrip stays mounted with Operator still targeted
    const composeNodeBefore = screen.getByTestId("grid-v2-page-compose");
    await act(async () => {
      await h.ctx.selectTab("tab_8cj5t3b7hm2e");
    });
    expect(screen.getByTestId("grid-v2-page-compose")).toBe(composeNodeBefore);
    expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveTextContent("Operator");
    expect((screen.getByTestId("compose-strip-input") as HTMLTextAreaElement).value).toBe(
      "status check",
    );

    // Split a second visible terminal (`Tests`) -> target picker lists both and tracks focus
    const secondTerm = await act(async () =>
      h.ctx.splitTab(
        "tab_7kf3m9x2qp4d",
        "v",
        { kind: "terminal", title: "Tests" },
        { focus: true },
      ),
    );
    expect(secondTerm).not.toBeNull();
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveTextContent("Tests"),
    );

    // Tests has its own independent draft
    expect((screen.getByTestId("compose-strip-input") as HTMLTextAreaElement).value).toBe("");
    fireEvent.change(screen.getByTestId("compose-strip-input"), {
      target: { value: "just test" },
    });

    // Switch back to Operator via target picker -> restores Operator's draft and delivers to Operator
    fireEvent.click(screen.getByTestId("grid-v2-compose-target-picker"));
    await waitFor(() =>
      expect(
        screen.getByTestId("grid-v2-compose-target-option-tab_7kf3m9x2qp4d"),
      ).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId("grid-v2-compose-target-option-tab_7kf3m9x2qp4d"));
    expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveTextContent("Operator");
    expect((screen.getByTestId("compose-strip-input") as HTMLTextAreaElement).value).toBe(
      "status check",
    );

    // Send via HMXP registry when registered
    const sendSubmit = vi.fn(() => true);
    registerGridV2Terminal({
      hostKey: h.ctx.hostKey,
      tabId: "tab_7kf3m9x2qp4d",
      canWrite: () => true,
      sendSubmit,
      sendInsert: () => true,
      sendEnter: () => true,
    });
    fireEvent.click(screen.getByTestId("compose-strip-send"));
    await waitFor(() => expect(sendSubmit).toHaveBeenCalledWith("status check"));

    // Hide when 0 terminals are visible (switch left pane to Webview Preview)
    await act(async () => {
      await h.ctx.selectTab("tab_4vn8p2w6ry9z");
    });
    await act(async () => {
      await h.ctx.closeTab(secondTerm!.id, { confirmActiveWork: true });
    });
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-page-compose")).toBeNull(),
    );
  });

  it("aborts pre-send delivery and preserves draft when target is moved, hidden, closed, or exited before send", async () => {
    const h = renderComposeHarness();
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-page-compose")).toBeInTheDocument(),
    );

    const liveSnap = h.ctx.getLiveSnapshot();
    expect(
      revalidateGridV2ComposeTarget(
        liveSnap,
        "host_y8m4k2qx7n3p",
        "pg_3mx8k4qp9w2d",
        "tab_7kf3m9x2qp4d",
      ),
    ).toMatchObject({ ok: true });

    // Host mismatch rejected
    expect(
      revalidateGridV2ComposeTarget(
        liveSnap,
        "host_9p3n7xq2k4m8",
        "pg_3mx8k4qp9w2d",
        "tab_7kf3m9x2qp4d",
      ),
    ).toMatchObject({ ok: false });

    // Hidden target rejected
    expect(
      revalidateGridV2ComposeTarget(
        {
          ...liveSnap,
          selection: {
            ...liveSnap.selection,
            visible_tab_ids: ["tab_4vn8p2w6ry9z", "tab_8cj5t3b7hm2e"],
          },
        },
        "host_y8m4k2qx7n3p",
        "pg_3mx8k4qp9w2d",
        "tab_7kf3m9x2qp4d",
      ),
    ).toMatchObject({ ok: false });

    // Exited target rejected
    expect(
      revalidateGridV2ComposeTarget(
        {
          ...liveSnap,
          reconciledTabs: {
            ...liveSnap.reconciledTabs,
            tab_7kf3m9x2qp4d: {
              ...liveSnap.reconciledTabs["tab_7kf3m9x2qp4d"],
              terminal: {
                ...liveSnap.reconciledTabs["tab_7kf3m9x2qp4d"].terminal!,
                state: "exited",
              },
            },
          },
        },
        "host_y8m4k2qx7n3p",
        "pg_3mx8k4qp9w2d",
        "tab_7kf3m9x2qp4d",
      ),
    ).toMatchObject({ ok: false });

    // End-to-end send rejection via UI: type draft, simulate terminal killed behind the scenes, click Send
    const input = screen.getByTestId("compose-strip-input") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "unsent command" } });

    // Kill terminal on mock server and refresh snapshot so live state becomes exited
    await act(async () => {
      const state = mockServer.getHostState("host_y8m4k2qx7n3p")!;
      state.snapshot.tabs!["tab_7kf3m9x2qp4d"].terminal!.state = "exited";
      await h.ctx.refreshWorkspace();
    });

    fireEvent.click(screen.getByTestId("compose-strip-send"));
    await waitFor(() => expect(screen.getByTestId("toast-stack")).toHaveTextContent("exited"));
    expect(mockServer.sentTerminals).toHaveLength(0);
    expect((screen.getByTestId("compose-strip-input") as HTMLTextAreaElement).value).toBe(
      "unsent command",
    );
  });

  it("enables Grid v2 file uploads without SessionContext and routes targeted attach handoffs to the target Tab", async () => {
    const h = renderComposeHarness();
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-page-compose")).toBeInTheDocument(),
    );

    // Upload button is enabled (canUpload: true)
    const uploadBtn = screen.getByRole("button", { name: "Upload file" });
    expect(uploadBtn).toBeEnabled();

    // Upload via hidden file input directly on focused terminal Operator
    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement;
    expect(fileInput).not.toBeNull();
    const noteFile = new File(["hello grid"], "notes.md", { type: "text/markdown" });
    fireEvent.change(fileInput, { target: { files: [noteFile] } });

    await waitFor(() => {
      expect(mockServer.uploadedFiles).toHaveLength(1);
    });
    expect(mockServer.uploadedFiles[0]).toMatchObject({
      hostId: "host_y8m4k2qx7n3p",
      tab_id: "tab_7kf3m9x2qp4d",
      filename: "notes.md",
    });

    await waitFor(() => {
      expect((screen.getByTestId("compose-strip-input") as HTMLTextAreaElement).value).toContain(
        mockServer.uploadedFiles[0].path,
      );
    });
    expect(screen.getByTestId("compose-strip-previews")).toHaveTextContent("notes.md");

    // Split a second visible terminal (Tests), keep Operator targeted, then dispatch a
    // targeted attach handoff aimed at Tests -> Compose switches to Tests and uploads there.
    const secondTerm = await act(async () =>
      h.ctx.splitTab(
        "tab_7kf3m9x2qp4d",
        "v",
        { kind: "terminal", title: "Tests" },
        { focus: false },
      ),
    );
    expect(secondTerm).not.toBeNull();
    expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveAttribute(
      "data-target-tab-id",
      "tab_7kf3m9x2qp4d",
    );

    const logFile = new File(["error line"], "build.log", { type: "text/plain" });
    act(() => {
      dispatchComposeStripAttach([logFile], secondTerm!.id);
    });

    await waitFor(() => {
      expect(mockServer.uploadedFiles).toHaveLength(2);
    });
    expect(mockServer.uploadedFiles[1]).toMatchObject({
      tab_id: secondTerm!.id,
      filename: "build.log",
    });
    expect(screen.getByTestId("grid-v2-compose-target-picker")).toHaveAttribute(
      "data-target-tab-id",
      secondTerm!.id,
    );
    await waitFor(() => {
      expect((screen.getByTestId("compose-strip-input") as HTMLTextAreaElement).value).toContain(
        "build.log",
      );
    });
  });
});
