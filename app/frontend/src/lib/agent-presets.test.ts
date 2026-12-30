import { beforeEach, describe, expect, it, vi } from "vitest";
import { getGigPresets, type FabAgentPreset, type GigCli, type GigPresetsDocument } from "@/api/client";
import {
  loadMachineAgentPresetInfo,
  invalidateMachineAgentPresets,
  loadMachineAgentPresets,
  presetKindWord,
  resetAgentPresetCache,
} from "./agent-presets";

vi.mock("@/api/client", () => ({ getGigPresets: vi.fn() }));

const PRESETS: FabAgentPreset[] = [
  {
    name: "claude",
    description: "All roles on Claude",
    source: "shipped",
    session: { cli: "claude", model: "opus", effort: "high" },
  },
  {
    name: "codex-review",
    description: "Only review on Codex",
    source: "user",
    session: { cli: "codex", model: "gpt-6.3-astra", effort: "high" },
  },
  { name: "codex-workers", source: "user" },
];

const CLIS: GigCli[] = [
  {
    name: "claude",
    source: "shipped",
    can: { run: true, effort: ["low", "high"], resume: true, fork: true, export: true, import: true, native: true },
  },
  {
    name: "agy",
    source: "shipped",
    can: { run: true, resume: false, fork: false, export: true, import: false, native: false },
  },
];

function gigDocument(machineDefault: string, warnings?: string[], clis: GigCli[] = CLIS): GigPresetsDocument {
  return {
    installed: true,
    presets: PRESETS.map((p) => ({ ...p, default: p.name === machineDefault })),
    machine_default: machineDefault,
    roles: [],
    clis,
    warnings,
  };
}

beforeEach(() => {
  resetAgentPresetCache();
  vi.mocked(getGigPresets).mockReset();
});

describe("loadMachineAgentPresetInfo", () => {
  it("returns gig's list, session metadata, clis, and default from one cached read", async () => {
    vi.mocked(getGigPresets).mockResolvedValue(gigDocument("claude"));

    await expect(loadMachineAgentPresetInfo()).resolves.toEqual({
      presets: PRESETS,
      clis: CLIS,
      machineDefault: "claude",
    });
    await expect(loadMachineAgentPresets()).resolves.toEqual(PRESETS);
    expect(getGigPresets).toHaveBeenCalledTimes(1);
  });

  it("never reads fab's config for the machine default", async () => {
    vi.mocked(getGigPresets).mockResolvedValue(gigDocument("codex-review"));
    const info = await loadMachineAgentPresetInfo();
    expect(info.machineDefault).toBe("codex-review");
  });

  it("treats an empty machine_default as unset", async () => {
    vi.mocked(getGigPresets).mockResolvedValue(gigDocument(""));
    await expect(loadMachineAgentPresetInfo()).resolves.toEqual({
      presets: PRESETS,
      clis: CLIS,
      machineDefault: undefined,
    });
  });

  it("degrades to empty info when gig is absent or the read fails", async () => {
    vi.mocked(getGigPresets).mockResolvedValueOnce({ installed: false });
    await expect(loadMachineAgentPresetInfo()).resolves.toEqual({});
    await expect(loadMachineAgentPresets()).resolves.toBeUndefined();

    resetAgentPresetCache();
    vi.mocked(getGigPresets).mockRejectedValueOnce(new Error("offline"));
    await expect(loadMachineAgentPresetInfo()).resolves.toEqual({});
  });

  it("invalidate forces the next read to hit gig again", async () => {
    vi.mocked(getGigPresets).mockResolvedValue(gigDocument("claude"));
    await loadMachineAgentPresetInfo();
    invalidateMachineAgentPresets();
    await loadMachineAgentPresetInfo();
    expect(getGigPresets).toHaveBeenCalledTimes(2);
  });
});

describe("presetKindWord", () => {
  it("spells each kind for the Settings badges and labels", () => {
    expect(["shipped", "user", "repo", "project"].map(presetKindWord)).toEqual(["built-in", "custom", "repo", "repo"]);
  });
});
