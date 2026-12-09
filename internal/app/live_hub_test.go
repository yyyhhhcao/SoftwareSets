package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/companion"
	"douyin/internal/dy"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/live/livehub"
	"douyin/internal/media"
)

type fakeLiveVideoPlayer struct {
	mu      sync.Mutex
	url     string
	playing bool
	closed  bool
	muted   bool
	volume  float64
	err     error
}

func (p *fakeLiveVideoPlayer) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.playing = true
	}
}

func (p *fakeLiveVideoPlayer) Pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.playing = false
}

func (p *fakeLiveVideoPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing && !p.closed && p.err == nil
}

func (p *fakeLiveVideoPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.playing = false
}

func (p *fakeLiveVideoPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *fakeLiveVideoPlayer) Size() (int, int)        { return 1920, 1080 }
func (p *fakeLiveVideoPlayer) Position() time.Duration { return 12 * time.Second }
func (p *fakeLiveVideoPlayer) Duration() time.Duration { return 0 }
func (p *fakeLiveVideoPlayer) Seeking() bool           { return false }
func (p *fakeLiveVideoPlayer) Seek(time.Duration)      {}
func (p *fakeLiveVideoPlayer) SetSpeed(float64)        {}

func (p *fakeLiveVideoPlayer) SetVolume(v float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.volume = v
}

func (p *fakeLiveVideoPlayer) SetMuted(m bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.muted = m
}

func (p *fakeLiveVideoPlayer) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *fakeLiveVideoPlayer) isMuted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.muted
}

func (p *fakeLiveVideoPlayer) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

type stubLiveBackend struct {
	mu            sync.Mutex
	statuses      map[string]livepkg.RoomStatus
	plans         map[string]livepkg.StreamPlan
	resolveCalls  map[string]int
	dmFeeds       map[string][]livepkg.DanmakuMsg
	dmActive      map[string]int
	canSendBili   bool
	sentDanmaku   []string
	searchResults []livepkg.SearchRoom
	searchErr     error
}

func newStubLiveBackend() *stubLiveBackend {
	return &stubLiveBackend{
		statuses:     map[string]livepkg.RoomStatus{},
		plans:        map[string]livepkg.StreamPlan{},
		resolveCalls: map[string]int{},
		dmFeeds:      map[string][]livepkg.DanmakuMsg{},
		dmActive:     map[string]int{},
	}
}

func (s *stubLiveBackend) key(p livepkg.Platform, roomID string) string {
	return string(p) + ":" + strings.TrimSpace(roomID)
}

func (s *stubLiveBackend) ResolveInput(_ context.Context, raw string, fallback livepkg.Platform) (livepkg.ParsedInput, error) {
	parsed := livepkg.ParseInput(raw, fallback)
	if parsed.OK {
		return parsed, nil
	}
	return parsed, errors.New(firstNonEmptyStr(parsed.Reason, "invalid input"))
}

func (s *stubLiveBackend) CheckStatus(_ context.Context, platform livepkg.Platform, roomID string) (livepkg.RoomStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.statuses[s.key(platform, roomID)]; ok {
		return st, nil
	}
	return livepkg.RoomStatus{
		Platform:  platform,
		RoomID:    roomID,
		Anchor:    livePlatformLabel(platform) + "主播" + roomID,
		Title:     "精彩直播 " + roomID,
		State:     livepkg.StateLive,
		CheckedAt: time.Now(),
	}, nil
}

func (s *stubLiveBackend) CheckStatuses(ctx context.Context, channels []livepkg.Channel) map[string]livepkg.RoomStatus {
	out := make(map[string]livepkg.RoomStatus, len(channels))
	for _, ch := range channels {
		st, _ := s.CheckStatus(ctx, ch.Platform, ch.RoomID)
		k := ch.ID
		if k == "" {
			k = s.key(ch.Platform, ch.RoomID)
		}
		out[k] = st
	}
	return out
}

func (s *stubLiveBackend) ResolveStream(_ context.Context, req livepkg.StreamRequest) (livepkg.StreamPlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(req.Platform, req.RoomID)
	s.resolveCalls[k]++
	seq := s.resolveCalls[k]
	if plan, ok := s.plans[k]; ok {
		return plan, nil
	}
	return livepkg.StreamPlan{
		Platform:       req.Platform,
		RoomID:         req.RoomID,
		RealRoomID:     req.RoomID,
		Title:          fmt.Sprintf("%s 房间 %s", livePlatformLabel(req.Platform), req.RoomID),
		Anchor:         fmt.Sprintf("%s主播%s", livePlatformLabel(req.Platform), req.RoomID),
		Category:       "英雄联盟",
		State:          livepkg.StateLive,
		FlvURL:         fmt.Sprintf("https://cdn.example.com/%s/%s/main-%d.flv", req.Platform, req.RoomID, seq),
		FlvFallbackURL: fmt.Sprintf("https://cdn.example.com/%s/%s/h264-%d.flv", req.Platform, req.RoomID, seq),
		HlsURL:         fmt.Sprintf("https://cdn.example.com/%s/%s/index-%d.m3u8", req.Platform, req.RoomID, seq),
		Qualities: []livepkg.Quality{
			{ID: "0", Label: "蓝光 10M", Active: req.QualityID == "" || req.QualityID == "0"},
			{ID: "2000", Label: "超清", Active: req.QualityID == "2000"},
		},
		Lines: []livepkg.Line{
			{ID: "tx", Label: "主线路 TX", Active: req.LineID == "" || req.LineID == "tx"},
			{ID: "ali", Label: "备用线路 ALI", Active: req.LineID == "ali"},
		},
	}, nil
}

func (s *stubLiveBackend) Search(_ context.Context, keyword string, platform livepkg.Platform) ([]livepkg.SearchRoom, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kw := strings.ToLower(strings.TrimSpace(keyword))
	var out []livepkg.SearchRoom
	for _, rm := range s.searchResults {
		if platform != "" && rm.Platform != platform {
			continue
		}
		if kw == "" || strings.Contains(strings.ToLower(rm.Anchor), kw) || strings.Contains(strings.ToLower(rm.Title), kw) || strings.Contains(strings.ToLower(rm.Category), kw) {
			out = append(out, rm)
		}
	}
	return out, s.searchErr
}

func (s *stubLiveBackend) ConnectDanmaku(ctx context.Context, platform livepkg.Platform, roomID string, onMsg func(livepkg.DanmakuMsg)) error {
	k := s.key(platform, roomID)
	s.mu.Lock()
	s.dmActive[k]++
	feed := append([]livepkg.DanmakuMsg(nil), s.dmFeeds[k]...)
	s.mu.Unlock()

	livepkg.NotifyDanmakuStatus(ctx, true, nil)
	for _, m := range feed {
		onMsg(m)
	}
	<-ctx.Done()

	s.mu.Lock()
	s.dmActive[k]--
	s.mu.Unlock()
	return ctx.Err()
}

func (s *stubLiveBackend) activeDanmakuCount(p livepkg.Platform, roomID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dmActive[s.key(p, roomID)]
}

func (s *stubLiveBackend) resolveCount(p livepkg.Platform, roomID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolveCalls[s.key(p, roomID)]
}

func (s *stubLiveBackend) CanSendDanmaku(platform livepkg.Platform) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return platform == livepkg.PlatformBili && s.canSendBili
}

func (s *stubLiveBackend) SendDanmaku(_ context.Context, platform livepkg.Platform, roomID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if platform != livepkg.PlatformBili || !s.canSendBili {
		return errors.New("not logged in")
	}
	s.sentDanmaku = append(s.sentDanmaku, roomID+":"+text)
	return nil
}

type myLiveTestEnv struct {
	a       *app
	tt      *ui.Tester
	backend *stubLiveBackend
	clock   time.Time
	mu      sync.Mutex
	opened  []*fakeLiveVideoPlayer
	failURL map[string]error
}

