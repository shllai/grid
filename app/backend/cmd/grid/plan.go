package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"grid/internal/gridclient"
	"grid/internal/linear"
	"grid/internal/mcp"
	"grid/internal/planmachine"
	"grid/internal/settings"
	"grid/internal/validate"

	"github.com/spf13/cobra"
)

// Package-level seams keep plan CLI unit tests isolated from real tmux servers,
// ~/.local/state, and the live Linear API.
var (
	planKeyPathFn                 = linear.DefaultKeyPath
	planOAuthPathFn               = linear.DefaultOAuthPath
	planEndpoint                  = linear.DefaultEndpoint
	planOAuthAuthorizeURL         = linear.DefaultOAuthAuthorizeURL
	planOAuthTokenURL             = linear.DefaultOAuthTokenURL
	planOpenBrowserFn             = openBrowserURL
	planOAuthClientIDSettingFn    = func() string { return settings.Load().LinearOAuthClientID }
	planOAuthRedirectURISettingFn = func() string { return settings.Load().LinearOAuthRedirectURI }
)

func openBrowserURL(ctx context.Context, rawURL string) error {
	openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(openCtx, "open", rawURL)
	default:
		cmd = exec.CommandContext(openCtx, "xdg-open", rawURL)
	}
	return cmd.Run()
}

func planAuthPaths() (keyPath, oauthPath string, err error) {
	keyPath, err = planKeyPathFn()
	if err != nil {
		return "", "", fmt.Errorf("resolve linear key path: %w", err)
	}
	oauthPath, err = planOAuthPathFn()
	if err != nil {
		return "", "", fmt.Errorf("resolve linear oauth path: %w", err)
	}
	return keyPath, oauthPath, nil
}

func planAccountsPath() (string, error) {
	// If planOAuthPathFn was overridden (such as in unit tests), keep
	// linear-accounts.json in the same directory so tests never touch the real
	// $XDG_STATE_HOME. In production, oauthPath's dir IS the resolved apphome
	// state directory.
	if oauthPath, err := planOAuthPathFn(); err == nil && oauthPath != "" {
		return filepath.Join(filepath.Dir(oauthPath), "linear-accounts.json"), nil
	}
	return linear.DefaultAccountsPath()
}

func planAccountStore() (*linear.AccountStore, error) {
	keyPath, oauthPath, err := planAuthPaths()
	if err != nil {
		return nil, err
	}
	accountsPath, err := planAccountsPath()
	if err != nil {
		return nil, fmt.Errorf("resolve linear accounts path: %w", err)
	}
	return linear.NewAccountStore(
		accountsPath,
		linear.WithLegacyPaths(keyPath, oauthPath),
		linear.WithAccountTokenURL(planOAuthTokenURL),
	), nil
}

func validateAccountFlag(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if msg := validate.ValidateOrgSlug(trimmed); msg != "" {
		return "", usageError(errors.New(msg))
	}
	return trimmed, nil
}

func resolveSinglePlanAccountClient(accountFlag string) (string, linear.RouterClient, error) {
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return "", nil, err
	}
	store, err := planAccountStore()
	if err != nil {
		return "", nil, err
	}
	router := linear.NewMultiHostCache(
		store,
		linear.WithRouterClientOptions(linear.WithEndpoint(planEndpoint)),
	)
	if acct != "" {
		c, cerr := router.ClientForAccount(acct)
		return acct, c, cerr
	}
	accounts, err := store.ResolveAccounts()
	if err != nil {
		return "", nil, err
	}
	switch len(accounts) {
	case 0:
		return "", nil, linear.ErrNoAPIKey
	case 1:
		key := accounts[0].Metadata.OrgSlug
		c, cerr := router.ClientForAccount(key)
		return key, c, cerr
	default:
		orgs := make([]string, 0, len(accounts))
		for _, a := range accounts {
			orgs = append(orgs, a.Metadata.OrgSlug)
		}
		sort.Strings(orgs)
		return "", nil, &linear.AmbiguousAccountError{Target: "account", Orgs: orgs}
	}
}

func planClientForAccount(accountFlag string) (linear.RouterClient, error) {
	_, c, err := resolveSinglePlanAccountClient(accountFlag)
	return c, err
}

func planAccountRouter() (*linear.MultiHostCache, error) {
	store, err := planAccountStore()
	if err != nil {
		return nil, err
	}
	return linear.NewMultiHostCache(
		store,
		linear.WithRouterClientOptions(linear.WithEndpoint(planEndpoint)),
	), nil
}

func planClientForProject(ctx context.Context, explicitOrg, rawRef string) (string, linear.ProjectRef, linear.RouterClient, error) {
	router, err := planAccountRouter()
	if err != nil {
		return "", linear.ProjectRef{}, nil, err
	}
	return router.ResolveProjectClient(ctx, explicitOrg, rawRef)
}

func resolveLinearOAuthClientID(flagVal string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv(linear.EnvOAuthClientID)); v != "" {
		return v
	}
	if v := strings.TrimSpace(planOAuthClientIDSettingFn()); v != "" {
		return v
	}
	return linear.DefaultOAuthClientID
}

func resolveLinearOAuthRedirectURI(flagVal string, port int) (redirectURI string, useLoopback bool, err error) {
	raw := strings.TrimSpace(flagVal)
	if raw == "" && port > 0 {
		return "", true, nil
	}
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(linear.EnvOAuthRedirectURI))
	}
	if raw == "" {
		raw = strings.TrimSpace(planOAuthRedirectURISettingFn())
	}
	if raw == "" {
		return linear.DefaultOAuthRedirectURI, false, nil
	}
	u, verr := linear.ValidateOAuthRedirectURI(raw)
	if verr != nil {
		return "", false, verr
	}
	normalized := u.String()
	return normalized, linear.IsLoopbackRedirectURI(normalized), nil
}

func resolvePlanWorkspaceWithClient(ctx context.Context, client *gridclient.Client, serverFlag, workspaceFlag, accountFlag string, preferBound bool) (string, error) {
	wsTrim := strings.TrimSpace(workspaceFlag)
	srvTrim := strings.TrimSpace(serverFlag)
	if wsTrim != "" && srvTrim != "" && wsTrim != srvTrim {
		return "", usageError(fmt.Errorf("--workspace %q and --server/-L %q disagree", wsTrim, srvTrim))
	}
	explicit := wsTrim
	if explicit == "" {
		explicit = srvTrim
	}

	wsRec, err := client.GetWorkspace(ctx)
	if err != nil {
		return "", err
	}
	if wsRec.Workspace == nil {
		return "", fmt.Errorf("host workspace unavailable on %s (%s)", client.Target().DisplayHost(), wsRec.StoreState)
	}
	hostID := wsRec.Workspace.HostID
	if explicit != "" && explicit != hostID && explicit != wsRec.Workspace.Name {
		return "", fmt.Errorf("resolve Grid workspace %q: host workspace on %s is %s", explicit, client.Target().DisplayHost(), hostID)
	}
	return hostID, nil
}

func resolvePlanTargetWithClient(cmd *cobra.Command, argRef, serverFlag, workspaceFlag, accountFlag string, preferBound bool) (*gridclient.Client, string, string, error) {
	client, err := resolveGridClient(cmd)
	if err != nil {
		return nil, "", "", err
	}
	ctx := cmdContext(cmd)
	if parsed := linear.ParseProjectRef(argRef); parsed.SlugID != "" {
		qualified := linear.FormatBindingRef(parsed.OrgSlug, parsed.SlugID)
		ws, werr := resolvePlanWorkspaceWithClient(ctx, client, serverFlag, workspaceFlag, accountFlag, preferBound)
		if werr != nil {
			if strings.TrimSpace(workspaceFlag) != "" || strings.TrimSpace(serverFlag) != "" {
				return nil, "", "", werr
			}
			return client, qualified, "", nil
		}
		return client, qualified, ws, nil
	}
	ws, err := resolvePlanWorkspaceWithClient(ctx, client, serverFlag, workspaceFlag, accountFlag, preferBound)
	if err != nil {
		return nil, "", "", err
	}
	plansResp, err := client.ListPlans(ctx, false, accountFlag)
	if err != nil {
		return nil, "", ws, err
	}
	for _, row := range plansResp.Plans {
		for _, bws := range row.Workspaces {
			if bws == ws {
				return client, linear.FormatBindingRef(row.OrgSlug, row.SlugID), ws, nil
			}
		}
	}
	return nil, "", ws, fmt.Errorf("no project specified and workspace %q has no bound plan (pass <project-id> or run `grid plan bind <project-id>`)", ws)
}

