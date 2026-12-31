/**
 * Pure palette builders for Tab link copy actions and Paste-to-Jump
 * (`Jump to <host> › <server> › @N`). Zero React or DOM dependencies.
 */
import type { PaletteAction } from "@/components/command-palette";
import {
  buildCanonicalTabUrl,
  buildShortTabAddr,
  normalizeTabOrigin,
  parseTabRef,
  tabRefFragment,
  tabRoutePath,
} from "@/lib/tab-ref";
import { isValidTabId, parseCanonicalTabUrl } from "@/types/grid-v2";
import type { ProjectSession } from "@/types";

export interface TabLinkPaletteInput {
  canonicalUrl: string | null;
  windowOrigin: string;
  shortHostName: string;
  server: string;
  windowId: string;
  onCopy: (value: string, kind: "canonical" | "short") => void;
}

/**
 * Register `Tab: Copy Tab Link` and `Tab: Copy Short Address` when on
 * an active terminal route. Neither action carries a default keyboard chord so
 * terminal copy bindings never collide.
 */
export function buildTabLinkActions(input: TabLinkPaletteInput): PaletteAction[] {
  const actions: PaletteAction[] = [];
  const canonical = buildCanonicalTabUrl({
    canonicalUrl: input.canonicalUrl,
    windowOrigin: input.windowOrigin,
    server: input.server,
    windowId: input.windowId,
  });
  if (canonical) {
    actions.push({
      id: "tab-copy-canonical-link",
      label: "Tab: Copy Tab Link",
      description: canonical,
      onSelect: () => input.onCopy(canonical, "canonical"),
    });
  }
  const shortAddr = buildShortTabAddr({
    hostName: input.shortHostName,
    server: input.server,
    windowId: input.windowId,
  });
  if (shortAddr) {
    actions.push({
      id: "tab-copy-short-address",
      label: "Tab: Copy Short Address",
      description: shortAddr,
      onSelect: () => input.onCopy(shortAddr, "short"),
    });
  }
  return actions;
}

/**
 * Resolve an ordered list of composite `"<server>:<@N>"` tab keys into unique
 * canonical tab URLs. Shared by sidebar multi-select Copy links, Selection
 * palette copy, and multi-tab Drag-to-Compose so URL formatting never drifts.
 */
export function buildCanonicalTabLinksForKeys(
  keys: Iterable<string>,
  opts: { canonicalUrl: string | null; windowOrigin: string },
): string[] {
  const urls: string[] = [];
  const seen = new Set<string>();
  for (const key of keys) {
    const colon = key.indexOf(":");
    if (colon <= 0) continue;
    const server = key.slice(0, colon);
    const windowId = key.slice(colon + 1);
    const url = buildCanonicalTabUrl({
      canonicalUrl: opts.canonicalUrl,
      windowOrigin: opts.windowOrigin,
      server,
      windowId,
    });
    if (url && !seen.has(url)) {
      seen.add(url);
      urls.push(url);
    }
  }
  return urls;
}

export interface PasteJumpHost {
  id: string;
  name: string;
  url: string;
  canonicalUrl?: string;
  machine?: string;
  current?: boolean;
  active?: boolean;
}

export interface ResolvePasteJumpInput {
  query: string;
  selfOrigins: Array<string | null | undefined>;
  selfNames: Array<string | null | undefined>;
  sessionsByServer: Map<string, ProjectSession[]>;
  inShell: boolean;
  remoteHosts: PasteJumpHost[];
  onNavigateLocal: (server: string, windowId: string, fragment?: string) => void;
  onNavigateCanonicalTab?: (tabId: string) => void;
  onNavigateShellHost: (hostId: string, path: string) => void;
  onOpenExternal: (url: string) => void;
}

function originHostname(origin: string | null | undefined): string {
  if (!origin) return "";
  const norm = normalizeTabOrigin(origin);
  if (!norm) return "";
  try {
    return new URL(norm).hostname.replace(/^\[|\]$/g, "").toLowerCase();
  } catch {
    return "";
  }
}

function resolveLocalPaneWindowId(
  sessionsByServer: Map<string, ProjectSession[]>,
  server: string,
  paneId: string,
): string | null {
  const sessions = sessionsByServer.get(server);
  if (!sessions) return null;
  for (const session of sessions) {
    for (const win of session.windows) {
      if (win.panes?.some((p) => p.paneId === paneId)) {
        return win.windowId;
      }
    }
  }
  return null;
}

function hostMatchesOrigin(host: PasteJumpHost, origin: string): boolean {
  const hostUrl = normalizeTabOrigin(host.url);
  if (hostUrl && hostUrl === origin) return true;
  const hostCanon = host.canonicalUrl ? normalizeTabOrigin(host.canonicalUrl) : null;
  return hostCanon === origin;
}