func newMyLiveTestEnv(t *testing.T) *myLiveTestEnv {
	t.Helper()
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	backend := newStubLiveBackend()

	env := &myLiveTestEnv{
		backend: backend,
		clock:   time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		failURL: map[string]error{},
	}

	a := withRoots(&app{
		pages:          []*page{stub("推荐", 1)},
		posted:         make(chan func(), 256),
		volume:         1.0,
		newBiliService: func(bili.Config) bili.Service { return &stubBiliService{} },
		newFQService:   newOfflineFQService,
		newLiveService: func(_ livehub.Config, _ *livehub.Hub) liveService {
			return backend
		},
	})
	a.now = func() time.Time {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.clock
	}
	a.openLiveStream = func(_ context.Context, rawURL string, _ media.StreamOptions, _ bool) (players, error) {
		env.mu.Lock()
		ferr := env.failURL[rawURL]
		env.mu.Unlock()
		if ferr != nil {
			return players{}, ferr
		}
		fp := &fakeLiveVideoPlayer{url: rawURL, playing: true, volume: 1.0}
		env.mu.Lock()
		env.opened = append(env.opened, fp)
		env.mu.Unlock()
		return players{vp: fp}, nil
	}
	a.settingsFile = settingsPath
	a.openHubLog()
	tt := newTester(a)
	tt.SetSize(1360, 860)
	tt.Frame()

	env.a = a
	env.tt = tt
	t.Cleanup(func() {
		a.liveClose()
	})
	return env
}

func (e *myLiveTestEnv) advance(d time.Duration) {
	e.mu.Lock()
	e.clock = e.clock.Add(d)
	e.mu.Unlock()
	e.tt.Advance(d)
	e.settle()
}

func (e *myLiveTestEnv) settle() {
	for range 12 {
		e.tt.Frame()
		drained := false
		deadline := time.After(15 * time.Millisecond)
	loop:
		for {
			select {
			case fn := <-e.a.posted:
				fn()
				drained = true
			case <-deadline:
				break loop
			}
		}
		if !drained {
			break
		}
	}
	e.tt.Frame()
}

func (e *myLiveTestEnv) lastPlayer() *fakeLiveVideoPlayer {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.opened) == 0 {
		return nil
	}
	return e.opened[len(e.opened)-1]
}

func TestMyLiveEightModeSettingsMigrationAndShortcut(t *testing.T) {
	// 1. Backward-compatible upgrade from an 8-mode settings.json (without "live").
	legacyJSON := `{
		"modeOrder": ["bilibili", "douyin", "hongguo", "tiktok", "youtube", "renren", "tvbox", "fanqie"],
		"hiddenModes": ["tiktok"]
	}`
	a := settingsApp(t, legacyJSON)
	ordered := a.modes.ordered()
	if len(ordered) != modeCount || ordered[0] != modeBili || ordered[len(ordered)-1] != modeLive || !slices.Contains(ordered, modeXiaohongshu) {
		t.Fatalf("8-mode migration ordered = %v, want all current modes ending with modeLive", ordered)
	}
	shown := a.modes.shown()
	if !slices.Contains(shown, modeLive) || slices.Contains(shown, modeTikTok) {
		t.Fatalf("8-mode migration shown = %v, want modeLive visible and modeTikTok hidden", shown)
	}

	// 2. Identity, accent, shortcut reservation, and Cmd+9 lazy initialization.
	for _, raw := range []string{"live", "mylive", "livehub", "LIVE"} {
		if got := parseAppMode(raw); got != modeLive {
			t.Fatalf("parseAppMode(%q) = %v, want modeLive", raw, got)
		}
	}
	if modeLive.String() != "live" || modeTitle(modeLive) != "MyLive" || modeLogo(modeLive) != liveLogo {
		t.Fatalf("modeLive identity mismatch: str=%q title=%q", modeLive.String(), modeTitle(modeLive))
	}
	if !strings.HasSuffix(modeKeyName(modeLive), "9") {
		t.Fatalf("modeKeyName(modeLive) = %q, want Cmd/Ctrl+9", modeKeyName(modeLive))
	}
	if what, ok := reservedKey(keyCombo{ui.Cmd, ui.Key9}); !ok || what != "窗口快捷键" {
		t.Fatalf("Cmd+9 reserved = (%q, %v), want window shortcut", what, ok)
	}
	if paletteFor(true, modeLive).accent != liveAccent || paletteFor(false, modeLive).accent != liveAccent {
		t.Fatal("paletteFor(modeLive) did not apply liveAccent")
	}

	env := newMyLiveTestEnv(t)
	if env.a.ml != nil {
		t.Fatal("MyLive must stay lazily nil before entering modeLive")
	}
	env.tt.Key(ui.Cmd, ui.Key9)
	env.settle()
	if env.a.mode != modeLive || env.a.ml == nil || env.a.ml.hub == nil {
		t.Fatalf("Cmd+9 did not switch to modeLive and initialize liveApp: mode=%v ml=%v", env.a.mode, env.a.ml)
	}
}

