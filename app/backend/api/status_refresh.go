package api

import (
	"context"
	"time"
)

const (
	statusRefreshMinInterval = 10 * time.Second
	statusRefreshTimeout     = 60 * time.Second
)

// kickStatusRefresh starts a throttled PR refresh in the background for
// handlePlanRefresh.
func (s *Server) kickStatusRefresh() {
	if !s.startStatusRefresh() {
		return
	}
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

func (s *Server) startStatusRefresh() bool {
	s.refreshStatusMu.Lock()
	defer s.refreshStatusMu.Unlock()
	if s.refreshStatusInFlight {
		return false
	}
	now := s.now()
	if !s.refreshStatusLast.IsZero() && now.Sub(s.refreshStatusLast) < statusRefreshMinInterval {
		return false
	}
	s.refreshStatusInFlight = true
	s.refreshStatusLast = now
	return true
}

func (s *Server) finishStatusRefresh() {
	s.refreshStatusMu.Lock()
	s.refreshStatusInFlight = false
	s.refreshStatusMu.Unlock()
	if s.sseHub != nil {
		s.sseHub.broadcastStatusRefresh(s.now())
	}
}
