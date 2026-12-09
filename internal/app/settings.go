package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/aisub"
	"douyin/internal/dy"
	"douyin/internal/fq"
	"douyin/internal/yt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// settings are what the app keeps between launches: the choices of the
// settings dialog, and of the bar under the video that are the same ones
// (连播, the bullet comments, the definition, the volume). They live beside
// the login's cookies.
type settings struct {
	AutoNext         bool          `json:"autoNext"`
	ReverseNext      bool          `json:"reverseNext,omitempty"`  // 倒序连播 in an author's works or a 合集 (#229)
	FollowLatest     bool          `json:"followLatest,omitempty"` // 关注 sorted 最新, the newest videos first (#227)
	SearchVideos     bool          `json:"searchVideos,omitempty"` // 抖音 searches 视频 only, not 综合 (#358)
	SkipLive         bool          `json:"skipLive,omitempty"`
	SkipAds          bool          `json:"skipAds,omitempty"`      // 推荐 skips what Douyin marks an ad, 带货 among them (#183)
	LoudnessNorm     bool          `json:"loudnessNorm,omitempty"` // 音量均衡
	Danmaku          bool          `json:"danmaku"`
	DanmakuSpeed     float64       `json:"danmakuSpeed,omitempty"`
	DanmakuSize      float32       `json:"danmakuSize,omitempty"`
	DanmakuWeight    int           `json:"danmakuWeight,omitempty"`
	DanmakuStroke    string        `json:"danmakuStroke,omitempty"`
	DanmakuOpacity   float32       `json:"danmakuOpacity,omitempty"`
	DanmakuArea      float32       `json:"danmakuArea,omitempty"`
	DanmakuMerge     *bool         `json:"danmakuMerge,omitempty"`     // nil or true folds repeats into one, as 来了×12
	DanmakuMergeText bool          `json:"danmakuMergeText,omitempty"` // the count as 来了(12) in the comment's white (#349)
	DanmakuOverBars  bool          `json:"danmakuOverBars,omitempty"`  // comments take the black bar above the picture (#349)
	DanmakuBlock     []string      `json:"danmakuBlock,omitempty"`     // words whose bullet comments are not shown
	Quality          string        `json:"quality"`                    // "" or 智能 for Douyin's pick
	LiveQuality      string        `json:"liveQuality,omitempty"`      // "" or 智能 for live default
	Volume           float64       `json:"volume"`
	PlaybackSpeed    float64       `json:"playbackSpeed"`
	SpeedStep        float64       `json:"speedStep,omitempty"` // 调速步进 of the speed keys
	Muted            bool          `json:"muted"`
	Theme            string        `json:"theme,omitempty"` // "", "light", or "dark"
	Mode             string        `json:"mode,omitempty"`
	StartPage        string        `json:"startPage,omitempty"`   // 抖音's launch page: "" for 引力场, "picks" or "feed" (#257)
	ModeOrder        []string      `json:"modeOrder,omitempty"`   // the modes' order in the lists, by appMode.String; nil for appMode's (#197)
	HiddenModes      []string      `json:"hiddenModes,omitempty"` // the modes the lists leave out
	EdgeDockOff      bool          `json:"edgeDockOff,omitempty"` // the window's left edge brings no mode dock out
	HGDirect         *bool         `json:"hgDirect,omitempty"`
	HGSignerURL      string        `json:"hgSignerURL,omitempty"`
	HGSignerToken    string        `json:"hgSignerToken,omitempty"`
	HGFeedScope      string        `json:"hgFeedScope,omitempty"`    // what 红果刷剧 plays: "" for all, 真人剧 or 漫剧
	HGFeedEpisodes   bool          `json:"hgFeedEpisodes,omitempty"` // 刷剧's wheel and ↑/↓ go to the next episode, not drama
	HGNextSeason     *bool         `json:"hgNextSeason,omitempty"`   // nil or true: a season's last episode goes on to the next season's first (#189)
	HGSourceReader   bool          `json:"hgSourceReader,omitempty"` // Media Engine here rejected 红果's HEVC (#52)
	HGGridDensity    string        `json:"hgGridDensity,omitempty"`
	XHSGridDensity   string        `json:"xhsGridDensity,omitempty"`
	HGDenseGrid      bool          `json:"hgDenseGrid,omitempty"`     // 红果's series grids show smaller cards, more to a screen (#199)
	ExtPlayer        string        `json:"extPlayer,omitempty"`       // 外部播放器's ID, "" for the first found (#185)
	ExtPlayerPath    string        `json:"extPlayerPath,omitempty"`   // the player program picked by hand
	ExtPlayerArgs    string        `json:"extPlayerArgs,omitempty"`   // the options it starts with: 超分, 插帧
	DownloadDir      string        `json:"downloadDir,omitempty"`     // 下载位置, "" for the system's Downloads (#366)
	ProxyURL         string        `json:"proxyUrl,omitempty"`        // TikTok's proxy, http(s):// or socks5://; "" finds the system's
	TikTokRegion     string        `json:"tiktokRegion,omitempty"`    // e.g. "US", "JP", "GB"
	Subtitles        *bool         `json:"subtitles,omitempty"`       // nil or true shows WebVTT subtitles on TikTok
	SubTranslate     *bool         `json:"subTranslate,omitempty"`    // nil or true translates non-Chinese subtitles to Chinese
	SubtitleSize     float32       `json:"subtitleSize,omitempty"`    // 字幕大小, a scale of subSizes; 0 for 标准
	SeeThrough       float64       `json:"seeThrough,omitempty"`      // the pinned window's and 小窗's 透明度, 0 to maxSeeThrough
	PipShape         string        `json:"pipShape,omitempty"`        // 小窗方向: "" follows the picture, "portrait" or "landscape" (#371)
	CloseToTray      bool          `json:"closeToTray,omitempty"`     // 关闭窗口时缩到托盘 rather than quit
	MinimizeToTray   bool          `json:"minimizeToTray,omitempty"`  // 最小化窗口时缩到托盘 (#362)
	TrayKeepsPlaying bool          `json:"trayPlaying,omitempty"`     // 缩到托盘时继续播放 rather than pause (#362)
	BlurAction       string        `json:"blurAction,omitempty"`      // 切走窗口时: "", "pause" or "pip" (#220)
	KeepOverlays     bool          `json:"keepOverlays,omitempty"`    // 沉浸播放 off: Douyin's overlays stay while it plays (#143)
	ClearScreen      bool          `json:"clearScreen,omitempty"`     // 清屏模式: video alone, no title/rail/danmaku or bar flash on switch (#247)
	CommentsBelow    bool          `json:"commentsBelow,omitempty"`   // 互动面板位置 下方: every mode's comments and live chat open under the video (#207, #325)
	CommentsHeight   float32       `json:"commentsHeight,omitempty"`  // their height there, as the divider left it; 0 for the default
	CommentsWidth    float32       `json:"commentsWidth,omitempty"`   // 抖音's comments' width beside the video, as its divider left it; 0 for the default (#226)
	BiliDrawerWidth  float32       `json:"biliDrawerWidth,omitempty"` // MyBili video's side panel's, as its edge left it; 0 for the default (#349)
	DockLabels       bool          `json:"dockLabels,omitempty"`      // 侧栏显示文字: each dock entry's name under its icon (#151)
	DockAway         bool          `json:"dockAway,omitempty"`        // 播放时隐藏侧栏: the dock out of the way while a video plays (#331)
	Companion        bool          `json:"companion,omitempty"`       // 客厅伴侣服务: serve paired MyEnjoy TVs on the LAN
	UIScale          float32       `json:"uiScale,omitempty"`         // 界面大小, one of uiScales; 0 for 100%
	YTQuality        int           `json:"ytQuality,omitempty"`       // MyYouTube's 固定画质, a height of ytQualities; 0 for 自动 (#128)
	YTTheater        bool          `json:"ytTheater,omitempty"`       // MyYouTube opens videos in 剧场 (#130)
	AISub            *aisub.Config `json:"aiSub,omitempty"`           // AI 实时字幕用户自填接口配置
	AISubAuto        bool          `json:"aiSubAuto,omitempty"`       // 无自带字幕时自动启用 AI 字幕
	Lang             string        `json:"lang,omitempty"`            // 界面语言: "" for Chinese, "en" for English (#228)

	BiliGridDensity string `json:"biliGridDensity,omitempty"` // MyBili feed card density: "", "medium", or "compact"
	BiliWatchLayout string `json:"biliWatchLayout,omitempty"` // MyBili watch page layout: "" (classic wide) or "immersive"
	BiliRightClick  string `json:"biliRightClick,omitempty"`  // a right click on the picture: a biliRightAction, "" for none (#361)
	BiliRightDouble string `json:"biliRightDouble,omitempty"` // a right double click on it

	// 空降助手 (#278): off with no server until the user fills one in, and
	// each category's policy where not its default.
	BiliSponsor       bool              `json:"biliSponsor,omitempty"`
	BiliSponsorServer string            `json:"biliSponsorServer,omitempty"`
	BiliSponsorPolicy map[string]string `json:"biliSponsorPolicy,omitempty"`

	// 番茄小说 (#293): reader defaults, bounded offline cache (pointer so explicit 0 disables cache), and optional external chapter sidecar.
	FQFontSize           int    `json:"fqFontSize,omitempty"`
	FQLineHeight         int    `json:"fqLineHeight,omitempty"` // line-height percent 130..240 (1.30..2.40); 0 for default 175
	FQPageWidth          int    `json:"fqPageWidth,omitempty"`
	FQPaperTheme         string `json:"fqPaperTheme,omitempty"` // "", "follow", "paper", "sepia", "green", "night"
	FQPageMode           string `json:"fqPageMode,omitempty"`   // "", "scroll", "paged"
	FQCacheLimitMB       *int   `json:"fqCacheLimitMB,omitempty"`
	FQRecordHistory      *bool  `json:"fqRecordHistory,omitempty"` // nil or true records local reading history
	FQSidecarURL         string `json:"fqSidecarURL,omitempty"`
	FQSidecarAllowRemote bool   `json:"fqSidecarAllowRemote,omitempty"`
	FQSidecarChapterPath string `json:"fqSidecarChapterPath,omitempty"`

	FQTTS *fqTTSSettingsJSON `json:"fqTTS,omitempty"`

	// KeyBindings are the shortcuts bound to other keys than their defaults,
	// by keyAction id, as "speedUp": "Shift+Period"; "" for none.
	KeyBindings map[string]string `json:"keyBindings,omitempty"`

	// ModeSpeeds are each mode's speed by appMode.String, 1x left out (#217).
	// nil, as written before, plays every mode at PlaybackSpeed.
	ModeSpeeds map[string]float64 `json:"modeSpeeds,omitempty"`
}

