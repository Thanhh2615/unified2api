package hub

import (
	"container/heap"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	ProxyAssignModeOneToOne = "one_to_one"
	ProxyAssignModeBalanced = "balanced"
	ProxyAssignModeSingle   = "single"
	ProxyAssignModeUnassign = "unassign"

	ProxyAssignStatusPlanned = "planned"
	ProxyAssignStatusSkipped = "skipped"
)

// ErrInvalidProxyAssignRequest indicates invalid user input in a bulk proxy assignment request.
var ErrInvalidProxyAssignRequest = errors.New("invalid proxy assign request")

// ProxyAssignTargetRef identifies a single provider account/key in a bulk assign API request.
type ProxyAssignTargetRef struct {
	ProviderID string `json:"provider_id"`
	AccountID  string `json:"account_id"`
}

// ProxyAssignRequest is the payload for POST /api/hub/pool/proxies/assign.
type ProxyAssignRequest struct {
	Mode           string                 `json:"mode"`
	ProxyIDs       []string               `json:"proxy_ids,omitempty"`
	TargetProxyID  string                 `json:"target_proxy_id,omitempty"`
	Targets        []ProxyAssignTargetRef `json:"targets"`
	OnlyUnassigned *bool                  `json:"only_unassigned,omitempty"`
	SkipUnhealthy  *bool                  `json:"skip_unhealthy,omitempty"`
	DryRun         bool                   `json:"dry_run,omitempty"`
}

// ProxyAssignResponse is the redacted response returned by POST /api/hub/pool/proxies/assign.
type ProxyAssignResponse struct {
	DryRun            bool                  `json:"dry_run"`
	Applied           bool                  `json:"applied"`
	Mode              string                `json:"mode"`
	Items             []ProxyAssignPlanItem `json:"items"`
	PlannedCount      int                   `json:"planned_count"`
	AppliedCount      int                   `json:"applied_count"`
	SkippedCount      int                   `json:"skipped_count"`
	DeduplicatedCount int                   `json:"deduplicated_count"`
	ProxyLoadsAfter   map[string]int        `json:"proxy_loads_after"`
	Proxies           []PoolProxyView       `json:"proxies"`
}

// ProxyAssignTarget describes one provider account/key eligible for proxy assignment.
type ProxyAssignTarget struct {
	ProviderID       string `json:"provider_id"`
	AccountID        string `json:"account_id"`
	AccountName      string `json:"account_name,omitempty"`
	CurrentProxyID   string `json:"current_proxy_id,omitempty"`
	CurrentProxyName string `json:"current_proxy_name,omitempty"`
}

// ProxyAssignCandidate describes one candidate shared proxy with its live load and health.
type ProxyAssignCandidate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Paused      bool   `json:"paused"`
	InCooldown  bool   `json:"in_cooldown"`
	Unhealthy   bool   `json:"unhealthy"`
	CurrentLoad int    `json:"current_load"`
}

// ProxyAssignOptions configures how PlanProxyAssignments maps targets to proxies.
type ProxyAssignOptions struct {
	Mode           string `json:"mode"`
	ProxyID        string `json:"proxy_id,omitempty"`
	TargetProxyID  string `json:"target_proxy_id,omitempty"`
	OnlyUnassigned bool   `json:"only_unassigned"`
	SkipUnhealthy  bool   `json:"skip_unhealthy"`
}

// ProxyAssignPlanItem represents the planned or skipped outcome for a single account.
type ProxyAssignPlanItem struct {
	ProviderID   string `json:"provider_id"`
	AccountID    string `json:"account_id"`
	AccountName  string `json:"account_name,omitempty"`
	OldProxyID   string `json:"old_proxy_id"`
	OldProxyName string `json:"old_proxy_name,omitempty"`
	NewProxyID   string `json:"new_proxy_id"`
	NewProxyName string `json:"new_proxy_name,omitempty"`
	Status       string `json:"status"`
	Reason       string `json:"reason,omitempty"`
}

// ProxyAssignPlan is the deterministic result returned by PlanProxyAssignments.
type ProxyAssignPlan struct {
	Mode              string                `json:"mode"`
	Items             []ProxyAssignPlanItem `json:"items"`
	PlannedCount      int                   `json:"planned_count"`
	SkippedCount      int                   `json:"skipped_count"`
	DeduplicatedCount int                   `json:"deduplicated_count"`
	ProxyLoadsAfter   map[string]int        `json:"proxy_loads_after"`
}

