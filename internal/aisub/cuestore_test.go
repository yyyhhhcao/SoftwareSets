package aisub

import (
	"testing"
	"time"
)

func TestConfigValidateAndNormalize(t *testing.T) {
	if err := (Config{}).Validate(); err == nil {
		t.Fatal("empty config should fail validation")
	}
	if err := (Config{BaseURL: "ftp://example.com"}).Validate(); err == nil {
		t.Fatal("non-http base URL should fail validation")
	}

	local := Config{BaseURL: " http://127.0.0.1:8080/v1/ "}.Normalized()
	if local.BaseURL != "http://127.0.0.1:8080/v1" {
		t.Fatalf("normalized base URL = %q", local.BaseURL)
	}
	if local.TargetLang != "zh-CN" {
		t.Fatalf("default target lang = %q, want zh-CN", local.TargetLang)
	}
	if err := local.Validate(); err != nil {
		t.Fatalf("local server without API key should validate: %v", err)
	}

	llmMissing := Config{
		BaseURL:       "https://api.groq.com/openai/v1",
		TranslateMode: TranslateLLM,
	}
	if err := llmMissing.Validate(); err == nil {
		t.Fatal("LLM translate mode without LLM base URL should fail")
	}
	llmOK := Config{
		BaseURL:       "https://api.groq.com/openai/v1",
		TranslateMode: TranslateLLM,
		LLMBaseURL:    "https://api.openai.com/v1",
		LLMModel:      "gpt-4o-mini",
	}
	if err := llmOK.Validate(); err != nil {
		t.Fatalf("valid LLM config failed: %v", err)
	}
}

func TestCueStoreLookupOverlapAndDedup(t *testing.T) {
	s := NewCueStore()
	n := s.Append(
		Cue{Start: 5 * time.Second, End: 9 * time.Second, Text: "Second line", Translated: "第二句"},
		Cue{Start: 1 * time.Second, End: 4 * time.Second, Text: "First line"},
	)
	if n != 2 {
		t.Fatalf("added = %d, want 2", n)
	}

	// Duplicate near-identical start merges translation instead of duplicating.
	if dup := s.Append(Cue{Start: 1100 * time.Millisecond, End: 4 * time.Second, Text: "First line", Translated: "第一句"}); dup != 0 {
		t.Fatalf("near duplicate added %d cues, want 0", dup)
	}
	cue, ok := s.Active(2 * time.Second)
	if !ok || cue.Text != "First line" || cue.Translated != "第一句" {
		t.Fatalf("Active(2s) = (%+v, %v)", cue, ok)
	}
	if _, ok := s.Active(4500 * time.Millisecond); ok {
		t.Fatal("gap at 4.5s should have no active cue")
	}

	// Overlapping cues join in chronological order.
	s.Append(Cue{Start: 6 * time.Second, End: 8 * time.Second, Text: "Overlap", Translated: "重叠句"})
	cue, ok = s.Active(7 * time.Second)
	if !ok || cue.Text != "Second line\nOverlap" || cue.Translated != "第二句\n重叠句" {
		t.Fatalf("Active(7s) = (%+v, %v)", cue, ok)
	}
	count, ahead := s.Stats()
	if count != 3 || ahead != 9*time.Second {
		t.Fatalf("Stats = (%d, %v), want (3, 9s)", count, ahead)
	}
}