func (s settings) equal(other settings) bool {
	d1, d2 := true, true
	if s.HGDirect != nil {
		d1 = *s.HGDirect
	}
	if other.HGDirect != nil {
		d2 = *other.HGDirect
	}
	eqBoolPtr := func(a, b *bool, def bool) bool {
		va, vb := def, def
		if a != nil {
			va = *a
		}
		if b != nil {
			vb = *b
		}
		return va == vb
	}
	eqIntPtr := func(a, b *int, def int) bool {
		va, vb := def, def
		if a != nil {
			va = *a
		}
		if b != nil {
			vb = *b
		}
		return va == vb
	}
	eqAISub := func(a, b *aisub.Config) bool {
		var va, vb aisub.Config
		if a != nil {
			va = a.Normalized()
		}
		if b != nil {
			vb = b.Normalized()
		}
		return va == vb
	}
	return s.AutoNext == other.AutoNext &&
		s.ReverseNext == other.ReverseNext &&
		s.FollowLatest == other.FollowLatest &&
		s.SearchVideos == other.SearchVideos &&
		s.SkipLive == other.SkipLive &&
		s.SkipAds == other.SkipAds &&
		s.LoudnessNorm == other.LoudnessNorm &&
		s.Danmaku == other.Danmaku &&
		s.DanmakuSpeed == other.DanmakuSpeed &&
		s.DanmakuSize == other.DanmakuSize &&
		s.DanmakuWeight == other.DanmakuWeight &&
		s.DanmakuStroke == other.DanmakuStroke &&
		s.DanmakuOpacity == other.DanmakuOpacity &&
		s.DanmakuArea == other.DanmakuArea &&
		eqBoolPtr(s.DanmakuMerge, other.DanmakuMerge, true) &&
		s.DanmakuMergeText == other.DanmakuMergeText &&
		s.DanmakuOverBars == other.DanmakuOverBars &&
		slices.Equal(s.DanmakuBlock, other.DanmakuBlock) &&
		s.Quality == other.Quality &&
		s.LiveQuality == other.LiveQuality &&
		s.Volume == other.Volume &&
		s.PlaybackSpeed == other.PlaybackSpeed &&
		maps.Equal(s.ModeSpeeds, other.ModeSpeeds) &&
		s.SpeedStep == other.SpeedStep &&
		s.Muted == other.Muted &&
		s.Theme == other.Theme &&
		s.Mode == other.Mode &&
		s.StartPage == other.StartPage &&
		slices.Equal(s.ModeOrder, other.ModeOrder) &&
		slices.Equal(s.HiddenModes, other.HiddenModes) &&
		s.EdgeDockOff == other.EdgeDockOff &&
		d1 == d2 &&
		s.HGSignerURL == other.HGSignerURL &&
		s.HGSignerToken == other.HGSignerToken &&
		s.HGFeedScope == other.HGFeedScope &&
		s.HGFeedEpisodes == other.HGFeedEpisodes &&
		eqBoolPtr(s.HGNextSeason, other.HGNextSeason, true) &&
		s.HGSourceReader == other.HGSourceReader &&
		s.HGDenseGrid == other.HGDenseGrid &&
		s.ExtPlayer == other.ExtPlayer && s.ExtPlayerPath == other.ExtPlayerPath && s.ExtPlayerArgs == other.ExtPlayerArgs &&
		s.DownloadDir == other.DownloadDir &&
		s.ProxyURL == other.ProxyURL &&
		s.TikTokRegion == other.TikTokRegion &&
		eqBoolPtr(s.Subtitles, other.Subtitles, true) &&
		eqBoolPtr(s.SubTranslate, other.SubTranslate, true) &&
		s.SubtitleSize == other.SubtitleSize &&
		s.SeeThrough == other.SeeThrough &&
		s.PipShape == other.PipShape &&
		s.CloseToTray == other.CloseToTray &&
		s.MinimizeToTray == other.MinimizeToTray &&
		s.TrayKeepsPlaying == other.TrayKeepsPlaying &&
		s.BlurAction == other.BlurAction &&
		s.BiliRightClick == other.BiliRightClick &&
		s.BiliRightDouble == other.BiliRightDouble &&
		s.KeepOverlays == other.KeepOverlays &&
		s.ClearScreen == other.ClearScreen &&
		s.CommentsBelow == other.CommentsBelow &&
		s.CommentsHeight == other.CommentsHeight &&
		s.CommentsWidth == other.CommentsWidth &&
		s.BiliDrawerWidth == other.BiliDrawerWidth &&
		s.DockLabels == other.DockLabels &&
		s.DockAway == other.DockAway &&
		s.Companion == other.Companion &&
		s.UIScale == other.UIScale &&
		s.YTQuality == other.YTQuality &&
		s.YTTheater == other.YTTheater &&
		eqAISub(s.AISub, other.AISub) &&
		s.AISubAuto == other.AISubAuto &&
		s.Lang == other.Lang &&
		s.BiliGridDensity == other.BiliGridDensity &&
		s.HGGridDensity == other.HGGridDensity && s.XHSGridDensity == other.XHSGridDensity &&
		s.BiliWatchLayout == other.BiliWatchLayout &&
		s.BiliSponsor == other.BiliSponsor &&
		s.BiliSponsorServer == other.BiliSponsorServer &&
		maps.Equal(s.BiliSponsorPolicy, other.BiliSponsorPolicy) &&
		clampFQFontSize(s.FQFontSize) == clampFQFontSize(other.FQFontSize) &&
		clampFQLineHeightPct(s.FQLineHeight) == clampFQLineHeightPct(other.FQLineHeight) &&
		clampFQPageWidth(s.FQPageWidth) == clampFQPageWidth(other.FQPageWidth) &&
		normalizeFQPaperTheme(s.FQPaperTheme) == normalizeFQPaperTheme(other.FQPaperTheme) &&
		normalizeFQPageMode(s.FQPageMode) == normalizeFQPageMode(other.FQPageMode) &&
		eqIntPtr(s.FQCacheLimitMB, other.FQCacheLimitMB, fq.DefaultCacheLimitMB) &&
		eqBoolPtr(s.FQRecordHistory, other.FQRecordHistory, true) &&
		strings.TrimSpace(s.FQSidecarURL) == strings.TrimSpace(other.FQSidecarURL) &&
		s.FQSidecarAllowRemote == other.FQSidecarAllowRemote &&
		strings.TrimSpace(s.FQSidecarChapterPath) == strings.TrimSpace(other.FQSidecarChapterPath) &&
		eqFQTTSSettings(s.FQTTS, other.FQTTS) &&
		maps.Equal(s.KeyBindings, other.KeyBindings)
}

// defaultSettings are a first launch's. HGDirect stays nil so unmarshaling
// cannot mutate a shared pointer and absent values default to true.
var defaultSettings = settings{Danmaku: true, Volume: 1, PlaybackSpeed: 1}

// settingsFile is where they are kept; "" without a configuration
// directory, as in a test.
func settingsFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "Douyin", "settings.json")
}

