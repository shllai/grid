package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/tabaddr"
	"grid/internal/tmux"
	"grid/internal/validate"

	"github.com/spf13/cobra"
)

type tabURLOpts struct {
	short  bool
	pane   bool
	asJSON bool
}

// Package-level seams so `tab url` unit tests can resolve %N -> @N and
// @N -> agent pane without a live tmux server.
var (
	tabURLPaneWindowFn = func(ctx context.Context, paneID, server string) (string, error) {
		args := []string{"display-message", "-pt", paneID, "#{window_id}"}
		if server != "" && server != "default" {
			args = append([]string{"-L", server}, args...)
		}
		out, err := ownTabRunOutputFn(ctx, args)
		if err != nil {
			return "", fmt.Errorf("resolve window for pane %s: %w", paneID, err)
		}
		id := strings.TrimSpace(string(out))
		if msg := validate.ValidateWindowID(id, "Window ID"); msg != "" {
			return "", fmt.Errorf("resolve window for pane %s: %s", paneID, msg)
		}
		return id, nil
	}
	tabURLResolveAgentPaneFn = func(ctx context.Context, windowID, server string) (string, error) {
		return tmux.ResolveAgentPane(ctx, windowID, server)
	}
	tabURLGmuxEnvFn = func() (termID, sock string) {
		return strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID")), strings.TrimSpace(os.Getenv("GMUX_SOCKET"))
	}
	tabURLGridStoreFn = gridpages.OpenDefaultReadOnlyStore
)

type tabURLResult struct {
	URL       string `json:"url"`
	Short     string `json:"short"`
	Host      string `json:"host"`
	Canonical bool   `json:"canonical"`
	Server    string `json:"server"`
	Window    string `json:"window"`
	Pane      string `json:"pane,omitempty"`
	Surface   string `json:"surface,omitempty"`
	SurfaceID string `json:"surface_id,omitempty"`
	Index     int    `json:"index,omitempty"`
}

