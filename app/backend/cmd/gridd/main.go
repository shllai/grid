package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"grid/api"
	"grid/internal/buildid"
	"grid/internal/daemon/autostart"
	"grid/internal/gridpages"
	"grid/internal/portpolicy"
	"grid/internal/serverboot"
	"grid/internal/serverruntime"
	"grid/internal/tmux"
)

// version is set at build time via ldflags: -X main.version=...
var version = "dev"

// telemetryRelease is "true" only in binaries the release workflow builds
// (-X main.telemetryRelease=true).
var telemetryRelease string

func displayVersion() string {
	if version == "dev" || strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintf(w, `gridd — headless foreground Grid server

Usage:
  gridd [flags]

Flags:
  -h, --help       Show help and exit
  -v, --version    Show version and exit

Environment variables:
  GRID_HOST               Host interface to bind (default "127.0.0.1")
  GRID_PORT               Port to bind (default %[1]d)
  GRID_CODE_SERVER_PORT   Override code-server proxy port (default GRID_PORT+2)
  GRID_CONFIG_DIR         Override config directory (default ~/.config/grid)
  XDG_STATE_HOME          Override state directory (stores grid/state.db and mux/)
  GRID_DAEMON_LOG         Optional file path to tee structured server logs
  LOG_LEVEL               Set "debug" for verbose logging

Port resolution (lowest to highest):
  default %[1]d < 'port:' in ~/.config/grid/config.yaml < GRID_PORT

Exit status:
  0   Clean shutdown (also an unusable state.db under launchd, which would
      otherwise restart gridd forever)
  1   Startup or server error; a restart may help
  2   Usage error
  %[2]d  state.db is damaged or has another schema version; a restart cannot help

Notes:
  gridd runs strictly in the foreground and serves the HTTP/WebSocket API
  without embedding or serving the browser UI. For the transition browser UI
  entrypoint (with /mcp), use 'grid serve'.
`, portpolicy.DaemonDefault, autostart.GriddExitStoreUnusable)
}

func mergeRuntimeHooks(extra serverboot.Hooks) serverboot.Hooks {
	rt := serverruntime.New(serverruntime.Options{})
	hooks := serverboot.Hooks{
		WirePlanCallbacks: func(ctx context.Context, apiServer *api.Server) {
			rt.AttachServer(ctx, apiServer)
		},
		BuildHostOperatorLoop: rt.BuildHostOperatorLoop,
		CronSessionRespawner:  rt.CronSessionRespawner,
	}
	if extra.TmuxVersionProbe != nil {
		hooks.TmuxVersionProbe = extra.TmuxVersionProbe
	}
	if extra.GHHooksWatch != nil {
		hooks.GHHooksWatch = extra.GHHooksWatch
	}
	if extra.WireMCP != nil {
		hooks.WireMCP = extra.WireMCP
	}
	if extra.BuildHostOperatorLoop != nil {
		hooks.BuildHostOperatorLoop = extra.BuildHostOperatorLoop
	}
	if extra.CronSessionRespawner != nil {
		hooks.CronSessionRespawner = extra.CronSessionRespawner
	}
	if extra.WirePlanCallbacks != nil {
		hooks.WirePlanCallbacks = extra.WirePlanCallbacks
	}
	if extra.Autorestore.EnabledFn != nil || extra.Autorestore.BackendFor != nil || extra.Autorestore.RunFn != nil {
		hooks.Autorestore = extra.Autorestore
	}
	if extra.Launcher.ResolveSelf != nil || extra.Launcher.LauncherPath != nil || extra.Launcher.Lstat != nil || extra.Launcher.Readlink != nil || extra.Launcher.ReplaceSymlink != nil {
		hooks.Launcher = extra.Launcher
	}
	if extra.GigFacts != nil {
		hooks.GigFacts = extra.GigFacts
	}
	if extra.OnServerReady != nil {
		hooks.OnServerReady = extra.OnServerReady
	}
	return hooks
}

func runArgs(ctx context.Context, args []string, stdout, stderr io.Writer, bindAddr string, hooks serverboot.Hooks) int {
	fs := flag.NewFlagSet("gridd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var showVersion bool
	var showHelp bool
	fs.BoolVar(&showVersion, "version", false, "print version and exit")
	fs.BoolVar(&showVersion, "v", false, "print version and exit")
	fs.BoolVar(&showHelp, "help", false, "show help and exit")
	fs.BoolVar(&showHelp, "h", false, "show help and exit")
	fs.Usage = func() { printUsage(stderr) }

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if showHelp {
		printUsage(stdout)
		return 0
	}
	if showVersion {
		_, _ = fmt.Fprintf(stdout, "gridd version %s\n", displayVersion())
		return 0
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "gridd: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	tmux.EnsureUTF8Locale()
	if err := serverboot.Run(ctx, serverboot.Options{
		Version:          version,
		TelemetryRelease: telemetryRelease == "true",
		ServerMode:       api.ServerModeHeadless,
		BindAddr:         bindAddr,
		Hooks:            mergeRuntimeHooks(hooks),
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "gridd: %v\n", err)
		if gridpages.IsUnusableStoreError(err) {
			_, _ = fmt.Fprintf(stderr, "gridd: restarting will not help; run `%s daemon supervise diagnose` for recovery steps\n", buildid.Current().BinaryName)
		}
		return autostart.GriddExitCode(err, runtime.GOOS, os.Getppid())
	}
	return 0
}

func main() {
	os.Exit(runArgs(context.Background(), os.Args[1:], os.Stdout, os.Stderr, "", serverboot.Hooks{}))
}
