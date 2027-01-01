package api

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"grid/internal/apphome"
	"grid/internal/buildid"
	"grid/internal/codebridge"
	"grid/internal/gmux"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/settings"
	"grid/internal/tmux"
)

const healthProbeTimeout = 2 * time.Second

// HealthGmuxCapability reports request-derived gmuxd availability,
// version, and active workspace daemon count.
type HealthGmuxCapability struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Running   int    `json:"running"`
}

// HealthTmuxCapability reports request-derived tmux availability, version, and
// whether tmux is optional on standalone Grid.
type HealthTmuxCapability struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Optional  bool   `json:"optional"`
}

// HealthHostIdentity carries durable host identity and display metadata on GET /api/health.
type HealthHostIdentity struct {
	ID                    string `json:"id,omitempty"`
	Hostname              string `json:"hostname"`
	OS                    string `json:"os"`
	Arch                  string `json:"arch"`
	InstanceName          string `json:"instanceName,omitempty"`
	InstanceColor         string `json:"instanceColor,omitempty"`
	CanonicalURL          string `json:"canonicalUrl,omitempty"`
	CanonicalOrigin       string `json:"canonical_url,omitempty"`
	CanonicalOriginSource string `json:"canonicalOriginSource,omitempty"`
}

// HealthStoreInfo summarizes schema v3 store and sole-writer posture on GET /api/health.
type HealthStoreInfo struct {
	SchemaVersion int  `json:"schemaVersion"`
	SoleWriter    bool `json:"soleWriter"`
}

// HealthCapabilities summarizes live server capabilities derived from runtime wiring and probes.
type HealthCapabilities struct {
	Headless       bool `json:"headless"`
	UI             bool `json:"ui"`
	GridStore      bool `json:"gridStore"`
	SoleWriter     bool `json:"soleWriter"`
	Gmux           bool `json:"gmux"`
	Tmux           bool `json:"tmux"`
	MCP            bool `json:"mcp"`
	Tunnel         bool `json:"tunnel"`
	CodeBridge     bool `json:"codeBridge"`
	APINegotiation bool `json:"apiNegotiation"`
	Hop            bool `json:"hop"`
	Git            bool `json:"git"`
	GH             bool `json:"gh"`
	WT             bool `json:"wt"`
	Fab            bool `json:"fab"`
	LinearAuth     bool `json:"linearAuth"`
}

var (
	probeHealthGmuxFn       = probeHealthGmux
	probeHealthTmuxFn       = probeHealthTmux
	probeHealthCodeBridgeFn = codebridge.HasAssets
	probeHealthHopFn        = probeHealthHop
	probeHealthBinaryFn     = probeHealthBinary
	probeHealthLinearAuthFn = func(s *Server) bool { return s.planConfigured() }
)

func probeHealthHop(ctx context.Context, hopOps HopOps) bool {
	if hopOps != nil {
		probeCtx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
		defer cancel()
		res, err := hopOps.List(probeCtx)
		return err == nil && res.Status == hop.StatusReady
	}
	if _, err := exec.LookPath("hop"); err != nil {
		return false
	}
	return hasHopConfigFile()
}

func hasHopConfigFile() bool {
	if explicit := strings.TrimSpace(os.Getenv("HOP_CONFIG")); explicit != "" {
		info, err := os.Stat(explicit)
		return err == nil && !info.IsDir() && info.Size() > 0
	}
	var candidates []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "hop", "hop.yaml"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".config", "hop", "hop.yaml"))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return true
		}
	}
	return false
}

func probeHealthBinary(_ context.Context, name string) bool {
	bin, err := exec.LookPath(name)
	return err == nil && strings.TrimSpace(bin) != ""
}

func probeHealthGmux(ctx context.Context) HealthGmuxCapability {
	running := 0
	if muxDir, err := apphome.MuxDir(); err == nil {
		running = gmux.CountActiveSockets(muxDir)
	}
	bin, err := exec.LookPath("gmuxd")
	if err != nil {
		return HealthGmuxCapability{Available: false, Running: running}
	}
	probeCtx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, bin, "--version").Output()
	if err != nil {
		return HealthGmuxCapability{Available: false, Running: running}
	}
	return HealthGmuxCapability{
		Available: true,
		Version:   strings.TrimSpace(string(out)),
		Running:   running,
	}
}

func probeHealthTmux(ctx context.Context) HealthTmuxCapability {
	probeCtx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
	defer cancel()
	v, ok := tmux.CurrentVersion(probeCtx)
	if !ok {
		return HealthTmuxCapability{Available: false, Optional: true}
	}
	ver := v.Raw
	if ver != "" && !strings.HasPrefix(ver, "tmux ") {
		ver = "tmux " + ver
	}
	return HealthTmuxCapability{
		Available: true,
		Version:   ver,
		Optional:  true,
	}
}

