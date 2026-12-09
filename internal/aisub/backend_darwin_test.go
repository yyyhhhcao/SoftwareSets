package aisub

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEngineRecognizesAndTranslatesDecodedFixture(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/clip.flv":
			http.ServeFile(w, r, "../../testdata/flv/avc_aac.flv")
		case "/v1/audio/transcriptions":
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer f.Close()
			defer r.MultipartForm.RemoveAll()
			wav, err := io.ReadAll(f)
			if err != nil || len(wav) != 44+3*16000*2 {
				t.Errorf("expected a 3 s WAV, got %d bytes (%v)", len(wav), err)
			}
			fmt.Fprint(w, `{"language":"en","segments":[{"start":0.5,"end":1.5,"text":"Hello world"}]}`)
		case "/v1/chat/completions":
			fmt.Fprint(w, `{"choices":[{"message":{"content":"[\"你好，世界\"]"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := Config{BaseURL: server.URL + "/v1", TranslateMode: TranslateLLM, LLMBaseURL: server.URL + "/v1", LLMModel: "test"}
	updates := make(chan struct{}, 8)
	s, err := NewEngine().Start(ctx, cfg, StreamSource{URL: server.URL + "/clip.flv", Client: server.Client(), Duration: 6 * time.Second}, func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.UpdatePlayhead(3*time.Second, true)
	for {
		select {
		case <-ctx.Done():
			t.Fatal("translation did not reach the session", ctx.Err())
		case <-updates:
			status, cue, ok := s.Snapshot(4 * time.Second)
			if status.Kind == StatusError {
				t.Fatal(status.Detail)
			}
			if ok && cue.Translated == "你好，世界" {
				if status.Kind != StatusRunning || status.DetectedLang != "en" || cue.Text != "Hello world" || cue.Start != 3500*time.Millisecond || cue.End != 4500*time.Millisecond {
					t.Fatalf("unexpected snapshot: %+v %+v", status, cue)
				}
				return
			}
		}
	}
}
