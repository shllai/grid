import { type APIRequestContext } from "@playwright/test";
import { appendFileSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const V2_HEADERS = { "X-Grid-Api-Version": "2" };

export interface HarnessTerminalRig {
  readonly workspaceId: string;
  readonly pageId: string;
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

  const wsRes = await request.get("/api/grid/workspace");
  if (!wsRes.ok()) {
    throw new Error(`GET /api/grid/workspace failed: ${wsRes.status()}`);
  }
  const wsBody = (await wsRes.json()) as { workspace: { host_id: string; rev: number } };
  const workspaceId = wsBody.workspace.host_id;
  const pageTitle = `${slugPrefix}-${Date.now()}-${Math.floor(Math.random() * 10000)}`;
  const pgRes = await request.post("/api/grid/pages", {
    headers: V2_HEADERS,
    data: {
      expected_rev: wsBody.workspace.rev,
      title: pageTitle,
      tab: {
        kind: "terminal",
        title: "Harness seed",
        terminal: {
          spawn: {
            cwd: "/tmp",
            cols: 80,
            rows: 24,
            argv: ["/bin/sh"],
          },
        },
      },
    },
  });
  if (!pgRes.ok()) {
    throw new Error(`POST /api/grid/pages failed: ${pgRes.status()} ${await pgRes.text()}`);
  }
  const pgBody = (await pgRes.json()) as {
    workspace: { rev: number };
    page: { id: string };
  };
  const pageId = pgBody.page.id;
  let rev = pgBody.workspace.rev;
  let seq = 0;

  async function addTab(opts: {
    cols?: number;
    rows?: number;
    argv?: string[];
  }): Promise<string> {
    const idx = ++seq;
    const res = await request.post("/api/grid/tabs", {
      headers: V2_HEADERS,
      data: {
        expected_rev: rev,
        placement: { mode: "top_left", page_id: pageId },
        tab: {
          kind: "terminal",
          title: `Harness ${idx}`,
          terminal: {
            spawn: {
              cwd: "/tmp",
              cols: opts.cols ?? 80,
              rows: opts.rows ?? 24,
              argv: opts.argv ?? ["/bin/sh"],
            },
          },
        },
      },
    });
    if (!res.ok()) {
      throw new Error(`POST /api/grid/tabs failed: ${res.status()} ${await res.text()}`);
    }
    const body = (await res.json()) as {
      workspace: { rev: number };
      tab: { id: string };
    };
    rev = body.workspace.rev;
    return body.tab.id;
  }

  return {
    workspaceId,
    pageId,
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
        const w = await request.get("/api/grid/workspace");
        if (w.ok()) {
          const wb = (await w.json()) as { workspace?: { rev: number } };
          await request.post(`/api/grid/pages/${pageId}/close`, {
            headers: V2_HEADERS,
            data: { expected_rev: wb.workspace?.rev ?? rev, confirm_active_work: true },
          });
        }
      } catch {
        // best-effort cleanup
      }
      rmSync(cmdDir, { recursive: true, force: true });
    },
  };
}
