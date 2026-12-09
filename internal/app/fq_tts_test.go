// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"

	"douyin/internal/fq"
	"douyin/internal/fq/tts"
)

type stubTTSProvider struct {
	id     string
	voices []tts.Voice
	err    error
	mu     sync.Mutex
	calls  []string
}

func (s *stubTTSProvider) ID() string { return s.id }

func (s *stubTTSProvider) ListVoices(context.Context) ([]tts.Voice, error) {
	return append([]tts.Voice(nil), s.voices...), nil
}

func (s *stubTTSProvider) Synthesize(_ context.Context, text, _ string) (tts.AudioClip, error) {
	s.mu.Lock()
	s.calls = append(s.calls, text)
	s.mu.Unlock()
	if s.err != nil {
		return tts.AudioClip{}, s.err
	}
	return tts.AudioClip{Data: []byte("RIFF\x24\x00\x00\x00WAVE"), Format: tts.FormatWAV}, nil
}

type stubTTSPlayer struct {
	mu             sync.Mutex
	playing        bool
	closed         bool
	speed          float64
	volume         float64
	preservesPitch bool
	onEnd          func()
}

func (p *stubTTSPlayer) Play()  { p.mu.Lock(); p.playing = true; p.mu.Unlock() }
func (p *stubTTSPlayer) Pause() { p.mu.Lock(); p.playing = false; p.mu.Unlock() }
func (p *stubTTSPlayer) Stop()  { p.mu.Lock(); p.playing = false; p.mu.Unlock() }
func (p *stubTTSPlayer) Close() { p.mu.Lock(); p.playing = false; p.closed = true; p.mu.Unlock() }

func (p *stubTTSPlayer) SetVolume(v float64) { p.mu.Lock(); p.volume = v; p.mu.Unlock() }
func (p *stubTTSPlayer) SetSpeed(s float64)  { p.mu.Lock(); p.speed = s; p.mu.Unlock() }
func (p *stubTTSPlayer) SetPreservesPitch(on bool) {
	p.mu.Lock()
	p.preservesPitch = on
	p.mu.Unlock()
}

func (p *stubTTSPlayer) OnEnd(fn func()) func() {
	p.mu.Lock()
	p.onEnd = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.onEnd = nil
		p.mu.Unlock()
	}
}

