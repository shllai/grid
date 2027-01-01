/**
 * Pure builder for the command-palette Hosts settings, Link/Add host workflows,
 * and canonical URL actions (Constitution V). `Settings: Hosts` is always
 * listed; `Host: Link new host` and `Host: Add existing host` are listed when
 * their callbacks are provided; `Remote: Copy canonical URL` is listed only
 * when a non-empty canonical HTTPS URL is known.
 */
import type { PaletteAction } from "@/components/command-palette";

export type RemotePaletteInput = {
  canonicalUrl: string | null | undefined;
  onOpenSettings: () => void;
  onLinkNewHost?: () => void;
  onAddExistingHost?: () => void;
  onCopyCanonicalUrl: (url: string) => void;
};

export function buildRemoteActions(input: RemotePaletteInput): PaletteAction[] {
  const actions: PaletteAction[] = [
    {
      id: "settings-hosts",
      label: "Settings: Hosts",
      onSelect: input.onOpenSettings,
    },
  ];
  if (input.onLinkNewHost) {
    actions.push({
      id: "host-link-new",
      label: "Host: Link new host",
      description: "Generate one-command setup to link another machine",
      onSelect: input.onLinkNewHost,
    });
  }
  if (input.onAddExistingHost) {
    actions.push({
      id: "host-add-existing",
      label: "Host: Add existing host",
      description: "Connect by HTTPS address or bare Tailscale name",
      onSelect: input.onAddExistingHost,
    });
  }
  const url = typeof input.canonicalUrl === "string" ? input.canonicalUrl.trim() : "";
  if (url !== "") {
    actions.push({
      id: "remote-copy-canonical-url",
      label: "Remote: Copy canonical URL",
      description: "Copy address for this host",
      onSelect: () => input.onCopyCanonicalUrl(url),
    });
  }
  return actions;
}
