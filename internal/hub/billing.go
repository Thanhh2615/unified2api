package hub

import (
	"encoding/json"
	"net/http"
	"time"
)

// billingAccessWindow is how far in the future the shim reports access. Some
// OpenAI-compatible UIs treat an expired access_until as "account locked".
const billingAccessWindow = 10 * 365 * 24 * time.Hour

// handleBillingSubscription answers GET /v1/dashboard/billing/subscription.
// unified2api is a local gateway with no billing relationship, so the shim
// reports an unlimited plan instead of 404 so that client dashboards render.
func (g *gatewayRouter) handleBillingSubscription(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := g.authenticate(w, r); !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object":                "billing_subscription",
		"has_payment_method":    false,
		"canceled":              false,
		"canceled_at":           nil,
		"access_until":          time.Now().Add(billingAccessWindow).Unix(),
		"soft_limit_usd":        0,
		"hard_limit_usd":        0,
		"system_hard_limit_usd": 0,
		"plan": map[string]any{
			"title": "unified2api local gateway",
			"id":    "local",
		},
	})
}

// handleBillingUsage answers GET /v1/dashboard/billing/usage. It reports an
// empty window: per-key usage lives in the Hub admin API, not in OpenAI's
// billing shape.
func (g *gatewayRouter) handleBillingUsage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := g.authenticate(w, r); !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object":      "list",
		"total_usage": 0,
		"data":        []any{},
	})
}