function hostMatchesAlias(host: PasteJumpHost, aliasLower: string): boolean {
  if (host.name.trim().toLowerCase() === aliasLower) return true;
  if (host.machine && host.machine.trim().toLowerCase() === aliasLower) return true;
  if (originHostname(host.url) === aliasLower) return true;
  if (originHostname(host.canonicalUrl) === aliasLower) return true;
  return false;
}

/**
 * Resolve a pasted canonical tab URL (`https://.../{server}/{N}`) or slash
 * shorthand (`[host/]{server}/(@N|%N)`) into a top-ranked synthetic palette
 * action. Bare `@N`/`%N` queries return `null` so ordinary filtering stays intact.
 */
export function resolvePasteJumpAction(input: ResolvePasteJumpInput): PaletteAction | null {
  const trimmed = input.query.trim();
  if (trimmed === "") return null;

  const selfOriginSet = new Set<string>();
  const selfNameSet = new Set<string>();

  for (const rawOrigin of input.selfOrigins) {
    if (!rawOrigin) continue;
    const norm = normalizeTabOrigin(rawOrigin);
    if (norm) {
      selfOriginSet.add(norm);
      const hn = originHostname(norm);
      if (hn) selfNameSet.add(hn);
    }
  }
  for (const rawName of input.selfNames) {
    const t = rawName?.trim().toLowerCase();
    if (t) selfNameSet.add(t);
  }

  const currentHost =
    input.remoteHosts.find((h) => h.current === true) ??
    (input.inShell ? input.remoteHosts.find((h) => h.active === true) : undefined);
  if (currentHost) {
    const curUrl = normalizeTabOrigin(currentHost.url);
    if (curUrl) {
      selfOriginSet.add(curUrl);
      const hn = originHostname(curUrl);
      if (hn) selfNameSet.add(hn);
    }
    const curCanon = currentHost.canonicalUrl ? normalizeTabOrigin(currentHost.canonicalUrl) : null;
    if (curCanon) {
      selfOriginSet.add(curCanon);
      const hn = originHostname(curCanon);
      if (hn) selfNameSet.add(hn);
    }
    if (currentHost.name.trim()) selfNameSet.add(currentHost.name.trim().toLowerCase());
    if (currentHost.machine?.trim()) selfNameSet.add(currentHost.machine.trim().toLowerCase());
  }

  // Canonical Grid Pages Tab URL: https://<fqdn>[:port]/tab_<12>
  // Never infer host from active host; match registered origins strictly.
  const canonicalV2 = parseCanonicalTabUrl(trimmed);
  if (canonicalV2) {
    const path = `/${canonicalV2.tab_id}`;
    if (selfOriginSet.has(canonicalV2.origin)) {
      const matchedSelf = input.remoteHosts.find((h) => hostMatchesOrigin(h, canonicalV2.origin));
      const primarySelfName = input.selfNames.map((n) => n?.trim()).find((n): n is string => Boolean(n));
      const hostLabel = matchedSelf?.name || primarySelfName || originHostname(canonicalV2.origin);
      return {
        id: "paste-jump",
        label: `Jump to ${hostLabel} › ${canonicalV2.tab_id}`,
        description: path,
        onSelect: () => {
          if (input.onNavigateCanonicalTab) {
            input.onNavigateCanonicalTab(canonicalV2.tab_id);
          } else {
            input.onNavigateLocal("", canonicalV2.tab_id);
          }
        },
      };
    }
    const matchedRemote = input.remoteHosts.find(
      (h) => h !== currentHost && hostMatchesOrigin(h, canonicalV2.origin),
    );
    if (matchedRemote) {
      return {
        id: "paste-jump",
        label: `Jump to ${matchedRemote.name} › ${canonicalV2.tab_id}`,
        description: input.inShell ? path : trimmed,
        onSelect: () => {
          if (input.inShell) {
            input.onNavigateShellHost(matchedRemote.id, path);
          } else {
            input.onOpenExternal(trimmed);
          }
        },
      };
    }
    return {
      id: "paste-jump",
      label: `Jump to ${canonicalV2.origin} › ${canonicalV2.tab_id}`,
      description: `Unregistered Grid host origin: ${canonicalV2.origin} — add host in Settings → Hosts`,
      disabled: true,
      onSelect: () => {},
    };
  }

  // Bare tab_<12> remains usable when an unambiguous active host context exists.
  if (isValidTabId(trimmed)) {
    const hasUnambiguousHost = selfOriginSet.size > 0 || currentHost !== undefined;
    if (!hasUnambiguousHost) {
      return {
        id: "paste-jump",
        label: `Jump to ${trimmed}`,
        description: "No active host context — select a host or paste full https://<fqdn>/tab_<12> URL",
        disabled: true,
        onSelect: () => {},
      };
    }
    return {
      id: "paste-jump",
      label: `Jump to ${trimmed}`,
      description: `/${trimmed}`,
      onSelect: () => {
        if (input.onNavigateCanonicalTab) {
          input.onNavigateCanonicalTab(trimmed);
        } else {
          input.onNavigateLocal("", trimmed);
        }
      },
    };
  }

  const ref = parseTabRef(trimmed);
  if (!ref || ref.kind === "bare" || ref.isGrid) return null;

  const fragment = tabRefFragment(ref);
  const targetLabel = ref.windowId
    ? ref.surface
      ? `${ref.windowId}#${fragment}`
      : ref.windowId
    : ref.paneId;

  const isSelf =
    ref.kind === "workspace-short"
      ? true
      : ref.kind === "url"
        ? selfOriginSet.has(ref.origin)
        : selfNameSet.has(ref.host.toLowerCase());

  if (isSelf) {
    const primarySelfName = input.selfNames
      .map((n) => n?.trim())
      .find((n): n is string => Boolean(n));
    const matchedSelfHost =
      ref.kind === "url"
        ? input.remoteHosts.find((h) => hostMatchesOrigin(h, ref.origin))
        : ref.kind === "host-short"
          ? input.remoteHosts.find((h) => hostMatchesAlias(h, ref.host.toLowerCase()))
          : undefined;
    const displaySelfHost =
      ref.kind === "url"
        ? matchedSelfHost?.name || primarySelfName || ref.host
        : matchedSelfHost?.name || ref.host;
    const label =
      ref.kind === "workspace-short"
        ? `Jump to ${ref.server} › ${targetLabel}`
        : `Jump to ${displaySelfHost} › ${ref.server} › ${targetLabel}`;

    const resolvedWindowId = ref.windowId
      ? ref.windowId
      : resolveLocalPaneWindowId(input.sessionsByServer, ref.server, ref.paneId);
    if (!resolvedWindowId) {
      return {
        id: "paste-jump",
        label,
        description: `Pane ${ref.paneId} not found in ${ref.server}`,
        disabled: true,
        onSelect: () => {},
      };
    }
    return {
      id: "paste-jump",
      label,
      description: tabRoutePath(ref.server, resolvedWindowId, fragment),
      onSelect: () =>
        fragment
          ? input.onNavigateLocal(ref.server, resolvedWindowId, fragment)
          : input.onNavigateLocal(ref.server, resolvedWindowId),
    };
  }

  const matchedRemote =
    ref.kind === "url"
      ? input.remoteHosts.find((h) => hostMatchesOrigin(h, ref.origin))
      : input.remoteHosts.find((h) => hostMatchesAlias(h, ref.host.toLowerCase()));

  const displayHost = matchedRemote?.name || ref.host;
  const label = `Jump to ${displayHost} › ${ref.server} › ${targetLabel}`;

  if (!matchedRemote) {
    if (ref.kind === "host-short") {
      return {
        id: "paste-jump",
        label,
        description: `Unknown host "${ref.host}" — add in Settings → Hosts`,
        disabled: true,
        onSelect: () => {},
      };
    }
    const externalUrl =
      buildCanonicalTabUrl({
        canonicalUrl: ref.origin,
        server: ref.server,
        windowId: ref.windowId,
        paneId: ref.paneId,
        surface: ref.surface,
        index: ref.index,
      }) ?? trimmed;
    return {
      id: "paste-jump",
      label,
      description: "External host — opens in browser",
      onSelect: () => input.onOpenExternal(externalUrl),
    };
  }

  if (!ref.windowId) {
    return {
      id: "paste-jump",
      label,
      description: "Pane target requires a window ID (@N) for remote jump",
      disabled: true,
      onSelect: () => {},
    };
  }

  const path = tabRoutePath(ref.server, ref.windowId, fragment);
  if (input.inShell) {
    return {
      id: "paste-jump",
      label,
      description: path,
      onSelect: () => input.onNavigateShellHost(matchedRemote.id, path),
    };
  }

  const targetUrl =
    buildCanonicalTabUrl({
      canonicalUrl: matchedRemote.canonicalUrl,
      windowOrigin: matchedRemote.url,
      server: ref.server,
      windowId: ref.windowId,
      paneId: ref.paneId,
      surface: ref.surface,
      index: ref.index,
    }) ?? "";
  if (!targetUrl) {
    return {
      id: "paste-jump",
      label,
      description: "Invalid host URL",
      disabled: true,
      onSelect: () => {},
    };
  }
  return {
    id: "paste-jump",
    label,
    description: targetUrl,
    onSelect: () => input.onOpenExternal(targetUrl),
  };
}
