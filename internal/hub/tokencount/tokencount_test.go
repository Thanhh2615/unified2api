package tokencount

import (
	"strings"
	"testing"
)

func TestEstimateBasics(t *testing.T) {
	if got := Estimate(""); got != 0 {
		t.Fatalf("Estimate(empty) = %d, want 0", got)
	}
	if got := Estimate("hello world"); got < 2 || got > 4 {
		t.Fatalf("Estimate(hello world) = %d, want 2..4", got)
	}
	// Realistic English prose lands near 4 characters per token. Repetitive
	// single-letter text does not, so the sample must be real prose.
	prose := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 23)
	if len(prose) < 900 || len(prose) > 1100 {
		t.Fatalf("sample length = %d, want about 1000", len(prose))
	}
	got := Estimate(prose)
	if got < 150 || got > 350 {
		t.Fatalf("Estimate(~1000 chars of prose) = %d, want 150..350", got)
	}
}

func TestEstimateMessagesAnthropicShape(t *testing.T) {
	body := []byte(`{"model":"claude","system":"be brief","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"}]}`)
	got, err := EstimateMessages(body, "anthropic_messages")
	if err != nil {
		t.Fatalf("EstimateMessages: %v", err)
	}
	if got <= 0 {
		t.Fatalf("EstimateMessages = %d, want > 0", got)
	}
}

func TestEstimateMessagesRejectsInvalidJSON(t *testing.T) {
	if _, err := EstimateMessages([]byte(`{"messages":`), "anthropic_messages"); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}

func TestEstimateMessagesResponsesShape(t *testing.T) {
	body := []byte(`{"model":"gpt","instructions":"be brief","input":[{"role":"user","content":"hello"}]}`)
	got, err := EstimateMessages(body, "openai_responses")
	if err != nil {
		t.Fatalf("EstimateMessages: %v", err)
	}
	if got <= 0 {
		t.Fatalf("EstimateMessages = %d, want > 0", got)
	}
}

func TestEstimateMessagesSkipsBase64ImagePayloads(t *testing.T) {
	// 512 KB of high-entropy base64 data would produce >150,000 BPE tokens if tokenized directly.
	blob := strings.Repeat("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJ", 12000)

	cases := []struct {
		name     string
		protocol string
		body     string
	}{
		{
			name:     "anthropic_base64_image",
			protocol: "anthropic_messages",
			body:     `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":[{"type":"text","text":"Describe this image"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + blob + `"}}]}]}`,
		},
		{
			name:     "anthropic_data_before_type_key_order",
			protocol: "anthropic_messages",
			body:     `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":[{"type":"image","source":{"data":"` + blob + `","type":"base64","media_type":"image/png"}}]}]}`,
		},
		{
			name:     "openai_chat_image_url_data_uri",
			protocol: "openai_chat",
			body:     `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"What is this?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + blob + `","detail":"high"}}]}]}`,
		},
		{
			name:     "openai_responses_input_image_data_uri",
			protocol: "openai_responses",
			body:     `{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_text","text":"Check"},{"type":"input_image","image_url":"data:image/jpeg;base64,` + blob + `"}]}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EstimateMessages([]byte(tc.body), tc.protocol)
			if err != nil {
				t.Fatalf("EstimateMessages: %v", err)
			}
			// Bounded estimate: must include structured overhead (> 0) and MUST NOT BPE-tokenize the 512KB blob (< 2000 tokens).
			if got <= 0 || got >= 2000 {
				t.Fatalf("EstimateMessages(%s) = %d, want bounded count in (0, 2000)", tc.name, got)
			}
		})
	}
}