// loadSettings reads the settings, the defaults for what is not there, and
// puts them in place.
func (a *app) loadSettings(file string) {
	s := defaultSettings
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &s) // a damaged file leaves the defaults
	} else if !errors.Is(err, os.ErrNotExist) {
		a.toast = "设置没读出来：" + err.Error()
	}
	setUILang(s.Lang)
	hgDirect := true
	if s.HGDirect != nil {
		hgDirect = *s.HGDirect
	}
	a.autoNext, a.dmOff, a.quality, a.liveQuality = s.AutoNext, !s.Danmaku, s.Quality, s.LiveQuality
	a.reverseNext, a.followLatest, a.searchVideos = s.ReverseNext, s.FollowLatest, s.SearchVideos
	a.setSkipLive(s.SkipLive)
	a.setSkipAds(s.SkipAds)
	a.setDanmakuStyle(danmakuStyle{
		Speed:   s.DanmakuSpeed,
		Size:    s.DanmakuSize,
		Weight:  s.DanmakuWeight,
		Stroke:  s.DanmakuStroke,
		Opacity: s.DanmakuOpacity,
		Area:    s.DanmakuArea,
	})
	a.dmMergeOff = s.DanmakuMerge != nil && !*s.DanmakuMerge
	a.dmMergeText = s.DanmakuMergeText
	a.dmOverBars = s.DanmakuOverBars
	a.setDanmakuBlock(s.DanmakuBlock)
	a.orbit.theme = s.Theme
	a.mode = parseAppMode(s.Mode)
	if slices.ContainsFunc(launchPages, func(l struct{ value, label string }) bool { return l.value == s.StartPage }) {
		a.launchPage = s.StartPage
	}
	a.modes, a.dockOff = parseModeLayout(s.ModeOrder, s.HiddenModes), s.EdgeDockOff
	a.hgDirect = hgDirect
	a.hgSignerURL = strings.TrimSpace(s.HGSignerURL)
	a.hgSignerToken = strings.TrimSpace(s.HGSignerToken)
	if slices.ContainsFunc(hgFeedScopes, func(sc struct{ label, value string }) bool { return sc.value == s.HGFeedScope }) {
		a.hgFeedScope = s.HGFeedScope
	}
	a.hgFeedEpisodes = s.HGFeedEpisodes
	a.hgNextSeasonOff = s.HGNextSeason != nil && !*s.HGNextSeason
	a.hgSourceReader = s.HGSourceReader
	a.hgDenseGrid = s.HGDenseGrid
	a.hgGridDensity = normalizeBiliGridDensity(s.HGGridDensity)
	if s.HGGridDensity == "" && s.HGDenseGrid {
		a.hgGridDensity = "compact"
	}
	a.xhsGridDensity = normalizeBiliGridDensity(s.XHSGridDensity)
	a.ext.id, a.ext.path, a.ext.args = s.ExtPlayer, s.ExtPlayerPath, s.ExtPlayerArgs
	setDownloadDir(s.DownloadDir)
	a.applyThemeSource()
	a.loudnessNorm = s.LoudnessNorm
	loudnessNormNow.Store(a.loudnessNorm)
	a.setVolume(s.Volume, s.Muted)
	for i := range modeCount {
		m := appMode(i)
		sp := s.ModeSpeeds[m.String()] // 0, read as 1x, for one left out
		if s.ModeSpeeds == nil {       // kept before #217: one speed for all
			sp = s.PlaybackSpeed
		}
		a.speeds[m] = clampSpeed(sp)
	}
	a.applyRate()
	a.speedStep = s.SpeedStep
	a.setKeyBindings(resolveKeys(s.KeyBindings))
	a.subtitlesOff = s.Subtitles != nil && !*s.Subtitles
	a.subTranslateOff = s.SubTranslate != nil && !*s.SubTranslate
	a.subSize = s.SubtitleSize
	a.seeThrough = min(maxSeeThrough, max(0, s.SeeThrough))
	if slices.ContainsFunc(pipShapes, func(p struct{ value, label string }) bool { return p.value == s.PipShape }) {
		a.pipShape = s.PipShape
	}
	a.closeToTray = s.CloseToTray
	a.minimizeToTray, a.trayKeepsPlaying = s.MinimizeToTray, s.TrayKeepsPlaying
	if slices.ContainsFunc(blurActions, func(b struct{ value, label string }) bool { return b.value == s.BlurAction }) {
		a.blurAction = s.BlurAction
	}
	a.biliRight = [2]biliRightAction{parseBiliRightAction(s.BiliRightClick), parseBiliRightAction(s.BiliRightDouble)}
	a.keepOverlay = s.KeepOverlays
	a.setClear(s.ClearScreen)
	a.commentsBelow, a.commentsH, a.commentsW = s.CommentsBelow, max(0, s.CommentsHeight), max(0, s.CommentsWidth)
	a.biliDrawerW = max(0, s.BiliDrawerWidth)
	a.dockLabels, a.dockAwayWhilePlaying = s.DockLabels, s.DockAway
	a.comp.on = s.Companion // started once the hub's log is open (Run)
	if slices.Contains(uiScales, s.UIScale) {
		a.uiScale = s.UIScale
	}
	if slices.Contains(ytQualities, s.YTQuality) {
		a.ytQuality = s.YTQuality
	}
	a.ytTheater = s.YTTheater
	if s.AISub != nil {
		a.aiSub.cfg = s.AISub.Normalized()
	} else {
		a.aiSub.cfg = aisub.Config{}
	}
	a.aiSub.autoEnable = s.AISubAuto
	a.biliGridDensity = normalizeBiliGridDensity(s.BiliGridDensity)
	a.biliWatchLayout = normalizeBiliWatchLayout(s.BiliWatchLayout)
	a.sponsor.on, a.sponsor.server, a.sponsor.policy = s.BiliSponsor, s.BiliSponsorServer, loadSponsorPolicy(s.BiliSponsorPolicy)
	a.fqFontSize = clampFQFontSize(s.FQFontSize)
	a.fqLineHeightPct = clampFQLineHeightPct(s.FQLineHeight)
	a.fqPageWidth = clampFQPageWidth(s.FQPageWidth)
	a.fqPaperTheme = normalizeFQPaperTheme(s.FQPaperTheme)
	a.fqPageMode = normalizeFQPageMode(s.FQPageMode)
	if s.FQCacheLimitMB != nil {
		a.fqCacheLimitMB = clampFQCacheLimitMB(*s.FQCacheLimitMB)
		a.fqCacheLimitSet = true
	} else {
		a.fqCacheLimitMB = fq.DefaultCacheLimitMB
		a.fqCacheLimitSet = false
	}
	a.fqRecordHistoryOff = s.FQRecordHistory != nil && !*s.FQRecordHistory
	a.fqSidecarURL = strings.TrimSpace(s.FQSidecarURL)
	a.fqSidecarAllowRemote = s.FQSidecarAllowRemote
	a.fqSidecarChapterPath = strings.TrimSpace(s.FQSidecarChapterPath)
	a.applyFQTTSSettings(s.FQTTS)
	a.applyTikTokRegion(s.TikTokRegion)
	if s.ProxyURL != "" {
		if err := a.applyProxySetting(s.ProxyURL); err != nil {
			a.toast = "代理设置无效：" + err.Error()
		}
	}
	a.backup.dav = loadWebDAV(webdavFile(file))
	a.backup.saved = a.backup.dav
	a.settingsFile, a.saved = file, a.current()
}

