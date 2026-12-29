package api

import (
	"sort"
	"sync"
	"time"

	"grid/internal/gmux"
)

// GmuxViewer describes an active /ws/grid/terminals viewer subscription.
type GmuxViewer struct {
	ClientID     string           `json:"clientId"`
	MuxID        string           `json:"muxId"`
	TerminalID   uint64           `json:"terminalId"`
	Incarnation  uint64           `json:"incarnation"`
	IsOwner      bool             `json:"isOwner"`
	Priority     gmux.Priority `json:"priority"`
	Device       string           `json:"device"`
	Peer         string           `json:"peer"`
	ConnectedAt  time.Time        `json:"connectedAt"`
	LastActiveAt time.Time        `json:"lastActiveAt"`
}

type viewerEntryKey struct {
	clientID   string
	muxID      string
	terminalID uint64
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
		clientID:   v.ClientID,
		muxID:      v.MuxID,
		terminalID: v.TerminalID,
	}] = v
	r.mu.Unlock()
}

// UpdateOwner updates the IsOwner flag for a viewer subscription.
func (r *GmuxViewerRegistry) UpdateOwner(clientID, muxID string, terminalID uint64, isOwner bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	k := viewerEntryKey{clientID: clientID, muxID: muxID, terminalID: terminalID}
	if v, ok := r.entries[k]; ok {
		v.IsOwner = isOwner
		v.LastActiveAt = time.Now()
		r.entries[k] = v
	}
	r.mu.Unlock()
}

// UpdatePriority updates the Priority for a viewer subscription.
func (r *GmuxViewerRegistry) UpdatePriority(clientID, muxID string, terminalID uint64, prio gmux.Priority) {
	if r == nil {
		return
	}
	r.mu.Lock()
	k := viewerEntryKey{clientID: clientID, muxID: muxID, terminalID: terminalID}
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
func (r *GmuxViewerRegistry) Remove(clientID, muxID string, terminalID uint64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.entries, viewerEntryKey{clientID: clientID, muxID: muxID, terminalID: terminalID})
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

// ViewersFor returns a sorted snapshot of active viewers for (muxID, terminalID).
func (r *GmuxViewerRegistry) ViewersFor(muxID string, terminalID uint64) []GmuxViewer {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	var out []GmuxViewer
	for k, v := range r.entries {
		if k.muxID == muxID && k.terminalID == terminalID {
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
		if v[i].MuxID != v[j].MuxID {
			return v[i].MuxID < v[j].MuxID
		}
		if v[i].TerminalID != v[j].TerminalID {
			return v[i].TerminalID < v[j].TerminalID
		}
		return v[i].ClientID < v[j].ClientID
	})
}
