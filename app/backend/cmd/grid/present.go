package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/present"

	"github.com/spf13/cobra"
)

const (
	presentCmdTimeout = 10 * time.Second
	presentOpenTime   = 5 * time.Second

	// presentFlagAuto is the NoOptDefVal sentinel for --notify so bare --notify
	// derives the default message while --notify=msg uses msg.
	presentFlagAuto = "\x00auto"
)

type presentOpts struct {
	page   string
	solo   bool
	anchor string
	title  string
	notify string
	asJSON bool
}

type presentReceipt struct {
	URL          string `json:"url"`
	TabID        string `json:"tab_id"`
	PageID       string `json:"page_id"`
	HostID       string `json:"host_id"`
	CanonicalURL string `json:"canonical_url,omitempty"`
	Reused       bool   `json:"reused,omitempty"`
}

func newPresentCmd() *cobra.Command {
	var opts presentOpts
	cmd := &cobra.Command{
		Use:   "present <path|url> [--page <pg_id> | --solo | --anchor <tab_id>] [--title <name>] [--notify[=msg]] [--json]",
		Short: "Show a file, directory, local port, or URL in a Grid webview Tab",
		Long: "Open a file, directory, local port, or URL in a Grid v2 webview Tab.\n\n" +
			"The target resolves to one of:\n" +
			"  ./mock.html            a file — served live via /present/<host_id>/<hash>/mock.html\n" +
			"  ./dist/                a directory — served live (index.html default)\n" +
			"  :5173                  a local port already serving — attached via /proxy/5173/\n" +
			"  http://localhost:N/…   same, rewritten to the relative /proxy/N/… form\n" +
			"  $(grid url)/path       a URL on the target host's local or canonical origin — attached as /path\n" +
			"  $(grid whoami -q)/path same (canonical Tailscale HTTPS URL) — attached as /path\n" +
			"  https://…              an external URL — attached verbatim\n\n" +
			"Placement:\n" +
			"  Explicit placement (--page <pg_id>, --solo, or --anchor <tab_id>) is respected.\n" +
			"  With no placement flag, Grid uses the verified caller Page on the local host\n" +
			"  (from $GMUX_SOCKET and $GMUX_TERMINAL_ID), else the target Workspace's selected\n" +
			"  or first Page (or a new solo Page when empty). A Page is never reused across hosts.\n\n" +
			"Stdout carries the resolved URL (or a JSON envelope with --json).\n" +
			"--notify sends a Web Push after attaching (fail-silent).",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPresent(cmd, args[0], opts)
		},
	}
	cmd.Flags().StringVar(&opts.page, "page", "",
		"Target Page ID (pg_<12>) on the resolved host Workspace")
	cmd.Flags().BoolVar(&opts.solo, "solo", false,
		"Open the webview Tab on a new solo Page")
	cmd.Flags().StringVar(&opts.anchor, "anchor", "",
		"Place in the Pane containing anchor Tab ID (tab_<12>)")
	cmd.Flags().StringVar(&opts.title, "title", "",
		"Tab/Page title (default: derived from the target)")
	cmd.Flags().StringVar(&opts.notify, "notify", "",
		"Send a Web Push after attaching (optional message; defaults to \"presenting <basename>\")")
	cmd.Flags().Lookup("notify").NoOptDefVal = presentFlagAuto
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Emit the machine-readable envelope (exactly one JSON document on stdout)")

	cmd.AddCommand(newPresentOpenCmd())
	return cmd
}

func newPresentOpenCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "open [args...]",
		Hidden: true,
		Short:  "Browser shim entry point: open a URL in the calling Page's webview Tab or fall back to the platform opener",
		Long: "Hidden browser-compatible entry point invoked by installed grid-browser and xdg-open shims. " +
			"Opens an HTTP, HTTPS, file URL, or :PORT target in the calling Grid Page as a webview Tab. " +
			"Outside a verified Grid terminal or when gridd is unreachable, falls through to the platform opener. " +
			"JavaScript and data URLs are always refused.",
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		SilenceUsage:       true,
		RunE:               runPresentOpen,
	}
}

