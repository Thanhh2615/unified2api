package compression

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// mockTestEngine is a controllable Engine implementation for testing circuit breaker,
// FidelityGate rollback, and InflationGuard rollback without external side effects.
type mockTestEngine struct {
	id      EngineID
	meta    EngineMeta
	applyFn func(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error)
}

func (m *mockTestEngine) ID() EngineID     { return m.id }
func (m *mockTestEngine) Meta() EngineMeta { return m.meta }
func (m *mockTestEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
	if m.applyFn == nil {
		return StepStats{OriginalTokens: p.EstimateTokens(), CompressedTokens: p.EstimateTokens()}, nil
	}
	return m.applyFn(ctx, p, opts)
}

func newSilentLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func makeChatBody(t *testing.T, model string, msgs []map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": msgs,
	})
	if err != nil {
		t.Fatalf("marshal chat body: %v", err)
	}
	return raw
}

func TestPipeline_PrecedenceAndLossyPolicy(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Enabled = false
	cfg.ContextBudget.Mode = "floor"
	cfg.ContextBudget.Policy = "absolute"
	cfg.ContextBudget.AbsoluteBudget = 1024

	svc, err := NewService(tmpDir, func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	verbosePrompt := "Hello there! Could you please basically help me really understand why the database connection pool is actually timing out in production right now? Thank you so much for your help!"
	chatBody := makeChatBody(t, "gpt-4o", []map[string]any{
		{"role": "user", "content": verbosePrompt},
		{"role": "assistant", "content": "Let me investigate the connection pool."},
		{"role": "user", "content": "Please check the latest logs now."},
	})

	t.Run("master switch off is hard kill against headers and adaptive", func(t *testing.T) {
		out := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:          ProtocolOpenAIChat,
			Body:              chatBody,
			ProviderID:        "openai",
			Model:             "gpt-4o",
			RequestHeader:     "engine:caveman",
			ModelContextLimit: 2048,
		})
		if out.Compressed {
			t.Fatalf("expected Compressed=false when master switch is off")
		}
		if out.Plan.Mode != ModeOff || out.Plan.Source != "off" {
			t.Fatalf("expected mode=off source=off, got mode=%s source=%s", out.Plan.Mode, out.Plan.Source)
		}
		if string(out.Body) != string(chatBody) {
			t.Fatalf("expected body unchanged when disabled")
		}
	})

	// Enable globally for remaining subtests.
	cfg.Enabled = true
	cfg.ContextBudget.Mode = "off"
	cfg.Exclusions = []string{"anthropic/claude-opus-*", "o1-preview"}

	t.Run("exclusions match provider/model and bare model", func(t *testing.T) {
		out := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "anthropic",
			Model:         "claude-opus-4",
			RequestHeader: "combo:coding-agent",
		})
		if out.Compressed || out.Plan.Source != "excluded" || out.SkipReason != "excluded" {
			t.Fatalf("expected excluded skip, got compressed=%v source=%s skip=%s", out.Compressed, out.Plan.Source, out.SkipReason)
		}
	})

	t.Run("api key override precedence beats request header and active combo", func(t *testing.T) {
		outOff := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			KeyOverride:   &KeyOverride{Enabled: boolPtr(false)},
			RequestHeader: "combo:coding-agent",
		})
		if outOff.Compressed || outOff.Plan.Source != "api-key" || outOff.SkipReason != "api_key_disabled" {
			t.Fatalf("expected api_key_disabled, got compressed=%v source=%s skip=%s", outOff.Compressed, outOff.Plan.Source, outOff.SkipReason)
		}

		outSafe := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			KeyOverride:   &KeyOverride{Mode: "safe"},
			RequestHeader: "combo:maximum-savings",
		})
		if outSafe.Plan.Source != "api-key" || outSafe.Plan.AllowLossy {
			t.Fatalf("expected api-key safe plan with AllowLossy=false, got source=%s allowLossy=%v", outSafe.Plan.Source, outSafe.Plan.AllowLossy)
		}

		outCombo := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:    ProtocolOpenAIChat,
			Body:        chatBody,
			ProviderID:  "openai",
			Model:       "gpt-4o",
			KeyOverride: &KeyOverride{Mode: "combo", ComboID: "coding-agent"},
		})
		if outCombo.Plan.Source != "api-key" || outCombo.Plan.ComboID != "coding-agent" || !outCombo.Plan.AllowLossy {
			t.Fatalf("expected api-key combo coding-agent allowLossy=true, got %+v", outCombo.Plan)
		}
	})

	t.Run("request header override forms and AllowRequestHeaderOverride gate", func(t *testing.T) {
		cfg.AllowRequestHeaderOverride = true

		outOff := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "off",
		})
		if outOff.Compressed || outOff.Plan.Source != "request-header" || outOff.SkipReason != "header_off" {
			t.Fatalf("expected header_off, got %+v", outOff)
		}

		outSafe := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "safe",
		})
		if outSafe.Plan.Source != "request-header" || outSafe.Plan.AllowLossy {
			t.Fatalf("expected header safe allowLossy=false, got %+v", outSafe.Plan)
		}

		outAllowLossy := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "allow-lossy",
		})
		if outAllowLossy.Plan.Source != "request-header" || !outAllowLossy.Plan.AllowLossy {
			t.Fatalf("expected header allow-lossy allowLossy=true, got %+v", outAllowLossy.Plan)
		}

		outEngine := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "engine:caveman",
		})
		if outEngine.Plan.Source != "request-header" || len(outEngine.Plan.Pipeline) != 1 || outEngine.Plan.Pipeline[0].Engine != EngineCaveman {
			t.Fatalf("expected single-engine caveman plan, got %+v", outEngine.Plan)
		}
		if !outEngine.Compressed || outEngine.Stats.TokensSaved <= 0 {
			t.Fatalf("expected caveman to compress verbose prompt, stats=%+v", outEngine.Stats)
		}
		if outEngine.HeaderValue == "" || len(outEngine.HeaderValue) > 768 || strings.ContainsAny(outEngine.HeaderValue, "\r\n") {
			t.Fatalf("invalid compression header: %q", outEngine.HeaderValue)
		}
		for i := 0; i < len(outEngine.HeaderValue); i++ {
			if outEngine.HeaderValue[i] < 0x20 || outEngine.HeaderValue[i] > 0x7e {
				t.Fatalf("non-ASCII byte 0x%02x in header %q", outEngine.HeaderValue[i], outEngine.HeaderValue)
			}
		}

		outCombo := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "combo:coding-agent",
		})
		if outCombo.Plan.Source != "request-header" || outCombo.Plan.ComboID != "coding-agent" {
			t.Fatalf("expected combo:coding-agent, got %+v", outCombo.Plan)
		}

		outBare := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "Coding Agent (RTK + Caveman)",
		})
		if outBare.Plan.Source != "request-header" || outBare.Plan.ComboID != "coding-agent" {
			t.Fatalf("expected bare combo name match coding-agent, got %+v", outBare.Plan)
		}

		// Disable request header override: non-playground must ignore header, playground still honors it.
		cfg.AllowRequestHeaderOverride = false
		outIgnored := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "off",
			IsPlayground:  false,
		})
		if outIgnored.Plan.Source == "request-header" {
			t.Fatalf("expected header ignored when AllowRequestHeaderOverride=false and !IsPlayground")
		}
		outPlayground := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          chatBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "off",
			IsPlayground:  true,
		})
		if outPlayground.Plan.Source != "request-header" || outPlayground.Plan.Mode != ModeOff {
			t.Fatalf("expected playground to honor request header override, got %+v", outPlayground.Plan)
		}
		cfg.AllowRequestHeaderOverride = true
	})

	t.Run("output styles preserved despite net token increase over original, while input inflation reverts", func(t *testing.T) {
		shortBody := makeChatBody(t, "gpt-4o", []map[string]any{
			{"role": "user", "content": "Fix auth bug."},
		})
		cfg.ActiveComboID = "safe-lossless"
		cfg.OutputStyles = OutputStylesConfig{
			Enabled:     true,
			AutoClarity: true,
			Styles:      []OutputStyleSelection{{ID: "terse-prose", Level: OutputStyleLevelLite}},
		}
		out := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:   ProtocolOpenAIChat,
			Body:       shortBody,
			ProviderID: "openai",
			Model:      "gpt-4o",
		})
		if !out.Compressed || len(out.Stats.OutputStylesApplied) != 1 || out.Stats.OutputStylesApplied[0] != "terse-prose" {
			t.Fatalf("expected output styles to survive InflationGuard, got compressed=%v stats=%+v", out.Compressed, out.Stats)
		}
		if out.Stats.FallbackApplied {
			t.Fatalf("expected FallbackApplied=false when only output styles increased tokens")
		}
		if !strings.Contains(string(out.Body), "[Unified2API Output Styles]") {
			t.Fatalf("expected OutputStyleMarker in output body, got %s", string(out.Body))
		}

		// LiveZone coherence with Output Styles across Turn 1 -> Turn 2.
		cfg.Guardrails.LiveZone.Enabled = true
		turn1 := makeChatBody(t, "gemini-2.5-pro", []map[string]any{
			{"role": "user", "content": "First turn: please check   multiple   trailing spaces   \n\n\n\nright here."},
		})
		out1 := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          turn1,
			ProviderID:    "gemini",
			Model:         "gemini-2.5-pro",
			SessionID:     "sess-os-lz",
			ForceLiveZone: true,
		})
		if !strings.Contains(string(out1.Body), "[Unified2API Output Styles]") {
			t.Fatalf("expected output styles on turn 1")
		}
		turn2 := makeChatBody(t, "gemini-2.5-pro", []map[string]any{
			{"role": "user", "content": "First turn: please check   multiple   trailing spaces   \n\n\n\nright here."},
			{"role": "assistant", "content": "Checked."},
			{"role": "user", "content": "Now inspect line 42."},
		})
		out2 := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          turn2,
			ProviderID:    "gemini",
			Model:         "gemini-2.5-pro",
			SessionID:     "sess-os-lz",
			ForceLiveZone: true,
		})
		if !out2.Stats.LiveZoneHit {
			t.Fatalf("expected LiveZoneHit=true on turn 2 with deterministic Output Styles")
		}
		cfg.OutputStyles = OutputStylesConfig{}
		cfg.Guardrails.LiveZone.Enabled = false

		// Pure input-engine inflation with NO Output Styles must revert completely to originalBody.
		inflator := &mockTestEngine{
			id: EngineLite,
			meta: EngineMeta{
				ID:            EngineLite,
				Label:         "Inflator",
				StackPriority: 5,
				Lossy:         false,
			},
			applyFn: func(_ context.Context, p *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
				orig := p.EstimateTokens()
				for i := range p.Messages {
					for _, s := range p.Messages[i].Slots {
						s.Text += " " + strings.Repeat("extra inflation padding words ", 25)
					}
				}
				return StepStats{OriginalTokens: orig, CompressedTokens: p.EstimateTokens(), TechniquesUsed: []string{"inflate"}}, nil
			},
		}
		reg := NewRegistry()
		reg.Register(inflator)
		svcInflate, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService inflate: %v", err)
		}
		defer func() { _ = svcInflate.Close() }()
		svcInflate.registry = reg

		outInf := svcInflate.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          shortBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "engine:lite",
		})
		if outInf.Compressed || !outInf.Stats.FallbackApplied || outInf.Stats.TokensSaved != 0 {
			t.Fatalf("expected full InflationGuard rollback, got compressed=%v stats=%+v", outInf.Compressed, outInf.Stats)
		}
		if string(outInf.Body) != string(shortBody) {
			t.Fatalf("expected byte-identical originalBody on InflationGuard rollback")
		}

		// Input-engine inflation WITH Output Styles enabled must revert input inflation
		// while preserving the intentional Output Styles directive.
		cfgWithOS := cfg
		cfgWithOS.OutputStyles = OutputStylesConfig{
			Enabled: true,
			Styles:  []OutputStyleSelection{{ID: "terse-prose", Level: OutputStyleLevelLite}},
		}
		svcInfOS, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfgWithOS) }, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService inflate+styles: %v", err)
		}
		defer func() { _ = svcInfOS.Close() }()
		svcInfOS.registry = reg

		outInfOS := svcInfOS.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          shortBody,
			ProviderID:    "openai",
			Model:         "gpt-4o",
			RequestHeader: "engine:lite",
		})
		if !outInfOS.Compressed || !outInfOS.Stats.FallbackApplied || len(outInfOS.Stats.OutputStylesApplied) != 1 {
			t.Fatalf("expected output styles preserved when input inflation rolled back, got compressed=%v stats=%+v", outInfOS.Compressed, outInfOS.Stats)
		}
		if !strings.Contains(string(outInfOS.Body), "[Unified2API Output Styles]") || strings.Contains(string(outInfOS.Body), "extra inflation padding words") {
			t.Fatalf("expected output style kept and inflation padding removed, body=%s", string(outInfOS.Body))
		}
	})
}