func TestMyLivePasteToWatchAutoGroupAndShelfActions(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.statuses["huya:660000"] = livepkg.RoomStatus{
		Platform:  livepkg.PlatformHuya,
		RoomID:    "660000",
		Title:     "LPL 夏季赛总决赛",
		Anchor:    "英雄联盟官方",
		Category:  "英雄联盟",
		State:     livepkg.StateLive,
		CheckedAt: env.clock,
	}
	env.backend.plans["huya:660000"] = livepkg.StreamPlan{
		Platform: livepkg.PlatformHuya,
		RoomID:   "660000",
		Title:    "LPL 夏季赛总决赛",
		Anchor:   "英雄联盟官方",
		Category: "英雄联盟",
		State:    livepkg.StateLive,
		FlvURL:   "https://al.flv.huya.com/src/660000-hevc.flv",
	}

	env.a.switchMode(modeLive)
	env.settle()

	// Paste prefixed command hy:660000 into the smart input bar and click Add & Watch.
	env.a.ml.rawInput = "hy:660000"
	env.tt.Frame()
	if err := env.tt.Click("添加并观看"); err != nil {
		t.Fatalf("click 添加并观看: %v", err)
	}
	env.settle()

	cell0 := &env.a.ml.cells[0]
	if cell0.platform != livepkg.PlatformHuya || cell0.roomID != "660000" || cell0.pl.vp == nil || !cell0.pl.vp.Playing() {
		t.Fatalf("hy:660000 did not immediately play in slot 0: platform=%q room=%q vp=%v", cell0.platform, cell0.roomID, cell0.pl.vp)
	}

	// Verify channel was added to FollowStore and auto-enriched to Anchor + "LOL" group via MatchGroup.
	channels := env.a.ml.follows.List()
	if len(channels) != 1 {
		t.Fatalf("follows count = %d, want 1", len(channels))
	}
	if channels[0].Name != "英雄联盟官方" || channels[0].Group != "LOL" {
		t.Fatalf("auto-enriched channel = %+v, want Name=英雄联盟官方 Group=LOL", channels[0])
	}

	// Verify cross-mode hub watch history & hub provider Search (both direct input and followed streamer keyword).
	recent := env.a.hub.Recent(0)
	if len(recent) == 0 || recent[0].Source != hub.Live || recent[0].ID != "huya:660000" || !recent[0].Live {
		t.Fatalf("hub watch log = %+v, want hub.Live huya:660000", recent)
	}
	var liveProv hub.Provider
	for _, p := range env.a.hubProviders() {
		if p.Source() == hub.Live {
			liveProv = p
		}
	}
	if liveProv == nil {
		t.Fatal("hubProviders() missing hub.Live provider")
	}
	hits, err := liveProv.Search(context.Background(), "斗鱼9999")
	if err != nil || len(hits) == 0 || hits[0].ID != "douyu:9999" {
		t.Fatalf("hub.Live direct command search = %+v, err=%v", hits, err)
	}
	subHits, err := liveProv.Search(context.Background(), "英雄联盟")
	if err != nil || len(subHits) == 0 || subHits[0].ID != "huya:660000" {
		t.Fatalf("hub.Live followed search = %+v, err=%v", subHits, err)
	}

	// Custom group add/rename/delete and JSON ExportBackup/ImportBackup round-trip.
	env.a.liveAddCustomGroup("FPS")
	if !slices.Contains(env.a.ml.follows.CustomGroups(), "FPS") {
		t.Fatalf("custom groups missing FPS: %v", env.a.ml.follows.CustomGroups())
	}
	env.a.liveRenameGroup("FPS", "CS2")
	if !slices.Contains(env.a.ml.follows.CustomGroups(), "CS2") || slices.Contains(env.a.ml.follows.CustomGroups(), "FPS") {
		t.Fatalf("renamed custom groups = %v", env.a.ml.follows.CustomGroups())
	}

	exported, err := env.a.ml.follows.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	otherStore, err := livepkg.NewFollowStore(filepath.Join(t.TempDir(), "imported.json"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := otherStore.ImportBackup(exported)
	if err != nil || res.Added != 1 || !slices.Contains(otherStore.CustomGroups(), "CS2") {
		t.Fatalf("ImportBackup res=%+v groups=%v err=%v", res, otherStore.CustomGroups(), err)
	}
	env.a.liveDeleteGroup("CS2")
	if slices.Contains(env.a.ml.follows.CustomGroups(), "CS2") {
		t.Fatalf("deleted group CS2 still present: %v", env.a.ml.follows.CustomGroups())
	}
}

func TestMyLiveQuadGridSoloAudioFocusMaximizeAndChat(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.canSendBili = true
	env.backend.dmFeeds["bilibili:6"] = []livepkg.DanmakuMsg{
		{Platform: livepkg.PlatformBili, User: "观众A", Text: "高能预警", Color: 0x00ff88, Mode: 1},
		{Platform: livepkg.PlatformBili, User: "观众B", Text: "高能预警", Color: 0xffb020, Mode: 5},
	}

	env.a.switchMode(modeLive)
	env.settle()

	// Switch 1x1 -> 2x2 via UI button.
	if err := env.tt.Click("2x2"); err != nil {
		t.Fatalf("click 2x2 layout: %v", err)
	}
	env.settle()
	if env.a.ml.layout != liveLayout2x2 {
		t.Fatalf("layout = %q, want 2x2", env.a.ml.layout)
	}

	// Open 4 streams across Huya, Douyu, Bilibili, and Douyin.
	rooms := []struct {
		p  livepkg.Platform
		id string
	}{
		{livepkg.PlatformHuya, "660000"},
		{livepkg.PlatformDouyu, "9999"},
		{livepkg.PlatformBili, "6"},
		{livepkg.PlatformDouyin, "88888"},
	}
	for i, rm := range rooms {
		env.a.liveOpenRoomInSlot(i, rm.p, rm.id, "", "", "", "")
	}
	env.settle()

	var players4 [4]*fakeLiveVideoPlayer
	for i := range 4 {
		vp, ok := env.a.ml.cells[i].pl.vp.(*fakeLiveVideoPlayer)
		if !ok || vp == nil || !vp.Playing() {
			t.Fatalf("slot %d player not playing: %v", i, env.a.ml.cells[i].pl.vp)
		}
		players4[i] = vp
	}

	// Default audio: slot 0 audible, slots 1..3 muted.
	if players4[0].isMuted() || !players4[1].isMuted() || !players4[2].isMuted() || !players4[3].isMuted() {
		t.Fatalf("initial mutes = [%v %v %v %v], want [false true true true]",
			players4[0].isMuted(), players4[1].isMuted(), players4[2].isMuted(), players4[3].isMuted())
	}

	// Press '2' -> Solo Audio on slot 2 (index 1): slot 2 audible, slots 1/3/4 muted!
	env.tt.Key(0, ui.Key2)
	env.settle()
	if env.a.ml.soloSlot != 1 {
		t.Fatalf("soloSlot = %d, want 1", env.a.ml.soloSlot)
	}
	if !players4[0].isMuted() || players4[1].isMuted() || !players4[2].isMuted() || !players4[3].isMuted() {
		t.Fatalf("solo #2 mutes = [%v %v %v %v], want [true false true true]",
			players4[0].isMuted(), players4[1].isMuted(), players4[2].isMuted(), players4[3].isMuted())
	}

	// Press '2' again -> exits Solo Audio.
	env.tt.Key(0, ui.Key2)
	env.settle()
	if env.a.ml.soloSlot != -1 {
		t.Fatalf("soloSlot after toggle off = %d, want -1", env.a.ml.soloSlot)
	}

	// Tab cycles focused slot without pausing any player.
	env.a.ml.focusedSlot = 0
	env.tt.Key(0, ui.KeyTab)
	env.tt.Frame()
	if env.a.ml.focusedSlot != 1 || !players4[0].Playing() || !players4[1].Playing() {
		t.Fatalf("Tab focus = %d, playing=[%v,%v]", env.a.ml.focusedSlot, players4[0].Playing(), players4[1].Playing())
	}

	// 'M' toggles mute on focused slot (slot 1) without switching away from modeLive.
	env.tt.Key(0, ui.KeyM)
	env.tt.Frame()
	if env.a.mode != modeLive || players4[1].isMuted() {
		t.Fatalf("M in modeLive: mode=%v slot1.muted=%v, want modeLive & unmuted", env.a.mode, players4[1].isMuted())
	}

	// Split ratios clamp 0.2..0.8 and reset to 0.5 via "均分比例".
	env.a.ml.setSplitRatios(0.10, 0.92)
	if env.a.ml.colRatio() != 0.2 || env.a.ml.rowRatio() != 0.8 {
		t.Fatalf("clamped ratios = (%v, %v), want (0.2, 0.8)", env.a.ml.colRatio(), env.a.ml.rowRatio())
	}
	env.tt.Frame()
	if err := env.tt.Click("均分比例"); err != nil {
		t.Fatalf("click 均分比例: %v", err)
	}
	env.tt.Frame()
	if env.a.ml.colRatio() != 0.5 || env.a.ml.rowRatio() != 0.5 {
		t.Fatalf("reset ratios = (%v, %v), want (0.5, 0.5)", env.a.ml.colRatio(), env.a.ml.rowRatio())
	}

	// Temporary maximize and Esc restore.
	env.a.liveToggleMaximize(2)
	env.tt.Frame()
	if env.a.ml.maximizedSlot != 2 {
		t.Fatalf("maximizedSlot = %d, want 2", env.a.ml.maximizedSlot)
	}
	env.tt.Key(0, ui.KeyEscape)
	env.tt.Frame()
	if env.a.ml.maximizedSlot != -1 {
		t.Fatalf("Esc did not restore grid: maximizedSlot=%d", env.a.ml.maximizedSlot)
	}

	// Verify colored danmaku bullets with distinct monotonic Seq and direct danmaku sending on Bilibili (slot 2).
	biliCell := &env.a.ml.cells[2]
	if len(biliCell.bullets) != 2 || biliCell.bullets[0].Seq == biliCell.bullets[1].Seq ||
		biliCell.bullets[0].Color != 0x00ff88 || biliCell.bullets[1].Mode != 5 {
		t.Fatalf("unexpected danmaku bullets: %+v", biliCell.bullets)
	}
	env.a.ml.focusedSlot = 2
	env.a.ml.chatOpen = true
	biliCell.chatDraft = "干杯 MyLive!"
	env.tt.Frame()
	if err := env.tt.Click("发送"); err != nil {
		t.Fatalf("click 发送 in live chat drawer: %v", err)
	}
	env.settle()
	if len(env.backend.sentDanmaku) != 1 || env.backend.sentDanmaku[0] != "6:干杯 MyLive!" {
		t.Fatalf("sentDanmaku = %v, want [6:干杯 MyLive!]", env.backend.sentDanmaku)
	}
}

func TestMyLiveHEVCToH264AndHLSStreamFallback(t *testing.T) {
	t.Run("open_failure_fallback", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		hevcURL := "https://tx.flv.huya.com/src/660000-codec265.flv"
		h264URL := "https://tx.flv.huya.com/src/660000-codec264.flv"
		hlsURL := "https://tx.hls.huya.com/src/660000.m3u8"
		env.backend.plans["huya:660000"] = livepkg.StreamPlan{
			Platform:       livepkg.PlatformHuya,
			RoomID:         "660000",
			Title:          "虎牙 HEVC 降级测试",
			Anchor:         "测试主播",
			State:          livepkg.StateLive,
			FlvURL:         hevcURL,
			FlvFallbackURL: h264URL,
			HlsURL:         hlsURL,
		}
		env.failURL[hevcURL] = errors.New("media: unsupported HEVC Annex-B parameter set")

		env.a.switchMode(modeLive)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660000", "", "", "", "")
		env.settle()

		cell := &env.a.ml.cells[0]
		if cell.activeURL != h264URL || cell.fallbackStage != 1 || !cell.forceFlvFallback {
			t.Fatalf("expected H.264 FLV fallback: url=%q stage=%d force=%v", cell.activeURL, cell.fallbackStage, cell.forceFlvFallback)
		}
		if cell.title != "虎牙 HEVC 降级测试" || cell.errMsg != "" {
			t.Fatalf("room state blanked or errored: title=%q err=%q", cell.title, cell.errMsg)
		}

		// When H.264 FLV also fails, falls back to HLS cleanly.
		env.failURL[h264URL] = errors.New("flv cdn reset")
		env.a.liveReloadCell(0)
		env.settle()
		if cell.activeURL != hlsURL || cell.fallbackStage != 2 || cell.activeProto != "HLS" {
			t.Fatalf("expected HLS fallback: url=%q stage=%d proto=%q", cell.activeURL, cell.fallbackStage, cell.activeProto)
		}
	})

	t.Run("runtime_decoder_error_fallback", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		hevcURL := "https://al.flv.huya.com/src/770000-hevc.flv"
		h264URL := "https://al.flv.huya.com/src/770000-h264.flv"
		env.backend.plans["huya:770000"] = livepkg.StreamPlan{
			Platform:       livepkg.PlatformHuya,
			RoomID:         "770000",
			Title:          "运行时解码降级房间",
			Anchor:         "虎牙主播",
			State:          livepkg.StateLive,
			FlvURL:         hevcURL,
			FlvFallbackURL: h264URL,
		}

		env.a.switchMode(modeLive)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "770000", "", "", "", "")
		env.settle()

		cell := &env.a.ml.cells[0]
		firstVP, _ := cell.pl.vp.(*fakeLiveVideoPlayer)
		if firstVP == nil || cell.activeURL != hevcURL {
			t.Fatalf("initial stream = %q, want %q", cell.activeURL, hevcURL)
		}

		// Simulate decoder failing right after stream starts.
		firstVP.setErr(errors.New("MF_E_INVALIDMEDIATYPE hevc"))
		env.advance(100 * time.Millisecond)

		if !firstVP.isClosed() || cell.activeURL != h264URL || cell.fallbackStage != 1 || cell.title != "运行时解码降级房间" {
			t.Fatalf("runtime fallback failed: closed=%v url=%q stage=%d title=%q",
				firstVP.isClosed(), cell.activeURL, cell.fallbackStage, cell.title)
		}
	})
}