func readTextOrStdin(cmd *cobra.Command, raw string) (string, error) {
	if raw != "-" {
		return raw, nil
	}
	b, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

func newPlanCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Inspect and manage Linear-backed Plan Machine graphs",
	}
	cmd.AddCommand(newPlanAuthCmd())
	cmd.AddCommand(newPlanInitCmd())
	cmd.AddCommand(newPlanProjectCmd())
	cmd.AddCommand(newPlanMilestoneCmd())
	cmd.AddCommand(newPlanListCmd())
	cmd.AddCommand(newPlanLinkCmd())
	cmd.AddCommand(newPlanUnlinkCmd())
	cmd.AddCommand(newPlanBindCmd())
	cmd.AddCommand(newPlanUnbindCmd())
	cmd.AddCommand(newPlanBindingsCmd())
	cmd.AddCommand(newPlanShowCmd())
	cmd.AddCommand(newPlanFrontierCmd())
	cmd.AddCommand(newPlanTickCmd())
	cmd.AddCommand(newPlanInboxCmd())
	cmd.AddCommand(newPlanAnswerCmd())
	cmd.AddCommand(newPlanRejectCmd())
	cmd.AddCommand(newPlanClaimCmd())
	cmd.AddCommand(newPlanReportCmd())
	cmd.AddCommand(newPlanChartCmd())
	cmd.AddCommand(newPlanClearCmd())
	cmd.AddCommand(newPlanResultCmd())
	cmd.AddCommand(newPlanIssueCmd())
	cmd.AddCommand(newPlanProposeCmd())
	cmd.AddCommand(newPlanRetryCmd())
	cmd.AddCommand(newPlanWorktreeCmd())
	cmd.AddCommand(newPlanPreflightCmd())
	cmd.AddCommand(newPlanPolicyCmd())
	cmd.AddCommand(newPlanMapCmd())
	return cmd
}

// --- xk plan auth ---

