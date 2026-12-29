package hub

import (
	"crypto/subtle"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"unified2api/internal/compression"
	"unified2api/internal/security"
)

const maxAPIKeys = 200

var errAPIKeyNotFound = errors.New("API key not found")

type APIKeyUsage struct {
	Requests   int64                `json:"requests"`
	ByProvider map[ProviderID]int64 `json:"by_provider"`
	LastUsedAt string               `json:"last_used_at,omitempty"`
}

type APIKeyView struct {
	ID             string                          `json:"id"`
	Name           string                          `json:"name"`
	MaskedKey      string                          `json:"masked_key"`
	Scopes         []string                        `json:"scopes"`
	ProviderScopes map[ProviderID]ProviderKeyScope `json:"provider_scopes,omitempty"`
	Compression    *compression.KeyOverride        `json:"compression,omitempty"`
	Enabled        bool                            `json:"enabled"`
	CreatedAt      string                          `json:"created_at"`
	Usage          APIKeyUsage                     `json:"usage"`
}

type APIKeyPatch struct {
	Name             *string                          `json:"name"`
	Scopes           *[]string                        `json:"scopes"`
	ProviderScopes   *map[ProviderID]ProviderKeyScope `json:"provider_scopes"`
	Compression      *compression.KeyOverride         `json:"compression,omitempty"`
	ClearCompression bool                             `json:"clear_compression,omitempty"`
	Enabled          *bool                            `json:"enabled"`
}

type KeyStore struct {
	store *ConfigStore
	mu    sync.Mutex
	usage map[string]APIKeyUsage
}

func NewKeyStore(store *ConfigStore) *KeyStore {
	return &KeyStore{store: store, usage: make(map[string]APIKeyUsage)}
}

func (s *KeyStore) AuthenticateRequest(r *http.Request) (APIKeyRecord, bool) {
	keys := r.Header.Values("X-API-Key")
	auth := r.Header.Values("Authorization")
	if len(keys) > 1 || len(auth) > 1 {
		return APIKeyRecord{}, false
	}
	var token string
	if len(keys) == 1 {
		token = keys[0]
	}
	if len(auth) == 1 {
		parts := strings.Fields(auth[0])
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") ||
			(len(keys) == 1 && !constantTimeEqual(token, parts[1])) {
			return APIKeyRecord{}, false
		}
		token = parts[1]
	}
	return s.AuthenticateToken(token)
}

func (s *KeyStore) AuthenticateToken(token string) (APIKeyRecord, bool) {
	if strings.TrimSpace(token) == "" {
		return APIKeyRecord{}, false
	}
	snap := s.store.readOnlySnapshot()
	var found APIKeyRecord
	var matched bool
	for _, rec := range snap.Hub.APIKeys {
		if rec.Enabled && subtle.ConstantTimeCompare([]byte(token), []byte(rec.Key)) == 1 {
			found, matched = rec, true
		}
	}
	if !matched {
		return APIKeyRecord{}, false
	}
	found.Scopes = slices.Clone(found.Scopes)
	found.ProviderScopes = cloneProviderKeyScopes(found.ProviderScopes)
	found.Compression = compression.CloneKeyOverride(found.Compression)
	return found, true
}

func (s *KeyStore) HasScope(rec APIKeyRecord, id ProviderID) bool {
	return slices.Contains(rec.Scopes, "*") || slices.Contains(rec.Scopes, string(id))
}

func (s *KeyStore) RecordUsage(keyID string, provider ProviderID) {
	snap := s.store.readOnlySnapshot()
	if !slices.ContainsFunc(snap.Hub.APIKeys, func(key APIKeyRecord) bool { return key.ID == keyID }) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	usage := s.usage[keyID]
	if usage.ByProvider == nil {
		usage.ByProvider = make(map[ProviderID]int64)
	}
	usage.Requests++
	usage.ByProvider[provider]++
	usage.LastUsedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.usage[keyID] = usage
}

func (s *KeyStore) ListMasked() []APIKeyView {
	records := s.store.readOnlySnapshot().Hub.APIKeys
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]APIKeyView, 0, len(records))
	for _, rec := range records {
		out = append(out, maskedKey(rec, s.usage[rec.ID]))
	}
	return out
}

func (s *KeyStore) Create(name, customKey string, scopes []string, providerScopes ...map[ProviderID]ProviderKeyScope) (APIKeyRecord, error) {
	var ps map[ProviderID]ProviderKeyScope
	if len(providerScopes) > 0 {
		ps = providerScopes[0]
	}
	return s.CreateWithCompression(name, customKey, scopes, ps, nil)
}

