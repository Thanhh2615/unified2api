package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	billingResourcePath      = "/v2/billing/meter/get-user-resource"
	billingEnterprisePath    = "/v2/billing/meter/get-enterprise-user-usage"
	billingCheckinStatusPath = "/v2/billing/meter/checkin-activity-status"
	billingDailyCheckinPath  = "/v2/billing/meter/daily-checkin"
	billingResourceProduct   = "p_tcaca"
)

var (
	checkinInactiveRe = regexp.MustCompile("(?i)not\\s+open|ended|expired|closed|inactive|\u672a\u5f00\u542f|\u672a\u5f00\u59cb|\u672a\u5f00\u653e|\u5df2\u8fc7\u671f|\u65e0.*\u6d3b\u52a8|\u6d3b\u52a8.*(?:\u7ed3\u675f|\u5173\u95ed|\u6682\u505c)")
	checkinAlreadyRe  = regexp.MustCompile("(?i)already|checked\\s+in|\u5df2\u7b7e\u5230|\u5df2\u9886\u53d6|\u91cd\u590d\u7b7e\u5230")

	creditRemainFields = []string{
		"SlicePeriodCapacityRemainPrecise", "SlicePeriodCapacityRemain",
		"CycleCapacityRemainPrecise", "CycleCapacityRemain",
		"CapacityRemainPrecise", "CapacityRemain",
		"RemainPrecise", "Remain", "Remaining", "Balance",
	}
	creditTotalFields = []string{
		"SlicePeriodCapacitySizePrecise", "SlicePeriodCapacitySize",
		"CycleCapacitySizePrecise", "CycleCapacitySize",
		"CycleCapacityPrecise", "CycleCapacity",
		"CapacityPrecise", "Capacity", "TotalCapacityPrecise", "TotalCapacity",
		"PackageCapacity", "Quota", "Amount",
	}
	creditExpiryFields = []string{
		"DeductionEndTime", "ExpiredTime", "SlicePeriodEndTime", "PackageEndTime",
		"EndTime", "CycleEndTime", "ExpireTime", "ExpirationTime",
		"ValidEndTime", "ValidPeriodEndTime", "EndAt", "ExpireAt",
	}
	creditLabelFields = []string{
		"PackageName", "PackageTypeName", "AccountName", "ProductName",
		"Name", "RuleName", "Description",
	}
)

// QuotaClient queries CodeBuddy credit balances and performs activity-gated daily check-in.
type QuotaClient struct {
	mu               sync.RWMutex
	client           *http.Client
	clientForAccount func(Account) *http.Client
}

func NewQuotaClient(client *http.Client) *QuotaClient {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &QuotaClient{client: client}
}

func (q *QuotaClient) SetHTTPClient(client *http.Client) {
	if client == nil {
		return
	}
	q.mu.Lock()
	q.client = client
	q.mu.Unlock()
}

func (q *QuotaClient) SetAccountClientResolver(fn func(Account) *http.Client) {
	q.mu.Lock()
	q.clientForAccount = fn
	q.mu.Unlock()
}

func (q *QuotaClient) httpClientForAccount(acct Account) *http.Client {
	q.mu.RLock()
	resolver := q.clientForAccount
	cl := q.client
	q.mu.RUnlock()
	if resolver != nil {
		if resolved := resolver(acct); resolved != nil {
			return resolved
		}
	}
	if cl == nil {
		return &http.Client{Timeout: 15 * time.Second}
	}
	return cl
}

func (q *QuotaClient) httpClient() *http.Client {
	q.mu.RLock()
	cl := q.client
	q.mu.RUnlock()
	if cl == nil {
		return &http.Client{Timeout: 15 * time.Second}
	}
	return cl
}

// FetchQuota retrieves credit balances for a personal or enterprise CodeBuddy account.
func (q *QuotaClient) FetchQuota(ctx context.Context, acct Account) QuotaSnapshot {
	now := time.Now().UTC()
	snap := QuotaSnapshot{LastCheckedAt: &now}
	if acct.AuthKind == AuthKindAPIKey {
		snap.Plan = "api_key"
		return snap
	}
	host := BillingBaseURL(acct)
	headers := BuildBillingHeaders(acct)
	client := q.httpClientForAccount(acct)

	if acct.EnterpriseID != "" {
		return q.fetchEnterpriseQuota(ctx, client, host, headers, now)
	}
	return q.fetchPersonalQuota(ctx, client, host, headers, now)
}

