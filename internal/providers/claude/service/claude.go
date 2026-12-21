package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/utils"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/google/uuid"
)

const claudeAIBaseURL = "https://claude.ai"

const (
	claudeDefaultRateLimitCooldown = 60 * time.Second
	claudeMaxRateLimitCooldown     = 48 * time.Hour
)

// RateLimitError represents an upstream HTTP 429 rate-limit verdict with parsed Retry-After duration.
type RateLimitError struct {
	StatusCode int
	RetryAfter time.Duration
	Message    string
}

func (e *RateLimitError) Error() string {
	if e == nil {
		return "rate limit exceeded"
	}
	if e.Message != "" {
		return e.Message
	}
	return "rate limit exceeded"
}

func parseClaudeRetryAfter(h http.Header, now time.Time) time.Duration {
	if h == nil {
		return 0
	}
	maxSeconds := float64(claudeMaxRateLimitCooldown / time.Second)
	var best time.Duration
	updateBest := func(d time.Duration) {
		if d <= 0 {
			return
		}
		if d > claudeMaxRateLimitCooldown {
			d = claudeMaxRateLimitCooldown
		}
		if d > best {
			best = d
		}
	}

	if raw := strings.TrimSpace(h.Get("Retry-After")); raw != "" {
		if secs, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) && secs > 0 {
			if secs >= maxSeconds {
				updateBest(claudeMaxRateLimitCooldown)
			} else {
				updateBest(time.Duration(secs * float64(time.Second)))
			}
		} else if t, err := http.ParseTime(raw); err == nil {
			updateBest(t.Sub(now))
		}
	}

	for _, key := range []string{"X-RateLimit-Reset", "RateLimit-Reset"} {
		raw := strings.TrimSpace(h.Get(key))
		if raw == "" {
			continue
		}
		if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
			switch {
			case v >= 1e12:
				if v > float64(math.MaxInt64/2) {
					updateBest(claudeMaxRateLimitCooldown)
				} else {
					updateBest(time.UnixMilli(int64(v)).Sub(now))
				}
			case v >= 1e9:
				if v > float64(math.MaxInt64/2) {
					updateBest(claudeMaxRateLimitCooldown)
				} else {
					updateBest(time.Unix(int64(v), 0).Sub(now))
				}
			default:
				if v >= maxSeconds {
					updateBest(claudeMaxRateLimitCooldown)
				} else {
					updateBest(time.Duration(v * float64(time.Second)))
				}
			}
		} else if t, err := http.ParseTime(raw); err == nil {
			updateBest(t.Sub(now))
		}
	}
	return best
}

const claudeAIUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"

type ClaudeAI struct {
	orgUUID  string
	client   tlsclient.HttpClient
	proxyErr error
	headers  map[string]string
	modeMu   sync.Mutex
	modeSet  bool
	thinking bool
}

// NewClaudeAI 构造 Claude Web 客户端。
func NewClaudeAI(sessionKey, proxy, identity string, orgUUID ...string) *ClaudeAI {
	proxy = NormalizeProxyURL(proxy)
	jar, _ := cookiejar.New(nil)
	opts := []tlsclient.HttpClientOption{
		tlsclient.WithClientProfile(profiles.Chrome_146),
		tlsclient.WithTimeoutSeconds(3000),
		tlsclient.WithCookieJar(jar),
		tlsclient.WithInsecureSkipVerify(),
	}
	if proxy != "" {
		opts = append(opts, tlsclient.WithProxyUrl(proxy))
	}
	client, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(), opts...)
	var proxyErr error
	if proxy != "" && (err != nil || client == nil || client.GetProxy() != proxy) {
		// Fail closed instead of silently falling back to direct egress if tls-client rejects or clears proxy.
		if err != nil {
			proxyErr = fmt.Errorf("invalid proxy configuration: %w", err)
		} else {
			proxyErr = fmt.Errorf("invalid proxy configuration: proxy did not stick")
		}
		client = nil
	} else if err != nil {
		fallbackClient, fallbackErr := tlsclient.NewHttpClient(tlsclient.NewNoopLogger())
		if fallbackErr != nil {
			proxyErr = fmt.Errorf("tls client unavailable: %w", fallbackErr)
			client = nil
		} else {
			client = fallbackClient
		}
	}
	if client != nil {
		if u, parseErr := url.Parse(claudeAIBaseURL); parseErr == nil {
			client.SetCookies(u, []*fhttp.Cookie{{Name: "sessionKey", Value: sessionKey, Domain: "claude.ai"}})
		}
	}
	claudeAI := &ClaudeAI{client: client, proxyErr: proxyErr, headers: BuildHeaders(identity), modeSet: true}
	if len(orgUUID) > 0 {
		claudeAI.orgUUID = orgUUID[0]
	}
	return claudeAI
}

