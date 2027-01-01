package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"

	"github.com/spf13/cobra"
)

func newGridCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grid",
		Short: "Operate the host Workspace, Pages, Tabs, and canonical addresses via Grid API v2",
		Long:  "Manage the singleton host Workspace, Pages, split Pane layouts, Tabs, canonical Tab addresses, and operation receipts over Grid API v2.",
	}
	cmd.AddCommand(
		newGridWorkspaceCmd(),
		newGridPageCmd(),
		newGridTabCmd(),
		newGridResolveCmd(),
		newGridOpCmd(),
	)
	wrapSubcommandArgs(cmd)
	return cmd
}

func wrapSubcommandArgs(cmd *cobra.Command) {
	for _, c := range cmd.Commands() {
		if c.Args != nil {
			c.Args = usageArgs(c.Args)
		}
		wrapSubcommandArgs(c)
	}
}

func resolveWorkspaceRev(cmd *cobra.Command, client *gridclient.Client, explicit bool, expectedRev int64) (int64, error) {
	if explicit {
		return expectedRev, nil
	}
	rec, err := client.GetWorkspace(cmdContext(cmd))
	if err != nil {
		return 0, err
	}
	if rec.Workspace == nil {
		return 0, fmt.Errorf("host workspace store state is %s: %s", rec.StoreState, rec.Error)
	}
	return rec.Workspace.Rev, nil
}

// resolveCurrentGridPageID resolves the owning Grid Page ID when invoked from
// inside a local Grid terminal (GMUX_SOCKET + GMUX_TERMINAL_ID).
func resolveCurrentGridPageID() string {
	if strings.TrimSpace(os.Getenv("GMUX_SOCKET")) == "" {
		return ""
	}
	termStr := strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID"))
	if termStr == "" {
		return ""
	}
	tid, err := strconv.ParseUint(termStr, 10, 64)
	if err != nil || tid == 0 {
		return ""
	}
	store, err := gridpages.OpenDefaultReadOnlyStore()
	if err != nil {
		return ""
	}
	defer func() { _ = store.Close() }()
	_, pg, _, found, err := store.ResolveTerminalOwner(nil, tid) //nolint:staticcheck // nil context handled by Store
	if err != nil || !found {
		return ""
	}
	return pg.ID
}

func opIDOrNew(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		return trimmed
	}
	if id, err := gridv2.NewOpID(); err == nil {
		return id
	}
	return ""
}

func buildV2NewTabSpec(kindStr, title, webURL, cwd, cmdLine, projectRef, section string, tags []string, color, marker, flair, noteText, role, owner, agentPreset, planKey, planIssue string) (gridv2.NewTabSpec, error) {
	if kindStr == "" {
		switch {
		case webURL != "":
			kindStr = gridv2.TabWebview.String()
		case projectRef != "":
			kindStr = gridv2.TabPlan.String()
		case section != "":
			kindStr = gridv2.TabSettings.String()
		default:
			kindStr = gridv2.TabTerminal.String()
		}
	}
	kind, err := gridv2.ParseTabKind(kindStr)
	if err != nil {
		return gridv2.NewTabSpec{}, usageError(err)
	}
	if title == "" {
		switch kind {
		case gridv2.TabTerminal:
			title = "Terminal"
		case gridv2.TabWebview:
			title = webURL
			if title == "" {
				title = "Web"
			}
		case gridv2.TabPlan:
			title = projectRef
			if title == "" {
				title = "Plan"
			}
		case gridv2.TabSettings:
			title = "Settings"
		}
	}

	var note *gridv2.TabNote
	if strings.TrimSpace(noteText) != "" {
		note = &gridv2.TabNote{Text: strings.TrimSpace(noteText)}
	}

	spec := gridv2.NewTabSpec{
		Kind:        kind,
		Title:       title,
		Tags:        tags,
		Color:       color,
		Marker:      marker,
		Flair:       flair,
		Note:        note,
		Role:        role,
		Owner:       owner,
		AgentPreset: agentPreset,
		PlanKey:     planKey,
		PlanIssue:   planIssue,
	}

	//exhaustive:enforce
	switch kind {
	case gridv2.TabTerminal:
		var argv []string
		if strings.TrimSpace(cmdLine) != "" {
			argv = []string{"/bin/sh", "-c", cmdLine}
		}
		if cwd != "" || len(argv) > 0 {
			spec.Terminal = &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  cwd,
					Argv: argv,
				},
			}
		} else {
			spec.Terminal = &gridv2.TerminalTabSpec{}
		}
	case gridv2.TabWebview:
		if strings.TrimSpace(webURL) == "" {
			return gridv2.NewTabSpec{}, usageError(errors.New("--url is required for webview tabs"))
		}
		spec.Webview = &gridv2.WebviewTabSpec{URL: strings.TrimSpace(webURL)}
	case gridv2.TabPlan:
		if strings.TrimSpace(projectRef) == "" {
			return gridv2.NewTabSpec{}, usageError(errors.New("--project is required for plan tabs"))
		}
		spec.Plan = &gridv2.PlanTabSpec{ProjectRef: strings.TrimSpace(projectRef)}
	case gridv2.TabSettings:
		spec.Settings = &gridv2.SettingsTabSpec{Section: strings.TrimSpace(section)}
	}
	return spec, nil
}

