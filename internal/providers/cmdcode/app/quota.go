package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultQuotaRefreshInterval = 5 * time.Minute
	quotaRequestTimeout         = 15 * time.Second
	quotaRefreshWorkers         = 4
)

type QuotaWindow struct {
	Used     float64    `json:"used"`
	Cap      float64    `json:"cap"`
	Exceeded bool       `json:"exceeded"`
	ResetAt  *time.Time `json:"reset_at,omitempty"`
}

type QuotaPlan struct {
	PlanID             string     `json:"plan_id,omitempty"`
	Name               string     `json:"name,omitempty"`
	Status             string     `json:"status,omitempty"`
	MonthlyCredits     *float64   `json:"monthly_credits,omitempty"`
	CurrentPeriodStart *time.Time `json:"current_period_start,omitempty"`
	CurrentPeriodEnd   *time.Time `json:"current_period_end,omitempty"`
	CancelAtPeriodEnd  bool       `json:"cancel_at_period_end,omitempty"`
	PendingPhase       string     `json:"pending_phase,omitempty"`
}

type QuotaUsage struct {
	TotalCount     int64    `json:"total_count"`
	TotalCost      float64  `json:"total_cost"`
	AverageCost    *float64 `json:"average_cost,omitempty"`
	SuccessRate    float64  `json:"success_rate"`
	CompletedCount int64    `json:"completed_count"`
	FailedCount    int64    `json:"failed_count"`
	TotalTokensIn  int64    `json:"total_tokens_in"`
	TotalTokensOut int64    `json:"total_tokens_out"`
	TotalCredits   float64  `json:"total_credits"`
	PeriodBasis    string   `json:"period_basis,omitempty"`
}

// QuotaMoatDiscount is one model-level member discount for a MOAT account.
type QuotaMoatDiscount struct {
	ModelID    string  `json:"model_id"`
	PercentOff float64 `json:"percent_off"`
}

// QuotaMoat captures MOAT membership and member discount metadata returned by
// /v1/billing/credits (credits.moat) or /v1/whoami (moat).
type QuotaMoat struct {
	Interval          string              `json:"interval,omitempty"`
	CurrentPeriodEnd  *time.Time          `json:"current_period_end,omitempty"`
	CancelAtPeriodEnd bool                `json:"cancel_at_period_end,omitempty"`
	SavingsTotalUsd   float64             `json:"savings_total_usd,omitempty"`
	Discounts         []QuotaMoatDiscount `json:"discounts,omitempty"`
}

// HasMoat reports whether the account snapshot indicates MOAT membership.
func (q *QuotaSnapshot) HasMoat() bool {
	if q == nil {
		return false
	}
	if q.Moat != nil {
		return true
	}
	return q.Plan != nil && strings.Contains(strings.ToLower(q.Plan.PlanID), "moat")
}

// ActivePlanID returns the snapshot's plan ID only when the subscription is
// active (active, trialing, or past_due) or when Status is empty (e.g. partial
// fallback from billing/credits.planId or older snapshots). Canceled, paused,
// and unpaid subscriptions return "" to match command-code@1.100.1 createBilling.
func (q *QuotaSnapshot) ActivePlanID() string {
	if q == nil || q.Plan == nil {
		return ""
	}
	status := strings.ToLower(strings.TrimSpace(q.Plan.Status))
	if status != "" {
		switch status {
		case "active", "trialing", "past_due":
		default:
			return ""
		}
	}
	return strings.TrimSpace(q.Plan.PlanID)
}

// MoatMembership reports the account's MOAT membership classification,
// matching command-code@1.100.1 moatMembership: "none", "with-plan", or "moat-only".
func (q *QuotaSnapshot) MoatMembership() string {
	if !q.HasMoat() {
		return "none"
	}
	if q.ActivePlanID() != "" {
		return "with-plan"
	}
	return "moat-only"
}