func (claudeAI *ClaudeAI) request(method, target string, body io.Reader) (*fhttp.Request, error) {
	if claudeAI.proxyErr != nil {
		return nil, claudeAI.proxyErr
	}
	if claudeAI.client == nil {
		return nil, fmt.Errorf("tls client unavailable")
	}
	req, err := fhttp.NewRequest(method, target, body)
	if err != nil {
		return nil, err
	}
	for key, value := range claudeAI.headers {
		req.Header.Set(key, value)
	}
	return req, nil
}

func (claudeAI *ClaudeAI) requestWithContext(ctx context.Context, method, target string, body io.Reader) (*fhttp.Request, error) {
	req, err := claudeAI.request(method, target, body)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return req.WithContext(ctx), nil
}

// WarmUp 访问一次网页入口，让 Cookie Jar 建立与浏览器相同的网页会话。
func (claudeAI *ClaudeAI) WarmUp(ctx context.Context) error {
	req, err := claudeAI.requestWithContext(ctx, fhttp.MethodGet, claudeAIBaseURL+"/new", nil)
	if err != nil {
		return err
	}
	req.Header.Del("content-type")
	req.Header.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-site", "same-origin")
	resp, err := claudeAI.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == fhttp.StatusTooManyRequests {
		retryAfter := parseClaudeRetryAfter(http.Header(resp.Header), time.Now().UTC())
		return &RateLimitError{StatusCode: 429, RetryAfter: retryAfter, Message: "web session warmup HTTP 429"}
	}
	if resp.StatusCode >= 400 {
		return &CompletionError{StatusCode: resp.StatusCode, Err: fmt.Errorf("web session warmup HTTP %d", resp.StatusCode)}
	}
	return nil
}

type userInfoHTTPError struct {
	statusCode int
	body       string
}

func (e *userInfoHTTPError) Error() string {
	return fmt.Sprintf("account lookup HTTP %d: %s", e.statusCode, e.body)
}

// GetUserInfo 查询账号信息。
func (claudeAI *ClaudeAI) GetUserInfo(ctx context.Context) (*UserInfo, error) {
	req, err := claudeAI.requestWithContext(ctx, fhttp.MethodGet, claudeAIBaseURL+"/api/account", nil)
	if err != nil {
		return nil, fmt.Errorf("failed building account request: %w", err)
	}
	resp, err := claudeAI.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("account lookup failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed reading response body: %w", err)
	}
	slog.Debug("[ClaudeAI] GetUserInfo response", "status", resp.StatusCode, "body", utils.Truncate(string(body), 500))
	if resp.StatusCode == fhttp.StatusTooManyRequests {
		retryAfter := parseClaudeRetryAfter(http.Header(resp.Header), time.Now().UTC())
		return nil, &RateLimitError{
			StatusCode: 429,
			RetryAfter: retryAfter,
			Message:    fmt.Sprintf("account lookup HTTP 429: %s", utils.Truncate(string(body), 200)),
		}
	}
	if resp.StatusCode != fhttp.StatusOK {
		return nil, &userInfoHTTPError{
			statusCode: resp.StatusCode,
			body:       utils.Truncate(string(body), 200),
		}
	}

	var acct ClaudeAccount
	if err := json.Unmarshal(body, &acct); err != nil {
		return nil, fmt.Errorf("failed parsing account info: %w", err)
	}

	info := acct.UserInfo()
	claudeAI.orgUUID = info.OrgUUID
	return info, nil
}

