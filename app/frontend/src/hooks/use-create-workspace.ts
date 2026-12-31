import { useCallback } from "react";
import { useNavigate } from "@tanstack/react-router";
import { bindPlan } from "@/api/client";
import { createGridV2Page, fetchGridV2Workspace } from "@/api/grid-v2-client";
import { useOptionalToast } from "@/components/toast";
import type { WorkspaceBootMode } from "@/lib/workspace-launcher";

export interface CloneHopWorkspaceRequest {
  server: string;
  name?: string;
  url?: string;
  group?: string;
  bootMode?: "shell" | "agent";
}

export type CreateWorkspaceOptions = {
  bindPlanSlug?: string;
};

function shellSingleQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`;
}

/**
 * Grid Pages v2 launcher shared by NewSheet, ⌘N WorkspaceLauncherOverlay,
 * HostOverviewPage, and palette Hop actions. Creates a new solo Page (`pg_<12>`)
 * with an initial terminal Tab (`tab_<12>`) on the singleton host Workspace and
 * navigates to `/workspace/$workspace/$tab`.
 */
export function useCreateWorkspace(): (
  name: string,
  cwd: string | undefined,
  bootMode?: WorkspaceBootMode,
  opts?: CreateWorkspaceOptions,
) => void {
  const toast = useOptionalToast();
  const navigate = useNavigate();

  return useCallback(
    (
      name: string,
      cwd: string | undefined,
      bootMode: WorkspaceBootMode = "shell",
      opts?: CreateWorkspaceOptions,
    ) => {
      const displayName = name.trim() || "Page";

      void (async () => {
        const wsRec = await fetchGridV2Workspace();
        const rev = wsRec.workspace?.rev ?? 1;
        const tabTitle = bootMode === "agent" ? "Agent" : "Terminal";
        const argv =
          bootMode === "agent"
            ? ["sh", "-lc", 'grid riff || exec "${SHELL:-sh}"']
            : undefined;

        const created = await createGridV2Page({
          expected_rev: rev,
          title: displayName,
          tab: {
            kind: "terminal",
            title: tabTitle,
            terminal: {
              spawn: {
                ...(cwd ? { cwd } : {}),
                ...(argv ? { argv } : {}),
              },
            },
          },
        });

        if (opts?.bindPlanSlug) {
          void bindPlan(opts.bindPlanSlug, created.workspace.host_id)
            .then((res) => {
              toast?.addToast(`Bound ${res.name || res.slug_id} to ${created.workspace.host_id}`, "info");
            })
            .catch((err: unknown) => {
              toast?.addToast(
                err instanceof Error && err.message
                  ? err.message
                  : "Created Page, failed to bind plan",
                "error",
              );
            });
        }

        void navigate({
          to: "/workspace/$workspace/$tab",
          params: { workspace: created.workspace.host_id, tab: created.tab.id },
        });
      })().catch((err: unknown) => {
        toast?.addToast(
          err instanceof Error && err.message
            ? err.message
            : "Failed to create Page",
          "error",
        );
      });
    },
    [navigate, toast],
  );
}

/**
 * Grid Pages v2 clone launcher: creates a solo Page whose initial terminal Tab
 * runs `hop clone` visibly and navigates to `/workspace/$workspace/$tab`.
 */
export function useCloneHopWorkspace(): (req: CloneHopWorkspaceRequest) => void {
  const toast = useOptionalToast();
  const navigate = useNavigate();

  return useCallback(
    (req: CloneHopWorkspaceRequest) => {
      const displayName = req.server.trim() || req.name?.trim() || "Clone";
      const target = req.name?.trim() || req.url?.trim() || "";
      const groupFlag =
        req.url && req.group?.trim()
          ? ` --group ${shellSingleQuote(req.group.trim())}`
          : "";
      const cloneCmd = target
        ? `hop clone${groupFlag} ${shellSingleQuote(target)}`
        : "";
      const argv = cloneCmd
        ? ["sh", "-lc", `${cloneCmd}; exec "\${SHELL:-sh}"`]
        : undefined;
      const tabTitle = req.name?.trim() || "Clone";

      void (async () => {
        const wsRec = await fetchGridV2Workspace();
        const rev = wsRec.workspace?.rev ?? 1;
        const created = await createGridV2Page({
          expected_rev: rev,
          title: displayName,
          tab: {
            kind: "terminal",
            title: tabTitle,
            terminal: {
              spawn: {
                ...(argv ? { argv } : {}),
              },
            },
          },
        });
        void navigate({
          to: "/workspace/$workspace/$tab",
          params: { workspace: created.workspace.host_id, tab: created.tab.id },
        });
      })().catch((err: unknown) => {
        toast?.addToast(
          err instanceof Error && err.message
            ? err.message
            : "Failed to start clone Page",
          "error",
        );
      });
    },
    [navigate, toast],
  );
}
