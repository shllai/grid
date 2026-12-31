import { validateAppLayoutSearch } from "@/lib/settings-address";

/**
 * Pure search-param validation helpers for pure-Grid routes, kept
 * dependency-free so unit tests avoid importing the router / xterm tree.
 */
export type TerminalSearch = {
  pop?: string;
  tab?: "terminal" | "tasks" | "activity" | "cron";
  settings?: string;
};

export function validateTerminalSearch(
  search: Record<string, unknown>,
): TerminalSearch {
  const out: TerminalSearch = {};
  if (typeof search.pop === "string" && search.pop.length > 0) {
    out.pop = search.pop;
  }
  Object.assign(out, validateAppLayoutSearch(search));
  if (
    search.tab === "terminal" ||
    search.tab === "tasks" ||
    search.tab === "activity" ||
    search.tab === "cron"
  ) {
    out.tab = search.tab;
  } else if (search.tab === "log" || search.tab === "list") {
    out.tab = "cron";
  }
  return out;
}