// resolveTabTargetAndClient accepts either a bare tab_<12> (targeting the
// active CLI host) or a canonical HTTPS Tab URL https://<fqdn>[:port]/tab_<12>
// (strictly matching a registered host origin without falling back to an
// unrelated active/default host).
func resolveTabTargetAndClient(cmd *cobra.Command, raw string) (string, *gridclient.Client, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, usageError(errors.New("tab ID (tab_<12>) or canonical HTTPS Tab URL is required"))
	}
	if err := rejectForbiddenLegacyID(trimmed); err != nil {
		return "", nil, err
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "grid://") {
		return "", nil, usageError(errors.New("grid:// launcher URLs are not shareable addresses; use https://<fqdn>[:port]/tab_<12> or bare tab_<12>"))
	}
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		parsedOrigin, parsedTabID, err := gridv2.ParseCanonicalTabURL(trimmed)
		if err != nil {
			return "", nil, usageError(err)
		}

		// Load hosts.yaml once for strict origin matching and --host canonical_url lookup.
		var hostsFile hosts.File
		var hasHostsFile bool
		if hPath, herr := hostsPathFn(); herr == nil {
			if hf, lerr := hosts.Load(hPath); lerr == nil {
				hostsFile = hf
				hasHostsFile = true
			}
		}

		// If --host was explicitly passed, verify it matches the canonical URL origin.
		if cmd != nil && cmd.Flags().Changed(hostFlagName) {
			client, cerr := resolveGridClient(cmd)
			if cerr != nil {
				return "", nil, cerr
			}
			normTarget, nerr := hosts.NormalizeOrigin(client.Target().Origin)
			if nerr == nil && normTarget == parsedOrigin {
				return parsedTabID, client, nil
			}
			// Loopback --host URLs (e.g. local daemon or test server) may own a
			// registered HTTPS CanonicalOrigin; verify explicitly on the workspace.
			if isLoopbackHTTPOrigin(client.Target().Origin) {
				if ws, werr := client.GetWorkspace(cmdContext(cmd)); werr == nil && ws.Workspace != nil && ws.Workspace.CanonicalOrigin == parsedOrigin {
					return parsedTabID, client, nil
				}
			}
			return "", nil, usageError(fmt.Errorf("canonical URL origin %q does not match --host %q", parsedOrigin, client.Target().Origin))
		}

		// Match strictly against registered hosts in hosts.yaml by normalized url.
		if hasHostsFile {
			if h := hostsFile.FindByURL(parsedOrigin); h != nil {
				return parsedTabID, gridclient.New(gridclient.Options{
					Target: gridclient.Target{
						Source: gridclient.TargetSourceFlag,
						HostID: h.HostID,
						Name:   hostsFile.DisplayName(*h),
						Origin: h.URL,
					},
					HTTPClient:      gridHTTPClientFn(),
					TransportClient: cliTransportClientFn(),
					TLSClientConfig: cliTLSConfigFn(),
					RequestTimeout:  gridClientTimeoutFn(),
				}), nil
			}
		}

		// Only when no default_host (or unresolved legacy default) redirects away
		// from the local daemon, check whether the local daemon itself owns this
		// canonical origin (discovering localhost separately).
		if !hasHostsFile || (strings.TrimSpace(hostsFile.DefaultHost) == "" && strings.TrimSpace(hostsFile.LegacyDefaultName) == "") {
			localOrigin := resolveOrigin(cmdContext(cmd))
			localClient := gridclient.New(gridclient.Options{
				Target: gridclient.Target{
					Source: gridclient.TargetSourceLocal,
					Name:   "local",
					Origin: localOrigin,
				},
				HTTPClient:      gridHTTPClientFn(),
				TransportClient: cliTransportClientFn(),
				TLSClientConfig: cliTLSConfigFn(),
				RequestTimeout:  gridClientTimeoutFn(),
			})
			if ws, werr := localClient.GetWorkspace(cmdContext(cmd)); werr == nil && ws.Workspace != nil && ws.Workspace.CanonicalOrigin == parsedOrigin {
				return parsedTabID, localClient, nil
			}
		}

		return "", nil, fmt.Errorf("unregistered canonical URL origin %q: no matching host in hosts.yaml (register with 'grid hosts add' or pass matching --host)", parsedOrigin)
	}

	if err := gridv2.ValidateTabID(trimmed); err != nil {
		return "", nil, usageError(err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return "", nil, err
	}
	return trimmed, client, nil
}

func isLoopbackHTTPOrigin(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://127.0.0.1:") ||
		lower == "http://127.0.0.1" ||
		strings.HasPrefix(lower, "http://localhost:") ||
		lower == "http://localhost" ||
		strings.HasPrefix(lower, "http://[::1]:") ||
		lower == "http://[::1]"
}

func rejectForbiddenLegacyID(raw string) error {
	for _, prefix := range []string{"ws_", "stk_", "sfc_", "res_", "pane_"} {
		if strings.HasPrefix(raw, prefix) {
			return usageError(fmt.Errorf("legacy/internal identifier %q is not supported in Grid Pages API v2; use public tab_<12> or pg_<12> IDs", raw))
		}
	}
	return nil
}

// --- grid grid workspace ---

func newGridWorkspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "workspace",
		Aliases: []string{"ws"},
		Short:   "Inspect and update the singleton host Workspace",
	}
	cmd.AddCommand(
		newGridWorkspaceShowCmd(),
		newGridWorkspaceUpdateCmd(),
		newGridWorkspaceSelectCmd(),
	)
	return cmd
}

func newGridWorkspaceShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "show [--json]",
		Short:        "Show the reconciled host Workspace, Pages, Tabs, selection, plan bindings, and engine health",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rec, err := client.GetWorkspace(cmdContext(cmd))
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(rec, nil)
			}
			ws := rec.Workspace
			if ws == nil {
				sink.Dataf("store_state: %s (%s)\n", rec.StoreState, rec.Error)
				return nil
			}
			sink.Dataf("host_id: %s  name: %s  rev: %d  engine: %s\n", ws.HostID, ws.Name, ws.Rev, rec.Engine.Status)
			if ws.CanonicalOrigin != "" {
				sink.Dataf("origin:  %s\n", ws.CanonicalOrigin)
			}
			if len(ws.PageOrder) > 0 {
				w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
				fmt.Fprintln(w, "PAGE\tTITLE\tTABS\tFOCUSED")
				for _, pgID := range ws.PageOrder {
					pg := ws.Pages[pgID]
					pgTitle := gridv2.ResolvePageDisplayTitle(pg, *ws, rec.Tabs)
					fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", pg.ID, pgTitle, len(gridv2.AllTabIDs(pg.Layout)), pg.FocusedTabID)
				}
				_ = w.Flush()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceUpdateCmd() *cobra.Command {
	var (
		name         string
		defaultCwd   string
		agentPreset  string
		operatorRoot string
		expectedRev  int64
		opID         string
		asJSON       bool
	)
	cmd := &cobra.Command{
		Use:          "update [--name ...] [--cwd ...] [--agent-preset ...] [--operator-root ...]",
		Short:        "Update singleton host Workspace metadata",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridv2.UpdateWorkspaceReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
			}
			if cmd.Flags().Changed("name") {
				req.Name = &name
			}
			if cmd.Flags().Changed("cwd") {
				req.DefaultCwd = &defaultCwd
			}
			if cmd.Flags().Changed("agent-preset") {
				req.AgentPreset = &agentPreset
			}
			if cmd.Flags().Changed("operator-root") {
				req.OperatorRoot = &operatorRoot
			}
			resp, err := client.UpdateWorkspace(cmdContext(cmd), req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated %s (rev %d)\n", resp.Workspace.HostID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Display name")
	cmd.Flags().StringVar(&defaultCwd, "cwd", "", "Default working directory")
	cmd.Flags().StringVar(&agentPreset, "agent-preset", "", "Default agent preset")
	cmd.Flags().StringVar(&operatorRoot, "operator-root", "", "Default operator root directory")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceSelectCmd() *cobra.Command {
	var (
		pageID      string
		tabID       string
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "select [--page <pg_id>] [--tab <tab_id>]",
		Short:        "Update host-scoped Page/Tab selection",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			if pageID == "" && tabID == "" {
				return wrapGridClientErr(sink, asJSON, usageError(errors.New("at least one of --page or --tab is required")))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.Select(cmdContext(cmd), gridv2.SelectReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				PageID:      pageID,
				TabID:       tabID,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("selected page=%s tab=%s (rev %d)\n", resp.Selection.SelectedPageID, resp.Selection.FocusedTabID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&pageID, "page", "", "Page ID (pg_<12>)")
	cmd.Flags().StringVar(&tabID, "tab", "", "Tab ID (tab_<12>)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid page ---

func newGridPageCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "page",
		Aliases: []string{"pg"},
		Short:   "Create, list, update, reorder, resize, and close Pages",
	}
	cmd.AddCommand(
		newGridPageListCmd(),
		newGridPageCreateCmd(),
		newGridPageUpdateCmd(),
		newGridPageOrderCmd(),
		newGridPageWeightsCmd(),
		newGridPageCloseCmd(),
	)
	return cmd
}

func newGridPageListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "list [--json]",
		Aliases:      []string{"ls"},
		Short:        "List Pages on the host Workspace",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rec, err := client.GetWorkspace(cmdContext(cmd))
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if rec.Workspace == nil {
				return wrapGridClientErr(sink, asJSON, fmt.Errorf("workspace unavailable (%s)", rec.StoreState))
			}
			pages := make([]gridv2.Page, 0, len(rec.Workspace.PageOrder))
			for _, id := range rec.Workspace.PageOrder {
				if pg, ok := rec.Workspace.Pages[id]; ok {
					pages = append(pages, pg)
				}
			}
			if asJSON {
				return sink.Envelope(map[string]any{
					"host_id":   rec.Workspace.HostID,
					"rev":       rec.Workspace.Rev,
					"selection": rec.Selection,
					"pages":     pages,
				}, nil)
			}
			w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
			fmt.Fprintln(w, "PAGE\tTITLE\tTABS\tFOCUSED")
			for _, pg := range pages {
				pgTitle := gridv2.ResolvePageDisplayTitle(pg, *rec.Workspace, rec.Tabs)
				fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", pg.ID, pgTitle, len(gridv2.AllTabIDs(pg.Layout)), pg.FocusedTabID)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridPageCreateCmd() *cobra.Command {
	var (
		title       string
		tabTitle    string
		kind        string
		webURL      string
		cwd         string
		cmdLine     string
		projectRef  string
		section     string
		tags        []string
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "create [--title ...] [--kind terminal|webview|plan|settings] [--cwd ...] [--url ...] [--project ...] [--json]",
		Short:        "Create a new solo Page with one initial Tab",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			if tabTitle == "" {
				tabTitle = title
			}
			spec, err := buildV2NewTabSpec(kind, tabTitle, webURL, cwd, cmdLine, projectRef, section, tags, "", "", "", "", "", "", "", "", "")
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.CreatePage(cmdContext(cmd), gridv2.CreatePageReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Title:       title,
				Tab:         spec,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%s %s %s\n", resp.Page.ID, resp.Tab.ID, resp.Tab.Address().Display())
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Page title")
	cmd.Flags().StringVar(&tabTitle, "tab-title", "", "Initial Tab title (defaults to --title)")
	cmd.Flags().StringVar(&kind, "kind", "", "Initial Tab kind (terminal|webview|plan|settings)")
	cmd.Flags().StringVar(&webURL, "url", "", "Webview URL")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Terminal working directory")
	cmd.Flags().StringVar(&cmdLine, "cmd", "", "Terminal command string")
	cmd.Flags().StringVar(&projectRef, "project", "", "Plan project_ref")
	cmd.Flags().StringVar(&section, "section", "", "Settings section")
	cmd.Flags().StringArrayVar(&tags, "tag", nil, "Tab tag (repeatable)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridPageUpdateCmd() *cobra.Command {
	var (
		title       string
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "update <pg_id> --title <title> [--json]",
		Short:        "Update Page metadata",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			pageID := strings.TrimSpace(args[0])
			if err := gridv2.ValidatePageID(pageID); err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridv2.UpdatePageReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
			}
			if cmd.Flags().Changed("title") {
				req.Title = &title
			}
			resp, err := client.UpdatePage(cmdContext(cmd), pageID, req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated %s (rev %d)\n", resp.Page.ID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "New Page title")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridPageOrderCmd() *cobra.Command {
	var (
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "order <pg_id>... [--json]",
		Short:        "Reorder Pages in workspace.page_order",
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			for _, id := range args {
				if err := gridv2.ValidatePageID(id); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.ReorderPages(cmdContext(cmd), gridv2.ReorderPagesReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				PageOrder:   args,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("reordered %d pages (rev %d)\n", len(resp.Workspace.PageOrder), resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridPageWeightsCmd() *cobra.Command {
	var (
		pathRaw     string
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "weights <pg_id> <w1> <w2>... [--path 0,1] [--json]",
		Short:        "Update split weights on a Page layout tree",
		Args:         cobra.MinimumNArgs(3),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			pageID := strings.TrimSpace(args[0])
			if err := gridv2.ValidatePageID(pageID); err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			weights := make([]float64, 0, len(args)-1)
			for _, raw := range args[1:] {
				v, err := strconv.ParseFloat(raw, 64)
				if err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("invalid weight %q: %w", raw, err)))
				}
				weights = append(weights, v)
			}
			var path []int
			if strings.TrimSpace(pathRaw) != "" {
				for _, seg := range strings.Split(pathRaw, ",") {
					idx, err := strconv.Atoi(strings.TrimSpace(seg))
					if err != nil || idx < 0 {
						return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("invalid path index %q", seg)))
					}
					path = append(path, idx)
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.SetSplitWeights(cmdContext(cmd), pageID, gridv2.SetSplitWeightsReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Path:        path,
				Weights:     weights,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated weights on %s (rev %d)\n", resp.Page.ID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&pathRaw, "path", "", "Comma-separated split child indices (empty = root split)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridPageCloseCmd() *cobra.Command {
	var (
		confirmActive bool
		expectedRev   int64
		opID          string
		asJSON        bool
	)
	cmd := &cobra.Command{
		Use:          "close <pg_id> [--confirm-active-work] [--json]",
		Short:        "Explicitly close a Page and all its Tabs (terminates terminals, clears bindings, retires IDs)",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			pageID := strings.TrimSpace(args[0])
			if err := gridv2.ValidatePageID(pageID); err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.ClosePage(cmdContext(cmd), pageID, gridv2.ClosePageReq{
				ExpectedRev:       rev,
				OpID:              opIDOrNew(opID),
				ConfirmActiveWork: confirmActive,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("closed %s (%d tabs, rev %d)\n", resp.ClosedPageID, len(resp.ClosedTabIDs), resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().BoolVar(&confirmActive, "confirm-active-work", false, "Confirm terminating active terminal work")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid tab ---

func newGridTabCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tab",
		Short: "Create, list, show, update, split, move, close, respawn, and restore Tabs",
	}
	cmd.AddCommand(
		newGridTabListCmd(),
		newGridTabShowCmd(),
		newGridTabCreateCmd(),
		newGridTabUpdateCmd(),
		newGridTabSplitCmd(),
		newGridTabMoveCmd(),
		newGridTabCloseCmd(),
		newGridTabRespawnCmd(),
		newGridTabRestoreCmd(),
	)
	return cmd
}

func newGridTabListCmd() *cobra.Command {
	var (
		pageFilter string
		asJSON     bool
	)
	cmd := &cobra.Command{
		Use:          "list [--page <pg_id>] [--json]",
		Aliases:      []string{"ls"},
		Short:        "List Tabs on the host Workspace (or one Page)",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			if pageFilter != "" {
				if err := gridv2.ValidatePageID(pageFilter); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rec, err := client.GetWorkspace(cmdContext(cmd))
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if rec.Workspace == nil {
				return wrapGridClientErr(sink, asJSON, fmt.Errorf("workspace unavailable (%s)", rec.StoreState))
			}
			var tabs []gridv2.ReconciledTab
			for _, pgID := range rec.Workspace.PageOrder {
				if pageFilter != "" && pgID != pageFilter {
					continue
				}
				pg := rec.Workspace.Pages[pgID]
				for _, tid := range gridv2.AllTabIDs(pg.Layout) {
					if rt, ok := rec.Tabs[tid]; ok {
						tabs = append(tabs, rt)
					}
				}
			}
			if asJSON {
				return sink.Envelope(map[string]any{
					"host_id": rec.Workspace.HostID,
					"rev":     rec.Workspace.Rev,
					"tabs":    tabs,
				}, nil)
			}
			w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
			fmt.Fprintln(w, "TAB\tPAGE\tKIND\tSTATE\tTITLE\tADDRESS")
			for _, rt := range tabs {
				addr := rt.Tab.Address().Display()
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", rt.Tab.ID, rt.Tab.PageID, rt.Tab.Kind, rt.State, rt.Tab.Title, addr)
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&pageFilter, "page", "", "Filter to one Page ID (pg_<12>)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "show <tab_id|canonical_url> [--json]",
		Short:        "Show one reconciled Tab by bare tab_<12> or canonical HTTPS URL",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rt, err := client.GetTab(cmdContext(cmd), tabID)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(rt, nil)
			}
			sink.Dataf("%s  page=%s  kind=%s  state=%s  title=%q  address=%s\n",
				rt.Tab.ID, rt.Tab.PageID, rt.Tab.Kind, rt.State, rt.Tab.Title, rt.Tab.Address().Display())
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabCreateCmd() *cobra.Command {
	var (
		pageID      string
		solo        bool
		focused     bool
		anchorTabID string
		index       int
		title       string
		kind        string
		webURL      string
		cwd         string
		cmdLine     string
		projectRef  string
		section     string
		tags        []string
		color       string
		marker      string
		flair       string
		noteText    string
		role        string
		owner       string
		agentPreset string
		planKey     string
		planIssue   string
		noFocus     bool
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "create [--page <pg_id> | --solo | --focused | --anchor <tab_id>] [--title ...] [--kind terminal|webview|plan|settings] [--cwd ...] [--cmd ...] [--url ...] [--project ...] [--json]",
		Short:        "Create a Tab (defaults to deterministic top-left placement on target/selected Page)",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			spec, err := buildV2NewTabSpec(kind, title, webURL, cwd, cmdLine, projectRef, section, tags, color, marker, flair, noteText, role, owner, agentPreset, planKey, planIssue)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rec, err := client.GetWorkspace(cmdContext(cmd))
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if rec.Workspace == nil {
				return wrapGridClientErr(sink, asJSON, fmt.Errorf("workspace unavailable (%s)", rec.StoreState))
			}
			rev := rec.Workspace.Rev
			if cmd.Flags().Changed("expected-rev") {
				rev = expectedRev
			}

			var placement gridv2.TabPlacement
			switch {
			case solo:
				placement = gridv2.TabPlacement{Mode: gridv2.PlacementSolo}
			case anchorTabID != "":
				if err := gridv2.ValidateTabID(anchorTabID); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
				placement = gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: anchorTabID}
			case focused:
				targetPG := pageID
				if targetPG == "" {
					targetPG = pickDefaultPageID(rec.Workspace)
				}
				if targetPG == "" {
					placement = gridv2.TabPlacement{Mode: gridv2.PlacementSolo}
				} else {
					placement = gridv2.TabPlacement{Mode: gridv2.PlacementFocused, PageID: targetPG}
				}
			default:
				// CLI & agent launches default to deterministic top_left placement on
				// the explicit --page, else the selected/first Page, else solo if empty.
				targetPG := pageID
				if targetPG != "" {
					if err := gridv2.ValidatePageID(targetPG); err != nil {
						return wrapGridClientErr(sink, asJSON, usageError(err))
					}
				} else {
					targetPG = pickDefaultPageID(rec.Workspace)
				}
				if targetPG == "" {
					placement = gridv2.TabPlacement{Mode: gridv2.PlacementSolo}
				} else {
					placement = gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: targetPG}
				}
			}
			if cmd.Flags().Changed("index") {
				idx := index
				placement.Index = &idx
			}
			if noFocus {
				f := false
				placement.Focus = &f
			}

			resp, err := client.CreateTab(cmdContext(cmd), gridv2.CreateTabReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Placement:   placement,
				Tab:         spec,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%s %s %s\n", resp.Tab.ID, resp.Page.ID, resp.Tab.Address().Display())
			return nil
		},
	}
	cmd.Flags().StringVar(&pageID, "page", "", "Target Page ID (pg_<12>) for top-left placement")
	cmd.Flags().BoolVar(&solo, "solo", false, "Create a new solo Page for this Tab")
	cmd.Flags().BoolVar(&focused, "focused", false, "Place in Page's focused Pane instead of top-left")
	cmd.Flags().StringVar(&anchorTabID, "anchor", "", "Place in the Pane containing anchor Tab ID (tab_<12>)")
	cmd.Flags().IntVar(&index, "index", 0, "Insertion index within target Pane")
	cmd.Flags().StringVar(&title, "title", "", "Tab title")
	cmd.Flags().StringVar(&kind, "kind", "", "Tab kind (terminal|webview|plan|settings)")
	cmd.Flags().StringVar(&webURL, "url", "", "Webview URL")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Terminal working directory")
	cmd.Flags().StringVar(&cmdLine, "cmd", "", "Terminal command string")
	cmd.Flags().StringVar(&projectRef, "project", "", "Plan project_ref")
	cmd.Flags().StringVar(&section, "section", "", "Settings section")
	cmd.Flags().StringArrayVar(&tags, "tag", nil, "Tab tag (repeatable)")
	cmd.Flags().StringVar(&color, "color", "", "Tab color token")
	cmd.Flags().StringVar(&marker, "marker", "", "Tab marker")
	cmd.Flags().StringVar(&flair, "flair", "", "Tab flair")
	cmd.Flags().StringVar(&noteText, "note", "", "Tab note text")
	cmd.Flags().StringVar(&role, "role", "", "Tab role")
	cmd.Flags().StringVar(&owner, "owner", "", "Tab owner")
	cmd.Flags().StringVar(&agentPreset, "agent-preset", "", "Tab agent preset")
	cmd.Flags().StringVar(&planKey, "plan-key", "", "Qualified plan_key (<org>:<project>)")
	cmd.Flags().StringVar(&planIssue, "plan-issue", "", "Plan issue key (e.g. SHL-206)")
	cmd.Flags().BoolVar(&noFocus, "no-focus", false, "Do not steal focus when creating Tab")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func pickDefaultPageID(ws *gridv2.WorkspaceDoc) string {
	if ws == nil {
		return ""
	}
	if ws.SelectedPageID != "" {
		if _, ok := ws.Pages[ws.SelectedPageID]; ok {
			return ws.SelectedPageID
		}
	}
	if len(ws.PageOrder) > 0 {
		return ws.PageOrder[0]
	}
	return ""
}

func newGridTabUpdateCmd() *cobra.Command {
	var (
		title       string
		tags        []string
		color       string
		marker      string
		flair       string
		noteText    string
		clearNote   bool
		webURL      string
		section     string
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "update <tab_id|canonical_url> [--title ...] [--url ...] [--section ...] [--json]",
		Short:        "Partial-merge update of mutable Tab metadata and kind fields",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridv2.UpdateTabReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				ClearNote:   clearNote,
			}
			if cmd.Flags().Changed("title") {
				req.Title = &title
			}
			if cmd.Flags().Changed("tag") {
				tCopy := append([]string(nil), tags...)
				req.Tags = &tCopy
			}
			if cmd.Flags().Changed("color") {
				req.Color = &color
			}
			if cmd.Flags().Changed("marker") {
				req.Marker = &marker
			}
			if cmd.Flags().Changed("flair") {
				req.Flair = &flair
			}
			if cmd.Flags().Changed("note") {
				req.Note = &gridv2.TabNote{Text: noteText}
			}
			if cmd.Flags().Changed("url") {
				req.WebviewURL = &webURL
			}
			if cmd.Flags().Changed("section") {
				req.Section = &section
			}
			resp, err := client.UpdateTab(cmdContext(cmd), tabID, req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated %s (rev %d)\n", resp.Tab.ID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Tab title")
	cmd.Flags().StringArrayVar(&tags, "tag", nil, "Tab tags (replaces list)")
	cmd.Flags().StringVar(&color, "color", "", "Tab color token")
	cmd.Flags().StringVar(&marker, "marker", "", "Tab marker")
	cmd.Flags().StringVar(&flair, "flair", "", "Tab flair")
	cmd.Flags().StringVar(&noteText, "note", "", "Tab note text")
	cmd.Flags().BoolVar(&clearNote, "clear-note", false, "Clear Tab note")
	cmd.Flags().StringVar(&webURL, "url", "", "Webview URL (webview Tabs only)")
	cmd.Flags().StringVar(&section, "section", "", "Settings section (settings Tabs only)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabSplitCmd() *cobra.Command {
	var (
		dirStr      string
		sideStr     string
		ratio       float64
		title       string
		kind        string
		webURL      string
		cwd         string
		cmdLine     string
		projectRef  string
		section     string
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "split <tab_id|canonical_url> [--dir h|v] [--side before|after] [--ratio 0.5] [--kind ...] [--json]",
		Short:        "Split the Pane containing a Tab and place a new Tab in the sibling Pane",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			dir, err := gridv2.ParseSplitDir(dirStr)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			side, err := gridv2.ParseSplitSide(sideStr)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			spec, err := buildV2NewTabSpec(kind, title, webURL, cwd, cmdLine, projectRef, section, nil, "", "", "", "", "", "", "", "", "")
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridv2.SplitTabReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Dir:         dir,
				Side:        side,
				Tab:         spec,
			}
			if cmd.Flags().Changed("ratio") {
				rVal := ratio
				req.Ratio = &rVal
			}
			resp, err := client.SplitTab(cmdContext(cmd), tabID, req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%s %s %s\n", resp.Tab.ID, resp.Page.ID, resp.Tab.Address().Display())
			return nil
		},
	}
	cmd.Flags().StringVar(&dirStr, "dir", "h", "Split direction (h|v)")
	cmd.Flags().StringVar(&sideStr, "side", "after", "Placement side (before|after)")
	cmd.Flags().Float64Var(&ratio, "ratio", 0.5, "Split ratio in (0,1)")
	cmd.Flags().StringVar(&title, "title", "", "New Tab title")
	cmd.Flags().StringVar(&kind, "kind", "", "New Tab kind (terminal|webview|plan|settings)")
	cmd.Flags().StringVar(&webURL, "url", "", "Webview URL")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Terminal working directory")
	cmd.Flags().StringVar(&cmdLine, "cmd", "", "Terminal command string")
	cmd.Flags().StringVar(&projectRef, "project", "", "Plan project_ref")
	cmd.Flags().StringVar(&section, "section", "", "Settings section")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabMoveCmd() *cobra.Command {
	var (
		modeStr      string
		targetPageID string
		targetTabID  string
		targetHostID string
		index        int
		dirStr       string
		sideStr      string
		ratio        float64
		pageTitle    string
		expectedRev  int64
		opID         string
		asJSON       bool
	)
	cmd := &cobra.Command{
		Use:          "move <tab_id|canonical_url> --mode new_page|page_top_left|tab_pane|split_tab [--page <pg_id>] [--target-tab <tab_id>] [--json]",
		Short:        "Move a Tab on the same host (layout-only; preserves tab_<12>, live terminal, and plan/operator bindings)",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			mode, err := gridv2.ParseTabMoveMode(modeStr)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			target := gridv2.TabMoveTarget{
				Mode:         mode,
				TargetPageID: targetPageID,
				TargetTabID:  targetTabID,
				PageTitle:    pageTitle,
			}
			if cmd.Flags().Changed("index") {
				idx := index
				target.Index = &idx
			}
			if dirStr != "" {
				d, derr := gridv2.ParseSplitDir(dirStr)
				if derr != nil {
					return wrapGridClientErr(sink, asJSON, usageError(derr))
				}
				target.Dir = d
			}
			if sideStr != "" {
				sd, serr := gridv2.ParseSplitSide(sideStr)
				if serr != nil {
					return wrapGridClientErr(sink, asJSON, usageError(serr))
				}
				target.Side = sd
			}
			if cmd.Flags().Changed("ratio") {
				rVal := ratio
				target.Ratio = &rVal
			}
			resp, err := client.MoveTab(cmdContext(cmd), tabID, gridv2.MoveTabReq{
				ExpectedRev:  rev,
				OpID:         opIDOrNew(opID),
				TargetHostID: targetHostID,
				Target:       target,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sourceSuffix := ""
			if resp.SourcePageRemoved {
				sourceSuffix = " (removed)"
			}
			replaySuffix := ""
			if resp.IdempotentReplay {
				replaySuffix = ", replay"
			}
			sink.Dataf("moved %s: %s%s -> %s (%s, rev %d%s)\n",
				resp.Tab.ID, resp.SourcePageID, sourceSuffix, resp.TargetPageID, resp.Tab.Address().Display(), resp.Workspace.Rev, replaySuffix)
			return nil
		},
	}
	cmd.Flags().StringVar(&modeStr, "mode", "page_top_left", "Move mode (new_page|page_top_left|tab_pane|split_tab)")
	cmd.Flags().StringVar(&targetPageID, "page", "", "Target Page ID (for page_top_left)")
	cmd.Flags().StringVar(&targetTabID, "target-tab", "", "Target Tab ID (for tab_pane or split_tab)")
	cmd.Flags().StringVar(&targetHostID, "target-host", "", "Optional target host ID (must equal current host_id; cross-host fails with 422)")
	cmd.Flags().IntVar(&index, "index", 0, "Insertion index within target Pane")
	cmd.Flags().StringVar(&dirStr, "dir", "", "Split direction for split_tab (h|v)")
	cmd.Flags().StringVar(&sideStr, "side", "", "Split side for split_tab (before|after)")
	cmd.Flags().Float64Var(&ratio, "ratio", 0.5, "Split ratio for split_tab")
	cmd.Flags().StringVar(&pageTitle, "page-title", "", "New Page title for new_page")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabCloseCmd() *cobra.Command {
	var (
		confirmActive bool
		expectedRev   int64
		opID          string
		asJSON        bool
	)
	cmd := &cobra.Command{
		Use:          "close <tab_id|canonical_url> [--confirm-active-work] [--json]",
		Short:        "Explicitly close a Tab (no detach; terminates terminal, clears bindings atomically, retires ID)",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.CloseTab(cmdContext(cmd), tabID, gridv2.CloseTabReq{
				ExpectedRev:       rev,
				OpID:              opIDOrNew(opID),
				ConfirmActiveWork: confirmActive,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("closed %s (rev %d)\n", resp.ClosedTabID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().BoolVar(&confirmActive, "confirm-active-work", false, "Confirm terminating active terminal work")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabRespawnCmd() *cobra.Command {
	var (
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "respawn <tab_id|canonical_url> [--json]",
		Short:        "Explicitly respawn a lost or exited terminal Tab preserving its ID and layout placement",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.RespawnTab(cmdContext(cmd), tabID, gridv2.RespawnTabReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("respawned %s (rev %d)\n", resp.Tab.ID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabRestoreCmd() *cobra.Command {
	var (
		all         bool
		resume      bool
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "restore [--all | <tab_id>...] [--resume] [--json]",
		Short:        "Restore lost or exited terminal Tabs in bulk (preserving IDs, layouts, cwds, and Operator bindings)",
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if all && len(args) > 0 {
				return wrapGridClientErr(sink, asJSON, usageError(errors.New("pass either --all or explicit tab IDs, not both")))
			}
			if !all && len(args) == 0 {
				return wrapGridClientErr(sink, asJSON, usageError(errors.New("specify --all or one or more tab IDs (tab_<12>)")))
			}

			var (
				client *gridclient.Client
				tabIDs []string
				rev    int64
				err    error
			)

			if all {
				client, err = resolveGridClient(cmd)
				if err != nil {
					return wrapGridClientErr(sink, asJSON, err)
				}
				rec, err := client.GetWorkspace(cmdContext(cmd))
				if err != nil {
					return wrapGridClientErr(sink, asJSON, err)
				}
				if rec.Workspace == nil {
					return wrapGridClientErr(sink, asJSON, fmt.Errorf("host workspace store state is %s: %s", rec.StoreState, rec.Error))
				}
				for _, pgID := range rec.Workspace.PageOrder {
					pg := rec.Workspace.Pages[pgID]
					for _, tid := range gridv2.AllTabIDs(pg.Layout) {
						rt, ok := rec.Tabs[tid]
						if !ok || rt.Kind != gridv2.TabTerminal || rt.Terminal == nil || !rt.Terminal.Restorable {
							continue
						}
						tabIDs = append(tabIDs, tid)
					}
				}
				if len(tabIDs) == 0 {
					if asJSON {
						return sink.Envelope(gridv2.RespawnTabsBatchResp{
							Workspace: *rec.Workspace,
							Selection: rec.Selection,
							Results:   []gridv2.RespawnTabBatchResult{},
						}, nil)
					}
					sink.Dataf("no lost terminals to restore\n")
					return nil
				}
				rev = rec.Workspace.Rev
				if cmd.Flags().Changed("expected-rev") {
					rev = expectedRev
				}
			} else {
				tabIDs = make([]string, 0, len(args))
				for _, raw := range args {
					tid, c, terr := resolveTabTargetAndClient(cmd, raw)
					if terr != nil {
						return wrapGridClientErr(sink, asJSON, terr)
					}
					if client == nil {
						client = c
					} else if c.Target().Origin != client.Target().Origin {
						return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("tab targets span multiple hosts (%s and %s); restore one host at a time", client.Target().Origin, c.Target().Origin)))
					}
					tabIDs = append(tabIDs, tid)
				}
				rev, err = resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
				if err != nil {
					return wrapGridClientErr(sink, asJSON, err)
				}
			}

			resp, err := client.RespawnTabsBatch(cmdContext(cmd), gridv2.RespawnTabsBatchReq{
				ExpectedRev:  rev,
				OpID:         opIDOrNew(opID),
				TabIDs:       tabIDs,
				ResumeAgents: resume,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}

			w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
			fmt.Fprintln(w, "TAB\tSTATUS\tCWD\tDETAIL")
			for _, r := range resp.Results {
				cwd := r.Cwd
				if cwd == "" {
					cwd = "-"
				}
				detail := "-"
				//exhaustive:enforce
				switch r.Status {
				case gridv2.BatchRespawnRespawned:
					if r.ResumedAgent != nil {
						detail = "resumed " + r.ResumedAgent.SessionRef
					} else if r.ResumeSkipped != "" {
						detail = "resume skipped: " + r.ResumeSkipped
					}
				case gridv2.BatchRespawnSkipped:
					if r.Reason != "" {
						detail = r.Reason
					}
				case gridv2.BatchRespawnError:
					if r.Error != "" {
						detail = r.Error
					}
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.TabID, r.Status, cwd, detail)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Restore all lost or exited terminal Tabs on the target host")
	cmd.Flags().BoolVar(&resume, "resume", false, "Reopen verified resumable agent sessions idle at their composer (never auto-sends prompts)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid resolve ---

func newGridResolveCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "resolve <tab_id|canonical_url> [--json]",
		Short:        "Resolve a bare tab_<12> or canonical HTTPS Tab URL on the target host",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			raw := strings.TrimSpace(args[0])
			if err := rejectForbiddenLegacyID(raw); err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			_, client, err := resolveTabTargetAndClient(cmd, raw)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resolved, err := client.Resolve(cmdContext(cmd), raw)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resolved, nil)
			}
			display := resolved.TabID
			if resolved.CanonicalURL != "" {
				display = resolved.CanonicalURL
			}
			sink.Dataf("%s  page=%s  host=%s  kind=%s  address=%s\n",
				resolved.TabID, resolved.PageID, resolved.HostID, resolved.Kind, display)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid op ---

func newGridOpCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "op <op_id> [--json]",
		Short:        "Query the durable receipt of an idempotent operation",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			opID := strings.TrimSpace(args[0])
			if err := gridv2.ValidateOpID(opID); err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.LookupOp(cmdContext(cmd), opID)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%s  status=%s\n", resp.OpID, resp.Status)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}