func newPlanAuthCmd() *cobra.Command {
	var asJSON bool
	var verify bool
	var accountFlag string
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Inspect or manage Linear credentials (multi-account OAuth 2.0 PKCE or 0600 key file)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPlanAuthStatus(cmd, accountFlag, verify, asJSON)
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Filter to a connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	cmd.Flags().BoolVar(&verify, "verify", false, "Verify reachability against Linear viewer API")

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show connected Linear accounts and metadata without printing secrets",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPlanAuthStatus(cmd, accountFlag, verify, asJSON)
		},
	}
	statusCmd.Flags().StringVar(&accountFlag, "account", "", "Filter to a connected Linear org slug")
	statusCmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	statusCmd.Flags().BoolVar(&verify, "verify", false, "Verify reachability against Linear viewer API")

	var (
		loginClientID    string
		loginPort        int
		loginRedirectURI string
		loginNoBrowser   bool
		loginTimeout     time.Duration
		loginJSON        bool
	)
	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Authenticate with Linear via OAuth 2.0 PKCE copy-paste flow",
		Long: `Authenticate Grid with Linear using OAuth 2.0 Authorization Code + PKCE
(S256) and save the resulting Bearer tokens with mode 0600 in
linear-accounts.json (preserving other connected orgs).

By default, login uses Grid's built-in public PKCE Linear app and the static
https://shll.ai/oauth/linear/callback/ copy-paste page (works locally and over
SSH with zero port-forwarding). Pass --port or a loopback --redirect-uri to use
a local loopback callback listener for an org-private Linear app.

Precedence:
  Client ID:    --client-id > LINEAR_OAUTH_CLIENT_ID > linear.oauth_client_id > built-in default
  Redirect URI: --redirect-uri > --port (loopback) > LINEAR_OAUTH_REDIRECT_URI > linear.oauth_redirect_uri > https://shll.ai/oauth/linear/callback/`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			clientID := resolveLinearOAuthClientID(loginClientID)
			if strings.ContainsAny(clientID, " \t\r\n") {
				return finishPlanResult(sink, loginJSON, nil, usageError(errors.New(
					"linear OAuth client_id must not contain whitespace",
				)))
			}
			redirectURI, useLoopback, err := resolveLinearOAuthRedirectURI(loginRedirectURI, loginPort)
			if err != nil {
				return finishPlanResult(sink, loginJSON, nil, usageError(err))
			}
			keyPath, oauthPath, err := planAuthPaths()
			if err != nil {
				return finishPlanResult(sink, loginJSON, nil, err)
			}
			store, err := planAccountStore()
			if err != nil {
				return finishPlanResult(sink, loginJSON, nil, err)
			}
			loginCtx, cancel := context.WithTimeout(cmd.Context(), loginTimeout)
			defer cancel()

			canOpenBrowser := !loginNoBrowser && os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == ""
			oauthCfg := linear.OAuthLoginConfig{
				ClientID:     clientID,
				AuthorizeURL: planOAuthAuthorizeURL,
				TokenURL:     planOAuthTokenURL,
				Port:         loginPort,
				RedirectURI:  redirectURI,
				OnAuthURL: func(authURL string) error {
					if !loginJSON {
						sink.Notef("Open this URL to authenticate with Linear:\n  %s\n", authURL)
						if !useLoopback {
							sink.Notef("After approving, click \"Copy callback URL\" and paste it below:\n")
						}
					}
					if canOpenBrowser {
						if openErr := planOpenBrowserFn(loginCtx, authURL); openErr != nil && !loginJSON {
							sink.Notef("warning: could not launch browser automatically (%v); open the URL above manually\n", openErr)
						}
					}
					return nil
				},
			}
			var creds linear.OAuthCredentials
			if useLoopback {
				creds, err = linear.RunOAuthPKCELogin(loginCtx, oauthCfg)
			} else {
				creds, err = linear.RunOAuthPKCEManualLogin(loginCtx, oauthCfg, cmd.InOrStdin())
			}
			if err != nil {
				return finishPlanResult(sink, loginJSON, nil, err)
			}

			// Discover viewer + organization metadata to store keyed by org_slug.
			var savedAccount *linear.AccountMetadata
			if client, cerr := linear.NewClientWithCredential(linear.Credential{
				Token:  creds.AccessToken,
				Kind:   linear.AuthKindBearer,
				Source: linear.AuthSourceOAuth,
				OAuth:  &creds,
			}, linear.WithEndpoint(planEndpoint)); cerr == nil {
				if v, verr := client.Viewer(loginCtx); verr == nil && v.Organization != nil && strings.TrimSpace(v.Organization.URLKey) != "" {
					meta, uerr := store.UpsertAccount(linear.AccountEntry{
						OrgID:       v.Organization.ID,
						OrgSlug:     v.Organization.URLKey,
						OrgName:     v.Organization.Name,
						ViewerID:    v.ID,
						ViewerName:  v.Name,
						ViewerEmail: v.Email,
						AuthKind:    linear.AccountAuthKindOAuth,
						OAuth:       &creds,
					})
					if uerr != nil {
						return finishPlanResult(sink, loginJSON, nil, errors.New(linear.RedactSecrets(uerr.Error(), creds.AccessToken, creds.RefreshToken)))
					}
					savedAccount = &meta
				}
			}
			if savedAccount == nil {
				if err := linear.WriteOAuthCredentials(oauthPath, creds); err != nil {
					return finishPlanResult(sink, loginJSON, nil, err)
				}
			}

			accounts, _ := store.ListAccounts()
			st := linear.CheckAuthAll(keyPath, oauthPath)
			res := planAuthStatusResult{
				AuthStatus: st,
				Accounts:   accounts,
				Account:    savedAccount,
			}
			if loginJSON {
				return sink.Envelope(res, nil)
			}
			if savedAccount != nil {
				sink.Dataf("saved linear OAuth credentials for %s (%s) to %s\n", savedAccount.OrgSlug, savedAccount.OrgName, store.AccountsPath())
			} else {
				sink.Dataf("saved linear OAuth credentials to %s (active source: %s, kind: %s)\n", oauthPath, st.Source, st.AuthKind)
			}
			return nil
		},
	}
	loginCmd.Flags().StringVar(&loginClientID, "client-id", "", "Custom Linear OAuth 2.0 application client_id (overrides LINEAR_OAUTH_CLIENT_ID, linear.oauth_client_id, and built-in default)")
	loginCmd.Flags().IntVar(&loginPort, "port", 0, "Opt-in loopback callback port for org-private loopback apps (default: use copy-paste redirect URI)")
	loginCmd.Flags().StringVar(&loginRedirectURI, "redirect-uri", "", "Custom OAuth redirect URI (https:// copy-paste or loopback http://; overrides LINEAR_OAUTH_REDIRECT_URI, linear.oauth_redirect_uri, and https://shll.ai/oauth/linear/callback/)")
	loginCmd.Flags().BoolVar(&loginNoBrowser, "no-browser", false, "Print the authorization URL without opening a browser")
	loginCmd.Flags().DurationVar(&loginTimeout, "timeout", 3*time.Minute, "Maximum time to wait for the OAuth callback")
	loginCmd.Flags().BoolVar(&loginJSON, "json", false, "Emit JSON envelope")

	var setJSON bool
	var setVerify bool
	var setAccount string
	setCmd := &cobra.Command{
		Use:   "set <api-key | ->",
		Short: "Save a Linear Personal API key (to linear-accounts.json with --verify/--account, or 0600 linear-key offline)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			keyPath, oauthPath, err := planAuthPaths()
			if err != nil {
				return finishPlanResult(sink, setJSON, nil, err)
			}
			store, err := planAccountStore()
			if err != nil {
				return finishPlanResult(sink, setJSON, nil, err)
			}
			acct, err := validateAccountFlag(setAccount)
			if err != nil {
				return finishPlanResult(sink, setJSON, nil, err)
			}
			val, err := readTextOrStdin(cmd, args[0])
			if err != nil {
				return finishPlanResult(sink, setJSON, nil, err)
			}
			if err := linear.ValidateKey(val); err != nil {
				return finishPlanResult(sink, setJSON, nil, usageError(err))
			}

			var savedAccount *linear.AccountMetadata
			if setVerify || acct != "" {
				entry := linear.AccountEntry{
					OrgSlug:  acct,
					AuthKind: linear.AccountAuthKindAPIKey,
					APIKey:   val,
				}
				if setVerify {
					c, cerr := linear.NewClient(val, linear.WithEndpoint(planEndpoint))
					if cerr != nil {
						return finishPlanResult(sink, setJSON, nil, errors.New(linear.RedactSecrets(cerr.Error(), val)))
					}
					v, verr := c.Viewer(cmd.Context())
					if verr != nil {
						return finishPlanResult(sink, setJSON, nil, errors.New(linear.RedactSecrets(verr.Error(), val)))
					}
					entry.ViewerID = v.ID
					entry.ViewerName = v.Name
					entry.ViewerEmail = v.Email
					if v.Organization != nil && strings.TrimSpace(v.Organization.URLKey) != "" {
						discovered := strings.ToLower(strings.TrimSpace(v.Organization.URLKey))
						if acct != "" && acct != discovered {
							return finishPlanResult(sink, setJSON, nil, usageError(fmt.Errorf("API key belongs to Linear org %q, not --account %q", discovered, acct)))
						}
						entry.OrgID = v.Organization.ID
						entry.OrgSlug = discovered
						entry.OrgName = v.Organization.Name
					}
					if entry.OrgSlug == "" {
						return finishPlanResult(sink, setJSON, nil, errors.New("Linear viewer response missing organization urlKey; pass --account <org>"))
					}
				}
				meta, uerr := store.UpsertAccount(entry)
				if uerr != nil {
					return finishPlanResult(sink, setJSON, nil, errors.New(linear.RedactSecrets(uerr.Error(), val)))
				}
				savedAccount = &meta
			} else {
				if err := linear.WriteKey(keyPath, val); err != nil {
					return finishPlanResult(sink, setJSON, nil, usageError(err))
				}
			}

			accounts, _ := store.ListAccounts()
			st := linear.CheckAuthAll(keyPath, oauthPath)
			res := planAuthStatusResult{
				AuthStatus: st,
				Accounts:   accounts,
				Account:    savedAccount,
			}
			if setJSON {
				return sink.Envelope(res, nil)
			}
			if savedAccount != nil {
				sink.Dataf("saved linear API key for %s to %s\n", savedAccount.OrgSlug, store.AccountsPath())
			} else {
				sink.Dataf("saved linear key to %s (active source: %s)\n", keyPath, st.Source)
			}
			return nil
		},
	}
	setCmd.Flags().StringVar(&setAccount, "account", "", "Organization slug key for linear-accounts.json")
	setCmd.Flags().BoolVar(&setVerify, "verify", false, "Verify key against Linear viewer API and auto-discover org_slug")
	setCmd.Flags().BoolVar(&setJSON, "json", false, "Emit JSON envelope")

	var clearJSON bool
	var clearAccount string
	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Remove stored Linear credentials (one org with --account, or all stored credentials)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			keyPath, oauthPath, err := planAuthPaths()
			if err != nil {
				return finishPlanResult(sink, clearJSON, nil, err)
			}
			store, err := planAccountStore()
			if err != nil {
				return finishPlanResult(sink, clearJSON, nil, err)
			}
			acct, err := validateAccountFlag(clearAccount)
			if err != nil {
				return finishPlanResult(sink, clearJSON, nil, err)
			}
			if acct != "" {
				if err := store.RemoveAccount(acct); err != nil {
					return finishPlanResult(sink, clearJSON, nil, err)
				}
			} else {
				if err := store.ClearAll(); err != nil {
					return finishPlanResult(sink, clearJSON, nil, err)
				}
			}
			accounts, _ := store.ListAccounts()
			st := linear.CheckAuthAll(keyPath, oauthPath)
			res := planAuthStatusResult{
				AuthStatus: st,
				Accounts:   accounts,
			}
			if clearJSON {
				return sink.Envelope(res, nil)
			}
			if acct != "" {
				sink.Dataf("removed linear account %s\n", acct)
			} else {
				sink.Dataf("cleared %s, %s, and %s (active source: %s)\n", store.AccountsPath(), oauthPath, keyPath, st.Source)
			}
			return nil
		},
	}
	clearCmd.Flags().StringVar(&clearAccount, "account", "", "Remove only the named Linear org slug from linear-accounts.json")
	clearCmd.Flags().BoolVar(&clearJSON, "json", false, "Emit JSON envelope")

	cmd.AddCommand(statusCmd, loginCmd, setCmd, clearCmd)
	return cmd
}

type planAuthAccountStatus struct {
	linear.AccountMetadata
	Viewer *linear.Viewer `json:"viewer,omitempty"`
}

