import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

afterEach(() => cleanup());
import { PlanQuietBanner } from "./plan-quiet-banner";

describe("PlanQuietBanner", () => {
  it("renders single-line why + next_action and fires quick action callback", () => {
    const onAction = vi.fn();
    render(
      <PlanQuietBanner
        summary={{
          state: "quiet",
          why: "1 green PR ready to merge under authority: build.",
          next_action: "Promote authority to deliver.",
          next_action_kind: "promote_authority",
          eligible_deliver_prs: 1,
        }}
        onAction={onAction}
      />,
    );

    expect(screen.getByTestId("plan-quiet-banner")).toHaveTextContent(
      "1 green PR ready to merge under authority: build.",
    );
    expect(screen.getByTestId("plan-quiet-banner")).toHaveTextContent(
      "Promote authority to deliver.",
    );
    fireEvent.click(screen.getByTestId("plan-quiet-banner-action"));
    expect(onAction).toHaveBeenCalledWith("promote_authority", undefined);
  });

  it("hides action button when next_action_kind is none", () => {
    render(
      <PlanQuietBanner
        summary={{
          state: "complete",
          why: "All plan issues are complete.",
          next_action: "None — plan is complete.",
          next_action_kind: "none",
        }}
        onAction={() => {}}
      />,
    );
    expect(screen.getByTestId("plan-quiet-banner")).toHaveTextContent("COMPLETE");
    expect(screen.queryByTestId("plan-quiet-banner-action")).toBeNull();
  });
});
