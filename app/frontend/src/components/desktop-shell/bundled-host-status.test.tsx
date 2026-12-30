import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { BundledHostStatus } from "./bundled-host-status";
import { resetActiveHostConnectionForTest, type HostConnection } from "@/lib/host-connection";

afterEach(() => {
  delete window.gridShell;
  resetActiveHostConnectionForTest();
  vi.restoreAllMocks();
});

function makeConn(overrides: Partial<HostConnection>): HostConnection {
  return {
    hostId: "h1",
    name: "host-a",
    origin: "http://127.0.0.1:21001",
    wsOrigin: "ws://127.0.0.1:21001",
    mode: "bundled",
    negotiatedApiVersion: null,
    health: null,
    status: "offline",
    error: null,
    errorCode: null,
    ...overrides,
  };
}

describe("BundledHostStatus", () => {
  it("renders offline state cleanly with saved hosts and inline add form", async () => {
    window.gridShell = {
      version: "1.0.0",
      platform: "linux",
      hosts: {
        list: async () => ({
          ok: true,
          hosts: [{ id: "h1", name: "host-a", url: "http://127.0.0.1:21001", active: false }],
        }),
        add: async () => ({ ok: true }),
        remove: async () => ({ ok: true }),
        switch: async () => ({ ok: true }),
        probe: async () => ({ ok: true }),
        check: async () => ({ ok: true, results: {} }),
      },
      servers: {
        list: async () => ({ ok: true, servers: [] }),
        switch: async () => ({ ok: true }),
        addDirect: async () => ({ ok: true }),
      },
    };

    render(
      <BundledHostStatus
        hostConn={makeConn({ hostId: null, name: null, origin: "", wsOrigin: "", status: "offline" })}
      />,
    );

    expect(screen.getByTestId("bundled-offline-title")).toHaveTextContent(
      "Offline — No Grid Host Connected",
    );
    await waitFor(() => {
      expect(screen.getByTestId("bundled-connect-host-h1")).toBeInTheDocument();
    });
    expect(screen.getByTestId("bundled-offline-add-host-form")).toBeInTheDocument();
  });

  it("renders fail-closed cert_error and version_incompatible diagnostics with no bypass toggle", () => {
    const { rerender } = render(
      <BundledHostStatus
        hostConn={makeConn({
          origin: "https://127.0.0.1:29999",
          status: "cert_error",
          error: "self-signed certificate",
          errorCode: "ERR_CERT_AUTHORITY_INVALID",
        })}
      />,
    );

    expect(screen.getByTestId("bundled-cert-error-title")).toHaveTextContent("TLS Certificate Error");
    expect(screen.getByTestId("bundled-host-status-code")).toHaveTextContent("ERR_CERT_AUTHORITY_INVALID");
    expect(screen.queryByText(/bypass/i)).not.toHaveTextContent(/allow|ignore|trust anyway/i);

    rerender(
      <BundledHostStatus
        hostConn={makeConn({
          status: "version_incompatible",
          error: "Incompatible API version: client supports 1..1, server supports 99..99",
          errorCode: "incompatible_api_version",
        })}
      />,
    );
    expect(screen.getByTestId("bundled-version-error-title")).toHaveTextContent(
      "Incompatible Server Version",
    );
    expect(screen.getByTestId("bundled-host-status-code")).toHaveTextContent("incompatible_api_version");
  });
});