type planAuthStatusResult struct {
	linear.AuthStatus
	Accounts []linear.AccountMetadata `json:"accounts,omitempty"`
	Account  *linear.AccountMetadata  `json:"account,omitempty"`
	Verified []planAuthAccountStatus  `json:"verified_accounts,omitempty"`
	Viewer   *linear.Viewer           `json:"viewer,omitempty"`
}

func runPlanAuthStatus(cmd *cobra.Command, accountFlag string, verify, asJSON bool) error {
	sink := newSink(cmd)
	acctFilter, err := validateAccountFlag(accountFlag)
	if err != nil {
		return finishPlanResult(sink, asJSON, nil, err)
	}
	keyPath, oauthPath, err := planAuthPaths()
	if err != nil {
		return finishPlanResult(sink, asJSON, nil, err)
	}
	store, err := planAccountStore()
	if err != nil {
		return finishPlanResult(sink, asJSON, nil, err)
	}

	accounts, err := store.ListAccounts()
	if err != nil {
		return finishPlanResult(sink, asJSON, nil, err)
	}
	if acctFilter != "" {
		var filtered []linear.AccountMetadata
		for _, a := range accounts {
			if a.OrgSlug == acctFilter {
				filtered = append(filtered, a)
			}
		}
		if len(filtered) == 0 {
			return finishPlanResult(sink, asJSON, nil, fmt.Errorf("%w: %s", linear.ErrAccountNotFound, acctFilter))
		}
		accounts = filtered
	}

	res := planAuthStatusResult{
		AuthStatus: linear.CheckAuthAll(keyPath, oauthPath),
		Accounts:   accounts,
	}
	if len(accounts) > 0 {
		res.Configured = true
	}

	if verify {
		if len(accounts) == 0 {
			return finishPlanResult(sink, asJSON, res, linear.ErrNoAPIKey)
		}
		verified := make([]planAuthAccountStatus, 0, len(accounts))
		for _, acc := range accounts {
			c, cerr := store.ClientFor(acc.OrgSlug, linear.WithEndpoint(planEndpoint))
			if cerr != nil {
				return finishPlanResult(sink, asJSON, res, cerr)
			}
			v, verr := c.Viewer(cmd.Context())
			if verr != nil {
				return finishPlanResult(sink, asJSON, res, errors.New(linear.RedactSecrets(verr.Error(), store.AuthSecrets()...)))
			}
			verified = append(verified, planAuthAccountStatus{AccountMetadata: acc, Viewer: &v})
		}
		// Refresh metadata in case Viewer triggered an automatic OAuth refresh.
		refreshed, rerr := store.ListAccounts()
		if rerr == nil {
			if acctFilter != "" {
				var filt []linear.AccountMetadata
				for _, a := range refreshed {
					if a.OrgSlug == acctFilter {
						filt = append(filt, a)
					}
				}
				res.Accounts = filt
			} else {
				res.Accounts = refreshed
			}
		}
		res.AuthStatus = linear.CheckAuthAll(keyPath, oauthPath)
		res.Verified = verified
		if len(verified) == 1 {
			res.Viewer = verified[0].Viewer
		}
	}
	if asJSON {
		return sink.Envelope(res, nil)
	}
	if len(res.Accounts) == 0 && !res.Configured {
		sink.Dataf("linear auth: not configured (run `grid plan auth login` or `grid plan auth set -`)\n")
		return nil
	}
	if len(res.Accounts) > 1 || (len(res.Accounts) == 1 && res.Accounts[0].Source == linear.AccountSourceAccounts) {
		for idx, acc := range res.Accounts {
			line := fmt.Sprintf("%s (%s, source: %s", acc.OrgSlug, acc.AuthKind, acc.Source)
			if acc.ViewerEmail != "" {
				line += ", " + acc.ViewerEmail
			}
			if acc.ExpiresAt != nil {
				if acc.Expired {
					line += ", expired " + acc.ExpiresAt.Format(time.RFC3339)
				} else {
					line += ", expires " + acc.ExpiresAt.Format(time.RFC3339)
				}
			}
			if acc.HasRefreshToken {
				line += ", auto-refresh"
			}
			line += ")"
			if idx < len(res.Verified) && res.Verified[idx].Viewer != nil {
				v := res.Verified[idx].Viewer
				line += fmt.Sprintf(" [verified: %s <%s>]", v.Name, v.Email)
			}
			sink.Dataf("linear account: %s\n", line)
		}
		return nil
	}
	detail := string(res.Source)
	if res.Source == linear.AuthSourceOAuth {
		parts := []string{"oauth", string(res.AuthKind)}
		if res.ExpiresAt != nil {
			if res.Expired {
				parts = append(parts, "expired "+res.ExpiresAt.Format(time.RFC3339))
			} else {
				parts = append(parts, "expires "+res.ExpiresAt.Format(time.RFC3339))
			}
		}
		if res.HasRefreshToken {
			parts = append(parts, "auto-refresh")
		}
		detail = strings.Join(parts, ", ")
	}
	if res.Viewer != nil {
		sink.Dataf("linear auth: %s (verified: %s <%s>)\n", detail, res.Viewer.Name, res.Viewer.Email)
		return nil
	}
	sink.Dataf("linear auth: %s\n", detail)
	return nil
}

// --- xk plan init ---

func newPlanInitCmd() *cobra.Command {
	var teamKey string
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Ensure the Linear team has the kind label group and workspace plan label",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := planClientForAccount(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			teams, err := client.ListTeams(cmd.Context())
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if len(teams) == 0 {
				return finishPlanResult(sink, asJSON, nil, errors.New("no accessible Linear teams found"))
			}
			var target linear.TeamRef
			if strings.TrimSpace(teamKey) == "" {
				if len(teams) > 1 {
					keys := make([]string, 0, len(teams))
					for _, t := range teams {
						keys = append(keys, t.Key)
					}
					return finishPlanResult(sink, asJSON, nil, usageError(fmt.Errorf("multiple Linear teams available (%s); pass --team <KEY>", strings.Join(keys, ", "))))
				}
				target = teams[0]
			} else {
				found := false
				for _, t := range teams {
					if strings.EqualFold(t.Key, teamKey) || t.ID == teamKey {
						target = t
						found = true
						break
					}
				}
				if !found {
					return finishPlanResult(sink, asJSON, nil, fmt.Errorf("Linear team %q not found", teamKey))
				}
			}
			res, err := client.EnsurePlanSchema(cmd.Context(), target.ID)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			sink.Dataf("team %s initialized: created labels=%v existed labels=%v\n",
				res.TeamKey, res.CreatedLabels, res.ExistedLabels)
			return nil
		},
	}
	cmd.Flags().StringVar(&teamKey, "team", "", "Linear team key (e.g. SHL); auto-selected when only one team exists")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid plan list ---

type planListRow struct {
	SlugID          string   `json:"slug_id"`
	OrgSlug         string   `json:"org_slug,omitempty"`
	OrgName         string   `json:"org_name,omitempty"`
	State           string   `json:"state,omitempty"`
	Name            string   `json:"name"`
	URL             string   `json:"url"`
	Linked          bool     `json:"linked"`
	BoundWorkspaces []string `json:"bound_workspaces,omitempty"`
}