func (p *stubTTSPlayer) triggerEnd() {
	p.mu.Lock()
	p.playing = false
	fn := p.onEnd
	p.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

func installStubTTS(a *app, sys, oai *stubTTSProvider) *struct {
	mu   sync.Mutex
	list []*stubTTSPlayer
} {
	players := &struct {
		mu   sync.Mutex
		list []*stubTTSPlayer
	}{}
	a.fqTTS.newProvider = func(id string, _ tts.OpenAIConfig) tts.Provider {
		if id == tts.ProviderOpenAI && oai != nil {
			return oai
		}
		return sys
	}
	a.fqTTS.newPlayer = func(tts.AudioClip) (tts.AudioPlayer, error) {
		p := &stubTTSPlayer{}
		players.mu.Lock()
		players.list = append(players.list, p)
		players.mu.Unlock()
		return p, nil
	}
	return players
}

func TestFQTTSReaderPlaybackControlsHighlightAndAutoAdvance(t *testing.T) {
	const bookID = "7300000000000000001"
	const ch1ID = "7300000000000000101"
	const ch2ID = "7300000000000000102"
	ch1Paras := makeFQParagraphs(12, "第一章")
	ch2Paras := []string{
		"第二章第一段：黎明微光穿透云层，城门缓缓开启。",
		"第二章第二段：旅人背起行囊踏上青石大道。",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "长夜行", "墨客", "第一章 夜风", "", ch2ID, ch1Paras, nil))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "长夜行", "墨客", "第二章 晨光", ch1ID, "", ch2Paras, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer a.fqTTSStop()
	sys := &stubTTSProvider{id: tts.ProviderSystem}
	players := installStubTTS(a, sys, nil)

	tt.SetSize(1024, 680)
	a.fqPaperTheme = "sepia"
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	// Scroll down slightly so currentParagraphIndex() > 0 before clicking 「听书」.
	rd := &a.fq.reader
	if rd.scroll.MaxY > 120 {
		rd.scroll.Y = rd.paraY[2]
		tt.Frame()
	}
	startIdx := rd.currentParagraphIndex()
	if startIdx < 1 {
		t.Fatalf("expected scrolled startIdx >= 1, got %d (MaxY=%v paraY=%v)", startIdx, rd.scroll.MaxY, rd.paraY)
	}

	// Click toolbar button 「听书」.
	if err := tt.Click("听书"); err != nil {
		t.Fatalf("click 听书: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.Playing && a.fq.tts.state.ParaIdx == startIdx
	}, "tts start at current paragraph")
	tt.Frame()

	wantCounter := fmt.Sprintf("第 %d / %d 段", startIdx+1, len(ch1Paras))
	if !tt.HasText(wantCounter) {
		t.Fatalf("floating bar missing %q; texts=%q", wantCounter, tt.Texts())
	}
	if _, ok := a.fqTTSHighlightPara(a.fq, rd); !ok {
		t.Fatal("expected active TTS paragraph highlight")
	}

	// Verify NowPlaying metadata is published when main pane is modeFanqie.
	if info, showing := mygo.NowPlaying.Info(); !showing || info.Title != "第一章 夜风" || info.Artist != "长夜行" {
		t.Fatalf("NowPlaying mismatch: showing=%v info=%+v", showing, info)
	}

	// Optional headless screenshot capture for visual verification.
	if shotPath := os.Getenv("FQ_TTS_SHOT_PATH"); shotPath != "" {
		tt.Frame()
		f, err := os.Create(shotPath)
		if err != nil {
			t.Fatalf("create screenshot: %v", err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatalf("encode screenshot: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close screenshot: %v", err)
		}
	}

	// Cycle speed 1.0x -> 1.25x.
	if !tt.HasText("1.0x") {
		t.Fatalf("expected 1.0x speed pill; texts=%q", tt.Texts())
	}
	if err := tt.Click("切换语速"); err != nil {
		t.Fatalf("click speed pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText("1.25x") || a.fqTTSSpeedValue() != 1.25 {
		t.Fatalf("expected speed 1.25x, got %v texts=%q", a.fqTTSSpeedValue(), tt.Texts())
	}
	players.mu.Lock()
	curP := players.list[len(players.list)-1]
	players.mu.Unlock()
	curP.mu.Lock()
	if curP.speed != 1.25 || !curP.preservesPitch {
		t.Errorf("player speed=%v preservesPitch=%v, want 1.25/true", curP.speed, curP.preservesPitch)
	}
	curP.mu.Unlock()

	// Pause via floating bar toggle, then resume via toolbar button 「听书」.
	if err := tt.Click("暂停朗读"); err != nil {
		t.Fatalf("click pause: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Paused }, "tts paused")
	tt.Frame()
	if !tt.HasText("已暂停") {
		t.Fatalf("expected 已暂停 indicator; texts=%q", tt.Texts())
	}
	if err := tt.Click("听书"); err != nil {
		t.Fatalf("click toolbar 听书 to resume: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing && !a.fq.tts.state.Paused }, "tts resumed")
	tt.Frame()

	// Paragraph advance updates highlight index.
	players.mu.Lock()
	p0 := players.list[len(players.list)-1]
	players.mu.Unlock()
	p0.triggerEnd()
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing && a.fq.tts.state.ParaIdx == startIdx+1 }, "advance to next para")
	tt.Frame()
	if hi, ok := a.fqTTSHighlightPara(a.fq, rd); !ok || hi != startIdx+1 {
		t.Fatalf("highlight para = (%d, %v), want (%d, true)", hi, ok, startIdx+1)
	}

	// Jump to last paragraph and finish -> auto-advances to chapter 2 para 0.
	a.fqTTSStartFromReader(len(ch1Paras) - 1)
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.Playing && a.fq.tts.state.ItemID == ch1ID && a.fq.tts.state.ParaIdx == len(ch1Paras)-1
	}, "start last paragraph of ch1")
	players.mu.Lock()
	lastCh1 := players.list[len(players.list)-1]
	players.mu.Unlock()
	lastCh1.triggerEnd()

	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil &&
			a.fq.tts.state.Playing && a.fq.tts.state.ItemID == ch2ID && a.fq.tts.state.ParaIdx == 0
	}, "chapter 2 auto-advance from para 0")
	tt.Frame()
	if !tt.HasText("第 1 / 2 段") {
		t.Fatalf("expected ch2 counter 第 1 / 2 段; texts=%q", tt.Texts())
	}

	// Stop button halts playback, hides bar, and clears NowPlaying.
	if err := tt.Click("停止听书"); err != nil {
		t.Fatalf("click stop: %v", err)
	}
	tt.Frame()
	if a.fq.tts.state.Active {
		t.Fatal("expected TTS inactive after clicking stop")
	}
	if tt.HasText("第 1 / 2 段") {
		t.Fatal("expected floating bar hidden after stop")
	}
	if _, showing := mygo.NowPlaying.Info(); showing {
		t.Fatal("expected NowPlaying cleared after stop")
	}
	if a.fq.tts.engine != nil {
		a.fq.tts.engine.Wait()
	}
}

func TestFQTTSStopsOnLeaveReaderAndModeSwitch(t *testing.T) {
	const bookID = "7300000000000000002"
	const ch1ID = "7300000000000000201"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "风起", "作者", "第一章", "", "", []string{"第一段正文"}, nil))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, nil)

	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch load")
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing }, "tts playing")

	a.fqPop()
	if a.fq.tts.state.Active {
		t.Fatal("expected TTS stopped when popping reader")
	}

	// Re-open, start TTS, then switch away from modeFanqie.
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch reload")
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing }, "tts playing again")

	a.fqSuspend()
	if a.fq.tts.state.Active {
		t.Fatal("expected TTS stopped on fqSuspend")
	}
}