// current is the settings as they are now.
func (a *app) current() settings {
	hgDirect := a.hgDirect
	dm := a.danmakuStyle()
	region := a.ttRegion
	if region == "" || region == "US" {
		region = ""
	}
	var subs, subTr, dmMerge, nextSeason, fqRecHist *bool
	if a.dmMergeOff {
		f := false
		dmMerge = &f
	}
	if a.hgNextSeasonOff {
		f := false
		nextSeason = &f
	}
	if a.subtitlesOff {
		f := false
		subs = &f
	}
	if a.subTranslateOff {
		f := false
		subTr = &f
	}
	if a.fqRecordHistoryOff {
		f := false
		fqRecHist = &f
	}
	var fqCachePtr *int
	if lim := a.fqCacheLimitMBValue(); lim != fq.DefaultCacheLimitMB {
		v := lim
		fqCachePtr = &v
	}
	fqFont := a.fqFontSizeValue()
	fqLine := a.fqLineHeightPctValue()
	fqWidth := a.fqPageWidthValue()
	fqTheme := a.fqPaperThemeValue()
	fqMode := a.fqPageModeValue()
	var aiSubCfg *aisub.Config
	if norm := a.aiSub.cfg.Normalized(); !norm.IsZero() {
		aiSubCfg = &norm
	}
	modeOrder, hiddenModes := a.modes.names()
	return settings{
		AutoNext:         a.autoNext,
		ReverseNext:      a.reverseNext,
		FollowLatest:     a.followLatest,
		SearchVideos:     a.searchVideos,
		SkipLive:         a.skipLive,
		SkipAds:          a.skipAds,
		LoudnessNorm:     a.loudnessNorm,
		Danmaku:          !a.dmOff,
		DanmakuSpeed:     dm.Speed,
		DanmakuSize:      dm.Size,
		DanmakuWeight:    dm.Weight,
		DanmakuStroke:    dm.Stroke,
		DanmakuOpacity:   dm.Opacity,
		DanmakuArea:      dm.Area,
		DanmakuMerge:     dmMerge,
		DanmakuMergeText: a.dmMergeText,
		DanmakuOverBars:  a.dmOverBars,
		DanmakuBlock:     a.dmBlock,
		Quality:          a.quality,
		LiveQuality:      a.liveQuality,
		Volume:           a.volume,
		PlaybackSpeed:    a.playSpeed(),
		ModeSpeeds:       a.modeSpeeds(),
		SpeedStep:        a.playSpeedStep(),
		Muted:            a.muted,
		Theme:            a.orbit.theme,
		Mode:             a.mode.String(),
		StartPage:        a.launchPage,
		ModeOrder:        modeOrder,
		HiddenModes:      hiddenModes,
		EdgeDockOff:      a.dockOff,
		HGDirect:         &hgDirect,
		HGSignerURL:      strings.TrimSpace(a.hgSignerURL),
		HGSignerToken:    strings.TrimSpace(a.hgSignerToken),
		HGFeedScope:      a.hgFeedScope,
		HGFeedEpisodes:   a.hgFeedEpisodes,
		HGNextSeason:     nextSeason,
		HGSourceReader:   a.hgSourceReader,
		HGDenseGrid:      a.hgDenseGrid,
		HGGridDensity:    a.hgGridDensity,
		XHSGridDensity:   a.xhsGridDensity,
		ExtPlayer:        a.ext.id,
		ExtPlayerPath:    a.ext.path,
		ExtPlayerArgs:    a.ext.args,
		DownloadDir:      customDownloadDir(),
		ProxyURL:         a.proxyURL,
		TikTokRegion:     region,
		Subtitles:        subs,
		SubTranslate:     subTr,
		SubtitleSize:     a.subSize,
		SeeThrough:       a.seeThrough,
		PipShape:         a.pipShape,
		CloseToTray:      a.closeToTray,
		MinimizeToTray:   a.minimizeToTray,
		TrayKeepsPlaying: a.trayKeepsPlaying,
		BlurAction:       a.blurAction,
		BiliRightClick:   string(a.biliRight[0]),
		BiliRightDouble:  string(a.biliRight[1]),
		KeepOverlays:     a.keepOverlay,
		ClearScreen:      a.clear,
		CommentsBelow:    a.commentsBelow,
		CommentsHeight:   a.commentsH,
		CommentsWidth:    a.commentsW,
		BiliDrawerWidth:  a.biliDrawerW,
		DockLabels:       a.dockLabels,
		DockAway:         a.dockAwayWhilePlaying,
		Companion:        a.comp.on,
		UIScale:          onOff(a.uiScale == 1, 0, a.uiScale),
		YTQuality:        a.ytQuality,
		YTTheater:        a.ytTheater,
		AISub:            aiSubCfg,
		AISubAuto:        a.aiSub.autoEnable,
		Lang:             uiLang(),
		KeyBindings:      a.keyOverrides,

		BiliGridDensity: normalizeBiliGridDensity(a.biliGridDensity),
		BiliWatchLayout: normalizeBiliWatchLayout(a.biliWatchLayout),

		BiliSponsor:       a.sponsor.on,
		BiliSponsorServer: strings.TrimSpace(a.sponsor.server),
		BiliSponsorPolicy: cloneSponsorPolicy(a.sponsor.policy),

		FQFontSize:           onOff(fqFont == fqDefaultFontSize, 0, fqFont),
		FQLineHeight:         onOff(fqLine == fqDefaultLineHeightPct, 0, fqLine),
		FQPageWidth:          onOff(fqWidth == fqDefaultPageWidth, 0, fqWidth),
		FQPaperTheme:         onOff(fqTheme == fqDefaultPaperTheme, "", fqTheme),
		FQPageMode:           onOff(fqMode == fqDefaultPageMode, "", fqMode),
		FQCacheLimitMB:       fqCachePtr,
		FQRecordHistory:      fqRecHist,
		FQSidecarURL:         strings.TrimSpace(a.fqSidecarURL),
		FQSidecarAllowRemote: a.fqSidecarAllowRemote,
		FQSidecarChapterPath: strings.TrimSpace(a.fqSidecarChapterPath),
		FQTTS:                a.exportFQTTSSettings(),
	}
}

type settingsWriter struct {
	mu          sync.Mutex
	writeMu     sync.Mutex
	pending     *settings
	path        string
	writtenPath string
	timer       *time.Timer
}

// saveSettings queues the latest changed settings at the end of a frame.
func (a *app) saveSettings() {
	if a.settingsFile == "" {
		return
	}
	w := &a.settingsSave
	s := a.current()
	if s.equal(a.saved) {
		w.mu.Lock()
		w.path = a.settingsFile
		needsPathSync := w.writtenPath != "" && w.writtenPath != a.settingsFile && w.pending == nil
		w.mu.Unlock()
		if !needsPathSync {
			return
		}
	}
	s.DanmakuBlock = slices.Clone(s.DanmakuBlock)
	s.KeyBindings = maps.Clone(s.KeyBindings)
	a.saved = s
	w.mu.Lock()
	defer w.mu.Unlock()
	w.path = a.settingsFile
	w.pending = &s
	if w.timer == nil {
		win := a.win
		var timer *time.Timer
		timer = time.AfterFunc(1500*time.Millisecond, func() {
			if err := w.write("", timer); err != nil && win != nil {
				win.Update(func() { a.toast = "设置没存上：" + err.Error() })
			}
		})
		w.timer = timer
	}
}

func (a *app) flushSettings() error {
	a.saveSettings()
	return a.settingsSave.write(a.settingsFile, nil)
}

func (w *settingsWriter) write(path string, timer *time.Timer) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	w.mu.Lock()
	if path == "" {
		path = w.path
	}
	if timer != nil && w.timer != timer || w.pending == nil || path == "" {
		w.mu.Unlock()
		return nil
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	s := w.pending
	w.pending = nil
	w.mu.Unlock()

	err := writeSettings(path, s)
	w.mu.Lock()
	if err != nil {
		if w.pending == nil {
			w.pending = s
		}
	} else {
		w.writtenPath = path
	}
	w.mu.Unlock()
	return err
}

func writeSettings(path string, s *settings) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// qualityChoices are the settings dialog's definitions, Douyin's pick first.
var qualityChoices = []string{"智能", "4K", "2K", "1080P", "720P", "540P"}

// settingsPage is a page of the settings, which the dialog's side lists.
type settingsPage int

const (
	settingsWatch settingsPage = iota
	settingsLook
	settingsChannels
	settingsKeys
	settingsGeneral
)

var settingsPageNames = [...]string{"观影", "外观与窗口", "频道与账号", "快捷键", "通用"}

var (
	iconSettingsWatch    = strokeIcon(`<polygon points="6 3 20 12 6 21 6 3"/>`)
	iconSettingsLook     = strokeIcon(`<rect x="3" y="4" width="18" height="14" rx="2"/><path d="M8 21h8"/><path d="M12 18v3"/>`)
	iconSettingsChannels = strokeIcon(`<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>`)
	iconSettingsKeys     = strokeIcon(`<rect x="2" y="5" width="20" height="14" rx="2"/><path d="M6 9h.01M10 9h.01M14 9h.01M18 9h.01M6 13h.01M18 13h.01M9 15h6"/>`)
	iconChevronUp        = strokeIcon(`<path d="m18 15-6-6-6 6"/>`)
)

var settingsPageIcons = [...]*ui.SVG{
	settingsWatch:    iconSettingsWatch,
	settingsLook:     iconSettingsLook,
	settingsChannels: iconSettingsChannels,
	settingsKeys:     iconSettingsKeys,
	settingsGeneral:  iconSettings,
}

// openSettings opens the settings on page p rather than the mode's own.
func (a *app) openSettings(p settingsPage) {
	a.settingsOpen, a.settingsWasOpen, a.settingsPage = true, true, p
}

// openAISubSettings opens 观影 with the AI 实时字幕接口 panel expanded.
func (a *app) openAISubSettings() {
	a.settingsAISubOpen = true
	a.openSettings(settingsWatch)
}

// openTVEngineSettings opens 频道与账号 with the 高级 · 红果签名与 MyTV 引擎 panel expanded.
func (a *app) openTVEngineSettings() {
	a.settingsChanAdvOpen = true
	a.openSettings(settingsChannels)
}