func TestPipeline_PerEngineCircuitBreakerAndFidelityRollback(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ActiveComboID = ""
	cfg.Guardrails.CircuitBreaker = CircuitBreakerConfig{
		Enabled:          true,
		FailureThreshold: 3,
		CooldownSec:      30,
	}
	cfg.Guardrails.FidelityGate = FidelityGateConfig{
		Enabled:           true,
		MinPreservedRatio: 0.95,
		MinJSONKeyRatio:   0.90,
	}

	svc, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	fakeNow := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	svc.breaker.now = func() time.Time { return fakeNow }

	var flakyCalls atomic.Int32
	var shouldFail atomic.Bool
	shouldFail.Store(true)

	flaky := &mockTestEngine{
		id: EngineRTK,
		meta: EngineMeta{
			ID:            EngineRTK,
			Label:         "FlakyRTK",
			StackPriority: 10,
			Lossy:         true,
		},
		applyFn: func(_ context.Context, p *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
			n := flakyCalls.Add(1)
			if shouldFail.Load() {
				if n == 2 {
					panic("simulated engine panic")
				}
				return StepStats{}, errors.New("simulated engine failure")
			}
			return StepStats{OriginalTokens: p.EstimateTokens(), CompressedTokens: p.EstimateTokens()}, nil
		},
	}

	destructive := &mockTestEngine{
		id: EngineCaveman,
		meta: EngineMeta{
			ID:            EngineCaveman,
			Label:         "DestructiveCaveman",
			StackPriority: 20,
			Lossy:         true,
		},
		applyFn: func(_ context.Context, p *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
			orig := p.EstimateTokens()
			for i := range p.Messages {
				for _, s := range p.Messages[i].Slots {
					// Destroy numbers and diff hunk headers to trigger FidelityGate.
					s.Text = "compressed text without numbers or diff headers"
				}
			}
			return StepStats{OriginalTokens: orig, CompressedTokens: p.EstimateTokens(), TechniquesUsed: []string{"bad-caveman"}}, nil
		},
	}

	// Build registry with flaky RTK, destructive Caveman, real Lite, and real Headroom.
	reg := NewRegistry()
	reg.Register(NewLiteEngine())
	reg.Register(flaky)
	reg.Register(NewHeadroomEngine())
	reg.Register(destructive)
	svc.registry = reg

	cfg.Engines = map[EngineID]EngineToggle{
		EngineLite:     {Enabled: true},
		EngineRTK:      {Enabled: true},
		EngineHeadroom: {Enabled: true},
		EngineCaveman:  {Enabled: true},
	}

	// Build a >=8-row homogeneous JSON array so Headroom (lossless) converts it to TSV,
	// AND a prose message with diff hunk + numbers so destructive Caveman is rejected by FidelityGate.
	rows := make([]map[string]any, 0, 10)
	for i := 0; i < 10; i++ {
		rows = append(rows, map[string]any{
			"id":     i + 1,
			"name":   fmt.Sprintf("service-%02d", i+1),
			"status": "healthy",
			"region": "us-east-1",
		})
	}
	rowsJSON, _ := json.Marshal(rows)

	body := makeChatBody(t, "gpt-4o", []map[string]any{
		{"role": "user", "content": "Patch:\n@@ -10,4 +10,5 @@\nCheck error 504 on port 8080.\n\n\n\nTrailing spaces   "},
		{"role": "assistant", "content": string(rowsJSON)},
	})

	// Calls 1..3 trip the circuit breaker on RTK; FidelityGate rejects destructive Caveman;
	// lossless Headroom TSV conversion MUST survive and NOT be rejected by FidelityGate!
	for attempt := 1; attempt <= 3; attempt++ {
		out := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:   ProtocolOpenAIChat,
			Body:       body,
			ProviderID: "openai",
			Model:      "gpt-4o",
		})
		if !out.Compressed {
			t.Fatalf("attempt %d: expected safe engines (Lite/Headroom) to compress despite RTK failure and Caveman rejection", attempt)
		}
		if !strings.Contains(string(out.Body), "[10 rows]") {
			t.Fatalf("attempt %d: expected lossless Headroom TSV compaction to succeed without FidelityGate false rejection; body=%s", attempt, string(out.Body))
		}
		if !strings.Contains(string(out.Body), "@@ -10,4 +10,5 @@") || !strings.Contains(string(out.Body), "8080") {
			t.Fatalf("attempt %d: expected FidelityGate rollback to preserve diff hunk and numbers; body=%s", attempt, string(out.Body))
		}
		foundCavemanRejected := false
		for _, eb := range out.Stats.EngineBreakdown {
			if eb.Engine == EngineCaveman && eb.Rejected && eb.RejectReason != "" {
				foundCavemanRejected = true
			}
		}
		if !foundCavemanRejected {
			t.Fatalf("attempt %d: expected Caveman rejected in EngineBreakdown, got %+v", attempt, out.Stats.EngineBreakdown)
		}
	}

	if flakyCalls.Load() != 3 {
		t.Fatalf("expected 3 flaky calls before open, got %d", flakyCalls.Load())
	}

	// Call 4 within cooldown: RTK must be skipped by open circuit breaker (flakyCalls stays 3).
	out4 := svc.CompressRequest(context.Background(), RequestInput{
		Protocol:   ProtocolOpenAIChat,
		Body:       body,
		ProviderID: "openai",
		Model:      "gpt-4o",
	})
	if flakyCalls.Load() != 3 {
		t.Fatalf("expected open breaker to skip RTK on attempt 4, flakyCalls=%d", flakyCalls.Load())
	}
	breakerSkipped := false
	for _, eb := range out4.Stats.EngineBreakdown {
		if eb.Engine == EngineRTK && eb.Rejected && eb.RejectReason == "circuit_breaker_open" {
			breakerSkipped = true
		}
	}
	if !breakerSkipped {
		t.Fatalf("expected circuit_breaker_open in breakdown, got %+v", out4.Stats.EngineBreakdown)
	}

	// Advance past cooldown -> half-open probe succeeds and closes breaker.
	fakeNow = fakeNow.Add(31 * time.Second)
	shouldFail.Store(false)
	_ = svc.CompressRequest(context.Background(), RequestInput{
		Protocol:   ProtocolOpenAIChat,
		Body:       body,
		ProviderID: "openai",
		Model:      "gpt-4o",
	})
	if flakyCalls.Load() != 4 {
		t.Fatalf("expected half-open probe to invoke RTK once after cooldown, flakyCalls=%d", flakyCalls.Load())
	}
	if failures, open := svc.breaker.state(EngineRTK); open || failures != 0 {
		t.Fatalf("expected breaker closed after successful probe, got failures=%d open=%v", failures, open)
	}
}

