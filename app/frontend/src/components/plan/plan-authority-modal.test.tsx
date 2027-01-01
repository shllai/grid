import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { server as mswServer } from "../../../tests/msw/server";
import { PlanAuthorityModal } from "./plan-authority-modal";

beforeAll(() => mswServer.listen({ onUnhandledFrame: "error" }));
afterEach(() => {
  cleanup();
  mswServer.resetHandlers();
});
afterAll(() => mswServer.close());

describe("PlanAuthorityModal", () => {
  it("fetches deliver preview with eligible PRs and release-auth separation note before confirming", async () => {
    let policyBody: unknown = null;
    mswServer.use(
      http.post("/api/plans/:id/policy/preview", () =>
        HttpResponse.json({
          project_slug: "plan-1",
          current_policy: { authority: "build", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          proposed_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          authority_preview: {
            enabling_deliver: true,
            eligible_immediate_merges: [
              {
                issue_key: "SHL-185",
                title: "Green ready PR",
                pr_number: 23,
                pr_url: "https://github.com/o/r/pull/23",
                base_ref_name: "main",
                is_draft: false,
                would_ready_draft: false,
                checks: "pass",
                merge_mode: "merge-auto",
              },
            ],
            ineligible_open_prs: [
              {
                issue_key: "SHL-186",
                pr_number: 24,
                pr_url: "https://github.com/o/r/pull/24",
                base_ref_name: "release/v0.1",
                reason: "PR targets release/v0.1, expected base_branch main",
              },
            ],
            backlog_unchanged_count: 4,
            release_authorization_note:
              "Enabling deliver authorizes auto-merging eligible green PRs. Release/deploy authorization stays separate.",
          },
          base_branch_preview: {
            changing: false,
            previous_base: "main",
            proposed_base: "main",
            forward_only_note: "Forward only.",
            in_flight_workers_unchanged: [],
            old_base_open_prs: [],
          },
        }),
      ),
      http.post("/api/plans/:id/policy", async ({ request }) => {
        policyBody = await request.json();
        return HttpResponse.json({
          project_slug: "plan-1",
          policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          woke: [],
          unreadable: [],
        });
      }),
    );

    const onUpdated = vi.fn();
    const onClose = vi.fn();
    render(
      <PlanAuthorityModal
        open={true}
        slug="plan-1"
        currentAuthority="build"
        currentMergeMode="merge-auto"
        currentBaseBranch="main"
        onClose={onClose}
        onUpdated={onUpdated}
      />,
    );

    // Select deliver -> preview renders eligible PR + release-auth note.
    fireEvent.click(screen.getByTestId("plan-authority-option-deliver"));
    await waitFor(() =>
      expect(screen.getByTestId("deliver-eligible-SHL-185")).toBeInTheDocument(),
    );
    expect(screen.getByText(/Release\/deploy authorization stays separate/i)).toBeInTheDocument();
    expect(screen.getByText(/SHL-186 PR #24/)).toBeInTheDocument();
    expect(screen.getByText(/Backlog issues unchanged:/)).toBeInTheDocument();
    expect(policyBody).toBeNull();

    // Confirm applies policy update.
    fireEvent.click(screen.getByTestId("plan-authority-confirm"));
    await waitFor(() => expect(onUpdated).toHaveBeenCalledTimes(1));
    expect(policyBody).toEqual({ authority: "deliver" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("disables confirm while disconnected", () => {
    render(
      <PlanAuthorityModal
        open={true}
        slug="plan-1"
        currentAuthority="build"
        isDisconnected={true}
        onClose={() => {}}
        onUpdated={() => {}}
      />,
    );
    fireEvent.click(screen.getByTestId("plan-authority-option-explore"));
    expect(screen.getByTestId("plan-authority-confirm")).toBeDisabled();
  });

  it("fetches deliver preview exactly once when opened on deliver and ignores stale responses", async () => {
    let previewCalls = 0;
    const delayed: { resolve: (() => void) | null } = { resolve: null };
    mswServer.use(
      http.post("/api/plans/:id/policy/preview", async () => {
        previewCalls++;
        if (previewCalls === 1) {
          return HttpResponse.json({
            project_slug: "plan-1",
            current_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
            proposed_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
            authority_preview: {
              enabling_deliver: false,
              eligible_immediate_merges: [],
              ineligible_open_prs: [],
              backlog_unchanged_count: 0,
              release_authorization_note: "Release authorization stays separate.",
            },
            base_branch_preview: {
              changing: false,
              forward_only_note: "",
              in_flight_workers_unchanged: [],
              old_base_open_prs: [],
            },
          });
        }
        await new Promise<void>((resolve) => {
          delayed.resolve = resolve;
        });
        return HttpResponse.json({
          project_slug: "plan-1",
          current_policy: { authority: "build", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          proposed_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          authority_preview: {
            enabling_deliver: true,
            eligible_immediate_merges: [],
            ineligible_open_prs: [],
            backlog_unchanged_count: 99,
            release_authorization_note: "Stale response",
          },
          base_branch_preview: {
            changing: false,
            forward_only_note: "",
            in_flight_workers_unchanged: [],
            old_base_open_prs: [],
          },
        });
      }),
    );

    const { unmount } = render(
      <PlanAuthorityModal
        open={true}
        slug="plan-1"
        currentAuthority="deliver"
        onClose={() => {}}
        onUpdated={() => {}}
      />,
    );

    await waitFor(() =>
      expect(screen.getByText(/Release authorization stays separate/i)).toBeInTheDocument(),
    );
    expect(previewCalls).toBe(1);
    unmount();

    // Verify switching off deliver cancels an in-flight preview cleanly.
    render(
      <PlanAuthorityModal
        open={true}
        slug="plan-1"
        currentAuthority="build"
        onClose={() => {}}
        onUpdated={() => {}}
      />,
    );
    fireEvent.click(screen.getByTestId("plan-authority-option-deliver"));
    await waitFor(() => expect(previewCalls).toBe(2));
    fireEvent.click(screen.getByTestId("plan-authority-option-explore"));
    delayed.resolve?.();
    await Promise.resolve();
    expect(screen.queryByTestId("plan-authority-deliver-preview")).toBeNull();
  });
});
