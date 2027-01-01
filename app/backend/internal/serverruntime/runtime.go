// Package serverruntime wires the shared sole-writer server scheduler stack
// (HostLoop, PlanTick, Grid-backed unbound Autopilot, and Cron session
// respawning) for both headless gridd and transition grid serve.
package serverruntime

import (
	"context"
	"net/url"
	"os"
	"strings"
	"sync"

	"grid/internal/cron"
	"grid/internal/gigfacts"
	"grid/internal/gridpages"
	"grid/internal/hosts"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/selfpath"
	"grid/internal/settings"
)

// ServerBridge is the minimal server contract consumed by serverruntime.
// api.Server implements this interface without introducing an import cycle.
type ServerBridge interface {
	GridService() *gridpages.Service
	PlanBindings() *planbindings.Service
	PlanRouter() (*linear.MultiHostCache, error)
	PlanCache() *linear.HostCache
	PlanChanged(slug string)
	SetPlanKick(ctx context.Context, kick func(context.Context, string, operator.PlanKey))
	CanonicalOrigin() string
	Notify(ctx context.Context, title, body, rawURL string)
	GigFactsSnapshot() gigfacts.Snapshot
}

// Options configures a Runtime instance. Nil fields select production defaults.
type Options struct {
	ResolveSelf      func() (string, error)
	GigFactsSnapshot func() gigfacts.Snapshot
	StatePathFn      func() (string, error)
	CronDirFn        func() (string, error)
	HostWakePathFn   func() (string, error)
	MergeModeSetting  func() string
	MaxWorkersSetting func() int
	AccountStoreFn    func() (*linear.AccountStore, error)
	PlanBindings      *planbindings.Service
}

// Runtime coordinates the server's singleton schedulers and Plan Machine /
// Autopilot / Cron callbacks over a single *gridpages.Service + *planbindings.Service.
type Runtime struct {
	opts Options

	mu               sync.Mutex
	server           ServerBridge
	gridSvc          *gridpages.Service
	planBindings     *planbindings.Service
	planNotifyDedupe *planmachine.NotifyDedupe
	planTickGates    sync.Map
	respawnHooks     *cronRespawnHooks

	// Test seams (default nil -> production implementations).
	resolvePlanLinearFn func(ctx context.Context, explicitOrg, projectRef string) (planmachine.LinearClient, error)
	planTickFn          func(ctx context.Context, env planmachine.Env, projectRef string, opts planmachine.TickOptions) (planmachine.TickResult, error)
}

// New constructs a Runtime with production defaults for omitted options.
func New(opts Options) *Runtime {
	if opts.ResolveSelf == nil {
		opts.ResolveSelf = selfpath.Stable
	}
	if opts.StatePathFn == nil {
		opts.StatePathFn = operator.HostStatePath
	}
	if opts.CronDirFn == nil {
		opts.CronDirFn = cron.DefaultDir
	}
	if opts.HostWakePathFn == nil {
		opts.HostWakePathFn = operator.HostWakePath
	}
	if opts.MergeModeSetting == nil {
		opts.MergeModeSetting = func() string { return settings.Load().OperatorMergeMode }
	}
	if opts.MaxWorkersSetting == nil {
		opts.MaxWorkersSetting = func() int { return settings.Load().EffectivePlanMaxWorkers() }
	}
	if opts.AccountStoreFn == nil {
		opts.AccountStoreFn = func() (*linear.AccountStore, error) {
			return linear.NewDefaultAccountStore()
		}
	}
	return &Runtime{
		opts:             opts,
		planNotifyDedupe: planmachine.NewNotifyDedupe(),
	}
}

// AttachServer binds the server bridge, singleton gridpages.Service, and
// planbindings.Service, and registers the background plan kick handler.
func (r *Runtime) AttachServer(ctx context.Context, srv ServerBridge) {
	if r == nil || srv == nil {
		return
	}
	r.mu.Lock()
	r.server = srv
	r.gridSvc = srv.GridService()
	if pb := srv.PlanBindings(); pb != nil {
		r.planBindings = pb
	}
	r.mu.Unlock()
	srv.SetPlanKick(ctx, r.KickPlanTick)
}

func (r *Runtime) currentServer() (ServerBridge, *gridpages.Service) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	srv := r.server
	svc := r.gridSvc
	r.mu.Unlock()
	if svc == nil && srv != nil {
		svc = srv.GridService()
	}
	return srv, svc
}

func (r *Runtime) notify(ctx context.Context, title, body, rawURL string) {
	srv, _ := r.currentServer()
	if srv != nil {
		srv.Notify(ctx, title, body, rawURL)
	}
}

func (r *Runtime) gigFactsSnapshot() gigfacts.Snapshot {
	if r != nil && r.opts.GigFactsSnapshot != nil {
		return r.opts.GigFactsSnapshot()
	}
	srv, _ := r.currentServer()
	if srv != nil {
		return srv.GigFactsSnapshot()
	}
	return gigfacts.Snapshot{}
}

// HostIdentity captures the server host's normalized identity names for
// Linear owner_host fencing.
type HostIdentity struct {
	CanonicalURL string
	DisplayName  string
	SelfNames    []string
	SelfOrigins  []string
}

// OwnerHostName returns this host's canonical normalized short name.
func (id HostIdentity) OwnerHostName() string {
	if derived, err := hosts.DeriveName(hosts.HealthInfo{InstanceName: id.DisplayName, Hostname: id.DisplayName}); err == nil {
		return derived
	}
	return strings.ToLower(strings.TrimSpace(id.DisplayName))
}

// MatchesOwnerHost reports whether owner identifies this host.
func (id HostIdentity) MatchesOwnerHost(owner string) bool {
	return hosts.MatchesOwnerHost(owner, id.SelfNames, id.CanonicalURL, id.SelfOrigins)
}

// ResolveHostIdentity computes this host's canonical identity from settings,
// OS hostname, and the server's canonical origin without making HTTP requests.
func ResolveHostIdentity(canonicalOrigin string) HostIdentity {
	storedName := strings.TrimSpace(settings.Load().InstanceName)
	osHost, _ := os.Hostname()
	osShort := shortHostLabel(osHost)

	var normCanonical string
	if strings.TrimSpace(canonicalOrigin) != "" {
		if norm, err := hosts.NormalizeOrigin(canonicalOrigin); err == nil {
			normCanonical = norm
		}
	}

	displayName := storedName
	if displayName == "" {
		displayName = osShort
	}

	seen := make(map[string]bool)
	var selfNames []string
	addSelf := func(raw string) {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" || seen[lower] {
			return
		}
		seen[lower] = true
		selfNames = append(selfNames, lower)
	}
	addSelf(storedName)
	addSelf(osShort)
	if derived, err := hosts.DeriveName(hosts.HealthInfo{InstanceName: displayName, Hostname: displayName}); err == nil {
		addSelf(derived)
	}
	if normCanonical != "" {
		if u, err := url.Parse(normCanonical); err == nil {
			addSelf(shortHostLabel(u.Hostname()))
		}
	}

	var selfOrigins []string
	if normCanonical != "" {
		selfOrigins = append(selfOrigins, normCanonical)
	}

	return HostIdentity{
		CanonicalURL: normCanonical,
		DisplayName:  displayName,
		SelfNames:    selfNames,
		SelfOrigins:  selfOrigins,
	}
}

func shortHostLabel(host string) string {
	trimmed := strings.TrimSpace(host)
	if i := strings.IndexByte(trimmed, '.'); i > 0 {
		return trimmed[:i]
	}
	return trimmed
}
