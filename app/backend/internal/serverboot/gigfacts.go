package serverboot

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"grid/internal/gigfacts"
	"grid/internal/gigsettings"
	"grid/internal/gridpages"
	"grid/internal/inject"
	"grid/internal/proctree"
	"grid/internal/promptscan"
	"grid/internal/snapshot"
	"grid/internal/tmux"
)

// GigFactsWatchInterval is how often the daemon stats the gig executable off
// the derive tick.
const GigFactsWatchInterval = 60 * time.Second

// GigFactsRuntime holds the shared gig agent-CLI facts store and chat locator
// for a server process.
type GigFactsRuntime struct {
	Store       *gigfacts.Store
	ChatLocator *gigfacts.ChatLocator
}

// NewGigFactsRuntime constructs a GigFactsRuntime backed by a fresh Store and ChatLocator.
func NewGigFactsRuntime() *GigFactsRuntime {
	store := gigfacts.NewStore()
	return &GigFactsRuntime{
		Store:       store,
		ChatLocator: gigfacts.NewChatLocator(store.Get),
	}
}

// ApplyGigFacts installs the facts into the pure engine packages and notifies
// locator (if non-nil) that definitions refreshed.
func ApplyGigFacts(facts gigfacts.Facts, locator *gigfacts.ChatLocator) {
	if len(facts.CLIs) == 0 {
		promptscan.ClearComposerGlyphs()
		proctree.SetAgentCommNames(map[string]bool{})
		inject.SetScreenPatterns(nil, nil, nil, nil)
		snapshot.SetResumableCommand(nil)
		snapshot.SetResumableCLI(nil)
		gridpages.SetResumableCLI(nil)
		tmux.SetResumeArgvResolver(nil)
		if locator != nil {
			locator.FactsRefreshed()
		}
		return
	}
	set := facts.ScreenSet()
	proctree.SetAgentCommNames(facts.CommNames())
	promptscan.SetComposerGlyphs(set.Composer)
	layouts := make([]promptscan.Layout, len(set.Layouts))
	for i, l := range set.Layouts {
		layouts[i] = promptscan.Layout(l)
	}
	promptscan.SetScreenLayouts(layouts, set.Dialogs)
	inject.SetScreenPatterns(set.PasteChips, set.ImageChips, set.WallTexts(), set.Popups)
	snapshot.SetResumableCommand(facts.ResumableComm)
	snapshot.SetResumableCLI(facts.CanResume)
	gridpages.SetResumableCLI(facts.CanResume)
	tmux.SetResumeArgvResolver(facts.RecoverResumedChat)
	if locator != nil {
		locator.FactsRefreshed()
	}
}

// Start seeds from the state-home cache, reads gig once, and applies facts to
// the engine packages.
func (r *GigFactsRuntime) Start(ctx context.Context) {
	r.Store.Seed()
	if err := r.Store.Refresh(ctx, r.apply); err != nil {
		if errors.Is(err, gigsettings.ErrNotInstalled) {
			slog.Warn("agent CLI facts unavailable — " + gigfacts.InstallHint("agent detection and delivery"))
		} else {
			slog.Warn("gig agent facts refresh failed; keeping the seed cache", "error", err)
		}
		r.apply(r.Store.Get())
	}
}

// Watch polls gig binary identity on GigFactsWatchInterval and reloads on change.
func (r *GigFactsRuntime) Watch(ctx context.Context) {
	ticker := time.NewTicker(GigFactsWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !r.Store.IdentityChanged() {
				continue
			}
			if err := r.Store.Refresh(ctx, r.apply); err != nil {
				slog.Warn("gig changed but agent facts could not be reloaded", "error", err)
				continue
			}
			slog.Info("reloaded agent CLI facts after the installed gig changed")
		}
	}
}

// Refresh forces a fresh read through gig and re-applies facts.
func (r *GigFactsRuntime) Refresh(ctx context.Context) error {
	return r.Store.Refresh(ctx, r.apply)
}

func (r *GigFactsRuntime) apply(facts gigfacts.Facts) {
	ApplyGigFacts(facts, r.ChatLocator)
}
