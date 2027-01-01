package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"grid/api"
	"grid/internal/daemon/autostart"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/tailnet"

	"github.com/spf13/cobra"
)

// Package-level seams keep hosts CLI unit tests isolated from ~/.config and
// the real network.
var (
	hostsPathFn            = hosts.DefaultPath
	hostsHTTPClientFn      = func() *http.Client { return nil }
	selfHealthFn           = defaultSelfHealth
	hostsLinkDaemonStartFn = defaultHostsLinkDaemonStart
	hostsLinkAutostartFn   = defaultHostsLinkAutostart
)

const (
	hostsLinkDaemonStartTimeout = 60 * time.Second
	hostsLinkDaemonReadyWait    = 10 * time.Second
	hostsLinkAutostartTimeout   = 15 * time.Second
	hostsLinkClientTimeout      = 25 * time.Second
)

func defaultHostsLinkDaemonStart(ctx context.Context, localOrigin string) error {
	if b, err := superviseBackendFn(); err == nil {
		startCtx, cancel := context.WithTimeout(ctx, hostsLinkDaemonStartTimeout)
		defer cancel()
		if st, stErr := b.Status(startCtx); stErr == nil {
			if st.Registered && !st.Stale {
				if err := b.Start(startCtx); err != nil {
					return fmt.Errorf("start supervised local gridd: %w", err)
				}
				return waitForLocalDaemonHealth(ctx, localOrigin)
			}
			if _, err := b.Install(startCtx, autostart.SuperviseInstallOptions{Now: true}); err != nil {
				return fmt.Errorf("install and start supervised local gridd: %w", err)
			}
			return waitForLocalDaemonHealth(ctx, localOrigin)
		}
	}
	selfExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	return startLocalDaemonWithBin(ctx, selfExe, localOrigin)
}

func startLocalDaemonWithBin(ctx context.Context, binPath, localOrigin string) error {
	startCtx, cancel := context.WithTimeout(ctx, hostsLinkDaemonStartTimeout)
	defer cancel()
	cmd := exec.CommandContext(startCtx, binPath, "daemon", "start", "--if-not-running")
	out, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(out))
		if trimmed != "" {
			return fmt.Errorf("start local daemon: %s (%w)", trimmed, err)
		}
		return fmt.Errorf("start local daemon: %w", err)
	}
	return waitForLocalDaemonHealth(ctx, localOrigin)
}