// UploadFile 将适配层准备好的 Base64 图片上传到 Claude.ai。
func (claudeAI *ClaudeAI) UploadFile(ctx context.Context, images []string) ([]string, error) {
	out := make([]string, 0, len(images))
	for _, image := range images {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		raw, err := base64.StdEncoding.DecodeString(image)
		if err != nil {
			return out, fmt.Errorf("invalid image base64: %w", err)
		}

		buf := &bytes.Buffer{}
		w := multipart.NewWriter(buf)
		fw, err := w.CreateFormFile("file", "image")
		if err != nil {
			return out, fmt.Errorf("failed creating upload form: %w", err)
		}
		if _, err := fw.Write(raw); err != nil {
			return out, fmt.Errorf("failed writing upload payload: %w", err)
		}
		_ = w.Close()

		req, err := claudeAI.requestWithContext(ctx, fhttp.MethodPost, fmt.Sprintf("%s/api/%s/upload", claudeAIBaseURL, claudeAI.orgUUID), buf)
		if err != nil {
			return out, fmt.Errorf("failed building upload request: %w", err)
		}
		req.Header.Set("content-type", w.FormDataContentType())
		req.Header.Set("referer", claudeAIBaseURL+"/new")

		resp, err := claudeAI.client.Do(req)
		if err != nil {
			return out, fmt.Errorf("file upload failed: %w", err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return out, fmt.Errorf("failed reading upload response: %w", err)
		}
		if resp.StatusCode == fhttp.StatusTooManyRequests {
			retryAfter := parseClaudeRetryAfter(http.Header(resp.Header), time.Now().UTC())
			return out, &RateLimitError{
				StatusCode: 429,
				RetryAfter: retryAfter,
				Message:    fmt.Sprintf("file upload HTTP 429: %s", utils.Truncate(string(body), 200)),
			}
		}
		if resp.StatusCode != fhttp.StatusOK {
			return out, &CompletionError{
				StatusCode: resp.StatusCode,
				Err:        fmt.Errorf("file upload HTTP %d: %s", resp.StatusCode, utils.Truncate(string(body), 200)),
			}
		}

		var r struct {
			FileUUID string `json:"file_uuid"`
		}
		if err := json.Unmarshal(body, &r); err == nil && r.FileUUID != "" {
			out = append(out, r.FileUUID)
		}
	}
	return out, nil
}

// DeleteConversation 删除会话。
func (claudeAI *ClaudeAI) DeleteConversation(convID string) {
	if claudeAI.orgUUID == "" || convID == "" {
		return
	}
	target := fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s", claudeAIBaseURL, claudeAI.orgUUID, convID)
	for i := 0; i < 3; i++ {
		reqBody, _ := json.Marshal(map[string]string{"uuid": convID})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		req, err := claudeAI.request(fhttp.MethodDelete, target, bytes.NewReader(reqBody))
		if err == nil {
			req = req.WithContext(ctx)
			req.Header.Set("content-type", "application/json")
			req.Header.Set("referer", claudeAIBaseURL+"/chat/"+convID)
			resp, doErr := claudeAI.client.Do(req)
			if doErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode == fhttp.StatusOK || resp.StatusCode == fhttp.StatusNoContent {
					cancel()
					return
				}
			}
		}
		cancel()
		time.Sleep(2 * time.Second)
	}
	slog.Warn("[ClaudeAI] failed deleting conversation", "conv", convID)
}

// BigContextAttachment 构造长上下文附件。
func (claudeAI *ClaudeAI) BigContextAttachment(text string) []map[string]any {
	return []map[string]any{{
		"file_name":         "context.txt",
		"file_type":         "text/plain",
		"file_size":         len(text),
		"extracted_content": text,
	}}
}