func newPlanListCmd() *cobra.Command {
	var accountFlag string
	var allFlag bool
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List linked Grid plans (bound or carrying the `plan` label) across connected orgs",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}

			var rows []planListRow
			if allFlag {
				disc, derr := client.DiscoverPlans(cmd.Context(), acct, "")
				if derr != nil {
					return finishPlanResult(sink, asJSON, nil, derr)
				}
				if !disc.Configured && len(disc.Projects) == 0 {
					return finishPlanResult(sink, asJSON, nil, linear.ErrNoAPIKey)
				}
				rows = make([]planListRow, 0, len(disc.Projects))
				for _, p := range disc.Projects {
					if acct != "" && p.OrgSlug != "" && !strings.EqualFold(p.OrgSlug, acct) {
						continue
					}
					rows = append(rows, planListRow{
						SlugID:          p.SlugID,
						OrgSlug:         p.OrgSlug,
						OrgName:         p.OrgName,
						State:           p.State,
						Name:            p.Name,
						URL:             p.URL,
						Linked:          p.Linked,
						BoundWorkspaces: p.BoundWorkspaces,
					})
				}
			} else {
				resp, lerr := client.ListPlans(cmd.Context(), true, acct)
				if lerr != nil {
					return finishPlanResult(sink, asJSON, nil, lerr)
				}
				if !resp.Configured && len(resp.Plans) == 0 {
					return finishPlanResult(sink, asJSON, nil, linear.ErrNoAPIKey)
				}
				linkedBySlug := map[string]bool{}
				hasBound := false
				for _, p := range resp.Plans {
					if len(p.Workspaces) > 0 {
						hasBound = true
						break
					}
				}
				if hasBound {
					if disc, derr := client.DiscoverPlans(cmd.Context(), acct, ""); derr == nil {
						for _, dp := range disc.Projects {
							if dp.Linked {
								linkedBySlug[dp.SlugID] = true
							}
						}
					}
				}
				rows = make([]planListRow, 0, len(resp.Plans))
				for _, p := range resp.Plans {
					if acct != "" && p.OrgSlug != "" && !strings.EqualFold(p.OrgSlug, acct) {
						continue
					}
					linked := len(p.Workspaces) == 0 || linkedBySlug[p.SlugID]
					rows = append(rows, planListRow{
						SlugID:          p.SlugID,
						OrgSlug:         p.OrgSlug,
						OrgName:         p.OrgName,
						Name:            p.Name,
						URL:             p.URL,
						Linked:          linked,
						BoundWorkspaces: p.Workspaces,
					})
				}
			}

			if asJSON {
				return sink.Envelope(rows, nil)
			}
			if len(rows) == 0 {
				if allFlag {
					sink.Dataf("no Linear projects found\n")
				} else {
					sink.Dataf("no linked Linear plans found (pass --all to list all projects)\n")
				}
				return nil
			}
			hasOrgCol := false
			for _, r := range rows {
				if r.OrgSlug != "" {
					hasOrgCol = true
					break
				}
			}
			tw := tabwriter.NewWriter(sink.data, 0, 2, 2, ' ', 0)
			switch {
			case hasOrgCol && allFlag:
				fmt.Fprintln(tw, "ORG\tSLUG\tLINKED\tWORKSPACE\tNAME")
			case hasOrgCol:
				fmt.Fprintln(tw, "ORG\tSLUG\tWORKSPACE\tNAME")
			case allFlag:
				fmt.Fprintln(tw, "SLUG\tLINKED\tWORKSPACE\tNAME")
			default:
				fmt.Fprintln(tw, "SLUG\tWORKSPACE\tNAME")
			}
			for _, r := range rows {
				ws := "-"
				if len(r.BoundWorkspaces) > 0 {
					ws = strings.Join(r.BoundWorkspaces, ",")
				}
				linkedStr := "-"
				if r.Linked {
					linkedStr = "yes"
				}
				org := cmp.Or(r.OrgSlug, "-")
				switch {
				case hasOrgCol && allFlag:
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", org, r.SlugID, linkedStr, ws, r.Name)
				case hasOrgCol:
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", org, r.SlugID, ws, r.Name)
				case allFlag:
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.SlugID, linkedStr, ws, r.Name)
				default:
					fmt.Fprintf(tw, "%s\t%s\t%s\n", r.SlugID, ws, r.Name)
				}
			}
			_ = tw.Flush()
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Filter to a connected Linear org slug")
	cmd.Flags().BoolVar(&allFlag, "all", false, "List all accessible Linear projects regardless of `plan` label")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid plan link / unlink ---

type planLinkCLIReceipt struct {
	SlugID  string `json:"slug_id"`
	Name    string `json:"name"`
	OrgSlug string `json:"org_slug,omitempty"`
	OrgName string `json:"org_name,omitempty"`
	Label   string `json:"label"`
	Linked  bool   `json:"linked"`
	Changed bool   `json:"changed"`
	Direct  bool   `json:"direct,omitempty"`
}

func canFallbackPlanLinkDirect(cmd *cobra.Command, err error) bool {
	if startedAsMCPToolChild || (cmd != nil && mcp.IsToolChild(cmd.Context())) {
		return false
	}
	if cmd != nil && cmd.Flags().Changed(hostFlagName) {
		return false
	}
	var ce *gridclient.ClientError
	return errors.As(err, &ce) && ce.Kind == gridclient.ErrKindUnreachable
}

func linkOrUnlinkPlanDaemonFirst(cmd *cobra.Command, accountFlag, rawRef string, link bool) (planLinkCLIReceipt, error) {
	parsed := linear.ParseProjectRef(rawRef)
	if parsed.SlugID == "" {
		return planLinkCLIReceipt{}, usageError(errors.New("project id or URL must not be empty"))
	}
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return planLinkCLIReceipt{}, err
	}
	if acct == "" && parsed.OrgSlug != "" {
		acct = parsed.OrgSlug
	}
	ctx := cmdContext(cmd)
	client, cerr := resolveGridClient(cmd)
	if cerr == nil {
		var (
			res  gridclient.PlanLinkResponse
			lerr error
		)
		if link {
			res, lerr = client.LinkPlan(ctx, parsed.SlugID, acct)
		} else {
			res, lerr = client.UnlinkPlan(ctx, parsed.SlugID, acct)
		}
		if lerr == nil {
			return planLinkCLIReceipt{
				SlugID:  res.SlugID,
				Name:    res.Name,
				OrgSlug: res.OrgSlug,
				OrgName: res.OrgName,
				Label:   res.Label,
				Linked:  res.Linked,
				Changed: res.Changed,
			}, nil
		}
		if !canFallbackPlanLinkDirect(cmd, lerr) {
			return planLinkCLIReceipt{}, lerr
		}
	} else if !canFallbackPlanLinkDirect(cmd, cerr) {
		return planLinkCLIReceipt{}, cerr
	}

	accountKey, ref, lClient, err := planClientForProject(ctx, acct, rawRef)
	if err != nil {
		return planLinkCLIReceipt{}, err
	}
	var (
		proj    linear.Project
		changed bool
	)
	if link {
		proj, changed, err = lClient.AddProjectLabel(ctx, ref.SlugID, linear.PlanProjectLabel, linear.PlanProjectLabelColor)
	} else {
		proj, changed, err = lClient.RemoveProjectLabel(ctx, ref.SlugID, linear.PlanProjectLabel)
	}
	if err != nil {
		return planLinkCLIReceipt{}, err
	}
	var orgSlug, orgName string
	if accountKey != linear.LegacyOAuthAccountSlug && accountKey != linear.LegacyKeyAccountSlug {
		orgSlug = accountKey
		if store, serr := planAccountStore(); serr == nil {
			if acc, aerr := store.ResolveAccount(accountKey); aerr == nil {
				orgName = acc.Metadata.OrgName
			}
		}
	}
	return planLinkCLIReceipt{
		SlugID:  cmp.Or(proj.SlugID, ref.SlugID),
		Name:    proj.Name,
		OrgSlug: orgSlug,
		OrgName: orgName,
		Label:   linear.PlanProjectLabel,
		Linked:  link,
		Changed: changed,
		Direct:  true,
	}, nil
}

func newPlanLinkCmd() *cobra.Command {
	return newPlanLinkMutationCmd(true)
}

func newPlanUnlinkCmd() *cobra.Command {
	return newPlanLinkMutationCmd(false)
}

