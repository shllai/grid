/**
 * Pure capability and media-path helpers for the surface/lens model.
 */

export type ViewName = "tty" | "web" | "code" | "gui";

export type GuiHost = { enabled: boolean } | null | undefined;

export function hasGui(host: GuiHost): boolean {
  return host?.enabled === true;
}

export type ViewWindow = {
  layout?: string;
  webTabs?: string[];
  webPaths?: string[];
  webActive?: number;
  codeRoot?: string;
  gitRoot?: string;
};

export function alignedWebPaths(
  tabs: readonly string[],
  paths: string[] | undefined,
): string[] | undefined {
  return paths && paths.length === tabs.length ? paths : undefined;
}

export function hasWebUrl(win: ViewWindow | null | undefined): boolean {
  return (win?.webTabs?.length ?? 0) > 0;
}

export function hasCode(win: ViewWindow | null | undefined): boolean {
  return ((win?.codeRoot || win?.gitRoot) ?? "").length > 0;
}
