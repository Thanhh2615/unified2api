package hub

import (
	"crypto/sha256"
	"encoding/hex"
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

	add := func(c LocalScanCandidate) {
		val := strings.TrimSpace(c.Value)
		if val == "" || strings.ContainsAny(val, " \t\r\n") {
			return
		}
		sum := sha256.Sum256([]byte(string(c.Provider) + "\x00" + val))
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
		add(cand)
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
			})
		}
	}

	return out, sourcesChecked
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