func newPlanLinkMutationCmd(link bool) *cobra.Command {
	var accountFlag string
	var asJSON bool
	use := "link <project-id-or-url>"
	short := "Attach the `plan` project label to a Linear project so it appears in Grid"
	if !link {
		use = "unlink <project-id-or-url>"
		short = "Remove the `plan` project label from a Linear project"
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			receipt, err := linkOrUnlinkPlanDaemonFirst(cmd, accountFlag, args[0], link)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(receipt, nil)
			}
			label := cmp.Or(receipt.Name, receipt.SlugID)
			switch {
			case link && receipt.Changed:
				sink.Dataf("linked %s (%s) with label %q\n", receipt.SlugID, label, receipt.Label)
			case link:
				sink.Dataf("%s (%s) already carries label %q\n", receipt.SlugID, label, receipt.Label)
			case receipt.Changed:
				sink.Dataf("unlinked %s (%s) (removed label %q)\n", receipt.SlugID, label, receipt.Label)
			default:
				sink.Dataf("%s (%s) did not carry label %q\n", receipt.SlugID, label, receipt.Label)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid plan bind / unbind ---

func newPlanBindCmd() *cobra.Command {
	var serverFlag string
	var workspaceFlag string
	var accountFlag string
	var takeover bool
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "bind <project-id-or-url>",
		Short: "Bind a Grid workspace to a Linear Project",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			parsed := linear.ParseProjectRef(args[0])
			slug := parsed.SlugID
			if slug == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("project id or URL must not be empty")))
			}
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ws, err := resolvePlanWorkspaceWithClient(cmd.Context(), client, serverFlag, workspaceFlag, acct, false)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.BindPlan(cmd.Context(), linear.FormatBindingRef(parsed.OrgSlug, slug), ws, takeover, acct)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			bindTarget := linear.FormatBindingRef(res.OrgSlug, res.SlugID)
			receipt := map[string]any{
				"workspace":    res.Workspace,
				"project_slug": res.SlugID,
				"project_name": res.Name,
				"store":        "grid_sqlite",
			}
			if res.OrgSlug != "" {
				receipt["org_slug"] = res.OrgSlug
			}
			if res.OwnerHost != "" {
				receipt["owner_host"] = res.OwnerHost
			}
			if res.PreviousOwner != "" {
				receipt["previous_owner"] = res.PreviousOwner
				receipt["takeover"] = true
			}
			if asJSON {
				return sink.Envelope(receipt, nil)
			}
			ownerNote := ""
			if res.PreviousOwner != "" {
				ownerNote = fmt.Sprintf(" [owner_host=%s, transferred from %s]", res.OwnerHost, res.PreviousOwner)
			} else if res.OwnerHost != "" {
				ownerNote = fmt.Sprintf(" [owner_host=%s]", res.OwnerHost)
			}
			if res.Name != "" {
				sink.Dataf("bound workspace %s -> %s (%s)%s\n", res.Workspace, bindTarget, res.Name, ownerNote)
			} else {
				sink.Dataf("bound workspace %s -> %s%s\n", res.Workspace, bindTarget, ownerNote)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace (default: current workspace)")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&takeover, "takeover", false, "Transfer Linear ## Policy owner_host from another host to this host")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanUnbindCmd() *cobra.Command {
	var serverFlag string
	var workspaceFlag string
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "unbind",
		Short: "Clear the Plan Machine project binding on the target workspace",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ws, err := resolvePlanWorkspaceWithClient(cmd.Context(), client, serverFlag, workspaceFlag, acct, true)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.UnbindPlan(cmd.Context(), ws, acct)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				rec := map[string]any{
					"workspace":          res.Workspace,
					"unbound":            true,
					"owner_host_cleared": res.OwnerCleared,
				}
				if res.Previous != "" {
					rec["project_slug"] = res.Previous
				}
				return sink.Envelope(rec, nil)
			}
			if res.OwnerCleared {
				sink.Dataf("unbound workspace %s (cleared owner_host)\n", res.Workspace)
			} else {
				sink.Dataf("unbound workspace %s\n", res.Workspace)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace (default: current workspace)")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- xk plan show ---

type planShowResult struct {
	Workspace    string                        `json:"workspace,omitempty"`
	Frontier     linear.FrontierSummary        `json:"frontier"`
	QuietSummary *planmachine.PlanQuietSummary `json:"quiet_summary,omitempty"`
}

func frontierFromDetail(d gridclient.PlanDetailResponse) linear.FrontierSummary {
	f := linear.FrontierSummary{
		Project: linear.Project{
			SlugID:  d.Project.SlugID,
			Name:    d.Project.Name,
			URL:     d.Project.URL,
			Content: d.Project.Content,
			Policy:  d.Project.Policy,
		},
		HITLQuiescent: d.HITLQuiescent,
		PlanComplete:  d.PlanComplete,
	}
	for _, iv := range d.Issues {
		ci := linear.ClassifiedIssue{
			Issue: linear.Issue{
				Identifier:     iv.Identifier,
				Title:          iv.Title,
				URL:            iv.URL,
				Description:    iv.Description,
				Kind:           iv.Kind,
				ExecutionMode:  iv.ExecutionMode,
				Repo:           iv.Repo,
				Mode:           iv.Mode,
				MilestoneID:    iv.MilestoneID,
				MilestoneName:  iv.MilestoneName,
				ParentKey:      iv.ParentKey,
				HasSubIssues:   iv.HasSubIssues,
				CanonicalState: iv.CanonicalState,
				Blocks:         iv.Blocks,
				BlockedBy:      iv.BlockedBy,
				Related:        iv.Related,
				Result:         iv.Result,
			},
			EffectiveMode:    iv.ExecutionMode,
			ModeSource:       iv.ExecutionModeSource,
			Bucket:           iv.Bucket,
			UnlockCount:      iv.UnlockCount,
			Reason:           iv.Reason,
			Explanation:      iv.Explanation,
			UnmetBlockers:    iv.UnmetBlockers,
			CanceledBlockers: iv.CanceledBlockers,
		}
		//exhaustive:enforce
		switch iv.Bucket {
		case linear.BucketHITLActionable:
			f.HumanFrontier = append(f.HumanFrontier, ci)
		case linear.BucketAIReady, linear.BucketWaitingCapacity:
			f.AIFrontier = append(f.AIFrontier, ci)
		case linear.BucketAIRunning:
			f.Running = append(f.Running, ci)
		case linear.BucketInReview:
			f.InReview = append(f.InReview, ci)
		case linear.BucketBlocked:
			f.Blocked = append(f.Blocked, ci)
		case linear.BucketBacklog:
			f.Backlog = append(f.Backlog, ci)
		case linear.BucketContainer:
			f.Containers = append(f.Containers, ci)
		case linear.BucketDone:
			f.Done = append(f.Done, ci)
		case linear.BucketCanceled:
			// Canceled issues are terminal and omitted from active buckets.
		}
	}
	return f
}

func newPlanShowCmd() *cobra.Command {
	var serverFlag string
	var workspaceFlag string
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show [<project-id-or-url>]",
		Short: "Show a Linear plan's policy and computed state-machine buckets",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			client, slug, server, err := resolvePlanTargetWithClient(cmd, argRef, serverFlag, workspaceFlag, accountFlag, true)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			detail, err := client.GetPlan(cmd.Context(), slug, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			f := frontierFromDetail(detail)
			claims := map[string]*gridclient.PlanOperatorClaimView{}
			for _, iv := range detail.Issues {
				if iv.OperatorClaim != nil {
					claims[iv.Identifier] = iv.OperatorClaim
				}
			}
			res := planShowResult{Workspace: server, Frontier: f, QuietSummary: detail.QuietSummary}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			renderPlanShow(sink, f, claims, detail.QuietSummary)
			return nil
		},
	}
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func issueModeLabel(ci linear.ClassifiedIssue) string {
	if ci.EffectiveMode != "" {
		return string(ci.EffectiveMode)
	}
	if ci.Issue.ExecutionMode != "" {
		return string(ci.Issue.ExecutionMode)
	}
	if ci.Issue.Kind != "" {
		return ci.Issue.Kind
	}
	return "Choose execution mode"
}

func formatOperatorClaimSummary(c *gridclient.PlanOperatorClaimView) string {
	if c == nil {
		return ""
	}
	var parts []string
	if c.OperatorTabID != "" {
		parts = append(parts, c.OperatorTabID)
	} else if c.ReleasedReason != "" {
		parts = append(parts, "released:"+c.ReleasedReason)
	}
	if c.AttemptSeq > 0 {
		parts = append(parts, fmt.Sprintf("#%d", c.AttemptSeq))
	}
	if c.ReportStatus != "" {
		parts = append(parts, string(c.ReportStatus))
	}
	if len(parts) == 0 {
		return ""
	}
	return " [operator: " + strings.Join(parts, " ") + "]"
}

func renderPlanShow(sink outputSink, f linear.FrontierSummary, claimsOpt ...interface{}) {
	var (
		claims       map[string]*gridclient.PlanOperatorClaimView
		quietSummary *planmachine.PlanQuietSummary
	)
	for _, opt := range claimsOpt {
		switch v := opt.(type) {
		case map[string]*gridclient.PlanOperatorClaimView:
			claims = v
		case *planmachine.PlanQuietSummary:
			quietSummary = v
		}
	}
	p := f.Project
	sink.Dataf("%s (%s) — %s\n", p.Name, p.SlugID, p.URL)
	sink.Dataf("Policy: authority=%s · merge_mode=%s · review_cap=%d", p.Policy.Authority, p.Policy.MergeMode, p.Policy.ReviewCap)
	if p.Policy.DefaultMode != "" {
		sink.Dataf(" · default_mode=%s", p.Policy.DefaultMode)
	}
	if p.Policy.DefaultRepo != "" {
		sink.Dataf(" · default_repo=%s", p.Policy.DefaultRepo)
	}
	if p.Policy.OwnerHost != "" {
		sink.Dataf(" · owner_host=%s", p.Policy.OwnerHost)
	}
	if p.Policy.BaseBranch != "" {
		sink.Dataf(" · base_branch=%s", p.Policy.BaseBranch)
	}
	sink.Dataf("\n")
	if quietSummary != nil && quietSummary.Why != "" {
		sink.Dataf("Why: %s · Next: %s\n", quietSummary.Why, quietSummary.NextAction)
	}
	if f.PlanComplete {
		sink.Dataf("Status: PLAN COMPLETE (%d done)\n", len(f.Done))
	} else if f.HITLQuiescent {
		sink.Dataf("Status: HITL QUIESCENT (%d waiting on human · 0 AI running)\n", len(f.HumanFrontier))
	} else {
		sink.Dataf("Status: %d AI ready · %d running · %d in review · %d needs you · %d blocked · %d done\n",
			len(f.AIFrontier), len(f.Running), len(f.InReview), len(f.HumanFrontier), len(f.Blocked), len(f.Done))
	}

	printBucket := func(label string, items []linear.ClassifiedIssue) {
		if len(items) == 0 {
			return
		}
		sink.Dataf("\n%s (%d):\n", label, len(items))
		for _, ci := range items {
			extra := ""
			if ci.UnlockCount > 0 {
				extra = fmt.Sprintf(" [unlocks %d]", ci.UnlockCount)
			}
			extra += formatOperatorClaimSummary(claims[ci.Issue.Identifier])
			if ci.Explanation.Why != "" && label != "DONE" && label != "CONTAINERS (PARENT ISSUES)" {
				extra += " — " + ci.Explanation.Why
				if ci.Explanation.NextToRun != "" && ci.Explanation.NextToRun != "none (terminal)" {
					extra += " (next: " + ci.Explanation.NextToRun + ")"
				}
			} else if ci.Reason != "" && (label == "NEEDS YOU (HUMAN FRONTIER)" || label == "BLOCKED") {
				extra += " — " + ci.Reason
			}
			sink.Dataf("  %-8s %-10s %s%s\n", ci.Issue.Identifier, issueModeLabel(ci), ci.Issue.Title, extra)
		}
	}

	printBucket("NEEDS YOU (HUMAN FRONTIER)", f.HumanFrontier)
	printBucket("AI READY (DISPATCHABLE)", f.AIFrontier)
	printBucket("RUNNING", f.Running)
	printBucket("IN REVIEW", f.InReview)
	printBucket("BLOCKED", f.Blocked)
	printBucket("BACKLOG", f.Backlog)
	printBucket("CONTAINERS (PARENT ISSUES)", f.Containers)
	printBucket("DONE", f.Done)
}

// --- xk plan frontier ---

type planFrontierResult struct {
	ProjectSlug   string                   `json:"project_slug"`
	ProjectName   string                   `json:"project_name"`
	HITLQuiescent bool                     `json:"hitl_quiescent"`
	PlanComplete  bool                     `json:"plan_complete"`
	HumanFrontier []linear.ClassifiedIssue `json:"human_frontier"`
	AIFrontier    []linear.ClassifiedIssue `json:"ai_frontier"`
}

func newPlanFrontierCmd() *cobra.Command {
	var serverFlag string
	var workspaceFlag string
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "frontier [<project-id-or-url>]",
		Short: "List the Human Frontier (HITLs) and AI Frontier (dispatchable now)",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			client, slug, _, err := resolvePlanTargetWithClient(cmd, argRef, serverFlag, workspaceFlag, accountFlag, true)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			detail, err := client.GetPlan(cmd.Context(), slug, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			f := frontierFromDetail(detail)
			res := planFrontierResult{
				ProjectSlug:   f.Project.SlugID,
				ProjectName:   f.Project.Name,
				HITLQuiescent: f.HITLQuiescent,
				PlanComplete:  f.PlanComplete,
				HumanFrontier: f.HumanFrontier,
				AIFrontier:    f.AIFrontier,
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			sink.Dataf("Human Frontier (%d):\n", len(f.HumanFrontier))
			for _, ci := range f.HumanFrontier {
				sink.Dataf("  %-8s [unlocks %d] %-10s %s — %s (next: %s)\n", ci.Issue.Identifier, ci.UnlockCount, issueModeLabel(ci), ci.Issue.Title, ci.Explanation.Why, ci.Explanation.NextToRun)
			}
			sink.Dataf("AI Frontier (%d):\n", len(f.AIFrontier))
			for _, ci := range f.AIFrontier {
				sink.Dataf("  %-8s [unlocks %d] %-10s %s — %s (next: %s)\n", ci.Issue.Identifier, ci.UnlockCount, issueModeLabel(ci), ci.Issue.Title, ci.Explanation.Why, ci.Explanation.NextToRun)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid plan result ---

func newPlanResultCmd() *cobra.Command {
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "result <issue-key> <summary | ->",
		Short: "Post a canonical `## Result` handoff comment on an issue",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			text, err := readTextOrStdin(cmd, args[1])
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if strings.TrimSpace(text) == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("result summary must not be empty")))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			resp, err := client.PostPlanIssueResult(cmd.Context(), "_", args[0], text, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(map[string]any{
					"issue":      resp.Issue,
					"comment_id": resp.CommentID,
					"body":       resp.Body,
				}, nil)
			}
			sink.Dataf("recorded ## Result on %s (comment %s)\n", resp.Issue, resp.CommentID)
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid plan issue ---

func newPlanIssueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Inspect and mutate individual plan issues and relations",
	}
	cmd.AddCommand(newPlanIssueShowCmd())
	cmd.AddCommand(newPlanIssueCreateCmd())
	cmd.AddCommand(newPlanIssueModeCmd())
	cmd.AddCommand(newPlanIssueStateCmd())
	cmd.AddCommand(newPlanIssueCommentCmd())
	cmd.AddCommand(newPlanIssueBlockCmd())
	cmd.AddCommand(newPlanIssueUnblockCmd())
	cmd.AddCommand(newPlanIssueDuplicateCmd())
	cmd.AddCommand(newPlanIssueSupersedeCmd())
	cmd.AddCommand(newPlanIssueRelateCmd())
	cmd.AddCommand(newPlanIssueUnrelateCmd())
	return cmd
}

func getPlanIssueDaemonFirst(cmd *cobra.Command, key, accountFlag string) (linear.Issue, error) {
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return linear.Issue{}, err
	}
	normKey, err := planIssueKey(key)
	if err != nil {
		return linear.Issue{}, err
	}
	ctx := cmdContext(cmd)
	client, cerr := resolveGridClient(cmd)
	if cerr == nil {
		iss, lerr := client.GetPlanIssue(ctx, normKey, acct)
		if lerr == nil {
			return iss, nil
		}
		if !canFallbackPlanLinkDirect(cmd, lerr) {
			return linear.Issue{}, lerr
		}
	} else if !canFallbackPlanLinkDirect(cmd, cerr) {
		return linear.Issue{}, cerr
	}
	_, lClient, err := directClientForIssue(ctx, acct, normKey)
	if err != nil {
		return linear.Issue{}, err
	}
	return lClient.GetIssue(ctx, normKey)
}

func newPlanIssueShowCmd() *cobra.Command {
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <issue-key>",
		Short: "Show details, edges, and ## Result for one issue",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			iss, err := getPlanIssueDaemonFirst(cmd, args[0], accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(iss, nil)
			}
			modeLabel := string(iss.ExecutionMode)
			if modeLabel == "" {
				if eff, src := linear.ResolveExecutionMode(iss, linear.ProjectPolicy{}); eff != "" && src == linear.ExecutionModeSourceIssue {
					modeLabel = string(eff)
				} else {
					modeLabel = "Choose execution mode (unset)"
				}
			}
			sink.Dataf("%s [%s] (%s · %s) — %s\n", iss.Identifier, iss.StateName, modeLabel, optionalColumn(iss.Repo), iss.Title)
			sink.Dataf("Mode: %s\n", modeLabel)
			sink.Dataf("URL: %s\n", iss.URL)
			if iss.MilestoneName != "" {
				sink.Dataf("Milestone: %s\n", iss.MilestoneName)
			}
			if iss.ParentKey != "" {
				sink.Dataf("Parent: %s\n", iss.ParentKey)
			}
			if len(iss.BlockedBy) > 0 {
				sink.Dataf("Blocked by: %s\n", strings.Join(iss.BlockedBy, ", "))
			}
			if len(iss.Blocks) > 0 {
				sink.Dataf("Blocks: %s\n", strings.Join(iss.Blocks, ", "))
			}
			if len(iss.Related) > 0 {
				sink.Dataf("Related: %s\n", strings.Join(iss.Related, ", "))
			}
			if iss.Result != nil {
				sink.Dataf("\n%s\n", iss.Result.Body)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanIssueCreateCmd() *cobra.Command {
	var title, kind, mode, repo, state, parentKey, desc, serverFlag, workspaceFlag, accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "create [<project-id-or-url>]",
		Short: "Create a plan issue (or sub-issue) in a Linear Project",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if strings.TrimSpace(title) == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("--title is required")))
			}
			normMode := ""
			if strings.TrimSpace(mode) != "" {
				em, merr := linear.ParseExecutionMode(mode)
				if merr != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(merr))
				}
				normMode = string(em)
			}
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			client, slug, _, err := resolvePlanTargetWithClient(cmd, argRef, serverFlag, workspaceFlag, accountFlag, true)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			created, err := client.CreatePlanIssue(cmd.Context(), slug, gridclient.PlanIssueCreateRequest{
				Title:  strings.TrimSpace(title),
				Kind:   kind,
				Mode:   normMode,
				Repo:   repo,
				State:  state,
				Parent: parentKey,
				Desc:   desc,
			}, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(created, nil)
			}
			sink.Dataf("created %s [%s] — %s (%s)\n", created.Identifier, created.StateName, created.Title, created.URL)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Issue title (required)")
	cmd.Flags().StringVar(&kind, "kind", "", "Plan kind label (build|research|prototype|decision|gate)")
	cmd.Flags().StringVar(&mode, "mode", "", "Execution mode label (fab|code|agent|operator|human)")
	cmd.Flags().StringVar(&repo, "repo", "", "Target hop repo label (e.g. hexokit)")
	cmd.Flags().StringVar(&state, "state", linear.StateBacklog, "Initial workflow state (default: Backlog)")
	cmd.Flags().StringVar(&parentKey, "parent", "", "Optional parent issue key (for multi-PR sub-issues)")
	cmd.Flags().StringVar(&desc, "desc", "", "Issue Markdown description")
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanIssueStateCmd() *cobra.Command {
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "state <issue-key> <state-name>",
		Short: "Transition an issue to a Linear workflow state",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			resp, err := client.SetPlanIssueState(cmd.Context(), "_", args[0], args[1], accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%s -> %s\n", resp.Issue, resp.State)
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanIssueCommentCmd() *cobra.Command {
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "comment <issue-key> <text | ->",
		Short: "Post a comment on an issue",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			text, err := readTextOrStdin(cmd, args[1])
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if strings.TrimSpace(text) == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("comment text must not be empty")))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			resp, err := client.CommentPlanIssue(cmd.Context(), "_", args[0], text, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("commented on %v (%v)\n", resp["issue"], resp["comment_id"])
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanIssueBlockCmd() *cobra.Command {
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "block <blocker-key> <blocked-key>",
		Short: "Add a `blocks` dependency edge from blocker to blocked",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			resp, err := client.BlockPlanIssue(cmd.Context(), "_", args[0], args[1], accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%v blocks %v\n", resp["blocker"], resp["blocked"])
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanIssueUnblockCmd() *cobra.Command {
	var accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "unblock <blocker-key> <blocked-key>",
		Short: "Remove a `blocks` dependency edge between two issues",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			resp, err := client.UnblockPlanIssue(cmd.Context(), "_", args[0], args[1], accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("removed blocks edge %v -> %v\n", resp["blocker"], resp["blocked"])
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid plan map update ---

func newPlanMapCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "map",
		Short: "Maintain the Linear Project Overview Map (Project.content)",
	}
	var decisionKey, gist, serverFlag, workspaceFlag, accountFlag string
	var asJSON bool
	updateCmd := &cobra.Command{
		Use:   "update [<project-id-or-url>]",
		Short: "Append or update a decision bullet under ## Decisions So Far",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if strings.TrimSpace(decisionKey) == "" || strings.TrimSpace(gist) == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("--decision and --gist are required")))
			}
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			client, slug, _, err := resolvePlanTargetWithClient(cmd, argRef, serverFlag, workspaceFlag, accountFlag, true)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			resp, err := client.UpdatePlanMap(cmd.Context(), slug, decisionKey, gist, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated ## Decisions So Far on %v with %v\n", resp["project_slug"], resp["decision"])
			return nil
		},
	}
	updateCmd.Flags().StringVar(&decisionKey, "decision", "", "Decision issue key (e.g. SHL-4)")
	updateCmd.Flags().StringVar(&gist, "gist", "", "One-line summary of the locked decision")
	updateCmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	updateCmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	updateCmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	updateCmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")

	cmd.AddCommand(updateCmd)
	return cmd
}

func finishPlanResult(sink outputSink, asJSON bool, result any, err error) error {
	if err != nil {
		var ce *gridclient.ClientError
		if errors.As(err, &ce) {
			return wrapGridClientErr(sink, asJSON, err)
		}
	}
	if asJSON {
		return sink.Envelope(result, err)
	}
	return err
}
