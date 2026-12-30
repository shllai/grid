package main

import (
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"

	"grid/internal/gridclient"
	"grid/internal/gridstore"
	"grid/internal/validate"

	"github.com/spf13/cobra"
)

func newGridCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grid",
		Short: "Operate Grid workspaces, tabs, surfaces, layouts, and address resolution via the host API",
		Long:  "Manage Grid workspaces, tabs, surfaces, layouts, closed undo history, address resolution, and tmux imports over the Grid Host HTTP API.",
	}
	cmd.AddCommand(
		newGridHostCmd(),
		newGridWorkspaceCmd(),
		newGridTabCmd(),
		newGridSurfaceCmd(),
		newGridLayoutCmd(),
		newGridClosedCmd(),
		newGridResolveCmd(),
		newGridImportTmuxCmd(),
	)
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

func resolveHostRev(cmd *cobra.Command, client *gridclient.Client, explicit bool, expectedRev int64) (int64, error) {
	if explicit {
		return expectedRev, nil
	}
	h, err := client.GetHost(cmdContext(cmd))
	if err != nil {
		return 0, err
	}
	return h.Host.Rev, nil
}

func resolveWSRev(cmd *cobra.Command, client *gridclient.Client, ws string, explicit bool, expectedRev int64) (int64, error) {
	if explicit {
		return expectedRev, nil
	}
	res, err := client.GetWorkspace(cmdContext(cmd), ws)
	if err != nil {
		return 0, err
	}
	if res.Workspace == nil {
		return 0, fmt.Errorf("workspace %q store state is %s: %s", ws, res.StoreState, res.Error)
	}
	return res.Workspace.Rev, nil
}

func opIDOrNew(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		return trimmed
	}
	return gridstore.NewOpID()
}

func buildSurfaceSpec(kindStr, title, webURL, cwd, cmdLine, vscodeFolder string) (*gridstore.SurfaceSpec, error) {
	if kindStr == "" {
		if webURL != "" {
			kindStr = string(gridstore.SurfaceWebview)
		} else if vscodeFolder != "" {
			kindStr = string(gridstore.SurfaceVSCode)
		} else if cwd != "" || cmdLine != "" {
			kindStr = string(gridstore.SurfaceTerminal)
		} else {
			return nil, nil
		}
	}
	kind, err := gridstore.ParseSurfaceKind(kindStr)
	if err != nil {
		return nil, usageError(err)
	}
	spec := &gridstore.SurfaceSpec{
		Kind:  kind,
		Title: title,
	}
	//exhaustive:enforce
	switch kind {
	case gridstore.SurfaceTerminal:
		var argv []string
		if strings.TrimSpace(cmdLine) != "" {
			argv = []string{"/bin/sh", "-c", cmdLine}
		}
		spec.Terminal = &gridstore.TerminalSpawnSpec{
			Cwd:  cwd,
			Argv: argv,
		}
	case gridstore.SurfaceWebview:
		spec.Webview = &gridstore.WebviewResource{URL: webURL}
	case gridstore.SurfaceVSCode:
		spec.VSCode = &gridstore.VSCodeResource{Folder: vscodeFolder}
	case gridstore.SurfaceGUI:
		spec.GUI = &gridstore.GuiResource{}
	}
	return spec, nil
}

// --- grid grid host ---

func newGridHostCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "host [--json]",
		Short: "Show Grid host state and workspace summary",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			res, err := client.GetHost(cmdContext(cmd))
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			sink.Dataf("Host rev %d (%d workspaces)\n", res.Host.Rev, len(res.Workspaces))
			for _, ws := range res.Workspaces {
				sink.Dataf("  %s  %s  (%s, %d tabs, rev %d)\n", ws.ID, ws.Slug, ws.Name, ws.TabCount, ws.Rev)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid workspace ---

func newGridWorkspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Manage Grid workspaces on the target host",
	}
	cmd.AddCommand(
		newGridWorkspaceListCmd(),
		newGridWorkspaceGetCmd(),
		newGridWorkspaceCreateCmd(),
		newGridWorkspaceUpdateCmd(),
		newGridWorkspaceDeleteCmd(),
		newGridWorkspaceOrderCmd(),
	)
	wrapSubcommandArgs(cmd)
	return cmd
}

func newGridWorkspaceListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list [--json]",
		Short: "List Grid workspaces",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			res, err := client.GetHost(cmdContext(cmd))
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if len(res.Workspaces) == 0 {
				sink.Dataf("No workspaces.\n")
				return nil
			}
			w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSLUG\tNAME\tTABS\tREV\tMUX")
			for _, ws := range res.Workspaces {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%s\n", ws.ID, ws.Slug, ws.Name, ws.TabCount, ws.Rev, ws.MuxID)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceGetCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "get <workspace> [--json]",
		Short: "Inspect a Grid workspace and its reconciled tabs/surfaces",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			res, err := client.GetWorkspace(cmdContext(cmd), args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if res.Workspace == nil {
				return fmt.Errorf("workspace %q unavailable: %s", args[0], res.Error)
			}
			ws := res.Workspace
			sink.Dataf("%s (%s, rev %d, %d tabs)\n", ws.ID, ws.Slug, ws.Rev, len(ws.TabOrder))
			for _, tabID := range ws.TabOrder {
				tab := ws.Tabs[tabID]
				sink.Dataf("  %s  %s (%d surfaces)\n", tab.ID, tab.Title, len(gridstore.DFSSurfaces(tab.Layout)))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceCreateCmd() *cobra.Command {
	var name, cwd, agentPreset, opID string
	var ephemeral, asJSON bool
	var expectedRev int64

	cmd := &cobra.Command{
		Use:   "create <slug> [--name <name>] [--cwd <dir>] [--agent-preset <p>] [--ephemeral] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Create a Grid workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			slug := strings.TrimSpace(args[0])
			if err := gridstore.ValidateWorkspaceSlug(slug); err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveHostRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.CreateWorkspace(cmdContext(cmd), gridstore.CreateWorkspaceReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Slug:        slug,
				Name:        name,
				DefaultCwd:  cwd,
				AgentPreset: agentPreset,
				Ephemeral:   ephemeral,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("created workspace %s (%s)\n", resp.Workspace.ID, resp.Workspace.Slug)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Display name")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Default working directory")
	cmd.Flags().StringVar(&agentPreset, "agent-preset", "", "Default agent preset")
	cmd.Flags().BoolVar(&ephemeral, "ephemeral", false, "Mark workspace ephemeral")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceUpdateCmd() *cobra.Command {
	var slug, name, cwd, agentPreset, opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "update <workspace> [--slug <s>] [--name <n>] [--cwd <d>] [--agent-preset <p>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Update Grid workspace metadata",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridstore.UpdateWorkspaceReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
			}
			if cmd.Flags().Changed("slug") {
				req.Slug = &slug
			}
			if cmd.Flags().Changed("name") {
				req.Name = &name
			}
			if cmd.Flags().Changed("cwd") {
				req.DefaultCwd = &cwd
			}
			if cmd.Flags().Changed("agent-preset") {
				req.AgentPreset = &agentPreset
			}
			resp, err := client.UpdateWorkspace(cmdContext(cmd), args[0], req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated workspace %s (%s, rev %d)\n", resp.Workspace.ID, resp.Workspace.Slug, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&slug, "slug", "", "New workspace slug")
	cmd.Flags().StringVar(&name, "name", "", "New display name")
	cmd.Flags().StringVar(&cwd, "cwd", "", "New default working directory")
	cmd.Flags().StringVar(&agentPreset, "agent-preset", "", "New agent preset")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceDeleteCmd() *cobra.Command {
	var opID string
	var expectedRev int64
	var force, asJSON bool

	cmd := &cobra.Command{
		Use:   "delete <workspace> [--force] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Delete a Grid workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveHostRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.DeleteWorkspace(cmdContext(cmd), args[0], gridstore.DeleteWorkspaceReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Force:       force,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("deleted workspace %s (host rev %d)\n", args[0], resp.Host.Rev)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Force delete even if protected or non-empty")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridWorkspaceOrderCmd() *cobra.Command {
	var opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "order <ws_id>... [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Reorder Grid workspaces on the host",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveHostRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.ReorderWorkspaces(cmdContext(cmd), gridstore.ReorderWorkspacesReq{
				ExpectedRev:    rev,
				OpID:           opIDOrNew(opID),
				WorkspaceOrder: args,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("reordered %d workspaces (host rev %d)\n", len(resp.Host.WorkspaceOrder), resp.Host.Rev)
			return nil
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid tab ---

func newGridTabCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tab",
		Short: "Manage Grid tabs inside a workspace",
	}
	cmd.AddCommand(
		newGridTabCreateCmd(),
		newGridTabUpdateCmd(),
		newGridTabCloseCmd(),
		newGridTabOrderCmd(),
	)
	wrapSubcommandArgs(cmd)
	return cmd
}

func newGridTabCreateCmd() *cobra.Command {
	var title, kindStr, webURL, cwd, cmdLine, vscodeFolder, opID string
	var tags []string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "create <workspace> [--title <t>] [--kind <terminal|webview|vscode|gui>] [--url <u>] [--cwd <d>] [--cmd <c>] [--folder <f>] [--tag <t>...] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Create a tab in a Grid workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			spec, err := buildSurfaceSpec(kindStr, title, webURL, cwd, cmdLine, vscodeFolder)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.CreateTab(cmdContext(cmd), args[0], gridstore.CreateTabReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Title:       title,
				Tags:        tags,
				Surface:     spec,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("created tab %s (%s, rev %d)\n", resp.Tab.ID, resp.Tab.Title, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Tab title")
	cmd.Flags().StringVar(&kindStr, "kind", "", "Initial surface kind (terminal|webview|vscode|gui)")
	cmd.Flags().StringVar(&webURL, "url", "", "Initial webview URL")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Initial terminal working directory")
	cmd.Flags().StringVar(&cmdLine, "cmd", "", "Initial terminal command")
	cmd.Flags().StringVar(&vscodeFolder, "folder", "", "Initial vscode folder")
	cmd.Flags().StringSliceVar(&tags, "tag", nil, "Tab tags")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabUpdateCmd() *cobra.Command {
	var title, color, marker, note, opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "update <workspace> <tab> [--title <t>] [--color <c>] [--marker <m>] [--note <n>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Update tab metadata",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridstore.UpdateTabReq{
				ExpectedRev: &rev,
				OpID:        opIDOrNew(opID),
			}
			if cmd.Flags().Changed("title") {
				req.Title = &title
			}
			if cmd.Flags().Changed("color") {
				req.Color = &color
			}
			if cmd.Flags().Changed("marker") {
				req.Marker = &marker
			}
			if cmd.Flags().Changed("note") {
				req.Note = &gridstore.TabNote{Text: note}
			}
			resp, err := client.UpdateTab(cmdContext(cmd), args[0], args[1], req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated tab %s (rev %d)\n", args[1], resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Tab title")
	cmd.Flags().StringVar(&color, "color", "", "Tab color")
	cmd.Flags().StringVar(&marker, "marker", "", "Tab marker")
	cmd.Flags().StringVar(&note, "note", "", "Tab note")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabCloseCmd() *cobra.Command {
	var mode, opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "close <workspace> <tab> [--mode <terminate|detach>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Close or detach a tab (recording terminate in closed undo history)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if mode != "" {
				if _, err := gridstore.ParseCloseMode(mode); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.CloseTab(cmdContext(cmd), args[0], args[1], gridstore.CloseReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Mode:        mode,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("closed tab %s (rev %d)\n", args[1], resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "terminate", "Close mode (terminate|detach)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridTabOrderCmd() *cobra.Command {
	var opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "order <workspace> <tab_id>... [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Reorder tabs inside a workspace",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.ReorderTabs(cmdContext(cmd), args[0], gridstore.ReorderTabsReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				TabOrder:    args[1:],
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("reordered %d tabs (rev %d)\n", len(resp.Workspace.TabOrder), resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid surface ---

func newGridSurfaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "surface",
		Short: "Manage Grid surfaces inside tabs",
	}
	cmd.AddCommand(
		newGridSurfaceAddCmd(),
		newGridSurfaceMoveCmd(),
		newGridSurfaceUpdateCmd(),
		newGridSurfaceCloseCmd(),
	)
	wrapSubcommandArgs(cmd)
	return cmd
}

func newGridSurfaceAddCmd() *cobra.Command {
	var kindStr, title, webURL, cwd, cmdLine, vscodeFolder, splitDir, stackID, opID string
	var splitAfter, asJSON bool
	var splitRatio float64
	var expectedRev int64

	cmd := &cobra.Command{
		Use:   "add <workspace> <tab> [--kind <terminal|webview|vscode|gui>] [--title <t>] [--url <u>] [--cwd <d>] [--cmd <c>] [--folder <f>] [--split <h|v>] [--after] [--ratio <f>] [--stack <stk>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Add a surface to a tab",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			spec, err := buildSurfaceSpec(kindStr, title, webURL, cwd, cmdLine, vscodeFolder)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if spec == nil {
				return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("--kind (or --url/--cmd/--cwd/--folder) is required")))
			}
			if splitDir != "" {
				if _, err := gridstore.ParseSplitDir(splitDir); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.AddSurface(cmdContext(cmd), args[0], gridstore.AddSurfaceReq{
				ExpectedRev:   rev,
				OpID:          opIDOrNew(opID),
				TabID:         args[1],
				TargetStackID: stackID,
				SplitDir:      splitDir,
				SplitAfter:    splitAfter,
				SplitRatio:    splitRatio,
				Surface:       *spec,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("added surface %s (%s, rev %d)\n", resp.Surface.ID, resp.Surface.Kind, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&kindStr, "kind", "", "Surface kind (terminal|webview|vscode|gui)")
	cmd.Flags().StringVar(&title, "title", "", "Surface title")
	cmd.Flags().StringVar(&webURL, "url", "", "Webview URL")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Terminal working directory")
	cmd.Flags().StringVar(&cmdLine, "cmd", "", "Terminal command")
	cmd.Flags().StringVar(&vscodeFolder, "folder", "", "VS Code folder")
	cmd.Flags().StringVar(&stackID, "stack", "", "Target stack ID")
	cmd.Flags().StringVar(&splitDir, "split", "", "Split direction (h|v)")
	cmd.Flags().BoolVar(&splitAfter, "after", false, "Split after target stack")
	cmd.Flags().Float64Var(&splitRatio, "ratio", 0, "Split ratio")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridSurfaceMoveCmd() *cobra.Command {
	var stackID, splitDir, opID string
	var splitAfter, splitRoot, asJSON bool
	var splitRatio float64
	var expectedRev int64

	cmd := &cobra.Command{
		Use:   "move <workspace> <surface> <target-tab> [--stack <stk>] [--split <h|v>] [--after] [--ratio <f>] [--split-root] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Move a surface across stacks or tabs",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if splitDir != "" {
				if _, err := gridstore.ParseSplitDir(splitDir); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.MoveSurface(cmdContext(cmd), args[0], gridstore.MoveSurfaceReq{
				ExpectedRev:   rev,
				OpID:          opIDOrNew(opID),
				SurfaceID:     args[1],
				TargetTabID:   args[2],
				TargetStackID: stackID,
				SplitDir:      splitDir,
				SplitAfter:    splitAfter,
				SplitRatio:    splitRatio,
				SplitRoot:     splitRoot,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("moved surface %s -> %s (rev %d)\n", args[1], args[2], resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&stackID, "stack", "", "Target stack ID")
	cmd.Flags().StringVar(&splitDir, "split", "", "Split direction (h|v)")
	cmd.Flags().BoolVar(&splitAfter, "after", false, "Split after target stack")
	cmd.Flags().Float64Var(&splitRatio, "ratio", 0, "Split ratio")
	cmd.Flags().BoolVar(&splitRoot, "split-root", false, "Split at tab root")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridSurfaceUpdateCmd() *cobra.Command {
	var title, webURL, vscodeFolder, opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "update <workspace> <surface> [--title <t>] [--url <u>] [--folder <f>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Update surface title or backing target",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			req := gridstore.UpdateSurfaceReq{
				ExpectedRev: &rev,
				OpID:        opIDOrNew(opID),
			}
			if cmd.Flags().Changed("title") {
				req.Title = &title
			}
			if cmd.Flags().Changed("url") {
				req.WebviewURL = &webURL
			}
			if cmd.Flags().Changed("folder") {
				req.VSCodeFolder = &vscodeFolder
			}
			resp, err := client.UpdateSurface(cmdContext(cmd), args[0], args[1], req)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated surface %s (rev %d)\n", args[1], resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Surface title")
	cmd.Flags().StringVar(&webURL, "url", "", "Webview URL")
	cmd.Flags().StringVar(&vscodeFolder, "folder", "", "VS Code folder")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridSurfaceCloseCmd() *cobra.Command {
	var mode, opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "close <workspace> <surface> [--mode <terminate|detach>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Close or detach a surface",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if mode != "" {
				if _, err := gridstore.ParseCloseMode(mode); err != nil {
					return wrapGridClientErr(sink, asJSON, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.CloseSurface(cmdContext(cmd), args[0], args[1], gridstore.CloseReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				Mode:        mode,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("closed surface %s (rev %d)\n", args[1], resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "terminate", "Close mode (terminate|detach)")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid layout ---

func newGridLayoutCmd() *cobra.Command {
	var actionStr, stackID, surfaceID, opID string
	var surfacesCSV, pathCSV, weightsCSV string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "layout <workspace> <tab> --action <focus_stack|select_surface|reorder_stack|set_split_weights> [flags]",
		Short: "Mutate tab focus, active surface, stack order, or split weights",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			action, err := gridstore.ParseLayoutAction(actionStr)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}

			var surfaceIDs []string
			if surfacesCSV != "" {
				for _, p := range strings.Split(surfacesCSV, ",") {
					if trimmed := strings.TrimSpace(p); trimmed != "" {
						surfaceIDs = append(surfaceIDs, trimmed)
					}
				}
			}
			var pathInts []int
			if pathCSV != "" {
				for _, p := range strings.Split(pathCSV, ",") {
					n, nerr := strconv.Atoi(strings.TrimSpace(p))
					if nerr != nil {
						return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("invalid --path index %q: %w", p, nerr)))
					}
					pathInts = append(pathInts, n)
				}
			}
			var weights []float64
			if weightsCSV != "" {
				for _, p := range strings.Split(weightsCSV, ",") {
					f, ferr := strconv.ParseFloat(strings.TrimSpace(p), 64)
					if ferr != nil {
						return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("invalid --weights value %q: %w", p, ferr)))
					}
					weights = append(weights, f)
				}
			}

			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.UpdateLayout(cmdContext(cmd), args[0], gridstore.UpdateLayoutReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				TabID:       args[1],
				Action:      action,
				StackID:     stackID,
				SurfaceID:   surfaceID,
				SurfaceIDs:  surfaceIDs,
				Path:        pathInts,
				Weights:     weights,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("updated layout %s/%s (%s, rev %d)\n", args[0], args[1], action, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&actionStr, "action", "", "Layout action (focus_stack|select_surface|reorder_stack|set_split_weights)")
	_ = cmd.MarkFlagRequired("action")
	cmd.Flags().StringVar(&stackID, "stack", "", "Stack ID")
	cmd.Flags().StringVar(&surfaceID, "surface", "", "Surface ID")
	cmd.Flags().StringVar(&surfacesCSV, "surfaces", "", "Comma-separated surface IDs for reorder_stack")
	cmd.Flags().StringVar(&pathCSV, "path", "", "Comma-separated split child indices for set_split_weights")
	cmd.Flags().StringVar(&weightsCSV, "weights", "", "Comma-separated split weights for set_split_weights")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid closed ---

func newGridClosedCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "closed",
		Short: "Inspect and reopen recently closed tabs/surfaces (undo history)",
	}
	cmd.AddCommand(
		newGridClosedListCmd(),
		newGridClosedReopenCmd(),
	)
	wrapSubcommandArgs(cmd)
	return cmd
}

func newGridClosedListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list <workspace> [--json]",
		Short: "List closed tabs/surfaces in undo history",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			entries, err := client.ListClosed(cmdContext(cmd), args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(map[string]any{"entries": entries}, nil)
			}
			if len(entries) == 0 {
				sink.Dataf("No closed entries.\n")
				return nil
			}
			w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tKIND\tTAB\tSURFACES")
			for _, e := range entries {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", e.ID, e.Kind, optionalColumn(e.TabID), len(e.Surfaces))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newGridClosedReopenCmd() *cobra.Command {
	var targetTabID, opID string
	var expectedRev int64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "reopen <workspace> <closed_id> [--tab <tab_id>] [--expected-rev <N>] [--op-id <id>] [--json]",
		Short: "Reopen a closed tab or surface",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWSRev(cmd, client, args[0], cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.ReopenClosed(cmdContext(cmd), args[0], args[1], gridstore.ReopenClosedReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
				TargetTabID: targetTabID,
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("reopened %s in %s (rev %d)\n", args[1], resp.Workspace.Slug, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().StringVar(&targetTabID, "tab", "", "Target tab ID for reopened surface")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected workspace revision")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid resolve ---

func newGridResolveCmd() *cobra.Command {
	var ws, tab, frag string
	var expectedIncarnation uint64
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "resolve [<ref>] [--workspace <ws> --tab <tab> [--fragment <frag>]] [--expected-incarnation <N>] [--json]",
		Short: "Resolve a canonical or legacy Grid tab/surface address",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			var ref string
			if len(args) == 1 {
				ref = args[0]
			}
			if ref == "" && (ws == "" || tab == "") {
				return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("pass <ref> or --workspace <ws> --tab <tab>")))
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			res, err := client.Resolve(cmdContext(cmd), ref, ws, tab, frag, expectedIncarnation)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			sink.Dataf("%s\n", res.CanonicalPath)
			return nil
		},
	}
	cmd.Flags().StringVar(&ws, "workspace", "", "Workspace ID or slug")
	cmd.Flags().StringVar(&tab, "tab", "", "Tab ID or legacy @N")
	cmd.Flags().StringVar(&frag, "fragment", "", "Optional surface fragment")
	cmd.Flags().Uint64Var(&expectedIncarnation, "expected-incarnation", 0, "Expected terminal incarnation")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

// --- grid grid import-tmux ---

func newGridImportTmuxCmd() *cobra.Command {
	var slug string
	var name string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "import-tmux <server> [--slug <slug>] [--name <name>] [--json]",
		Short: "Perform a read-only import of a tmux server into a Grid workspace",
		Long: "Read a tmux server's sessions, windows, panes, and @rk_* options via " +
			"POST /api/grid/import-tmux and create a new Grid workspace document.\n\n" +
			"The source tmux server and snapshot store are never modified.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGridImportTmux(cmd, args[0], slug, name, asJSON)
		},
	}
	cmd.Flags().StringVar(&slug, "slug", "", "Workspace slug override (default: normalized server name)")
	cmd.Flags().StringVar(&name, "name", "", "Workspace display name override (default: server name)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit imported workspace metadata as JSON")
	return cmd
}

func runGridImportTmux(cmd *cobra.Command, server, slug, name string, asJSON bool) error {
	sink := newSink(cmd)
	if msg := validate.ValidateServerName(server); msg != "" {
		return wrapGridClientErr(sink, asJSON, usageError(fmt.Errorf("%s", msg)))
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}
	resp, err := client.ImportTmux(cmdContext(cmd), gridclient.ImportTmuxRequest{
		Server: server,
		Slug:   slug,
		Name:   name,
	})
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}
	doc := resp.Workspace
	if asJSON {
		return sink.Envelope(map[string]any{
			"workspace_id": doc.ID,
			"slug":         doc.Slug,
			"name":         doc.Name,
			"tabs":         len(doc.TabOrder),
			"surfaces":     len(doc.Surfaces),
		}, nil)
	}
	sink.Dataf("imported %s -> workspace %s (%s, %d tabs, %d surfaces)\n",
		server, doc.ID, doc.Slug, len(doc.TabOrder), len(doc.Surfaces))
	return nil
}