func (q *QuotaClient) fetchEnterpriseQuota(ctx context.Context, client *http.Client, host string, headers http.Header, now time.Time) QuotaSnapshot {
	snap := QuotaSnapshot{LastCheckedAt: &now, Plan: "enterprise"}
	status, payload, err := q.postJSON(ctx, client, host+billingEnterprisePath, headers, map[string]any{})
	if err != nil {
		snap.Error = err.Error()
		return snap
	}
	if status == http.StatusUnauthorized {
		snap.Error = "HTTP 401 unauthorized: session expired"
		return snap
	}
	if status != http.StatusOK {
		snap.Error = fmt.Sprintf("enterprise quota returned HTTP %d", status)
		return snap
	}
	data, _ := payload["data"].(map[string]any)
	if data == nil {
		return snap
	}
	total, totalValid, totalPresent := firstPresentNumberField(data, []string{"TotalAllowance", "Allowance", "Quota", "total"})
	if totalPresent && !totalValid {
		snap.Error = "enterprise quota returned invalid total allowance"
		return snap
	}
	if totalValid {
		if total < 0 {
			snap.Unlimited = true
			return snap
		}
		snap.Total = round2(total)
	}
	rem, remValid, remPresent := firstPresentNumberField(data, []string{"RemainAllowance", "Remaining", "Remain", "remaining"})
	if remPresent {
		if !remValid {
			snap.Error = "enterprise quota returned invalid remaining allowance"
			return snap
		}
		snap.Remaining = round2(rem)
	} else {
		used, usedValid, usedPresent := firstPresentNumberField(data, []string{"Used", "UsedAllowance", "used"})
		if usedPresent && !usedValid {
			snap.Error = "enterprise quota returned invalid used allowance"
			return snap
		}
		if usedValid && snap.Total > 0 {
			snap.Remaining = round2(math.Max(0, snap.Total-used))
		}
	}
	return snap
}

func (q *QuotaClient) fetchPersonalQuota(ctx context.Context, client *http.Client, host string, headers http.Header, now time.Time) QuotaSnapshot {
	snap := QuotaSnapshot{LastCheckedAt: &now, Plan: "personal"}
	body := map[string]any{
		"PageNumber":               1,
		"PageSize":                 100,
		"ProductCode":              billingResourceProduct,
		"Status":                   []int{0, 3},
		"PackageEndTimeRangeBegin": now.Format("2006-01-02 15:04:05"),
		"PackageEndTimeRangeEnd":   now.AddDate(10, 0, 0).Format("2006-01-02 15:04:05"),
	}
	status, payload, err := q.postJSON(ctx, client, host+billingResourcePath, headers, body)
	if err != nil {
		snap.Error = err.Error()
		return snap
	}
	if status == http.StatusUnauthorized {
		snap.Error = "HTTP 401 unauthorized: session expired"
		return snap
	}
	if status != http.StatusOK {
		snap.Error = fmt.Sprintf("quota endpoint returned HTTP %d", status)
		return snap
	}
	if code, ok := floatVal(payload["code"]); ok && code != 0 {
		msg := firstNonEmpty(stringVal(payload["msg"]), stringVal(payload["message"]), fmt.Sprintf("code %d", int(code)))
		snap.Error = msg
		return snap
	}

	accounts := extractBillingAccounts(payload)
	segments := extractCreditSegments(accounts)
	sort.Slice(segments, func(i, j int) bool {
		if segments[i].ExpiresAt == nil && segments[j].ExpiresAt == nil {
			return false
		}
		if segments[i].ExpiresAt == nil {
			return false
		}
		if segments[j].ExpiresAt == nil {
			return true
		}
		return *segments[i].ExpiresAt < *segments[j].ExpiresAt
	})

	var sumRem, sumTot float64
	var soonest *int64
	nowUnix := now.Unix()
	for _, seg := range segments {
		sumRem += seg.Remaining
		sumTot += seg.Total
		if seg.ExpiresAt != nil && *seg.ExpiresAt > nowUnix && seg.Remaining > 0 {
			if soonest == nil || *seg.ExpiresAt < *soonest {
				v := *seg.ExpiresAt
				soonest = &v
			}
		}
	}
	snap.Remaining = round2(sumRem)
	snap.Total = round2(sumTot)
	snap.Segments = segments
	snap.SoonestExpiry = soonest
	return snap
}

