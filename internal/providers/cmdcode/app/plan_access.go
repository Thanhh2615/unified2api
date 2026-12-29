package app

import (
	"sort"
	"strings"
)

// Official command-code@1.100.1 plan rank order.
var planRankOrder = []string{
	"individual-go",
	"individual-go-v1",
	"individual-goat",
	"individual-pro",
	"individual-pro-v1",
	"individual-provider",
	"individual-max",
	"individual-ultra",
	"teams-pro",
}

var planRanks = func() map[string]int {
	ranks := make(map[string]int, len(planRankOrder))
	for i, id := range planRankOrder {
		ranks[id] = i
	}
	return ranks
}()

var planRankKeysDesc = func() []string {
	keys := append([]string(nil), planRankOrder...)
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}()

var planAllowedCategories = map[string]map[string]bool{
	"individual-go":       {"opensource": true},
	"individual-go-v1":    {"opensource": true},
	"individual-goat":     {"opensource": true},
	"individual-pro":      {"premium": true, "opensource": true},
	"individual-pro-v1":   {"premium": true, "opensource": true},
	"individual-provider": {"premium": true, "opensource": true},
	"individual-max":      {"premium": true, "opensource": true},
	"individual-ultra":    {"premium": true, "opensource": true},
	"teams-pro":           {"premium": true, "opensource": true},
}

var planDisplayLabels = map[string]string{
	"individual-go":       "Go",
	"individual-go-v1":    "Go",
	"individual-goat":     "GOAT",
	"individual-pro":      "Pro",
	"individual-pro-v1":   "Pro",
	"individual-provider": "Provider",
	"individual-max":      "Max",
	"individual-ultra":    "Ultra",
	"teams-pro":           "Teams Pro",
}

func canonicalPlanKey(planID string) (string, bool) {
	normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(planID), "_", "-"))
	if normalized == "" {
		return "", false
	}
	for _, key := range planRankKeysDesc {
		if normalized == key || strings.HasPrefix(normalized, key+"-") {
			return key, true
		}
	}
	return "", false
}

// PlanMatchesScope checks whether an account's planID satisfies a requested scope entry.
func PlanMatchesScope(planID, scopePlan string) bool {
	normPlan := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(planID), "_", "-"))
	normScope := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(scopePlan), "_", "-"))
	if normPlan == "" || normScope == "" {
		return false
	}
	if normPlan == normScope {
		return true
	}
	planKey, okPlan := canonicalPlanKey(normPlan)
	scopeKey, okScope := canonicalPlanKey(normScope)
	if okPlan && okScope && planKey == scopeKey {
		return true
	}
	if okPlan && strings.EqualFold(planDisplayLabels[planKey], strings.TrimSpace(scopePlan)) {
		return true
	}
	return false
}

// ModelAllowedForQuota implements official command-code@1.100.1 evaluateModelAccess
// against an account's cached QuotaSnapshot.
func ModelAllowedForQuota(m ModelInfo, snap *QuotaSnapshot) bool {
	if hasSpendableExtraCredits(snap) {
		return true
	}

	var planID string
	if snap != nil {
		planID = snap.ActivePlanID()
	}
	userKey, knownUserPlan := canonicalPlanKey(planID)
	if !knownUserPlan {
		return true
	}

	category := strings.ToLower(strings.TrimSpace(m.Category))
	if category == "" {
		return true
	}

	if m.MinimumPlan != nil {
		if reqPlan := strings.TrimSpace(*m.MinimumPlan); reqPlan != "" {
			if reqKey, ok := canonicalPlanKey(reqPlan); ok {
				return planRanks[userKey] >= planRanks[reqKey]
			}
			return true
		}
	} else if m.MinimumPlanSet {
		return false
	}

	return planAllowedCategories[userKey][category]
}

func hasSpendableExtraCredits(snap *QuotaSnapshot) bool {
	return snap != nil && ((snap.PurchasedCredits != nil && *snap.PurchasedCredits > 0) ||
		(snap.FreeCredits != nil && *snap.FreeCredits > 0))
}

