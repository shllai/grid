import { getActiveHostConnection } from "./host-connection";

/** The daemon route the MCP streamable-HTTP transport is mounted at — mirrors
 *  `HTTPRoutePath` in `app/backend/internal/mcp/http.go`. */
export const MCP_ROUTE_PATH = "/mcp";

/**
 * The MCP endpoint as THIS browser or bundled shell reaches the daemon.
 */
export function mcpEndpointUrl(): string {
  const conn = getActiveHostConnection();
  const origin =
    conn.mode === "bundled" && conn.origin
      ? conn.origin
      : typeof window !== "undefined"
        ? window.location.origin
        : "";
  return `${origin}${MCP_ROUTE_PATH}`;
}