// PerformCheckin runs an activity-gated daily check-in for one OAuth account.
func (q *QuotaClient) PerformCheckin(ctx context.Context, acct Account) CheckinRecord {
	now := time.Now().UTC()
	dateStr := now.Format("2006-01-02")
	rec := CheckinRecord{Date: dateStr, At: &now}
	if acct.AuthKind == AuthKindAPIKey {
		rec.State = "not_eligible"
		rec.Message = "API key credentials are not eligible for daily check-in"
		return rec
	}

	host := BillingBaseURL(acct)
	headers := BuildBillingHeaders(acct)
	client := q.httpClientForAccount(acct)

	// Step 1: Query check-in activity status first.
	status, payload, err := q.postJSON(ctx, client, host+billingCheckinStatusPath, headers, map[string]any{})
	if err != nil {
		rec.State = "unknown"
		rec.Message = "Activity check failed: " + err.Error()
		return rec
	}
	if status == http.StatusUnauthorized {
		rec.State = "error"
		rec.Message = "Session expired (HTTP 401)"
		return rec
	}
	code, hasCode := intVal(payload["code"])
	msg := firstNonEmpty(stringVal(payload["msg"]), stringVal(payload["message"]))
	classified := classifyCheckin(status >= 200 && status < 300, code, hasCode, msg)
	if classified == "already" || classified == "inactive" || classified == "not_eligible" {
		rec.State = classified
		rec.Message = checkinMessageForState(classified)
		return rec
	}

	data, _ := payload["data"].(map[string]any)
	active, hasActive := data["active"].(bool)
	checkedIn, hasCheckedIn := data["today_checked_in"].(bool)
	if status < 200 || status >= 300 || !hasCode || code != 0 || !hasActive {
		rec.State = "unknown"
		rec.Message = checkinMessageForState("unknown")
		return rec
	}
	if !active {
		rec.State = "inactive"
		rec.Message = checkinMessageForState("inactive")
		return rec
	}
	if !hasCheckedIn {
		rec.State = "unknown"
		rec.Message = checkinMessageForState("unknown")
		return rec
	}
	if checkedIn {
		rec.State = "already"
		rec.Message = checkinMessageForState("already")
		return rec
	}

	// Step 2: Claim daily check-in reward.
	claimStatus, claimPayload, err := q.postJSON(ctx, client, host+billingDailyCheckinPath, headers, map[string]any{})
	if err != nil {
		rec.State = "error"
		rec.Message = "Check-in request failed: " + err.Error()
		return rec
	}
	claimCode, hasClaimCode := intVal(claimPayload["code"])
	claimMsg := firstNonEmpty(stringVal(claimPayload["msg"]), stringVal(claimPayload["message"]))
	state := classifyCheckin(claimStatus >= 200 && claimStatus < 300, claimCode, hasClaimCode, claimMsg)
	if claimStatus < 200 || (claimStatus >= 300 && claimStatus != 400 && claimStatus != 409) {
		state = "error"
	}
	rec.State = state
	rec.Message = checkinMessageForState(state)
	return rec
}

func classifyCheckin(httpOK bool, code int, hasCode bool, message string) string {
	if (hasCode && code == 1003) || checkinInactiveRe.MatchString(message) {
		return "inactive"
	}
	if (hasCode && code == 1001) || (hasCode && code == 10001 && checkinAlreadyRe.MatchString(message)) {
		return "already"
	}
	if hasCode && code == 0 && httpOK {
		return "success"
	}
	if hasCode && code == 1002 {
		return "not_eligible"
	}
	return "error"
}

func checkinMessageForState(state string) string {
	switch state {
	case "success":
		return "Daily check-in succeeded"
	case "already":
		return "Already checked in today"
	case "inactive":
		return "Check-in activity is currently inactive"
	case "not_eligible":
		return "Account is not eligible for daily check-in"
	case "unknown":
		return "Activity status could not be confirmed; claim skipped"
	default:
		return "Check-in did not confirm success; verify account status"
	}
}

func (q *QuotaClient) postJSON(ctx context.Context, client *http.Client, endpoint string, headers http.Header, body map[string]any) (int, map[string]any, error) {
	if client == nil {
		client = q.httpClient()
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return resp.StatusCode, map[string]any{}, nil
	}
	return resp.StatusCode, payload, nil
}

