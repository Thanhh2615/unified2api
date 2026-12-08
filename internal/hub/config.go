package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"unified2api/internal/fsutil"
	"unified2api/internal/security"
)

type MirrorConfig struct {
	Enabled          bool   `json:"enabled"`
	Listen           string `json:"listen"`
	LegacyAPIEnabled bool   `json:"legacy_api_enabled"`
}

type ProviderEntry struct {
	Enabled bool            `json:"enabled"`
	Mirror  *MirrorConfig   `json:"mirror,omitempty"`
	Config  json.RawMessage `json:"config"`
}

type RoutingRule struct {
	Match     string       `json:"match"`
	Providers []ProviderID `json:"providers"`
}

type RoutingConfig struct {
	DefaultProvider      ProviderID    `json:"default_provider"`
	Priority             []ProviderID  `json:"priority"`
	Rules                []RoutingRule `json:"rules"`
	CrossFailover        bool          `json:"cross_failover"`
	ExposePrefixedModels bool          `json:"expose_prefixed_models"`
}

type ProviderKeyScope struct {
	Mode     string   `json:"mode"`
	Accounts []string `json:"accounts,omitempty"`
	Plans    []string `json:"plans,omitempty"`
}

type APIKeyRecord struct {
	ID             string                        `json:"id"`
	Name           string                        `json:"name"`
	Key            string                        `json:"key"`
	Scopes         []string                      `json:"scopes"`
	ProviderScopes map[ProviderID]ProviderKeyScope `json:"provider_scopes,omitempty"`
	Enabled        bool                          `json:"enabled"`
	CreatedAt      string                        `json:"created_at"`
}

type AuthConfig struct {
	Username          string `json:"username"`
	Password          string `json:"password,omitempty"`
	PasswordHash      string `json:"password_hash,omitempty"`
	SessionTTLMinutes int    `json:"session_ttl_minutes"`
}

type HubConfig struct {
	GatewayListen string         `json:"gateway_listen"`
	WebUIListen   string         `json:"webui_listen"`
	WebUIEnabled  bool           `json:"webui_enabled"`
	DataDir       string         `json:"data_dir"`
	Routing       RoutingConfig  `json:"routing"`
	Auth          AuthConfig     `json:"auth"`
	APIKeys       []APIKeyRecord `json:"api_keys"`
}

type RootConfig struct {
	Version   int                          `json:"version"`
	Hub       HubConfig                    `json:"hub"`
	Providers map[ProviderID]ProviderEntry `json:"providers"`
}

type ConfigStore struct {
	mu       sync.Mutex
	path     string
	current  RootConfig
	redactor *security.Redactor
	extra    []string
}

func NewConfigStore(path string, redactor *security.Redactor) (*ConfigStore, error) {
	s := &ConfigStore{path: path, redactor: redactor}
	if _, err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// SaveInitialConfig seeds an absent file. The caller must own initialization
// of the path and use a single ConfigStore for subsequent writes.
func SaveInitialConfig(path string, cfg RootConfig, redactor *security.Redactor) (*ConfigStore, error) {
	s := &ConfigStore{path: path, redactor: redactor}
	if _, err := os.Lstat(path); err == nil {
		return nil, os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := s.publish(cloneRoot(cfg), true); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *ConfigStore) Path() string { return s.path }

func (s *ConfigStore) DataDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.current.Hub.DataDir
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(filepath.Dir(s.path), dir)
}

func (s *ConfigStore) Snapshot() RootConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneRoot(s.current)
}

func (s *ConfigStore) UpdateHub(fn func(*HubConfig) error) (RootConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneRoot(s.current)
	if err := fn(&next.Hub); err != nil {
		return RootConfig{}, err
	}
	if err := s.publish(cloneRoot(next), true); err != nil {
		return RootConfig{}, err
	}
	return cloneRoot(s.current), nil
}

func (s *ConfigStore) SetProviderEnabled(id ProviderID, enabled bool) error {
	return s.updateProvider(id, func(entry *ProviderEntry) { entry.Enabled = enabled })
}

func (s *ConfigStore) ProviderEntry(id ProviderID) (ProviderEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.current.Providers[id]
	return cloneProviderEntry(entry), ok
}

func (s *ConfigStore) SaveProviderConfig(id ProviderID, raw json.RawMessage) error {
	return s.updateProvider(id, func(entry *ProviderEntry) { entry.Config = slices.Clone(raw) })
}

func (s *ConfigStore) SaveProviderMirror(id ProviderID, m MirrorConfig) error {
	return s.updateProvider(id, func(entry *ProviderEntry) { entry.Mirror = &m })
}