// PlanProxyAssignments deterministically computes proxy assignments for targets without mutating state.
func PlanProxyAssignments(
	targets []ProxyAssignTarget,
	proxies []ProxyAssignCandidate,
	opts ProxyAssignOptions,
) (ProxyAssignPlan, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	switch mode {
	case ProxyAssignModeOneToOne, ProxyAssignModeBalanced, ProxyAssignModeSingle, ProxyAssignModeUnassign:
	default:
		return ProxyAssignPlan{}, fmt.Errorf("%w: unsupported proxy assign mode %q", ErrInvalidProxyAssignRequest, opts.Mode)
	}

	dedupTargets, dedupCount := deduplicateAssignTargets(targets)
	if len(dedupTargets) == 0 {
		return ProxyAssignPlan{}, fmt.Errorf("%w: at least one target account is required", ErrInvalidProxyAssignRequest)
	}

	loadsAfter := make(map[string]int, len(proxies))
	eligible := make([]ProxyAssignCandidate, 0, len(proxies))
	seenProxy := make(map[string]struct{}, len(proxies))
	for _, p := range proxies {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		if _, dup := seenProxy[id]; dup {
			continue
		}
		seenProxy[id] = struct{}{}
		load := p.CurrentLoad
		if load < 0 {
			load = 0
		}
		loadsAfter[id] = load
		p.ID = id
		p.CurrentLoad = load
		if opts.SkipUnhealthy && isProxyCandidateUnhealthy(p) {
			continue
		}
		eligible = append(eligible, p)
	}

	var singleProxy *ProxyAssignCandidate
	if mode == ProxyAssignModeSingle {
		wantedID := strings.TrimSpace(opts.TargetProxyID)
		if wantedID == "" {
			wantedID = strings.TrimSpace(opts.ProxyID)
		}
		if wantedID == "" {
			if len(eligible) != 1 {
				return ProxyAssignPlan{}, fmt.Errorf("%w: single mode requires target proxy_id", ErrInvalidProxyAssignRequest)
			}
			c := eligible[0]
			singleProxy = &c
		} else {
			for i := range eligible {
				if eligible[i].ID == wantedID {
					c := eligible[i]
					singleProxy = &c
					break
				}
			}
			if singleProxy == nil {
				return ProxyAssignPlan{}, fmt.Errorf("%w: target proxy %q is unavailable or not found", ErrInvalidProxyAssignRequest, wantedID)
			}
		}
	}

	var oneToOneQueue []ProxyAssignCandidate
	if mode == ProxyAssignModeOneToOne && len(eligible) > 0 {
		oneToOneQueue = make([]ProxyAssignCandidate, len(eligible))
		copy(oneToOneQueue, eligible)
		sort.SliceStable(oneToOneQueue, func(i, j int) bool {
			iEmpty := oneToOneQueue[i].CurrentLoad == 0
			jEmpty := oneToOneQueue[j].CurrentLoad == 0
			if iEmpty != jEmpty {
				return iEmpty
			}
			return oneToOneQueue[i].CurrentLoad < oneToOneQueue[j].CurrentLoad
		})
	}
	oneToOneCursor := 0

	var balancedHeap balancedProxyMinHeap
	var balancedByID map[string]*balancedProxyHeapItem
	if mode == ProxyAssignModeBalanced && len(eligible) > 0 {
		balancedHeap = make(balancedProxyMinHeap, len(eligible))
		balancedByID = make(map[string]*balancedProxyHeapItem, len(eligible))
		for i, c := range eligible {
			item := &balancedProxyHeapItem{
				candidate: c,
				order:     i,
				load:      loadsAfter[c.ID],
				heapIdx:   i,
			}
			balancedHeap[i] = item
			balancedByID[c.ID] = item
		}
		heap.Init(&balancedHeap)
	}

	plan := ProxyAssignPlan{
		Mode:              mode,
		Items:             make([]ProxyAssignPlanItem, 0, len(dedupTargets)),
		DeduplicatedCount: dedupCount,
		ProxyLoadsAfter:   loadsAfter,
	}

	for _, t := range dedupTargets {
		item := ProxyAssignPlanItem{
			ProviderID:   t.ProviderID,
			AccountID:    t.AccountID,
			AccountName:  t.AccountName,
			OldProxyID:   t.CurrentProxyID,
			OldProxyName: t.CurrentProxyName,
		}

		if mode == ProxyAssignModeUnassign {
			// Unassign mode always ignores OnlyUnassigned so bound accounts can be cleared.
			if t.CurrentProxyID == "" {
				item.NewProxyID = ""
				item.Status = ProxyAssignStatusSkipped
				item.Reason = "already_unassigned"
				plan.SkippedCount++
			} else {
				item.NewProxyID = ""
				item.NewProxyName = ""
				item.Status = ProxyAssignStatusPlanned
				plan.PlannedCount++
				decrementLoad(loadsAfter, t.CurrentProxyID)
			}
			plan.Items = append(plan.Items, item)
			continue
		}

		if opts.OnlyUnassigned && t.CurrentProxyID != "" {
			item.NewProxyID = t.CurrentProxyID
			item.NewProxyName = t.CurrentProxyName
			item.Status = ProxyAssignStatusSkipped
			item.Reason = "already_assigned"
			plan.SkippedCount++
			plan.Items = append(plan.Items, item)
			continue
		}

		var chosen *ProxyAssignCandidate
		var chosenHeapItem *balancedProxyHeapItem
		switch mode {
		case ProxyAssignModeSingle:
			chosen = singleProxy
		case ProxyAssignModeOneToOne:
			if oneToOneCursor < len(oneToOneQueue) {
				c := oneToOneQueue[oneToOneCursor]
				oneToOneCursor++
				chosen = &c
			}
		case ProxyAssignModeBalanced:
			if len(balancedHeap) > 0 {
				chosenHeapItem = balancedHeap[0]
				chosen = &chosenHeapItem.candidate
			}
		}

		if chosen == nil {
			item.NewProxyID = t.CurrentProxyID
			item.NewProxyName = t.CurrentProxyName
			item.Status = ProxyAssignStatusSkipped
			item.Reason = "no_proxy_left"
			plan.SkippedCount++
			plan.Items = append(plan.Items, item)
			continue
		}

		if t.CurrentProxyID == chosen.ID {
			item.NewProxyID = chosen.ID
			item.NewProxyName = chosen.Name
			item.Status = ProxyAssignStatusSkipped
			item.Reason = "unchanged"
			plan.SkippedCount++
			plan.Items = append(plan.Items, item)
			continue
		}

		item.NewProxyID = chosen.ID
		item.NewProxyName = chosen.Name
		item.Status = ProxyAssignStatusPlanned
		plan.PlannedCount++
		decrementLoad(loadsAfter, t.CurrentProxyID)
		if oldItem, ok := balancedByID[t.CurrentProxyID]; ok {
			oldItem.load = loadsAfter[t.CurrentProxyID]
			heap.Fix(&balancedHeap, oldItem.heapIdx)
		}
		loadsAfter[chosen.ID]++
		if chosenHeapItem != nil {
			chosenHeapItem.load = loadsAfter[chosen.ID]
			heap.Fix(&balancedHeap, chosenHeapItem.heapIdx)
		}
		plan.Items = append(plan.Items, item)
	}

	return plan, nil
}

