// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultOpenAIMaxBytes = 32 << 20 // 32 MiB
	DefaultOpenAITimeout  = 45 * time.Second
	maxOpenAIErrorBytes   = 4 << 10
)

var defaultOpenAIVoices = []Voice{
	{ID: "alloy", Name: "alloy"},
	{ID: "ash", Name: "ash"},
	{ID: "coral", Name: "coral"},
	{ID: "echo", Name: "echo"},
	{ID: "fable", Name: "fable"},
	{ID: "nova", Name: "nova"},
	{ID: "onyx", Name: "onyx"},
	{ID: "sage", Name: "sage"},
	{ID: "shimmer", Name: "shimmer"},
}

// OpenAIConfig configures an OpenAI-compatible `/audio/speech` TTS endpoint
// (e.g. OpenAI, Fish Speech, Kokoro, or ChatTTS).
type OpenAIConfig struct {
	BaseURL    string
	APIKey     string `json:"-"` // never serialize into settings.json
	Model      string
	Voice      string
	Format     string // "wav" (default) or "mp3"
	MaxBytes   int64
	Timeout    time.Duration
	HTTPClient *http.Client
}

// OpenAIProvider implements Provider against an OpenAI-compatible HTTP endpoint.
type OpenAIProvider struct {
	cfg OpenAIConfig
}

// NewOpenAIProvider builds an OpenAI-compatible TTS provider.
func NewOpenAIProvider(cfg OpenAIConfig) *OpenAIProvider {
	return &OpenAIProvider{cfg: cfg}
}

func (p *OpenAIProvider) ID() string { return ProviderOpenAI }

func (p *OpenAIProvider) ListVoices(context.Context) ([]Voice, error) {
	out := make([]Voice, len(defaultOpenAIVoices))
	copy(out, defaultOpenAIVoices)
	return out, nil
}

func (p *OpenAIProvider) speechEndpoint() (string, error) {
	raw := strings.TrimSpace(p.cfg.BaseURL)
	if raw == "" {
		return "", fmt.Errorf("%w: base URL is empty", ErrInvalidConfig)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: invalid base URL %q", ErrInvalidConfig, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: unsupported URL scheme %q", ErrInvalidConfig, u.Scheme)
	}
	base := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(strings.ToLower(base), "/audio/speech") {
		base += "/audio/speech"
	}
	return base, nil
}

func (p *OpenAIProvider) Synthesize(ctx context.Context, text string, voice string) (AudioClip, error) {
	norm := NormalizeText(text)
	if norm == "" {
		return AudioClip{}, ErrEmptyText
	}
	endpoint, err := p.speechEndpoint()
	if err != nil {
		return AudioClip{}, err
	}
	model := strings.TrimSpace(p.cfg.Model)
	if model == "" {
		model = DefaultOpenAIModel
	}
	v := strings.TrimSpace(voice)
	if v == "" {
		v = strings.TrimSpace(p.cfg.Voice)
	}
	if v == "" {
		v = DefaultOpenAIVoice
	}
	format := NormalizeFormat(p.cfg.Format)

	payload, err := json.Marshal(struct {
		Model          string `json:"model"`
		Input          string `json:"input"`
		Voice          string `json:"voice"`
		ResponseFormat string `json:"response_format"`
	}{
		Model:          model,
		Input:          norm,
		Voice:          v,
		ResponseFormat: format,
	})
	if err != nil {
		return AudioClip{}, err
	}

	timeout := p.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultOpenAITimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return AudioClip{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(p.cfg.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	client := p.cfg.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return AudioClip{}, ctx.Err()
		}
		return AudioClip{}, fmt.Errorf("tts: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxOpenAIErrorBytes))
		msg := extractOpenAIError(errBody)
		if msg != "" {
			return AudioClip{}, fmt.Errorf("tts: HTTP %d: %s", resp.StatusCode, msg)
		}
		return AudioClip{}, fmt.Errorf("tts: HTTP %d", resp.StatusCode)
	}

	maxBytes := p.cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultOpenAIMaxBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return AudioClip{}, ctx.Err()
		}
		return AudioClip{}, fmt.Errorf("tts: read audio response: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return AudioClip{}, fmt.Errorf("%w (> %d bytes)", ErrPayloadTooLarge, maxBytes)
	}
	if len(data) == 0 {
		return AudioClip{}, fmt.Errorf("tts: server returned empty audio")
	}

	return AudioClip{
		Data:   data,
		Format: sniffAudioFormat(data, format),
	}, nil
}

func extractOpenAIError(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(body, &env) == nil {
		for _, s := range []string{env.Error.Message, env.Message, env.Detail} {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	if len(trimmed) > 200 {
		return trimmed[:200] + "…"
	}
	return trimmed
}

func sniffAudioFormat(data []byte, fallback string) string {
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return FormatWAV
	}
	if len(data) >= 3 && string(data[:3]) == "ID3" {
		return FormatMP3
	}
	if len(data) >= 2 && data[0] == 0xff {
		switch data[1] {
		case 0xfb, 0xfa, 0xf3, 0xf2, 0xe3, 0xe2:
			return FormatMP3
		}
	}
	return NormalizeFormat(fallback)
}
