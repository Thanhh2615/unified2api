package freekit

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestDecodeProviderConfigDefaultsAndStrict(t *testing.T) {
	openrouterSpec, ok := DefaultSpec("openrouter")
	if !ok {
		t.Fatal("expected openrouter spec")
	}
	cfg, err := DecodeProviderConfig(openrouterSpec, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("DecodeProviderConfig empty object: %v", err)
	}
	if cfg.ProxyMode != ProxyModeDirect {
		t.Fatalf("ProxyMode = %q, want %q", cfg.ProxyMode, ProxyModeDirect)
	}
	if !cfg.FreeOnly {
		t.Fatal("expected OpenRouter FreeOnly default true")
	}
	if cfg.BaseURL != openrouterSpec.DefaultBaseURL {
		t.Fatalf("BaseURL = %q, want %q", cfg.BaseURL, openrouterSpec.DefaultBaseURL)
	}
	if cfg.Strategy != StrategyRoundRobin {
		t.Fatalf("Strategy = %q, want %q", cfg.Strategy, StrategyRoundRobin)
	}

	// Explicit false must override DefaultFreeOnly=true.
	cfgOverride, err := DecodeProviderConfig(openrouterSpec, json.RawMessage(`{"free_only":false}`))
	if err != nil {
		t.Fatalf("DecodeProviderConfig free_only=false: %v", err)
	}
	if cfgOverride.FreeOnly {
		t.Fatal("expected explicit free_only=false to be preserved")
	}

	// NVIDIA defaults: 40 RPM and concurrency 6.
	nvidiaSpec, ok := DefaultSpec("nvidia-nim")
	if !ok {
		t.Fatal("expected nvidia-nim spec")
	}
	if nvidiaSpec.EffectiveMaxBodyBytes() != 8<<20 {
		t.Fatalf("MaxBodyBytes = %d, want %d", nvidiaSpec.EffectiveMaxBodyBytes(), 8<<20)
	}
	nvidiaCfg, err := DecodeProviderConfig(nvidiaSpec, nil)
	if err != nil {
		t.Fatalf("DecodeProviderConfig nil: %v", err)
	}
	if nvidiaCfg.DefaultRPM != 40 || nvidiaCfg.MaxConcurrency != 6 {
		t.Fatalf("NVIDIA defaults = (%d RPM, %d conc), want (40, 6)", nvidiaCfg.DefaultRPM, nvidiaCfg.MaxConcurrency)
	}

	// Strict unknown field rejection.
	if _, err := DecodeProviderConfig(openrouterSpec, json.RawMessage(`{"unknown_field":123}`)); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}
	// Duplicate folded JSON keys rejected.
	if _, err := DecodeProviderConfig(openrouterSpec, json.RawMessage(`{"strategy":"weighted","STRATEGY":"round_robin"}`)); err == nil {
		t.Fatal("expected duplicate folded JSON key to be rejected")
	}
}

func TestDefaultSpecsFreeOnlyPerProvider(t *testing.T) {
	// Plan: free_only defaults to true for OpenRouter only; every other provider is
	// already account-level free, so filtering by default would hide usable models.
	cases := []struct {
		provider string
		want     bool
	}{
		{ProviderOpenRouter, true},
		{ProviderCloudflare, false},
		{ProviderNvidiaNIM, false},
	}
	for _, tc := range cases {
		spec, ok := DefaultSpec(tc.provider)
		if !ok {
			t.Fatalf("DefaultSpec(%q) not found", tc.provider)
		}
		if spec.DefaultFreeOnly != tc.want {
			t.Fatalf("%s DefaultFreeOnly = %v, want %v", tc.provider, spec.DefaultFreeOnly, tc.want)
		}
		cfg, err := DecodeProviderConfig(spec, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("DecodeProviderConfig(%s) empty: %v", tc.provider, err)
		}
		if cfg.FreeOnly != tc.want {
			t.Fatalf("%s FreeOnly default = %v, want %v", tc.provider, cfg.FreeOnly, tc.want)
		}

		// An explicit free_only value always overrides the spec default.
		override := !tc.want
		raw, _ := json.Marshal(map[string]any{"free_only": override})
		cfgOverride, err := DecodeProviderConfig(spec, raw)
		if err != nil {
			t.Fatalf("DecodeProviderConfig(%s, free_only=%v): %v", tc.provider, override, err)
		}
		if cfgOverride.FreeOnly != override {
			t.Fatalf("%s explicit free_only=%v produced %v", tc.provider, override, cfgOverride.FreeOnly)
		}
	}
}

