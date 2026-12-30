import { http, HttpResponse } from "msw";
import type { ProjectSession } from "@/types";

/** Default mock data — two sessions with windows. */
export const mockSessions: ProjectSession[] = [
  {
    name: "run-kit",
    windows: [
      {
        index: 0,
        windowId: "@0",
        name: "main",
        worktreePath: "~/code/run-kit",
        activity: "active",
        isActiveWindow: true,
        fabChange: "260312-ux92-vite-react-frontend",
        fabStage: "apply",
        activityTimestamp: Math.floor(Date.now() / 1000) - 2,
      },
      {
        index: 1,
        windowId: "@1",
        name: "scratch",
        worktreePath: "~/code/run-kit",
        activity: "idle",
        isActiveWindow: false,
        activityTimestamp: Math.floor(Date.now() / 1000) - 120,
      },
    ],
  },
  {
    name: "ao-server",
    windows: [
      {
        index: 0,
        windowId: "@2",
        name: "dev",
        worktreePath: "~/code/ao-server",
        activity: "idle",
        isActiveWindow: true,
        activityTimestamp: Math.floor(Date.now() / 1000) - 300,
      },
    ],
  },
];

let sessions = structuredClone(mockSessions);

export function resetMockSessions() {
  sessions = structuredClone(mockSessions);
}

export const handlers = [
  // GET /api/health
  http.get("/api/health", () => {
    return HttpResponse.json({ status: "ok", hostname: "test-host" });
  }),

  // GET /api/sessions
  http.get("/api/sessions", () => {
    return HttpResponse.json(sessions);
  }),

  // GET /api/directories
  http.get("/api/directories", ({ request }) => {
    const url = new URL(request.url);
    const prefix = url.searchParams.get("prefix") ?? "";
    // Mock: return a few directories based on prefix
    const dirs = prefix
      ? [`${prefix}project-a/`, `${prefix}project-b/`]
      : [];
    return HttpResponse.json({ directories: dirs });
  }),

  // GET /api/worktrees
  http.get("/api/worktrees", () => HttpResponse.json({ repo: "", worktrees: [] })),

  // POST /api/sessions/:session/upload
  http.post("/api/sessions/:session/upload", async ({ params }) => {
    const sessionName = params.session as string;
    return HttpResponse.json({ ok: true, path: `/tmp/uploads/${sessionName}/file.txt` });
  }),
];