func TestPipeline_AdaptiveBudgetEscalationSetsSourceAdaptive(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	t.Run("under budget preserves base plan", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.ActiveComboID = "safe-lossless"
		cfg.ContextBudget = ContextBudgetConfig{
			Mode:          "floor",
			Policy:        "reserve-output",
			OutputReserve: 4096,
			SafetyMargin:  1024,
		}
		plan := svc.resolvePlan(cfg, RequestInput{
			ProviderID:        "openai",
			Model:             "gpt-4o",
			ModelContextLimit: 128000,
		}, 10000)
		if plan.Source != "active-combo" {
			t.Fatalf("expected source=active-combo when under budget, got %s", plan.Source)
		}
		if plan.Adaptive == nil || !plan.Adaptive.Fit {
			t.Fatalf("expected adaptive fit=true, got %+v", plan.Adaptive)
		}
	})

	t.Run("reserve-output over budget escalates and sets source=adaptive", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.ActiveComboID = "safe-lossless"
		cfg.ContextBudget = ContextBudgetConfig{
			Mode:          "floor",
			Policy:        "reserve-output",
			OutputReserve: 4096,
			SafetyMargin:  1024,
		}
		// limit=16000 -> target=10880, estimated=15000 -> must escalate.
		plan := svc.resolvePlan(cfg, RequestInput{
			ProviderID:        "openai",
			Model:             "gpt-4o",
			ModelContextLimit: 16000,
		}, 15000)
		if plan.Source != "adaptive" {
			t.Fatalf("expected source=adaptive after escalation, got %q", plan.Source)
		}
		if plan.Mode != ModeStacked || !plan.AllowLossy {
			t.Fatalf("expected ModeStacked and AllowLossy=true, got %+v", plan)
		}
		if plan.Adaptive == nil || plan.Adaptive.Target != 10880 || len(plan.Adaptive.StagesApplied) == 0 {
			t.Fatalf("unexpected adaptive telemetry: %+v", plan.Adaptive)
		}
	})

	t.Run("percentage and absolute policies compute expected targets", func(t *testing.T) {
		cfgPct := DefaultConfig()
		cfgPct.Enabled = true
		cfgPct.ActiveComboID = ""
		cfgPct.Engines = map[EngineID]EngineToggle{}
		cfgPct.DefaultMode = ModeOff
		cfgPct.ContextBudget = ContextBudgetConfig{
			Mode:       "replace-autotrigger",
			Policy:     "percentage",
			Percentage: 0.5,
		}
		planPct := svc.resolvePlan(cfgPct, RequestInput{
			ProviderID:        "openai",
			Model:             "gpt-4o",
			ModelContextLimit: 10000,
		}, 9000)
		if planPct.Source != "adaptive" || planPct.Adaptive == nil || planPct.Adaptive.Target != 5000 {
			t.Fatalf("expected percentage target=5000 source=adaptive, got %+v", planPct)
		}

		cfgAbs := cfgPct
		cfgAbs.ContextBudget = ContextBudgetConfig{
			Mode:           "floor",
			Policy:         "absolute",
			AbsoluteBudget: 4096,
		}
		planAbs := svc.resolvePlan(cfgAbs, RequestInput{
			ProviderID:        "openai",
			Model:             "gpt-4o",
			ModelContextLimit: 128000,
		}, 8000)
		if planAbs.Source != "adaptive" || planAbs.Adaptive == nil || planAbs.Adaptive.Target != 4096 {
			t.Fatalf("expected absolute target=4096 source=adaptive, got %+v", planAbs)
		}
	})

	t.Run("auto-trigger fires when context budget is off", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.ActiveComboID = ""
		cfg.Engines = map[EngineID]EngineToggle{}
		cfg.DefaultMode = ModeOff
		cfg.ContextBudget.Mode = "off"
		cfg.AutoTriggerTokens = 5000
		cfg.AutoTriggerMode = ModeLite

		plan := svc.resolvePlan(cfg, RequestInput{ProviderID: "openai", Model: "gpt-4o"}, 6000)
		if plan.Source != "auto-trigger" || plan.Mode == ModeOff || len(plan.Pipeline) == 0 {
			t.Fatalf("expected auto-trigger plan, got %+v", plan)
		}
	})
}