func newTabURLCmd() *cobra.Command {
	var opts tabURLOpts
	cmd := &cobra.Command{
		Use:   "url [@N | <ref>] [--short] [--pane] [--json]",
		Short: "Print the canonical URL (or short address) of a tab",
		Long: "Print the canonical HTTPS Tab URL (https://<fqdn>[:port]/tab_<12>, or bare\n" +
			"tab_<12> when no HTTPS FQDN origin is registered for Grid Pages tabs; or\n" +
			"<origin>/{server}/{N}[#<frag>] and [host/]{server}/@N for optional tmux tabs)\n" +
			"of the caller's own tab or an explicit tab reference.\n\n" +
			"With no positional argument, resolves the caller's own tab from\n" +
			"$GMUX_TERMINAL_ID / $GMUX_SOCKET (Grid Pages) or $TMUX_PANE / $TMUX (tmux).\n\n" +
			"Stdout carries only the URL or short address (survives --quiet).\n" +
			"--pane appends #<pane> to tmux URLs (or substitutes %P with --short),\n" +
			"and cannot be combined with a surface or web-tab reference.\n" +
			"--json emits {url, short, host, canonical, server, window, pane?,\n" +
			"surface?, index?} in the standard {\"ok\":true,\"result\":…} envelope.",
		Example: `  grid tab url
  grid tab url tab_7kf3m9x2qp4d
  grid tab url https://grid.example.org/tab_7kf3m9x2qp4d
  grid tab url --short
  grid tab url --json`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTabURL(cmd, args, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.short, "short", false,
		"Emit the short slash address ([host/]server/@N or [host/]server/%P)")
	cmd.Flags().BoolVar(&opts.pane, "pane", false,
		"Include the pane fragment (#%P) in the URL (or %P with --short)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Emit machine-readable tab URL metadata in the JSON result envelope")
	return cmd
}

func runTabURL(cmd *cobra.Command, args []string, opts tabURLOpts) error {
	ctx := tabContext(cmd)
	var cache targetResolverCache
	serverFlag := tabServerFlagValue(cmd)

	var (
		windowID  string
		paneID    string
		surface   string
		index     int
		server    string
		origin    string
		hostLabel string
		canonical bool
	)

	if len(args) == 0 {
		if cmd.Flags().Changed("server") || serverFlag != "" {
			return usageError(errors.New("@N is required when --server names another server"))
		}
		if strings.TrimSpace(callerTMUXPaneFor(ctx)) == "" {
			if termStr, sock := tabURLGmuxEnvFn(); termStr != "" && sock != "" {
				return runGridTabURLSelf(cmd, opts, &cache, termStr, sock)
			}
		}
		var err error
		windowID, server, err = ownWindowID(ctx)
		if err != nil {
			return err
		}
		if envPane := strings.TrimSpace(callerTMUXPaneFor(ctx)); tmux.ValidPaneID(envPane) {
			paneID = envPane
		}
		if opts.pane && paneID == "" {
			tctx, cancel := context.WithTimeout(ctx, tabCmdTimeout)
			paneID, err = tabURLResolveAgentPaneFn(tctx, windowID, server)
			cancel()
			if err != nil {
				return fmt.Errorf("resolve agent pane for %s: %w", windowID, err)
			}
		}
		self := cache.get(ctx)
		origin, hostLabel, canonical = localTabURLOrigin(self, "")
	} else {
		trimmedArg := strings.TrimSpace(args[0])
		if isGridV2TabURLTarget(trimmedArg) {
			return runGridV2TabURL(cmd, opts, trimmedArg)
		}
		if parsed, perr := tabaddr.ParseRef(args[0]); perr == nil && parsed.IsGrid {
			return runGridTabURLRef(cmd, opts, &cache, parsed, serverFlag)
		}
		res, err := resolveCLITargetWithCache(ctx, args[0], serverFlag, cmd.Flags().Changed("server"), &cache)
		if err != nil {
			return err
		}
		if res.Ref.Surface != "" && opts.pane {
			return usageError(errors.New("--pane cannot be combined with a surface or web-tab reference"))
		}
		if res.IsSelf {
			server = res.Server
			if server == "" {
				if _, callerServer, ok := callerContextFor(ctx); ok {
					server = callerServer
				} else {
					server = "default"
				}
			}
			switch {
			case res.IsExactTmux:
				windowID, server, err = resolveTabWindow(ctx, tabaddr.Addr{WindowID: args[0]}, serverFlag)
				if err != nil {
					return err
				}
			case res.Ref.WindowID != "":
				windowID = res.Ref.WindowID
				paneID = res.Ref.PaneID
				surface = res.Ref.Surface
				index = res.Ref.Index
			case res.Ref.PaneID != "":
				paneID = res.Ref.PaneID
				tctx, cancel := context.WithTimeout(ctx, tabCmdTimeout)
				windowID, err = tabURLPaneWindowFn(tctx, paneID, server)
				cancel()
				if err != nil {
					return err
				}
			case res.Ref.Surface != "":
				surface = res.Ref.Surface
				index = res.Ref.Index
				windowID, server, err = resolveTabWindow(ctx, tabaddr.Addr{Surface: surface, Index: index}, res.Server)
				if err != nil {
					return err
				}
			default:
				return usageError(fmt.Errorf("invalid tab target %q: want @N, =session:window, %%N, surface, or canonical tab URL", args[0]))
			}
			if opts.pane && paneID == "" {
				tctx, cancel := context.WithTimeout(ctx, tabCmdTimeout)
				paneID, err = tabURLResolveAgentPaneFn(tctx, windowID, server)
				cancel()
				if err != nil {
					return fmt.Errorf("resolve agent pane for %s: %w", windowID, err)
				}
			}
			self := cache.get(ctx)
			origin, hostLabel, canonical = localTabURLOrigin(self, res.HostLabel)
		} else {
			if res.Ref.WindowID == "" {
				return usageError(errors.New("canonical tab URL requires a window ID (@N)"))
			}
			windowID = res.Ref.WindowID
			paneID = res.Ref.PaneID
			surface = res.Ref.Surface
			index = res.Ref.Index
			server = res.Server
			origin = res.Origin
			if res.CanonicalURL != "" {
				origin = res.CanonicalURL
			}
			canonical = strings.HasPrefix(strings.ToLower(origin), "https://") || res.CanonicalURL != ""
			hostLabel = res.HostLabel
		}
	}

	urlPane := ""
	if opts.pane {
		urlPane = paneID
	}
	formattedURL, err := tabaddr.FormatCanonicalSurfaceURL(origin, server, windowID, urlPane, surface, index)
	if err != nil {
		return err
	}
	shortAddr := tabaddr.FormatShortSurface(hostLabel, server, windowID, urlPane, surface, index)

	sink := newSink(cmd)
	if opts.asJSON {
		return sink.Envelope(tabURLResult{
			URL:       formattedURL,
			Short:     shortAddr,
			Host:      hostLabel,
			Canonical: canonical,
			Server:    server,
			Window:    windowID,
			Pane:      paneID,
			Surface:   surface,
			Index:     index,
		}, nil)
	}
	if opts.short {
		sink.Dataf("%s\n", shortAddr)
		return nil
	}
	sink.Dataf("%s\n", formattedURL)
	return nil
}

func isGridV2TabURLTarget(raw string) bool {
	lower := strings.ToLower(raw)
	if gridv2.ValidateTabID(raw) == nil {
		return true
	}
	if strings.HasPrefix(lower, "grid://") {
		return true
	}
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return strings.Contains(raw, "/"+gridv2.PrefixTab) || strings.Contains(raw, "/_grid/")
	}
	return false
}