// Package-level seams for testing present and present open without live ports,
// push servers, or exec'ing platform openers.
var (
	presentProbeFn  = func(ctx context.Context, port int) error { return present.ProbePort(ctx, port) }
	presentNotifyFn = sendNotifyWithURL
	presentNowFn    = func() int64 { return time.Now().Unix() }
	browseExec      = syscall.Exec
)

func resolvePresentSelfOrigins(ctx context.Context, arg string, client *gridclient.Client) []string {
	lower := strings.ToLower(arg)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return nil
	}
	var origins []string
	if client != nil && !isLocalHostTarget(client.Target()) {
		if orig := strings.TrimSpace(client.Target().Origin); orig != "" {
			origins = append(origins, orig)
		}
		return origins
	}
	self := resolveLocalHostIdentity(ctx)
	origins = make([]string, 0, len(self.selfOrigins)+2)
	origins = append(origins, self.selfOrigins...)
	if self.canonicalURL != "" {
		origins = append(origins, self.canonicalURL)
	}
	if client != nil {
		if orig := strings.TrimSpace(client.Target().Origin); orig != "" {
			origins = append(origins, orig)
		}
	}
	return origins
}

func validatePresentPlacementFlags(opts presentOpts) error {
	if opts.solo && (opts.page != "" || opts.anchor != "") {
		return usageError(errors.New("--solo cannot be combined with --page or --anchor"))
	}
	if opts.page != "" && opts.anchor != "" {
		return usageError(errors.New("--page cannot be combined with --anchor"))
	}
	if opts.page != "" {
		if err := gridv2.ValidatePageID(strings.TrimSpace(opts.page)); err != nil {
			return usageError(fmt.Errorf("invalid --page value %q: %w", opts.page, err))
		}
	}
	if opts.anchor != "" {
		if err := gridv2.ValidateTabID(strings.TrimSpace(opts.anchor)); err != nil {
			return usageError(fmt.Errorf("invalid --anchor value %q: %w", opts.anchor, err))
		}
	}
	return nil
}

func runPresent(cmd *cobra.Command, arg string, opts presentOpts) error {
	sink := newSink(cmd)
	if err := validatePresentPlacementFlags(opts); err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	if present.UnsafeBrowseScheme(arg) {
		return wrapGridClientErr(sink, opts.asJSON, usageError(errors.New("javascript and data URLs are refused")))
	}

	cwd, err := os.Getwd()
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, fmt.Errorf("resolve working directory: %w", err))
	}

	ctx, cancel := context.WithTimeout(cmdContext(cmd), presentCmdTimeout)
	defer cancel()

	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	target, err := present.ParseTargetWithOrigins(arg, cwd, resolvePresentSelfOrigins(ctx, arg, client))
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	// Best-effort reachability probe for local port targets when targeting the local host.
	if target.NeedsProbe() && isLocalHostTarget(client.Target()) {
		if err := presentProbeFn(ctx, target.Port); err != nil {
			return wrapGridClientErr(sink, opts.asJSON, err)
		}
	}

	rec, err := client.GetWorkspace(ctx)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	if rec.Workspace == nil {
		return wrapGridClientErr(sink, opts.asJSON, fmt.Errorf("workspace unavailable (%s)", rec.StoreState))
	}

	receipt, err := attachPresentWebview(ctx, client, &rec, target, "", opts)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	if opts.asJSON {
		if err := sink.Envelope(receipt, nil); err != nil {
			return err
		}
	} else {
		sink.Dataf("%s\n", receipt.URL)
	}

	// --notify is fail-silent by contract (grid notify): after a successful
	// attach, send and swallow any failure.
	if cmd.Flags().Changed("notify") {
		msg := opts.notify
		if msg == presentFlagAuto {
			msg = "presenting " + target.Name
		}
		deepLink := receipt.CanonicalURL
		if deepLink == "" && receipt.TabID != "" {
			deepLink = "/" + url.PathEscape(receipt.TabID)
		}
		presentNotifyFn(ctx, "", msg, deepLink)
	}
	return nil
}