func TestMyLivePauseAndOcclusionBandwidthSuspend(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout1x2)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "1001", "", "", "", "")
	env.a.liveOpenRoomInSlot(1, livepkg.PlatformDouyu, "2002", "", "", "", "")
	env.settle()

	cell0 := &env.a.ml.cells[0]
	vp0 := cell0.pl.vp.(*fakeLiveVideoPlayer)
	resolvesBefore := env.backend.resolveCount(livepkg.PlatformHuya, "1001")

	// 1. Pause slot 0: alive at 5s, stream released after >10s (11s).
	env.a.liveToggleCellPlay(0)
	env.advance(5 * time.Second)
	if vp0.isClosed() || cell0.pauseSuspended {
		t.Fatal("stream closed before 10s pause threshold")
	}
	env.advance(6 * time.Second) // 11s total paused
	if !vp0.isClosed() || !cell0.pauseSuspended || cell0.pl.vp != nil {
		t.Fatalf("stream not released after 11s pause: closed=%v pauseSuspended=%v vp=%v",
			vp0.isClosed(), cell0.pauseSuspended, cell0.pl.vp)
	}

	// Resume at <60s paused: reopens cached plan URL without re-extracting via ResolveStream.
	env.a.liveToggleCellPlay(0)
	env.settle()
	if cell0.paused || cell0.pauseSuspended || cell0.pl.vp == nil || !cell0.pl.vp.Playing() {
		t.Fatalf("resume <60s failed: paused=%v suspended=%v vp=%v", cell0.paused, cell0.pauseSuspended, cell0.pl.vp)
	}
	if got := env.backend.resolveCount(livepkg.PlatformHuya, "1001"); got != resolvesBefore {
		t.Fatalf("resume <60s called ResolveStream (%d -> %d), want cached plan reuse", resolvesBefore, got)
	}

	// Pause >60s (65s), then resume -> re-extracts fresh signed URL via ResolveStream!
	env.a.liveToggleCellPlay(0)
	env.advance(65 * time.Second)
	if !cell0.pauseSuspended {
		t.Fatal("expected pauseSuspended after 65s")
	}
	env.a.liveToggleCellPlay(0)
	env.settle()
	if got := env.backend.resolveCount(livepkg.PlatformHuya, "1001"); got != resolvesBefore+1 {
		t.Fatalf("resume >60s resolveCount = %d, want %d (fresh URL extraction)", got, resolvesBefore+1)
	}

	// 2. Occluded + muted cell >8s suspends stream AND danmaku WebSocket; unmuting via Solo wakes it immediately!
	cell1 := &env.a.ml.cells[1]
	vp1 := cell1.pl.vp.(*fakeLiveVideoPlayer)
	if !env.a.liveEffectiveCellMuted(env.a.ml, 1) || env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002") != 1 {
		t.Fatalf("pre-occlusion cell1 muted=%v dm=%d", env.a.liveEffectiveCellMuted(env.a.ml, 1), env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002"))
	}
	env.a.liveToggleMaximize(0) // occludes slot 1
	env.settle()                // render frame so liveTick observes occlusion start timestamp
	env.advance(4 * time.Second)
	if vp1.isClosed() || cell1.occludedSuspended {
		t.Fatal("occluded cell suspended before 8s grace period")
	}
	env.advance(5 * time.Second) // 9s occluded + muted
	if !vp1.isClosed() || !cell1.occludedSuspended || env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002") != 0 {
		t.Fatalf("occluded+muted cell did not suspend stream & danmaku at 9s: closed=%v occSusp=%v dm=%d",
			vp1.isClosed(), cell1.occludedSuspended, env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002"))
	}

	// Pressing '2' activates Solo Audio on occluded slot 1 -> wakes stream immediately for background listening!
	env.tt.Key(0, ui.Key2)
	env.settle()
	if cell1.occludedSuspended || cell1.pl.vp == nil || !cell1.pl.vp.Playing() {
		t.Fatalf("unmuting occluded cell via solo audio did not resume stream: occSusp=%v vp=%v", cell1.occludedSuspended, cell1.pl.vp)
	}
}

