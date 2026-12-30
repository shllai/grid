import { describe, it, expect } from "vitest";
import { resolveFocusedWindow } from "./focused-pane-window";
import type { ProjectSession, WindowInfo } from "@/types";

function win(windowId: string, name: string, extra?: Partial<WindowInfo>): WindowInfo {
  return {
    windowId,
    index: 0,
    name,
    worktreePath: "/home/u/code/x",
    activity: "idle",
    isActiveWindow: false,
    activityTimestamp: 100,
    ...extra,
  };
}

const SESSIONS: ProjectSession[] = [
  { name: "alpha", windows: [win("@1", "one"), win("@2", "two")] },
  { name: "beta", windows: [win("@7", "seven", { fabChange: "260720-zx4i-x" })] },
];

describe("resolveFocusedWindow", () => {
  it("finds a window by windowId in the first session", () => {
    expect(resolveFocusedWindow(SESSIONS, "@2")?.name).toBe("two");
  });

  it("finds a window across sessions (enriched copy intact)", () => {
    const found = resolveFocusedWindow(SESSIONS, "@7");
    expect(found?.name).toBe("seven");
    expect(found?.fabChange).toBe("260720-zx4i-x");
  });

  it("returns null on a miss", () => {
    expect(resolveFocusedWindow(SESSIONS, "@99")).toBeNull();
  });

  it("returns null for an empty session list", () => {
    expect(resolveFocusedWindow([], "@1")).toBeNull();
  });
});
