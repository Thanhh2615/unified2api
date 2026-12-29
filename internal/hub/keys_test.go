package hub

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestKeyStoreLifecycleAndUsage(t *testing.T) {
	store := seedConfig(t, RootConfig{})
	keys := NewKeyStore(store)
	rec, err := keys.Create("Scoped", "", []string{"opencode"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rec.Key, "sk-u2a-") || len(rec.Key) != len("sk-u2a-")+48 ||
		!keys.HasScope(rec, "opencode") || keys.HasScope(rec, "claude") {
		t.Fatal("unexpected generated key or scope")
	}
	if _, err := keys.Create("Duplicate", rec.Key, nil); err == nil {
		t.Fatal("duplicate key accepted")
	}
	if _, err := keys.Create("Invalid UTF-8", "\xff", nil); err == nil {
		t.Fatal("accepted custom key that cannot round-trip through JSON")
	}
	second, err := keys.Create("Default", "fixture-custom-key", nil)
	if err != nil || !keys.HasScope(second, "any-provider") {
		t.Fatal("default wildcard scope not applied")
	}
	req := httptest.NewRequest("GET", "/", nil)
	for _, header := range []string{"x-api-key", "Authorization"} {
		req.Header.Del("x-api-key")
		req.Header.Del("Authorization")
		value := rec.Key
		if header == "Authorization" {
			value = "Bearer " + value
		}
		req.Header.Set(header, value)
		if got, ok := keys.AuthenticateRequest(req); !ok || got.ID != rec.ID {
			t.Fatalf("authentication failed using %s", header)
		}
	}
	req.Header.Set("X-API-Key", second.Key)
	if _, ok := keys.AuthenticateRequest(req); ok {
		t.Fatal("conflicting credential headers authenticated")
	}
	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		group.Go(func() { keys.RecordUsage(rec.ID, "opencode") })
	}
	group.Wait()
	views := keys.ListMasked()
	data, err := json.Marshal(views)
	if err != nil || strings.Contains(string(data), rec.Key) || strings.Contains(string(data), second.Key) ||
		!strings.Contains(string(data), `"requests":20`) || !strings.Contains(string(data), `"opencode":20`) {
		t.Fatal("masked views expose raw key or omit usage")
	}
	views[0].Usage.ByProvider["opencode"] = 0
	views[0].Scopes[0] = "*"
	if got := keys.ListMasked()[0]; got.Usage.ByProvider["opencode"] != 20 || got.Scopes[0] != "opencode" {
		t.Fatal("masked view exposed mutable usage or scopes")
	}
	disabled := false
	if _, err := keys.Update(rec.ID, APIKeyPatch{Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys.AuthenticateToken(rec.Key); ok {
		t.Fatal("disabled key authenticated")
	}
	if err := keys.Delete(rec.ID); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Reload()
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Hub.APIKeys) != 1 || reloaded.Hub.APIKeys[0].ID != second.ID {
		t.Fatal("changes did not persist")
	}
}

func TestKeyStoreProviderScopesValidationCloningAndPruning(t *testing.T) {
	store := seedConfig(t, RootConfig{})
	keys := NewKeyStore(store)

	// Invalid modes / empty lists are rejected.
	if _, err := keys.Create("bad-accts", "sk-bad-1", []string{"claude"}, map[ProviderID]ProviderKeyScope{
		"claude": {Mode: "accounts"},
	}); err == nil {
		t.Fatal("expected error for empty accounts scope")
	}
	if _, err := keys.Create("bad-plans", "sk-bad-2", []string{"claude"}, map[ProviderID]ProviderKeyScope{
		"claude": {Mode: "plans"},
	}); err == nil {
		t.Fatal("expected error for empty plans scope")
	}
	if _, err := keys.Create("bad-mode", "sk-bad-3", []string{"claude"}, map[ProviderID]ProviderKeyScope{
		"claude": {Mode: "invalid"},
	}); err == nil {
		t.Fatal("expected error for invalid provider scope mode")
	}

	// Normalization deduplicates values and strips mode="all".
	rec, err := keys.Create("scoped-claude", "sk-claude-scoped", []string{"claude", "opencode"}, map[ProviderID]ProviderKeyScope{
		"claude":   {Mode: "ACCOUNTS", Accounts: []string{" a@example.com ", "b@example.com", "a@example.com"}},
		"opencode": {Mode: "all"},
	})
	if err != nil {
		t.Fatalf("Create with provider_scopes failed: %v", err)
	}
	if _, hasOC := rec.ProviderScopes["opencode"]; hasOC {
		t.Fatal("mode=all entry should be omitted from persisted provider_scopes")
	}
	cs := rec.ProviderScopes["claude"]
	if cs.Mode != "accounts" || !slices.Equal(cs.Accounts, []string{"a@example.com", "b@example.com"}) {
		t.Fatalf("unexpected normalized provider scope: %+v", cs)
	}

	// Cloning immutability on AuthenticateToken and ListMasked.
	authRec, ok := keys.AuthenticateToken("sk-claude-scoped")
	if !ok {
		t.Fatal("AuthenticateToken failed")
	}
	authRec.ProviderScopes["claude"].Accounts[0] = "mutated@example.com"
	views := keys.ListMasked()
	views[0].ProviderScopes["claude"].Accounts[0] = "mutated2@example.com"
	freshAuth, ok := keys.AuthenticateToken("sk-claude-scoped")
	if !ok || !slices.Equal(freshAuth.ProviderScopes["claude"].Accounts, []string{"a@example.com", "b@example.com"}) {
		t.Fatalf("caller mutation leaked into KeyStore: %+v", freshAuth.ProviderScopes)
	}

	// Update to plans scope succeeds, then removing claude from top-level Scopes prunes ProviderScopes["claude"].
	updated, err := keys.Update(rec.ID, APIKeyPatch{
		ProviderScopes: &map[ProviderID]ProviderKeyScope{
			"claude": {Mode: "plans", Plans: []string{" claude_pro ", "claude_pro"}},
		},
	})
	if err != nil {
		t.Fatalf("Update plans failed: %v", err)
	}
	if updated.ProviderScopes["claude"].Mode != "plans" || !slices.Equal(updated.ProviderScopes["claude"].Plans, []string{"claude_pro"}) {
		t.Fatalf("unexpected updated plans scope: %+v", updated.ProviderScopes)
	}

	prunedScopes := []string{"opencode"}
	pruned, err := keys.Update(rec.ID, APIKeyPatch{Scopes: &prunedScopes})
	if err != nil {
		t.Fatalf("Update scopes prune failed: %v", err)
	}
	if len(pruned.ProviderScopes) != 0 {
		t.Fatalf("expected claude sub-scope pruned when claude removed from scopes, got %+v", pruned.ProviderScopes)
	}
}

func TestNormalizeProviderKeyScopeLowercasesPlansAndPreservesAccountCase(t *testing.T) {
	plansScope, err := NormalizeProviderKeyScope(ProviderKeyScope{
		Mode:  "plans",
		Plans: []string{"Plus", "plus", " Self_Serve_Business_Prolite "},
	})
	if err != nil {
		t.Fatalf("NormalizeProviderKeyScope(plans): %v", err)
	}
	wantPlans := []string{"plus", "self_serve_business_prolite"}
	if !slices.Equal(plansScope.Plans, wantPlans) {
		t.Fatalf("plans = %v, want %v", plansScope.Plans, wantPlans)
	}

	acctScope, err := NormalizeProviderKeyScope(ProviderKeyScope{
		Mode:     "accounts",
		Accounts: []string{"AccOne", "accone"},
	})
	if err != nil {
		t.Fatalf("NormalizeProviderKeyScope(accounts): %v", err)
	}
	wantAccounts := []string{"AccOne", "accone"}
	if !slices.Equal(acctScope.Accounts, wantAccounts) {
		t.Fatalf("accounts = %v, want %v", acctScope.Accounts, wantAccounts)
	}
}