// settingsDialog is the settings, over the window while open: 5 pages listed
// down the side with icons and a quiet version footer, the chosen page beside
// them in grouped cards.
func (a *app) settingsDialog(c *ui.Context) {
	if a.settingsOpen && !a.settingsWasOpen {
		switch a.mode {
		case modeHongguo, modeTVBox, modeFanqie:
			a.settingsPage = settingsChannels
		default:
			a.settingsPage = settingsWatch
		}
	}
	// The signer's fields apply as they lose focus, the page or the dialog
	// closing with them.
	urlFocused, tokFocused := c.Focused(a.hgSignerURLBox), c.Focused(a.hgSignerTokenBox)
	if (a.hgSignerURLFocused && !urlFocused || a.hgSignerTokenFocused && !tokFocused) && a.hg != nil && a.hgConfig() != a.hg.cfg {
		a.reconfigureHG()
	}
	a.hgSignerURLFocused, a.hgSignerTokenFocused = urlFocused, tokFocused
	_, winH := c.Size()
	ui.DialogBase(c.Key("settings"), &a.settingsOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(740).Height(min(560, winH-48)).Radius(14).Clip().Background(pal.popover).
			Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).Label(tl("设置"))
		// Window theme leaves Background transparent for the native video hole;
		// restore an opaque background inside the dialog so ui.Select popups do
		// not render transparent over the rows behind them.
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).Grow(1).Background(ui.Transparent).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c.Key("settings-nav")).Width(188).Padding(20, 12, 14, 12).Gap(4).
					Background(onOff(pal.dark, pal.raised, pal.bg)).Role(ui.RoleTabList).Children(func() {
					ui.Text(c, tl("设置")).FontSize(16).FontWeight(700).TextColor(pal.strong).Padding(0, 10, 14, 10)
					for i, name := range settingsPageNames {
						p := settingsPage(i)
						on := p == a.settingsPage
						b := ui.ButtonBase(c.Key("settings-nav-"+name)).Role(ui.RoleTab).AccessSelected(on).Label(tl(name)).
							Row().Height(38).Padding(0, 10, 0, 0).Gap(10).Radius(8).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false)
						switch {
						case on:
							b.Background(pal.press)
						case b.Hovered() || b.FocusVisible():
							b.Background(pal.hover)
						}
						b.Children(func() {
							ui.Box(c).Width(3).Height(18).Radius(2).Background(onOff(on, pal.accent, ui.Transparent))
							ui.Icon(c, settingsPageIcons[p]).Size(15, 15).TextColor(onOff(on, pal.strong, pal.muted))
							ui.Text(c, tl(name)).FontSize(13.5).FontWeight(onOff(on, 600, 500)).TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
						})
						if b.Clicked() {
							a.settingsPage = p
							if p != settingsKeys {
								a.keyRec = nil
							}
						}
					}
					ui.Spacer(c)
					ui.Box(c).Height(1).Margin(8, 4, 8, 4).Background(pal.hairline)
					verTag := "开发版"
					if v := mygo.App.Version(); v != "" {
						verTag = "v" + v
					}
					vb := ui.ButtonBase(c.Key("settings-nav-version")).Row().Height(30).PaddingX(10).Gap(6).Radius(7).
						AlignItems(ui.Center).FocusRing(false).Label(tl("关于"))
					if vb.Hovered() || vb.FocusVisible() {
						vb.Background(pal.hover)
					}
					vb.Children(func() {
						ui.Text(c, "MyEnjoy").FontSize(12).TextColor(pal.muted).Grow(1)
						ui.Text(c, tl(verTag)).FontSize(12).TextColor(pal.muted).SingleLine()
					})
					if vb.Clicked() {
						a.settingsPage = settingsGeneral
						a.keyRec = nil
					}
				})
				ui.Box(c).Width(1).Background(pal.hairline)
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Height(54).AlignItems(ui.Center).Padding(0, 18, 0, 24).Gap(8).Children(func() {
						ui.Text(c, tl(settingsPageNames[a.settingsPage])).FontSize(15).FontWeight(700).TextColor(pal.strong).Grow(1)
						if a.settingsPage == settingsKeys {
							rst := ui.Button(c.Key("keys-reset"), tl("恢复默认"))
							if a.keyOverrides == nil {
								rst.Disabled(true)
							} else if rst.Clicked() {
								a.resetKeys()
							}
						}
						if iconButton(c.Key("close"), iconClose, 16, pal.muted, "关闭设置").Clicked() {
							a.settingsOpen = false
						}
					})
					ui.Box(c).Height(1).Background(pal.hairline)
					ui.Scroll(c.Key(fmt.Sprint("settings-page", a.settingsPage))).Grow(1).Padding(12, 24, 24, 24).Children(func() {
						a.settingsBody(c)
					})
				})
			})
		})
	})
	if a.settingsWasOpen && !a.settingsOpen {
		a.keyRec = nil
		a.hgSignerURLFocused, a.hgSignerTokenFocused = false, false
		if a.hg != nil && a.hgConfig() != a.hg.cfg {
			a.reconfigureHG()
		}
		if err := a.saveWebDAV(); err != nil {
			a.toast = err.Error()
		}
	}
	a.settingsWasOpen = a.settingsOpen
}