func TestMyLiveCrossModeSplitCookieAuthAndCompanion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	cfgRoot, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(cfgRoot, "Douyin")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}

	env := newMyLiveTestEnv(t)
	env.a.settingsFile = filepath.Join(profileDir, "settings.json")
	env.a.switchMode(modeLive)
	env.settle()

	// 1. Cookie import & logout persistence for Huya and Douyu.
	env.a.liveImportCookieText(livepkg.PlatformHuya, "yyuid=123456; udb_biztoken=tok_hy")
	env.a.liveImportCookieText(livepkg.PlatformDouyu, "acf_uid=98765; acf_auth=tok_dy")
	if !env.a.livePlatformLoggedIn(env.a.ml, livepkg.PlatformHuya) || !env.a.livePlatformLoggedIn(env.a.ml, livepkg.PlatformDouyu) {
		t.Fatal("expected Huya and Douyu logged in after cookie import")
	}
	if !strings.Contains(env.a.ml.huyaCookies(), "yyuid=123456") || !strings.Contains(env.a.ml.douyuCookies(), "acf_auth=tok_dy") {
		t.Fatalf("cookie getters mismatch: hy=%q dy=%q", env.a.ml.huyaCookies(), env.a.ml.douyuCookies())
	}

	// Add a followed channel so live-follows.json exists on disk alongside huya-cookies.json and douyu-cookies.json.
	_, _, err = env.a.ml.follows.Add(livepkg.Channel{
		Platform: livepkg.PlatformHuya,
		RoomID:   "660000",
		Name:     "LPL官方",
		Group:    "LOL",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Companion export includes Douyin/live-follows.json (PartConfig) and huya/douyu cookies (PartSessions).
	exp, err := companionExport(context.Background(), []string{companion.PartConfig, companion.PartSessions})
	if err != nil {
		t.Fatal(err)
	}
	gotPaths := make([]string, 0, len(exp.Files))
	for _, f := range exp.Files {
		gotPaths = append(gotPaths, f.Path)
	}
	for _, want := range []string{"Douyin/live-follows.json", "Douyin/huya-cookies.json", "Douyin/douyu-cookies.json"} {
		if !slices.Contains(gotPaths, want) {
			t.Fatalf("companionExport missing %q; got %v", want, gotPaths)
		}
	}

	// Logout Huya removes huya-cookies.json.
	env.a.liveLogoutPlatform(livepkg.PlatformHuya)
	if env.a.livePlatformLoggedIn(env.a.ml, livepkg.PlatformHuya) || localFileExists(env.a.liveCookiePath(livepkg.PlatformHuya)) {
		t.Fatal("Huya cookie logout did not clear state and file")
	}

	// 3. Cross-mode split.go: pin playing MyLive to side pane while MyFanqie runs in main pane!
	env.backend.plans["douyu:9999"] = livepkg.StreamPlan{
		Platform: livepkg.PlatformDouyu,
		RoomID:   "9999",
		Title:    "CS2 Major 决赛",
		Anchor:   "玩机器",
		State:    livepkg.StateLive,
		FlvURL:   "https://cdn.example.com/douyu/9999.flv",
	}
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformDouyu, "9999", "CS2 Major 决赛", "玩机器", "", "")
	env.settle()
	env.a.splitOpen() // pins playing modeLive to side pane and returns main pane to previous mode
	env.a.switchMode(modeFanqie)
	env.settle()

	if !env.a.split.on || env.a.split.side != modeLive || env.a.mode != modeFanqie {
		t.Fatalf("cross-mode split mismatch: on=%v side=%v main=%v", env.a.split.on, env.a.split.side, env.a.mode)
	}
	sp, ok := env.a.sidePlayback()
	if !ok || !sp.live || sp.vp == nil || !strings.Contains(sp.title, "玩机器") {
		t.Fatalf("sidePlayback for modeLive = (ok=%v live=%v vp=%v title=%q)", ok, sp.live, sp.vp, sp.title)
	}
}