func TestPipeline_PreviewDiffAndCompare(t *testing.T) {
	t.Run("BuildTokenDiff coalesces and enforces 1_000_000 LCS cell cap", func(t *testing.T) {
		orig := "Please basically check   the auth handler now."
		comp := "Check auth handler now."
		d := BuildTokenDiff(orig, comp)
		if d.Truncated {
			t.Fatalf("expected non-truncated diff for small input")
		}
		if len(d.Segments) == 0 {
			t.Fatalf("expected non-empty segments")
		}
		// Verify coalescing and lossless reconstruction of original and compressed strings.
		var reconOrig, reconComp strings.Builder
		for i, seg := range d.Segments {
			if i > 0 && d.Segments[i-1].Type == seg.Type {
				t.Fatalf("adjacent segments not coalesced at index %d: %+v", i, d.Segments)
			}
			switch seg.Type {
			case "equal":
				reconOrig.WriteString(seg.Text)
				reconComp.WriteString(seg.Text)
			case "removed":
				reconOrig.WriteString(seg.Text)
			case "added":
				reconComp.WriteString(seg.Text)
			default:
				t.Fatalf("unexpected segment type %q", seg.Type)
			}
		}
		if reconOrig.String() != orig || reconComp.String() != comp {
			t.Fatalf("diff reconstruction mismatch: orig=%q comp=%q", reconOrig.String(), reconComp.String())
		}

		// Exceed 1_000_000 LCS cells (>1000 tokens each -> >1M cells).
		huge := strings.Repeat("word ", 1200)
		dHuge := BuildTokenDiff(huge, huge+"extra")
		if !dHuge.Truncated || dHuge.Warning != "diff omitted: payload exceeds LCS cell budget" {
			t.Fatalf("expected truncated diff warning, got %+v", dHuge)
		}
	})

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ActiveComboID = "coding-agent"
	cfg.OutputStyles = OutputStylesConfig{
		Enabled: true,
		Styles:  []OutputStyleSelection{{ID: "terse-prose", Level: OutputStyleLevelFull}},
	}
	svc, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	body := makeChatBody(t, "gpt-4o", []map[string]any{
		{
			"role":    "user",
			"content": "Hello! Could you please basically explain why `ConnectDB()` failed at https://api.example.com/v1 with api_key=sk-1234567890abcdefghijklmnop in production? Thank you very much!",
		},
		{"role": "assistant", "content": "Inspecting logs now."},
		{"role": "user", "content": "Summarize the root cause."},
	})

	prev := svc.Preview(context.Background(), PreviewRequest{
		Protocol:   ProtocolOpenAIChat,
		Body:       body,
		ComboID:    "coding-agent",
		ProviderID: "openai",
		Model:      "gpt-4o",
	})
	if prev.Error != "" {
		t.Fatalf("Preview returned error: %s", prev.Error)
	}
	if prev.OriginalTokens <= 0 || len(prev.EngineBreakdown) == 0 {
		t.Fatalf("expected populated Preview breakdown, got %+v", prev)
	}
	if prev.RiskMaskedCount < 1 {
		t.Fatalf("expected RiskGate to mask sk- token in Preview, got %d", prev.RiskMaskedCount)
	}
	if !strings.Contains(string(prev.CompressedBody), "sk-1234567890abcdefghijklmnop") {
		t.Fatalf("expected RiskGate to restore secret verbatim in compressed preview")
	}
	if prev.PreservedBlockCount == 0 || len(prev.PreservedBlocks) == 0 {
		t.Fatalf("expected preserved blocks reported in Preview")
	}
	if prev.OutputStylesPreview == "" {
		t.Fatalf("expected OutputStylesPreview to be populated")
	}

	// Verify Preview is strictly dry-run (zero telemetry events recorded).
	logs, err := svc.ListLogs(50)
	if err != nil {
		t.Fatalf("ListLogs: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("Preview must never write telemetry events, found %d", len(logs))
	}

	// Verify Compare benchmarks requested engines and combos independently.
	cmp := svc.Compare(context.Background(), CompareRequest{
		Protocol: ProtocolOpenAIChat,
		Body:     body,
		Engines:  []EngineID{EngineLite, EngineCaveman},
		ComboIDs: []string{"safe-lossless", "coding-agent"},
	})
	if cmp.Error != "" {
		t.Fatalf("Compare returned error: %s", cmp.Error)
	}
	if len(cmp.Rows) != 4 {
		t.Fatalf("expected 4 comparison rows, got %d: %+v", len(cmp.Rows), cmp.Rows)
	}
	for i := 1; i < len(cmp.Rows); i++ {
		if cmp.Rows[i-1].TokensSaved < cmp.Rows[i].TokensSaved {
			t.Fatalf("expected compare rows sorted by TokensSaved DESC, got %+v", cmp.Rows)
		}
	}
}

func TestStore_SeededCombosCRUDAndTelemetryAnalytics(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := DefaultTelemetryDBPath(tmpDir)

	store, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 1. Verify 3 seeded built-in combos & default order.
	combos, err := store.ListCombos()
	if err != nil {
		t.Fatalf("ListCombos: %v", err)
	}
	if len(combos) != 3 {
		t.Fatalf("expected 3 seeded combos, got %d", len(combos))
	}
	if combos[0].ID != "safe-lossless" || !combos[0].IsDefault || !combos[0].IsBuiltin {
		t.Fatalf("expected safe-lossless first as default built-in, got %+v", combos[0])
	}

	// Lookup by exact ID and case-insensitive name.
	cByName, ok, err := store.GetCombo("coding agent (rtk + caveman)")
	if err != nil || !ok || cByName.ID != "coding-agent" {
		t.Fatalf("expected case-insensitive name match for coding-agent, got ok=%v err=%v c=%+v", ok, err, cByName)
	}

	// 2. Validation rejections on CreateCombo.
	if _, err := store.CreateCombo(Combo{Name: "", Pipeline: []PipelineStep{{Engine: EngineLite}}}); err == nil {
		t.Fatalf("expected error for empty combo name")
	}
	if _, err := store.CreateCombo(Combo{Name: "EmptyPipe", Pipeline: nil}); err == nil {
		t.Fatalf("expected error for empty pipeline")
	}
	if _, err := store.CreateCombo(Combo{Name: "BadEngine", Pipeline: []PipelineStep{{Engine: "not-a-real-engine"}}}); err == nil {
		t.Fatalf("expected error for invalid engine ID")
	}
	if _, err := store.CreateCombo(Combo{ID: "safe-lossless", Name: "Dup", Pipeline: []PipelineStep{{Engine: EngineLite}}}); err == nil {
		t.Fatalf("expected error for duplicate combo ID")
	}

	// 3. Create, Update, SetDefault, Delete protections.
	created, err := store.CreateCombo(Combo{
		ID:          "custom-fast",
		Name:        "Custom Fast",
		Description: "Fast test combo",
		Pipeline:    []PipelineStep{{Engine: EngineLite}, {Engine: EngineCaveman, Intensity: "lite"}},
	})
	if err != nil {
		t.Fatalf("CreateCombo: %v", err)
	}
	if created.IsBuiltin || created.IsDefault {
		t.Fatalf("expected non-builtin non-default custom combo, got %+v", created)
	}

	// Refuses deleting built-in combo.
	if err := store.DeleteCombo("coding-agent"); err == nil {
		t.Fatalf("expected error deleting built-in combo")
	}

	// Make custom-fast default -> deleting it MUST be refused.
	if err := store.SetDefaultCombo("custom-fast"); err != nil {
		t.Fatalf("SetDefaultCombo: %v", err)
	}
	if err := store.DeleteCombo("custom-fast"); err == nil {
		t.Fatalf("expected error deleting currently-default custom combo")
	}

	// Update custom-fast and reopen DB to verify persistence.
	updated, err := store.UpdateCombo("custom-fast", Combo{
		Name:        "Custom Fast V2",
		Description: "Updated",
		Pipeline:    []PipelineStep{{Engine: EngineSessionDedup}, {Engine: EngineLite}},
	})
	if err != nil || updated.Name != "Custom Fast V2" || !updated.IsDefault {
		t.Fatalf("UpdateCombo failed: err=%v updated=%+v", err, updated)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
	store, err = NewStore(dbPath)
	if err != nil {
		t.Fatalf("Reopen store: %v", err)
	}
	defer func() { _ = store.Close() }()

	gotAfterReopen, ok, err := store.GetCombo("custom-fast")
	if err != nil || !ok || gotAfterReopen.Name != "Custom Fast V2" || !gotAfterReopen.IsDefault {
		t.Fatalf("persistence check failed after reopen: ok=%v err=%v combo=%+v", ok, err, gotAfterReopen)
	}

	// Restore default to safe-lossless -> deleting custom-fast now succeeds.
	if err := store.SetDefaultCombo("safe-lossless"); err != nil {
		t.Fatalf("SetDefaultCombo safe-lossless: %v", err)
	}
	if err := store.DeleteCombo("custom-fast"); err != nil {
		t.Fatalf("DeleteCombo custom-fast: %v", err)
	}

	// 4. Record events spanning 24h, 7d, 30d, and >30d to verify analytics windows.
	nowMs := time.Now().UnixMilli()
	dayMs := int64(24 * time.Hour / time.Millisecond)

	events := []EventRecord{
		{
			TimestampMs:      nowMs - 1000,
			Provider:         "openai",
			Model:            "gpt-4o",
			Mode:             ModeStacked,
			Source:           "active-combo",
			ComboID:          "coding-agent",
			OriginalTokens:   1000,
			CompressedTokens: 400,
			TokensSaved:      600,
			SavingsPercent:   60.0,
			DurationMs:       12,
			EngineBreakdown: []EngineBreakdown{
				{Engine: EngineRTK, OriginalTokens: 1000, CompressedTokens: 600, SavingsPercent: 40, DurationMs: 5},
				{Engine: EngineCaveman, OriginalTokens: 600, CompressedTokens: 400, SavingsPercent: 33.3, DurationMs: 7},
			},
		},
		{
			TimestampMs:      nowMs - 2000,
			Provider:         "gemini",
			Model:            "gemini-2.5-pro",
			Mode:             ModeOff,
			Source:           "excluded",
			OriginalTokens:   500,
			CompressedTokens: 500,
			TokensSaved:      0,
			SavingsPercent:   0,
			DurationMs:       2,
			SkipReason:       "excluded",
		},
		{
			TimestampMs:      nowMs - 3*dayMs,
			Provider:         "claude",
			Model:            "claude-sonnet-4",
			Mode:             ModeStacked,
			Source:           "adaptive",
			OriginalTokens:   2000,
			CompressedTokens: 1000,
			TokensSaved:      1000,
			SavingsPercent:   50.0,
			DurationMs:       20,
			FallbackApplied:  false,
			EngineBreakdown: []EngineBreakdown{
				{Engine: EngineLite, OriginalTokens: 2000, CompressedTokens: 1000, SavingsPercent: 50, DurationMs: 20},
			},
		},
		{
			TimestampMs:      nowMs - 20*dayMs,
			Provider:         "openai",
			Model:            "gpt-4o",
			Mode:             ModeStacked,
			Source:           "active-combo",
			OriginalTokens:   800,
			CompressedTokens: 800,
			TokensSaved:      0,
			SavingsPercent:   0,
			DurationMs:       8,
			FallbackApplied:  true,
		},
		{
			TimestampMs:      nowMs - 45*dayMs,
			Provider:         "openai",
			Model:            "gpt-4o",
			Mode:             ModeLite,
			Source:           "default",
			OriginalTokens:   1000,
			CompressedTokens: 800,
			TokensSaved:      200,
			SavingsPercent:   20.0,
			DurationMs:       4,
		},
	}
	for _, ev := range events {
		if err := store.RecordEvent(ev); err != nil {
			t.Fatalf("RecordEvent: %v", err)
		}
	}

	a24, err := store.QueryAnalytics("24h")
	if err != nil {
		t.Fatalf("QueryAnalytics 24h: %v", err)
	}
	if a24.TotalAttempts != 2 || a24.CompressedRequests != 1 || a24.SkippedRequests != 1 || a24.TokensSaved != 600 {
		t.Fatalf("unexpected 24h analytics: %+v", a24)
	}
	if len(a24.ByEngine) != 2 || len(a24.ByProvider) != 2 || len(a24.HourlySeries) == 0 {
		t.Fatalf("expected by_engine, by_provider, and hourly_series in 24h analytics: %+v", a24)
	}

	a7, err := store.QueryAnalytics("7d")
	if err != nil {
		t.Fatalf("QueryAnalytics 7d: %v", err)
	}
	if a7.TotalAttempts != 3 || a7.TokensSaved != 1600 {
		t.Fatalf("unexpected 7d analytics: %+v", a7)
	}

	a30, err := store.QueryAnalytics("30d")
	if err != nil {
		t.Fatalf("QueryAnalytics 30d: %v", err)
	}
	if a30.TotalAttempts != 4 || a30.ValidationFallbacks != 1 {
		t.Fatalf("unexpected 30d analytics: %+v", a30)
	}

	aAll, err := store.QueryAnalytics("all")
	if err != nil {
		t.Fatalf("QueryAnalytics all: %v", err)
	}
	if aAll.TotalAttempts != 5 || aAll.TokensSaved != 1800 {
		t.Fatalf("unexpected all analytics: %+v", aAll)
	}

	// ListEvents clamping and ClearEvents.
	rows, err := store.ListEvents(0)
	if err != nil || len(rows) != 5 {
		t.Fatalf("expected 5 rows with default limit, got len=%d err=%v", len(rows), err)
	}
	rows2, err := store.ListEvents(2)
	if err != nil || len(rows2) != 2 {
		t.Fatalf("expected 2 rows with limit=2, got len=%d err=%v", len(rows2), err)
	}

	// Test auto-pruning cap deterministically with a small maxEvents override.
	store.maxEvents = 3
	store.pruneInterval = 1
	if err := store.RecordEvent(EventRecord{TimestampMs: nowMs, Provider: "openai", Model: "gpt-4o", Mode: ModeLite}); err != nil {
		t.Fatalf("RecordEvent prune trigger: %v", err)
	}
	prunedRows, err := store.ListEvents(50)
	if err != nil || len(prunedRows) != 3 {
		t.Fatalf("expected auto-prune to retain 3 newest events, got %d err=%v", len(prunedRows), err)
	}

	if err := store.ClearEvents(); err != nil {
		t.Fatalf("ClearEvents: %v", err)
	}
	afterClear, err := store.ListEvents(50)
	if err != nil || len(afterClear) != 0 {
		t.Fatalf("expected 0 events after ClearEvents, got %d err=%v", len(afterClear), err)
	}

	// 5. Verify Service RTK Admin facades (catalog, test, TOML validate/install/reload, raw output, discover/learn).
	svcDir := t.TempDir()
	svc, err := NewService(svcDir, nil, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService RTK facade: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if _, err := os.Stat(filepath.Join(svcDir, "compression", "telemetry.db")); err != nil {
		t.Fatalf("expected telemetry.db created under <dataDir>/compression/: %v", err)
	}
	if svc.RtkCustomFiltersDir() != filepath.Join(svcDir, "compression", "rtk") {
		t.Fatalf("unexpected RtkCustomFiltersDir: %s", svc.RtkCustomFiltersDir())
	}

	filters, _ := svc.RtkFilterCatalog()
	if len(filters) < 56 {
		t.Fatalf("expected at least 56 embedded RTK filters, got %d", len(filters))
	}

	tomlDoc := []byte(`
schema_version = 1

[filters.custom-demo]
description = "Demo filter"
match_command = "^demo-cli\\b"
strip_lines_matching = ["^DEBUG: verbose"]

[[tests.custom-demo]]
name = "drops debug lines"
input = "DEBUG: verbose trace line 1\nINFO: kept output line"
expected = "INFO: kept output line"
`)
	valRes, err := svc.ValidateRtkToml(tomlDoc)
	if err != nil || !valRes.Passed {
		t.Fatalf("ValidateRtkToml failed: err=%v res=%+v", err, valRes)
	}
	instRes, err := svc.InstallRtkToml(tomlDoc, true)
	if err != nil || instRes.InstalledPath == "" {
		t.Fatalf("InstallRtkToml failed: err=%v res=%+v", err, instRes)
	}
	if err := svc.ReloadRtkCustomFilters(); err != nil {
		t.Fatalf("ReloadRtkCustomFilters: %v", err)
	}

	rtkTest := svc.TestRtk(RtkTestRequest{
		Command: "demo-cli run",
		Text:    "DEBUG: verbose trace line 1\nDEBUG: verbose trace line 2\nDEBUG: verbose trace line 3\nINFO: kept output line",
	})
	if !rtkTest.Compressed || rtkTest.FilterID != "custom-demo" {
		t.Fatalf("expected custom-demo filter applied in TestRtk, got %+v", rtkTest)
	}

	// Verify CavemanRules, ReadRtkRawOutput, DiscoverRtkNoise, and LearnRtkFilter facades.
	cavemanView := svc.CavemanRules("")
	if len(cavemanView.RulesByLang["en"]) < 49 || len(cavemanView.RulesByLang["vi"]) == 0 || len(cavemanView.OutputStyles) != 6 {
		t.Fatalf("unexpected CavemanRules view: en=%d vi=%d styles=%d", len(cavemanView.RulesByLang["en"]), len(cavemanView.RulesByLang["vi"]), len(cavemanView.OutputStyles))
	}
	ptr1, err := svc.rtkEngine.RawStore().Persist("downloading layer 101ms\nstep complete\n", RawOutputPersistOptions{
		Retention: RtkRawRetentionAlways,
		Command:   "mybuild run",
	})
	if err != nil || ptr1 == nil {
		t.Fatalf("persist raw sample 1: err=%v ptr=%v", err, ptr1)
	}
	_, err = svc.rtkEngine.RawStore().Persist("downloading layer 204ms\nstep complete\n", RawOutputPersistOptions{
		Retention: RtkRawRetentionAlways,
		Command:   "mybuild run",
	})
	if err != nil {
		t.Fatalf("persist raw sample 2: %v", err)
	}
	rawBytes, err := svc.ReadRtkRawOutput(ptr1.ID)
	if err != nil || !strings.Contains(string(rawBytes), "downloading layer 101ms") {
		t.Fatalf("ReadRtkRawOutput failed: err=%v body=%q", err, string(rawBytes))
	}
	disc, err := svc.DiscoverRtkNoise(50)
	if err != nil || disc.SampleCount < 2 || len(disc.Candidates) == 0 {
		t.Fatalf("DiscoverRtkNoise failed: err=%v res=%+v", err, disc)
	}
	learned, err := svc.LearnRtkFilter("mybuild run", 50)
	if err != nil || learned.SampleCount < 2 || learned.Filter.ID == "" {
		t.Fatalf("LearnRtkFilter failed: err=%v res=%+v", err, learned)
	}
}

func TestService_ConcurrencyStressAndCleanShutdown(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ActiveComboID = "coding-agent"
	cfg.Guardrails.LiveZone.Enabled = true
	cfg.OutputStyles = OutputStylesConfig{
		Enabled: true,
		Styles:  []OutputStyleSelection{{ID: "terse-prose", Level: OutputStyleLevelLite}},
	}

	svc, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService stress: %v", err)
	}

	body := makeChatBody(t, "gpt-4o", []map[string]any{
		{"role": "user", "content": "Hello! Please basically inspect the api_key=sk-abcdefghijklmnopqrstuvwxyz1234 failure in /app/server.go right now."},
		{"role": "assistant", "content": "Checking /app/server.go."},
		{"role": "user", "content": "Show me the next step."},
	})

	const workers = 16
	const iters = 15
	var wg sync.WaitGroup
	wg.Add(workers)

	for w := 0; w < workers; w++ {
		workerID := w
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				out := svc.CompressRequest(context.Background(), RequestInput{
					Protocol:      ProtocolOpenAIChat,
					Body:          body,
					ProviderID:    "gemini",
					Model:         "gemini-2.5-pro",
					PrincipalID:   fmt.Sprintf("key-%d", workerID%4),
					SessionID:     fmt.Sprintf("sess-%d", workerID%4),
					ForceLiveZone: true,
				})
				if len(out.Body) == 0 {
					t.Errorf("empty output body on worker %d iter %d", workerID, i)
				}
				if i%5 == 0 {
					_, _ = svc.ListCombos()
					_, _ = svc.QueryAnalytics("24h")
				}
			}
		}()
	}

	// Let some requests run, then close concurrently while goroutines are still finishing!
	time.Sleep(15 * time.Millisecond)
	if err := svc.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	// Second Close must be idempotent.
	if err := svc.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	wg.Wait()

	// CompressRequest after Close must still fail-open without panicking.
	afterClose := svc.CompressRequest(context.Background(), RequestInput{
		Protocol:   ProtocolOpenAIChat,
		Body:       body,
		ProviderID: "openai",
		Model:      "gpt-4o",
	})
	if len(afterClose.Body) == 0 {
		t.Fatalf("expected non-empty fail-open body after Close")
	}
}

