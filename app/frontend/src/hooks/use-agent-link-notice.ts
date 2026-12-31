import { useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { resolveGridV2Target } from "@/api/grid-v2-client";
import type { PaletteAction } from "@/components/command-palette";
import { useToast } from "@/components/toast";
import { SessionContext, type OpenURLNotice } from "@/contexts/session-context";
import type { TopBarSlot } from "@/contexts/top-bar-slot-context";

function normalizeWindowId(segment: string): string {
  return segment.startsWith("@") ? segment : `@${segment}`;
}

export function useAgentLinkNotice(server?: string, window?: string, slot?: TopBarSlot): PaletteAction | null {
  const subscribe = useContext(SessionContext)?.subscribeOpenURL;
  const { addToast } = useToast();
  const navigate = useNavigate();
  const [lastLink, setLastLink] = useState<OpenURLNotice | null>(null);
  const slotRef = useRef(slot);
  slotRef.current = slot;

  const show = useCallback(
    (link: OpenURLNotice) => {
      const current = slotRef.current;
      if (current?.server === link.server) {
        current.onNavigate(link.windowId);
        return;
      }
      void resolveGridV2Target(link.windowId)
        .then((resolved) => {
          void navigate({
            to: "/workspace/$workspace/$tab",
            params: { workspace: resolved.host_id, tab: resolved.tab_id },
          });
        })
        .catch(() => {
          void navigate({
            to: "/workspace/$workspace",
            params: { workspace: link.server },
          });
        });
    },
    [navigate],
  );

  useEffect(
    () =>
      subscribe?.((link) => {
        setLastLink(link);
        const sameTab =
          link.server === server &&
          window !== undefined &&
          link.windowId === normalizeWindowId(window);
        if (sameTab && !link.fullUrl) return;
        const message = link.fullUrl
          ? `Web strip is full in ${link.tabName}. Agent link: ${link.fullUrl}`
          : `Agent opened ${link.host} in ${link.tabName}`;
        addToast(message, "info", { label: "Show", onSelect: () => show(link) });
      }),
    [addToast, server, show, subscribe, window],
  );

  return useMemo(
    () =>
      lastLink && {
        id: "show-last-agent-link",
        label: "Link: Show last agent link",
        onSelect: () => show(lastLink),
      },
    [lastLink, show],
  );
}
