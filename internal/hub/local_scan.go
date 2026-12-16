package hub

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxLocalConfigFileBytes int64 = 64 << 10

// LocalScanCandidate represents a single API credential discovered on the local host.
// Raw values stay strictly in Go memory and are never serialized back to clients.
type LocalScanCandidate struct {
	Provider  ProviderID
	Kind      string
	Value     string
	Name      string
	AccountID string
	Source    string
}

// LocalKeyScanner scans safe process environment variables and known developer CLI configs.
type LocalKeyScanner struct {
	lookupEnv func(string) (string, bool)
	homeDir   func() (string, error)
}

func NewLocalKeyScanner() *LocalKeyScanner {
	return &LocalKeyScanner{
		lookupEnv: os.LookupEnv,
		homeDir:   os.UserHomeDir,
	}
}

type envRule struct {
	envName  string
	provider ProviderID
	prefixes []string
	minLen   int
}

var localEnvRules = []envRule{
	{envName: "OPENROUTER_API_KEY", provider: "openrouter", prefixes: []string{"sk-or-v1-"}, minLen: 40},
	{envName: "CLOUDFLARE_API_TOKEN", provider: "cloudflare", prefixes: nil, minLen: 24},
	{envName: "NVIDIA_API_KEY", provider: "nvidia-nim", prefixes: []string{"nvapi-"}, minLen: 24},
	{envName: "NVAPI_KEY", provider: "nvidia-nim", prefixes: []string{"nvapi-"}, minLen: 24},
	{envName: "COMMAND_CODE_API_KEY", provider: "cmdcode", prefixes: []string{"cc_"}, minLen: 20},
	{envName: "CMDCODE_API_KEY", provider: "cmdcode", prefixes: []string{"cc_"}, minLen: 20},
	{envName: "CODEBUDDY_API_KEY", provider: "codebuddy", prefixes: []string{"ck_"}, minLen: 20},
}

func matchesAnyPrefix(val string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if strings.HasPrefix(val, p) {
			return true
		}
	}
	return false
}

