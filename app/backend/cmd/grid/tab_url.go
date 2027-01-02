package main

import (
	"context"
	"errors"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/gridv2"

	"github.com/spf13/cobra"
)

type tabURLOpts struct {
	short  bool
	asJSON bool
}

type tabURLResult struct {
	URL       string `json:"url"`
	Short     string `json:"short"`
	Host      string `json:"host"`
	HostID    string `json:"host_id"`
	PageID    string `json:"page_id,omitempty"`
	TabID     string `json:"tab_id"`
	Canonical bool   `json:"canonical"`
}

func newGridTabURLCmd() *cobra.Command {
	var opts tabURLOpts
	cmd := &cobra.Command{
		Use:   "url [<tab_id|canonical_url>] [--short] [--json]",
		Short: "Print the canonical HTTPS URL (or bare tab_<12> ID) of a Tab",
		Long: "Print the canonical HTTPS Tab URL (https://<fqdn>[:port]/tab_<12>, or bare\n" +
			"tab_<12> when no HTTPS origin is registered) for an explicit Tab or the\n" +
			"caller's own terminal Tab.\n\n" +
			"With no positional argument, infers the caller's own Tab from $GMUX_SOCKET\n" +
			"and $GMUX_TERMINAL_ID only when unambiguously verified against the resolved\n" +
			"host and Workspace; otherwise requires an explicit tab_<12> or canonical URL.\n\n" +
			"Stdout carries only the URL or bare ID (survives --quiet).\n" +
			"--short emits the bare tab_<12> ID.\n" +
			"--json emits {url, short, host, host_id, page_id, tab_id, canonical} in the\n" +
			"standard {\"ok\":true,\"result\":…} envelope.",
		Example: "  grid tab url\n" +
			"  grid tab url tab_7kf3m9x2qp4d\n" +
			"  grid tab url https://grid.example.org/tab_7kf3m9x2qp4d\n" +
			"  grid tab url --short\n" +
			"  grid tab url --json",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGridTabURL(cmd, args, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.short, "short", false,
		"Emit the bare tab_<12> ID instead of the canonical HTTPS URL")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Emit machine-readable Tab URL metadata in the JSON result envelope")
	return cmd
}

func runGridTabURL(cmd *cobra.Command, args []string, opts tabURLOpts) error {
	sink := newSink(cmd)
	ctx := cmdContext(cmd)

	if len(args) == 1 {
		tabID, client, err := resolveTabTargetAndClient(cmd, args[0])
		if err != nil {
			return wrapGridClientErr(sink, opts.asJSON, err)
		}
		return resolveAndEmitTabURL(sink, ctx, client, tabID, opts)
	}

	// Omitted target: resolve the target host FIRST before inferring caller context.
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	if isLocalHostTarget(client.Target()) {
		rec, werr := client.GetWorkspace(ctx)
		if werr == nil {
			if caller := resolveGridCallerContext(ctx, client, &rec); caller.Found && caller.TabID != "" {
				return resolveAndEmitTabURL(sink, ctx, client, caller.TabID, opts)
			}
		} else {
			var ce *gridclient.ClientError
			if errors.As(werr, &ce) && ce.Kind == gridclient.ErrKindUnreachable {
				if wsDoc, tabPtr, ok := resolveOfflineLocalCallerTab(ctx, client); ok && tabPtr != nil {
					return emitLocalOfflineTabURL(sink, wsDoc, tabPtr, opts)
				}
			}
		}
	}

	return wrapGridClientErr(sink, opts.asJSON, usageError(
		errors.New("tab ID (tab_<12>) or canonical HTTPS Tab URL is required (no verified caller terminal on the target host)"),
	))
}

func resolveAndEmitTabURL(sink outputSink, ctx context.Context, client *gridclient.Client, tabID string, opts tabURLOpts) error {
	resolved, err := client.Resolve(ctx, tabID)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	formattedURL := resolved.TabID
	canonical := false
	if resolved.CanonicalURL != "" {
		if _, _, perr := gridv2.ParseCanonicalTabURL(resolved.CanonicalURL); perr == nil {
			formattedURL = resolved.CanonicalURL
			canonical = true
		}
	}
	hostLabel := client.Target().Name
	return emitTabURL(sink, tabURLResult{
		URL:       formattedURL,
		Short:     resolved.TabID,
		Host:      hostLabel,
		HostID:    resolved.HostID,
		PageID:    resolved.PageID,
		TabID:     resolved.TabID,
		Canonical: canonical,
	}, opts)
}

func emitLocalOfflineTabURL(sink outputSink, wsDoc gridv2.WorkspaceDoc, tabPtr *gridv2.Tab, opts tabURLOpts) error {
	origin := strings.TrimSpace(wsDoc.CanonicalOrigin)
	addr, err := gridv2.FormatTabAddress(origin, tabPtr.ID)
	if err != nil {
		addr = gridv2.TabAddress{TabID: tabPtr.ID}
	}
	return emitTabURL(sink, tabURLResult{
		URL:       addr.Display(),
		Short:     tabPtr.ID,
		Host:      wsDoc.Name,
		HostID:    wsDoc.HostID,
		PageID:    tabPtr.PageID,
		TabID:     tabPtr.ID,
		Canonical: addr.CanonicalURL != "",
	}, opts)
}

func emitTabURL(sink outputSink, res tabURLResult, opts tabURLOpts) error {
	if opts.asJSON {
		return sink.Envelope(res, nil)
	}
	if opts.short {
		sink.Dataf("%s\n", res.Short)
		return nil
	}
	sink.Dataf("%s\n", res.URL)
	return nil
}