// AccountEligibleForModelRouting rejects inactive subscriptions that have no
// spendable extra credits or MOAT membership, then defers to ModelAllowedForQuota.
func AccountEligibleForModelRouting(m ModelInfo, snap *QuotaSnapshot) bool {
	if snap != nil && snap.Plan != nil && snap.ActivePlanID() == "" && !hasSpendableExtraCredits(snap) && !snap.HasMoat() {
		return false
	}
	return ModelAllowedForQuota(m, snap)
}

// AccountAvailableModels returns the non-hidden catalog model IDs allowed for snap.
func AccountAvailableModels(snap *QuotaSnapshot, catalog []ModelInfo) []string {
	out := make([]string, 0, len(catalog))
	for _, m := range catalog {
		if m.Hidden {
			continue
		}
		if AccountEligibleForModelRouting(m, snap) {
			out = append(out, m.ID)
		}
	}
	return out
}

func snapshotHasPlanOrCreditInfo(snap *QuotaSnapshot) bool {
	if snap == nil {
		return false
	}
	if snap.ActivePlanID() != "" {
		return true
	}
	return snap.MonthlyCredits != nil || snap.PurchasedCredits != nil || snap.FreeCredits != nil
}

func snapshotContributesToUnion(snap *QuotaSnapshot) bool {
	return snap != nil && (snap.ActivePlanID() != "" || hasSpendableExtraCredits(snap) || snap.HasMoat())
}

// PoolIntersectModels returns the set of non-hidden model IDs allowed by every
// account snapshot that carries plan or credit info. It returns nil when no
// account has quota info yet so callers do not hide all models before refresh.
func PoolIntersectModels(snaps []*QuotaSnapshot, catalog []ModelInfo) map[string]bool {
	active := make([]*QuotaSnapshot, 0, len(snaps))
	for _, s := range snaps {
		if snapshotHasPlanOrCreditInfo(s) {
			active = append(active, s)
		}
	}
	if len(active) == 0 {
		return nil
	}

	allowed := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		if m.Hidden {
			continue
		}
		ok := true
		for _, s := range active {
			if !ModelAllowedForQuota(m, s) {
				ok = false
				break
			}
		}
		if ok {
			allowed[m.ID] = true
		}
	}
	return allowed
}

// PoolUnionModels returns the set of non-hidden model IDs allowed by at least
// one account snapshot carrying an active plan, spendable extra credits, or
// MOAT membership. It returns nil only when no account has plan/credit info
// yet; if accounts have synced quota info and none are eligible, it returns
// an empty non-nil map (fail-closed).
func PoolUnionModels(snaps []*QuotaSnapshot, catalog []ModelInfo) map[string]bool {
	active := make([]*QuotaSnapshot, 0, len(snaps))
	hasSyncedInfo := false
	for _, s := range snaps {
		if snapshotHasPlanOrCreditInfo(s) {
			hasSyncedInfo = true
		}
		if snapshotContributesToUnion(s) {
			active = append(active, s)
		}
	}
	if len(active) == 0 {
		if hasSyncedInfo {
			return map[string]bool{}
		}
		return nil
	}

	allowed := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		if m.Hidden {
			continue
		}
		for _, s := range active {
			if ModelAllowedForQuota(m, s) {
				allowed[m.ID] = true
				break
			}
		}
	}
	return allowed
}

// ModelMinimumPlanLabel returns a human-friendly minimum plan badge for a model.
func ModelMinimumPlanLabel(m ModelInfo) string {
	if m.MinimumPlan != nil {
		raw := strings.TrimSpace(*m.MinimumPlan)
		if raw != "" {
			if key, ok := canonicalPlanKey(raw); ok {
				return planDisplayLabels[key]
			}
			return raw
		}
	} else if m.MinimumPlanSet {
		return "Extra usage"
	}
	if strings.ToLower(strings.TrimSpace(m.Category)) == "premium" {
		return "Pro"
	}
	return ""
}