// Scan inspects safe env vars and user-home CLI config files, returning deduplicated
// candidates along with the total number of sources checked.
func (s *LocalKeyScanner) Scan() ([]LocalScanCandidate, int) {
	lookup := os.LookupEnv
	if s != nil && s.lookupEnv != nil {
		lookup = s.lookupEnv
	}
	homeFn := os.UserHomeDir
	if s != nil && s.homeDir != nil {
		homeFn = s.homeDir
	}

	seenIdx := make(map[string]int)
	out := make([]LocalScanCandidate, 0, 8)
	sourcesChecked := 0

	add := func(c LocalScanCandidate, dedupToken string) {
		val := strings.TrimSpace(c.Value)
		if val == "" || strings.ContainsAny(val, "\r\n") {
			return
		}
		if !strings.HasPrefix(val, "{") && strings.ContainsAny(val, " \t") {
			return
		}
		keyVal := strings.TrimSpace(dedupToken)
		if keyVal == "" {
			keyVal = val
		}
		sum := sha256.Sum256([]byte(string(c.Provider) + "\x00" + keyVal))
		fp := hex.EncodeToString(sum[:])
		if idx, dup := seenIdx[fp]; dup {
			// Preserve richer AccountID metadata discovered in a later source.
			if out[idx].AccountID == "" && strings.TrimSpace(c.AccountID) != "" {
				out[idx].AccountID = strings.TrimSpace(c.AccountID)
			}
			return
		}
		seenIdx[fp] = len(out)
		c.Value = val
		c.AccountID = strings.TrimSpace(c.AccountID)
		if c.Kind == "" {
			c.Kind = "api_key"
		}
		out = append(out, c)
	}

	cfEnvAccountID := ""
	if rawAcc, ok := lookup("CLOUDFLARE_ACCOUNT_ID"); ok {
		cfEnvAccountID = strings.TrimSpace(rawAcc)
	}

	for _, rule := range localEnvRules {
		sourcesChecked++
		raw, ok := lookup(rule.envName)
		if !ok {
			continue
		}
		val := strings.TrimSpace(raw)
		if len(val) < rule.minLen || strings.ContainsAny(val, " \t\r\n") {
			continue
		}
		if !matchesAnyPrefix(val, rule.prefixes) {
			continue
		}
		cand := LocalScanCandidate{
			Provider: rule.provider,
			Kind:     "api_key",
			Value:    val,
			Name:     "env:" + rule.envName,
			Source:   "env:" + rule.envName,
		}
		if rule.provider == "cloudflare" && cfEnvAccountID != "" {
			cand.AccountID = cfEnvAccountID
		}
		add(cand, val)
	}

	home, err := homeFn()
	if err != nil || strings.TrimSpace(home) == "" {
		return out, sourcesChecked
	}

	// Safe developer CLI config: Wrangler default.toml (api_token / account_id)
	wranglerPaths := []string{
		filepath.Join(home, ".wrangler", "config", "default.toml"),
		filepath.Join(home, ".config", ".wrangler", "config", "default.toml"),
	}
	for _, p := range wranglerPaths {
		sourcesChecked++
		text, ok := readBoundedTextFile(p, maxLocalConfigFileBytes)
		if !ok {
			continue
		}
		kv := parseSimpleKeyValues(text)
		token := strings.TrimSpace(kv["api_token"])
		if len(token) >= 24 && !strings.ContainsAny(token, " \t\r\n") {
			accID := strings.TrimSpace(kv["account_id"])
			if accID == "" {
				accID = cfEnvAccountID
			}
			add(LocalScanCandidate{
				Provider:  "cloudflare",
				Kind:      "api_key",
				Value:     token,
				Name:      "wrangler-cli",
				AccountID: accID,
				Source:    "cli:wrangler",
			}, token)
		}
	}

	// Safe developer CLI config: Codex CLI (~/.codex/auth.json or $CODEX_HOME/auth.json)
	var codexDirs []string
	if codexHome, ok := lookup("CODEX_HOME"); ok && strings.TrimSpace(codexHome) != "" {
		codexDirs = append(codexDirs, strings.TrimSpace(codexHome))
	}
	codexDirs = append(codexDirs, filepath.Join(home, ".codex"))
	for _, p := range uniqueFilePaths(codexDirs, "auth.json") {
		sourcesChecked++
		text, ok := readBoundedTextFile(p, maxLocalConfigFileBytes)
		if !ok {
			continue
		}
		if compact, accessTok, accID, ok := parseCodexAuthJSON(text); ok {
			add(LocalScanCandidate{
				Provider:  "chatgpt",
				Kind:      "oauth",
				Value:     compact,
				Name:      "codex-cli",
				AccountID: accID,
				Source:    "cli:codex",
			}, accessTok)
		}
	}

	// Safe developer CLI config: CodeBuddy / WorkBuddy CLI (~/.codebuddy/.info, ~/.workbuddy/.info, auth.json)
	var codebuddyDirs []string
	if cbHome, ok := lookup("CODEBUDDY_HOME"); ok && strings.TrimSpace(cbHome) != "" {
		codebuddyDirs = append(codebuddyDirs, strings.TrimSpace(cbHome))
	}
	if wbHome, ok := lookup("WORKBUDDY_HOME"); ok && strings.TrimSpace(wbHome) != "" {
		codebuddyDirs = append(codebuddyDirs, strings.TrimSpace(wbHome))
	}
	codebuddyDirs = append(
		codebuddyDirs,
		filepath.Join(home, ".codebuddy"),
		filepath.Join(home, ".config", "codebuddy"),
		filepath.Join(home, ".workbuddy"),
		filepath.Join(home, ".config", "workbuddy"),
	)
	for _, p := range uniqueFilePaths(codebuddyDirs, ".info", "auth.json") {
		sourcesChecked++
		text, ok := readBoundedTextFile(p, maxLocalConfigFileBytes)
		if !ok {
			continue
		}
		if cand, dedupTok, ok := parseCodeBuddyAuthJSON(text); ok {
			add(cand, dedupTok)
		}
	}

	return out, sourcesChecked
}