func runGridV2TabURL(cmd *cobra.Command, opts tabURLOpts, raw string) error {
	sink := newSink(cmd)
	tabID, client, err := resolveTabTargetAndClient(cmd, raw)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	resolved, err := client.Resolve(cmdContext(cmd), tabID)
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
	shortAddr := resolved.TabID
	hostLabel := client.Target().Name
	if opts.asJSON {
		return sink.Envelope(tabURLResult{
			URL:       formattedURL,
			Short:     shortAddr,
			Host:      hostLabel,
			Canonical: canonical,
			Server:    resolved.HostID,
			Window:    resolved.TabID,
		}, nil)
	}
	if opts.short {
		sink.Dataf("%s\n", shortAddr)
		return nil
	}
	sink.Dataf("%s\n", formattedURL)
	return nil
}

func localTabURLOrigin(self localHostIdentity, fallbackHost string) (origin, hostLabel string, canonical bool) {
	hostLabel = self.displayName
	if hostLabel == "" {
		hostLabel = fallbackHost
	}
	if self.canonicalURL != "" {
		return self.canonicalURL, hostLabel, true
	}
	return self.localOrigin, hostLabel, false
}

func runGridTabURLSelf(cmd *cobra.Command, opts tabURLOpts, cache *targetResolverCache, termStr, sock string) error {
	if strings.TrimSpace(sock) == "" {
		return errors.New("GMUX_SOCKET is empty")
	}
	termID, err := strconv.ParseUint(termStr, 10, 64)
	if err != nil || termID == 0 {
		return fmt.Errorf("invalid GMUX_TERMINAL_ID %q", termStr)
	}
	store, err := tabURLGridStoreFn()
	if err != nil {
		return err
	}
	if store.IsReadOnly() {
		defer func() { _ = store.Close() }()
	}
	wsDoc, _, tabPtr, found, err := store.ResolveTerminalOwner(tabContext(cmd), termID)
	if err != nil {
		return err
	}
	if !found || tabPtr == nil {
		return fmt.Errorf("grid terminal is not placed in any tab")
	}

	self := cache.get(tabContext(cmd))
	origin := wsDoc.CanonicalOrigin
	if origin == "" && self.canonicalURL != "" {
		origin = self.canonicalURL
	}
	hostLabel := self.displayName
	if hostLabel == "" {
		hostLabel = wsDoc.Name
	}
	addr, err := gridv2.FormatTabAddress(origin, tabPtr.ID)
	if err != nil {
		// Fall back to bare Tab ID when origin is non-HTTPS or non-FQDN (e.g. local loopback).
		addr = gridv2.TabAddress{TabID: tabPtr.ID}
	}
	formattedURL := addr.Display()
	canonical := addr.CanonicalURL != ""
	shortAddr := tabPtr.ID

	sink := newSink(cmd)
	if opts.asJSON {
		return sink.Envelope(tabURLResult{
			URL:       formattedURL,
			Short:     shortAddr,
			Host:      hostLabel,
			Canonical: canonical,
			Server:    wsDoc.HostID,
			Window:    tabPtr.ID,
		}, nil)
	}
	if opts.short {
		sink.Dataf("%s\n", shortAddr)
		return nil
	}
	sink.Dataf("%s\n", formattedURL)
	return nil
}

