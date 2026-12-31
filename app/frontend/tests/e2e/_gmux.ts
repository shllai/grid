import { type APIRequestContext } from "@playwright/test";
import { appendFileSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

export interface HarnessTerminalRig {
  readonly workspaceId: string;
  createTerminal(opts?: {
    cols?: number;
    rows?: number;
    argv?: string[];
  }): Promise<{ target: string }>;
  createScriptedTerminal(opts?: { cols?: number; rows?: number }): Promise<{
    target: string;
    runScript: (shSnippet: string) => void;
  }>;
  cleanup(): Promise<void>;
}

export async function createHarnessTerminalRig(
  request: APIRequestContext,
  slugPrefix = "harness",
): Promise<HarnessTerminalRig> {
  const cmdDir = mkdtempSync(join(tmpdir(), "grid-harness-"));

  const hostRes = await request.get("/api/grid/host");
  if (!hostRes.ok()) {
    throw new Error(`GET /api/grid/host failed: ${hostRes.status()}`);
  }
  const hostBody = (await hostRes.json()) as { host: { rev: number } };
  const slug = `${slugPrefix}-${Date.now()}-${Math.floor(Math.random() * 10000)}`;
  const wsRes = await request.post("/api/grid/workspaces", {
    data: {
      expected_rev: hostBody.host.rev,
      slug,
      name: slug,
      default_cwd: "/tmp",
      ephemeral: true,
    },
  });
  if (!wsRes.ok()) {
    throw new Error(`POST /api/grid/workspaces failed: ${wsRes.status()} ${await wsRes.text()}`);
  }
  const wsBody = (await wsRes.json()) as {
    workspace: { id: string; rev: number };
  };
  const workspaceId = wsBody.workspace.id;
  let rev = wsBody.workspace.rev;
  let seq = 0;

  async function addTab(opts: {
    cols?: number;
    rows?: number;
    argv?: string[];
  }): Promise<string> {
    const idx = ++seq;
    const res = await request.post(`/api/grid/workspaces/${workspaceId}/tabs`, {
      data: {
        expected_rev: rev,
        title: `Harness ${idx}`,
        surface: {
          kind: "terminal",
          title: `Harness ${idx}`,
          terminal: {
            cwd: "/tmp",
            cols: opts.cols ?? 80,
            rows: opts.rows ?? 24,
            argv: opts.argv ?? ["/bin/sh"],
          },
        },
      },
    });
    if (!res.ok()) {
      throw new Error(`POST /tabs failed: ${res.status()} ${await res.text()}`);
    }
    const body = (await res.json()) as {
      workspace: { rev: number };
      tab: { layout: { active_surface_id: string } };
    };
    rev = body.workspace.rev;
    return body.tab.layout.active_surface_id;
  }

  return {
    workspaceId,
    async createTerminal(opts) {
      const target = await addTab(opts ?? {});
      return { target };
    },
    async createScriptedTerminal(opts) {
      const cmdFile = join(cmdDir, `cmd-${seq + 1}.sh`);
      writeFileSync(cmdFile, "");
      const target = await addTab({
        cols: opts?.cols ?? 80,
        rows: opts?.rows ?? 24,
        argv: ["/bin/sh", "-c", 'tail -n +1 -f "$1" | /bin/sh', "_", cmdFile],
      });
      return {
        target,
        runScript(shSnippet: string) {
          const line = shSnippet.endsWith("\n") ? shSnippet : `${shSnippet}\n`;
          appendFileSync(cmdFile, line, "utf8");
        },
      };
    },
    async cleanup() {
      try {
        const h = await request.get("/api/grid/host");
        if (h.ok()) {
          const hb = (await h.json()) as { host?: { rev: number } };
          await request.post(`/api/grid/workspaces/${workspaceId}/delete`, {
            data: { expected_rev: hb.host?.rev ?? rev, force: true },
          });
        }
      } catch {
        // best-effort cleanup
      }
      rmSync(cmdDir, { recursive: true, force: true });
    },
  };
}
