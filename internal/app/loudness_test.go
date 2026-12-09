package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/media"
	"douyin/internal/yt"
)

func resetLoudnessNorm(t *testing.T) {
	t.Helper()
	loudnessNormNow.Store(false)
	t.Cleanup(func() { loudnessNormNow.Store(false) })
}

// 设置 → 播放 → 音量均衡 is off by default, turns levelling on for the
// streams it opens at once, and is kept in settings.json across launches.
func TestLoudnessNormSettingsPersistence(t *testing.T) {
	resetLoudnessNorm(t)
	dir := t.TempDir()

	legacyFile := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyFile, []byte(`{"autoNext":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := &app{}
	legacy.loadSettings(legacyFile)
	if legacy.loudnessNorm || loudnessNormNow.Load() {
		t.Fatal("settings without loudnessNorm should leave 音量均衡 off")
	}

	file := filepath.Join(dir, "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("音量均衡") {
		t.Fatalf("play settings missing 音量均衡: %q", tt.Texts())
	}
	if err := tt.Click("音量均衡开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.loudnessNorm || !loudnessNormNow.Load() {
		t.Fatalf("clicking 音量均衡开关: loudnessNorm=%v now=%v, want both on", a.loudnessNorm, loudnessNormNow.Load())
	}
	if opts := a.vodOptions(dy.Video{}); !opts.LoudnessNorm {
		t.Fatal("a video opened after turning 音量均衡 on does not level")
	}
	flushTestSettings(t, a)
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), `"loudnessNorm": true`) {
		t.Fatalf("settings.json missing loudnessNorm=true: %s, err=%v", b, err)
	}

	loudnessNormNow.Store(false)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.loudnessNorm || !loudnessNormNow.Load() {
		t.Fatal("reloaded settings lost 音量均衡")
	}

	if err := tt.Click("音量均衡开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.loudnessNorm || loudnessNormNow.Load() {
		t.Fatal("clicking 音量均衡开关 again did not turn it off")
	}
	flushTestSettings(t, a)
	b, _ = os.ReadFile(file)
	if strings.Contains(string(b), `"loudnessNorm": true`) {
		t.Fatalf("settings.json kept loudnessNorm=true after turning it off: %s", b)
	}
}

// A Douyin or TikTok video opens, or preloads, with the loudness the service
// measured for it.
func TestLoudnessDouyinVideoOptions(t *testing.T) {
	resetLoudnessNorm(t)
	meta := media.NewLoudnessMeta(-21.5, -3)
	a := &app{}
	a.setLoudnessNorm(true)
	opts := a.vodOptions(dy.Video{ID: "v1", Loudness: meta})
	if opts.Loudness != meta || !opts.LoudnessNorm {
		t.Fatalf("vodOptions = %+v, want Loudness %+v with LoudnessNorm", opts, meta)
	}
	if opts.Headers["Referer"] != videoHeaders["Referer"] {
		t.Fatalf("vodOptions lost Douyin's headers: %v", opts.Headers)
	}
}

// A Bilibili video opens with the loudness playurl gave for it.
func TestLoudnessBiliVideoOptions(t *testing.T) {
	resetLoudnessNorm(t)
	meta := media.NewLoudnessMeta(-18.2, -1.1)
	svc := &stubBiliService{
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{BVID: bvid, CID: cid, Quality: 64, URL: "https://upos.bilivideo.com/v.mp4", Duration: time.Minute, Loudness: meta}, nil
		},
	}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1loud00001", CID: 11, Title: "响度"})
	waitUntil(t, a, tt, "bili stream opened", func() bool { return opened.len() == 1 })
	if got := opened.at(0).opts.Loudness; got != meta {
		t.Fatalf("bili stream Loudness = %+v, want %+v", got, meta)
	}
}

// A YouTube video opens with the loudness of its playerConfig.
func TestLoudnessYTVideoOptions(t *testing.T) {
	resetLoudnessNorm(t)
	meta := media.NewLoudnessMeta(-9.4, 0)
	var got media.StreamOptions
	svc := &stubYTService{
		watchFn: func(_ context.Context, videoID string) (*yt.WatchSession, error) {
			return &yt.WatchSession{
				VideoID:         videoID,
				ServerABRURL:    "https://rr1.googlevideo.com/videoplayback",
				UstreamerConfig: []byte("cfg"),
				Formats:         []yt.Format{{Itag: 137, MimeType: "video/mp4", Codecs: "avc1.640028", Height: 1080, Width: 1920, FPS: 30, IsVideo: true}},
				Detail:          yt.VideoDetail{Video: yt.Video{ID: videoID, Title: "Loud", DurationSec: 120}},
				Loudness:        meta,
			}, nil
		},
	}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		volume:       1,
		newYTService: func(yt.Config) yt.Service { return svc },
		prepareYTSABR: func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
			return ws.ServerABRURL, nil, nil
		},
		openYTStream: func(_ context.Context, _ string, opts media.StreamOptions, _ bool) (players, error) {
			got = opts
			return players{vp: &fakeHGVideoPlayer{dur: 120 * time.Second, volume: 1, speed: 1}}, nil
		},
	})
	tt := newTester(a)
	t.Cleanup(func() { a.ytClose() })
	a.switchMode(modeYouTube)
	a.ytOpenVideo(yt.Video{ID: "M7lc1UVf-VE"})
	waitYTPost(t, a, tt, func() bool { return a.yt.player != nil && a.yt.player.pl.vp != nil })
	if got.Loudness != meta {
		t.Fatalf("YouTube stream Loudness = %+v, want %+v", got.Loudness, meta)
	}
}
