import { describe, expect, it, vi } from "vitest";
import { buildRemoteActions } from "./remote";

describe("buildRemoteActions", () => {
  it("lists only Settings: Hosts when canonicalUrl is absent or empty", () => {
    const onOpenSettings = vi.fn();
    const onCopyCanonicalUrl = vi.fn();

    expect(buildRemoteActions({ canonicalUrl: null, onOpenSettings, onCopyCanonicalUrl }).map((a) => a.id)).toEqual([
      "settings-hosts",
    ]);
    expect(buildRemoteActions({ canonicalUrl: "   ", onOpenSettings, onCopyCanonicalUrl }).map((a) => a.id)).toEqual([
      "settings-hosts",
    ]);
  });

  it("lists Remote: Copy canonical URL when canonicalUrl is non-empty and passes the trimmed URL", () => {
    const onOpenSettings = vi.fn();
    const onCopyCanonicalUrl = vi.fn();

    const actions = buildRemoteActions({
      canonicalUrl: "https://hk-loom2.tail1234.ts.net",
      onOpenSettings,
      onCopyCanonicalUrl,
    });
    expect(actions.map((a) => ({ id: a.id, label: a.label }))).toEqual([
      { id: "settings-hosts", label: "Settings: Hosts" },
      { id: "remote-copy-canonical-url", label: "Remote: Copy canonical URL" },
    ]);

    actions[0].onSelect();
    expect(onOpenSettings).toHaveBeenCalledOnce();
    actions[1].onSelect();
    expect(onCopyCanonicalUrl).toHaveBeenCalledExactlyOnceWith("https://hk-loom2.tail1234.ts.net");
  });

  it("lists Host: Link new host and Host: Add existing host when callbacks are provided", () => {
    const onOpenSettings = vi.fn();
    const onLinkNewHost = vi.fn();
    const onAddExistingHost = vi.fn();
    const onCopyCanonicalUrl = vi.fn();

    const actions = buildRemoteActions({
      canonicalUrl: "https://grid-loom2.tail1234.ts.net",
      onOpenSettings,
      onLinkNewHost,
      onAddExistingHost,
      onCopyCanonicalUrl,
    });
    expect(actions.map((a) => ({ id: a.id, label: a.label }))).toEqual([
      { id: "settings-hosts", label: "Settings: Hosts" },
      { id: "host-link-new", label: "Host: Link new host" },
      { id: "host-add-existing", label: "Host: Add existing host" },
      { id: "remote-copy-canonical-url", label: "Remote: Copy canonical URL" },
    ]);

    actions[1].onSelect();
    expect(onLinkNewHost).toHaveBeenCalledOnce();
    actions[2].onSelect();
    expect(onAddExistingHost).toHaveBeenCalledOnce();
  });
});
