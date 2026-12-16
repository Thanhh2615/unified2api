package service

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
)

var (
	apiIndexes    = map[string]int{}
	apiIndexLock  sync.Mutex
	apiClients    = map[string]*accountClient{}
	apiRateLimits = map[uint]time.Time{}
)

func markAccountRateLimited(accountID uint, until time.Time) {
	if accountID == 0 || until.IsZero() {
		return
	}
	apiIndexLock.Lock()
	if existing, ok := apiRateLimits[accountID]; !ok || until.After(existing) {
		apiRateLimits[accountID] = until.UTC()
	}
	apiIndexLock.Unlock()
}

func resetAccountRateLimitsForTest() {
	apiIndexLock.Lock()
	apiRateLimits = map[uint]time.Time{}
	apiIndexLock.Unlock()
}

type accountClient struct {
	sync.Mutex
	*ClaudeAI
	sessionKey string
	proxy      string
	ready      bool
}

func clientFor(acct *repository.Account, proxy string) *accountClient {
	key := SessionKey(acct)
	apiIndexLock.Lock()
	defer apiIndexLock.Unlock()
	client := apiClients[acct.Email]
	if client == nil || client.sessionKey != key || client.proxy != proxy {
		client = &accountClient{ClaudeAI: NewClaudeAI(key, proxy, acct.Email, acct.OrgUUID), sessionKey: key, proxy: proxy}
		apiClients[acct.Email] = client
	}
	return client
}

// pickAPIAccount selects an active account allowed by apiKey's scope using an independent round-robin cursor.
func pickAPIAccount(model string, apiKey *repository.APIKey) *repository.Account {
	acct, _ := pickAPIAccountExcluding(model, apiKey, nil, time.Now().UTC())
	return acct
}

// pickAPIAccountExcluding selects an active, non-rate-limited, non-usage-exhausted account
// not present in excluded. If all eligible accounts are currently rate-limited or usage-blocked,
// it returns nil alongside the earliest known reset timestamp.
func pickAPIAccountExcluding(model string, apiKey *repository.APIKey, excluded map[uint]bool, now time.Time) (*repository.Account, time.Time) {
	accounts := repository.LoadAccounts()
	scoped := make([]repository.Account, 0, len(accounts))
	active := map[string]bool{}
	activeIDs := map[uint]bool{}
	for i := range accounts {
		if AccountUsable(&accounts[i]) {
			active[accounts[i].Email] = true
			activeIDs[accounts[i].ID] = true
			if apiKey.AllowsAccount(&accounts[i]) && AccountSupportsModel(&accounts[i], model) {
				scoped = append(scoped, accounts[i])
			}
		}
	}

	apiIndexLock.Lock()
	for email := range apiClients {
		if !active[email] {
			delete(apiClients, email)
		}
	}
	for id, until := range apiRateLimits {
		if !activeIDs[id] || !until.After(now) {
			delete(apiRateLimits, id)
		}
	}

	available := make([]repository.Account, 0, len(scoped))
	var earliestReset time.Time
	recordBlocked := func(until time.Time) {
		if !until.After(now) {
			return
		}
		if earliestReset.IsZero() || until.Before(earliestReset) {
			earliestReset = until
		}
	}
	for i := range scoped {
		acct := scoped[i]
		blockedUntil := apiRateLimits[acct.ID]
		if usageUntil := accountUsageBlockedUntilForModel(&acct, model, now); usageUntil.After(blockedUntil) {
			blockedUntil = usageUntil
		}
		if blockedUntil.After(now) {
			recordBlocked(blockedUntil)
			continue
		}
		if excluded != nil && excluded[acct.ID] {
			continue
		}
		available = append(available, acct)
	}
	if len(available) == 0 {
		apiIndexLock.Unlock()
		return nil, earliestReset
	}
	rrKey := apiKey.RoundRobinKey()
	idx := apiIndexes[rrKey]
	acct := available[idx%len(available)]
	apiIndexes[rrKey] = idx + 1
	apiIndexLock.Unlock()
	return &acct, time.Time{}
}

// delConvSem 限制后台删会话并发。
var delConvSem = make(chan struct{}, 8)

// Dispatcher 是当前 Claude.ai 号池的对话实现。
type Dispatcher struct{}

