package planmachine

import (
	"fmt"
	"strings"

	"grid/internal/linear"
)

// Capacity is the worker and review load that gates new AI dispatch. Tick and
// the plan API share it, so a held issue reads the same in both.
type Capacity struct {
	activeWorkers int
	maxWorkers    int
	openReviewPRs int
	reviewCap     int
}

// NewCapacity reads the current load from a classified plan. maxWorkers <= 0
// means DefaultMaxWorkers.
func NewCapacity(f linear.FrontierSummary, maxWorkers int) *Capacity {
	if maxWorkers <= 0 {
		maxWorkers = DefaultMaxWorkers
	}
	policy := f.Project.Policy
	if policy.Authority == "" {
		policy = linear.DefaultPolicy()
	}
	activeWorkers := 0
	for _, ci := range f.Running {
		effMode := ci.EffectiveMode
		if effMode == "" {
			effMode, _ = linear.ResolveExecutionMode(ci.Issue, policy)
		}
		if effMode != linear.ExecutionModeOperator {
			activeWorkers++
		}
	}
	c := &Capacity{activeWorkers: activeWorkers, maxWorkers: maxWorkers, reviewCap: policy.ReviewCap}
	for _, ci := range f.InReview {
		effMode := ci.EffectiveMode
		if effMode == "" {
			effMode, _ = linear.ResolveExecutionMode(ci.Issue, policy)
		}
		if linear.IsPRProducingMode(effMode) {
			c.openReviewPRs++
		}
	}
	return c
}

// Hold says why an issue of kind cannot be dispatched now, or "" when it can.
func (c *Capacity) Hold(kind string) string {
	mode, _ := linear.ResolveExecutionMode(linear.Issue{Kind: kind}, linear.ProjectPolicy{})
	if mode == "" && kind != "" {
		if em, err := linear.ParseExecutionMode(kind); err == nil {
			mode = em
		}
	}
	return c.HoldForMode(mode)
}

// HoldForMode says why an issue with resolved ExecutionMode cannot be
// dispatched now, or "" when it can.
func (c *Capacity) HoldForMode(mode linear.ExecutionMode) string {
	if mode == linear.ExecutionModeOperator {
		return ""
	}
	if c.activeWorkers >= c.maxWorkers {
		return fmt.Sprintf("worker cap %d", c.maxWorkers)
	}
	if linear.IsPRProducingMode(mode) && c.reviewCap > 0 && c.openReviewPRs >= c.reviewCap {
		return fmt.Sprintf("review_cap %d reached", c.reviewCap)
	}
	return ""
}

// Take occupies one worker slot.
func (c *Capacity) Take() { c.activeWorkers++ }

// WaitingCapacity returns the hold reason of every AI-ready issue that would
// not be dispatched, filling slots in frontier rank order.
func WaitingCapacity(f linear.FrontierSummary, maxWorkers int) map[string]string {
	held := map[string]string{}
	c := NewCapacity(f, maxWorkers)
	for _, ci := range f.AIFrontier {
		effMode := ci.EffectiveMode
		if effMode == "" {
			effMode, _ = linear.ResolveExecutionMode(ci.Issue, f.Project.Policy)
		}
		if effMode == linear.ExecutionModeOperator {
			continue
		}
		if reason := c.HoldForMode(effMode); reason != "" {
			held[ci.Issue.Identifier] = reason
			continue
		}
		c.Take()
	}
	return held
}

// CapacityExplanation returns the Principle #7 Explanation for an AI_READY
// issue held by capacity (worker cap or review_cap).
func CapacityExplanation(reason string) linear.Explanation {
	if strings.HasPrefix(reason, "review_cap") {
		return linear.Explanation{
			Why:       "held by " + reason,
			NextToRun: "an open PR is merged/closed below review_cap",
		}
	}
	return linear.Explanation{
		Why:       "held by " + reason,
		NextToRun: "an active AI worker finishes to free a slot",
	}
}