func TestMyLiveWebDAVFollowsRoundTrip(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(dav)
	defer srv.Close()
	ctx := context.Background()

	// Source machine writes live-follows.json and uploads WebDAV bundle.
	src := settingsApp(t, `{"autoNext":true}`)
	src.backup.dav = webdavConfig{URL: srv.URL + "/dav/MyDouyin", User: "me", Password: "dav-pass"}
	srcStore, err := livepkg.NewFollowStore(src.liveFollowsPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := srcStore.SetCustomGroups([]string{"赛事"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srcStore.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "660000", Name: "LPL赛事", Group: "赛事"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srcStore.Add(livepkg.Channel{Platform: livepkg.PlatformBili, RoomID: "6", Name: "哔哩直播", Group: "综合"}); err != nil {
		t.Fatal(err)
	}

	bundle, err := src.webdavBackupBundle(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.liveFollows) == 0 || src.ml != nil {
		t.Fatalf("expected liveFollows payload without passive ensureLive: len=%d ml=%v", len(bundle.liveFollows), src.ml)
	}
	client := davClient{cfg: src.backup.dav, http: srv.Client()}
	if err := client.uploadBundle(ctx, bundle); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	_, uploaded := dav.files["/dav/MyDouyin/"+webdavLiveFollowsName]
	dav.mu.Unlock()
	if !uploaded {
		t.Fatalf("WebDAV server missing %s", webdavLiveFollowsName)
	}

	// Destination machine already has a local Douyu subscription + duplicate Huya subscription; restore merges additively!
	dst := settingsApp(t, `{"autoNext":false}`)
	dstStore, err := livepkg.NewFollowStore(dst.liveFollowsPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := dstStore.Add(livepkg.Channel{Platform: livepkg.PlatformDouyu, RoomID: "9999", Name: "本地斗鱼", Group: "娱乐"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dstStore.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "660000", Name: "本地LPL备注", Group: "LOL", RemarkLocked: true}); err != nil {
		t.Fatal(err)
	}

	downloaded, err := client.downloadBundle(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasSiblings, err := dst.restoreWebDAVBundle(downloaded); err != nil || !hasSiblings || dst.ml != nil {
		t.Fatalf("restoreWebDAVBundle: hasSiblings=%v ml=%v err=%v", hasSiblings, dst.ml, err)
	}

	mergedStore, err := livepkg.NewFollowStore(dst.liveFollowsPath())
	if err != nil {
		t.Fatal(err)
	}
	got := mergedStore.List()
	if len(got) != 3 {
		t.Fatalf("merged follows count = %d, want 3 (local douyu + deduped huya + cloud bili): %+v", len(got), got)
	}
	if !slices.Contains(mergedStore.CustomGroups(), "赛事") {
		t.Fatalf("merged custom groups missing 赛事: %v", mergedStore.CustomGroups())
	}
}

func TestMyLivePorcelainLogoAndMediaClientNoBodyTimeout(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(liveLogoPNG))
	if err != nil {
		t.Fatalf("decode liveLogoPNG: %v", err)
	}
	for _, pt := range [][2]int{{14, 14}, {114, 114}, {64, 10}, {64, 118}} {
		r, g, b, a := img.At(pt[0], pt[1]).RGBA()
		r8, g8, b8, a8 := r>>8, g>>8, b>>8, a>>8
		if a8 < 240 || r8 < 200 || g8 < 208 || b8 < 220 {
			t.Fatalf("liveLogoPNG cushion pixel (%d,%d) = rgba(%d,%d,%d,%d), want porcelain-white squircle base", pt[0], pt[1], r8, g8, b8, a8)
		}
	}

	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml
	if l.mediaClient == nil || l.mediaClient.Timeout != 0 {
		t.Fatalf("mediaClient.Timeout = %v, want 0 (unbounded streaming body)", l.mediaClient)
	}
	if l.httpClient == nil || l.httpClient.Timeout != 12*time.Second {
		t.Fatalf("httpClient.Timeout = %v, want 12s", l.httpClient)
	}

	env.a.livePlayChannelInSlot(0, livepkg.Channel{
		Platform: livepkg.PlatformDouyu,
		RoomID:   "6135669",
		Name:     "甜星kitty",
	})
	env.settle()
	if !l.cells[0].wsOnline || l.cells[0].wsStatusTxt != "弹幕已连接" {
		t.Fatalf("slot 0 danmaku status = (online=%v, txt=%q), want (true, 弹幕已连接)", l.cells[0].wsOnline, l.cells[0].wsStatusTxt)
	}
}

func TestMyLiveCrossPlatformSearchAndSubscribe(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.searchResults = []livepkg.SearchRoom{
		{Platform: livepkg.PlatformHuya, RoomID: "660000", Anchor: "英雄联盟赛事", Title: "LPL 总决赛", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "180万"},
		{Platform: livepkg.PlatformDouyu, RoomID: "288016", Anchor: "英雄联盟官方赛事", Title: "LPL 二路解说", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "96万"},
		{Platform: livepkg.PlatformBili, RoomID: "7734200", Anchor: "哔哩哔哩英雄联盟赛事", Title: "4K 原画直播", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "64万"},
		{Platform: livepkg.PlatformDouyin, RoomID: "208346497254", Anchor: "抖音英雄联盟", Title: "峡谷之巅冲分", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "25万"},
	}

	env.a.switchMode(modeLive)
	env.settle()

	l := env.a.ml
	l.rawInput = "英雄联盟"
	env.a.liveSubmitInput()
	env.settle()

	if !l.discoverOpen || l.discoverBusy || len(l.discoverResults) != 4 {
		t.Fatalf("cross-platform search state: open=%v busy=%v results=%d", l.discoverOpen, l.discoverBusy, len(l.discoverResults))
	}

	// Subscribe to the Bilibili result and play the Douyu result.
	env.a.liveSubscribeSearchRoom(l.discoverResults[2])
	env.settle()
	if len(l.follows.List()) != 1 || l.follows.List()[0].Platform != livepkg.PlatformBili {
		t.Fatalf("follows after subscribe = %+v, want bilibili:7734200", l.follows.List())
	}

	env.a.livePlayChannelInSlot(0, livepkg.Channel{
		Platform: l.discoverResults[1].Platform,
		RoomID:   l.discoverResults[1].RoomID,
		Name:     l.discoverResults[1].Anchor,
	})
	env.settle()
	if l.cells[0].platform != livepkg.PlatformDouyu || l.cells[0].roomID != "288016" {
		t.Fatalf("slot 0 after clicking search result = %s:%s, want douyu:288016", l.cells[0].platform, l.cells[0].roomID)
	}

	if err := env.tt.Click("返回订阅"); err != nil {
		t.Fatalf("click 返回订阅: %v", err)
	}
	env.settle()
	if l.discoverOpen {
		t.Fatal("discoverOpen remained true after clicking 返回订阅")
	}
}

func TestMyLiveDragToZoneAutoPartitioning(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()

	chHuya := livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "441195", Name: "胖炸"}
	dDouyu := liveChanDrag{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Name: "甜星kitty"}
	dBili := liveChanDrag{Platform: livepkg.PlatformBili, RoomID: "34348", Name: "棉花大哥哥"}
	dDouyin := liveChanDrag{Platform: livepkg.PlatformDouyin, RoomID: "208346497254", Name: "妖怪金手指"}

	l := env.a.ml
	env.a.livePlayChannelInSlot(0, chHuya)
	env.settle()

	// 1x1 -> drag right half -> auto-splits into 1x2 with Huya left, Douyu right.
	env.a.liveApplyDrop(liveDropSplitRight, dDouyu)
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[0].roomID != "441195" || l.cells[1].roomID != "6135669" {
		t.Fatalf("after right split drop: layout=%s c0=%s c1=%s", l.layout, l.cells[0].roomID, l.cells[1].roomID)
	}

	// 1x2 -> drag 1+2 zone -> auto-expands into 1+2 with Bili in slot 2.
	env.a.liveApplyDrop(liveDropSub1Plus2, dBili)
	env.settle()
	if l.layout != liveLayout1Plus2 || l.cells[2].roomID != "34348" {
		t.Fatalf("after 1+2 drop: layout=%s c2=%s", l.layout, l.cells[2].roomID)
	}

	// 1+2 -> drag 4th quadrant -> auto-expands into 2x2 with Douyin in slot 3.
	env.a.liveApplyDrop(liveDropSlot3, dDouyin)
	env.settle()
	if l.layout != liveLayout2x2 || l.cells[3].roomID != "208346497254" {
		t.Fatalf("after 2x2 drop: layout=%s c3=%s", l.layout, l.cells[3].roomID)
	}

	// Reset to 1x1 with Huya, add Douyu to sidebar follows, and verify a REAL pointer drag from sidebar into the right split zone!
	env.a.liveSetLayout(liveLayout1x1)
	env.a.livePlayChannelInSlot(0, chHuya)
	if _, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Name: "甜星kitty", RemarkLocked: true}); err != nil {
		t.Fatal(err)
	}
	env.settle()

	dragOver(t, env.tt, "甜星kitty", 920, 260)
	if !l.drag.on {
		t.Fatal("expected l.drag.on == true while dragging channel over stage")
	}
	rZone, ok := env.tt.Find("右半屏分屏")
	if !ok {
		t.Fatalf("expected 右半屏分屏 drop zone during drag; texts=%q", env.tt.Texts())
	}
	zx, zy := rZone.X+rZone.W/2, rZone.Y+rZone.H/2
	env.tt.Move(zx, zy)
	env.tt.Frame()
	dropAt(env.tt, zx, zy)
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[0].roomID != "441195" || l.cells[1].roomID != "6135669" {
		t.Fatalf("after real pointer drag onto 右半屏分屏: layout=%s c0=%s c1=%s", l.layout, l.cells[0].roomID, l.cells[1].roomID)
	}

	// Also verify left-split shifts slot 0 to slot 1.
	env.a.liveSetLayout(liveLayout1x1)
	env.a.livePlayChannelInSlot(0, chHuya)
	env.settle()
	env.a.liveApplyDrop(liveDropSplitLeft, dDouyu)
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[0].roomID != "6135669" || l.cells[1].roomID != "441195" {
		t.Fatalf("after left split drop: layout=%s c0=%s c1=%s", l.layout, l.cells[0].roomID, l.cells[1].roomID)
	}
}

func TestMyLiveTwoColumnQRFirstAuthDialog(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()

	env.a.liveOpenAuthDialog(livepkg.PlatformHuya)
	env.settle()
	l := env.a.ml
	if !l.auth.open || l.auth.platform != livepkg.PlatformHuya {
		t.Fatalf("auth dialog state = (open=%v, plat=%s), want (true, huya)", l.auth.open, l.auth.platform)
	}

	// Switch across platforms in the left rail.
	for _, label := range []string{"斗鱼", "B站", "抖音", "虎牙"} {
		if err := env.tt.Click(label); err != nil {
			t.Fatalf("click left rail %s: %v", label, err)
		}
		env.settle()
	}
	if l.auth.platform != livepkg.PlatformHuya {
		t.Fatalf("auth platform = %s, want huya", l.auth.platform)
	}

	if err := env.tt.Click("粘贴 Cookie"); err != nil {
		t.Fatalf("click 粘贴 Cookie: %v", err)
	}
	env.settle()
	if !l.auth.pasteOpen {
		t.Fatal("pasteOpen should be true after clicking 粘贴 Cookie")
	}
	if err := env.tt.Click("返回扫码"); err != nil {
		t.Fatalf("click 返回扫码: %v", err)
	}
	env.settle()
	if l.auth.pasteOpen {
		t.Fatal("pasteOpen should be false after clicking 返回扫码")
	}
}

func TestMyLiveInlineEditBoundsUnifiedFilterAndBrandMenuKeepsVideo(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml

	ch1, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Name: "甜星kitty", Group: "娱乐", RemarkLocked: true, GroupLocked: true})
	if err != nil {
		t.Fatal(err)
	}
	ch2, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "441195", Name: "胖炸", Group: "LOL", RemarkLocked: true, GroupLocked: true})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unified single search bar filters subscribed channels live without a second input box.
	l.rawInput = "胖炸"
	env.tt.Frame()
	filtered := l.filteredChannels()
	if len(filtered) != 1 || filtered[0].ID != ch2.ID {
		t.Fatalf("unified rawInput live filter = %+v, want only 胖炸", filtered)
	}
	l.rawInput = ""
	env.tt.Frame()

	// 2. Inline channel edit card stays strictly inside the 288px left sidebar without right-edge overflow.
	l.editingChanID = ch1.ID
	l.editingChanName = ch1.Name
	l.editingChanGroup = ch1.Group
	env.tt.Frame()
	for _, btnLabel := range []string{"取消", "保存"} {
		r, ok := env.tt.Find(btnLabel)
		if !ok {
			t.Fatalf("missing %s button in inline channel edit card", btnLabel)
		}
		if r.X < 0 || r.X+r.W > 280 {
			t.Fatalf("inline edit button %s overflowed sidebar bounds: rect=%+v (sidebar width=288)", btnLabel, r)
		}
	}
	if err := env.tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	env.tt.Frame()
	if l.editingChanID != "" {
		t.Fatal("editingChanID should clear on 取消")
	}

	// 3. Opening top-left mode dropdown (brandMenuOpen) MUST NOT blank active video surfaces!
	env.a.liveSetLayout(liveLayout1x2)
	env.a.livePlayChannelInSlot(0, ch1)
	env.a.livePlayChannelInSlot(1, ch2)
	env.settle()

	env.a.brandMenuOpen = true
	env.tt.Frame()
	if l.cells[0].surface.off || l.cells[1].surface.off {
		t.Fatalf("brandMenuOpen blanked live video surfaces: c0.off=%v c1.off=%v", l.cells[0].surface.off, l.cells[1].surface.off)
	}
}

