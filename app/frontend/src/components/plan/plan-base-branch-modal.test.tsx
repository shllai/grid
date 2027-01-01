import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { server as mswServer } from "../../../tests/msw/server";
import { PlanBaseBranchModal, validateBaseBranchInput } from "./plan-base-branch-modal";

beforeAll(() => mswServer.listen({ onUnhandledFrame: "error" }));
afterEach(() => {
  cleanup();
  mswServer.resetHandlers();
});
afterAll(() => mswServer.close());

describe("PlanBaseBranchModal", () => {
  it("validates git ref safety rules client-side", () => {
    expect(validateBaseBranchInput("release/v0.2")).toBeNull();
    expect(validateBaseBranchInput("")).toBeNull();
    expect(validateBaseBranchInput("bad..branch")).not.toBeNull();
    expect(validateBaseBranchInput("-leading")).not.toBeNull();
    expect(validateBaseBranchInput("bad branch")).not.toBeNull();
  });

  it("previews old-base open PRs and in-flight workers before saving forward-only base_branch", async () => {
    let postedPolicy: unknown = null;
    mswServer.use(
      http.post("/api/plans/:id/policy/preview", () =>
        HttpResponse.json({
          project_slug: "plan-1",
          current_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          proposed_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "release/v0.2", review_cap: 3 },
          authority_preview: {
            enabling_deliver: false,
            eligible_immediate_merges: [],
            ineligible_open_prs: [],
            backlog_unchanged_count: 0,
            release_authorization_note: "",
          },
          base_branch_preview: {
            changing: true,
            previous_base: "main",
            proposed_base: "release/v0.2",
            forward_only_note: "Forward only.",
            in_flight_workers_unchanged: [
              { issue_key: "SHL-181", title: "Active worker", dispatched_base: "main" },
            ],
            old_base_open_prs: [
              {
                issue_key: "SHL-180",
                title: "Old PR",
                pr_number: 80,
                pr_url: "https://github.com/o/r/pull/80",
                pr_base: "main",
                dispatched_base: "main",
                proposed_base: "release/v0.2",
              },
            ],
          },
        }),
      ),
      http.post("/api/plans/:id/policy", async ({ request }) => {
        postedPolicy = await request.json();
        return HttpResponse.json({
          project_slug: "plan-1",
          policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "release/v0.2", review_cap: 3 },
          woke: [],
          unreadable: [],
        });
      }),
    );

    const onUpdated = vi.fn();
    render(
      <PlanBaseBranchModal
        open={true}
        slug="plan-1"
        currentBaseBranch="main"
        onClose={() => {}}
        onUpdated={onUpdated}
      />,
    );

    fireEvent.change(screen.getByTestId("plan-base-branch-input"), {
      target: { value: "release/v0.2" },
    });

    await waitFor(() =>
      expect(screen.getByTestId("old-base-pr-SHL-180")).toBeInTheDocument(),
    );
    expect(screen.getByText(/snapshot: main/)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("plan-base-branch-confirm"));
    await waitFor(() => expect(onUpdated).toHaveBeenCalledTimes(1));
    expect(postedPolicy).toEqual({ base_branch: "release/v0.2" });
  });
});