func uniqueFilePaths(dirs []string, filenames ...string) []string {
	seen := make(map[string]struct{}, len(dirs)*len(filenames))
	out := make([]string, 0, len(dirs)*len(filenames))
	for _, d := range dirs {
		cleanDir := filepath.Clean(d)
		for _, name := range filenames {
			p := filepath.Join(cleanDir, name)
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func compactLocalJSON(raw string) (string, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if !strings.HasPrefix(trimmed, "{") {
		return "", false
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(trimmed)); err != nil {
		return "", false
	}
	return buf.String(), true
}

func parseCodexAuthJSON(raw string) (compact string, accessTok string, accountID string, ok bool) {
	compact, ok = compactLocalJSON(raw)
	if !ok {
		return "", "", "", false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(compact), &obj); err != nil {
		return "", "", "", false
	}
	target := obj
	if tokens, hasTokens := obj["tokens"].(map[string]any); hasTokens && tokens != nil {
		target = tokens
	}
	accessTok = firstNonEmptyStringField(target, "access_token", "accessToken", "token")
	if accessTok == "" {
		accessTok = firstNonEmptyStringField(obj, "access_token", "accessToken", "token")
	}
	if strings.Count(accessTok, ".") != 2 || len(accessTok) <= 30 || strings.ContainsAny(accessTok, " \t\r\n") {
		return "", "", "", false
	}
	accountID = firstNonEmptyStringField(target, "account_id", "chatgpt_account_id")
	if accountID == "" {
		accountID = firstNonEmptyStringField(obj, "account_id", "chatgpt_account_id")
	}
	return compact, accessTok, accountID, true
}

func parseCodeBuddyAuthJSON(raw string) (LocalScanCandidate, string, bool) {
	compact, ok := compactLocalJSON(raw)
	if !ok {
		return LocalScanCandidate{}, "", false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(compact), &obj); err != nil {
		return LocalScanCandidate{}, "", false
	}
	if _, hasEncrypted := obj["encrypted"]; hasEncrypted {
		return LocalScanCandidate{}, "", false
	}
	if apiKey := firstNonEmptyStringField(obj, "api_key", "apiKey"); strings.HasPrefix(apiKey, "ck_") && len(apiKey) >= 16 {
		return LocalScanCandidate{
			Provider: "codebuddy",
			Kind:     "api_key",
			Value:    apiKey,
			Name:     "codebuddy-cli",
			Source:   "cli:codebuddy",
		}, apiKey, true
	}

	authMap := obj
	if nested, hasAuth := obj["auth"].(map[string]any); hasAuth && nested != nil {
		authMap = nested
	}
	// Encrypted envelopes use non-string objects for token fields; skip safely.
	for _, field := range []string{"accessToken", "access_token", "bearer_token", "token"} {
		if val, exists := authMap[field]; exists && val != nil {
			if _, isStr := val.(string); !isStr {
				return LocalScanCandidate{}, "", false
			}
		}
	}
	tok := firstNonEmptyStringField(authMap, "accessToken", "access_token", "bearer_token", "token")
	if len(tok) < 16 || strings.ContainsAny(tok, " \t\r\n") {
		return LocalScanCandidate{}, "", false
	}
	return LocalScanCandidate{
		Provider: "codebuddy",
		Kind:     "oauth",
		Value:    compact,
		Name:     "codebuddy-cli",
		Source:   "cli:codebuddy",
	}, tok, true
}

func firstNonEmptyStringField(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if raw, exists := m[k]; exists {
			if s, ok := raw.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func readBoundedTextFile(path string, maxBytes int64) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func parseSimpleKeyValues(text string) map[string]string {
	out := make(map[string]string)
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		if key != "" && val != "" {
			out[key] = val
		}
	}
	return out
}