func TestMyLiveEnglishKeywordSearchesDouyinAndSurfacesVerifyNotice(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.searchResults = []livepkg.SearchRoom{
		{Platform: livepkg.PlatformHuya, RoomID: "31203728", Anchor: "IShowSpeed", Title: "IShowSpeed", State: livepkg.StateOffline},
	}
	env.backend.searchErr = dy.ErrVerify

	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml

	// Even with PlatformDouyin filter selected, typing "ishowspeed" must run Search (not open a bogus douyin:ishowspeed room!).
	l.platformFilter = livepkg.PlatformDouyin
	l.rawInput = "ishowspeed"
	env.a.liveSubmitInput()
	env.settle()
	if l.cells[0].hasRoom() || l.pendingRoomID != "" {
		t.Fatalf("ishowspeed was misclassified as a room ID: cell0=%s:%s pending=%q", l.cells[0].platform, l.cells[0].roomID, l.pendingRoomID)
	}
	if !l.discoverOpen || !l.discoverNeedVerify || !env.tt.HasText("抖音搜索需完成安全验证") {
		t.Fatalf("expected Douyin verify notice in discover shelf: open=%v needVerify=%v texts=%q", l.discoverOpen, l.discoverNeedVerify, env.tt.Texts())
	}

	// Once Douyin verification passes, re-running search displays IShowSpeed's live Douyin room first!
	l.platformFilter = ""
	env.backend.searchErr = nil
	env.backend.searchResults = append(env.backend.searchResults, livepkg.SearchRoom{
		Platform: livepkg.PlatformDouyin,
		RoomID:   "882910334411",
		Anchor:   "IShowSpeed甲亢哥",
		Title:    "IShowSpeed China Tour Live",
		State:    livepkg.StateLive,
	})
	env.a.liveRunSearch("ishowspeed")
	env.settle()
	if l.discoverNeedVerify || len(l.discoverResults) != 2 {
		t.Fatalf("after verification: needVerify=%v results=%+v", l.discoverNeedVerify, l.discoverResults)
	}
}

func makeLiveStagePoster(hexBg1, hexBg2 string) ([]byte, error) {
	parseHex := func(h string) (uint8, uint8, uint8) {
		var r, g, b uint8
		fmt.Sscanf(strings.TrimPrefix(h, "#"), "%02x%02x%02x", &r, &g, &b)
		return r, g, b
	}
	r1, g1, b1 := parseHex(hexBg1)
	r2, g2, b2 := parseHex(hexBg2)
	const w, h = 640, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		fy := float64(y) / float64(h)
		for x := 0; x < w; x++ {
			fx := float64(x) / float64(w)
			t := fx*0.55 + fy*0.45
			// Subtle broadcast stage spotlight & grid accent
			dx, dy := fx-0.48, fy-0.42
			spot := max(0.0, 1.0-(dx*dx+dy*dy)*2.8) * 0.28
			grid := 1.0
			if x%64 == 0 || y%64 == 0 {
				grid = 1.12
			}
			cr := min(255.0, (float64(r1)*(1-t)+float64(r2)*t+spot*90)*grid)
			cg := min(255.0, (float64(g1)*(1-t)+float64(g2)*t+spot*90)*grid)
			cb := min(255.0, (float64(b1)*(1-t)+float64(b2)*t+spot*110)*grid)
			img.SetRGBA(x, y, color.RGBA{R: uint8(cr), G: uint8(cg), B: uint8(cb), A: 255})
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, img)
	return buf.Bytes(), err
}