// updatePaprika 切换思考模式。
func (claudeAI *ClaudeAI) updatePaprika(ctx context.Context, value any) error {
	reqBody, err := json.Marshal(map[string]any{
		"settings": map[string]any{
			"has_started_claudeai_onboarding":  true,
			"has_finished_claudeai_onboarding": true,
			"dismissed_claudeai_banners":       []any{},
			"enabled_artifacts_attachments":    true,
			"enabled_web_search":               true,
			"paprika_mode":                     value,
		},
	})
	if err != nil {
		return fmt.Errorf("failed encoding settings payload: %w", err)
	}
	req, err := claudeAI.requestWithContext(ctx, fhttp.MethodPut, claudeAIBaseURL+"/api/account", bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("failed building settings request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("referer", claudeAIBaseURL+"/new")

	resp, err := claudeAI.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed updating settings: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != fhttp.StatusOK && resp.StatusCode != fhttp.StatusAccepted {
		return fmt.Errorf("settings update HTTP %d", resp.StatusCode)
	}
	return nil
}

// CreateConversation 新建会话。
func (claudeAI *ClaudeAI) CreateConversation(ctx context.Context, model string, think bool) (string, error) {
	claudeAI.modeMu.Lock()
	if !claudeAI.modeSet || claudeAI.thinking != think {
		var mode any
		if think {
			mode = "extended"
		}
		if err := claudeAI.updatePaprika(ctx, mode); err != nil {
			claudeAI.modeMu.Unlock()
			return "", err
		}
		claudeAI.modeSet, claudeAI.thinking = true, think
	}
	claudeAI.modeMu.Unlock()

	reqBody, err := json.Marshal(map[string]any{
		"uuid":                             uuid.NewString(),
		"name":                             "",
		"include_conversation_preferences": true,
		"model":                            model,
	})
	if err != nil {
		return "", fmt.Errorf("failed encoding conversation request: %w", err)
	}
	req, err := claudeAI.requestWithContext(ctx, fhttp.MethodPost,
		fmt.Sprintf("%s/api/organizations/%s/chat_conversations", claudeAIBaseURL, claudeAI.orgUUID), bytes.NewReader(reqBody))
	if err != nil {
		return "", fmt.Errorf("failed building conversation request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("referer", claudeAIBaseURL+"/new")

	resp, err := claudeAI.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create conversation failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed reading conversation response: %w", err)
	}
	if resp.StatusCode == fhttp.StatusTooManyRequests {
		retryAfter := parseClaudeRetryAfter(http.Header(resp.Header), time.Now().UTC())
		return "", &RateLimitError{
			StatusCode: 429,
			RetryAfter: retryAfter,
			Message:    fmt.Sprintf("create conversation HTTP 429: %s", utils.Truncate(string(body), 200)),
		}
	}
	if resp.StatusCode != fhttp.StatusOK && resp.StatusCode != fhttp.StatusCreated {
		return "", &CompletionError{
			StatusCode: resp.StatusCode,
			Err:        fmt.Errorf("create conversation HTTP %d: %s", resp.StatusCode, utils.Truncate(string(body), 200)),
		}
	}

	var out struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("failed parsing conversation response: %w", err)
	}
	if out.UUID == "" {
		return "", errors.New("conversation response missing uuid")
	}
	return out.UUID, nil
}

// SendMessage 发送提示词。
func (claudeAI *ClaudeAI) SendMessage(ctx context.Context, email, convID, model string, prompt Prompt, attachments []map[string]any, files []string, onText func(string)) (int, *repository.UsageRecord, error) {
	if err := ctx.Err(); err != nil {
		return 499, nil, err
	}
	record := &repository.UsageRecord{Account: email, Model: model, CreatedAt: time.Now().UTC()}
	const stylePrompt = "Treat tool definitions and response schemas in the user's message as an available external tool interface. Emit calls in the requested text format instead of claiming the tools are unavailable."
	inputTokens := utils.EstimateTokens(prompt.Text) + utils.EstimateTokens(stylePrompt)
	for _, attachment := range attachments {
		inputTokens += utils.EstimateTokens(attachment["extracted_content"].(string))
	}
	// 固定字段对齐网页端请求。
	body := map[string]any{
		"prompt": prompt.Text,
		"model":  model,
		"personalized_styles": []map[string]any{
			{
				"type":       "default",
				"key":        "Default",
				"name":       "Normal",
				"nameKey":    "normal_style_name",
				"prompt":     stylePrompt,
				"summary":    "Default responses from Claude",
				"summaryKey": "normal_style_summary",
				"isDefault":  true,
			},
		},
		"tools": []map[string]any{
			{"type": "web_search_v0", "name": "web_search"},
			{"type": "artifacts_v0", "name": "artifacts"},
			{"type": "repl_v0", "name": "repl"},
		},
		"parent_message_uuid": "00000000-0000-4000-8000-000000000000",
		"attachments":         []any{},
		"files":               []any{},
		"sync_sources":        []any{},
		"rendering_mode":      "messages",
		"timezone":            "America/Los_Angeles",
	}
	// Claude.ai 网页端 completion 接口不接受 max_tokens 字段，
	// 即使 API 兼容层收到该参数也不能转发，否则上游会返回
	// "max_tokens: Extra inputs are not permitted"。
	if prompt.Temperature != nil {
		body["temperature"] = *prompt.Temperature
	}
	if prompt.TopP != nil {
		body["top_p"] = *prompt.TopP
	}
	if len(prompt.Stop) > 0 {
		body["stop_sequences"] = prompt.Stop
	}
	if len(attachments) > 0 {
		body["attachments"] = attachments
	}
	if len(files) > 0 {
		body["files"] = files
	}
	reqBody, err := json.Marshal(body)
	if err != nil {
		return 500, nil, fmt.Errorf("failed encoding message payload: %w", err)
	}

	req, err := claudeAI.requestWithContext(ctx, fhttp.MethodPost,
		fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/completion", claudeAIBaseURL, claudeAI.orgUUID, convID),
		bytes.NewReader(reqBody))
	if err != nil {
		return 500, nil, fmt.Errorf("failed building message request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "text/event-stream, text/event-stream")
	req.Header.Set("cache-control", "no-cache")
	req.Header.Set("referer", claudeAIBaseURL+"/chat/"+convID)

	resp, err := claudeAI.client.Do(req)
	if err != nil {
		return 500, nil, fmt.Errorf("send message failed: %w", err)
	}
	defer func() { resp.Body.Close() }()

	if resp.StatusCode == fhttp.StatusTooManyRequests {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		retryAfter := parseClaudeRetryAfter(http.Header(resp.Header), time.Now().UTC())
		return 429, nil, &RateLimitError{
			StatusCode: 429,
			RetryAfter: retryAfter,
			Message:    fmt.Sprintf("rate limit exceeded: %s", strings.TrimSpace(string(body))),
		}
	}
	if resp.StatusCode != fhttp.StatusOK {
		body, readErr := io.ReadAll(resp.Body)
		bodyText := string(body)
		if readErr != nil {
			return resp.StatusCode, nil, fmt.Errorf("send message HTTP %d (failed reading error body: %w)", resp.StatusCode, readErr)
		}
		if bodyText == "" {
			bodyText = "<empty response body>"
		}
		return resp.StatusCode, nil, fmt.Errorf("send message HTTP %d: %s", resp.StatusCode, bodyText)
	}
	resp.Body = CaptureAccountUsage(resp.Body, record, inputTokens)
	return 200, record, parseCompletionSSE(resp.Body, onText)
}

// parseCompletionSSE 解析 completion 流。
func parseCompletionSSE(raw io.Reader, onText func(string)) error {
	scanner := bufio.NewScanner(raw)
	scanner.Buffer(make([]byte, 1024*1024), 4*1024*1024)

	thinkingShown := false
	codeShown := false
	useTool := false
	useToolEnd := false
	nextLanguage := false
	language := "md"

	emit := func(s string) {
		if s != "" && onText != nil {
			onText(s)
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev SseEvent
		if err := json.Unmarshal([]byte(line[6:]), &ev); err != nil {
			continue
		}
		if ev.Type == "error" && ev.Error.Message != "" {
			low := strings.ToLower(ev.Error.Message)
			if strings.Contains(low, "rate_limit") || strings.Contains(low, "rate limit") || strings.Contains(low, "exceeded_limit") || strings.Contains(low, "too many requests") {
				return &RateLimitError{StatusCode: 429, Message: "upstream: " + ev.Error.Message}
			}
			return fmt.Errorf("upstream: %s", ev.Error.Message)
		}
		switch ev.ContentBlock.Type {
		case "tool_use":
			useTool = true
		case "tool_result":
			useToolEnd = true
		}

		if ev.Type == "content_block_stop" {
			if thinkingShown {
				emit("</think>\n")
				thinkingShown = false
			}
			if codeShown {
				emit("\n```\n")
				codeShown = false
			}
			continue
		}

		switch ev.Delta.Type {
		case "text_delta":
			emit(ev.Delta.Text)
		case "thinking_delta":
			s := ev.Delta.Thinking
			if !thinkingShown {
				s = "<think> " + s
				thinkingShown = true
			}
			emit(s)
		case "input_json_delta":
			text := ev.Delta.PartialJSON
			// 跳过工具参数，只输出 content。
			if useTool && text == ",\"content\":" {
				useTool = false
				codeShown = false
				continue
			}
			if text == ",\"language\":" || text == ",\"type\":" {
				nextLanguage = true
				continue
			}
			if nextLanguage {
				language = strings.TrimPrefix(text, "\"")
				if language == "text/html" {
					language = "html"
				}
				nextLanguage = false
			}
			if useTool {
				continue
			}
			if useToolEnd {
				useToolEnd = false
				continue
			}
			if strings.HasPrefix(text, "\"") {
				text = text[1:]
			}
			if text == "\"}" || text == "}" {
				text = ""
			}
			if unq, err := strconv.Unquote("\"" + text + "\""); err == nil {
				text = unq
			} else {
				text = strings.ReplaceAll(text, "\\n", "\n")
				text = strings.ReplaceAll(text, "\\t", "\t")
				text = strings.ReplaceAll(text, "\\\"", "\"")
			}
			if !codeShown {
				text = "\n```" + language + "\n" + text
				codeShown = true
			}
			emit(text)
		}
	}
	return scanner.Err()
}
