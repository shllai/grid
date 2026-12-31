/**
 * Pure (electron-free) client API version negotiation and TLS certificate
 * failure classification helpers, aligned with `app/backend/api/version_guard.go`.
 */

export const GRID_CLIENT_API_CURRENT = 2;
export const GRID_CLIENT_API_MIN = 2;
export const GRID_CLIENT_API_MAX = 2;
export const GRID_API_VERSION_HEADER = "X-Grid-Api-Version";

export interface HealthApiVersion {
  current?: number;
  min?: number;
  max?: number;
  header?: string;
}

export type ApiCompatibilityResult =
  | { ok: true; negotiated: number }
  | { ok: false; negotiated: null; error: string };

/**
 * Negotiate client range `[clientMin, clientMax]` against a host's
 * `/api/health` `api` metadata. Matches `CheckAPIVersionCompatibility` in
 * `app/backend/api/version_guard.go`:
 * - Absent or `{ min: 0, max: 0 }` (pre-negotiation transition server):
 *   admits client version `1` iff `clientMin <= 1 <= clientMax`.
 * - Otherwise requires non-empty overlap `[clientMin, clientMax] ∩ [min, max]`.
 */
export function checkServerApiCompatibility(
  serverApi: HealthApiVersion | null | undefined,
  clientMin: number = GRID_CLIENT_API_MIN,
  clientMax: number = GRID_CLIENT_API_MAX,
): ApiCompatibilityResult {
  if (!Number.isInteger(clientMin) || !Number.isInteger(clientMax) || clientMin <= 0 || clientMax < clientMin) {
    return {
      ok: false,
      negotiated: null,
      error: `Invalid client API version range ${clientMin}..${clientMax}`,
    };
  }

  if (!serverApi || ((serverApi.min ?? 0) === 0 && (serverApi.max ?? 0) === 0)) {
    if (clientMin <= 1 && 1 <= clientMax) {
      return { ok: true, negotiated: 1 };
    }
    return {
      ok: false,
      negotiated: null,
      error: `Incompatible API version: client supports ${clientMin}..${clientMax}, legacy server assumes 1`,
    };
  }

  const sMin = serverApi.min;
  const sMax = serverApi.max;
  if (
    typeof sMin !== "number" ||
    typeof sMax !== "number" ||
    !Number.isInteger(sMin) ||
    !Number.isInteger(sMax) ||
    sMin <= 0 ||
    sMax < sMin
  ) {
    return {
      ok: false,
      negotiated: null,
      error: `Invalid server API version range ${String(sMin)}..${String(sMax)}`,
    };
  }

  if (clientMax < sMin || clientMin > sMax) {
    return {
      ok: false,
      negotiated: null,
      error: `Incompatible API version: client supports ${clientMin}..${clientMax}, server supports ${sMin}..${sMax}`,
    };
  }

  const overlapMin = Math.max(clientMin, sMin);
  const overlapMax = Math.min(clientMax, sMax);
  const preferred = serverApi.current;
  const negotiated =
    typeof preferred === "number" &&
    Number.isInteger(preferred) &&
    preferred >= overlapMin &&
    preferred <= overlapMax
      ? preferred
      : overlapMax;

  return { ok: true, negotiated };
}

export interface TlsCertClassification {
  isCertError: boolean;
  code: string | null;
  message: string;
}

const TLS_CERT_CODE_PATTERNS = [
  /^ERR_CERT_/i,
  /^CERT_/i,
  /^DEPTH_ZERO_SELF_SIGNED_CERT$/i,
  /^SELF_SIGNED_CERT_IN_CHAIN$/i,
  /^UNABLE_TO_VERIFY_LEAF_SIGNATURE$/i,
  /^UNABLE_TO_GET_ISSUER_CERT/i,
  /^ERR_TLS_CERT_ALTNAME_INVALID$/i,
  /^HOSTNAME_MISMATCH$/i,
] as const;

const TLS_CERT_MESSAGE_PATTERNS = [
  /ERR_CERT_[A-Z0-9_]+/i,
  /self[- ]signed certificate/i,
  /unable to verify the first certificate/i,
  /certificate has expired/i,
  /certificate is not yet valid/i,
  /hostname\/ip does not match certificate/i,
  /ERR_TLS_CERT_ALTNAME_INVALID/i,
  /unable to get local issuer certificate/i,
] as const;

function collectErrorSignals(err: unknown, depth = 0): { codes: string[]; messages: string[]; netCode?: number } {
  if (depth > 4 || err === null || err === undefined) {
    return { codes: [], messages: [] };
  }
  if (typeof err === "number" && Number.isInteger(err)) {
    return { codes: [], messages: [], netCode: err };
  }
  if (typeof err === "string") {
    return { codes: [], messages: [err] };
  }
  if (typeof err !== "object") {
    return { codes: [], messages: [] };
  }

  const codes: string[] = [];
  const messages: string[] = [];
  let netCode: number | undefined;

  if ("code" in err) {
    const c = (err as { code: unknown }).code;
    if (typeof c === "string" && c !== "") codes.push(c);
    else if (typeof c === "number" && Number.isInteger(c)) netCode = c;
  }
  if ("errorCode" in err) {
    const ec = (err as { errorCode: unknown }).errorCode;
    if (typeof ec === "number" && Number.isInteger(ec)) netCode = ec;
  }
  if ("message" in err && typeof (err as { message: unknown }).message === "string") {
    messages.push((err as { message: string }).message);
  }
  if ("errorDescription" in err && typeof (err as { errorDescription: unknown }).errorDescription === "string") {
    messages.push((err as { errorDescription: string }).errorDescription);
  }
  if ("cause" in err) {
    const nested = collectErrorSignals((err as { cause: unknown }).cause, depth + 1);
    codes.push(...nested.codes);
    messages.push(...nested.messages);
    if (netCode === undefined) netCode = nested.netCode;
  }
  return { codes, messages, netCode };
}

/**
 * Classify Chromium net errors (`-200..-299` / `ERR_CERT_*`) and Node/OpenSSL
 * TLS verification errors (`DEPTH_ZERO_SELF_SIGNED_CERT`, etc.). Always fail-closed.
 */
export function classifyTlsCertificateError(err: unknown): TlsCertClassification {
  const { codes, messages, netCode } = collectErrorSignals(err);
  const firstMessage = messages.find((m) => m.trim() !== "") ?? "TLS certificate verification failed";

  if (netCode !== undefined && netCode <= -200 && netCode >= -299) {
    return {
      isCertError: true,
      code: codes[0] ?? `NET_${netCode}`,
      message: firstMessage,
    };
  }

  for (const code of codes) {
    if (TLS_CERT_CODE_PATTERNS.some((re) => re.test(code))) {
      return {
        isCertError: true,
        code,
        message: firstMessage,
      };
    }
  }

  for (const msg of messages) {
    if (TLS_CERT_MESSAGE_PATTERNS.some((re) => re.test(msg))) {
      const matched = msg.match(/ERR_CERT_[A-Z0-9_]+/i)?.[0] ?? codes[0] ?? "CERT_ERROR";
      return {
        isCertError: true,
        code: matched,
        message: firstMessage,
      };
    }
  }

  return { isCertError: false, code: codes[0] ?? null, message: firstMessage };
}
