import { lazy, Suspense, useCallback, useMemo, useRef } from "react";
import { cloneHopRepo } from "@/api/client";
import type { NewSheetSubmit } from "@/components/new-sheet";
import { useOptionalToast } from "@/components/toast";
import { useNewSheet } from "@/contexts/new-sheet-context";
import { useSessionContext } from "@/contexts/session-context";
import { useCreateWorkspace } from "@/hooks/use-create-workspace";
import { useRouteWindowId } from "@/hooks/use-route-window-id";
import { contextMeta, resolveContextTarget, windowBranch, type NewLevel, type NewSheetRequest } from "@/lib/new-sheet";
import { openWorkspacesByPath } from "@/lib/workspace-launcher";
import type { ProjectSession } from "@/types";

const NewSheet = lazy(() => import("@/components/new-sheet").then((m) => ({ default: m.NewSheet })));

type Target = {
  server: string;
  availableLevels: NewLevel[];
  contextFolder: string;
  contextBranch?: string;
  contextMeta: string;
  bindPlanSlug?: string;
};

/**
 * The ONE New-sheet mount: reads the opener's request from
 * `new-sheet-context`, resolves the context folder from live session data,
 * and creates a Grid workspace.
 */
export function NewSheetHost() {
  const { newSheetRequest, closeNewSheet } = useNewSheet();
  const ctx = useSessionContext();
  const toast = useOptionalToast();
  const routeWindowId = useRouteWindowId();
  const createWorkspace = useCreateWorkspace();

  const snapshotRef = useRef<{ request: NewSheetRequest; target: Target } | null>(null);
  if (!newSheetRequest) {
    snapshotRef.current = null;
  } else if (snapshotRef.current?.request !== newSheetRequest) {
    const server = newSheetRequest.server ?? ctx.currentServer ?? "";
    const sessions = server ? (ctx.sessionsByServer.get(server) ?? []) : [];
    const { window, source } = resolveContextTarget(sessions, {
      group: newSheetRequest.group,
      windowId: server === ctx.currentServer ? routeWindowId : undefined,
    });
    snapshotRef.current = {
      request: newSheetRequest,
      target: {
        server,
        availableLevels: ["workspace"],
        contextFolder: window?.worktreePath ?? "",
        contextBranch: window ? windowBranch(window) : undefined,
        contextMeta: contextMeta(source),
        bindPlanSlug: newSheetRequest.bindPlanSlug,
      },
    };
  }

  const workspaceNames = useMemo(() => ctx.servers.map((s) => s.name), [ctx.servers]);

  const openWorkspacesByRepoPath = useMemo(() => {
    const record: Record<string, ProjectSession[] | undefined> = {};
    for (const [srv, list] of ctx.sessionsByServer.entries()) {
      record[srv] = list;
    }
    return openWorkspacesByPath(record, workspaceNames);
  }, [ctx.sessionsByServer, workspaceNames]);

  const target = snapshotRef.current?.target;
  const liveSessions = target?.server ? ctx.sessionsByServer.get(target.server) : undefined;
  const sessions = useMemo<ProjectSession[]>(() => liveSessions ?? [], [liveSessions]);
  const handleSubmit = useCallback(
    ({ folder, name, hopRepoToClone }: NewSheetSubmit) => {
      if (!target || !name) return;
      const createOpts = target.bindPlanSlug
        ? { bindPlanSlug: target.bindPlanSlug }
        : undefined;
      if (hopRepoToClone) {
        closeNewSheet();
        toast?.addToast(`Cloning ${hopRepoToClone} via hop…`);
        void cloneHopRepo(hopRepoToClone)
          .then(() => {
            createWorkspace(name, folder, "shell", createOpts);
          })
          .catch((err: unknown) => {
            toast?.addToast(
              err instanceof Error ? err.message : "Failed to clone repository",
              "error",
            );
          });
        return;
      }
      closeNewSheet();
      createWorkspace(name, folder, "shell", createOpts);
    },
    [target, closeNewSheet, createWorkspace, toast],
  );

  if (!newSheetRequest || !target) return null;
  return (
    <Suspense fallback={null}>
      <NewSheet
        initialLevel="workspace"
        availableLevels={target.availableLevels}
        server={target.server}
        group=""
        sessions={sessions}
        workspaceNames={workspaceNames}
        openWorkspacesByRepoPath={openWorkspacesByRepoPath}
        contextFolder={target.contextFolder}
        contextBranch={target.contextBranch}
        contextMeta={target.contextMeta}
        onSubmit={handleSubmit}
        onClose={closeNewSheet}
      />
    </Suspense>
  );
}
