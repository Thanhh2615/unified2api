package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/middleware"
	"unified2api/internal/providers/claude/repository"

	"github.com/gin-gonic/gin"
)

func TestAdminKeyScopeAndPoolFiltering(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "app.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repository.CloseDB(); err != nil {
			t.Error(err)
		}
	})

	for _, a := range []*repository.Account{
		{Email: "free@example.com", Status: "active", SubscriptionPlan: "claude_free", Cookies: map[string]string{"sessionKey": "k1"}},
		{Email: "pro@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k2"}},
	} {
		if err := repository.UpsertAccount(a); err != nil {
			t.Fatal(err)
		}
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/keys", AdminCreateKey)
	r.POST("/api/keys/update", AdminUpdateKey)
	r.GET("/api/keys", AdminListKeys)
	pool := r.Group("/pool")
	pool.Use(middleware.PoolAuth())
	pool.GET("/api/list", PoolList)

	// 1. Create a plan-scoped API key.
	createReq := httptest.NewRequest(http.MethodPost, "/api/keys", bytes.NewBufferString(`{"name":"pro-only","key":"sk-pro-only","scope_type":"plans","scope_plans":["claude_pro"]}`))
	createReq.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, createReq)
	if w.Code != http.StatusOK {
		t.Fatalf("create key failed: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Key repository.APIKey `json:"key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Key.ScopeType != repository.ScopePlans || len(created.Key.ScopePlans) != 1 || created.Key.ScopePlans[0] != "claude_pro" {
		t.Fatalf("unexpected scope in created key: %+v", created.Key)
	}

	// 2. PoolList using that key sees only pro@example.com.
	poolReq := httptest.NewRequest(http.MethodGet, "/pool/api/list", nil)
	poolReq.Header.Set("Authorization", "Bearer sk-pro-only")
	pw := httptest.NewRecorder()
	r.ServeHTTP(pw, poolReq)
	if pw.Code != http.StatusOK {
		t.Fatalf("pool list failed: %d %s", pw.Code, pw.Body.String())
	}
	var poolResp struct {
		Accounts []struct {
			Email string `json:"email"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(pw.Body.Bytes(), &poolResp); err != nil {
		t.Fatal(err)
	}
	if len(poolResp.Accounts) != 1 || poolResp.Accounts[0].Email != "pro@example.com" {
		t.Fatalf("pool list did not enforce plan scope: %+v", poolResp.Accounts)
	}

	// 3. Update key scope to explicit free@example.com account.
	updateBody, _ := json.Marshal(map[string]any{
		"id":             created.Key.ID,
		"name":           "free-only",
		"scope_type":     "accounts",
		"scope_accounts": []string{"free@example.com"},
	})
	updateReq := httptest.NewRequest(http.MethodPost, "/api/keys/update", bytes.NewReader(updateBody))
	updateReq.Header.Set("Content-Type", "application/json")
	uw := httptest.NewRecorder()
	r.ServeHTTP(uw, updateReq)
	if uw.Code != http.StatusOK {
		t.Fatalf("update key failed: %d %s", uw.Code, uw.Body.String())
	}

	// 4. PoolList now sees only free@example.com.
	poolReq2 := httptest.NewRequest(http.MethodGet, "/pool/api/list", nil)
	poolReq2.Header.Set("Authorization", "Bearer sk-pro-only")
	pw2 := httptest.NewRecorder()
	r.ServeHTTP(pw2, poolReq2)
	var poolResp2 struct {
		Accounts []struct {
			Email string `json:"email"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(pw2.Body.Bytes(), &poolResp2); err != nil {
		t.Fatal(err)
	}
	if len(poolResp2.Accounts) != 1 || poolResp2.Accounts[0].Email != "free@example.com" {
		t.Fatalf("pool list did not enforce updated account scope: %+v", poolResp2.Accounts)
	}

	// 5. Mirror reverse proxy rejects out-of-scope pool_acct when authenticated by ResolveAPIKey.
	mirrorOpts := hub.MirrorOptions{
		ValidateCredential: func(string) bool { return false },
		ResolveAPIKey: func(cred string) (hub.APIKeyRecord, bool) {
			if cred != "sk-hub-pro" {
				return hub.APIKeyRecord{}, false
			}
			return hub.APIKeyRecord{
				ID:     "hub-pro",
				Scopes: []string{"claude"},
				ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
					"claude": {Mode: "plans", Plans: []string{"claude_pro"}},
				},
				Enabled: true,
			}, true
		},
		WebUIOrigins: func() []string { return []string{"http://127.0.0.1:8081"} },
	}
	mirrorRec := httptest.NewRecorder()
	mirrorReq := httptest.NewRequest(http.MethodGet, "/new", nil)
	mirrorReq.Header.Set("Authorization", "Bearer sk-hub-pro")
	mirrorReq.AddCookie(&http.Cookie{Name: "pool_acct", Value: "free@example.com"})
	ServeMirrorReverseProxy(mirrorRec, mirrorReq, true, mirrorOpts)
	if mirrorRec.Code != http.StatusFound || mirrorRec.Header().Get("Location") != "/pool" || !strings.Contains(strings.Join(mirrorRec.Header().Values("Set-Cookie"), ";"), "pool_acct=;") {
		t.Fatalf("expected out-of-scope mirror account to clear pool_acct and redirect to /pool, got status=%d loc=%q cookies=%v", mirrorRec.Code, mirrorRec.Header().Get("Location"), mirrorRec.Header().Values("Set-Cookie"))
	}

	// 6. Updating a non-existent key ID returns 404 Not Found.
	missingBody := `{"id":99999,"name":"missing","scope_type":"all"}`
	missingReq := httptest.NewRequest(http.MethodPost, "/api/keys/update", bytes.NewBufferString(missingBody))
	missingReq.Header.Set("Content-Type", "application/json")
	missingRec := httptest.NewRecorder()
	r.ServeHTTP(missingRec, missingReq)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("updating missing key returned %d (%s), want 404", missingRec.Code, missingRec.Body.String())
	}
}