func extractBillingAccounts(payload map[string]any) []any {
	data, _ := payload["data"].(map[string]any)
	if data == nil {
		return nil
	}
	candidates := []map[string]any{data}
	if resp, ok := data["Response"].(map[string]any); ok {
		if inner, ok := resp["Data"].(map[string]any); ok {
			candidates = append([]map[string]any{inner}, candidates...)
		}
	}
	if nested, ok := data["data"].(map[string]any); ok {
		if resp, ok := nested["Response"].(map[string]any); ok {
			if inner, ok := resp["Data"].(map[string]any); ok {
				candidates = append([]map[string]any{inner}, candidates...)
			}
		}
	}
	for _, c := range candidates {
		if arr, ok := c["Accounts"].([]any); ok {
			return arr
		}
		if arr, ok := c["accounts"].([]any); ok {
			return arr
		}
	}
	return nil
}

func extractCreditSegments(accounts []any) []CreditSegment {
	var out []CreditSegment
	for _, raw := range accounts {
		acct, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var items []map[string]any
		if details, ok := acct["SlicePeriodUsageDetails"].([]any); ok && len(details) > 0 {
			for _, d := range details {
				if dm, ok := d.(map[string]any); ok {
					merged := make(map[string]any, len(acct)+len(dm))
					for k, v := range acct {
						merged[k] = v
					}
					for k, v := range dm {
						merged[k] = v
					}
					items = append(items, merged)
				}
			}
		}
		if len(items) == 0 {
			items = []map[string]any{acct}
		}
		for _, item := range items {
			rem, ok := firstNumberField(item, creditRemainFields)
			if !ok || rem <= 0 {
				continue
			}
			tot, hasTot := firstNumberField(item, creditTotalFields)
			if !hasTot || tot < rem {
				tot = rem
			}
			seg := CreditSegment{
				Remaining:   round2(rem),
				Total:       round2(tot),
				ExpiresAt:   firstTimestampField(item, creditExpiryFields),
				Source:      firstNonEmpty(firstStringField(item, creditLabelFields), "Credits"),
				PackageCode: stringVal(item["PackageCode"]),
			}
			out = append(out, seg)
		}
	}
	return out
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func firstPresentNumberField(m map[string]any, keys []string) (val float64, valid bool, present bool) {
	for _, k := range keys {
		raw, exists := m[k]
		if !exists || raw == nil {
			continue
		}
		if s, ok := raw.(string); ok {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" {
				continue
			}
			n, err := strconv.ParseFloat(trimmed, 64)
			if err != nil || !isFiniteFloat(n) {
				return 0, false, true
			}
			return n, true, true
		}
		n, ok := floatVal(raw)
		if !ok || !isFiniteFloat(n) {
			return 0, false, true
		}
		return n, true, true
	}
	return 0, false, false
}

func firstNumberField(m map[string]any, keys []string) (float64, bool) {
	for _, k := range keys {
		raw, exists := m[k]
		if !exists || raw == nil {
			continue
		}
		if n, ok := floatVal(raw); ok && isFiniteFloat(n) {
			return n, true
		}
		if s, ok := raw.(string); ok {
			if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && isFiniteFloat(n) {
				return n, true
			}
		}
	}
	return 0, false
}

func firstStringField(m map[string]any, keys []string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(stringVal(m[k])); s != "" {
			return s
		}
	}
	return ""
}

func firstTimestampField(m map[string]any, keys []string) *int64 {
	for _, k := range keys {
		raw, exists := m[k]
		if !exists || raw == nil {
			continue
		}
		if n, ok := floatVal(raw); ok && n > 0 {
			ts := int64(n)
			if n >= 1e12 {
				ts = int64(n / 1000)
			}
			return &ts
		}
		if s, ok := raw.(string); ok {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if n, err := strconv.ParseFloat(s, 64); err == nil && n > 0 {
				ts := int64(n)
				if n >= 1e12 {
					ts = int64(n / 1000)
				}
				return &ts
			}
			if len(s) >= 19 {
				if t, err := time.Parse("2006-01-02 15:04:05", s[:19]); err == nil {
					ts := t.Unix()
					return &ts
				}
			}
		}
	}
	return nil
}

func intVal(v any) (int, bool) {
	if f, ok := floatVal(v); ok {
		return int(f), true
	}
	if s, ok := v.(string); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return n, true
		}
	}
	return 0, false
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
