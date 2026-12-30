package api

import (
	"context"
	"time"
)

const (
	statusRefreshMinInterval = 10 * time.Second
	statusRefreshTimeout     = 60 * time.Second
)

type refreshOutcome string

const (
	refreshStarted   refreshOutcome = "started"
	refreshCoalesced refreshOutcome = "coalesced"
	refreshThrottled refreshOutcome = "throttled"
)

// kickStatusRefresh starts a throttled PR refresh in the background for
// handlePlanRefresh and reports which fate applied.
func (s *Server) kickStatusRefresh() refreshOutcome {
	outcome := s.startStatusRefresh()
	if outcome == refreshStarted {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), statusRefreshTimeout)
			defer cancel()
			if s.refreshCollectorFn != nil {
				s.refreshCollectorFn(ctx)
			}
			if s.refreshBranchFn != nil {
				s.refreshBranchFn(ctx)
			}
			s.finishStatusRefresh()
		}()
	}
	return outcome
}

func (s *Server) startStatusRefresh() refreshOutcome {
	s.refreshStatusMu.Lock()
	defer s.refreshStatusMu.Unlock()
	if s.refreshStatusInFlight {
		return refreshCoalesced
	}
	now := s.now()
	if !s.refreshStatusLast.IsZero() && now.Sub(s.refreshStatusLast) < statusRefreshMinInterval {
		return refreshThrottled
	}
	s.refreshStatusInFlight = true
	s.refreshStatusLast = now
	return refreshStarted
}

func (s *Server) finishStatusRefresh() {
	s.refreshStatusMu.Lock()
	s.refreshStatusInFlight = false
	s.refreshStatusMu.Unlock()
	if s.sseHub != nil {
		s.sseHub.broadcastStatusRefresh(s.now())
	}
}