func waitForLocalDaemonHealth(ctx context.Context, localOrigin string) error {
	deadline := time.Now().Add(hostsLinkDaemonReadyWait)
	for time.Now().Before(deadline) {
		if _, ok := selfHealthFn(ctx, localOrigin); ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("local daemon started, but %s/api/health is not responding yet", localOrigin)
}

func defaultHostsLinkAutostart(ctx context.Context) error {
	autoCtx, cancel := context.WithTimeout(ctx, hostsLinkAutostartTimeout)
	defer cancel()
	b, err := superviseBackendFn()
	if err != nil {
		return err
	}
	st, err := b.Status(autoCtx)
	if err != nil {
		return err
	}
	if st.Registered && !st.Stale {
		return nil
	}
	_, err = b.Install(autoCtx, autostart.SuperviseInstallOptions{Now: false})
	return err
}

func defaultSelfHealth(ctx context.Context, localOrigin string) (hosts.HealthInfo, bool) {
	shortCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	info, _, err := hosts.Probe(shortCtx, effectiveHostsHTTPClient(), localOrigin)
	if err != nil {
		return hosts.HealthInfo{}, false
	}
	return info, true
}

func selfOriginsForOrigin(localOrigin string) []string {
	origins := []string{localOrigin}
	u, err := url.Parse(localOrigin)
	if err != nil {
		return origins
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return origins
	}
	port := u.Port()
	for _, alt := range []string{"127.0.0.1", "localhost", "::1"} {
		if port != "" {
			origins = append(origins, u.Scheme+"://"+net.JoinHostPort(alt, port))
		} else if strings.Contains(alt, ":") {
			origins = append(origins, u.Scheme+"://["+alt+"]")
		} else {
			origins = append(origins, u.Scheme+"://"+alt)
		}
	}
	return origins
}

func newHostsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hosts",
		Short: "Manage remote Grid hosts (~/.config/grid/hosts.yaml)",
		Long: `Manage verified remote HTTPS and Tailscale peer hosts stored in
~/.config/grid/hosts.yaml (schema version 2).

Each entry stores a normalized HTTPS origin and its verified host_<12> ID.
Display names and accent colors are owned by each host's Settings API and
cached optionally by host_id for offline display only. Localhost is discovered
separately and never stored in hosts.yaml.

Subcommands:
  add               Register a remote HTTPS or *.ts.net Grid host
  link              Enable built-in Tailscale if needed and link this host to a peer
  list              Show all registered remote hosts and cache/review status
  default           Inspect, set, or clear the CLI default host (verified host_id)
  remove            Remove a host from hosts.yaml
  check             Probe hosts for reachability, host_id verification, and drift
  update-url        Change a verified host's URL after confirming the same host_id
  replace-identity  Explicitly confirm replacing a host's verified host_id`,
		Example: `  grid hosts add https://grid-build.tail1234.ts.net
  grid hosts add grid-build.tail1234.ts.net --no-probe
  grid hosts default host_y8m4k2qx7n3p
  grid hosts list
  grid hosts check
  grid hosts update-url host_y8m4k2qx7n3p https://grid-build-new.tail1234.ts.net
  grid hosts remove host_y8m4k2qx7n3p`,
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE:         func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}

	addCmd := &cobra.Command{
		Use:   "add <url>",
		Short: "Register a remote HTTPS or *.ts.net Grid host",
		Long: `Normalize <url> to a canonical remote HTTPS origin (accepting a bare *.ts.net
hostname and rejecting credentials, remote HTTP, and loopback addresses), probe
GET <url>/api/health to verify its durable host_<12> ID and cache its display
name and color, and save atomically to ~/.config/grid/hosts.yaml.

If the host advertises a different canonical HTTPS origin, both endpoints are
probed to verify they report the same host_id before adopting it.

Pass --no-probe (or --offline) to save an unverified address while offline;
verification occurs on a subsequent 'grid hosts check' or online add.`,
		Example: `  grid hosts add https://grid-build.tail1234.ts.net
  grid hosts add grid-build.tail1234.ts.net
  grid hosts add https://grid-build.tail1234.ts.net --no-probe
  grid hosts add https://grid-build.tail1234.ts.net --json`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE:         runHostsAdd,
	}
	addCmd.Flags().Bool("no-probe", false, "save the remote HTTPS URL offline without probing /api/health (unverified)")
	addCmd.Flags().Bool("offline", false, "save unverified if /api/health is currently unreachable")
	addCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	linkCmd := &cobra.Command{
		Use:   "link <peer>",
		Short: "Enable built-in Tailscale if needed and link this host to a peer",
		Long: `Ensure the local Grid daemon is running, ensure built-in Tailscale has a
canonical HTTPS URL (enabling it and streaming any Tailscale sign-in /
certificate progress to stderr if needed), and link this host with <peer>.

<peer> accepts either a bare *.ts.net hostname (defaulting to https://) or a
full https:// origin URL.

By default, linking is bidirectional: this host registers its canonical HTTPS
URL on <peer> and registers <peer> in this host's hosts.yaml. Pass --one-way
to register only on <peer>. Pass --bootstrap to enroll Tailscale in parallel
with background toolkit installation, then start the installed daemon and link.

Progress lines go to stderr (suppressed under --quiet); stdout prints only this
host's canonical HTTPS URL (or the JSON envelope under --json).`,
		Example: `  grid hosts link grid-loom2.tail1234.ts.net
  grid hosts link https://grid-loom2.tail1234.ts.net
  grid hosts link grid-loom2.tail1234.ts.net --one-way
  grid hosts link grid-loom2.tail1234.ts.net --json
  url=$(grid hosts link grid-loom2.tail1234.ts.net -q)`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE:         runHostsLink,
	}
	linkCmd.Flags().String("name", "", "name for this host on the peer (default: derived from /api/health)")
	linkCmd.Flags().Bool("one-way", false, "register only on <peer> without adding <peer> locally")
	linkCmd.Flags().Duration("timeout", tailscaleDefaultTimeout, "Maximum time to wait for Tailscale login and HTTPS certificate")
	linkCmd.Flags().Bool("bootstrap", false, "Enroll Tailscale in parallel with background toolkit installation, then start the daemon and link")
	linkCmd.Flags().String("install-url", bootstrapDefaultInstallURL, "Installer script URL for --bootstrap")
	_ = linkCmd.Flags().MarkHidden("install-url")
	linkCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List all registered remote hosts",
		Long:  `List every remote host from ~/.config/grid/hosts.yaml (tailnet and https). Read-only.`,
		Example: `  grid hosts list
  grid hosts list --json`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE:         runHostsList,
	}
	listCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	removeCmd := &cobra.Command{
		Use:   "remove <host_id|url|name>",
		Short: "Remove a host from ~/.config/grid/hosts.yaml",
		Long: `Remove a registered host by host_id, exact https:// URL, or unambiguous
verified display label. Clears default_host if removing the active default and
prunes its display cache entry.`,
		Example: `  grid hosts remove host_y8m4k2qx7n3p
  grid hosts remove https://grid-build.tail1234.ts.net
  grid hosts remove Build --json`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE:         runHostsRemove,
	}
	removeCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	checkCmd := &cobra.Command{
		Use:   "check [host_id|url|name...]",
		Short: "Probe hosts for reachability, identity verification, and canonicalUrl drift",
		Long: `Concurrently probe registered hosts via GET <url>/api/health (5 s timeout
per host) to verify durable host_id identity, refresh cached display names and
accent colors (including cleared values), and detect canonicalUrl drift.

Unverified offline entries are verified once reachable. Identity mismatches are
flagged and never silently overwritten. When a verified *.ts.net host reports a
different reachable *.ts.net canonicalUrl with the exact same host_id, hosts.yaml
is updated in place automatically.

Exits 1 if any checked host is unreachable or reports an identity mismatch.`,
		Example: `  grid hosts check
  grid hosts check host_y8m4k2qx7n3p
  grid hosts check --json`,
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE:         runHostsCheck,
	}
	checkCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	defaultCmd := &cobra.Command{
		Use:   "default [<host_id|url|name>]",
		Short: "Inspect, set, or clear the CLI default host",
		Long: `Inspect, set, or clear default_host in hosts.yaml.

default_host stores a verified host_<12> ID. With no arguments, prints the
configured default host (or local targeting when unset). With a selector,
resolves it unambiguously to a verified host and records its host_id. With
--clear, clears default_host (and any unresolved legacy v1 default) to restore
local targeting.`,
		Example: `  grid hosts default
  grid hosts default host_y8m4k2qx7n3p
  grid hosts default Build
  grid hosts default --clear
  grid hosts default --json`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE:         runHostsDefault,
	}
	defaultCmd.Flags().Bool("clear", false, "Clear default_host and restore local targeting")
	defaultCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	updateURLCmd := &cobra.Command{
		Use:   "update-url <host_id|url|name> <new-url>",
		Short: "Change a verified host's URL after verifying the same host_id",
		Long: `Explicitly change a verified host's registered HTTPS URL. Probes
GET <new-url>/api/health first and accepts the change ONLY when the new address
reports the exact same host_id as the existing registration.`,
		Example: `  grid hosts update-url host_y8m4k2qx7n3p https://grid-build-2.tail1234.ts.net
  grid hosts update-url Build https://build-2.example.com --json`,
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE:         runHostsUpdateURL,
	}
	updateURLCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	replaceIDCmd := &cobra.Command{
		Use:   "replace-identity <url|host_id|name>",
		Short: "Explicitly confirm replacing a host's verified host_id",
		Long: `Confirm replacing the verified host_id at an existing registration after an
identity change. Probes GET <url>/api/health to verify the server currently
advertises --confirm <new-host-id>, updates hosts.yaml atomically, and clears
default_host if it referenced the replaced host_id.`,
		Example: `  grid hosts replace-identity https://grid-build.tail1234.ts.net --confirm host_9p3n7xq2k4m8`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE:         runHostsReplaceIdentity,
	}
	replaceIDCmd.Flags().String("confirm", "", "newly observed host_<12> ID to confirm")
	replaceIDCmd.Flags().Bool("json", false, "Emit the machine-readable JSON envelope")

	cmd.AddCommand(addCmd, linkCmd, listCmd, defaultCmd, removeCmd, checkCmd, updateURLCmd, replaceIDCmd)
	for _, c := range cmd.Commands() {
		if c.Args != nil {
			c.Args = usageArgs(c.Args)
		}
	}
	return cmd
}