// attachPresentWebview attaches target as a Grid v2 webview Tab on the
// already-resolved client and Workspace. Both `grid present` and
// `grid present open` share this single attach path.
func attachPresentWebview(
	ctx context.Context,
	client *gridclient.Client,
	rec *gridv2.ReconciledWorkspace,
	target present.Target,
	fragment string,
	opts presentOpts,
) (presentReceipt, error) {
	ws := rec.Workspace
	if ws == nil {
		return presentReceipt{}, errors.New("workspace unavailable")
	}

	root := ""
	if target.NeedsRoot() {
		root = target.Root
	}
	resolvedURL := target.URL(ws.HostID, root, presentNowFn)
	if fragment != "" {
		resolvedURL += "#" + fragment
	}

	title := strings.TrimSpace(opts.title)
	if title == "" {
		title = strings.TrimSpace(target.Name)
	}
	if title == "" {
		title = "Preview"
	}

	focus := true
	var placement gridv2.TabPlacement
	var reusePageID string

	switch {
	case opts.solo:
		placement = gridv2.TabPlacement{
			Mode:      gridv2.PlacementSolo,
			PageTitle: title,
			Focus:     &focus,
		}
	case opts.anchor != "":
		anchorID := strings.TrimSpace(opts.anchor)
		placement = gridv2.TabPlacement{
			Mode:        gridv2.PlacementTabPane,
			AnchorTabID: anchorID,
			Focus:       &focus,
		}
		if tab, ok := ws.Tabs[anchorID]; ok {
			reusePageID = tab.PageID
		}
	default:
		targetPG := strings.TrimSpace(opts.page)
		if targetPG == "" {
			targetPG = resolveImplicitGridPageID(ctx, client, rec)
		}
		if targetPG == "" {
			placement = gridv2.TabPlacement{
				Mode:      gridv2.PlacementSolo,
				PageTitle: title,
				Focus:     &focus,
			}
		} else {
			placement = gridv2.TabPlacement{
				Mode:   gridv2.PlacementTopLeft,
				PageID: targetPG,
				Focus:  &focus,
			}
			reusePageID = targetPG
		}
	}

	// Idempotent reuse strictly within the target Page on this host (never
	// across Pages or across hosts, and never when --solo is requested).
	if !opts.solo && reusePageID != "" {
		if existing, ok := findMatchingWebviewOnPage(ws, reusePageID, resolvedURL, root); ok {
			rev := ws.Rev
			canonicalURL := existing.CanonicalURL
			if existing.Webview != nil && existing.Webview.URL != resolvedURL {
				u := resolvedURL
				updated, uerr := client.UpdateTab(ctx, existing.ID, gridv2.UpdateTabReq{
					ExpectedRev: rev,
					OpID:        opIDOrNew(""),
					WebviewURL:  &u,
				})
				if uerr != nil {
					return presentReceipt{}, uerr
				}
				rev = updated.Workspace.Rev
				canonicalURL = updated.Tab.CanonicalURL
			}
			if _, serr := client.Select(ctx, gridv2.SelectReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(""),
				PageID:      existing.PageID,
				TabID:       existing.ID,
			}); serr != nil {
				return presentReceipt{}, serr
			}
			return presentReceipt{
				URL:          resolvedURL,
				TabID:        existing.ID,
				PageID:       existing.PageID,
				HostID:       ws.HostID,
				CanonicalURL: canonicalURL,
				Reused:       true,
			}, nil
		}
	}

	created, err := client.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: ws.Rev,
		OpID:        opIDOrNew(""),
		Placement:   placement,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabWebview,
			Title: title,
			Webview: &gridv2.WebviewTabSpec{
				URL:         resolvedURL,
				PresentRoot: root,
			},
		},
	})
	if err != nil {
		return presentReceipt{}, err
	}

	return presentReceipt{
		URL:          resolvedURL,
		TabID:        created.Tab.ID,
		PageID:       created.Page.ID,
		HostID:       ws.HostID,
		CanonicalURL: created.Tab.CanonicalURL,
	}, nil
}