func (s *ConfigStore) updateProvider(id ProviderID, update func(*ProviderEntry)) error {
	if !validProviderID(id) {
		return errors.New("invalid provider ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneRoot(s.current)
	entry := next.Providers[id]
	update(&entry)
	next.Providers[id] = entry
	return s.publish(next, true)
}

func (s *ConfigStore) Reload() (RootConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if err != nil {
		return RootConfig{}, err
	}
	data, err = stripJSONC(data)
	if err != nil {
		return RootConfig{}, err
	}
	var next RootConfig
	if err := decodeStrictObject(data, &next); err != nil {
		return RootConfig{}, err
	}
	if err := s.publish(next, false); err != nil {
		return RootConfig{}, err
	}
	return cloneRoot(s.current), nil
}

// publish validates and persists an isolated candidate before replacing live state.
func (s *ConfigStore) publish(next RootConfig, save bool) error {
	if err := normalizeRoot(&next); err != nil {
		return err
	}
	plaintext := next.Hub.Auth.Password
	if plaintext != "" {
		hash, err := security.HashPassword(plaintext)
		if err != nil {
			return err
		}
		next.Hub.Auth.PasswordHash = hash
		next.Hub.Auth.Password = ""
	}
	if save || plaintext != "" {
		data, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return errors.New("could not encode configuration")
		}
		if plaintext != "" {
			if err := os.Remove(s.path + ".bak"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove potentially plaintext backup: %w", err)
			}
		}
		if err := fsutil.WriteFileAtomic(s.path, append(data, '\n'), plaintext == ""); err != nil {
			return err
		}
	}
	s.current = next
	s.refreshRedactor(plaintext)
	return nil
}

func normalizeRoot(cfg *RootConfig) error {
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	hub := &cfg.Hub
	if hub.GatewayListen == "" {
		hub.GatewayListen = "127.0.0.1:8080"
	}
	if hub.WebUIListen == "" {
		hub.WebUIListen = "127.0.0.1:8081"
	}
	if hub.DataDir == "" {
		hub.DataDir = "."
	}
	if hub.Auth.Username == "" {
		hub.Auth.Username = "admin"
	}
	if hub.Auth.SessionTTLMinutes == 0 {
		hub.Auth.SessionTTLMinutes = 720
	}
	if hub.Auth.SessionTTLMinutes < 5 || hub.Auth.SessionTTLMinutes > 10080 {
		return errors.New("auth session TTL must be between 5 and 10080 minutes")
	}
	for i := range hub.Routing.Rules {
		rule := &hub.Routing.Rules[i]
		if _, err := path.Match(rule.Match, "probe"); err != nil || len(rule.Providers) == 0 {
			return fmt.Errorf("routing rule %d requires a valid glob and at least one provider", i+1)
		}
		for j, id := range rule.Providers {
			id = ProviderID(strings.TrimSpace(string(id)))
			if !validProviderID(id) {
				return fmt.Errorf("routing rule %d contains an invalid provider ID", i+1)
			}
			rule.Providers[j] = id
		}
	}
	if cfg.Providers == nil {
		cfg.Providers = make(map[ProviderID]ProviderEntry)
	}
	seen := make(map[string]struct{}, len(cfg.Providers))
	for id, entry := range cfg.Providers {
		if !validProviderID(id) {
			return errors.New("invalid provider ID")
		}
		folded := strings.Map(foldJSONRune, string(id))
		if _, exists := seen[folded]; exists {
			return errors.New("duplicate provider ID")
		}
		seen[folded] = struct{}{}
		if len(entry.Config) == 0 {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(entry.Config))
		decoder.UseNumber()
		if !utf8.Valid(entry.Config) || !json.Valid(entry.Config) || scanJSON(decoder) != nil {
			return errors.New("invalid provider configuration JSON")
		}
	}
	return nil
}

func validProviderID(id ProviderID) bool {
	return id != "" && id != "*" && utf8.ValidString(string(id)) && strings.IndexFunc(string(id), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

func cloneRoot(cfg RootConfig) RootConfig {
	cfg.Hub.Routing.Priority = slices.Clone(cfg.Hub.Routing.Priority)
	cfg.Hub.Routing.Rules = slices.Clone(cfg.Hub.Routing.Rules)
	for i := range cfg.Hub.Routing.Rules {
		rule := &cfg.Hub.Routing.Rules[i]
		rule.Providers = slices.Clone(rule.Providers)
	}
	cfg.Hub.APIKeys = slices.Clone(cfg.Hub.APIKeys)
	for i := range cfg.Hub.APIKeys {
		key := &cfg.Hub.APIKeys[i]
		key.Scopes = slices.Clone(key.Scopes)
		key.ProviderScopes = cloneProviderKeyScopes(key.ProviderScopes)
	}
	providers := make(map[ProviderID]ProviderEntry, len(cfg.Providers))
	for id, entry := range cfg.Providers {
		providers[id] = cloneProviderEntry(entry)
	}
	cfg.Providers = providers
	return cfg
}

func cloneProviderKeyScopes(in map[ProviderID]ProviderKeyScope) map[ProviderID]ProviderKeyScope {
	if len(in) == 0 {
		return nil
	}
	out := make(map[ProviderID]ProviderKeyScope, len(in))
	for id, scope := range in {
		out[id] = ProviderKeyScope{
			Mode:     scope.Mode,
			Accounts: slices.Clone(scope.Accounts),
			Plans:    slices.Clone(scope.Plans),
		}
	}
	return out
}

func cloneProviderEntry(entry ProviderEntry) ProviderEntry {
	entry.Config = slices.Clone(entry.Config)
	if entry.Mirror != nil {
		mirror := *entry.Mirror
		entry.Mirror = &mirror
	}
	return entry
}

func (s *ConfigStore) RefreshRedactor(extra ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extra = slices.Clone(extra)
	s.refreshRedactor("")
}

func (s *ConfigStore) refreshRedactor(plaintext string) {
	if s.redactor == nil {
		return
	}
	secrets := slices.Clone(s.extra)
	secrets = append(secrets, plaintext, s.current.Hub.Auth.Password)
	for _, key := range s.current.Hub.APIKeys {
		secrets = append(secrets, key.Key)
	}
	for _, entry := range s.current.Providers {
		decoder := json.NewDecoder(bytes.NewReader(entry.Config))
		decoder.UseNumber()
		var value any
		if decoder.Decode(&value) == nil {
			secrets = appendProxySecrets(secrets, value, false)
		}
	}
	s.redactor.ReplaceValues(secrets)
}

func appendProxySecrets(secrets []string, value any, proxyField bool) []string {
	switch value := value.(type) {
	case map[string]any:
		for key, item := range value {
			key = strings.ToLower(key)
			proxy := proxyField || key == "proxy" || key == "proxies" || key == "proxy_url" ||
				strings.HasSuffix(key, "_proxy") || strings.HasSuffix(key, "_proxies")
			secrets = appendProxySecrets(secrets, item, proxy)
		}
	case []any:
		for _, item := range value {
			secrets = appendProxySecrets(secrets, item, proxyField)
		}
	case string:
		trimmed := strings.TrimSpace(value)
		raw := trimmed
		if strings.HasPrefix(strings.ToLower(raw), "pool+") {
			raw = raw[len("pool+"):]
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (!proxyField && u.User == nil) {
			return secrets
		}
		secrets = append(secrets, trimmed)
		if u.User != nil {
			secrets = append(secrets, u.User.String())
			if password, ok := u.User.Password(); ok {
				secrets = append(secrets, password)
			}
		}
	}
	return secrets
}

func decodeStrictObject(data []byte, target any) error {
	data = bytes.Trim(data, " \t\r\n")
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return errors.New("expected one JSON object")
	}
	check := json.NewDecoder(bytes.NewReader(data))
	check.UseNumber()
	if err := scanJSON(check); err != nil {
		return err
	}
	if _, err := check.Token(); err != io.EOF {
		return errors.New("unexpected content after JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("JSON object contains unknown fields or invalid values")
	}
	return nil
}

func scanJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return errors.New("invalid JSON syntax")
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]struct{})
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return errors.New("invalid JSON object key")
			}
			folded := strings.Map(foldJSONRune, name)
			if _, found := seen[folded]; found {
				return errors.New("duplicate JSON object key")
			}
			seen[folded] = struct{}{}
			if err := scanJSON(decoder); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := scanJSON(decoder); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	if _, err := decoder.Token(); err != nil {
		return errors.New("invalid JSON syntax")
	}
	return nil
}

func foldJSONRune(r rune) rune {
	for next := unicode.SimpleFold(r); next > r; next = unicode.SimpleFold(r) {
		r = next
	}
	return unicode.SimpleFold(r)
}

func stripJSONC(data []byte) ([]byte, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("configuration must be UTF-8")
	}
	out := slices.Clone(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	inString := false
	for i := 0; i < len(out); i++ {
		if inString {
			switch out[i] {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		if out[i] == '"' {
			inString = true
			continue
		}
		if out[i] != '/' || i+1 == len(out) {
			continue
		}
		end := i
		switch out[i+1] {
		case '/':
			end = i + 2
			for end < len(out) && out[end] != '\n' && out[end] != '\r' {
				end++
			}
		case '*':
			closing := bytes.Index(out[i+2:], []byte("*/"))
			if closing < 0 {
				return nil, errors.New("unterminated block comment")
			}
			end = i + 2 + closing + 2
		default:
			continue
		}
		for ; i < end; i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
		i--
	}
	return out, nil
}