// settingsBody renders the chosen settings page in grouped cards.
func (a *app) settingsBody(c *ui.Context) {
	rows := 0 // in the card being built, each after the first under a hairline
	groupIdx := 0
	group := func(title string, body func()) {
		if title != "" {
			top := float32(18)
			if groupIdx == 0 {
				top = 4
			}
			ui.Text(c, tl(title)).FontSize(12).FontWeight(600).TextColor(pal.muted).Margin(top, 4, 8, 4)
		} else if groupIdx > 0 {
			ui.Box(c).Height(14)
		}
		groupIdx++
		ui.Column(c).Radius(12).Background(pal.hover).Border(1, pal.hairline).Clip().Children(func() {
			rows = 0
			body()
		})
	}
	row := func(label, note string, control func()) {
		if rows > 0 {
			ui.Box(c).Height(1).Margin(0, 16, 0, 16).Background(pal.hairline)
		}
		rows++
		ui.Row(c).Gap(16).AlignItems(ui.Center).MinHeight(52).Padding(11, 16, 11, 16).Children(func() {
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(label)).FontSize(13.5).FontWeight(500).TextColor(pal.text)
				if note != "" {
					ui.Text(c, tl(note)).FontSize(12).TextColor(pal.muted)
				}
			})
			if control != nil {
				control()
			}
		})
	}
	seg := func(key, label, cur string, opts []string, onPick func(string)) {
		ui.Row(c.Key(key)).Padding(3).Gap(2).Radius(9).AlignItems(ui.Center).
			Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.28), ui.RGBA(17, 20, 30, 0.06))).
			Border(1, pal.hairline).Label(tl(label)).Children(func() {
			for _, opt := range opts {
				on := opt == cur
				b := ui.ButtonBase(c.Key(key + ":" + opt)).Height(26).PaddingX(10).Radius(6).Center().FocusRing(false).
					AccessSelected(on).Label(tl(opt))
				switch {
				case on:
					b.Background(onOff(pal.dark, ui.Hex("#2c2e38"), ui.Hex("#ffffff")))
				case b.Hovered() || b.FocusVisible():
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(opt)).FontSize(12).FontWeight(onOff(on, 600, 500)).
						TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
				})
				if b.Clicked() && !on {
					onPick(opt)
				}
			}
		})
	}
	disclosure := func(key, title, note, pill string, pillOK bool, open *bool, body func()) {
		if rows > 0 {
			ui.Box(c).Height(1).Margin(0, 16, 0, 16).Background(pal.hairline)
		}
		rows++
		hdr := ui.ButtonBase(c.Key(key+"-toggle")).Row().Gap(12).AlignItems(ui.Center).
			MinHeight(50).Padding(10, 16, 10, 16).FocusRing(false).Label(tl(title))
		if hdr.Hovered() || hdr.FocusVisible() {
			hdr.Background(pal.hover)
		}
		hdr.Children(func() {
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(title)).FontSize(13.5).FontWeight(500).TextColor(pal.text)
				if note != "" {
					ui.Text(c, tl(note)).FontSize(12).TextColor(pal.muted)
				}
			})
			if pill != "" {
				bg := onOff(pillOK, tvOKColor.Alpha(0.14), pal.press)
				fg := onOff(pillOK, tvOKColor, pal.muted)
				ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(bg).Children(func() {
					ui.Text(c, tl(pill)).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
				})
			}
			ui.Icon(c, onOff(*open, iconChevronDown, iconNext)).Size(14, 14).TextColor(pal.muted)
		})
		if hdr.Clicked() {
			*open = !*open
		}
		if *open {
			ui.Box(c).Height(1).Background(pal.hairline)
			ui.Column(c.Key(key + "-body")).Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.16), ui.RGBA(17, 20, 30, 0.025))).Children(func() {
				saved := rows
				rows = 0
				body()
				rows = saved
			})
		}
	}
	field := func(key string, box *ui.Handle, text *string, placeholder, label string) {
		ui.Row(c.Key(key+"-wrap")).Width(220).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(*box), pal.focusBorder, pal.searchBorder)).Children(func() {
			in := ui.TextInputBase(c.Key(key), text).Bind(box).Grow(1).Placeholder(tl(placeholder)).FontSize(12.5).Label(tl(label))
			if in.Submitted() {
				a.reconfigureHG()
				a.toast = "已应用红果签名配置"
			}
		})
	}

	switch a.settingsPage {
	case settingsWatch:
		group("播放与过滤", func() {
			row("播完自动连播", "当前视频结束后自动切到下一个", func() {
				ui.Switch(c.Key("autoNext"), &a.autoNext).Label(tl("连播开关"))
			})
			row("跳过直播间", "推荐与关注流自动跳过直播，直播页不受影响", func() {
				on := a.skipLive
				if ui.Switch(c.Key("skipLive"), &on).Label(tl("跳过直播开关")).Changed() {
					a.setSkipLive(on)
				}
			})
			row("跳过广告带货", "推荐流自动跳过广告与带货推广", func() {
				on := a.skipAds
				if ui.Switch(c.Key("skipAds"), &on).Label(tl("跳过广告带货开关")).Changed() {
					a.setSkipAds(on)
				}
			})
			row("音量均衡", "自动平衡不同视频和直播间的响度差异", func() {
				on := a.loudnessNorm
				if ui.Switch(c.Key("loudnessNorm"), &on).Label(tl("音量均衡开关")).Changed() {
					a.setLoudnessNorm(on)
				}
			})
		})

		group("画面与交互", func() {
			row("沉浸播放", "鼠标静止 2.5 秒后自动隐藏控制栏与按钮", func() {
				on := !a.keepOverlay
				if ui.Switch(c.Key("immersive"), &on).Label(tl("沉浸播放开关")).Changed() {
					a.keepOverlay = !on
				}
			})
			row("互动面板位置", "评论区和直播互动展开的位置，下方支持拖动调高", func() {
				cur := onOff(a.commentsBelow, "下方", "右侧")
				seg("commentsBelow", "互动面板位置选择", cur, []string{"右侧", "下方"}, func(v string) {
					a.commentsBelow = v == "下方"
				})
			})
			row("调速步进", "按 [ / ] 快捷键增减倍速的幅度", func() {
				labels := make([]string, len(speedSteps))
				for i, step := range speedSteps {
					labels[i] = fmt.Sprintf("%gx", step)
				}
				cur := fmt.Sprintf("%gx", a.playSpeedStep())
				seg("speedStep", "调速步进选择", cur, labels, func(v string) {
					a.speedStep = speedSteps[slices.Index(labels, v)]
				})
			})
		})

		group("字幕与弹幕", func() {
			subOn := !a.subtitlesOff
			trOn := !a.subTranslateOff
			row("显示外语字幕", "TikTok 与 YouTube 自动加载多语言字幕", func() {
				if ui.Switch(c.Key("subtitles"), &subOn).Label(tl("显示字幕开关")).Changed() {
					a.subtitlesOff = !subOn
				}
			})
			row("外语字幕自动译为中文", "外语字幕自动翻译为中文显示", func() {
				if ui.Switch(c.Key("subTranslate"), &trOn).Label(tl("字幕自动译为中文开关")).Changed() {
					a.subTranslateOff = !trOn
				}
			})
			merge := !a.dmMergeOff
			row("合并重复弹幕", "刷屏内容折叠为单条，如「来了×12」", func() {
				if ui.Switch(c.Key("dmMerge"), &merge).Label(tl("合并重复弹幕开关")).Changed() {
					a.dmMergeOff = !merge
				}
			})
			if merge {
				row("合并计数样式", "彩色角标「来了×12」，或同色括号「来了(12)」", func() {
					seg("dmMergeText", "合并计数样式", onOff(a.dmMergeText, "同色括号", "彩色角标"), []string{"彩色角标", "同色括号"}, func(v string) {
						a.dmMergeText = v == "同色括号"
					})
				})
			}
			row("弹幕屏蔽词", "含以下词的弹幕不显示，仅保存在本机", func() {
				ui.Row(c.Key("dmBlock-wrap")).Width(210).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
					Background(pal.searchTint).Border(1, onOff(c.Focused(a.dmBlockBox), pal.focusBorder, pal.searchBorder)).Children(func() {
					in := ui.TextInputBase(c.Key("dmBlock"), &a.dmBlockText).Bind(&a.dmBlockBox).Grow(1).Placeholder(tl("输入词，回车添加")).FontSize(12.5).Label(tl("添加屏蔽词"))
					if in.Submitted() && strings.TrimSpace(a.dmBlockText) != "" {
						a.setDanmakuBlock(append(slices.Clone(a.dmBlock), a.dmBlockText))
						a.dmBlockText = ""
					}
				})
			})
			if len(a.dmBlock) > 0 {
				ui.Row(c.Key("dmBlock-list")).Wrap().Gap(6).Padding(0, 16, 12, 16).Children(func() {
					for i, w := range a.dmBlock {
						b := ui.ButtonBase(c.Key("dmBlock:"+w)).Row().Height(24).PaddingX(10).Gap(5).Radius(12).AlignItems(ui.Center).
							FocusRing(false).Label(tl("移除屏蔽词 "+w)).Border(1, pal.hairline)
						b.Background(onOff(b.Hovered() || b.FocusVisible(), pal.press, pal.pillBg))
						b.Children(func() {
							ui.Text(c, tl(w)).FontSize(12).TextColor(pal.text).SingleLine()
							ui.Icon(c, iconClose).Size(10, 10).TextColor(pal.muted)
						})
						if b.Clicked() {
							a.setDanmakuBlock(slices.Delete(slices.Clone(a.dmBlock), i, i+1))
						}
					}
				})
			}
			aiPill := onOff(a.aiSub.cfg.Ready(), "已配置", "未配置")
			disclosure("aisub", "AI 实时字幕接口", "自填 OpenAI 兼容语音识别与翻译接口", aiPill, a.aiSub.cfg.Ready(), &a.settingsAISubOpen, func() {
				a.aiSubRows(c, row)
			})
		})
		ui.Text(c, tl("倍速、清晰度、清屏与弹幕样式请在播放栏实时调整")).FontSize(12).TextColor(pal.muted).Margin(10, 4, 0, 4)

	case settingsLook:
		group("界面外观", func() {
			row("主题模式", "切换界面的明暗外观", func() {
				cur := "跟随系统"
				switch a.orbit.theme {
				case "dark":
					cur = "深色"
				case "light":
					cur = "浅色"
				}
				seg("appTheme", "主题模式选择", cur, []string{"跟随系统", "深色", "浅色"}, func(v string) {
					switch v {
					case "深色":
						a.orbit.theme = "dark"
					case "浅色":
						a.orbit.theme = "light"
					default:
						a.orbit.theme = ""
					}
					a.applyThemeSource()
				})
			})
			row("界面语言 · Language", "界面菜单与提示文字语言", func() {
				langSegmented(c)
			})
			row("界面缩放", "文字与按钮整体缩放，也可按 "+zoomKeyName, func() {
				labels := make([]string, len(uiScales))
				cur := ""
				for i, s := range uiScales {
					labels[i] = fmt.Sprintf("%d%%", int(math.Round(float64(s)*100)))
					if s == a.zoomScale() {
						cur = labels[i]
					}
				}
				seg("uiScale", "界面大小选择", cur, labels, func(v string) {
					a.uiScale = uiScales[slices.Index(labels, v)]
				})
			})
			row("侧栏显示文字", "左侧栏图标下方常驻名称，宽度不变", func() {
				ui.Switch(c.Key("dockLabels"), &a.dockLabels).Label(tl("侧栏显示文字开关"))
			})
			row("播放时隐藏侧栏", "播放视频时左侧栏收起，画面用满宽度；鼠标移到窗口左边缘时滑出", func() {
				ui.Switch(c.Key("dockAway"), &a.dockAwayWhilePlaying).Label(tl("播放时隐藏侧栏开关"))
			})
		})

		group("窗口行为", func() {
			row("切走窗口时", "切换到其他程序时的播放行为（小窗仅抖音、TikTok、红果与 B 站支持）", func() {
				labels, cur := make([]string, len(blurActions)), ""
				for i, b := range blurActions {
					labels[i] = b.label
					if b.value == a.blurAction {
						cur = b.label
					}
				}
				seg("blurAction", "切走窗口时选择", cur, labels, func(v string) {
					a.blurAction, a.blurResume, a.blurPip = blurActions[slices.Index(labels, v)].value, nil, false
				})
			})
			row("关闭窗口时缩到托盘", "保留托盘图标，点图标回到窗口，右键托盘退出", func() {
				ui.Switch(c.Key("closeToTray"), &a.closeToTray).Label(tl("关闭窗口时缩到托盘"))
			})
			row("最小化窗口时缩到托盘", "最小化时也收进托盘；在托盘里不再按「切走窗口时」处理", func() {
				ui.Switch(c.Key("minimizeToTray"), &a.minimizeToTray).Label(tl("最小化窗口时缩到托盘"))
			})
			row("缩到托盘时继续播放", "关闭或最小化到托盘后不暂停，适合听音乐", func() {
				ui.Switch(c.Key("trayKeepsPlaying"), &a.trayKeepsPlaying).Label(tl("缩到托盘时继续播放"))
			})
			row("小窗方向", "自动跟随视频横竖；固定后换视频不再翻转窗口，画面加黑边完整显示，小窗底栏也能切换", func() {
				labels, cur := make([]string, len(pipShapes)), ""
				for i, p := range pipShapes {
					labels[i] = p.label
					if p.value == a.pipShape {
						cur = p.label
					}
				}
				seg("pipShape", "小窗方向选择", cur, labels, func(v string) {
					a.setPipShape(pipShapes[slices.Index(labels, v)].value)
				})
			})
			row("透明度", "窗口置顶和小窗时生效，也可按 "+seeThroughKeyName+" 或右键置顶按钮", func() {
				tenths := math.Round(a.seeThrough * 10) // whole steps: a step of 0.1 snaps 0.7 down to 0.6
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					if ui.Slider(c.Key("seeThrough"), &tenths, 0, maxSeeThrough*10).Step(1).Width(150).Label(tl("窗口透明度")).Changed() {
						a.setSeeThrough(tenths / 10)
					}
					ui.Text(c, fmt.Sprintf("%d%%", int(math.Round(a.seeThrough*100)))).FontSize(13).TextColor(pal.muted).Width(36)
				})
			})
		})

	case settingsChannels:
		group("平台账号", func() {
			a.allAccountsRows(c, row)
		})
		a.modeSettings(c, group, row, seg)
		group("各频道专属选项", func() {
			a.tvChannelRows(c, row)
			nextSeason := !a.hgNextSeasonOff
			row("红果短剧自动连播下一季", "多季短剧播完末集后自动续播下一季第 1 集", func() {
				if ui.Switch(c.Key("hgNextSeason"), &nextSeason).Label(tl("自动连播下一季开关")).Changed() {
					a.hgNextSeasonOff = !nextSeason
				}
			})
			for i, what := range [2]struct{ key, title, note string }{
				{"biliRightClick", "B 站画面右键单击", "在 B 站视频画面上按一下鼠标右键"},
				{"biliRightDouble", "B 站画面右键双击", "设了双击时，单击会稍等片刻确认不是双击"},
			} {
				row(what.title, what.note, func() {
					labels, cur := make([]string, len(biliRightActions)), ""
					for j, r := range biliRightActions {
						labels[j] = r.label
						if r.value == a.biliRight[i] {
							cur = r.label
						}
					}
					seg(what.key, what.title, cur, labels, func(v string) {
						a.biliRight[i] = biliRightActions[slices.Index(labels, v)].value
					})
				})
			}
			sponsorPill := onOff(a.sponsor.ready(), "已开启", "未开启")
			disclosure("sponsor", "B 站空降助手", "按社区标注跳过广告、片头片尾，兼容 SponsorBlock 协议", sponsorPill, a.sponsor.ready(), &a.settingsSponsorOpen, func() {
				a.sponsorRows(c, row, seg)
			})
			row("YouTube 默认画质", "每条视频从该档起播，无该档时取不超过它的最高画质", func() {
				labels := make([]string, len(ytQualities))
				label := ""
				for i, h := range ytQualities {
					labels[i] = yt.QualityLabel(h, 0)
					if h == a.ytQuality {
						label = labels[i]
					}
				}
				if trSelect(c.Key("ytQuality"), &label, labels).Width(116).Label(tl("YouTube 固定画质")).Changed() {
					a.ytSetQuality(ytQualities[slices.Index(labels, label)])
				}
			})
			row("YouTube 默认剧场模式", "打开视频自动铺满窗口并收起侧栏", func() {
				ui.Switch(c.Key("ytTheater"), &a.ytTheater).Label(tl("默认剧场模式开关"))
			})
			for _, dir := range a.lv.store.Folders {
				row(dir, "本地视频目录", func() {
					if ui.Button(c.Key("local-remove:"+dir), tl("移除")).Clicked() {
						a.removeLocalFolder(dir)
					}
				})
			}
			row("本地视频文件夹", "抖音左侧栏「本地」读取的视频目录（含子文件夹）", func() {
				if ui.Button(c.Key("local-settings-add"), tl("选择…")).Disabled(a.lv.picking).Clicked() {
					a.pickLocalFolders()
				}
			})
			disclosure("channel-adv", onOff(a.fourPlatformsOnly, "高级 · 红果设置", "高级 · 红果签名与 MyTV 引擎"), onOff(a.fourPlatformsOnly, "直连开关、自定义签名与匿名设备重置", "直连开关、自定义签名、匿名设备重置、TMDB 密钥与安卓源引擎"), "", false, &a.settingsChanAdvOpen, func() {
				row("红果绕过系统代理", "红果接口与视频直连", func() {
					if ui.Switch(c.Key("hgDirect"), &a.hgDirect).Label(tl("红果直连开关")).Changed() {
						a.reconfigureHG()
					}
				})
				row("红果匿名设备", "拉取异常时可重置匿名设备标识", func() {
					b := ui.Button(c.Key("hg-reset-device"), tl(onOff(a.hgResetBusy, "重置中…", "重置")))
					if a.hgResetBusy {
						b.Disabled(true)
					} else if b.Clicked() {
						a.resetHGDevice()
					}
				})
				row("红果签名服务地址", "留空使用内置签名", func() {
					field("hgSignerURL", &a.hgSignerURLBox, &a.hgSignerURL, "https://...", "红果签名服务地址")
				})
				row("红果签名 Token", "可选", func() {
					field("hgSignerToken", &a.hgSignerTokenBox, &a.hgSignerToken, "Token", "红果签名服务 Token")
				})
				if !a.fourPlatformsOnly {
					a.tvAdvancedSettings(c, &rows)
				}
			})
		})
		if !a.fourPlatformsOnly {
			a.fqSettingsSection(c, group, row, seg, disclosure)
		}

	case settingsKeys:
		ui.Row(c.Key("keys-search-wrap")).Height(34).PaddingX(12).Gap(8).Radius(9).Margin(0, 0, 12, 0).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(a.settingsKeyBox), pal.focusBorder, pal.searchBorder)).Children(func() {
			ui.TextInputBase(c.Key("keys-search"), &a.settingsKeyQuery).Bind(&a.settingsKeyBox).Grow(1).
				Placeholder(tl("搜索快捷键，如「老板键」「清屏」「点赞」")).FontSize(12.5).Label(tl("搜索快捷键"))
			if a.settingsKeyQuery != "" {
				if iconButton(c.Key("keys-search-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
					a.settingsKeyQuery = ""
				}
			}
		})
		pill := func(e ui.Element, name string, color ui.Color) {
			e.Height(26).PaddingX(10).Radius(6).AlignItems(ui.Center).Background(pal.raised).Border(1, color).Children(func() {
				ui.Text(c, tl(name)).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
			})
		}
		q := strings.ToLower(strings.TrimSpace(a.settingsKeyQuery))
		matches := func(parts ...string) bool {
			if q == "" {
				return true
			}
			for _, p := range parts {
				if p == "" {
					continue
				}
				if strings.Contains(strings.ToLower(p), q) || strings.Contains(strings.ToLower(tl(p)), q) {
					return true
				}
			}
			return false
		}
		matchedAny := false
		for _, g := range keyGroups {
			if a.fourPlatformsOnly {
				switch g.title {
				case "番茄小说阅读", "聚合直播":
					continue
				case "抖音 / TikTok":
					g.title = "抖音"
				case "窗口":
					g.fixed = append([]fixedKey(nil), g.fixed...)
					g.fixed[0] = fixedKey{onOff(runtime.GOOS == "darwin", "⌘1 / ⌘2 / ⌘3 / ⌘4", "Ctrl + 1 / 2 / 3 / 4"), "切换抖音 / 哔哩哔哩 / 红果 / 小红书"}
				}
			}
			var fixed []fixedKey
			for _, k := range g.fixed {
				if matches(g.title, k.what, k.name) {
					fixed = append(fixed, k)
				}
			}
			var acts []keyActionID
			for _, id := range g.acts {
				act := keyActions[id]
				desc := ""
				if id == actBoss {
					desc = onOff(a.bossErr != "", a.bossErr, "暂停并藏起窗口，再按一次回来；在别的程序里也能按")
				}
				if id == actStealth {
					desc = onOff(a.stealth.keyErr != "", a.stealth.keyErr, stealthKeyNote)
				}
				if matches(g.title, act.what, desc, a.bound(id).name) {
					acts = append(acts, id)
				}
			}
			if len(fixed) == 0 && len(acts) == 0 {
				continue
			}
			matchedAny = true
			group(g.title, func() {
				for _, k := range fixed {
					row(k.what, "", func() { pill(ui.Row(c), k.name, pal.hairline) })
				}
				for _, id := range acts {
					act := keyActions[id]
					r := a.keyRec
					if r == nil || r.id != id {
						desc := ""
						if id == actBoss {
							desc = onOff(a.bossErr != "", a.bossErr, "暂停并藏起窗口，再按一次回来；在别的程序里也能按")
						}
						if id == actStealth {
							desc = onOff(a.stealth.keyErr != "", a.stealth.keyErr, stealthKeyNote)
						}
						row(act.what, desc, func() {
							b := ui.ButtonBase(c.Key("key-" + act.id)).FocusRing(false).Label(tl("修改" + act.what + "的快捷键"))
							pill(b, a.bound(id).name, onOff(b.Hovered(), pal.accent, pal.hairline))
							if b.Clicked() {
								a.keyRec = &keyRecording{id: id, focus: true, other: actNone}
							}
						})
						continue
					}
					row(act.what, r.note, func() {
						// It holds the focus, so that Escape comes to it before 设置,
						// which would close.
						rec := ui.Row(c.Key("key-rec")).Gap(8).Focusable().FocusRing(false).Label(tl("录制" + act.what + "的快捷键")).ObserveInput(a.recordKey)
						rec.OnShortcut(0, ui.KeyEscape, func() { a.keyRec = nil })
						if r.focus {
							rec.Focus()
							r.focus = false
						} else if rec.FocusLeft() {
							a.keyRec = nil
						}
						if r.other == actNone {
							pill(rec, "按下新的快捷键或鼠标侧键，Esc 取消，⌫ 清除", pal.accent)
							return
						}
						rec.Children(func() {
							if ui.Button(c.Key("key-swap"), tl("交换")).Clicked() {
								a.bindKey(id, r.combo)
								a.keyRec = nil
							}
							if ui.Button(c.Key("key-cancel"), tl("取消")).Clicked() {
								a.keyRec = nil
							}
						})
					})
				}
			})
		}
		if !matchedAny {
			ui.Text(c, tl("没有匹配的快捷键")).FontSize(13).TextColor(pal.muted).Padding(24, 0, 24, 0)
		}

	case settingsGeneral:
		group("网络与外部设备", func() {
			if a.fourPlatformsOnly {
				a.downloadDirRow(c, row)
				a.extPlayerRow(c, row)
				return
			}
			row("海外网络代理", "TikTok 与 YouTube 共用，留空自动检测系统代理，支持 http:// 与 socks5://", func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("proxyUrl"), &a.proxyDraft).Width(172).Height(28).
						Placeholder(tl("自动（系统代理）")).Label(tl("海外网络代理"))
					if ui.Button(c.Key("proxyApply"), tl("应用")).Clicked() {
						if err := a.applyProxySetting(a.proxyDraft); err != nil {
							a.toast = err.Error()
						} else if a.proxyURL == "" {
							a.toast = "海外代理改回自动检测系统代理"
						} else {
							a.toast = "海外代理已生效：" + a.proxyURL
						}
					}
				})
			})
			a.downloadDirRow(c, row)
			a.extPlayerRow(c, row)
			disclosure("ext-adv", "外部播放器高级选项（4K 超分 / 插帧）", "MyTV 默认外部打开、mpv 启动参数预设", "", false, &a.settingsExtAdvOpen, func() {
				a.extPlayerAdvRows(c, row)
			})
			compPill := onOff(a.comp.on, "运行中", "未开启")
			disclosure("companion", "客厅电视伴侣", "局域网同步订阅、登录与观看记录至电视版", compPill, a.comp.on, &a.settingsCompOpen, func() {
				a.companionRows(c, row)
			})
		})

		group("备份与同步", func() {
			a.backupInlineRows(c, row, disclosure)
		})

		group("关于", func() {
			a.aboutRows(c, row)
		})
	}
}

