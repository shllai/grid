import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { LinearAccountMetadata, LinearAuthStatus } from "@/api/client";
import { LinearAuthSettingsCard, type LinearAuthRegistry } from "./settings-linear-auth";

const apiMocks = vi.hoisted(() => ({
  getLinearAuthStatus: vi.fn(),
  saveLinearAPIKey: vi.fn(),
  startLinearOAuth: vi.fn(),
  completeLinearOAuth: vi.fn(),
  removeLinearAccount: vi.fn(),
}));

vi.mock("@/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/client")>()),
  getLinearAuthStatus: apiMocks.getLinearAuthStatus,
  saveLinearAPIKey: apiMocks.saveLinearAPIKey,
  startLinearOAuth: apiMocks.startLinearOAuth,
  completeLinearOAuth: apiMocks.completeLinearOAuth,
  removeLinearAccount: apiMocks.removeLinearAccount,
}));

vi.mock("@/contexts/session-context", () => ({
  usePlansGen: () => 0,
}));

function makeRegistry(
  initial: Record<string, unknown> = {},
  commitImpl?: (key: string, value: string | boolean | null) => Promise<void>,
): LinearAuthRegistry & { commits: [string, unknown][] } {
  const values: Record<string, unknown> = {
    "linear.oauth_client_id": "",
    ...initial,
  };
  const commits: [string, unknown][] = [];
  return {
    commits,
    settingValue: (key) => values[key] ?? null,
    commitSetting: vi.fn(async (key, value) => {
      commits.push([key, value]);
      if (commitImpl) await commitImpl(key, value);
      values[key] = value;
    }),
  };
}

function makeStatus(overrides: Partial<LinearAuthStatus> = {}): LinearAuthStatus {
  return {
    configured: false,
    env_override: false,
    oauth_client_id_configured: false,
    accounts: [],
    ...overrides,
  };
}

function makeAccount(overrides: Partial<LinearAccountMetadata> = {}): LinearAccountMetadata {
  return {
    org_id: "org-1",
    org_slug: "shllai",
    org_name: "shll.ai",
    viewer_email: "dev@shll.ai",
    auth_kind: "oauth",
    source: "accounts",
    removable: true,
    ...overrides,
  };
}

