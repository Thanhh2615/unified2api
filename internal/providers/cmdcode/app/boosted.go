package app

import (
	_ "embed"
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

//go:embed allowances.json
var allowancesJSON []byte

type allowanceTable struct {
	Source   string `json:"source"`
	Captured string `json:"captured"`
	Models   []struct {
		ID       string  `json:"id"`
		Name     string  `json:"name"`
		Category string  `json:"category"`
		Go       float64 `json:"go"`
		Goat     float64 `json:"goat"`
		Pro      float64 `json:"pro"`
	} `json:"models"`
}

type allowanceEntry struct {
	ID       string
	Name     string
	Category string
	Go       float64
	Goat     float64
	Pro      float64
}

var standardAllowance = map[string]float64{"go": 6, "goat": 20, "pro": 30}

var (
	allowanceOnce       sync.Once
	allowanceIndex      map[string]allowanceEntry
	allowanceSourceURL  string
	allowanceSourceDate string
)

// BoostedModelView is one model's remaining allowance in plan credits and derived USD.
type BoostedModelView struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Category     string   `json:"category,omitempty"`
	AllowanceUSD float64  `json:"allowance_usd"`
	Factor       float64  `json:"factor"`
	RemainingUSD float64  `json:"remaining_usd"`
	FiveHourUSD  *float64 `json:"five_hour_usd,omitempty"`
	WeeklyUSD    *float64 `json:"weekly_usd,omitempty"`
}

// BoostedView is the per-account boosted-allowance summary matching the Control Plane contract.
type BoostedView struct {
	Plan        string             `json:"plan"`
	PoolCredits float64            `json:"pool_credits"`
	StandardUSD float64            `json:"standard_usd"`
	Standard    int                `json:"standard_models"`
	SourceURL   string             `json:"source,omitempty"`
	SourceDate  string             `json:"captured,omitempty"`
	Models      []BoostedModelView `json:"models"`
}

func initAllowances() {
	allowanceOnce.Do(func() {
		allowanceIndex = map[string]allowanceEntry{}
		var table allowanceTable
		if err := json.Unmarshal(allowancesJSON, &table); err != nil {
			return
		}
		allowanceSourceURL = table.Source
		allowanceSourceDate = table.Captured
		for _, m := range table.Models {
			entry := allowanceEntry{ID: m.ID, Name: m.Name, Category: m.Category, Go: m.Go, Goat: m.Goat, Pro: m.Pro}
			for _, key := range []string{normalizeModelID(m.ID), normalizeModelID(m.Name)} {
				if key == "" {
					continue
				}
				if _, taken := allowanceIndex[key]; !taken {
					allowanceIndex[key] = entry
				}
			}
			allowanceIndex["#"+m.ID] = entry
		}
	})
}

func normalizeModelID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func allowanceFor(modelID string) (allowanceEntry, bool) {
	initAllowances()
	if len(allowanceIndex) == 0 {
		return allowanceEntry{}, false
	}
	key := normalizeModelID(modelID)
	if entry, ok := allowanceIndex[key]; ok {
		return entry, true
	}
	raw := strings.ToLower(strings.TrimSpace(modelID))
	if entry, ok := allowanceIndex["#"+raw]; ok {
		return entry, true
	}
	best := ""
	var bestEntry allowanceEntry
	for candidate, entry := range allowanceIndex {
		if strings.HasPrefix(candidate, "#") || candidate == "" || !strings.HasPrefix(key, candidate) {
			continue
		}
		if len(candidate) > len(best) {
			best, bestEntry = candidate, entry
		}
	}
	if best == "" {
		return allowanceEntry{}, false
	}
	return bestEntry, true
}

func planTier(planID string) string {
	id := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(planID), "_", "-"))
	switch {
	case strings.HasPrefix(id, "individual-provider"):
		return ""
	case strings.HasPrefix(id, "individual-goat"):
		return "goat"
	case strings.HasPrefix(id, "individual-go"):
		return "go"
	case strings.HasPrefix(id, "individual-pro"):
		return "pro"
	}
	return ""
}

func allowanceForTier(entry allowanceEntry, tier string) float64 {
	switch tier {
	case "go":
		return entry.Go
	case "goat":
		return entry.Goat
	case "pro":
		return entry.Pro
	}
	return 0
}

// BoostedFor derives the boosted-model tracker from a cached quota snapshot.
func BoostedFor(snap *QuotaSnapshot) *BoostedView {
	if snap == nil || snap.Plan == nil || snap.Plan.MonthlyCredits == nil || snap.MonthlyCredits == nil {
		return nil
	}
	if snap.Usage == nil {
		return nil
	}
	tier := planTier(snap.Plan.PlanID)
	if tier == "" {
		return nil
	}
	pool := *snap.Plan.MonthlyCredits
	remaining := *snap.MonthlyCredits
	if pool <= 0 || remaining < 0 {
		return nil
	}
	if remaining > pool {
		remaining = pool
	}
	standard, ok := standardAllowance[tier]
	if !ok {
		return nil
	}

	initAllowances()
	view := &BoostedView{
		Plan:        tier,
		PoolCredits: pool,
		StandardUSD: standard,
		SourceURL:   allowanceSourceURL,
		SourceDate:  allowanceSourceDate,
		Models:      []BoostedModelView{},
	}
	seen := map[string]bool{}
	for _, entry := range allowanceIndex {
		if strings.HasPrefix(entry.ID, "#") || seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		allowance := allowanceForTier(entry, tier)
		if allowance <= 0 {
			continue
		}
		if allowance <= standard {
			if allowance == standard {
				view.Standard++
			}
			continue
		}
		factor := allowance / pool
		model := BoostedModelView{
			ID:           entry.ID,
			Name:         cleanModelName(entry.Name),
			Category:     entry.Category,
			AllowanceUSD: allowance,
			Factor:       factor,
			RemainingUSD: remaining * factor,
		}
		model.FiveHourUSD = windowUSD(snap.FiveHour, factor)
		model.WeeklyUSD = windowUSD(snap.Weekly, factor)
		view.Models = append(view.Models, model)
	}
	sort.Slice(view.Models, func(i, j int) bool {
		if view.Models[i].AllowanceUSD != view.Models[j].AllowanceUSD {
			return view.Models[i].AllowanceUSD > view.Models[j].AllowanceUSD
		}
		return view.Models[i].Name < view.Models[j].Name
	})
	if len(view.Models) == 0 {
		return nil
	}
	return view
}

func windowUSD(w *QuotaWindow, factor float64) *float64 {
	if w == nil || w.Cap <= 0 {
		return nil
	}
	left := w.Cap - w.Used
	if left < 0 {
		left = 0
	}
	v := left * factor
	return &v
}

func cleanModelName(name string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(name), "(latest)"))
}