func TestMyLiveQuadScreenshot(t *testing.T) {
	outPath := os.Getenv("MYLIVE_SHOT")
	if outPath == "" {
		t.Skip("MYLIVE_SHOT not set")
	}

	env := newMyLiveTestEnv(t)
	env.a.now = nil // use real ui.Tester clock so danmakuLayer's frame-late compensation aligns seamlessly
	env.a.orbit.theme = "dark"
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout2x2)

	pics := make(chan func(), 64)
	env.a.ml.img = newImages(func(u string) ([]byte, error) {
		c1, c2, ok := strings.Cut(strings.TrimPrefix(u, "stage:"), ":")
		if !ok {
			c1, c2 = "#1e293b", "#0f172a"
		}
		return makeLiveStagePoster(c1, c2)
	}, func(fn func()) { pics <- fn })

	seed := []struct {
		plat     livepkg.Platform
		roomID   string
		name     string
		title    string
		category string
		group    string
		cover    string
		state    livepkg.LiveState
		pinned   bool
	}{
		{livepkg.PlatformHuya, "660000", "LPL英雄联盟赛事", "2026 LPL 夏季总决赛 BLG vs TES", "英雄联盟", "LOL", "stage:#2b1c10:#0f172a", livepkg.StateLive, true},
		{livepkg.PlatformDouyu, "6657", "玩机器Machine", "CS2 Major 决赛二路解说 纯净原画", "CS2", "综合", "stage:#2a1520:#111827", livepkg.StateLive, true},
		{livepkg.PlatformBili, "22637261", "A-SOUL官方直播", "周末3D演唱会 蓝光杜比直连", "虚拟主播", "娱乐", "stage:#261733:#0f172a", livepkg.StateLive, false},
		{livepkg.PlatformDouyin, "800188", "环球自驾探险", "冰岛极光环岛自驾 Day 14", "户外旅行", "户外", "stage:#0f292e:#0b1320", livepkg.StateLive, false},
		{livepkg.PlatformHuya, "991111", "王者荣耀KPL", "KPL 春季赛重播精选", "王者荣耀", "王者", "stage:#1e293b:#0f172a", livepkg.StateReplay, false},
		{livepkg.PlatformBili, "7734200", "独立游戏茶话会", "今晚八点黑神话连播", "单机游戏", "综合", "stage:#1e293b:#0f172a", livepkg.StateOffline, false},
	}

	var added []livepkg.Channel
	for _, s := range seed {
		k := string(s.plat) + ":" + s.roomID
		env.backend.statuses[k] = livepkg.RoomStatus{
			Platform:  s.plat,
			RoomID:    s.roomID,
			Title:     s.title,
			Anchor:    s.name,
			Category:  s.category,
			Cover:     s.cover,
			State:     s.state,
			CheckedAt: env.clock,
		}
		env.backend.plans[k] = livepkg.StreamPlan{
			Platform: s.plat,
			RoomID:   s.roomID,
			Title:    s.title,
			Anchor:   s.name,
			Category: s.category,
			State:    s.state,
			FlvURL:   fmt.Sprintf("https://cdn.example.com/%s/%s.flv", s.plat, s.roomID),
			Qualities: []livepkg.Quality{
				{ID: "0", Label: "原画 10M", Active: true},
				{ID: "4000", Label: "蓝光 4M"},
			},
			Lines: []livepkg.Line{
				{ID: "tx", Label: "主线 TX", Active: true},
				{ID: "hw", Label: "备线 HW"},
			},
		}
		ch, _, err := env.a.ml.follows.Add(livepkg.Channel{
			Platform:     s.plat,
			RoomID:       s.roomID,
			Name:         s.name,
			Group:        s.group,
			Pinned:       s.pinned,
			RemarkLocked: true,
			GroupLocked:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		added = append(added, ch)
	}

	env.a.liveRefreshStatuses()
	env.settle()

	for i := range 4 {
		env.a.livePlayChannelInSlot(i, added[i])
	}
	env.a.ml.soloSlot = 0
	env.a.ml.focusedSlot = 2
	env.a.ml.chatOpen = true
	env.backend.canSendBili = true
	env.settle()

	// Feed vivid colored flying danmaku bullets across all 4 live cells.
	sampleDMs := [4][]livepkg.DanmakuMsg{
		{
			{User: "召唤师1号", Text: "这波团战拉满了！！", Color: 0xffffff, Mode: 1},
			{User: "峡谷先锋", Text: "BLG 冲冲冲！纯净流零延迟", Color: 0xffb020, Mode: 1},
		},
		{
			{User: "茄子", Text: "Nice shot! 666666", Color: 0x38bdf8, Mode: 1},
			{User: "Major观众", Text: "四开看比赛太爽了", Color: 0xffffff, Mode: 1},
		},
		{
			{User: "嘉心糖", Text: "舞台灯光效果绝美 ✨", Color: 0xfb7299, Mode: 1},
			{User: "高能舰长", Text: "[SC ¥50] 全场欢呼！", Color: 0xfbbf24, Mode: 5, SuperChat: true, Price: 50},
		},
		{
			{User: "旅行家", Text: "极光太震撼了！！", Color: 0x34d399, Mode: 1},
		},
	}
	for slotIdx, list := range sampleDMs {
		for _, m := range list {
			env.a.liveHandleCellDanmaku(slotIdx, m)
		}
	}

	// Drain cover image decodes and advance Tester clock 1.8s so scrolling colored danmaku fly across all 4 cells.
	for range 12 {
		env.tt.Advance(150 * time.Millisecond)
		env.tt.Frame()
	drainPics:
		for {
			select {
			case fn := <-pics:
				fn()
			default:
				break drainPics
			}
		}
	}
	env.tt.Frame()

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, env.tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	if editPath := os.Getenv("MYLIVE_EDIT_SHOT"); editPath != "" {
		env.a.ml.editingChanID = added[0].ID
		env.a.ml.editingChanName = added[0].Name
		env.a.ml.editingChanGroup = added[0].Group
		env.tt.Frame()
		var ebuf bytes.Buffer
		if err := png.Encode(&ebuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(editPath, ebuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		env.a.ml.editingChanID = ""
		env.tt.Frame()
	}

	if menuPath := os.Getenv("MYLIVE_MENU_SHOT"); menuPath != "" {
		env.a.brandMenuOpen = true
		env.tt.Frame()
		var mbuf bytes.Buffer
		if err := png.Encode(&mbuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(menuPath, mbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		env.a.brandMenuOpen = false
		env.tt.Frame()
	}

	if loginPath := os.Getenv("MYLIVE_LOGIN_SHOT"); loginPath != "" {
		env.a.ml.douyuLoggedIn = true
		env.a.liveOpenAuthDialog(livepkg.PlatformHuya)
		// Generate a crisp deterministic 21x21 QR-like bitmap so the QR card renders faithfully in headless mode.
		const qrN = 180
		qrImg := image.NewRGBA(image.Rect(0, 0, qrN, qrN))
		for y := range qrN {
			for x := range qrN {
				qrImg.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
		const mod = 6 // 25x25 modules * 6px = 150px centered in 180x180
		const off = 15
		isFinder := func(mx, my, ox, oy int) (bool, bool) {
			dx, dy := mx-ox, my-oy
			if dx < 0 || dx >= 7 || dy < 0 || dy >= 7 {
				return false, false
			}
			on := dx == 0 || dx == 6 || dy == 0 || dy == 6 || (dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4)
			return true, on
		}
		for my := range 25 {
			for mx := range 25 {
				in1, on1 := isFinder(mx, my, 0, 0)
				in2, on2 := isFinder(mx, my, 18, 0)
				in3, on3 := isFinder(mx, my, 0, 18)
				dark := false
				switch {
				case in1:
					dark = on1
				case in2:
					dark = on2
				case in3:
					dark = on3
				case (mx < 8 && my < 8) || (mx >= 17 && my < 8) || (mx < 8 && my >= 17):
					dark = false
				default:
					dark = ((mx*17 + my*31 + (mx^my)*7) % 11) < 5
				}
				if dark {
					for py := range mod {
						for px := range mod {
							qrImg.SetRGBA(off+mx*mod+px, off+my*mod+py, color.RGBA{17, 24, 39, 255})
						}
					}
				}
			}
		}
		var qrBuf bytes.Buffer
		if err := png.Encode(&qrBuf, qrImg); err != nil {
			t.Fatal(err)
		}
		bmp, err := ui.DecodeBitmap(qrBuf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		env.a.ml.auth.qrBmp = bmp
		env.a.ml.auth.errMsg = ""
		env.tt.Frame()
		env.tt.Frame()

		var lbuf bytes.Buffer
		if err := png.Encode(&lbuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loginPath, lbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		env.a.liveCloseAuthDialog()
	}

	if searchPath := os.Getenv("MYLIVE_SEARCH_SHOT"); searchPath != "" {
		env.backend.searchResults = []livepkg.SearchRoom{
			{Platform: livepkg.PlatformHuya, RoomID: "660000", Anchor: "LPL英雄联盟赛事", Title: "2026 LPL 夏季总决赛", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "182.4万"},
			{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Anchor: "甜星kitty", Title: "新人主播第7天 英雄联盟水友赛", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "14.8万"},
			{Platform: livepkg.PlatformBili, RoomID: "34348", Anchor: "棉花大哥哥", Title: "英雄联盟深夜高分局教学 蓝光60帧", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "32.1万"},
			{Platform: livepkg.PlatformDouyin, RoomID: "208346497254", Anchor: "妖怪金手指-小平", Title: "英雄联盟冲刺国服第一 纯净流", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "8.6万"},
		}
		env.a.ml.rawInput = "英雄联盟"
		env.a.liveSubmitInput()
		env.settle()
		env.a.ml.chatOpen = false
		env.a.liveSetLayout(liveLayout1x1)
		env.tt.Frame()
		// Real pointer drag from "甜星kitty" search result onto the right-split spatial drop zone!
		dragOver(t, env.tt, "甜星kitty", 1120, 260)
		if rZone, ok := env.tt.Find("右半屏分屏"); ok {
			env.tt.Move(rZone.X+rZone.W/2, rZone.Y+rZone.H/2)
			env.tt.Frame()
		}

		var sbuf bytes.Buffer
		if err := png.Encode(&sbuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(searchPath, sbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
