import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { GridV2CloseConfirmDialog } from "./grid-v2-close-confirm-dialog";

describe("GridV2CloseConfirmDialog", () => {
  afterEach(() => {
    cleanup();
  });

  it("renders session identity, Operator warning, and Cancel/Terminate actions only for an active-work Tab", () => {
    const onCancel = vi.fn();
    const onConfirm = vi.fn();

    render(
      <GridV2CloseConfirmDialog
        confirmation={{
          kind: "tab",
          tabId: "tab_7kf3m9x2qp4d",
          title: "Operator",
          hostId: "host_y8m4k2qx7n3p",
          hostName: "aws-01",
          cwd: "/home/ubuntu/code/shllai/grid",
          command: "claude",
          isOperator: true,
          operatorPlanKeys: ["shllai:960a9fcf1722"],
          reason: 'Terminal "Operator" has active work.',
        }}
        onCancel={onCancel}
        onConfirm={onConfirm}
      />,
    );

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Terminate Operator?");
    expect(dialog).toHaveTextContent("tab_7kf3m9x2qp4d");
    expect(dialog).toHaveTextContent("aws-01");
    expect(dialog).toHaveTextContent("/home/ubuntu/code/shllai/grid");
    expect(dialog).toHaveTextContent("claude");
    expect(screen.getByTestId("grid-v2-close-operator-warning")).toBeInTheDocument();

    // Only Cancel and Terminate exist — never a detach option
    const buttons = dialog.querySelectorAll("button");
    expect(Array.from(buttons).map((b) => b.textContent?.trim())).toEqual([
      "Cancel",
      "Terminate",
    ]);

    fireEvent.click(screen.getByTestId("grid-v2-close-cancel"));
    expect(onCancel).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId("grid-v2-close-confirm-terminate"));
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("identifies all active terminal Tabs on a Page-level close confirmation", () => {
    render(
      <GridV2CloseConfirmDialog
        confirmation={{
          kind: "page",
          pageId: "pg_3mx8k4qp9w2d",
          title: "Release",
          hostId: "host_y8m4k2qx7n3p",
          hostName: "aws-01",
          activeTabIds: ["tab_7kf3m9x2qp4d", "tab_9fx2r6m3vw7b"],
          activeTabs: [
            {
              tabId: "tab_7kf3m9x2qp4d",
              title: "Operator",
              cwd: "/home/ubuntu/code/shllai/grid",
              command: "codex",
              isOperator: true,
            },
            {
              tabId: "tab_9fx2r6m3vw7b",
              title: "Tests",
              cwd: "/home/ubuntu/code/shllai/grid",
              isOperator: false,
            },
          ],
          reason: "Page has active work.",
        }}
        onCancel={vi.fn()}
        onConfirm={vi.fn()}
      />,
    );

    const confirmBox = screen.getByTestId("grid-v2-close-confirm");
    expect(confirmBox).toHaveTextContent("tab_7kf3m9x2qp4d");
    expect(confirmBox).toHaveTextContent("tab_9fx2r6m3vw7b");
    expect(confirmBox).toHaveTextContent("Operator · Plan Operator");
    expect(confirmBox).toHaveTextContent("Tests");
    expect(screen.getByTestId("grid-v2-close-operator-warning")).toBeInTheDocument();
  });

  it("distinguishes Host Operator warning when closing a Host Operator Tab", () => {
    render(
      <GridV2CloseConfirmDialog
        confirmation={{
          kind: "tab",
          tabId: "tab_9fx2r6m3vw7b",
          title: "Host Console",
          hostId: "host_y8m4k2qx7n3p",
          hostName: "aws-01",
          isOperator: true,
          isHostOperator: true,
          operatorPlanKeys: [],
          reason: "Active work",
        }}
        onCancel={vi.fn()}
        onConfirm={vi.fn()}
      />,
    );

    expect(screen.getByTestId("grid-v2-close-operator-warning")).toHaveTextContent(
      "Host Operator",
    );
  });
});