// handleHealth is the frontend's one-shot bootstrap surface as well as a
// liveness probe: alongside `status`/`hostname` it carries the optional
// `sshHost` (the SSH destination remote clients use to reach this host) and
// the derived `sshUser` (os/user.Current at startup), which together feed the
// Open button's editor ssh-remote deeplinks: the destination is used verbatim
// when set, else remote clients derive `${sshUser}@${location.hostname}`.
//
// sshHost resolves from the `ssh_host` setting per request (Constitution II —
// derive at request time, so a settings-dialog edit takes effect on the next
// health fetch without restart); that setting is the ONLY source — there is
// no env form. The optional `instanceName` (the display-name override,
// settings `instance_name`) rides alongside. `tunnel` (the daemon's listen
// port — the WebSocket tunnel endpoint's capability signal for the desktop
// shell) is the startup-seeded listenPort: the listener is bound at startup,
// so a mid-run config.yaml `port:` edit takes effect only on the next daemon
// restart and must not move the advertisement away from the bound port. It is
// ALWAYS present as a JSON number; the other optional fields are omitted when
// empty — a new /api/config route for these fields would grow surface against
// Constitution IV.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var (
		gmuxCap    HealthGmuxCapability
		tmuxCap    HealthTmuxCapability
		hopOK      bool
		gitOK      bool
		ghOK       bool
		wtOK       bool
		fabOK      bool
		linearOK   bool
		probeGroup sync.WaitGroup
	)
	probeGroup.Add(8)
	go func() { defer probeGroup.Done(); gmuxCap = probeHealthGmuxFn(ctx) }()
	go func() { defer probeGroup.Done(); tmuxCap = probeHealthTmuxFn(ctx) }()
	go func() { defer probeGroup.Done(); hopOK = probeHealthHopFn(ctx, s.hop) }()
	go func() { defer probeGroup.Done(); gitOK = probeHealthBinaryFn(ctx, "git") }()
	go func() { defer probeGroup.Done(); ghOK = probeHealthBinaryFn(ctx, "gh") }()
	go func() { defer probeGroup.Done(); wtOK = probeHealthBinaryFn(ctx, "wt") }()
	go func() { defer probeGroup.Done(); fabOK = probeHealthBinaryFn(ctx, "fab") }()
	go func() { defer probeGroup.Done(); linearOK = probeHealthLinearAuthFn(s) }()
	probeGroup.Wait()

	stored := settings.Load()
	canonical, originSource := s.CanonicalOriginWithSource()
	sourceStr := ""
	if canonical != "" && originSource != OriginSourceNone {
		sourceStr = string(originSource)
	}
	mode := s.ServerMode()

	var hostID string
	gridStoreOK := false
	storeInfo := HealthStoreInfo{
		SchemaVersion: gridv2.SchemaVersionCurrent,
		SoleWriter:    true,
	}
	if sv := s.healthGridService(); sv != nil {
		gridStoreOK = true
		if id, err := sv.HostID(ctx); err == nil {
			hostID = id
		}
		if st := sv.Store(); st != nil {
			if meta, err := st.ReadMetaInfo(ctx); err == nil && meta.SchemaVersion > 0 {
				storeInfo = HealthStoreInfo{
					SchemaVersion: meta.SchemaVersion,
					SoleWriter:    meta.SoleWriter,
				}
			}
		}
	}

	hostInfo := HealthHostIdentity{
		ID:                    hostID,
		Hostname:              s.hostname,
		OS:                    runtime.GOOS,
		Arch:                  runtime.GOARCH,
		InstanceName:          stored.InstanceName,
		InstanceColor:         stored.InstanceColor,
		CanonicalURL:          canonical,
		CanonicalOrigin:       canonical,
		CanonicalOriginSource: sourceStr,
	}

	caps := HealthCapabilities{
		Headless:       mode.IsHeadless(),
		UI:             !mode.IsHeadless(),
		GridStore:      gridStoreOK,
		SoleWriter:     storeInfo.SoleWriter,
		Gmux:           gmuxCap.Available,
		Tmux:           tmuxCap.Available,
		MCP:            s.mcpHandler != nil,
		Tunnel:         s.listenPort > 0,
		CodeBridge:     probeHealthCodeBridgeFn(),
		APINegotiation: true,
		Hop:            hopOK,
		Git:            gitOK,
		GH:             ghOK,
		WT:             wtOK,
		Fab:            fabOK,
		LinearAuth:     linearOK,
	}

	body := map[string]any{
		"status":         "ok",
		"hostname":       s.hostname,
		"tunnel":         s.listenPort,
		"os":             runtime.GOOS,
		"product":        buildid.Current().DesktopProductName,
		"serverMode":     mode.String(),
		"server_mode":    mode.String(),
		"api":            CurrentAPIVersionInfo(),
		"host":           hostInfo,
		"store":          storeInfo,
		"schema_version": storeInfo.SchemaVersion,
		"capabilities":   caps,
		"gmux":           gmuxCap,
		"tmux":           tmuxCap,
	}
	if hostID != "" {
		body["host_id"] = hostID
	}
	if canonical != "" {
		body["canonical_url"] = canonical
	}
	if stored.SSHHost != "" {
		body["sshHost"] = stored.SSHHost
	}
	if s.sshUser != "" {
		body["sshUser"] = s.sshUser
	}
	if stored.InstanceName != "" {
		body["instanceName"] = stored.InstanceName
	}
	if stored.InstanceColor != "" {
		body["instanceColor"] = stored.InstanceColor
	}
	if canonical != "" {
		body["canonicalUrl"] = canonical
		if sourceStr != "" {
			body["canonicalOriginSource"] = sourceStr
		}
	}
	if s.version != "" {
		body["version"] = s.version
	}
	writeJSON(w, http.StatusOK, body)
}