func runGridTabURLRef(cmd *cobra.Command, opts tabURLOpts, cache *targetResolverCache, parsed tabaddr.Ref, serverFlag string) error {
	if parsed.Kind == tabaddr.RefURL && parsed.TabID != "" {
		origin := parsed.Origin
		canonical := strings.HasPrefix(strings.ToLower(origin), "https://")
		frag := parsed.SurfaceID
		if frag == "" && (parsed.Surface == "terminal" || parsed.Surface == "webview" || parsed.Surface == "vscode" || parsed.Surface == "gui") {
			frag = parsed.Surface
		}
		formattedURL, err := tabaddr.FormatCanonicalGridURL(origin, parsed.Server, parsed.TabID, frag)
		if err != nil {
			return err
		}
		shortAddr := tabaddr.FormatShortGrid(parsed.Host, parsed.Server, parsed.TabID, frag)
		sink := newSink(cmd)
		if opts.asJSON {
			return sink.Envelope(tabURLResult{
				URL:       formattedURL,
				Short:     shortAddr,
				Host:      parsed.Host,
				Canonical: canonical,
				Server:    parsed.Server,
				Window:    parsed.TabID,
				Surface:   parsed.Surface,
				SurfaceID: parsed.SurfaceID,
			}, nil)
		}
		if opts.short {
			sink.Dataf("%s\n", shortAddr)
			return nil
		}
		sink.Dataf("%s\n", formattedURL)
		return nil
	}

	_ = serverFlag
	tab := parsed.TabID
	frag := parsed.SurfaceID
	if frag == "" {
		switch {
		case parsed.PaneID != "":
			frag = parsed.PaneID
		case parsed.Surface != "" && parsed.Index > 0:
			frag = fmt.Sprintf("%s/%d", parsed.Surface, parsed.Index)
		case parsed.Surface != "":
			frag = parsed.Surface
		}
	}
	store, err := tabURLGridStoreFn()
	if err != nil {
		return err
	}
	if store.IsReadOnly() {
		defer func() { _ = store.Close() }()
	}
	targetRef := tab
	if targetRef == "" {
		targetRef = frag
	}
	resolved, err := store.ResolveTarget(tabContext(cmd), targetRef)
	if err != nil {
		return err
	}
	self := cache.get(tabContext(cmd))
	origin := ""
	if resolved.CanonicalURL != "" {
		if o, _, perr := gridv2.ParseCanonicalTabURL(resolved.CanonicalURL); perr == nil {
			origin = o
		}
	}
	if origin == "" && self.canonicalURL != "" {
		origin = self.canonicalURL
	}
	addr, aerr := gridv2.FormatTabAddress(origin, resolved.TabID)
	if aerr != nil {
		addr = gridv2.TabAddress{TabID: resolved.TabID}
	}
	formattedURL := addr.Display()
	canonical := addr.CanonicalURL != ""
	shortAddr := resolved.TabID
	hostLabel := self.displayName
	if hostLabel == "" {
		hostLabel = parsed.Host
	}
	sink := newSink(cmd)
	if opts.asJSON {
		return sink.Envelope(tabURLResult{
			URL:       formattedURL,
			Short:     shortAddr,
			Host:      hostLabel,
			Canonical: canonical,
			Server:    resolved.HostID,
			Window:    resolved.TabID,
		}, nil)
	}
	if opts.short {
		sink.Dataf("%s\n", shortAddr)
		return nil
	}
	sink.Dataf("%s\n", formattedURL)
	return nil
}