func TestReviewRegressions_AllFindings(t *testing.T) {
	t.Run("Finding1_SafeHeaderAndKeyNeverEscalatedByAdaptive", func(t *testing.T) {
		svc, err := NewService(t.TempDir(), nil, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		for _, budgetMode := range []string{"floor", "replace-autotrigger"} {
			cfg := DefaultConfig()
			cfg.Enabled = true
			cfg.AllowRequestHeaderOverride = true
			cfg.ContextBudget = ContextBudgetConfig{
				Mode:           budgetMode,
				Policy:         "absolute",
				AbsoluteBudget: 2048,
			}

			// Explicit header "safe" must never escalate to lossy.
			planHdr := svc.resolvePlan(cfg, RequestInput{
				ProviderID:        "openai",
				Model:             "gpt-4o",
				RequestHeader:     "safe",
				ModelContextLimit: 128000,
			}, 10000)
			if planHdr.AllowLossy || planHdr.Source != "request-header" {
				t.Fatalf("mode=%s header=safe was escalated: %+v", budgetMode, planHdr)
			}
			if planHasLossyEngine(planHdr.Pipeline, svc.registry) {
				t.Fatalf("mode=%s header=safe contains lossy engine: %+v", budgetMode, planHdr.Pipeline)
			}

			// Explicit KeyOverride{Mode: "safe"} must never escalate to lossy.
			planKey := svc.resolvePlan(cfg, RequestInput{
				ProviderID:        "openai",
				Model:             "gpt-4o",
				KeyOverride:       &KeyOverride{Mode: "safe"},
				ModelContextLimit: 128000,
			}, 10000)
			if planKey.AllowLossy || planKey.Source != "api-key" {
				t.Fatalf("mode=%s key=safe was escalated: %+v", budgetMode, planKey)
			}
			if planHasLossyEngine(planKey.Pipeline, svc.registry) {
				t.Fatalf("mode=%s key=safe contains lossy engine: %+v", budgetMode, planKey.Pipeline)
			}
		}

		// In replace-autotrigger, explicit header engine:lite defers to explicit source.
		cfgReplace := DefaultConfig()
		cfgReplace.Enabled = true
		cfgReplace.AllowRequestHeaderOverride = true
		cfgReplace.ContextBudget = ContextBudgetConfig{
			Mode:           "replace-autotrigger",
			Policy:         "absolute",
			AbsoluteBudget: 2048,
		}
		planExplicit := svc.resolvePlan(cfgReplace, RequestInput{
			ProviderID:        "openai",
			Model:             "gpt-4o",
			RequestHeader:     "engine:lite",
			ModelContextLimit: 128000,
		}, 10000)
		if planExplicit.Source != "request-header" || len(planExplicit.Pipeline) != 1 || planExplicit.Pipeline[0].Engine != EngineLite {
			t.Fatalf("replace-autotrigger overrode explicit header engine:lite: %+v", planExplicit)
		}
	})

	t.Run("Finding2_CircuitBreakerSingleHalfOpenProbeConcurrency", func(t *testing.T) {
		b := newEngineBreaker()
		fakeNow := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		b.now = func() time.Time { return fakeNow }
		cbCfg := CircuitBreakerConfig{Enabled: true, FailureThreshold: 2, CooldownSec: 30}

		b.recordFailure(EngineRTK, cbCfg)
		b.recordFailure(EngineRTK, cbCfg)
		if b.canRun(EngineRTK, cbCfg) {
			t.Fatalf("expected breaker open before cooldown")
		}

		// Advance past cooldown and launch concurrent callers; EXACTLY ONE may probe.
		fakeNow = fakeNow.Add(31 * time.Second)
		const callers = 12
		var allowed atomic.Int32
		var startGate sync.WaitGroup
		var done sync.WaitGroup
		startGate.Add(1)
		done.Add(callers)

		for i := 0; i < callers; i++ {
			go func() {
				defer done.Done()
				startGate.Wait()
				if b.canRun(EngineRTK, cbCfg) {
					allowed.Add(1)
				}
			}()
		}
		startGate.Done()
		done.Wait()

		if allowed.Load() != 1 {
			t.Fatalf("expected exactly 1 half-open probe allowed under concurrency, got %d", allowed.Load())
		}
		// Subsequent call while probe is still in-flight must also be rejected.
		if b.canRun(EngineRTK, cbCfg) {
			t.Fatalf("expected second probe rejected while halfOpenProbing is active")
		}
		// Failed probe re-opens breaker and clears halfOpenProbing.
		b.recordFailure(EngineRTK, cbCfg)
		if b.canRun(EngineRTK, cbCfg) {
			t.Fatalf("expected breaker re-opened immediately after failed half-open probe")
		}
		// Advance past cooldown again -> single probe succeeds -> breaker closes.
		fakeNow = fakeNow.Add(31 * time.Second)
		if !b.canRun(EngineRTK, cbCfg) {
			t.Fatalf("expected half-open probe allowed after second cooldown")
		}
		b.recordSuccess(EngineRTK, cbCfg)
		if !b.canRun(EngineRTK, cbCfg) || !b.canRun(EngineRTK, cbCfg) {
			t.Fatalf("expected closed breaker to allow concurrent calls after successful probe")
		}
	})

	t.Run("Finding3_RiskGateSentinelProtectedWhenFidelityGateDisabled", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.ActiveComboID = ""
		cfg.Guardrails.RiskGate.Enabled = true
		cfg.Guardrails.FidelityGate.Enabled = false
		cfg.Engines = map[EngineID]EngineToggle{EngineCaveman: {Enabled: true}}

		const secret = "sk-9876543210abcdefghijklmnop"
		body := makeChatBody(t, "gpt-4o", []map[string]any{
			{"role": "user", "content": "Inspect api_key=" + secret + " on production."},
		})

		// Case A: engine drops the RiskGate sentinel -> step must be rolled back even with FidelityGate off.
		dropper := &mockTestEngine{
			id: EngineCaveman,
			meta: EngineMeta{
				ID:            EngineCaveman,
				Label:         "SentinelDropper",
				StackPriority: 20,
				Lossy:         true,
			},
			applyFn: func(_ context.Context, p *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
				orig := p.EstimateTokens()
				for i := range p.Messages {
					for _, s := range p.Messages[i].Slots {
						s.Text = "mangled without secret sentinel"
					}
				}
				return StepStats{OriginalTokens: orig, CompressedTokens: p.EstimateTokens(), TechniquesUsed: []string{"drop"}}, nil
			},
		}
		svcA, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService A: %v", err)
		}
		defer func() { _ = svcA.Close() }()
		regA := NewRegistry()
		regA.Register(dropper)
		svcA.registry = regA

		outA := svcA.CompressRequest(context.Background(), RequestInput{
			Protocol:   ProtocolOpenAIChat,
			Body:       body,
			ProviderID: "openai",
			Model:      "gpt-4o",
		})
		if !strings.Contains(string(outA.Body), secret) {
			t.Fatalf("expected secret restored verbatim when FidelityGate is disabled, got %s", string(outA.Body))
		}
		if strings.Contains(string(outA.Body), riskSentinelPrefix) {
			t.Fatalf("leaked risk sentinel prefix into output body")
		}

		// Case B: engine keeps real sentinel AND injects a corrupted/residual risk sentinel prefix ->
		// post-restore residual sentinel scan must fail-open to originalBody.
		injector := &mockTestEngine{
			id: EngineCaveman,
			meta: EngineMeta{
				ID:            EngineCaveman,
				Label:         "ResidualInjector",
				StackPriority: 20,
				Lossy:         true,
			},
			applyFn: func(_ context.Context, p *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
				orig := p.EstimateTokens()
				for i := range p.Messages {
					for _, s := range p.Messages[i].Slots {
						s.Text = s.Text + " " + riskSentinelPrefix + "corrupted"
					}
				}
				return StepStats{OriginalTokens: orig, CompressedTokens: p.EstimateTokens(), TechniquesUsed: []string{"inject"}}, nil
			},
		}
		svcB, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService B: %v", err)
		}
		defer func() { _ = svcB.Close() }()
		regB := NewRegistry()
		regB.Register(injector)
		svcB.registry = regB

		outB := svcB.CompressRequest(context.Background(), RequestInput{
			Protocol:   ProtocolOpenAIChat,
			Body:       body,
			ProviderID: "openai",
			Model:      "gpt-4o",
		})
		if !outB.Stats.FallbackApplied || string(outB.Body) != string(body) {
			t.Fatalf("expected residual risk sentinel to fail-open to originalBody, got fallback=%v body=%q", outB.Stats.FallbackApplied, string(outB.Body))
		}
	})

	t.Run("Finding4_LiveZoneOutputStylesInflationGuardPreservesFrozenPrefix", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.ActiveComboID = ""
		cfg.Engines = map[EngineID]EngineToggle{EngineLite: {Enabled: true}}
		cfg.Guardrails.LiveZone.Enabled = true
		cfg.OutputStyles = OutputStylesConfig{
			Enabled: true,
			Styles:  []OutputStyleSelection{{ID: "terse-prose", Level: OutputStyleLevelLite}},
		}

		var turn atomic.Int32
		turn.Store(1)
		hybrid := &mockTestEngine{
			id: EngineLite,
			meta: EngineMeta{
				ID:            EngineLite,
				Label:         "TurnAwareEngine",
				StackPriority: 5,
				Lossy:         false,
			},
			applyFn: func(_ context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
				orig := p.EstimateTokens()
				if turn.Load() == 1 {
					// Turn 1: shrink message 1 (user_0 after inserted system msg) cleanly.
					for i := range p.Messages {
						if p.Messages[i].Index < opts.LiveStartIndex || p.Messages[i].Role != "user" {
							continue
						}
						for _, s := range p.Messages[i].Slots {
							s.Text = "COMPACT_TURN1_PREFIX"
						}
					}
					return StepStats{OriginalTokens: orig, CompressedTokens: p.EstimateTokens(), TechniquesUsed: []string{"turn1-shrink"}}, nil
				}
				// Turn 2: inflate live tail message so InflationGuard triggers rollback.
				for i := range p.Messages {
					if p.Messages[i].Index < opts.LiveStartIndex {
						continue
					}
					for _, s := range p.Messages[i].Slots {
						s.Text += " " + strings.Repeat("inflated live tail tokens ", 30)
					}
				}
				return StepStats{OriginalTokens: orig, CompressedTokens: p.EstimateTokens(), TechniquesUsed: []string{"turn2-inflate"}}, nil
			},
		}

		svc, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer func() { _ = svc.Close() }()
		reg := NewRegistry()
		reg.Register(hybrid)
		svc.registry = reg

		longTurn1 := "This is a deliberately verbose first turn message with lots of extra filler words that should shrink on Turn 1."
		body1 := makeChatBody(t, "gemini-2.5-pro", []map[string]any{
			{"role": "user", "content": longTurn1},
		})
		out1 := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          body1,
			ProviderID:    "gemini",
			Model:         "gemini-2.5-pro",
			SessionID:     "sess-f4",
			ForceLiveZone: true,
		})
		if !strings.Contains(string(out1.Body), "COMPACT_TURN1_PREFIX") || !strings.Contains(string(out1.Body), "[Unified2API Output Styles]") {
			t.Fatalf("expected compressed prefix and output styles on turn 1, got %s", string(out1.Body))
		}

		// Turn 2: live tail inflates -> InflationGuard rolls back ONLY live tail, keeping BOTH
		// Output Styles AND Turn-1 frozen COMPACT_TURN1_PREFIX intact!
		turn.Store(2)
		body2 := makeChatBody(t, "gemini-2.5-pro", []map[string]any{
			{"role": "user", "content": longTurn1},
			{"role": "assistant", "content": "Understood."},
			{"role": "user", "content": "Second turn question."},
		})
		out2 := svc.CompressRequest(context.Background(), RequestInput{
			Protocol:      ProtocolOpenAIChat,
			Body:          body2,
			ProviderID:    "gemini",
			Model:         "gemini-2.5-pro",
			SessionID:     "sess-f4",
			ForceLiveZone: true,
		})
		if !out2.Stats.LiveZoneHit || !out2.Stats.FallbackApplied {
			t.Fatalf("expected LiveZoneHit=true and FallbackApplied=true on turn 2, got %+v", out2.Stats)
		}
		body2Str := string(out2.Body)
		if !strings.Contains(body2Str, "COMPACT_TURN1_PREFIX") {
			t.Fatalf("InflationGuard lost frozen Turn-1 prefix on turn 2! body=%s", body2Str)
		}
		if strings.Contains(body2Str, longTurn1) {
			t.Fatalf("Turn 2 reverted frozen prefix back to uncompressed longTurn1! body=%s", body2Str)
		}
		if !strings.Contains(body2Str, "[Unified2API Output Styles]") {
			t.Fatalf("Turn 2 lost Output Styles on rollback! body=%s", body2Str)
		}
		if strings.Contains(body2Str, "inflated live tail tokens") {
			t.Fatalf("Turn 2 kept inflated live tail tokens! body=%s", body2Str)
		}
	})

	t.Run("Finding5_AutoTriggerPromotesWeakerNonOffBaseline", func(t *testing.T) {
		svc, err := NewService(t.TempDir(), nil, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		// Weaker baseline DefaultMode: ModeLite -> AutoTriggerMode: ModeStandard must promote.
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.ActiveComboID = ""
		cfg.Engines = map[EngineID]EngineToggle{}
		cfg.DefaultMode = ModeLite
		cfg.ContextBudget.Mode = "off"
		cfg.AutoTriggerTokens = 4000
		cfg.AutoTriggerMode = ModeStandard

		plan := svc.resolvePlan(cfg, RequestInput{ProviderID: "openai", Model: "gpt-4o"}, 5000)
		if plan.Source != "auto-trigger" || plan.Mode != ModeStandard {
			t.Fatalf("expected auto-trigger to promote ModeLite to ModeStandard, got %+v", plan)
		}

		// Weaker lossless global engines -> AutoTriggerMode: ModeAggressive must promote.
		cfgEngines := cfg
		cfgEngines.Engines = map[EngineID]EngineToggle{EngineSessionDedup: {Enabled: true}, EngineLite: {Enabled: true}}
		cfgEngines.AutoTriggerMode = ModeAggressive
		planEng := svc.resolvePlan(cfgEngines, RequestInput{ProviderID: "openai", Model: "gpt-4o"}, 5000)
		if planEng.Source != "auto-trigger" || planEng.Mode != ModeAggressive {
			t.Fatalf("expected auto-trigger to promote lossless global engines to ModeAggressive, got %+v", planEng)
		}

		// Active combo must NOT be overridden by auto-trigger.
		cfgCombo := cfg
		cfgCombo.ActiveComboID = "safe-lossless"
		planCombo := svc.resolvePlan(cfgCombo, RequestInput{ProviderID: "openai", Model: "gpt-4o"}, 5000)
		if planCombo.Source != "active-combo" {
			t.Fatalf("expected active-combo not overridden by auto-trigger, got %+v", planCombo)
		}
	})

	t.Run("Finding6_And_Finding10_StudioResponsesTextCompareSortAndFidelityCount", func(t *testing.T) {
		svc, err := NewService(t.TempDir(), nil, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		verboseText := "Hello! Could you please basically help me really understand why the database connection pool is actually timing out right now? Thank you very much!"
		prev := svc.Preview(context.Background(), PreviewRequest{
			Protocol: ProtocolOpenAIResponses,
			Text:     verboseText,
			ComboID:  "coding-agent",
		})
		if prev.Error != "" {
			t.Fatalf("Preview with Text + ProtocolOpenAIResponses failed: %s", prev.Error)
		}
		if prev.OriginalTokens <= 0 || !strings.Contains(string(prev.CompressedBody), `"input"`) {
			t.Fatalf("expected valid OpenAI Responses preview output, got %+v body=%s", prev, string(prev.CompressedBody))
		}

		// Compare with Responses Text + an invalid engine ID -> errored row MUST sort strictly last
		// even when valid rows have TokensSaved == 0.
		cmp := svc.Compare(context.Background(), CompareRequest{
			Protocol: ProtocolOpenAIResponses,
			Text:     "Short prompt.",
			Engines:  []EngineID{"aaa-unknown-engine", EngineSessionDedup, EngineLite},
		})
		if cmp.Error != "" {
			t.Fatalf("Compare with Text + ProtocolOpenAIResponses failed: %s", cmp.Error)
		}
		if len(cmp.Rows) != 3 {
			t.Fatalf("expected 3 compare rows, got %d", len(cmp.Rows))
		}
		last := cmp.Rows[len(cmp.Rows)-1]
		if last.Error == "" || last.ID != "aaa-unknown-engine" {
			t.Fatalf("expected errored row sorted strictly last, got rows=%+v", cmp.Rows)
		}

		// Preview FidelityRejectedCount must NOT count engine panics/errors as fidelity rejections.
		panicker := &mockTestEngine{
			id: EngineCaveman,
			meta: EngineMeta{
				ID:            EngineCaveman,
				Label:         "Panicker",
				StackPriority: 20,
				Lossy:         true,
			},
			applyFn: func(_ context.Context, _ *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
				return StepStats{}, errors.New("boom")
			},
		}
		reg := NewRegistry()
		reg.Register(panicker)
		svc.registry = reg

		prevErr := svc.Preview(context.Background(), PreviewRequest{
			Protocol: ProtocolOpenAIChat,
			Text:     "Test panic count isolation.",
			Pipeline: []PipelineStep{{Engine: EngineCaveman}},
		})
		if prevErr.FidelityRejectedCount != 0 {
			t.Fatalf("expected FidelityRejectedCount=0 for engine error (not fidelity rejection), got %d", prevErr.FidelityRejectedCount)
		}
	})

	t.Run("Finding7_ConsistentComboAllowLossyAcrossEntryPoints", func(t *testing.T) {
		svc, err := NewService(t.TempDir(), nil, newSilentLogger())
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.AllowRequestHeaderOverride = true

		// safe-lossless via header combo:safe-lossless and via KeyOverride must keep AllowLossy=false.
		pHdr := svc.resolvePlan(cfg, RequestInput{RequestHeader: "combo:safe-lossless"}, 100)
		pKey := svc.resolvePlan(cfg, RequestInput{KeyOverride: &KeyOverride{Mode: "combo", ComboID: "safe-lossless"}}, 100)
		pAct := svc.resolvePlan(cfg, RequestInput{}, 100)
		if pHdr.AllowLossy || pKey.AllowLossy || pAct.AllowLossy {
			t.Fatalf("expected safe-lossless AllowLossy=false consistently, got hdr=%v key=%v active=%v", pHdr.AllowLossy, pKey.AllowLossy, pAct.AllowLossy)
		}

		// coding-agent via header and KeyOverride must have AllowLossy=true.
		pHdrLossy := svc.resolvePlan(cfg, RequestInput{RequestHeader: "combo:coding-agent"}, 100)
		pKeyLossy := svc.resolvePlan(cfg, RequestInput{KeyOverride: &KeyOverride{Mode: "combo", ComboID: "coding-agent"}}, 100)
		if !pHdrLossy.AllowLossy || !pKeyLossy.AllowLossy {
			t.Fatalf("expected coding-agent AllowLossy=true consistently, got hdr=%v key=%v", pHdrLossy.AllowLossy, pKeyLossy.AllowLossy)
		}
	})

	t.Run("Finding8_QueryAnalyticsCountsPartialFallbackAsCompressed", func(t *testing.T) {
		store, err := NewStore(DefaultTelemetryDBPath(t.TempDir()))
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		nowMs := time.Now().UnixMilli()
		if err := store.RecordEvent(EventRecord{
			TimestampMs:      nowMs,
			Provider:         "openai",
			Model:            "gpt-4o",
			Mode:             ModeStacked,
			Source:           "active-combo",
			OriginalTokens:   1000,
			CompressedTokens: 700,
			TokensSaved:      300,
			SavingsPercent:   30.0,
			DurationMs:       10,
			FallbackApplied:  true, // single-slot fallback while other slots saved 300 tokens
		}); err != nil {
			t.Fatalf("RecordEvent: %v", err)
		}

		snap, err := store.QueryAnalytics("24h")
		if err != nil {
			t.Fatalf("QueryAnalytics: %v", err)
		}
		if snap.CompressedRequests != 1 || snap.SkippedRequests != 0 || snap.ValidationFallbacks != 1 {
			t.Fatalf("expected partial fallback with savings counted as compressed=1 skipped=0 fallbacks=1, got %+v", snap)
		}
	})
}

func TestService_CompressRequestConcurrencyLimitFailsOpen(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	svc, err := NewService(t.TempDir(), func() *Config { return CloneConfig(&cfg) }, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if cap(svc.compressSem) < 4 || cap(svc.compressSem) > 16 {
		t.Fatalf("unexpected compressSem capacity: %d", cap(svc.compressSem))
	}
	// Saturate all semaphore slots.
	for i := 0; i < cap(svc.compressSem); i++ {
		svc.compressSem <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(svc.compressSem); i++ {
			<-svc.compressSem
		}
	}()

	orig := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"Please basically compress this text."}]}`)
	out := svc.CompressRequest(context.Background(), RequestInput{
		Protocol:   ProtocolOpenAIChat,
		Body:       orig,
		ProviderID: "opencode",
		Model:      "gpt-4o",
	})
	if out.Compressed || out.SkipReason != "concurrency_limit" {
		t.Fatalf("expected concurrency_limit fail-open, got compressed=%v skip=%q", out.Compressed, out.SkipReason)
	}
	if string(out.Body) != string(orig) {
		t.Fatalf("expected original body untouched on concurrency_limit")
	}
}

func TestPipeline_MissingKeyComboFailsClosedToSafeLossless(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil, newSilentLogger())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ActiveComboID = "maximum-savings"
	cfg.AllowRequestHeaderOverride = true
	cfg.ContextBudget = ContextBudgetConfig{
		Mode:           "floor",
		Policy:         "absolute",
		AbsoluteBudget: 1024,
	}

	plan := svc.resolvePlan(cfg, RequestInput{
		ProviderID:    "opencode",
		Model:         "gpt-4o",
		KeyOverride:   &KeyOverride{Mode: "combo", ComboID: "deleted-custom-combo"},
		RequestHeader: "allow-lossy",
	}, 10000)

	if plan.Source != "api-key" {
		t.Fatalf("missing key combo leaked out of Layer 3: source=%q, want api-key", plan.Source)
	}
	if plan.AllowLossy {
		t.Fatalf("missing key combo must fail closed to AllowLossy=false, got true (plan=%+v)", plan)
	}
	if len(plan.Pipeline) != len(SafeLosslessPipeline()) {
		t.Fatalf("missing key combo must resolve to SafeLosslessPipeline, got %+v", plan.Pipeline)
	}
}

func TestInferModelContextLimitAndAbsoluteWithoutLimit(t *testing.T) {
	cases := []struct {
		provider string
		model    string
		want     int
	}{
		{"gemini", "gemini-2.5-pro", 1_000_000},
		{"claude", "claude-sonnet-4-5", 200_000},
		{"opencode", "gpt-4.1-mini", 1_000_000},
		{"chatgpt", "gpt-5", 200_000},
		{"opencode", "o3-mini", 200_000},
		{"opencode", "openai/o4-mini", 200_000},
		{"opencode", "gpt-4o", 128_000},
		{"opencode", "o1-preview", 128_000},
		{"openrouter", "deepseek/deepseek-r1:free", 128_000},
		{"openrouter", "qwen/qwen3-235b:free", 128_000},
		{"cloudflare", "@cf/meta/llama-3.3-70b-instruct", 128_000},
		{"nvidianim", "mistralai/mistral-large", 128_000},
		{"opencode", "kimi-k2", 128_000},
		{"opencode", "glm-4.5", 128_000},
		{"opencode", "minimax-m1", 128_000},
		{"opencode", "demo3-custom", 0},
		{"opencode", "custom-local-model", 0},
	}
	for _, tc := range cases {
		if got := InferModelContextLimit(tc.provider, tc.model); got != tc.want {
			t.Errorf("InferModelContextLimit(%q, %q) = %d, want %d", tc.provider, tc.model, got, tc.want)
		}
	}

	// Absolute budget works even when ModelContextLimit == 0 and model is unknown (clamped >= 1024).
	if got := computeAdaptiveTarget(ContextBudgetConfig{Policy: "absolute", AbsoluteBudget: 2048}, 0, 0); got != 2048 {
		t.Fatalf("computeAdaptiveTarget(absolute=2048, limit=0) = %d, want 2048", got)
	}
	if got := computeAdaptiveTarget(ContextBudgetConfig{Policy: "absolute", AbsoluteBudget: 500}, 0, 0); got != 1024 {
		t.Fatalf("computeAdaptiveTarget(absolute=500, limit=0) = %d, want clamped 1024", got)
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ActiveComboID = "safe-lossless"
	cfg.ContextBudget = ContextBudgetConfig{
		Mode:           "floor",
		Policy:         "absolute",
		AbsoluteBudget: 2048,
	}
	plan := ResolvePlan(cfg, RequestInput{ProviderID: "opencode", Model: "custom-local-model"}, 5000, NewDefaultRegistry(nil), nil)
	if plan.Source != "adaptive" || plan.Adaptive == nil || plan.Adaptive.Target != 2048 {
		t.Fatalf("expected absolute policy to run without ModelContextLimit, got %+v", plan)
	}
}

func TestStore_ComboCacheReadsWithoutAnalyticsContention(t *testing.T) {
	store, err := NewStore(DefaultTelemetryDBPath(t.TempDir()))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	created, err := store.CreateCombo(Combo{
		ID:       "cached-combo",
		Name:     "Cached Combo",
		Pipeline: []PipelineStep{{Engine: EngineLite}},
	})
	if err != nil {
		t.Fatalf("CreateCombo: %v", err)
	}

	// Hold s.mu (simulating a long-running QueryAnalytics) and prove ListCombos/GetCombo do NOT block!
	store.mu.Lock()
	done := make(chan error, 1)
	go func() {
		combos, lErr := store.ListCombos()
		if lErr != nil {
			done <- lErr
			return
		}
		if len(combos) < 4 {
			done <- fmt.Errorf("expected >= 4 combos, got %d", len(combos))
			return
		}
		gotByID, okID, gErr := store.GetCombo(created.ID)
		if gErr != nil || !okID || gotByID.Name != "Cached Combo" {
			done <- fmt.Errorf("GetCombo by ID failed: got=%+v ok=%v err=%v", gotByID, okID, gErr)
			return
		}
		gotByName, okName, gErr := store.GetCombo("cached combo")
		if gErr != nil || !okName || gotByName.ID != created.ID {
			done <- fmt.Errorf("GetCombo by case-insensitive name failed: got=%+v ok=%v err=%v", gotByName, okName, gErr)
			return
		}
		// Mutating returned slice must not corrupt cache.
		gotByID.Pipeline[0].Engine = EngineAggressive
		done <- nil
	}()
	select {
	case readErr := <-done:
		store.mu.Unlock()
		if readErr != nil {
			t.Fatal(readErr)
		}
	case <-time.After(1 * time.Second):
		store.mu.Unlock()
		t.Fatal("ListCombos/GetCombo blocked on store.mu (analytics lock contention!)")
	}

	// Verify cache immutability & refresh on UpdateCombo / SetDefaultCombo / DeleteCombo.
	fresh, ok, err := store.GetCombo(created.ID)
	if err != nil || !ok || fresh.Pipeline[0].Engine != EngineLite {
		t.Fatalf("combo cache was mutated by caller: %+v", fresh)
	}
	if _, err := store.UpdateCombo(created.ID, Combo{
		Name:     "Cached Combo Renamed",
		Pipeline: []PipelineStep{{Engine: EngineHeadroom}},
	}); err != nil {
		t.Fatalf("UpdateCombo: %v", err)
	}
	updated, ok, err := store.GetCombo("cached combo renamed")
	if err != nil || !ok || updated.Pipeline[0].Engine != EngineHeadroom {
		t.Fatalf("cache did not refresh after UpdateCombo: %+v ok=%v err=%v", updated, ok, err)
	}
	if err := store.SetDefaultCombo(created.ID); err != nil {
		t.Fatalf("SetDefaultCombo: %v", err)
	}
	def, ok, _ := store.GetCombo(created.ID)
	if !ok || !def.IsDefault {
		t.Fatalf("cache did not refresh after SetDefaultCombo: %+v", def)
	}
	if err := store.SetDefaultCombo("safe-lossless"); err != nil {
		t.Fatalf("restore safe-lossless default: %v", err)
	}
	if err := store.DeleteCombo(created.ID); err != nil {
		t.Fatalf("DeleteCombo: %v", err)
	}
	if _, ok, err := store.GetCombo(created.ID); err != nil || ok {
		t.Fatalf("deleted combo still present in cache: ok=%v err=%v", ok, err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := store.ListCombos(); err == nil {
		t.Fatal("expected ListCombos on closed store to return error")
	}
}
