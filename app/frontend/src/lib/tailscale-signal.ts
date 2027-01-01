/** Embedded Tailscale (tsnet) lifecycle states, matching `tailnet.State`. */
export const TAILSCALE_STATES = [
  "off",
  "starting",
  "needs_login",
  "needs_approval",
  "tailnet_lock",
  "waiting_cert",
  "ready",
  "error",
] as const;
export type TailscaleState = (typeof TAILSCALE_STATES)[number];

/** Host-global `event: tailscale` / `/api/tailscale/*` wire snapshot mirroring `tailnet.Status`. */
export type TailscaleSignal = {
  state: TailscaleState;
  enabled: boolean;
  /** True when the embedded node can dial outbound to other tailnet hosts. */
  canReachHosts: boolean;
  /** True when the embedded node has an active HTTPS endpoint ready to receive callbacks/links. */
  canReceiveLinks: boolean;
  desiredHostname: string;
  assignedHostname: string;
  hostnameSuffixed: boolean;
  fqdn: string;
  url: string;
  authUrl: string;
  lockCommand: string;
  account: string;
  tailnet: string;
  allowTailnetMembers: boolean;
  tagged: boolean;
  canonicalUrl: string;
  error: string;
  hint: string;
  docsUrl: string;
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function asString(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function isTailscaleState(value: unknown): value is TailscaleState {
  return typeof value === "string" && TAILSCALE_STATES.some((state) => state === value);
}

/**
 * Field-by-field narrowing of `event: tailscale` / `/api/tailscale/*` payloads.
 * An unrecognized state narrows safely to `state: "off"` with empty/false defaults.
 */
export function narrowTailscaleSignal(data: unknown): TailscaleSignal {
  const d: Record<string, unknown> = isRecord(data) ? data : {};
  if (!isTailscaleState(d.state)) {
    return {
      state: "off",
      enabled: false,
      canReachHosts: false,
      canReceiveLinks: false,
      desiredHostname: "",
      assignedHostname: "",
      hostnameSuffixed: false,
      fqdn: "",
      url: "",
      authUrl: "",
      lockCommand: "",
      account: "",
      tailnet: "",
      allowTailnetMembers: false,
      tagged: false,
      canonicalUrl: "",
      error: "",
      hint: "",
      docsUrl: "",
    };
  }
  const canonicalUrl = asString(d.canonicalUrl);
  const canReachHosts =
    typeof d.canReachHosts === "boolean"
      ? d.canReachHosts
      : d.state === "ready" || d.state === "waiting_cert";
  const canReceiveLinks =
    typeof d.canReceiveLinks === "boolean"
      ? d.canReceiveLinks
      : d.state === "ready" && canonicalUrl !== "";
  return {
    state: d.state,
    enabled: d.enabled === true,
    canReachHosts,
    canReceiveLinks,
    desiredHostname: asString(d.desiredHostname),
    assignedHostname: asString(d.assignedHostname),
    hostnameSuffixed: d.hostnameSuffixed === true,
    fqdn: asString(d.fqdn),
    url: asString(d.url),
    authUrl: asString(d.authUrl),
    lockCommand: asString(d.lockCommand),
    account: asString(d.account),
    tailnet: asString(d.tailnet),
    allowTailnetMembers: d.allowTailnetMembers === true,
    tagged: d.tagged === true,
    canonicalUrl,
    error: asString(d.error),
    hint: asString(d.hint),
    docsUrl: asString(d.docsUrl),
  };
}
