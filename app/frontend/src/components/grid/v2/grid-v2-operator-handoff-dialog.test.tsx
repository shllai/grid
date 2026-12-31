import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { GridV2OperatorHandoffDialog } from "./grid-v2-operator-handoff-dialog";

describe("GridV2OperatorHandoffDialog", () => {
  afterEach(() => {
    cleanup();
  });

  it("renders Plan Operator takeover details, demotion-without-kill notice, and submits handoff note", () => {
    const onCancel = vi.fn();
    const onConfirm = vi.fn();

    render(
      <GridV2OperatorHandoffDialog
        takeover={{
          role: "plan",
          planKey: "shllai:960a9fcf1722",
          fromTabId: "tab_7kf3m9x2qp4d",
          fromTabTitle: "Operator",
          toTabId: "tab_9fx2r6m3vw7b",
          toTabTitle: "Scratch",
        }}
        onCancel={onCancel}
        onConfirm={onConfirm}
      />,
    );

    const dialog = screen.getByTestId("grid-v2-operator-handoff-dialog");
    expect(dialog).toHaveTextContent("Plan Operator (shllai:960a9fcf1722)");
    expect(dialog).toHaveTextContent("Operator (tab_7kf3m9x2qp4d)");
    expect(dialog).toHaveTextContent("Scratch (tab_9fx2r6m3vw7b)");
    expect(screen.getByTestId("grid-v2-handoff-demote-notice")).toHaveTextContent(
      "demoted without being killed",
    );

    fireEvent.change(screen.getByTestId("grid-v2-handoff-note-input"), {
      target: { value: "  Finish review pass  " },
    });
    fireEvent.click(screen.getByTestId("grid-v2-handoff-confirm"));
    expect(onConfirm).toHaveBeenCalledWith({
      handoffNote: "Finish review pass",
      deliverHandoff: true,
    });

    fireEvent.click(screen.getByTestId("grid-v2-handoff-cancel"));
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it("renders Host Operator takeover and supports toggling deliverHandoff off", () => {
    const onConfirm = vi.fn();

    render(
      <GridV2OperatorHandoffDialog
        takeover={{
          role: "host",
          fromTabId: "tab_7kf3m9x2qp4d",
          fromTabTitle: "Operator",
          toTabId: "tab_9fx2r6m3vw7b",
          toTabTitle: "Scratch",
          boundPlansCount: 2,
        }}
        onCancel={vi.fn()}
        onConfirm={onConfirm}
      />,
    );

    expect(screen.getByRole("dialog")).toHaveTextContent("Take over Host Operator?");
    fireEvent.click(screen.getByTestId("grid-v2-handoff-deliver-checkbox"));
    fireEvent.click(screen.getByTestId("grid-v2-handoff-confirm"));
    expect(onConfirm).toHaveBeenCalledWith({
      handoffNote: "",
      deliverHandoff: false,
    });
  });
});