func (s *KeyStore) CreateWithCompression(
	name, customKey string,
	scopes []string,
	providerScopes map[ProviderID]ProviderKeyScope,
	compOverride *compression.KeyOverride,
) (APIKeyRecord, error) {
	normalized, err := normalizeKeyScopes(scopes)
	if err != nil {
		return APIKeyRecord{}, err
	}
	var normalizedProviderScopes map[ProviderID]ProviderKeyScope
	if len(providerScopes) > 0 {
		normalizedProviderScopes, err = normalizeProviderKeyScopes(providerScopes)
		if err != nil {
			return APIKeyRecord{}, err
		}
		normalizedProviderScopes = pruneProviderScopesByAllowed(normalizedProviderScopes, normalized)
	}
	normalizedComp, err := compression.NormalizeKeyOverride(compOverride)
	if err != nil {
		return APIKeyRecord{}, err
	}
	if customKey == "" {
		customKey = "sk-u2a-" + randomHex(24)
	}
	if !utf8.ValidString(customKey) {
		return APIKeyRecord{}, errors.New("API key must be valid UTF-8")
	}
	if strings.IndexFunc(customKey, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return APIKeyRecord{}, errors.New("API key must not contain whitespace or control characters")
	}
	rec := APIKeyRecord{
		ID: randomHex(16), Name: strings.TrimSpace(name), Key: customKey, Scopes: normalized,
		ProviderScopes: normalizedProviderScopes, Compression: normalizedComp, Enabled: true, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	_, err = s.store.UpdateHub(func(cfg *HubConfig) error {
		if len(cfg.APIKeys) >= maxAPIKeys {
			return errors.New("API key limit reached")
		}
		for _, existing := range cfg.APIKeys {
			if subtle.ConstantTimeCompare([]byte(existing.Key), []byte(rec.Key)) == 1 {
				return errors.New("API key already exists")
			}
		}
		cfg.APIKeys = append(cfg.APIKeys, rec)
		return nil
	})
	if err != nil {
		return APIKeyRecord{}, err
	}
	rec.Scopes = slices.Clone(rec.Scopes)
	rec.ProviderScopes = cloneProviderKeyScopes(rec.ProviderScopes)
	rec.Compression = compression.CloneKeyOverride(rec.Compression)
	return rec, nil
}

func (s *KeyStore) Update(id string, patch APIKeyPatch) (APIKeyView, error) {
	var updated APIKeyRecord
	_, err := s.store.UpdateHub(func(cfg *HubConfig) error {
		index := slices.IndexFunc(cfg.APIKeys, func(key APIKeyRecord) bool { return key.ID == id })
		if index < 0 {
			return errAPIKeyNotFound
		}
		rec := &cfg.APIKeys[index]
		if patch.Name != nil {
			rec.Name = strings.TrimSpace(*patch.Name)
		}
		if patch.Scopes != nil {
			scopes, err := normalizeKeyScopes(*patch.Scopes)
			if err != nil {
				return err
			}
			rec.Scopes = scopes
		}
		if patch.ProviderScopes != nil {
			ps, err := normalizeProviderKeyScopes(*patch.ProviderScopes)
			if err != nil {
				return err
			}
			rec.ProviderScopes = ps
		}
		if patch.Scopes != nil || patch.ProviderScopes != nil {
			rec.ProviderScopes = pruneProviderScopesByAllowed(rec.ProviderScopes, rec.Scopes)
		}
		if patch.Enabled != nil {
			rec.Enabled = *patch.Enabled
		}
		if patch.ClearCompression && patch.Compression != nil {
			return errors.New("cannot specify both compression and clear_compression")
		}
		if patch.ClearCompression {
			rec.Compression = nil
		} else if patch.Compression != nil {
			normComp, err := compression.NormalizeKeyOverride(patch.Compression)
			if err != nil {
				return err
			}
			rec.Compression = normComp
		}
		updated = *rec
		updated.Scopes = slices.Clone(rec.Scopes)
		updated.ProviderScopes = cloneProviderKeyScopes(rec.ProviderScopes)
		updated.Compression = compression.CloneKeyOverride(rec.Compression)
		return nil
	})
	if err != nil {
		return APIKeyView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return maskedKey(updated, s.usage[id]), nil
}

func (s *KeyStore) Delete(id string) error {
	_, err := s.store.UpdateHub(func(cfg *HubConfig) error {
		index := slices.IndexFunc(cfg.APIKeys, func(key APIKeyRecord) bool { return key.ID == id })
		if index < 0 {
			return errAPIKeyNotFound
		}
		cfg.APIKeys = slices.Delete(cfg.APIKeys, index, index+1)
		return nil
	})
	if err == nil {
		s.mu.Lock()
		delete(s.usage, id)
		s.mu.Unlock()
	}
	return err
}

func (s *KeyStore) Reveal(id string) (APIKeyRecord, error) {
	records := s.store.readOnlySnapshot().Hub.APIKeys
	for _, rec := range records {
		if rec.ID == id {
			rec.Scopes = slices.Clone(rec.Scopes)
			rec.ProviderScopes = cloneProviderKeyScopes(rec.ProviderScopes)
			rec.Compression = compression.CloneKeyOverride(rec.Compression)
			return rec, nil
		}
	}
	return APIKeyRecord{}, errAPIKeyNotFound
}

func normalizeKeyScopes(scopes []string) ([]string, error) {
	if scopes == nil {
		return []string{"*"}, nil
	}
	if len(scopes) == 0 {
		return nil, errors.New("API key requires at least one scope")
	}
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope != "*" && !validProviderID(ProviderID(scope)) {
			return nil, errors.New("invalid API key scope")
		}
		if !slices.Contains(out, scope) {
			out = append(out, scope)
		}
	}
	return out, nil
}

func NormalizeProviderKeyScope(s ProviderKeyScope) (ProviderKeyScope, error) {
	mode := strings.ToLower(strings.TrimSpace(s.Mode))
	if mode == "" || mode == "all" {
		return ProviderKeyScope{Mode: "all"}, nil
	}
	switch mode {
	case "accounts":
		accounts := cleanScopeValues(s.Accounts)
		if len(accounts) == 0 {
			return ProviderKeyScope{}, errors.New("accounts scope requires at least one account")
		}
		return ProviderKeyScope{Mode: "accounts", Accounts: accounts}, nil
	case "plans":
		plans := cleanPlanScopeValues(s.Plans)
		if len(plans) == 0 {
			return ProviderKeyScope{}, errors.New("plans scope requires at least one subscription plan")
		}
		return ProviderKeyScope{Mode: "plans", Plans: plans}, nil
	default:
		return ProviderKeyScope{}, errors.New("invalid provider key scope mode")
	}
}

func normalizeProviderKeyScopes(in map[ProviderID]ProviderKeyScope) (map[ProviderID]ProviderKeyScope, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make(map[ProviderID]ProviderKeyScope, len(in))
	for id, rawScope := range in {
		trimmedID := ProviderID(strings.TrimSpace(string(id)))
		if !validProviderID(trimmedID) {
			return nil, errors.New("invalid provider ID in provider_scopes")
		}
		norm, err := NormalizeProviderKeyScope(rawScope)
		if err != nil {
			return nil, err
		}
		if norm.Mode == "all" {
			continue
		}
		out[trimmedID] = norm
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func pruneProviderScopesByAllowed(providerScopes map[ProviderID]ProviderKeyScope, scopes []string) map[ProviderID]ProviderKeyScope {
	if len(providerScopes) == 0 || slices.Contains(scopes, "*") {
		return providerScopes
	}
	out := make(map[ProviderID]ProviderKeyScope, len(providerScopes))
	for id, scope := range providerScopes {
		if slices.Contains(scopes, string(id)) {
			out[id] = scope
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanPlanScopeValues(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		item := strings.ToLower(strings.TrimSpace(raw))
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func cleanScopeValues(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func maskedKey(rec APIKeyRecord, usage APIKeyUsage) APIKeyView {
	usage.ByProvider = maps.Clone(usage.ByProvider)
	if usage.ByProvider == nil {
		usage.ByProvider = make(map[ProviderID]int64)
	}
	return APIKeyView{
		ID: rec.ID, Name: rec.Name, MaskedKey: security.MaskValue(rec.Key),
		Scopes: slices.Clone(rec.Scopes), ProviderScopes: cloneProviderKeyScopes(rec.ProviderScopes),
		Compression: compression.CloneKeyOverride(rec.Compression),
		Enabled:     rec.Enabled, CreatedAt: rec.CreatedAt, Usage: usage,
	}
}
