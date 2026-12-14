package hub

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestCountTokensRoute(t *testing.T) {
	router, _, apiKey, _, _, _, _ := newThreeProviderTestRouter(t, false, false)
	body := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hello world"}]}`)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/messages/count_tokens", apiKey, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var out struct {
		InputTokens int `json:"input_tokens"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v (body=%s)", err, rec.Body.String())
	}
	if out.InputTokens <= 0 {
		t.Fatalf("input_tokens = %d, want > 0", out.InputTokens)
	}
}

func TestCountTokensRequiresAPIKey(t *testing.T) {
	router, _, _, _, _, _, _ := newThreeProviderTestRouter(t, false, false)
	rec := doJSONReq(t, router, http.MethodPost, "/v1/messages/count_tokens", "", []byte(`{"messages":[]}`))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestCountTokensRejectsMalformedJSON(t *testing.T) {
	router, _, apiKey, _, _, _, _ := newThreeProviderTestRouter(t, false, false)
	rec := doJSONReq(t, router, http.MethodPost, "/v1/messages/count_tokens", apiKey, []byte(`{"messages":`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestBillingSubscriptionShim(t *testing.T) {
	router, _, apiKey, _, _, _, _ := newThreeProviderTestRouter(t, false, false)
	rec := doJSONReq(t, router, http.MethodGet, "/v1/dashboard/billing/subscription", apiKey, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["object"] != "billing_subscription" {
		t.Fatalf("object = %v, want billing_subscription", out["object"])
	}
	if _, ok := out["access_until"]; !ok {
		t.Fatal("access_until missing")
	}
}

func TestBillingUsageShim(t *testing.T) {
	router, _, apiKey, _, _, _, _ := newThreeProviderTestRouter(t, false, false)
	rec := doJSONReq(t, router, http.MethodGet, "/v1/dashboard/billing/usage", apiKey, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out struct {
		Object string `json:"object"`
		Data   []any  `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Object != "list" {
		t.Fatalf("object = %q, want list", out.Object)
	}
	if out.Data == nil {
		t.Fatal("data must be an empty array, not null")
	}
}

func TestBillingShimsRequireAPIKey(t *testing.T) {
	router, _, _, _, _, _, _ := newThreeProviderTestRouter(t, false, false)
	for _, path := range []string{"/v1/dashboard/billing/subscription", "/v1/dashboard/billing/usage"} {
		rec := doJSONReq(t, router, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without API key = %d, want 401", path, rec.Code)
		}
	}
}