describe("LinearAuthSettingsCard", () => {
  const openSpy = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();
    vi.spyOn(window, "open").mockImplementation(openSpy);
    apiMocks.getLinearAuthStatus.mockResolvedValue(makeStatus());
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders connected accounts with org name/slug, email, auth badges (OAuth / API key / env), OAuth expiry, and rate-limit headroom", async () => {
    const futureExpiry = new Date(Date.now() + 6 * 3_600_000).toISOString();
    const futureReset = new Date(Date.now() + 25 * 60_000).toISOString();
    apiMocks.getLinearAuthStatus.mockResolvedValue(
      makeStatus({
        configured: true,
        env_override: true,
        oauth_client_id_configured: true,
        accounts: [
          makeAccount({
            org_slug: "shllai",
            org_name: "shll.ai",
            viewer_email: "alice@shll.ai",
            auth_kind: "oauth",
            source: "accounts",
            removable: true,
            expires_at: futureExpiry,
            has_refresh_token: true,
            rate_limit: {
              limit: 1500,
              remaining: 1420,
              has_quota: true,
              reset_at: futureReset,
            },
          }),
          makeAccount({
            org_slug: "acme",
            org_name: "Acme Corp",
            viewer_email: "ops@acme.com",
            auth_kind: "api_key",
            source: "accounts",
            removable: true,
            rate_limit: {
              limit: 1500,
              remaining: 120,
              has_quota: true,
              reset_at: futureReset,
            },
          }),
          makeAccount({
            org_slug: "env",
            org_name: "",
            viewer_email: "",
            auth_kind: "api_key",
            source: "env",
            removable: false,
          }),
        ],
      }),
    );

    render(<LinearAuthSettingsCard registry={makeRegistry()} />);

    expect(await screen.findByTestId("linear-account-row-shllai")).toBeInTheDocument();
    expect(screen.getByTestId("linear-auth-count")).toHaveTextContent("3 connected");

    const shllRow = screen.getByTestId("linear-account-row-shllai");
    expect(shllRow).toHaveTextContent("shll.ai");
    expect(shllRow).toHaveTextContent("shllai");
    expect(within(shllRow).getByTestId("linear-account-viewer-shllai")).toHaveTextContent("alice@shll.ai");
    expect(within(shllRow).getByTestId("linear-account-auth-badge-shllai")).toHaveTextContent("OAuth");
    expect(within(shllRow).getByTestId("linear-account-expiry-shllai")).toHaveTextContent(/Expires in \d+h · auto-refresh/);
    const shllRL = within(shllRow).getByTestId("linear-account-ratelimit-shllai");
    expect(shllRL).toHaveTextContent("1,420 / 1,500");
    expect(within(shllRL).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "1420");
    expect(within(shllRL).getByRole("progressbar")).toHaveAttribute("aria-valuemax", "1500");
    expect(within(shllRL).getByTestId("linear-account-ratelimit-reset-shllai")).toHaveTextContent(/Resets in \d+m/);

    const acmeRow = screen.getByTestId("linear-account-row-acme");
    expect(within(acmeRow).getByTestId("linear-account-auth-badge-acme")).toHaveTextContent("API key");
    expect(within(acmeRow).getByTestId("linear-account-ratelimit-acme")).toHaveTextContent("120 / 1,500");

    const envRow = screen.getByTestId("linear-account-row-env");
    expect(within(envRow).getByTestId("linear-account-auth-badge-env")).toHaveTextContent("env");
    expect(within(envRow).getByTestId("linear-account-readonly-env")).toHaveTextContent("LINEAR_API_KEY");
    expect(within(envRow).queryByTestId("linear-account-disconnect-env")).not.toBeInTheDocument();
  });

  it("shows inline Client ID guidance when unset, initiates OAuth connect, and completes via paste-callback fallback", async () => {
    const registry = makeRegistry({ "linear.oauth_client_id": "" });
    apiMocks.startLinearOAuth.mockResolvedValue({
      authorize_url: "https://linear.app/oauth/authorize?client_id=lin_client_123&state=st_abc",
      state: "st_abc",
      redirect_uri: "http://127.0.0.1:6123/api/linear/auth/oauth/callback",
      expires_at: new Date(Date.now() + 600_000).toISOString(),
    });
    apiMocks.completeLinearOAuth.mockResolvedValue(
      makeAccount({ org_slug: "shllai", org_name: "shll.ai", auth_kind: "oauth" }),
    );

    render(<LinearAuthSettingsCard registry={registry} />);
    await screen.findByTestId("linear-accounts-empty");

    // Guidance + inline Client ID field appear because oauth_client_id_configured is false.
    expect(screen.getByTestId("linear-oauth-client-id-guidance")).toBeInTheDocument();
    const clientInput = screen.getByTestId("linear-oauth-client-id-input");
    fireEvent.change(clientInput, { target: { value: "lin_client_123" } });

    fireEvent.click(screen.getByTestId("linear-oauth-connect-btn"));

    await waitFor(() =>
      expect(apiMocks.startLinearOAuth).toHaveBeenCalledWith({
        client_id: "lin_client_123",
        popup: true,
      }),
    );
    expect(registry.commits).toContainEqual(["linear.oauth_client_id", "lin_client_123"]);
    expect(openSpy).toHaveBeenCalledWith(
      "https://linear.app/oauth/authorize?client_id=lin_client_123&state=st_abc",
      "grid-linear-oauth",
      expect.stringContaining("popup"),
    );

    // Pending panel with direct link + paste-callback fallback appears.
    const pending = await screen.findByTestId("linear-oauth-pending");
    expect(within(pending).getByTestId("linear-oauth-authorize-link")).toHaveAttribute(
      "href",
      "https://linear.app/oauth/authorize?client_id=lin_client_123&state=st_abc",
    );

    const callbackInput = screen.getByTestId("linear-oauth-callback-input");
    fireEvent.change(callbackInput, {
      target: { value: "http://127.0.0.1:6123/api/linear/auth/oauth/callback?code=code_99&state=st_abc" },
    });
    apiMocks.getLinearAuthStatus.mockResolvedValueOnce(
      makeStatus({
        configured: true,
        oauth_client_id_configured: true,
        accounts: [makeAccount({ org_slug: "shllai", org_name: "shll.ai", auth_kind: "oauth" })],
      }),
    );
    fireEvent.click(screen.getByTestId("linear-oauth-complete-btn"));

    await waitFor(() =>
      expect(apiMocks.completeLinearOAuth).toHaveBeenCalledWith({
        callback_url: "http://127.0.0.1:6123/api/linear/auth/oauth/callback?code=code_99&state=st_abc",
        state: "st_abc",
      }),
    );
    await waitFor(() => expect(screen.queryByTestId("linear-oauth-pending")).not.toBeInTheDocument());
    expect(await screen.findByTestId("linear-account-row-shllai")).toBeInTheDocument();
  });

  it("completes OAuth automatically when the popup posts a same-origin completion message", async () => {
    apiMocks.getLinearAuthStatus.mockResolvedValueOnce(
      makeStatus({ oauth_client_id_configured: true }),
    );
    apiMocks.startLinearOAuth.mockResolvedValue({
      authorize_url: "https://linear.app/oauth/authorize?state=st_popup",
      state: "st_popup",
      redirect_uri: "http://127.0.0.1:6123/api/linear/auth/oauth/callback",
      expires_at: new Date(Date.now() + 600_000).toISOString(),
    });

    render(<LinearAuthSettingsCard registry={makeRegistry()} />);
    await waitFor(() => expect(screen.queryByTestId("linear-oauth-client-id-guidance")).not.toBeInTheDocument());

    fireEvent.click(screen.getByTestId("linear-oauth-connect-btn"));
    await screen.findByTestId("linear-oauth-pending");

    apiMocks.getLinearAuthStatus.mockResolvedValueOnce(
      makeStatus({
        configured: true,
        oauth_client_id_configured: true,
        accounts: [makeAccount({ org_slug: "shllai", org_name: "shll.ai" })],
      }),
    );

    // Cross-origin message must be ignored.
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "https://evil.example",
          data: { type: "hexokit:linear-oauth", ok: true, org_slug: "evil" },
        }),
      );
    });
    expect(screen.getByTestId("linear-oauth-pending")).toBeInTheDocument();

    // Same-origin success closes pending panel and refreshes status.
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: { type: "hexokit:linear-oauth", ok: true, org_slug: "shllai", org_name: "shll.ai" },
        }),
      );
    });

    await waitFor(() => expect(screen.queryByTestId("linear-oauth-pending")).not.toBeInTheDocument());
    expect(await screen.findByTestId("linear-account-row-shllai")).toBeInTheDocument();
  });

  it("saves a write-only Personal API key, clears the password input immediately, and never displays the secret", async () => {
    const secret = "lin_api_super_secret_token_987654321";
    apiMocks.saveLinearAPIKey.mockResolvedValue(
      makeAccount({ org_slug: "acme", org_name: "Acme Corp", auth_kind: "api_key", viewer_email: "dev@acme.com" }),
    );

    render(<LinearAuthSettingsCard registry={makeRegistry()} />);
    await screen.findByTestId("linear-accounts-empty");

    // Collapsible API key section starts collapsed.
    expect(screen.queryByTestId("linear-api-key-form")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("linear-api-key-toggle"));

    const input = screen.getByTestId("linear-api-key-input");
    expect(input).toHaveAttribute("type", "password");
    fireEvent.change(input, { target: { value: secret } });

    apiMocks.getLinearAuthStatus.mockResolvedValueOnce(
      makeStatus({
        configured: true,
        accounts: [
          makeAccount({
            org_slug: "acme",
            org_name: "Acme Corp",
            auth_kind: "api_key",
            viewer_email: "dev@acme.com",
          }),
        ],
      }),
    );

    fireEvent.click(screen.getByTestId("linear-api-key-submit"));

    await waitFor(() => expect(apiMocks.saveLinearAPIKey).toHaveBeenCalledWith(secret));
    await waitFor(() => expect(input).toHaveValue(""));
    expect(await screen.findByTestId("linear-account-row-acme")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(secret);
  });

  it("requires inline confirmation before disconnecting an account", async () => {
    const shll = makeAccount({ org_slug: "shllai", org_name: "shll.ai" });
    const acme = makeAccount({ org_slug: "acme", org_name: "Acme Corp", auth_kind: "api_key" });
    apiMocks.getLinearAuthStatus.mockResolvedValue(
      makeStatus({ configured: true, accounts: [shll, acme] }),
    );
    apiMocks.removeLinearAccount.mockResolvedValue(
      makeStatus({ configured: true, accounts: [shll] }),
    );

    render(<LinearAuthSettingsCard registry={makeRegistry()} />);
    await screen.findByTestId("linear-account-row-acme");

    // Click Disconnect -> shows inline confirm, does NOT call remove yet.
    fireEvent.click(screen.getByTestId("linear-account-disconnect-acme"));
    expect(apiMocks.removeLinearAccount).not.toHaveBeenCalled();
    expect(screen.getByTestId("linear-account-confirm-box-acme")).toBeInTheDocument();

    // Cancel dismisses confirmation cleanly.
    fireEvent.click(screen.getByTestId("linear-account-cancel-disconnect-acme"));
    expect(screen.queryByTestId("linear-account-confirm-box-acme")).not.toBeInTheDocument();
    expect(apiMocks.removeLinearAccount).not.toHaveBeenCalled();

    // Confirm calls removeLinearAccount and updates the rendered list.
    fireEvent.click(screen.getByTestId("linear-account-disconnect-acme"));
    fireEvent.click(screen.getByTestId("linear-account-confirm-disconnect-acme"));

    await waitFor(() => expect(apiMocks.removeLinearAccount).toHaveBeenCalledWith("acme"));
    await waitFor(() => expect(screen.queryByTestId("linear-account-row-acme")).not.toBeInTheDocument());
    expect(screen.getByTestId("linear-account-row-shllai")).toBeInTheDocument();
    expect(screen.getByTestId("linear-auth-count")).toHaveTextContent("1 connected");
  });
});