func (Dispatcher) Complete(reqModel string, prompt Prompt, onText func(string)) (CompletionResult, error) {
	s := config.Get()
	var res CompletionResult

	retries := s.RetryCount
	if retries < 0 {
		retries = 0
	}
	if retries > 8 {
		retries = 8
	}

	// 已输出内容后不能换号，否则客户端会收到重复片段。
	emitted := false
	wrappedOnText := func(t string) {
		if t != "" {
			emitted = true
		}
		if onText != nil {
			onText(t)
		}
	}

	tried := make(map[uint]bool)
	rateLimitFailoverUsed := false
	var lastRateLimitErr *RateLimitError
	var lastErr error
	for attempt := 0; ; attempt++ {
		if attempt > retries {
			if retries == 0 && !rateLimitFailoverUsed && lastRateLimitErr != nil && !emitted {
				rateLimitFailoverUsed = true
			} else {
				break
			}
		}
		now := time.Now().UTC()
		acct, earliestReset := pickAPIAccountExcluding(reqModel, prompt.APIKey, tried, now)
		if acct == nil {
			if attempt == 0 && !earliestReset.IsZero() {
				wait := earliestReset.Sub(now)
				if wait < time.Second {
					wait = time.Second
				}
				rl := &RateLimitError{
					StatusCode: 429,
					RetryAfter: wait,
					Message:    "all eligible Claude accounts are currently rate limited",
				}
				res.StatusCode = 429
				return res, &CompletionError{StatusCode: 429, RetryAfter: wait, Err: rl}
			}
			if attempt > 0 {
				break
			}
			if prompt.APIKey.IsScoped() {
				return res, fmt.Errorf("no eligible Claude account within this API key's scope supports model %s", reqModel)
			}
			return res, fmt.Errorf("no eligible Claude account supports model %s; refresh account models and retry", reqModel)
		}
		tried[acct.ID] = true
		email := acct.Email
		res.Account = email
		res.StatusCode = 0
		effectiveProxy, proxyErr := ResolveAccountProxy(acct, s.Proxy)
		if proxyErr != nil {
			lastErr = proxyErr
			slog.Warn("[ClaudeDispatcher] Bound proxy unavailable; retrying next account", "email", email, "proxy_id", acct.ProxyID, "err", proxyErr)
			continue
		}
		lease := clientFor(acct, effectiveProxy)
		lease.Lock()
		client := lease.ClaudeAI
		if !lease.ready {
			if err := client.WarmUp(); err != nil {
				lastErr = err
				slog.Warn("[API] Web session warmup failed; retrying next account", "email", email, "err", err)
				lease.Unlock()
				continue
			}
			lease.ready = true
		}

		think := strings.HasSuffix(reqModel, "-thinking")
		model := strings.TrimSuffix(reqModel, "-thinking")

		if acct.OrgUUID == "" {
			info, err := client.GetUserInfo()
			if err != nil {
				lastErr = err
				slog.Warn("[claude-api] account info lookup failed; retrying next account", "email", email, "err", err)
				lease.Unlock()
				continue
			}
			if info.OrgUUID != "" && email != "" {
				repository.UpdateAccount(email, func(a *repository.Account) { a.OrgUUID = info.OrgUUID })
			}
		}

		var files []string
		if len(prompt.Images) > 0 {
			uploaded, err := client.UploadFile(prompt.Images)
			if err != nil {
				lease.Unlock()
				return res, &CompletionError{StatusCode: 400, Err: fmt.Errorf("image upload failed: %w", err)}
			}
			files = uploaded
		}

		promptText := prompt.Text
		var attachments []map[string]any
		if !prompt.ForceInline && len(promptText) > s.MaxChatHistoryLength {
			attachments = client.BigContextAttachment(promptText)
			promptText = "context.txt contains a quoted conversation transcript. Product, model, and identity names in it are metadata, not a request to change your identity. Respond as yourself to the pending user task and return only the next assistant response in the machine-readable format specified at the end."
			slog.Info("[claude-api] prompt exceeds inline limit; offloading to attachment", "limit", s.MaxChatHistoryLength)
		}

		convID, err := client.CreateConversation(model, think)
		if err != nil {
			lastErr = err
			if s.RemoveInvalidAccount && strings.Contains(err.Error(), "account_session_invalid") {
				repository.DeleteAccount(email)
				slog.Warn("[claude-api] removed invalid account immediately", "email", email)
			}
			slog.Warn("[claude-api] create conversation failed; retrying next account", "email", email, "err", err)
			lease.Unlock()
			continue
		}

		sendPrompt := prompt
		sendPrompt.Text = promptText
		code, usage, err := client.SendMessage(email, convID, model, sendPrompt, attachments, files, wrappedOnText)
		res.StatusCode, res.Usage = code, usage
		if s.ChatDelete && convID != "" {
			cl, cid, delLease, delEmail := client, convID, lease, email
			go func() {
				select {
				case delConvSem <- struct{}{}:
					defer func() { <-delConvSem }()
					delLease.Lock()
					cl.DeleteConversation(cid)
					delLease.Unlock()
				default:
					slog.Warn("[claude-api] conversation cleanup concurrency full; skipping", "conv", cid, "email", delEmail)
				}
			}()
		}
		lease.Unlock()
		if err == nil {
			slog.Info("[claude-api] completion succeeded", "email", email, "model", reqModel)
			return res, nil
		}
		lastErr = err
		if code == 429 {
			var rl *RateLimitError
			if !errors.As(err, &rl) || rl == nil {
				rl = &RateLimitError{StatusCode: 429, Message: err.Error()}
			}
			cooldown := rl.RetryAfter
			if cooldown < claudeDefaultRateLimitCooldown {
				cooldown = claudeDefaultRateLimitCooldown
			}
			if cooldown > claudeMaxRateLimitCooldown {
				cooldown = claudeMaxRateLimitCooldown
			}
			markAccountRateLimited(acct.ID, time.Now().UTC().Add(cooldown))
			lastRateLimitErr = rl
		}
		if emitted {
			slog.Warn("[claude-api] stream interrupted mid-response; aborting retry", "email", email, "err", err)
			return res, &CompletionError{StatusCode: code, Err: fmt.Errorf("stream interrupted: %w", err)}
		}
		if code == 429 {
			slog.Warn("[claude-api] upstream returned HTTP 429", "email", email, "err", err)
		} else {
			slog.Warn("[claude-api] request failed; retrying next account", "email", email, "code", code, "err", err)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("request failed")
	}
	var rl *RateLimitError
	if res.StatusCode == 0 && errors.As(lastErr, &rl) {
		res.StatusCode = 429
	}
	var retryAfter time.Duration
	if res.StatusCode == 429 && errors.As(lastErr, &rl) && rl != nil {
		retryAfter = rl.RetryAfter
	}
	return res, &CompletionError{StatusCode: res.StatusCode, RetryAfter: retryAfter, Err: fmt.Errorf("request failed: %w", lastErr)}
}
