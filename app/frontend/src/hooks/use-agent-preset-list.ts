import { useEffect, useState } from "react";
import type { FabAgentPreset } from "@/api/client";
import { loadMachineAgentPresets } from "@/lib/agent-presets";

/** The machine-wide preset list a card judges a stored name against. Undefined
 *  while loading or when gig is missing or cannot list. Mount it only where a
 *  name is actually shown — it triggers the (cached) read; `enabled` false skips
 *  the read for a caller that has nothing to show. */
export function useAgentPresetList(_server?: string, _session?: string, enabled = true): FabAgentPreset[] | undefined {
  const [machine, setMachine] = useState<FabAgentPreset[] | undefined>(undefined);
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    void loadMachineAgentPresets().then((list) => {
      if (!cancelled) setMachine(list);
    });
    return () => {
      cancelled = true;
    };
  }, [enabled]);
  return machine;
}