type hostsAddJSONResult struct {
	HostID        string          `json:"hostId,omitempty"`
	Name          string          `json:"name"`
	InstanceColor string          `json:"instanceColor,omitempty"`
	URL           string          `json:"url"`
	Transport     hosts.Transport `json:"transport"`
	Verified      bool            `json:"verified"`
	Probed        bool            `json:"probed"`
	Existing      bool            `json:"existing"`
	Warning       string          `json:"warning,omitempty"`
}

func runHostsAdd(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	noProbe, _ := cmd.Flags().GetBool("no-probe")
	allowOffline, _ := cmd.Flags().GetBool("offline")
	jsonOn, _ := cmd.Flags().GetBool("json")

	fail := func(err error) error {
		if jsonOn {
			return sink.Envelope(nil, err)
		}
		return err
	}

	origin, err := hosts.NormalizeRemoteOrigin(args[0])
	if err != nil {
		return fail(usageError(err))
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	localOrigin := resolveOrigin(ctx)
	selfOrigins := selfOriginsForOrigin(localOrigin)
	var selfCanonical, selfID string
	if info, ok := selfHealthFn(ctx, localOrigin); ok {
		selfCanonical = info.CanonicalURL
		if id, idErr := info.VerifiedHostID(); idErr == nil {
			selfID = id
		}
	}
	if hosts.IsSelf(origin, "", selfCanonical, selfOrigins) {
		return fail(fmt.Errorf("refusing to add this host (%s) to itself", origin))
	}

	path, err := hostsPathFn()
	if err != nil {
		return fail(err)
	}

	var (
		saved    hosts.Host
		existing bool
		probed   bool
		warning  string
	)
	if noProbe {
		saved, existing, err = hosts.AddOffline(path, origin)
		if err != nil {
			return fail(err)
		}
	} else {
		beforeProbe := cliTailnetApproveHook(tailnet.ApprovalPurposeHealthVerify)
		res, probeErr := hosts.ProbeAndVerifyCanonicalWithHook(ctx, effectiveHostsHTTPClient(), origin, beforeProbe)
		if probeErr != nil {
			if errors.Is(probeErr, hosts.ErrIdentityMismatch) || errors.Is(probeErr, hosts.ErrMissingHostID) {
				return fail(probeErr)
			}
			formattedErr := formatHostProbeError(origin, probeErr)
			if errors.Is(probeErr, hosts.ErrIncompatiblePeer) {
				return fail(formattedErr)
			}
			if !allowOffline {
				if formattedErr != probeErr {
					return fail(fmt.Errorf("%v (pass --offline or --no-probe to save unverified)", formattedErr))
				}
				return fail(fmt.Errorf("could not reach %s/api/health (%v) — pass --offline or --no-probe to save unverified", origin, probeErr))
			}
			if formattedErr != probeErr {
				warning = fmt.Sprintf("%v; saved unverified", formattedErr)
			} else {
				warning = fmt.Sprintf("could not reach %s/api/health (%v); saved unverified", origin, probeErr)
			}
			sink.Notef("Warning: %s\n", warning)
			saved, existing, err = hosts.AddOffline(path, origin)
			if err != nil {
				return fail(err)
			}
		} else {
			if (selfID != "" && res.HostID == selfID) || hosts.IsSelf(res.Origin, res.Health.CanonicalURL, selfCanonical, selfOrigins) {
				return fail(fmt.Errorf("refusing to add this host (%s) to itself", res.Origin))
			}
			probed = true
			saved, existing, err = hosts.UpsertVerified(path, res.Origin, res.HostID, res.Cache)
			if err != nil {
				return fail(err)
			}
		}
	}

	hf, _ := hosts.Load(path)
	displayName := hf.DisplayName(saved)
	displayColor := hf.DisplayColor(saved)

	if jsonOn {
		sink.JSONResult(hostsAddJSONResult{
			HostID:        saved.HostID,
			Name:          displayName,
			InstanceColor: displayColor,
			URL:           saved.URL,
			Transport:     hosts.ClassifyTransport(saved.URL),
			Verified:      saved.Verified(),
			Probed:        probed,
			Existing:      existing,
			Warning:       warning,
		})
		return nil
	}

	if existing {
		sink.Notef("Already registered.\n")
	}
	if saved.HostID != "" {
		sink.Dataf("Host ID:   %s\n", saved.HostID)
	} else {
		sink.Dataf("Host ID:   (unverified)\n")
	}
	sink.Dataf("Name:      %s\n", displayName)
	if displayColor != "" {
		sink.Dataf("Color:     %s\n", displayColor)
	}
	sink.Dataf("URL:       %s\n", saved.URL)
	sink.Dataf("Transport: %s\n", hosts.ClassifyTransport(saved.URL))
	return nil
}

type hostsListJSONEntry struct {
	HostID        string          `json:"hostId,omitempty"`
	Name          string          `json:"name"`
	InstanceColor string          `json:"instanceColor,omitempty"`
	URL           string          `json:"url"`
	Transport     hosts.Transport `json:"transport"`
	Verified      bool            `json:"verified"`
	Default       bool            `json:"default,omitempty"`
}

func runHostsList(cmd *cobra.Command, _ []string) error {
	sink := newSink(cmd)
	jsonOn, _ := cmd.Flags().GetBool("json")

	hPath, err := hostsPathFn()
	if err != nil {
		return err
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		return err
	}

	entries := make([]hostsListJSONEntry, 0, len(hf.Hosts))
	for _, h := range hf.Hosts {
		entries = append(entries, hostsListJSONEntry{
			HostID:        h.HostID,
			Name:          hf.DisplayName(h),
			InstanceColor: hf.DisplayColor(h),
			URL:           h.URL,
			Transport:     hosts.ClassifyTransport(h.URL),
			Verified:      h.Verified(),
			Default:       hf.DefaultHost != "" && h.HostID == hf.DefaultHost,
		})
	}

	if jsonOn {
		res := map[string]any{"hosts": entries}
		if hf.DefaultHost != "" {
			res["defaultHost"] = hf.DefaultHost
		}
		if hf.LegacyDefaultName != "" {
			res["legacyDefaultHost"] = hf.LegacyDefaultName
		}
		if len(hf.LegacyIssues) > 0 {
			res["legacyIssues"] = hf.LegacyIssues
		}
		sink.JSONResult(res)
		return nil
	}

	for _, iss := range hf.LegacyIssues {
		sink.Notef("Review: %s\n", iss.Message)
	}

	if len(entries) == 0 {
		if hf.DefaultHost != "" {
			sink.Notef("Warning: default_host %q is set but no hosts are registered — run 'grid hosts default --clear'\n", hf.DefaultHost)
		}
		sink.Dataf("No hosts registered. Add one: grid hosts add <https-url>\n")
		return nil
	}

	w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
	fmt.Fprintln(w, "HOST_ID\tNAME\tSTATUS\tTRANSPORT\tURL")
	for _, e := range entries {
		idCol := e.HostID
		if idCol == "" {
			idCol = "-"
		}
		if e.Default {
			idCol += " *"
		}
		status := "unverified"
		if e.Verified {
			status = "verified"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", idCol, e.Name, status, e.Transport, e.URL)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if hf.DefaultHost != "" && hf.FindByID(hf.DefaultHost) == nil {
		sink.Notef("Warning: default_host %q is not registered in hosts.yaml — run 'grid hosts default --clear'\n", hf.DefaultHost)
	}
	return nil
}

func runHostsDefault(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	clearFlag, _ := cmd.Flags().GetBool("clear")
	jsonOn, _ := cmd.Flags().GetBool("json")

	if clearFlag && len(args) > 0 {
		return usageError(errors.New("cannot combine <host> with --clear"))
	}

	hPath, err := hostsPathFn()
	if err != nil {
		return err
	}

	if clearFlag {
		_, wasSet, err := hosts.ClearDefaultHost(hPath)
		if err != nil {
			return err
		}
		if jsonOn {
			sink.JSONResult(map[string]any{
				"defaultHost": "",
				"mode":        "local",
				"cleared":     wasSet,
			})
			return nil
		}
		if wasSet {
			sink.Dataf("Cleared default host (targeting local server).\n")
		} else {
			sink.Dataf("No default host configured (targeting local server).\n")
		}
		return nil
	}

	if len(args) == 1 {
		selector := strings.TrimSpace(args[0])
		hf, err := hosts.Load(hPath)
		if err != nil {
			return err
		}
		target, rerr := hf.ResolveVerified(selector)
		if rerr != nil {
			if jsonOn {
				sink.JSONError(envelopeError{
					Code:    envelopeCodeUsage,
					Message: rerr.Error(),
					Hint:    "grid hosts list",
				})
			}
			return usageError(rerr)
		}
		updated, err := hosts.SetDefaultHost(hPath, target.HostID)
		if err != nil {
			return err
		}
		saved := updated.FindByID(target.HostID)
		name := updated.DisplayName(*saved)
		if jsonOn {
			sink.JSONResult(map[string]any{
				"defaultHost": saved.HostID,
				"hostId":      saved.HostID,
				"name":        name,
				"url":         saved.URL,
				"transport":   hosts.ClassifyTransport(saved.URL),
				"mode":        "remote",
			})
			return nil
		}
		sink.Dataf("Default host: %s (%s, %s)\n", saved.HostID, name, saved.URL)
		return nil
	}

	// Inspect current default host.
	hf, err := hosts.Load(hPath)
	if err != nil {
		return err
	}
	if hf.LegacyDefaultName != "" {
		warnMsg := fmt.Sprintf("legacy default_host %q requires verification/review — run 'grid hosts check' then 'grid hosts default <host>' or 'grid hosts default --clear'", hf.LegacyDefaultName)
		if jsonOn {
			sink.JSONResult(map[string]any{
				"defaultHost":       "",
				"legacyDefaultHost": hf.LegacyDefaultName,
				"mode":              "review_required",
				"dangling":          false,
				"warning":           warnMsg,
			})
			return nil
		}
		sink.Notef("Warning: %s\n", warnMsg)
		sink.Dataf("Default host: %s (legacy — verification required)\n", hf.LegacyDefaultName)
		return nil
	}
	if hf.DefaultHost == "" {
		if jsonOn {
			sink.JSONResult(map[string]any{
				"defaultHost": "",
				"mode":        "local",
				"dangling":    false,
			})
			return nil
		}
		sink.Dataf("No default host configured (targeting local server).\n")
		return nil
	}

	if h := hf.FindByID(hf.DefaultHost); h != nil {
		name := hf.DisplayName(*h)
		if jsonOn {
			sink.JSONResult(map[string]any{
				"defaultHost": h.HostID,
				"hostId":      h.HostID,
				"name":        name,
				"url":         h.URL,
				"transport":   hosts.ClassifyTransport(h.URL),
				"mode":        "remote",
				"dangling":    false,
			})
			return nil
		}
		sink.Dataf("Default host: %s (%s, %s)\n", h.HostID, name, h.URL)
		return nil
	}

	warnMsg := fmt.Sprintf("default_host %q is not registered in hosts.yaml — run 'grid hosts default --clear'", hf.DefaultHost)
	if jsonOn {
		sink.JSONResult(map[string]any{
			"defaultHost": hf.DefaultHost,
			"mode":        "remote",
			"dangling":    true,
			"warning":     warnMsg,
		})
		return nil
	}
	sink.Notef("Warning: %s\n", warnMsg)
	sink.Dataf("Default host: %s (missing from hosts.yaml)\n", hf.DefaultHost)
	return nil
}

func runHostsRemove(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	jsonOn, _ := cmd.Flags().GetBool("json")

	selector := strings.TrimSpace(args[0])
	if selector == "" {
		return usageError(errors.New("host selector is required"))
	}

	hPath, err := hostsPathFn()
	if err != nil {
		return err
	}

	var removedHost hosts.Host
	var removedName string
	var clearedDefault bool
	removed := false
	_, err = hosts.Update(hPath, func(f *hosts.File) (bool, error) {
		target, rerr := f.ResolveForManagement(selector)
		if rerr != nil {
			return false, rerr
		}
		removedHost = *target
		removedName = f.DisplayName(*target)
		prevDefault := f.DefaultHost
		var next hosts.File
		var ok bool
		if target.HostID != "" {
			next, ok = f.RemoveByID(target.HostID)
		} else {
			next, ok = f.RemoveByURL(target.URL)
		}
		if !ok {
			return false, nil
		}
		clearedDefault = prevDefault != "" && next.DefaultHost == ""
		*f = next
		removed = true
		return true, nil
	})
	if err != nil {
		if errors.Is(err, hosts.ErrAmbiguousHost) {
			if jsonOn {
				sink.JSONError(envelopeError{Code: envelopeCodeUsage, Message: err.Error(), Hint: "grid hosts list"})
			}
			return usageError(err)
		}
		if errors.Is(err, hosts.ErrHostNotFound) {
			msg := fmt.Sprintf("unknown host %q", selector)
			hint := "grid hosts list"
			if jsonOn {
				sink.JSONError(envelopeError{Code: envelopeCodeOperational, Message: msg, Hint: hint})
				return errors.New(msg)
			}
			return fmt.Errorf("%s\nHint: %s", msg, hint)
		}
		if jsonOn {
			sink.JSONError(envelopeError{Code: envelopeCodeForErr(err), Message: err.Error()})
		}
		return err
	}
	if !removed {
		return fmt.Errorf("unknown host %q\nHint: grid hosts list", selector)
	}

	if clearedDefault && !jsonOn {
		sink.Notef("Cleared default_host (was %s).\n", removedHost.HostID)
	}

	if jsonOn {
		res := map[string]any{
			"hostId":  removedHost.HostID,
			"name":    removedName,
			"url":     removedHost.URL,
			"removed": true,
		}
		if clearedDefault {
			res["clearedDefault"] = true
		}
		sink.JSONResult(res)
		return nil
	}
	if removedHost.HostID != "" {
		sink.Dataf("Removed host %s (%s, %s)\n", removedHost.HostID, removedName, removedHost.URL)
	} else {
		sink.Dataf("Removed host %s\n", removedHost.URL)
	}
	return nil
}

func runHostsCheck(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	jsonOn, _ := cmd.Flags().GetBool("json")

	hPath, err := hostsPathFn()
	if err != nil {
		return err
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		return err
	}

	var targets []hosts.CheckTarget
	if len(args) == 0 {
		targets = make([]hosts.CheckTarget, 0, len(hf.Hosts))
		for _, h := range hf.Hosts {
			targets = append(targets, hosts.CheckTarget{
				HostID:    h.HostID,
				Name:      hf.DisplayName(h),
				URL:       h.URL,
				Transport: hosts.ClassifyTransport(h.URL),
			})
		}
	} else {
		targets = make([]hosts.CheckTarget, 0, len(args))
		for _, sel := range args {
			h, rerr := hf.ResolveForManagement(sel)
			if rerr != nil {
				return usageError(rerr)
			}
			targets = append(targets, hosts.CheckTarget{
				HostID:    h.HostID,
				Name:      hf.DisplayName(*h),
				URL:       h.URL,
				Transport: hosts.ClassifyTransport(h.URL),
			})
		}
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	beforeCanon := cliTailnetApproveHook(tailnet.ApprovalPurposeHealthVerify)
	results := hosts.CheckAndRefreshWithHook(ctx, effectiveHostsHTTPClient(), hPath, targets, hosts.DefaultCheckConcurrency, beforeCanon)
	for i := range results {
		if rawErr := results[i].RawError(); rawErr != nil {
			results[i].Error = formatHostProbeError(results[i].URL, rawErr).Error()
		}
	}

	reachable := 0
	unreachable := 0
	mismatches := 0
	for _, res := range results {
		if res.IdentityMismatch {
			mismatches++
		}
		if res.Reachable {
			reachable++
		} else {
			unreachable++
		}
	}

	var verdictErr error
	switch {
	case mismatches > 0 && unreachable > 0:
		verdictErr = fmt.Errorf("%d host(s) unreachable and %d host identity mismatch(es)", unreachable, mismatches)
	case mismatches > 0:
		verdictErr = fmt.Errorf("%d of %d host(s) reported an identity mismatch", mismatches, len(results))
	case unreachable > 0:
		verdictErr = fmt.Errorf("%d of %d host(s) unreachable", unreachable, len(results))
	}

	if jsonOn {
		payload := map[string]any{
			"results":     results,
			"reachable":   reachable,
			"unreachable": unreachable,
			"mismatches":  mismatches,
		}
		return sink.Envelope(payload, verdictErr)
	}

	if len(results) == 0 {
		sink.Dataf("No hosts registered. Add one: grid hosts add <https-url>\n")
		return nil
	}

	w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
	fmt.Fprintln(w, "HOST_ID\tNAME\tTRANSPORT\tSTATUS\tVERSION\tDRIFT\tURL")
	for _, res := range results {
		idCol := res.HostID
		if idCol == "" {
			idCol = "-"
		}
		status := "reachable"
		if !res.Reachable {
			status = "unreachable"
		} else if res.IdentityMismatch {
			status = "identity-mismatch"
		} else if !res.Verified {
			status = "unverified"
		}
		drift := "-"
		if res.AutoSwitched {
			drift = "updated"
		} else if res.Drift {
			drift = "yes -> " + res.CanonicalURL
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			idCol, res.Name, res.Transport, status, optionalColumn(res.Version), drift, res.URL)
	}
	if err := w.Flush(); err != nil {
		return err
	}

	for _, res := range results {
		if res.AutoSwitched {
			sink.Notef("%s: updated url -> %s (was %s)\n", res.HostID, res.URL, res.PreviousURL)
			continue
		}
		if res.Error != "" {
			sink.Notef("%s (%s): %s\n", res.Name, res.URL, res.Error)
		}
	}

	return verdictErr
}

func runHostsUpdateURL(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	jsonOn, _ := cmd.Flags().GetBool("json")
	fail := func(err error) error {
		if jsonOn {
			return sink.Envelope(nil, err)
		}
		return err
	}

	selector := strings.TrimSpace(args[0])
	newOrigin, err := hosts.NormalizeRemoteOrigin(args[1])
	if err != nil {
		return fail(usageError(err))
	}

	hPath, err := hostsPathFn()
	if err != nil {
		return fail(err)
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		return fail(err)
	}
	target, rerr := hf.ResolveForManagement(selector)
	if rerr != nil {
		return fail(usageError(rerr))
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	localOrigin := resolveOrigin(ctx)
	selfOrigins := selfOriginsForOrigin(localOrigin)
	var selfCanonical, selfID string
	if info, ok := selfHealthFn(ctx, localOrigin); ok {
		selfCanonical = info.CanonicalURL
		if id, idErr := info.VerifiedHostID(); idErr == nil {
			selfID = id
		}
	}

	if approve := cliTailnetApproveHook(tailnet.ApprovalPurposeHealthVerify); approve != nil {
		if aerr := approve(ctx, newOrigin); aerr != nil {
			return fail(formatHostProbeError(newOrigin, aerr))
		}
	}

	updated, cache, err := hosts.VerifyAndUpdateURL(
		ctx,
		effectiveHostsHTTPClient(),
		hPath,
		*target,
		newOrigin,
		selfID,
		selfCanonical,
		selfOrigins,
	)
	if err != nil {
		return fail(formatHostProbeError(newOrigin, err))
	}

	if jsonOn {
		sink.JSONResult(map[string]any{
			"hostId":        updated.HostID,
			"name":          cache.Name,
			"instanceColor": cache.InstanceColor,
			"previousUrl":   target.URL,
			"url":           updated.URL,
			"transport":     hosts.ClassifyTransport(updated.URL),
		})
		return nil
	}
	sink.Dataf("Updated %s: %s -> %s\n", updated.HostID, target.URL, updated.URL)
	return nil
}

func runHostsReplaceIdentity(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	confirmID, _ := cmd.Flags().GetString("confirm")
	jsonOn, _ := cmd.Flags().GetBool("json")
	fail := func(err error) error {
		if jsonOn {
			return sink.Envelope(nil, err)
		}
		return err
	}

	confirmID = strings.TrimSpace(confirmID)
	if err := gridv2.ValidateHostID(confirmID); err != nil {
		return fail(usageError(fmt.Errorf("--confirm requires a valid host_<12> ID: %v", err)))
	}

	hPath, err := hostsPathFn()
	if err != nil {
		return fail(err)
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		return fail(err)
	}
	target, rerr := hf.ResolveForManagement(strings.TrimSpace(args[0]))
	if rerr != nil {
		return fail(usageError(rerr))
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	info, _, err := hosts.Probe(ctx, effectiveHostsHTTPClient(), target.URL)
	if err != nil {
		formatted := formatHostProbeError(target.URL, err)
		if formatted != err {
			return fail(formatted)
		}
		return fail(fmt.Errorf("could not reach %s/api/health (%w)", target.URL, err))
	}
	actualID, err := info.VerifiedHostID()
	if err != nil {
		return fail(err)
	}
	if actualID != confirmID {
		return fail(&hosts.IdentityMismatchError{
			URL:            target.URL,
			ExpectedHostID: confirmID,
			ActualHostID:   actualID,
		})
	}

	updated, clearedDefault, err := hosts.ReplaceIdentity(hPath, target.URL, confirmID, info.CacheEntry())
	if err != nil {
		return fail(err)
	}

	if clearedDefault && !jsonOn {
		sink.Notef("Cleared default_host because the previous host identity was replaced.\n")
	}
	if jsonOn {
		sink.JSONResult(map[string]any{
			"url":            updated.URL,
			"previousHostId": target.HostID,
			"hostId":         updated.HostID,
			"name":           info.DisplayName(),
			"instanceColor":  info.DisplayColor(),
			"clearedDefault": clearedDefault,
		})
		return nil
	}
	sink.Dataf("Replaced identity for %s: %s -> %s\n", updated.URL, optionalColumn(target.HostID), updated.HostID)
	return nil
}

type hostsLinkJSONResult struct {
	SelfURL         string                `json:"selfUrl"`
	SelfName        string                `json:"selfName,omitempty"`
	PeerURL         string                `json:"peerUrl"`
	PeerName        string                `json:"peerName,omitempty"`
	Linked          bool                  `json:"linked"`
	Mutual          bool                  `json:"mutual"`
	ExistingOnPeer  bool                  `json:"existingOnPeer"`
	ExistingLocally bool                  `json:"existingLocally"`
	Warning         string                `json:"warning,omitempty"`
	Code            hosts.LinkFailureCode `json:"code,omitempty"`
	FallbackCommand string                `json:"fallbackCommand,omitempty"`
}

type hostsLinkErrorDoc struct {
	Error           string `json:"error"`
	Code            string `json:"code"`
	Hint            string `json:"hint"`
	SelfURL         string `json:"selfUrl"`
	PeerURL         string `json:"peerUrl"`
	FallbackCommand string `json:"fallbackCommand"`
}

func failHostsLink(sink outputSink, jsonOn bool, err error) error {
	if jsonOn {
		return sink.Envelope(nil, err)
	}
	return err
}

func runHostsLink(cmd *cobra.Command, args []string) error {
	sink := newSink(cmd)
	nameFlag, _ := cmd.Flags().GetString("name")
	oneWay, _ := cmd.Flags().GetBool("one-way")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	bootstrap, _ := cmd.Flags().GetBool("bootstrap")
	installURL, _ := cmd.Flags().GetString("install-url")
	jsonOn, _ := cmd.Flags().GetBool("json")

	if bootstrap {
		defer cleanupBootstrapTmp()
	}

	peerOrigin, err := hosts.NormalizePeerOrigin(args[0])
	if err != nil {
		return failHostsLink(sink, jsonOn, usageError(err))
	}
	explicitName := strings.TrimSpace(nameFlag)
	if explicitName != "" {
		if msg := hosts.ValidateName(explicitName); msg != "" {
			return failHostsLink(sink, jsonOn, usageError(fmt.Errorf("invalid --name: %s", msg)))
		}
	}
	if timeout <= 0 {
		return failHostsLink(sink, jsonOn, usageError(errors.New("--timeout must be positive")))
	}
	if bootstrap {
		if err := validateBootstrapInstallURL(installURL); err != nil {
			return failHostsLink(sink, jsonOn, usageError(fmt.Errorf("invalid --install-url: %w", err)))
		}
		if err := runHostsLinkBootstrap(cmd, sink, hostsLinkBootstrapOpts{
			peerOrigin:   peerOrigin,
			explicitName: explicitName,
			oneWay:       oneWay,
			timeout:      timeout,
			jsonOn:       jsonOn,
			installURL:   strings.TrimSpace(installURL),
		}); err != nil {
			return failHostsLink(sink, jsonOn, err)
		}
		return nil
	}

	ctx := cmdContext(cmd)
	localOrigin := tailscaleOriginFn(ctx)

	if _, ok := selfHealthFn(ctx, localOrigin); !ok {
		sink.Notef("Starting local Grid daemon...\n")
		if err := hostsLinkDaemonStartFn(ctx, localOrigin); err != nil {
			return failHostsLink(sink, jsonOn, err)
		}
	}

	st, err := tailscaleFetchStatus(ctx, localOrigin)
	if err != nil {
		return failHostsLink(sink, jsonOn, err)
	}
	needsTailscale := strings.TrimSpace(st.CanonicalURL) == "" ||
		(isTailnetOrigin(peerOrigin, st.Tailnet) && st.State != tailnet.StateReady && !st.CanReachHosts)
	if needsTailscale {
		if !st.Enabled {
			sink.Notef("Enabling built-in Tailscale on this host...\n")
			if err := tailscalePostJSON(ctx, localOrigin, "/api/settings", map[string]any{"tailscale.enabled": true}, nil); err != nil {
				return failHostsLink(sink, jsonOn, err)
			}
		}
		if _, err := pollTailscaleReady(ctx, localOrigin, timeout, sink); err != nil {
			return failHostsLink(sink, jsonOn, err)
		}
	}

	if err := hostsLinkAutostartFn(ctx); err != nil {
		sink.Notef("Note: could not enable OS supervision for gridd (%v); run 'grid daemon supervise on' manually if needed.\n", err)
	}

	if err := linkPeerAndReport(ctx, sink, localOrigin, peerOrigin, explicitName, oneWay, jsonOn); err != nil {
		return failHostsLink(sink, jsonOn, err)
	}
	return nil
}

func linkPeerAndReport(ctx context.Context, sink outputSink, localOrigin, peerOrigin, explicitName string, oneWay, jsonOn bool) error {
	linkCtx, cancel := context.WithTimeout(ctx, hostsLinkClientTimeout)
	defer cancel()

	reqBody := struct {
		PeerURL string `json:"peerUrl"`
		Name    string `json:"name,omitempty"`
		OneWay  bool   `json:"oneWay,omitempty"`
	}{
		PeerURL: peerOrigin,
		Name:    explicitName,
		OneWay:  oneWay,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(linkCtx, http.MethodPost, localOrigin+"/api/hosts/link", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.HeaderAPIVersion, strconv.Itoa(api.APIVersionCurrent))

	resp, err := tailscaleHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("grid daemon unreachable at %s — start it with 'grid daemon start'", localOrigin)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, tailscaleBodyCap))
	if err != nil {
		return fmt.Errorf("read response from /api/hosts/link: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errDoc hostsLinkErrorDoc
		if json.Unmarshal(raw, &errDoc) == nil {
			if resp.StatusCode == http.StatusBadGateway {
				if code, cerr := hosts.ParseLinkFailureCode(errDoc.Code); cerr == nil && code != hosts.LinkFailureNone && strings.TrimSpace(errDoc.SelfURL) != "" {
					return reportHostsLinkFallback(sink, code, errDoc, peerOrigin, explicitName, jsonOn)
				}
			}
			if errDoc.Error != "" {
				return errors.New(errDoc.Error)
			}
		}
		return fmt.Errorf("POST /api/hosts/link returned %d", resp.StatusCode)
	}

	var res hostsLinkJSONResult
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &res); err != nil {
			return fmt.Errorf("decode response from /api/hosts/link: %w", err)
		}
	}
	res.Linked = true

	if res.Warning != "" {
		sink.Notef("Warning: %s\n", res.Warning)
	}
	if res.Mutual {
		sink.Notef("Linked %s (%s) <-> %s (%s)\n", res.SelfURL, res.SelfName, res.PeerURL, res.PeerName)
	} else if oneWay {
		sink.Notef("Linked %s (%s) -> %s (one-way)\n", res.SelfURL, res.SelfName, res.PeerURL)
	} else {
		sink.Notef("Linked %s (%s) -> %s (reverse registration on this host needs attention)\n", res.SelfURL, res.SelfName, res.PeerURL)
	}

	if jsonOn {
		return sink.Envelope(res, nil)
	}
	sink.Dataf("%s\n", res.SelfURL)
	return nil
}

func reportHostsLinkFallback(
	sink outputSink,
	code hosts.LinkFailureCode,
	errDoc hostsLinkErrorDoc,
	peerOrigin, _ string,
	jsonOn bool,
) error {
	selfURL := strings.TrimSpace(errDoc.SelfURL)
	peerURL := strings.TrimSpace(errDoc.PeerURL)
	if peerURL == "" {
		peerURL = peerOrigin
	}
	fallbackCmd := strings.TrimSpace(errDoc.FallbackCommand)
	if fallbackCmd == "" {
		fallbackCmd = hosts.FormatFallbackAddCommand(selfURL)
	}

	reason := formatHostsLinkNoAccessReason(code, peerURL, errDoc.Error)
	sink.Notef("✓ Grid is ready on this host (%s).\n", selfURL)
	sink.Notef("%s\n", reason)
	if fallbackCmd != "" {
		sink.Notef("\nFinish linking from the other machine:\n  %s\n", fallbackCmd)
	}

	if jsonOn {
		return sink.Envelope(hostsLinkJSONResult{
			SelfURL:         selfURL,
			PeerURL:         peerURL,
			Linked:          false,
			Warning:         reason,
			Code:            code,
			FallbackCommand: fallbackCmd,
		}, nil)
	}
	sink.Dataf("%s\n", selfURL)
	return nil
}

func formatHostsLinkNoAccessReason(code hosts.LinkFailureCode, peerURL, peerErr string) string {
	//exhaustive:enforce
	switch code {
	case hosts.LinkFailurePeerUnreachable:
		return fmt.Sprintf("Could not link automatically to %s — this host has no access to it or the peer is unreachable (Tailscale ACLs may block this direction, or the peer may be offline).", peerURL)
	case hosts.LinkFailurePeerForbidden:
		detail := strings.TrimSpace(peerErr)
		if detail != "" {
			return fmt.Sprintf("Could not link automatically to %s — access was denied by the peer (%s).", peerURL, detail)
		}
		return fmt.Sprintf("Could not link automatically to %s — access was denied by the peer.", peerURL)
	case hosts.LinkFailureNone:
		return fmt.Sprintf("Could not link automatically to %s — this host does not have access to it.", peerURL)
	}
	return fmt.Sprintf("Could not link automatically to %s — this host does not have access to it.", peerURL)
}