// allAccountsRows lists platform accounts in one place under 频道与账号.
func (a *app) allAccountsRows(c *ui.Context, row func(string, string, func())) {
	if a.c != nil {
		if !a.isTikTok() {
			who := "没登录"
			if a.signedIn {
				who = a.me.Name
			}
			row("抖音账号", who, func() {
				if !a.signedIn {
					if ui.Button(c.Key("login"), tl("扫码登录")).Clicked() {
						a.settingsOpen = false
						a.openLogin()
					}
				} else if ui.Button(c.Key("logout"), tl("退出登录")).Clicked() {
					a.settingsOpen = false
					a.logout()
				}
			})
		} else {
			who := "没登录"
			if a.signedIn {
				who = a.me.Name
			}
			row("TikTok 账号", who, func() {
				if !a.signedIn {
					if ui.Button(c.Key("login"), tl("登录 TikTok")).Clicked() {
						a.settingsOpen = false
						a.openTikTokLogin()
					}
				} else if ui.Button(c.Key("logout"), tl("退出登录")).Clicked() {
					a.settingsOpen = false
					if a.tt != nil {
						_ = a.tt.Logout()
						clearTikTokWebCookies()
						a.signedIn = false
						a.me = dy.User{}
						a.mine = nil
						a.mineTab = ""
						a.ttFollows, a.ttFollowMsg = nil, ""
						a.ttWeb.destroy()
						a.toast = "已退出 TikTok"
					}
				}
			})
		}
	}
	regionChoice := a.ttRegion
	if a.fourPlatformsOnly {
		a.hgAccountSettingsRow(c, row)
		return
	}
	if regionChoice == "" {
		regionChoice = "US"
	}
	regionChoices := []string{"US", "JP", "GB", "SG", "KR", "TW"}
	row("TikTok 区域", "设置请求语言与地区提示", func() {
		if trSelect(c.Key("ttRegion"), &regionChoice, regionChoices).Width(92).Label(tl("TikTok 区域选择")).Changed() {
			a.applyTikTokRegion(regionChoice)
			if a.isTikTok() && a.ttFeed != nil {
				a.refresh(a.ttFeed)
			}
		}
	})

	// YouTube account
	ytWho := "没登录"
	ytSignedIn := false
	if a.yt != nil && a.yt.signedIn {
		ytSignedIn = true
		ytWho = ytFirstNonEmpty(a.yt.account.Name, a.yt.account.Handle, "已登录")
	}
	row("YouTube 账号", ytWho, func() {
		if !ytSignedIn {
			if ui.Button(c.Key("yt-settings-login"), tl("登录 YouTube")).Clicked() {
				a.settingsOpen = false
				a.ensureYT()
				a.ytOpenLogin()
			}
		} else if ui.Button(c.Key("yt-settings-logout"), tl("退出登录")).Clicked() {
			a.settingsOpen = false
			a.ytLogout()
		}
	})

	// Hongguo account
	a.hgAccountSettingsRow(c, row)

	// Renren account
	rrWho := "没登录"
	rrSignedIn := false
	if a.rr != nil && a.rr.signedIn {
		rrSignedIn = true
		rrWho = rrFirstNonEmpty(a.rr.account.Nickname, "已登录")
		if a.rr.account.IsVIP {
			rrWho += " · VIP"
		}
	}
	row("人人视频账号", rrWho, func() {
		if !rrSignedIn {
			if ui.Button(c.Key("rr-settings-login"), tl("登录人人视频")).Clicked() {
				a.settingsOpen = false
				a.ensureRR()
				a.rrOpenLogin()
			}
		} else if ui.Button(c.Key("rr-settings-logout"), tl("退出登录")).Clicked() {
			a.settingsOpen = false
			a.rrLogout()
		}
	})
}

// aboutRows shows the local build version and diagnostics without update checks.
func (a *app) aboutRows(c *ui.Context, row func(string, string, func())) {
	version := "开发版"
	if v := mygo.App.Version(); v != "" {
		version = "版本 " + v
	}
	row(version, "本项目由 margbug01 原创开发", nil)
	row("诊断信息", "反馈问题时附上：版本、系统、显卡、最近的日志和闪退记录", func() {
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c.Key("diag-folder"), tl("打开文件夹")).Clicked() {
				if err := mygo.Shell.OpenPath(logDir()); err != nil {
					a.toast = "打不开日志文件夹：" + err.Error()
				}
			}
			if ui.Button(c.Key("diag-copy"), tl("复制")).Clicked() {
				a.copyDiagnostics()
			}
		})
	})
}

// modeSpeeds is each mode's speed as the settings keep it: nil while every
// mode plays at 1x.
func (a *app) modeSpeeds() map[string]float64 {
	var out map[string]float64
	for i := range modeCount {
		if sp := a.speedOf(appMode(i)); sp != 1 {
			if out == nil {
				out = map[string]float64{}
			}
			out[appMode(i).String()] = sp
		}
	}
	return out
}