func TestFQTTSSettingsPrivacyNoticeAndKeychainIsolation(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	sys := &stubTTSProvider{
		id: tts.ProviderSystem,
		voices: []tts.Voice{
			{ID: "Tingting", Name: "Tingting", Lang: "zh_CN"},
			{ID: "Samantha", Name: "Samantha", Lang: "en_US"},
		},
	}
	installStubTTS(a, sys, &stubTTSProvider{id: tts.ProviderOpenAI})

	tt.SetSize(1024, 780)
	a.settingsOpen = true
	a.settingsFQTTSOpen = true
	a.fqTTS.provider = tts.ProviderOpenAI
	a.fqTTS.openAIBaseURL = "http://127.0.0.1:8880/v1"
	tt.Frame()
	if err := tt.Click("频道与账号"); err != nil {
		t.Fatalf("click 频道与账号: %v", err)
	}
	tt.Frame()
	waitFQ(t, a, tt, func() bool { return a.fqTTS.voicesLoaded }, "system voices loaded")
	tt.Frame()

	const wantNotice = "将使用第三方或自建音色，章节正文将发送至你配置的接口"
	if !tt.HasText(wantNotice) {
		t.Fatalf("missing third-party voice notice %q in settings; texts=%q", wantNotice, tt.Texts())
	}
	if !tt.HasText("自定义音色失败时自动降级系统语音") {
		t.Fatalf("missing fallback checkbox in settings; texts=%q", tt.Texts())
	}

	// Save OpenAI API key into SecretStore; it must NEVER appear in settings JSON.
	a.fqTTS.keyDraft = "sk-super-secret-tts-key"
	a.fqTTSSaveAPIKey()
	if !a.fqTTS.hasKey || a.fqTTS.keyDraft != "" {
		t.Fatalf("expected key saved and draft cleared: hasKey=%v draft=%q", a.fqTTS.hasKey, a.fqTTS.keyDraft)
	}
	gotSecret, err := a.fqTTSSecretStore().Get(fqTTSOpenAIKeyName)
	if err != nil || gotSecret != "sk-super-secret-tts-key" {
		t.Fatalf("SecretStore get = (%q, %v), want sk-super-secret-tts-key", gotSecret, err)
	}
	rawSettings, err := json.Marshal(a.current())
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	if strings.Contains(string(rawSettings), "sk-super-secret-tts-key") {
		t.Fatalf("TTS API key leaked into settings.json: %s", rawSettings)
	}

	// Clearing removes it from SecretStore.
	a.fqTTSClearAPIKey()
	if _, err := a.fqTTSSecretStore().Get(fqTTSOpenAIKeyName); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound after clear, got %v", err)
	}
}

func TestFQTTSEnglishModeHasNoLeftoverChinese(t *testing.T) {
	const bookID = "7300000000000000003"
	const ch1ID = "7300000000000000301"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "Night Walk", "Ink", "Chapter 1", "", "", []string{
				"First paragraph of the novel.",
				"Second paragraph of the novel.",
			}, nil))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer a.fqTTSStop()
	// Force OpenAI failure -> system fallback so the fallback badge is also checked in English.
	a.fqTTS.provider = tts.ProviderOpenAI
	a.fqTTS.openAIBaseURL = "http://127.0.0.1:9999/v1"
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, &stubTTSProvider{id: tts.ProviderOpenAI, err: errors.New("boom")})

	setUILang(langEnglish)
	defer setUILang("")

	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch load")
	tt.Frame()

	if !tt.HasText("Listen") {
		t.Fatalf("expected English toolbar button 'Listen'; texts=%q", tt.Texts())
	}
	if err := tt.Click("Listen"); err != nil {
		t.Fatalf("click Listen: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing && a.fq.tts.state.UsingFallback }, "english tts fallback playing")
	tt.Frame()

	for _, want := range []string{"Para 1 / 2", "System fallback", "1.0x"} {
		if !tt.HasText(want) {
			t.Fatalf("missing English TTS bar text %q; texts=%q", want, tt.Texts())
		}
	}
	for _, txt := range tt.Texts() {
		if hasHan(txt) {
			t.Errorf("leftover Chinese text rendered under English UI: %q", txt)
		}
	}
	// Check accessible button labels on the floating bar too.
	for _, lbl := range []string{"Previous", "Previous paragraph", "Pause reading", "Next paragraph", "Next", "Change speech speed", "Stop reading aloud"} {
		if _, ok := tt.Access(lbl); !ok {
			t.Errorf("missing English accessible label %q", lbl)
		}
	}
}