// findMatchingWebviewOnPage searches ONLY the specified Page within ws for an
// existing webview Tab pointing at the same target (ignoring the `?v=` cache
// buster on /present/ URLs).
func findMatchingWebviewOnPage(ws *gridv2.WorkspaceDoc, pageID, targetURL, targetRoot string) (gridv2.Tab, bool) {
	if ws == nil || pageID == "" {
		return gridv2.Tab{}, false
	}
	pg, ok := ws.Pages[pageID]
	if !ok {
		return gridv2.Tab{}, false
	}
	wantKey := normalizePresentURLForMatch(targetURL)
	for _, tid := range gridv2.AllTabIDs(pg.Layout) {
		tab, ok := ws.Tabs[tid]
		if !ok || tab.Kind != gridv2.TabWebview || tab.Webview == nil {
			continue
		}
		if tab.Webview.PresentRoot != targetRoot {
			continue
		}
		if normalizePresentURLForMatch(tab.Webview.URL) == wantKey {
			return tab, true
		}
	}
	return gridv2.Tab{}, false
}

func normalizePresentURLForMatch(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Path, "/present/") {
		return raw
	}
	q := u.Query()
	q.Del("v")
	u.RawQuery = q.Encode()
	return u.String()
}

// --- grid present open (browser shim entry point, merged from browse) ---

func runPresentOpen(cmd *cobra.Command, args []string) error {
	for _, arg := range args {
		if present.UnsafeBrowseScheme(arg) {
			return errors.New("javascript and data URLs are refused")
		}
	}
	if len(args) != 1 {
		return browsePassThrough(args)
	}
	rawTarget, _, err := present.BrowseTarget(args[0])
	if err != nil {
		return browsePassThrough(args)
	}
	fragment := ""
	if strings.HasPrefix(strings.ToLower(args[0]), "file:") {
		if u, uerr := url.Parse(args[0]); uerr == nil {
			fragment = u.Fragment
		}
	}

	ctx, cancel := context.WithTimeout(cmdContext(cmd), presentOpenTime)
	defer cancel()

	client, err := resolveGridClient(cmd)
	if err != nil || !isLocalHostTarget(client.Target()) {
		return browsePassThrough(args)
	}

	rec, err := client.GetWorkspace(ctx)
	if err != nil || rec.Workspace == nil {
		return browsePassThrough(args)
	}

	caller := resolveGridCallerContext(ctx, client, &rec)
	if !caller.Found || caller.PageID == "" {
		return browsePassThrough(args)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return browsePassThrough(args)
	}
	target, err := present.ParseTargetWithOrigins(rawTarget, cwd, resolvePresentSelfOrigins(ctx, rawTarget, client))
	if err != nil {
		return browsePassThrough(args)
	}

	_, err = attachPresentWebview(ctx, client, &rec, target, fragment, presentOpts{page: caller.PageID})
	return err
}

func browserShimDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return rkShimsDir(home)
	}
	return ""
}

func findRealXdgOpen(pathEnv, shimDir string) (string, error) {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" || (shimDir != "" && filepath.Clean(dir) == filepath.Clean(shimDir)) {
			continue
		}
		candidate, err := filepath.Abs(filepath.Join(dir, xdgOpenName))
		if err == nil && isRealXdgOpen(candidate) {
			return candidate, nil
		}
	}
	return "", errors.New("no real xdg-open found on PATH — install xdg-utils or fix PATH ordering")
}

func isRealXdgOpen(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, tmuxShimSniffLimit)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	head := string(buf[:n])
	return !strings.Contains(head, browserMarker) && !strings.Contains(head, xdgOpenMarker)
}

func browserFallbackEnv() []string {
	// xdg-open can itself consult BROWSER. Forwarding our own value would
	// re-enter the shim from the real opener on headless Linux.
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		if entry != "BROWSER="+browserShimName {
			env = append(env, entry)
		}
	}
	return env
}

func browsePassThrough(args []string) error {
	path := macOpener
	if runtime.GOOS != "darwin" {
		var err error
		path, err = findRealXdgOpen(os.Getenv("PATH"), browserShimDir())
		if err != nil {
			return err
		}
	}
	return browseExec(path, append([]string{path}, args...), browserFallbackEnv())
}