func isProxyCandidateUnhealthy(p ProxyAssignCandidate) bool {
	return !p.Enabled || p.Paused || p.InCooldown || p.Unhealthy
}

func deduplicateAssignTargets(targets []ProxyAssignTarget) ([]ProxyAssignTarget, int) {
	if len(targets) == 0 {
		return nil, 0
	}
	seen := make(map[string]struct{}, len(targets))
	out := make([]ProxyAssignTarget, 0, len(targets))
	dupCount := 0
	for _, raw := range targets {
		prov := strings.ToLower(strings.TrimSpace(raw.ProviderID))
		acct := strings.TrimSpace(raw.AccountID)
		if prov == "" || acct == "" {
			continue
		}
		key := prov + "\x00" + acct
		if _, exists := seen[key]; exists {
			dupCount++
			continue
		}
		seen[key] = struct{}{}
		out = append(out, ProxyAssignTarget{
			ProviderID:       prov,
			AccountID:        acct,
			AccountName:      strings.TrimSpace(raw.AccountName),
			CurrentProxyID:   strings.TrimSpace(raw.CurrentProxyID),
			CurrentProxyName: strings.TrimSpace(raw.CurrentProxyName),
		})
	}
	return out, dupCount
}

func decrementLoad(loads map[string]int, proxyID string) {
	if proxyID == "" {
		return
	}
	if cur, ok := loads[proxyID]; ok && cur > 0 {
		loads[proxyID] = cur - 1
	}
}

type balancedProxyHeapItem struct {
	candidate ProxyAssignCandidate
	order     int
	load      int
	heapIdx   int
}

type balancedProxyMinHeap []*balancedProxyHeapItem

func (h balancedProxyMinHeap) Len() int { return len(h) }

func (h balancedProxyMinHeap) Less(i, j int) bool {
	if h[i].load != h[j].load {
		return h[i].load < h[j].load
	}
	return h[i].order < h[j].order
}

func (h balancedProxyMinHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIdx = i
	h[j].heapIdx = j
}

func (h *balancedProxyMinHeap) Push(x any) {
	item := x.(*balancedProxyHeapItem)
	item.heapIdx = len(*h)
	*h = append(*h, item)
}

func (h *balancedProxyMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.heapIdx = -1
	*h = old[:n-1]
	return item
}