func TestValidateProviderConfigCloudflareAndQuotaGroup(t *testing.T) {
	cfSpec, ok := DefaultSpec("cloudflare")
	if !ok {
		t.Fatal("expected cloudflare spec")
	}

	// Missing account_id must fail.
	missingAcct, err := DecodeProviderConfig(cfSpec, json.RawMessage(`{"keys":[{"id":"k1","api_key":"cfat_secret"}]}`))
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if err := missingAcct.Validate(cfSpec); err == nil {
		t.Fatal("expected cloudflare key without account_id to fail validation")
	}

	// Global auth_type requires email.
	missingEmail, err := DecodeProviderConfig(cfSpec, json.RawMessage(`{"keys":[{"id":"k1","api_key":"cfglobal_secret","account_id":"acct-1","auth_type":"global"}]}`))
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if err := missingEmail.Validate(cfSpec); err == nil {
		t.Fatal("expected cloudflare global auth without email to fail validation")
	}

	// Valid global auth + QuotaGroup defaulting to AccountID or Email.
	validCF, err := DecodeProviderConfig(cfSpec, json.RawMessage(`{
		"keys":[
			{"id":"k1","api_key":"cfglobal_1","account_id":"acct-1","auth_type":"global","email":"a@example.com"},
			{"id":"k2","api_key":"cfat_2","account_id":"acct-2"}
		]
	}`))
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if err := validCF.Validate(cfSpec); err != nil {
		t.Fatalf("expected valid cloudflare config, got %v", err)
	}
	if validCF.Keys[0].QuotaGroup != "acct-1" || validCF.Keys[1].QuotaGroup != "acct-2" {
		t.Fatalf("QuotaGroup defaults = (%q, %q), want (acct-1, acct-2)", validCF.Keys[0].QuotaGroup, validCF.Keys[1].QuotaGroup)
	}

	// Email fallback when AccountID is empty on non-account-id provider.
	nvSpec, ok := DefaultSpec(ProviderNvidiaNIM)
	if !ok {
		t.Fatal("expected nvidia-nim spec")
	}
	nvCfg, err := DecodeProviderConfig(nvSpec, json.RawMessage(`{"keys":[{"id":"n1","api_key":"nvapi-secret-1","email":"owner@example.com"}]}`))
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if nvCfg.Keys[0].QuotaGroup != "owner@example.com" {
		t.Fatalf("QuotaGroup = %q, want owner@example.com", nvCfg.Keys[0].QuotaGroup)
	}
}

func TestValidateAliasesRejectsChainsSelfMapsAndShadowing(t *testing.T) {
	if err := ValidateAliases(map[string]string{
		"fast-chat": "nvidia/nemotron-3-ultra-550b-a55b",
	}); err != nil {
		t.Fatalf("expected valid alias to pass, got %v", err)
	}
	if err := ValidateAliases(map[string]string{
		"loop": "loop",
	}); err == nil {
		t.Fatal("expected self-map alias to fail")
	}
	if err := ValidateAliases(map[string]string{
		"alias-a": "alias-b",
		"alias-b": "nvidia/nemotron-3-ultra-550b-a55b",
	}); err == nil {
		t.Fatal("expected alias chain to fail")
	}
	if err := ValidateAliases(map[string]string{
		"nvidia/nemotron-3-ultra-550b-a55b": "openrouter/free",
	}); err == nil {
		t.Fatal("expected alias shadowing real catalog model ID to fail")
	}
}

func TestValidateProxySchemesAndSecrets(t *testing.T) {
	for _, valid := range []string{
		"http://127.0.0.1:8080",
		"https://user:pass@proxy.example.com:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://u1:p1@10.0.0.2:1080",
		"pool+http://u2:p2@resin.example.com:2260",
		"http://u3:p3@resin.example.com:2260#pool",
	} {
		if err := ValidateProxyURL(valid); err != nil {
			t.Fatalf("expected valid proxy URL %q, got %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"",
		"ftp://127.0.0.1:21",
		"http://",
		"not-a-url",
	} {
		if err := ValidateProxyURL(invalid); err == nil {
			t.Fatalf("expected invalid proxy URL %q to fail", invalid)
		}
	}

	cfg := ProviderConfig{
		Keys: []KeyConfig{
			{ID: "k1", APIKey: "sk-secret-one"},
			{ID: "k2", APIKey: "sk-secret-one"},
			{ID: "k3", APIKey: "sk-secret-two"},
		},
	}
	secrets := cfg.Secrets()
	if len(secrets) != 2 || !slices.Contains(secrets, "sk-secret-one") || !slices.Contains(secrets, "sk-secret-two") {
		t.Fatalf("ProviderConfig.Secrets() = %v, want 2 deduplicated keys", secrets)
	}

	proxySecrets := ExtractProxySecrets("pool+socks5://alice:s3cr3tPass@proxy.internal:1080#pool")
	for _, want := range []string{"alice:s3cr3tPass", "s3cr3tPass", "socks5://alice:s3cr3tPass@proxy.internal:1080"} {
		if !slices.Contains(proxySecrets, want) {
			t.Fatalf("ExtractProxySecrets missing %q in %v", want, proxySecrets)
		}
	}
}

func TestDefaultCatalogAllProviders(t *testing.T) {
	expected := map[string]string{
		"openrouter": "nvidia/nemotron-3-ultra-550b-a55b:free",
		"cloudflare": "@cf/zai-org/glm-4.7-flash",
		"nvidia-nim": "nvidia/nemotron-3-ultra-550b-a55b",
	}
	for providerID, requiredModel := range expected {
		models := DefaultCatalog(providerID)
		if len(models) == 0 {
			t.Fatalf("DefaultCatalog(%q) returned empty", providerID)
		}
		found := false
		for _, m := range models {
			if m.ProviderID != providerID {
				t.Fatalf("model %q has ProviderID %q, want %q", m.ID, m.ProviderID, providerID)
			}
			if m.RateLimitHint == "" {
				t.Fatalf("model %q missing RateLimitHint", m.ID)
			}
			if m.ID == requiredModel {
				found = true
			}
		}
		if !found {
			t.Fatalf("DefaultCatalog(%q) missing required model %q", providerID, requiredModel)
		}
	}
}
