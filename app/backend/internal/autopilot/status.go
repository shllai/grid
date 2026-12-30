package autopilot

import (
	"time"

	"grid/internal/operator"
)

// QueueStatus is an attempt's derived status, never stored: every pass
// derives it from durable intent plus observed facts.
type QueueStatus string

// Queue statuses in precedence order (first match wins).
const (
	QueueDone         QueueStatus = "done"
	QueuePaused       QueueStatus = "paused"
	QueueSkipped      QueueStatus = "skipped"
	QueuePending      QueueStatus = "pending"
	QueueSpawnUnknown QueueStatus = "spawn-unknown"
	QueueSpawned      QueueStatus = "spawned"
	QueueDead         QueueStatus = "dead"
)

var allQueueStatuses = []QueueStatus{
	QueueDone, QueuePaused, QueueSkipped, QueuePending, QueueSpawnUnknown, QueueSpawned, QueueDead,
}

type facts struct {
	panes      map[string]operator.PaneInfo
	panesKnown bool
	now        time.Time
	queue      map[string]*queueFacts
}

func newFacts() *facts {
	return &facts{
		panes:      map[string]operator.PaneInfo{},
		panesKnown: true,
		queue:      map[string]*queueFacts{},
	}
}

func (f *facts) currentTime() time.Time {
	if !f.now.IsZero() {
		return f.now
	}
	return time.Now()
}

type queueFacts struct {
	completed bool
}

func (f *facts) queueFor(id string) *queueFacts {
	q := f.queue[id]
	if q == nil {
		q = &queueFacts{}
		f.queue[id] = q
	}
	return q
}

func (f *facts) paneAlive(pane string) bool {
	if pane == "" {
		return false
	}
	if !f.panesKnown {
		return true
	}
	_, ok := f.panes[pane]
	return ok
}

func (f *facts) resultDeliverableDone(pane string) bool {
	if !f.panesKnown {
		return false
	}
	row, ok := f.panes[pane]
	if !ok {
		return true
	}
	return operator.PaneResultCompleted(row, f.panes, f.currentTime())
}

func attemptDone(f *facts, a operator.Attempt) bool {
	if a.IsDone() {
		return true
	}
	if a.PR != nil {
		return true
	}
	if q := f.queue[a.ID]; q != nil && q.completed {
		return true
	}
	return false
}

// deriveQueue is the attempt status table: done › paused › skipped › pending ›
// spawn-unknown › spawned › dead.
func deriveQueue(f *facts, a operator.Attempt) QueueStatus {
	switch {
	case attemptDone(f, a):
		return QueueDone
	case a.Paused:
		return QueuePaused
	case a.Skipped:
		return QueueSkipped
	}
	alive := f.paneAlive(a.Pane)
	switch {
	case a.Pane == "" && a.Spawning == "":
		return QueuePending
	case a.Spawning != "" && !alive:
		return QueueSpawnUnknown
	case alive:
		return QueueSpawned
	}
	return QueueDead
}
