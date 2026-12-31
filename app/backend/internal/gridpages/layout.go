package gridpages

import (
	"fmt"
	"math"

	"grid/internal/gridv2"
)

// NormalizeWeights scales positive finite weights so they sum to 1.0.
func NormalizeWeights(weights []float64) ([]float64, error) {
	if len(weights) < 2 {
		return nil, fmt.Errorf("%w: split weights require at least 2 entries", ErrValidation)
	}
	var sum float64
	for i, w := range weights {
		if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
			return nil, fmt.Errorf("%w: weight[%d] = %v must be positive finite", ErrValidation, i, w)
		}
		sum += w
	}
	out := make([]float64, len(weights))
	var accum float64
	for i := 0; i < len(weights)-1; i++ {
		out[i] = weights[i] / sum
		accum += out[i]
	}
	out[len(weights)-1] = 1.0 - accum
	if out[len(weights)-1] <= 0 {
		equal := 1.0 / float64(len(weights))
		for i := range out {
			out[i] = equal
		}
	}
	return out, nil
}

// insertTabIDAt inserts tabID into ids at index (nil or >= len appends).
func insertTabIDAt(ids []string, tabID string, index *int) []string {
	if index == nil || *index >= len(ids) {
		out := make([]string, len(ids)+1)
		copy(out, ids)
		out[len(ids)] = tabID
		return out
	}
	idx := *index
	if idx < 0 {
		idx = 0
	}
	out := make([]string, 0, len(ids)+1)
	out = append(out, ids[:idx]...)
	out = append(out, tabID)
	out = append(out, ids[idx:]...)
	return out
}

// reorderTabInPane moves an existing tabID inside pane.TabIDs to target index
// (nil or >= len-1 moves to end).
func reorderTabInPane(pane *gridv2.LayoutNode, tabID string, index *int) error {
	pos := -1
	for i, id := range pane.TabIDs {
		if id == tabID {
			pos = i
			break
		}
	}
	if pos < 0 {
		return fmt.Errorf("%w: tab %s not found in pane %s", ErrValidation, tabID, pane.ID)
	}
	remaining := make([]string, 0, len(pane.TabIDs)-1)
	remaining = append(remaining, pane.TabIDs[:pos]...)
	remaining = append(remaining, pane.TabIDs[pos+1:]...)
	pane.TabIDs = insertTabIDAt(remaining, tabID, index)
	return nil
}

// splitPaneNode replaces the leaf Pane matching paneID in root with a 2-child
// Split node containing the original Pane and newPane according to dir, side, and ratio.
func splitPaneNode(
	root *gridv2.LayoutNode,
	paneID string,
	dir gridv2.SplitDir,
	side gridv2.SplitSide,
	ratio float64,
	newPane *gridv2.LayoutNode,
) (*gridv2.LayoutNode, bool) {
	if root == nil {
		return nil, false
	}
	//exhaustive:enforce
	switch root.Type {
	case gridv2.LayoutPane:
		if root.ID != paneID {
			return root, false
		}
		//exhaustive:enforce
		switch side {
		case gridv2.SplitBefore:
			return &gridv2.LayoutNode{
				Type:     gridv2.LayoutSplit,
				Dir:      dir,
				Weights:  []float64{ratio, 1.0 - ratio},
				Children: []*gridv2.LayoutNode{newPane, root},
			}, true
		case gridv2.SplitAfter:
			return &gridv2.LayoutNode{
				Type:     gridv2.LayoutSplit,
				Dir:      dir,
				Weights:  []float64{1.0 - ratio, ratio},
				Children: []*gridv2.LayoutNode{root, newPane},
			}, true
		}
		return root, false
	case gridv2.LayoutSplit:
		for i, child := range root.Children {
			replaced, ok := splitPaneNode(child, paneID, dir, side, ratio, newPane)
			if ok {
				root.Children[i] = replaced
				return root, true
			}
		}
		return root, false
	}
	return root, false
}

