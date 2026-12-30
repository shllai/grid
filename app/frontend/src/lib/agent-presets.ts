import { getGigPresets, type FabAgentPreset, type GigCli } from "@/api/client";

export type MachineAgentPresetInfo = {
  presets?: FabAgentPreset[];
  clis?: GigCli[];
  machineDefault?: string;
};

type AgentPresetGroup = "inherit" | "built-in" | "repo" | "custom" | "none";

const AGENT_PRESET_GROUP_LABEL: Record<AgentPresetGroup, string> = {
  inherit: "inherit",
  "built-in": "Built-in",
  repo: "Repo",
  custom: "Custom",
  none: "none",
};

/** A gig `source` as its display group: `shipped` → built-in, `user` → custom,
 *  anything else → repo. */
export function presetGroup(source: string): Exclude<AgentPresetGroup, "inherit" | "none"> {
  switch (source) {
    case "shipped":
      return "built-in";
    case "user":
      return "custom";
    default:
      return "repo";
  }
}

/** The kind's lowercase word as the Settings badges and aria-labels spell it. */
export function presetKindWord(source: string): string {
  return AGENT_PRESET_GROUP_LABEL[presetGroup(source)].toLowerCase();
}

const MACHINE_LIST_TTL_MS = 30_000;

let machineInfo: { at: number; promise: Promise<MachineAgentPresetInfo> } | null = null;

/** The machine-wide presets and default from one `GET /api/gig/presets` read. */
export function loadMachineAgentPresetInfo(): Promise<MachineAgentPresetInfo> {
  const now = Date.now();
  if (machineInfo && now - machineInfo.at < MACHINE_LIST_TTL_MS) return machineInfo.promise;
  const promise = getGigPresets()
    .then((doc): MachineAgentPresetInfo => {
      if (!doc.installed) return {};
      return {
        presets: doc.presets.map((p) => ({
          name: p.name,
          description: p.description,
          source: p.source,
          ...(p.session ? { session: p.session } : {}),
        })),
        clis: doc.clis,
        machineDefault: doc.machine_default.length > 0 ? doc.machine_default : undefined,
      };
    })
    .catch((): MachineAgentPresetInfo => ({}));
  machineInfo = { at: now, promise };
  return promise;
}

/** Forget the cached machine-wide read. */
export function invalidateMachineAgentPresets(): void {
  machineInfo = null;
}

/** The machine-wide agent presets (`GET /api/gig/presets`). */
export async function loadMachineAgentPresets(): Promise<FabAgentPreset[] | undefined> {
  return (await loadMachineAgentPresetInfo()).presets;
}

const repoLists = new Map<string, FabAgentPreset[]>();

const repoKey = (server: string, session: string) => `${server}/${session}`;

export function recallRepoAgentPresets(server: string, session: string): FabAgentPreset[] | undefined {
  return repoLists.get(repoKey(server, session));
}

/** Test seam: forget every cached list. */
export function resetAgentPresetCache(): void {
  machineInfo = null;
  repoLists.clear();
}
