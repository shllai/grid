package api

import (
	"sort"
	"sync"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

// GmuxViewer describes an active /ws/grid/terminals viewer subscription
// keyed solely by public Grid entity targetID (no private engine/terminal IDs).
type GmuxViewer struct {
	ClientID     string        `json:"clientId"`
	TargetID     string        `json:"targetId"`
	IsOwner      bool          `json:"isOwner"`
	Priority     gmux.Priority `json:"priority"`
	Device       string        `json:"device"`
	Peer         string        `json:"peer"`
	ConnectedAt  time.Time     `json:"connectedAt"`
	LastActiveAt time.Time     `json:"lastActiveAt"`
}

type viewerEntryKey struct {
	clientID string
	targetID string
}

// GmuxViewerRegistry is an ephemeral in-memory index of active
// /ws/grid/terminals subscriptions (Constitution II: dies with the daemon).
// All methods are nil-receiver safe.
type GmuxViewerRegistry struct {
	mu      sync.RWMutex
	entries map[viewerEntryKey]GmuxViewer
}

// NewGmuxViewerRegistry creates an empty GmuxViewerRegistry.
func NewGmuxViewerRegistry() *GmuxViewerRegistry {
	return &GmuxViewerRegistry{
		entries: make(map[viewerEntryKey]GmuxViewer),
	}
}

// Upsert records or updates a viewer subscription.
func (r *GmuxViewerRegistry) Upsert(v GmuxViewer) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.entries == nil {
		r.entries = make(map[viewerEntryKey]GmuxViewer)
	}
	r.entries[viewerEntryKey{
		clientID: v.ClientID,
		targetID: v.TargetID,
	}] = v
	r.mu.Unlock()
}

// UpdateOwner updates the IsOwner flag for a viewer subscription.
func (r *GmuxViewerRegistry) UpdateOwner(clientID, targetID string, isOwner bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	k := viewerEntryKey{clientID: clientID, targetID: targetID}
	if v, ok := r.entries[k]; ok {
		v.IsOwner = isOwner
		v.LastActiveAt = time.Now()
		r.entries[k] = v
	}
	r.mu.Unlock()
}

// UpdatePriority updates the Priority for a viewer subscription.
func (r *GmuxViewerRegistry) UpdatePriority(clientID, targetID string, prio gmux.Priority) {
	if r == nil {
		return
	}
	r.mu.Lock()
	k := viewerEntryKey{clientID: clientID, targetID: targetID}
	if v, ok := r.entries[k]; ok {
		v.Priority = prio
		v.LastActiveAt = time.Now()
		r.entries[k] = v
	}
	r.mu.Unlock()
}

// Touch updates LastActiveAt across all subscriptions belonging to clientID.
func (r *GmuxViewerRegistry) Touch(clientID string, at time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	for k, v := range r.entries {
		if k.clientID == clientID {
			v.LastActiveAt = at
			r.entries[k] = v
		}
	}
	r.mu.Unlock()
}

// Remove deletes a single viewer subscription.
func (r *GmuxViewerRegistry) Remove(clientID, targetID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.entries, viewerEntryKey{clientID: clientID, targetID: targetID})
	r.mu.Unlock()
}

// RemoveClient deletes all subscriptions belonging to clientID.
func (r *GmuxViewerRegistry) RemoveClient(clientID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	for k := range r.entries {
		if k.clientID == clientID {
			delete(r.entries, k)
		}
	}
	r.mu.Unlock()
}

// ViewersFor returns a sorted snapshot of active viewers for targetID.
func (r *GmuxViewerRegistry) ViewersFor(targetID string) []GmuxViewer {
	if r == nil || targetID == "" {
		return nil
	}
	r.mu.RLock()
	var out []GmuxViewer
	for k, v := range r.entries {
		if k.targetID == targetID {
			out = append(out, v)
		}
	}
	r.mu.RUnlock()
	sortViewers(out)
	return out
}

// AllViewers returns a sorted snapshot of all active viewers.
func (r *GmuxViewerRegistry) AllViewers() []GmuxViewer {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]GmuxViewer, 0, len(r.entries))
	for _, v := range r.entries {
		out = append(out, v)
	}
	r.mu.RUnlock()
	sortViewers(out)
	return out
}

func sortViewers(v []GmuxViewer) {
	sort.Slice(v, func(i, j int) bool {
		if v[i].TargetID != v[j].TargetID {
			return v[i].TargetID < v[j].TargetID
		}
		return v[i].ClientID < v[j].ClientID
	})
}

type gridV2ViewerAdapter struct {
	reg *GmuxViewerRegistry
}

func (a gridV2ViewerAdapter) ViewersFor(tabID string) []gridv2.ViewerSummary {
	raw := a.reg.ViewersFor(tabID)
	if len(raw) == 0 {
		return nil
	}
	out := make([]gridv2.ViewerSummary, 0, len(raw))
	for _, v := range raw {
		out = append(out, gridv2.ViewerSummary{
			ClientID: v.ClientID,
			IsOwner:  v.IsOwner,
			Device:   v.Device,
			Peer:     v.Peer,
		})
	}
	return out
}

// GridV2Lookup returns a gridpages.ViewerLookup view over this registry.
func (r *GmuxViewerRegistry) GridV2Lookup() gridpages.ViewerLookup {
	return gridV2ViewerAdapter{reg: r}
}