// QuotaSnapshot is one account's cached quota state stored in usage.json.
type QuotaSnapshot struct {
	OrgID            string       `json:"org_id,omitempty"`
	OrgName          string       `json:"org_name,omitempty"`
	MonthlyCredits   *float64     `json:"monthly_credits,omitempty"`
	PurchasedCredits *float64     `json:"purchased_credits,omitempty"`
	FreeCredits      *float64     `json:"free_credits,omitempty"`
	FiveHour         *QuotaWindow `json:"five_hour,omitempty"`
	Daily            *QuotaWindow `json:"daily,omitempty"`
	Weekly           *QuotaWindow `json:"weekly,omitempty"`
	Limited          bool         `json:"limited,omitempty"`
	Exceeded         string       `json:"exceeded,omitempty"`
	BelowThreshold   bool         `json:"below_threshold,omitempty"`
	CreditThreshold  *float64     `json:"credit_threshold,omitempty"`
	Plan             *QuotaPlan   `json:"plan,omitempty"`
	Moat             *QuotaMoat   `json:"moat,omitempty"`
	Usage            *QuotaUsage  `json:"usage,omitempty"`

	LastChecked *time.Time `json:"last_checked,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	Failures    []string   `json:"failures,omitempty"`
}

// AdminQuotaView is the flattened JSON projection matching the Control Plane contract.
type AdminQuotaView struct {
	OrgID              string      `json:"org_id,omitempty"`
	OrgName            string      `json:"org_name,omitempty"`
	Plan               string      `json:"plan,omitempty"`
	PlanStatus         string      `json:"plan_status,omitempty"`
	CancelAtPeriodEnd  bool        `json:"cancel_at_period_end,omitempty"`
	BillingPeriodStart *time.Time  `json:"billing_period_start,omitempty"`
	BillingPeriodEnd   *time.Time  `json:"billing_period_end,omitempty"`
	MonthlyCredits     *float64    `json:"monthly_credits,omitempty"`
	MonthlyAllowance   *float64    `json:"monthly_allowance,omitempty"`
	PurchasedCredits   *float64    `json:"purchased_credits,omitempty"`
	FreeCredits        *float64    `json:"free_credits,omitempty"`
	TotalRemaining     *float64    `json:"total_remaining,omitempty"`
	FiveHourPct        *float64    `json:"five_hour_pct,omitempty"`
	FiveHourUsed       *float64    `json:"five_hour_used,omitempty"`
	FiveHourLimit      *float64    `json:"five_hour_limit,omitempty"`
	FiveHourResetsAt   *time.Time  `json:"five_hour_resets_at,omitempty"`
	DailyPct           *float64    `json:"daily_pct,omitempty"`
	DailyUsed          *float64    `json:"daily_used,omitempty"`
	DailyLimit         *float64    `json:"daily_limit,omitempty"`
	DailyResetsAt      *time.Time  `json:"daily_resets_at,omitempty"`
	WeeklyPct          *float64    `json:"weekly_pct,omitempty"`
	WeeklyUsed         *float64    `json:"weekly_used,omitempty"`
	WeeklyLimit        *float64    `json:"weekly_limit,omitempty"`
	WeeklyResetsAt     *time.Time  `json:"weekly_resets_at,omitempty"`
	UsageTotalCredits  *float64    `json:"usage_total_credits,omitempty"`
	Usage              *QuotaUsage `json:"usage,omitempty"`
	Moat               *QuotaMoat  `json:"moat,omitempty"`
	Exceeded           string      `json:"exceeded,omitempty"`
	LowBalance         bool        `json:"low_balance,omitempty"`
	LastChecked        *time.Time  `json:"last_checked,omitempty"`
	LastError          string      `json:"last_error,omitempty"`
	Failures           []string    `json:"failures,omitempty"`
}

func (q *QuotaSnapshot) ToAdminView() *AdminQuotaView {
	if q == nil {
		return nil
	}
	v := &AdminQuotaView{
		OrgID:            q.OrgID,
		OrgName:          q.OrgName,
		MonthlyCredits:   q.MonthlyCredits,
		PurchasedCredits: q.PurchasedCredits,
		FreeCredits:      q.FreeCredits,
		TotalRemaining:   q.TotalRemainingCredits(),
		Exceeded:         q.effectiveExceeded(),
		LowBalance:       q.BelowThreshold,
		LastChecked:      q.LastChecked,
		LastError:        q.LastError,
		Failures:         append([]string(nil), q.Failures...),
	}
	if q.Plan != nil {
		v.Plan = q.Plan.PlanID
		v.PlanStatus = q.Plan.Status
		v.CancelAtPeriodEnd = q.Plan.CancelAtPeriodEnd
		v.MonthlyAllowance = q.Plan.MonthlyCredits
		v.BillingPeriodStart = q.Plan.CurrentPeriodStart
		v.BillingPeriodEnd = q.Plan.CurrentPeriodEnd
	}
	if q.FiveHour != nil {
		used := q.FiveHour.Used
		capVal := q.FiveHour.Cap
		v.FiveHourUsed = &used
		v.FiveHourLimit = &capVal
		if q.FiveHour.Cap > 0 {
			pct := (q.FiveHour.Used / q.FiveHour.Cap) * 100
			v.FiveHourPct = &pct
		}
		v.FiveHourResetsAt = q.FiveHour.ResetAt
	}
	if q.Daily != nil {
		used := q.Daily.Used
		capVal := q.Daily.Cap
		v.DailyUsed = &used
		v.DailyLimit = &capVal
		if q.Daily.Cap > 0 {
			pct := (q.Daily.Used / q.Daily.Cap) * 100
			v.DailyPct = &pct
		}
		v.DailyResetsAt = q.Daily.ResetAt
	}
	if q.Weekly != nil {
		used := q.Weekly.Used
		capVal := q.Weekly.Cap
		v.WeeklyUsed = &used
		v.WeeklyLimit = &capVal
		if q.Weekly.Cap > 0 {
			pct := (q.Weekly.Used / q.Weekly.Cap) * 100
			v.WeeklyPct = &pct
		}
		v.WeeklyResetsAt = q.Weekly.ResetAt
	}
	if q.Usage != nil {
		total := q.Usage.TotalCredits
		v.UsageTotalCredits = &total
		v.Usage = cloneQuotaUsage(q.Usage)
	}
	if q.Moat != nil {
		v.Moat = cloneQuotaMoat(q.Moat)
	}
	return v
}

func (q *QuotaSnapshot) effectiveExceeded() string {
	if q == nil {
		return ""
	}
	if q.Exceeded != "" {
		return q.Exceeded
	}
	if q.FiveHour != nil && q.FiveHour.Exceeded {
		return "five_hour"
	}
	if q.Daily != nil && q.Daily.Exceeded {
		return "daily"
	}
	if q.Weekly != nil && q.Weekly.Exceeded {
		return "weekly"
	}
	return ""
}

const staleBlockedSnapshotTTL = 15 * time.Minute

func (q *QuotaSnapshot) staleWithoutReset(now time.Time) bool {
	return q.LastChecked != nil && now.Sub(*q.LastChecked) >= staleBlockedSnapshotTTL
}

// BlockedAt reports whether a usage window is currently exceeded. The
// windowLimits.limited flag is informational only: CommandCode sets it for
// window-limited plans even when no window is exceeded, and its CLI does not
// gate requests on it.
func (q *QuotaSnapshot) BlockedAt(now time.Time) (bool, time.Time) {
	if q == nil {
		return false, time.Time{}
	}
	var activeWindow bool
	var latestReset time.Time
	for _, w := range []*QuotaWindow{q.FiveHour, q.Daily, q.Weekly} {
		if w == nil || !w.Exceeded {
			continue
		}
		if w.ResetAt == nil {
			if !q.staleWithoutReset(now) {
				activeWindow = true
			}
			continue
		}
		if w.ResetAt.After(now) {
			activeWindow = true
			if w.ResetAt.After(latestReset) {
				latestReset = *w.ResetAt
			}
		}
	}
	if activeWindow {
		return true, latestReset
	}
	if q.Exceeded != "" {
		var named *QuotaWindow
		switch strings.ToLower(strings.TrimSpace(q.Exceeded)) {
		case "five_hour", "fivehour", "5h":
			named = q.FiveHour
		case "daily", "day":
			named = q.Daily
		case "weekly", "week":
			named = q.Weekly
		}
		if named != nil && named.ResetAt != nil {
			if named.ResetAt.After(now) {
				return true, *named.ResetAt
			}
		} else if !q.staleWithoutReset(now) {
			return true, time.Time{}
		}
	}
	return false, time.Time{}
}

func (q *QuotaSnapshot) Blocked() bool {
	blocked, _ := q.BlockedAt(time.Now())
	return blocked
}

func (q *QuotaSnapshot) TotalRemainingCredits() *float64 {
	if q == nil {
		return nil
	}
	if q.MonthlyCredits == nil && q.PurchasedCredits == nil && q.FreeCredits == nil {
		return nil
	}
	var total float64
	if q.MonthlyCredits != nil {
		total += *q.MonthlyCredits
	}
	if q.PurchasedCredits != nil {
		total += *q.PurchasedCredits
	}
	if q.FreeCredits != nil {
		total += *q.FreeCredits
	}
	return &total
}

type planSpec struct {
	Name           string
	MonthlyCredits float64
}

var knownPlans = map[string]planSpec{
	"individual-go":       {Name: "Go", MonthlyCredits: 10},
	"individual-goat":     {Name: "GOAT", MonthlyCredits: 70},
	"individual-pro":      {Name: "Pro", MonthlyCredits: 30},
	"individual-pro-v1":   {Name: "Pro", MonthlyCredits: 80},
	"individual-provider": {Name: "Provider", MonthlyCredits: 15},
	"individual-max":      {Name: "Max", MonthlyCredits: 150},
	"individual-ultra":    {Name: "Ultra", MonthlyCredits: 300},
	"teams-pro":           {Name: "Teams Pro", MonthlyCredits: 40},
}

var planPrefixes = func() []string {
	keys := make([]string, 0, len(knownPlans))
	for key := range knownPlans {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}()

func planInfo(planID string) (planSpec, bool) {
	if planID == "" {
		return planSpec{}, false
	}
	normalized := strings.ToLower(strings.ReplaceAll(planID, "_", "-"))
	for _, prefix := range planPrefixes {
		if strings.HasPrefix(normalized, prefix) {
			return knownPlans[prefix], true
		}
	}
	return planSpec{}, false
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func numOf(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	return 0, false
}

func numField(m map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			if f, ok := numOf(v); ok {
				return f, true
			}
		}
	}
	return 0, false
}

func numOr(m map[string]any, keys ...string) float64 {
	v, _ := numField(m, keys...)
	return v
}

func numPtr(m map[string]any, keys ...string) *float64 {
	if v, ok := numField(m, keys...); ok {
		return &v
	}
	return nil
}

func strField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func boolField(m map[string]any, keys ...string) bool {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			switch b := v.(type) {
			case bool:
				if b {
					return true
				}
			case string:
				if b == "true" {
					return true
				}
			}
		}
	}
	return false
}

func mapField(m map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if rec, ok := m[key].(map[string]any); ok {
			return rec
		}
	}
	return nil
}

func timeField(m map[string]any, keys ...string) *time.Time {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			if t := epochTime(v); t != nil {
				return t
			}
		}
	}
	return nil
}

func epochTime(v any) *time.Time {
	switch t := v.(type) {
	case float64:
		return millisToTime(t)
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return millisToTime(f)
		}
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil
		}
		if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return &parsed
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return millisToTime(f)
		}
	}
	return nil
}

func millisToTime(value float64) *time.Time {
	if value <= 0 {
		return nil
	}
	ms := value
	if value < 1e12 {
		ms = value * 1000
	}
	t := time.UnixMilli(int64(ms))
	return &t
}

func parseQuotaWindow(raw map[string]any) *QuotaWindow {
	if raw == nil {
		return nil
	}
	used, hasUsed := numField(raw, "used", "usage", "usedCredits", "used_credits")
	capacity, hasCap := numField(raw, "cap", "limit", "capCredits", "cap_credits")
	window := &QuotaWindow{Used: used, Cap: capacity}
	window.Exceeded = boolField(raw, "exceeded") ||
		(hasUsed && hasCap && capacity > 0 && used >= capacity)
	window.ResetAt = timeField(raw, "resetAt", "reset_at", "resetsAt")
	return window
}

func buildQuotaPlan(planID string, data map[string]any) *QuotaPlan {
	plan := &QuotaPlan{PlanID: planID}
	if data != nil {
		plan.Status = strField(data, "status")
		plan.CurrentPeriodStart = timeField(data, "currentPeriodStart", "current_period_start")
		plan.CurrentPeriodEnd = timeField(data, "currentPeriodEnd", "current_period_end")
		plan.CancelAtPeriodEnd = boolField(data, "cancelAtPeriodEnd", "cancel_at_period_end")
		plan.PendingPhase = strField(data, "pendingPhase", "pending_phase")
	}
	if spec, ok := planInfo(planID); ok {
		plan.Name = spec.Name
		credits := spec.MonthlyCredits
		plan.MonthlyCredits = &credits
	} else {
		plan.Name = planID
	}
	return plan
}

func applyPlanAllowance(snap *QuotaSnapshot) {
	if snap == nil || snap.Plan == nil || snap.MonthlyCredits == nil || snap.Usage == nil {
		return
	}
	allowance := *snap.MonthlyCredits + snap.Usage.TotalCredits
	if allowance <= 0 {
		return
	}
	snap.Plan.MonthlyCredits = &allowance
}

func parseQuotaUsage(raw map[string]any) *QuotaUsage {
	if raw == nil {
		return nil
	}
	return &QuotaUsage{
		TotalCount:     int64(numOr(raw, "totalCount", "total_count")),
		TotalCost:      numOr(raw, "totalCost", "total_cost"),
		AverageCost:    numPtr(raw, "averageCost", "average_cost"),
		SuccessRate:    numOr(raw, "successRate", "success_rate"),
		CompletedCount: int64(numOr(raw, "completedCount", "completed_count")),
		FailedCount:    int64(numOr(raw, "failedCount", "failed_count")),
		TotalTokensIn:  int64(numOr(raw, "totalTokensIn", "total_tokens_in")),
		TotalTokensOut: int64(numOr(raw, "totalTokensOut", "total_tokens_out")),
		TotalCredits:   numOr(raw, "totalCredits", "total_credits"),
		PeriodBasis:    strField(raw, "periodBasis", "period_basis"),
	}
}

func parseQuotaMoat(raw map[string]any) *QuotaMoat {
	if raw == nil {
		return nil
	}
	moat := &QuotaMoat{
		CurrentPeriodEnd:  timeField(raw, "currentPeriodEnd", "current_period_end"),
		CancelAtPeriodEnd: boolField(raw, "cancelAtPeriodEnd", "cancel_at_period_end"),
	}
	switch strings.ToLower(strings.TrimSpace(strField(raw, "interval"))) {
	case "month":
		moat.Interval = "month"
	case "year":
		moat.Interval = "year"
	}
	if savings, ok := numField(raw, "savingsTotalUsd", "savings_total_usd"); ok && !math.IsNaN(savings) && !math.IsInf(savings, 0) && savings > 0 {
		moat.SavingsTotalUsd = savings
	}
	if rawDiscounts, ok := raw["discounts"].([]any); ok {
		for _, item := range rawDiscounts {
			entry := obj(item)
			if entry == nil {
				continue
			}
			modelID := strings.TrimSpace(strField(entry, "modelId", "model_id"))
			if modelID == "" {
				continue
			}
			pct, ok := numField(entry, "percentOff", "percent_off")
			if !ok || math.IsNaN(pct) || math.IsInf(pct, 0) || math.Trunc(pct) != pct || pct < 1 || pct > 99 {
				continue
			}
			moat.Discounts = append(moat.Discounts, QuotaMoatDiscount{
				ModelID:    modelID,
				PercentOff: pct,
			})
		}
	}
	return moat
}

func snapshotHasData(q *QuotaSnapshot) bool {
	return q.MonthlyCredits != nil || q.PurchasedCredits != nil || q.FreeCredits != nil ||
		q.FiveHour != nil || q.Daily != nil || q.Weekly != nil || q.Plan != nil || q.Moat != nil || q.Usage != nil
}

type quotaHTTPError struct {
	Status int
	Body   string
}

func (e *quotaHTTPError) Error() string {
	body := e.Body
	if len(body) > 200 {
		body = body[:200]
	}
	if body == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, body)
}

func quotaGet(ctx context.Context, client *http.Client, rawURL, apiKey string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	setCCHeaders(req.Header, apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &quotaHTTPError{Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("non-JSON response (HTTP %d)", resp.StatusCode)
	}
	return out, nil
}

func quotaKeyRejected(err error) bool {
	var httpErr *quotaHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Status == http.StatusUnauthorized || httpErr.Status == http.StatusForbidden
	}
	return false
}

func quotaUpgradeRequiredError(err error) *upstreamAPIError {
	var httpErr *quotaHTTPError
	if !errors.As(err, &httpErr) {
		return nil
	}
	upErr := normalizeUpstreamError(httpErr.Status, []byte(httpErr.Body), http.Header{})
	if isUpgradeRequiredError(upErr) {
		return upErr
	}
	return nil
}

func fetchQuotaSnapshot(ctx context.Context, client *http.Client, baseURL, apiKey string) (*QuotaSnapshot, error) {
	base := strings.TrimRight(baseURL, "/")
	snap := &QuotaSnapshot{}
	var failures []string

	orgID := ""
	if who, err := quotaGet(ctx, client, base+"/v1/whoami?limits=1", apiKey); err != nil {
		if upErr := quotaUpgradeRequiredError(err); upErr != nil {
			return nil, upErr
		}
		if quotaKeyRejected(err) {
			return nil, fmt.Errorf("API key rejected: %v", err)
		}
		failures = append(failures, "whoami: "+err.Error())
	} else {
		whoData := obj(who["data"])
		org := mapField(who, "org")
		if org == nil {
			org = mapField(whoData, "org")
		}
		orgID = strField(org, "id")
		snap.OrgID = orgID
		snap.OrgName = strField(org, "name")
		moatRaw := mapField(who, "moat")
		if moatRaw == nil {
			moatRaw = mapField(whoData, "moat")
		}
		if moatRaw != nil {
			snap.Moat = parseQuotaMoat(moatRaw)
		}
	}

	planIDFallback := ""
	creditsURL := base + "/v1/billing/credits"
	if orgID != "" {
		creditsURL += "?orgId=" + url.QueryEscape(orgID)
	}
	if creditsResp, err := quotaGet(ctx, client, creditsURL, apiKey); err != nil {
		failures = append(failures, "billing/credits: "+err.Error())
	} else {
		root := creditsResp
		if nested := obj(creditsResp["data"]); nested != nil {
			root = nested
		}
		credits := mapField(creditsResp, "credits")
		if credits == nil {
			credits = mapField(root, "credits")
		}
		windows := mapField(creditsResp, "windowLimits", "window_limits")
		if windows == nil {
			windows = mapField(root, "windowLimits", "window_limits")
		}
		if credits != nil {
			snap.MonthlyCredits = numPtr(credits, "monthlyCredits", "monthly_credits")
			snap.PurchasedCredits = numPtr(credits, "purchasedCredits", "purchased_credits")
			snap.FreeCredits = numPtr(credits, "freeCredits", "free_credits")
			snap.BelowThreshold = boolField(credits, "belowThreshold", "below_threshold")
			snap.CreditThreshold = numPtr(credits, "creditThreshold", "credit_threshold")
			planIDFallback = strField(credits, "planId", "plan_id")
			if moatRaw := mapField(credits, "moat"); moatRaw != nil {
				snap.Moat = parseQuotaMoat(moatRaw)
			}
		}
		if snap.Moat == nil {
			if moatRaw := mapField(creditsResp, "moat"); moatRaw != nil {
				snap.Moat = parseQuotaMoat(moatRaw)
			} else if moatRaw := mapField(root, "moat"); moatRaw != nil {
				snap.Moat = parseQuotaMoat(moatRaw)
			}
		}
		if windows != nil {
			snap.Limited = boolField(windows, "limited")
			snap.Exceeded = strField(windows, "exceeded")
			snap.FiveHour = parseQuotaWindow(mapField(windows, "fiveHour", "five_hour", "rolling5h", "5h"))
			snap.Daily = parseQuotaWindow(mapField(windows, "daily", "day"))
			snap.Weekly = parseQuotaWindow(mapField(windows, "weekly", "week"))
		}
	}

	subURL := base + "/v1/billing/subscriptions"
	if orgID != "" {
		subURL += "?orgId=" + url.QueryEscape(orgID)
	}
	if sub, err := quotaGet(ctx, client, subURL, apiKey); err != nil {
		if planIDFallback != "" {
			snap.Plan = buildQuotaPlan(planIDFallback, nil)
		}
		failures = append(failures, "billing/subscriptions: "+err.Error())
	} else {
		data := mapField(sub, "data")
		if data == nil {
			data = mapField(sub, "subscription")
		}
		planID := strField(data, "planId", "plan_id")
		if planID == "" {
			planID = planIDFallback
		}
		if data != nil || planID != "" {
			snap.Plan = buildQuotaPlan(planID, data)
		}
	}

	summaryParams := url.Values{}
	if orgID != "" {
		summaryParams.Set("orgId", orgID)
	}
	if snap.Plan != nil && snap.Plan.CurrentPeriodStart != nil {
		summaryParams.Set("since", snap.Plan.CurrentPeriodStart.UTC().Format(time.RFC3339))
	}
	summaryURL := base + "/v1/usage/summary"
	if encoded := summaryParams.Encode(); encoded != "" {
		summaryURL += "?" + encoded
	}
	if usageResp, err := quotaGet(ctx, client, summaryURL, apiKey); err != nil {
		failures = append(failures, "usage/summary: "+err.Error())
	} else {
		root := usageResp
		if nested := obj(usageResp["data"]); nested != nil {
			root = nested
		}
		snap.Usage = parseQuotaUsage(root)
	}
	applyPlanAllowance(snap)

	if len(failures) > 0 {
		snap.Failures = failures
	}
	if !snapshotHasData(snap) {
		if len(failures) == 0 {
			return nil, fmt.Errorf("quota endpoints returned no data")
		}
		return nil, fmt.Errorf("all quota endpoints failed: %s", strings.Join(failures, "; "))
	}
	return snap, nil
}

// QuotaService fetches and caches per-account quota snapshots using a runtime-scoped context.
type QuotaService struct {
	cc        *CCClient
	pool      *AccountPool
	usage     *UsageTracker
	client    *http.Client
	sem       chan struct{}
	wg        sync.WaitGroup
	ctx       context.Context
	interval  time.Duration
	isEnabled func() bool
	logf      func(format string, args ...any)
}

func (s *QuotaService) SetIsEnabled(fn func() bool) {
	if s != nil {
		s.isEnabled = fn
	}
}

func (s *QuotaService) enabled() bool {
	return s != nil && (s.isEnabled == nil || s.isEnabled())
}

func scrubQuotaErrorText(raw, apiKey string) string {
	clean := raw
	if apiKey != "" {
		clean = strings.ReplaceAll(clean, apiKey, "[REDACTED]")
	}
	return sanitizeLogField(clean)
}

func NewQuotaService(ctx context.Context, cc *CCClient, pool *AccountPool, usage *UsageTracker, client *http.Client, interval time.Duration, logf func(string, ...any)) *QuotaService {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		client = &http.Client{Timeout: quotaRequestTimeout}
	}
	if interval <= 0 {
		interval = defaultQuotaRefreshInterval
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &QuotaService{
		cc:       cc,
		pool:     pool,
		usage:    usage,
		client:   client,
		sem:      make(chan struct{}, quotaRefreshWorkers),
		ctx:      ctx,
		interval: interval,
		logf:     logf,
	}
}

func (s *QuotaService) RefreshAccount(ctx context.Context, acct *Account) *QuotaSnapshot {
	if s == nil || acct == nil {
		return nil
	}
	if ctx == nil {
		ctx = s.ctx
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return nil
	}

	acctID := acct.IDValue()
	acctName := acct.NameValue()
	apiKey := acct.KeyValue()
	snap, err := fetchQuotaSnapshot(ctx, s.client, s.cc.BaseURLValue(), apiKey)
	now := time.Now().UTC()
	if err != nil {
		if ctx.Err() != nil {
			return s.usage.Quota(acctID)
		}
		scrubbedErr := scrubQuotaErrorText(err.Error(), apiKey)
		snap = cloneForQuotaError(s.usage.Quota(acctID), scrubbedErr, now)
		s.usage.SetQuota(acctID, snap)
		s.persist()
		s.logf("[CmdCode] Quota refresh failed [Account=%s] | %s", sanitizeLogField(acctName), scrubbedErr)
		return snap
	}
	for i, f := range snap.Failures {
		snap.Failures[i] = scrubQuotaErrorText(f, apiKey)
	}
	snap.LastChecked = &now
	snap.LastError = ""
	s.usage.SetQuota(acctID, snap)
	acct.ApplyQuotaThreshold(snap.TotalRemainingCredits())
	s.persist()
	return snap
}

func (s *QuotaService) Get(accountID string) *QuotaSnapshot {
	if s == nil || s.usage == nil {
		return nil
	}
	return s.usage.Quota(accountID)
}

func cloneForQuotaError(prev *QuotaSnapshot, message string, at time.Time) *QuotaSnapshot {
	var snap QuotaSnapshot
	if prev != nil {
		snap = *prev
	}
	snap.LastError = message
	snap.LastChecked = &at
	snap.Failures = nil
	return &snap
}

func (s *QuotaService) ApplyCached() {
	if s == nil || s.pool == nil || s.usage == nil {
		return
	}
	for _, acct := range s.pool.List() {
		if snap := s.usage.Quota(acct.IDValue()); snap != nil {
			acct.ApplyQuotaThreshold(snap.TotalRemainingCredits())
		}
	}
}

// RefreshAsync refreshes one account bound to the Runtime context so Shutdown cancels it cleanly.
func (s *QuotaService) RefreshAsync(acct *Account) {
	if s == nil || acct == nil || s.ctx.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.RefreshAccount(s.ctx, acct)
	}()
}

func (s *QuotaService) RefreshAll(ctx context.Context) int {
	if s == nil || s.pool == nil || !s.enabled() {
		return 0
	}
	var enabled []*Account
	for _, acct := range s.pool.List() {
		if acct.IsEnabled() {
			enabled = append(enabled, acct)
		}
	}
	var wg sync.WaitGroup
	for _, acct := range enabled {
		wg.Add(1)
		go func(a *Account) {
			defer wg.Done()
			s.RefreshAccount(ctx, a)
		}(acct)
	}
	wg.Wait()
	return len(enabled)
}

func (s *QuotaService) RefreshAllAsync() int {
	if s == nil || s.pool == nil {
		return 0
	}
	accounts := s.pool.List()
	for _, acct := range accounts {
		s.RefreshAsync(acct)
	}
	return len(accounts)
}

func (s *QuotaService) Wait() {
	if s == nil {
		return
	}
	s.wg.Wait()
}

func (s *QuotaService) Run(ctx context.Context) {
	if s == nil {
		return
	}
	if s.enabled() {
		s.RefreshAll(ctx)
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.enabled() {
				s.RefreshAll(ctx)
			}
		}
	}
}

func (s *QuotaService) persist() {
	if s.usage == nil {
		return
	}
	if err := s.usage.Save(); err != nil {
		s.logf("[CmdCode] Save quota data failed: %v", err)
	}
}