// removeTabFromTree removes tabID from its leaf Pane. If that Pane becomes
// empty, it is removed and any resulting 1-child Split nodes collapse upward
// while renormalizing sibling weights. Returns (newRoot, removed, paneRemoved).
// newRoot is nil when the last Tab in the Page was removed.
func removeTabFromTree(root *gridv2.LayoutNode, tabID string) (*gridv2.LayoutNode, bool, bool) {
	if root == nil {
		return nil, false, false
	}
	//exhaustive:enforce
	switch root.Type {
	case gridv2.LayoutPane:
		idx := -1
		for i, id := range root.TabIDs {
			if id == tabID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return root, false, false
		}
		next := make([]string, 0, len(root.TabIDs)-1)
		next = append(next, root.TabIDs[:idx]...)
		next = append(next, root.TabIDs[idx+1:]...)
		if len(next) == 0 {
			return nil, true, true
		}
		root.TabIDs = next
		if root.ActiveTabID == tabID {
			if idx < len(next) {
				root.ActiveTabID = next[idx]
			} else {
				root.ActiveTabID = next[len(next)-1]
			}
		}
		return root, true, false
	case gridv2.LayoutSplit:
		for i, child := range root.Children {
			newChild, removed, paneRemoved := removeTabFromTree(child, tabID)
			if !removed {
				continue
			}
			if newChild != nil {
				root.Children[i] = newChild
				return root, true, paneRemoved
			}
			// Child became empty; drop child i and weight i.
			nextChildren := make([]*gridv2.LayoutNode, 0, len(root.Children)-1)
			nextChildren = append(nextChildren, root.Children[:i]...)
			nextChildren = append(nextChildren, root.Children[i+1:]...)
			if len(nextChildren) == 0 {
				return nil, true, true
			}
			if len(nextChildren) == 1 {
				return nextChildren[0], true, true
			}
			nextWeights := make([]float64, 0, len(root.Weights)-1)
			nextWeights = append(nextWeights, root.Weights[:i]...)
			nextWeights = append(nextWeights, root.Weights[i+1:]...)
			norm, err := NormalizeWeights(nextWeights)
			if err != nil {
				equal := 1.0 / float64(len(nextChildren))
				norm = make([]float64, len(nextChildren))
				for j := range norm {
					norm[j] = equal
				}
			}
			root.Children = nextChildren
			root.Weights = norm
			return root, true, true
		}
		return root, false, false
	}
	return root, false, false
}

// setSplitWeightsAtPath updates the weights of the Split node reached by path
// (child indices from root; empty path targets root).
func setSplitWeightsAtPath(root *gridv2.LayoutNode, path []int, weights []float64) error {
	cur := root
	for depth, idx := range path {
		if cur == nil || cur.Type != gridv2.LayoutSplit {
			return fmt.Errorf("%w: path[%d]=%d does not traverse a split node", ErrValidation, depth, idx)
		}
		if idx < 0 || idx >= len(cur.Children) {
			return fmt.Errorf("%w: path[%d]=%d out of bounds (children=%d)", ErrValidation, depth, idx, len(cur.Children))
		}
		cur = cur.Children[idx]
	}
	if cur == nil || cur.Type != gridv2.LayoutSplit {
		return fmt.Errorf("%w: target node at path is not a split node", ErrValidation)
	}
	if len(weights) != len(cur.Children) {
		return fmt.Errorf("%w: weights len %d != children len %d", ErrValidation, len(weights), len(cur.Children))
	}
	norm, err := NormalizeWeights(weights)
	if err != nil {
		return err
	}
	cur.Weights = norm
	return nil
}

// repairPageFocus ensures page.FocusedPaneID and page.FocusedTabID reference an
// existing Pane and its ActiveTabID after a layout removal or move.
func repairPageFocus(page *gridv2.Page) {
	if page == nil || page.Layout == nil {
		return
	}
	if page.FocusedPaneID != "" {
		if fp := gridv2.FindPaneByID(page.Layout, page.FocusedPaneID); fp != nil {
			page.FocusedTabID = fp.ActiveTabID
			return
		}
	}
	if page.FocusedTabID != "" {
		if fp := gridv2.FindPaneByTab(page.Layout, page.FocusedTabID); fp != nil {
			page.FocusedPaneID = fp.ID
			fp.ActiveTabID = page.FocusedTabID
			return
		}
	}
	if tl := gridv2.TopLeftPane(page.Layout); tl != nil {
		page.FocusedPaneID = tl.ID
		page.FocusedTabID = tl.ActiveTabID
	}
}

// removePageFromOrder removes pageID from order and returns the updated slice
// along with the index it occupied (-1 if absent).
func removePageFromOrder(order []string, pageID string) ([]string, int) {
	idx := -1
	for i, id := range order {
		if id == pageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return order, -1
	}
	next := make([]string, 0, len(order)-1)
	next = append(next, order[:idx]...)
	next = append(next, order[idx+1:]...)
	return next, idx
}

// pickReplacementPage selects a neighboring Page ID after removing the Page at removedIdx.
func pickReplacementPage(order []string, removedIdx int) string {
	if len(order) == 0 {
		return ""
	}
	if removedIdx >= 0 && removedIdx < len(order) {
		return order[removedIdx]
	}
	return order[len(order)-1]
}
