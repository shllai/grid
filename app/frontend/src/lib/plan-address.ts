/** `?plan=queue` opens the Clear Queue over whatever route is showing. */
export const PLAN_SEARCH_KEY = "plan";
export const PLAN_QUEUE = "queue";

/** Valid `/plan/$id` slug/id segment (`PlanPage` renders Not Found for anything else). */
export const PLAN_ID_PATTERN = /^[A-Za-z0-9-]{1,64}$/;

export function isValidPlanId(value: unknown): value is string {
  return typeof value === "string" && PLAN_ID_PATTERN.test(value);
}

export function validatePlanSearch(search: Record<string, unknown>): { plan?: typeof PLAN_QUEUE } {
  return search[PLAN_SEARCH_KEY] === PLAN_QUEUE ? { [PLAN_SEARCH_KEY]: PLAN_QUEUE } : {};
}

/** Canonical relative SPA path `/plan/<id>[?<query>][#<hash>]` for a plan route. */
export function planRoutePath(
  planId: string,
  search?: { settings?: string; plan?: typeof PLAN_QUEUE },
  hash?: string | null,
): string {
  const base = `/plan/${encodeURIComponent(planId)}`;
  const params = new URLSearchParams();
  if (search?.plan === PLAN_QUEUE) params.set(PLAN_SEARCH_KEY, PLAN_QUEUE);
  if (search?.settings !== undefined) params.set("settings", search.settings);
  const query = params.toString();
  const frag = hash?.trim().replace(/^#/, "") ?? "";
  return `${base}${query ? `?${query}` : ""}${frag ? `#${frag}` : ""}`;
}

export interface PlanTabAddressInput {
  server: string;
  window_id: string;
  workspace?: string;
  tab_id?: string;
  surface_id?: string;
  name?: string;
}

export type PlanTabNavigationTarget =
  | {
      to: "/workspace/$workspace/$tab";
      params: { workspace: string; tab: string };
      hash?: string;
      search: Record<string, never>;
    }
  | {
      to: "/workspace/$workspace";
      params: { workspace: string };
      search: Record<string, never>;
    };

export function isGridPlanTab(tab: PlanTabAddressInput): boolean {
  return Boolean(tab.tab_id && tab.tab_id.length > 0) || tab.window_id.startsWith("tab_");
}

export function resolvePlanTabNavigation(tab: PlanTabAddressInput): PlanTabNavigationTarget {
  const workspace = tab.workspace && tab.workspace.length > 0 ? tab.workspace : tab.server;
  if (isGridPlanTab(tab)) {
    const tabId = tab.tab_id && tab.tab_id.length > 0 ? tab.tab_id : tab.window_id;
    const nav: PlanTabNavigationTarget = {
      to: "/workspace/$workspace/$tab",
      params: { workspace, tab: tabId },
      search: {},
    };
    if (tab.surface_id && tab.surface_id.length > 0) {
      nav.hash = tab.surface_id;
    }
    return nav;
  }
  return {
    to: "/workspace/$workspace",
    params: { workspace },
    search: {},
  };
}

export function formatPlanTabLabel(tab: PlanTabAddressInput): string {
  if (isGridPlanTab(tab)) {
    if (tab.name && tab.name.trim().length > 0) {
      return tab.name.trim();
    }
    const tabId = tab.tab_id && tab.tab_id.length > 0 ? tab.tab_id : tab.window_id;
    if (tabId.startsWith("tab_") && tabId.length > 12) {
      return `${tabId.slice(0, 10)}…`;
    }
    return tabId;
  }
  return tab.window_id;
}
