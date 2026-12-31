package api

// plans_kick.go — the background plan tick that follows a human write, so the
// released work starts without waiting for the cron ticker. The wake marker is
// already on disk when a kick starts, so a kick that dies loses nothing.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"grid/internal/operator"
	"grid/internal/settings"
)

// planKickTimeout bounds one kicked tick, which may open several worker tabs.
const planKickTimeout = 5 * time.Minute

type planKickEntry struct {
	server string
	again  bool
}

// planKicker runs at most one tick per PlanKey at a time, with at most one
// more queued behind it: a tick reads the plan when it starts, so one queued
// tick covers every write made while another runs. Distinct plans on the same
// host workspace run concurrently without blocking each other.
type planKicker struct {
	ctx    context.Context
	cancel context.CancelFunc
	tick   func(ctx context.Context, server string, plan operator.PlanKey)

	mu sync.Mutex
	// queued has an entry per PlanKey with a running tick; entry.again asks
	// for one more after it.
	queued map[operator.PlanKey]*planKickEntry
	wg     sync.WaitGroup
}

// SetPlanKick wires the tick that follows an answer or a state change. Kicked
// ticks end with ctx or with StopPlanKicks.
func (s *Server) SetPlanKick(ctx context.Context, tick func(ctx context.Context, server string, plan operator.PlanKey)) {
	ctx, cancel := context.WithCancel(ctx)
	s.plans.kicker = &planKicker{ctx: ctx, cancel: cancel, tick: tick, queued: map[operator.PlanKey]*planKickEntry{}}
}

// StopPlanKicks cancels the kicked ticks and waits for them until ctx ends.
func (s *Server) StopPlanKicks(ctx context.Context) {
	k := s.plans.kicker
	if k == nil {
		return
	}
	k.mu.Lock()
	k.cancel()
	k.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		k.wg.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.logger.Warn("plan tick still running at shutdown", "err", ctx.Err())
	}
}

// LockPlanTick serializes Plan Machine ticks per PlanKey across background
// HostLoop / planKicker passes and explicit POST /api/plans/{id}/tick calls.
func (s *Server) LockPlanTick(ctx context.Context, plan operator.PlanKey) (func(), error) {
	if !plan.Valid() {
		return nil, fmt.Errorf("invalid plan key %q:%q", plan.Org, plan.Project)
	}
	v, _ := s.plans.tickGates.LoadOrStore(plan, make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for the running plan tick: %w", ctx.Err())
	}
}

// kickPlanTick starts a tick for a woken plan. A muted loop, invalid plan key,
// or disabled cron ticker means nothing starts.
func (s *Server) kickPlanTick(server string, plan operator.PlanKey, loopMuted bool) {
	if s.plans.kicker == nil || loopMuted || !plan.Valid() || !s.planCronTicker() {
		return
	}
	s.plans.kicker.kick(server, plan)
}

func (s *Server) planCronTicker() bool {
	if s.plans.cronTicker != nil {
		return s.plans.cronTicker()
	}
	return settings.Load().CronTicker
}

func (k *planKicker) kick(server string, plan operator.PlanKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ctx.Err() != nil {
		return
	}
	if entry, running := k.queued[plan]; running {
		entry.server = server
		entry.again = true
		return
	}
	k.queued[plan] = &planKickEntry{server: server}
	k.wg.Add(1)
	go k.run(server, plan)
}

func (k *planKicker) run(server string, plan operator.PlanKey) {
	defer k.wg.Done()
	curServer := server
	for {
		ctx, cancel := context.WithTimeout(k.ctx, planKickTimeout)
		k.tick(ctx, curServer, plan)
		cancel()
		nextServer, ok := k.again(plan)
		if !ok {
			return
		}
		curServer = nextServer
	}
}

// again takes the queued tick of a plan, or marks it idle.
func (k *planKicker) again(plan operator.PlanKey) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if entry, ok := k.queued[plan]; ok && entry.again && k.ctx.Err() == nil {
		entry.again = false
		return entry.server, true
	}
	delete(k.queued, plan)
	return "", false
}
