package app

import (
	"cmp"
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
	"douyin/internal/yt"
)

// appMode selects which top-level product surface is active in the window.
type appMode uint8

// modeTikTok shows TikTok on MyEnjoy's short-video surface: the same pages
// and player, with TikTok's state swapped in (swapVideoState).
const (
	modeDouyin appMode = iota
	modeHongguo
	modeTikTok
	modeBili
	modeYouTube
	modeRenren
	modeTVBox
	modeFanqie
	modeLive
	modeXiaohongshu
	modeCustomWeb
	modeZhihu
)

func (m appMode) String() string {
	switch m {
	case modeHongguo:
		return "hongguo"
	case modeTikTok:
		return "tiktok"
	case modeBili:
		return "bilibili"
	case modeYouTube:
		return "youtube"
	case modeRenren:
		return "renren"
	case modeTVBox:
		return "tvbox"
	case modeFanqie:
		return "fanqie"
	case modeLive:
		return "live"
	case modeZhihu:
		return "zhihu"
	case modeCustomWeb:
		return "custom-web"
	case modeXiaohongshu:
		return "xiaohongshu"
	}
	return "douyin"
}

func parseAppMode(s string) appMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "hongguo":
		return modeHongguo
	case "tiktok":
		return modeTikTok
	case "bilibili", "bili":
		return modeBili
	case "youtube", "yt":
		return modeYouTube
	case "renren", "rrtv", "rrsp":
		return modeRenren
	case "tvbox", "tv", "mytv":
		return modeTVBox
	case "fanqie", "fq", "novel", "myfanqie":
		return modeFanqie
	case "live", "mylive", "livehub":
		return modeLive
	case "zhihu":
		return modeZhihu
	case "custom-web":
		return modeCustomWeb
	case "xiaohongshu", "xhs", "rednote":
		return modeXiaohongshu
	}
	return modeDouyin
}

// isShortVideo reports whether the shared Douyin/TikTok short-video surface
// owns the active window state.
func (a *app) isShortVideo() bool {
	return a.mode == modeDouyin || a.mode == modeTikTok
}

func (a *app) windowTitle() string { return modeTitle(a.mode) }

func (a *app) brandLogo() *ui.Bitmap { return modeLogo(a.mode) }

// modeTitle is m's name, as the window's title and the brand say it.
func modeTitle(m appMode) string {
	switch m {
	case modeHongguo:
		return "红果"
	case modeTikTok:
		return "MyTikTok"
	case modeBili:
		return "哔哩哔哩"
	case modeYouTube:
		return "MyYouTube"
	case modeRenren:
		return "MyRenren"
	case modeTVBox:
		return "MyTV"
	case modeFanqie:
		return "MyFanqie"
	case modeLive:
		return "MyLive"
	case modeZhihu:
		return "知乎"
	case modeCustomWeb:
		return customPlatform.config.Name
	case modeXiaohongshu:
		return "小红书"
	}
	return "抖音"
}

func modeLogo(m appMode) *ui.Bitmap {
	switch m {
	case modeHongguo:
		return hongguoOfficialLogo
	case modeTikTok:
		return tiktokLogo
	case modeBili:
		return platBiliLogo
	case modeYouTube:
		return youtubeLogo
	case modeRenren:
		return renrenLogo
	case modeTVBox:
		return tvboxLogo
	case modeFanqie:
		return fanqieLogo
	case modeLive:
		return liveLogo
	case modeZhihu:
		return zhihuLogo
	case modeCustomWeb:
		return customPlatform.logo
	case modeXiaohongshu:
		return xiaohongshuLogo
	}
	return platDouyinLogo
}

// hgDir returns the persistent directory for Hongguo profile and history files,
// or "" when running without a settings file (such as in tests).
func (a *app) hgDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Dir(a.settingsFile)
}

func (a *app) hgConfig() hg.Config {
	return hg.Config{
		ProfileDir:  a.hgDir(),
		SignerURL:   strings.TrimSpace(a.hgSignerURL),
		SignerToken: strings.TrimSpace(a.hgSignerToken),
		Direct:      a.hgDirect,
	}
}

// ensureHG lazily creates the MyHongguo service and its stores on first entry
// into MyHongguo mode, or for a timed check of reservations still to come
// (hgReleaseTick). Staying in MyEnjoy mode without them never calls this.
func (a *app) ensureHG() *hgApp {
	if a.hg != nil {
		return a.hg
	}
	cfg := a.hgConfig()
	h := newHGApp(cfg)
	if a.fourPlatformsOnly {
		h.root = hgRootDiscover
	}
	newSvc := a.newHGService
	if newSvc == nil {
		newSvc = func(c hg.Config) (hg.Service, error) {
			return hg.New(c)
		}
	}
	svc, err := newSvc(cfg)
	if err != nil {
		h.err = err.Error()
	} else {
		h.svc = svc
		h.initImages(a)
	}
	histPath := ""
	if dir := a.hgDir(); dir != "" {
		histPath = filepath.Join(dir, "hongguo-history.json")
	}
	hist, herr := hg.NewHistoryStore(histPath)
	if herr != nil {
		if h.err == "" {
			h.err = herr.Error()
		}
		hist, _ = hg.NewHistoryStore("")
	}
	h.hist = hist
	resPath := ""
	if dir := a.hgDir(); dir != "" {
		resPath = filepath.Join(dir, hgReservationsFile)
	}
	res, rerr := hg.NewReservationStore(resPath)
	if rerr != nil {
		if h.err == "" {
			h.err = rerr.Error()
		}
		res, _ = hg.NewReservationStore("")
	}
	h.res = res
	for _, ch := range hgDiscoverChannels {
		a.loadHGDiscoverCache(h, ch)
	}
	a.hgPrefetchOrbitCovers(h)
	a.hgPrefetchDiscoverCovers(h, hgDiscoverChannels[0])
	a.hg = h
	return h
}

// reconfigureHG applies updated Hongguo settings when the service is already
// initialized, leaving pure Douyin sessions untouched.
func (a *app) reconfigureHG() {
	if a.hg == nil {
		return
	}
	cfg := a.hgConfig()
	if a.hg.svc != nil {
		if err := a.hg.svc.Reconfigure(cfg); err != nil {
			a.hg.err = err.Error()
			a.toast = "红果配置应用失败：" + err.Error()
			return
		}
		a.hg.cfg = cfg
		a.hg.err = ""
		if api := a.hg.auth.api; api != nil {
			api.Reconfigure(cfg)
		}
		a.hg.initImages(a)
		a.hgRetryIfErrored()
		return
	}
	newSvc := a.newHGService
	if newSvc == nil {
		newSvc = func(c hg.Config) (hg.Service, error) {
			return hg.New(c)
		}
	}
	svc, err := newSvc(cfg)
	if err != nil {
		a.hg.err = err.Error()
		a.toast = "红果配置应用失败：" + err.Error()
		return
	}
	a.hg.svc, a.hg.cfg, a.hg.err = svc, cfg, ""
	a.hg.initImages(a)
	a.hgRetryIfErrored()
}

// resetHGDevice resets the anonymous Hongguo device identity asynchronously.
func (a *app) resetHGDevice() {
	if a.hgResetBusy {
		return
	}
	h := a.ensureHG()
	if h.svc == nil {
		a.toast = "红果服务未就绪：" + h.err
		return
	}
	a.hgResetBusy = true
	svc := h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := svc.ResetDevice(ctx)
		cancel()
		a.post(func() {
			a.hgResetBusy = false
			if err != nil {
				a.toast = "重置匿名设备失败：" + err.Error()
				return
			}
			a.toast = "已重置红果匿名设备"
			a.hgRetryIfErrored()
		})
	}()
}

// hgSuspend checkpoints active Hongguo episode progress and releases media
// playback when leaving MyHongguo mode, while keeping hgPagePlayer on the stack
// so returning to MyHongguo resumes at the saved position.
func (a *app) hgSuspend() {
	if a.hg != nil {
		a.hgCloseAuthDialogs()
		a.hg.closeStackPrefetch()
		if a.hg.player != nil {
			hp := a.hg.player
			a.hgCheckpoint(true)
			hp.releasePlayer()
			hp.closePrefetch()
		}
		a.hg.img.clear()
	}
	a.dropPicture(modeHongguo)
}

// hgClose cleans up Hongguo resources on window close.
func (a *app) hgClose() {
	a.hgSuspend()
	if a.hg != nil {
		a.hg.discardStack()
		if a.hg.hist != nil {
			_ = a.hg.hist.Flush()
		}
	}
	a.hg = nil
}

func (a *app) biliDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Dir(a.settingsFile)
}

func (a *app) biliConfig() bili.Config {
	return bili.Config{
		ProfileDir: a.biliDir(),
		Direct:     true,
		// mygo draws Windows video into 8-bit BGRA (mf_windows.go), so an HDR
		// tier only tone-maps to a darker SDR picture than 4K; the web player
		// hides it on SDR screens too.
		SDROnly: runtime.GOOS == "windows",
	}
}

// ensureBili lazily creates the MyBili state and pure-Go Bilibili client on
// first entry into MyBili mode.
func (a *app) ensureBili() *biliApp {
	if a.bili != nil {
		return a.bili
	}
	cfg := a.biliConfig()
	b := newBiliApp(cfg)
	newSvc := a.newBiliService
	if newSvc == nil {
		newSvc = func(c bili.Config) bili.Service {
			return bili.New(c)
		}
	}
	b.svc = newSvc(cfg)
	b.initImages(a)
	a.bili = b
	return b
}

// biliSuspend releases active Bilibili media playback when leaving MyBili mode,
// keeping the player page on the stack so returning resumes cleanly.
func (a *app) biliSuspend() {
	if a.bili != nil {
		a.biliCloseLogin()
		a.bili.accountOpen = false
		if a.bili.player != nil {
			bp := a.bili.player
			if bp.pl.vp != nil && !bp.finished {
				bp.resume = bp.currentPos()
				a.biliReportProgress(bp, bp.resume, true)
			}
			bp.releasePlayer()
		}
		if a.bili.live != nil {
			a.bili.live.closeAll()
		}
		a.bili.img.clear()
	}
	a.dropPicture(modeBili)
}

// biliClose cleans up Bilibili resources on window close.
func (a *app) biliClose() {
	a.biliSuspend()
	a.bili = nil
}

func (a *app) ytDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Dir(a.settingsFile)
}

func (a *app) ytConfig() yt.Config {
	return yt.Config{
		ProfileDir: a.ytDir(),
		ProxyURL:   strings.TrimSpace(a.proxyURL),
		AllowAV1:   ytSupportsAV1Hardware(),
		PreferH264: !ytSupportsAV1Hardware(),
		WebCookies: ytWebSignIn,
	}
}

// ensureYT lazily creates the MyYouTube state and pure-Go YouTube client on
// first entry into MyYouTube mode.
func (a *app) ensureYT() *ytApp {
	if a.yt != nil {
		return a.yt
	}
	cfg := a.ytConfig()
	y := newYTApp(cfg)
	newSvc := a.newYTService
	if newSvc == nil {
		newSvc = func(c yt.Config) yt.Service {
			return yt.New(c)
		}
	}
	y.svc = newSvc(cfg)
	a.ytWeb.a = a
	a.ytWeb.seedSigning(y.svc)
	y.initImages(a)
	y.loadDownloads()
	a.yt = y
	return y
}

// ytSuspend releases active YouTube media playback when leaving MyYouTube mode,
// keeping the player page on the stack so returning resumes cleanly.
func (a *app) ytSuspend() {
	if a.yt != nil {
		a.yt.prefetch.close()
		a.ytCloseLogin()
		a.ytCloseVerify()
		a.yt.accountOpen = false
		a.yt.downloadsOpen, a.yt.downloadOptionsOpen = false, false
		a.yt.downloadOptions = nil
		a.ytCheckpoint()
		if a.yt.player != nil {
			yp := a.yt.player
			if yp.pl.vp != nil && !yp.finished {
				yp.resume = yp.at()
			}
			yp.releasePlayer()
		}
		a.yt.img.clear()
	}
	a.dropPicture(modeYouTube)
}

// ytClose cleans up YouTube resources on window close.
func (a *app) ytClose() {
	a.ytSuspend()
	if a.yt != nil {
		for _, job := range a.yt.downloads {
			if job.cancel != nil {
				job.cancel()
			}
		}
	}
	a.yt = nil
}

func (a *app) rrDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Dir(a.settingsFile)
}

func (a *app) rrConfig() rr.Config {
	return rr.Config{
		ProfileDir:   a.rrDir(),
		Direct:       true,
		AllowHEVC:    false,
		PreferAliCDN: true,
	}
}

// ensureRR lazily creates the MyRenren state and pure-Go Renren Video client on
// first entry into MyRenren mode.
func (a *app) ensureRR() *rrApp {
	if a.rr != nil {
		return a.rr
	}
	cfg := a.rrConfig()
	r := newRRApp(cfg)
	newSvc := a.newRRService
	if newSvc == nil {
		newSvc = func(c rr.Config) rr.Service {
			return rr.New(c)
		}
	}
	r.svc = newSvc(cfg)
	r.initImages(a)
	a.rr = r
	return r
}

// rrSuspend checkpoints active Renren Video episode progress and releases media
// playback when leaving MyRenren mode, keeping the player page on the stack so
// returning resumes cleanly.
func (a *app) rrSuspend() {
	if a.rr != nil {
		a.rrCloseLogin()
		a.rr.accountOpen = false
		a.rrCheckpoint(true)
		if a.rr.player != nil {
			rp := a.rr.player
			if rp.pl.vp != nil && !rp.finished {
				rp.resume = rp.currentPos()
			}
			rp.releasePlayer()
		}
		a.rr.img.clear()
	}
	a.dropPicture(modeRenren)
}

// rrClose cleans up Renren Video resources on window close.
func (a *app) rrClose() {
	a.rrSuspend()
	a.rr = nil
}

func (a *app) tvDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.settingsFile), "tvbox")
}

func (a *app) tvConfig() tvbox.Config {
	return tvbox.Config{
		ProfileDir: a.tvDir(),
		ProxyURL:   strings.TrimSpace(a.proxyURL),
	}
}

// ensureTV lazily creates the MyTV state, pure-Go TVBox client and local
// subscription/history store on first entry into MyTV mode.
func (a *app) ensureTV() *tvApp {
	if a.tv != nil {
		return a.tv
	}
	cfg := a.tvConfig()
	newSvc := a.newTVService
	if newSvc == nil {
		newSvc = func(c tvbox.Config) tvbox.Service { return tvbox.New(c) }
	}
	t := newTVApp(cfg, newSvc(cfg), tvbox.NewStore(cfg.ProfileDir))
	t.initImages(a)
	a.tv = t
	return t
}

// tvSuspend checkpoints VOD progress and releases media playback when leaving
// MyTV mode, keeping the player page on the stack so returning resumes.
func (a *app) tvSuspend() {
	if a.tv != nil {
		a.tv.subDialogOpen = false
		a.tv.siteMenuOpen = false
		a.tvCheckpoint(true)
		if tp := a.tv.player; tp != nil {
			if tp.pl.vp != nil && !tp.finished {
				tp.resume = tp.currentPos()
			}
			tp.releasePlayer()
		}
		a.tv.img.clear()
	}
	a.dropPicture(modeTVBox)
}

// tvClose cleans up MyTV resources on window close.
func (a *app) tvClose() {
	a.tvSuspend()
	if a.tv != nil {
		if a.tv.compUICancel != nil {
			a.tv.compUICancel() // the dialog poller, which would outlive this MyTV
		}
		a.tv.releaseExtProxy()
		if a.tv.store != nil {
			_ = a.tv.store.Flush()
		}
		if cs := a.tv.companion(); cs != nil {
			_ = cs.Close() // reaps the local Java T3 engine
		}
	}
	a.tv = nil
}

func (a *app) fqDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.settingsFile), "fanqie")
}

func (a *app) fqConfig() fq.Config {
	cfg := fq.DefaultConfig(a.fqDir())
	cfg.CacheLimitMB = a.fqCacheLimitMBValue()
	cfg.Secrets = a.fqNewSecretStore()
	cfg.Sidecar = fq.SidecarConfig{
		BaseURL:     strings.TrimSpace(a.fqSidecarURL),
		AllowRemote: a.fqSidecarAllowRemote,
		ChapterPath: strings.TrimSpace(a.fqSidecarChapterPath),
	}
	return cfg
}

// ensureFQ lazily creates the MyFanqie state and pure-Go Fanqie novel service
// on first entry into MyFanqie mode.
func (a *app) ensureFQ() *fqApp {
	if a.fq != nil {
		return a.fq
	}
	cfg := a.fqConfig()
	f := newFQApp(cfg)
	newSvc := a.newFQService
	if newSvc == nil {
		newSvc = fq.NewService
	}
	svc, err := newSvc(cfg)
	if err != nil {
		f.err = err.Error()
	} else {
		f.svc = svc
		f.initImages(a)
		f.reloadLocal()
	}
	a.fq = f
	return f
}

// fqSuspend checkpoints reading progress and releases decoded cover bitmaps
// when leaving MyFanqie mode, keeping the page stack intact to resume cleanly.
func (a *app) fqSuspend() {
	if a.fq != nil {
		a.fqTTSStop()
		a.fqCloseDialogs()
		a.fqReaderCheckpoint()
		a.fq.img.clear()
	}
	a.dropPicture(modeFanqie)
}

// fqClose cleans up MyFanqie resources on window close.
func (a *app) fqClose() {
	a.fqSuspend()
	if a.fq != nil {
		a.fqCancelBatchCache()
		if a.fq.imgHTTP != nil {
			a.fq.imgHTTP.CloseIdleConnections()
		}
		if a.fq.svc != nil {
			_ = a.fq.svc.Close()
		}
	}
	a.fq = nil
}

// switchMode transitions cleanly between MyEnjoy, MyHongguo, MyTikTok, MyBili,
// MyYouTube, and MyRenren, releasing active media from the outgoing mode and
// lazily initializing the target mode.
func (a *app) switchMode(next appMode) {
	a.brandMenuOpen = false
	if !supportedPlatform(next) && a.fourPlatformsOnly {
		return
	}
	if next == a.mode {
		return
	}
	if next == modeTikTok && a.ensureTikTokClient() == nil {
		return
	}
	a.closeAISubSession()
	a.sheet, a.notes, a.dms = nil, nil, nil
	a.sugSeq++
	a.ttWeb.layout = false
	a.shareOpen, a.moreOpen, a.qualityOpen, a.speedOpen, a.volumeOpen, a.dmSettingsOpen = false, false, false, false, false, false
	a.orbit.hotOpen = false
	a.group.open = false
	a.picViewer.open = false
	if a.liveChat != nil {
		a.liveChat.gifts.open = false
	}
	if a.theater || a.fullScreen() {
		a.setFullScreen(false)
	}

	out := a.mode
	if a.split.on && next == a.split.side { // 分屏: the side's mode comes here, this one goes beside it
		a.split.setSide(onOff(sideable(out), out, modeNone))
		a.muted, a.split.sideMuted = a.split.sideMuted, a.muted // each pane's sound goes with what it plays
		a.volume, a.split.sideVolume, a.split.sideVolumeSet = a.sideVolume(), a.volume, true
	}
	if !a.split.on || out != a.split.side {
		a.suspendMode(out)
	}
	if a.split.on { // the players changed panes: each surface places its own afresh, hiding none
		a.mainVideo.player, a.splitVideo.player = nil, nil
	}
	a.clearDanmakuCanvases()

	if (a.mode == modeTikTok) != (next == modeTikTok) {
		a.swapVideoState(next == modeTikTok)
	}
	leftYouTube := a.mode == modeYouTube && next != modeYouTube && !(a.split.on && a.split.side == modeYouTube)
	a.split.prev = a.mode
	a.mode = next
	if leftYouTube {
		a.ytWeb.touch() // shorten idle timeout after leaving YouTube
	}
	if a.win != nil {
		a.win.SetTitle(a.windowTitle())
	}
	a.enterMode(next)
	if a.isShortVideo() && len(a.pages) > 0 {
		a.paused = a.cur().paused
		a.fill()
	}
	a.applyRate() // a.pages may now be the other short mode's, at its own speed (#217)
	if a.split.on {
		a.setVolume(a.volume, a.muted) // each player to the mute of the pane it is in now
		a.redrawerMode(next)
	}
	a.saveSettings()
	a.redraw()
}

func supportedPlatform(m appMode) bool {
	return m == modeDouyin || m == modeBili || m == modeHongguo || m == modeXiaohongshu || m == modeCustomWeb || m == modeZhihu
}

const modeCount = int(modeZhihu) + 1

// The zero-value layout presents these platforms first. A saved custom order
// still takes precedence.
var defaultModeOrder = [modeCount]appMode{
	modeDouyin, modeBili, modeHongguo, modeXiaohongshu, modeCustomWeb, modeZhihu,
	modeTikTok, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive,
}

func defaultModeRank(m appMode) int {
	for i, v := range defaultModeOrder {
		if v == m {
			return i
		}
	}
	return modeCount
}

// modeLayout is the order the modes are listed in and the ones the lists
// leave out (#197), which the brand menu, the edge dock and 循环切换模式 go
// by alike. Its zero value lists every mode, in appMode's order.
type modeLayout struct {
	rank   [modeCount]int8 // where each mode is listed; ties keep appMode's order
	hidden [modeCount]bool
}

// ordered is every mode in the order the lists have them.
func (l modeLayout) ordered() []appMode {
	ms := make([]appMode, modeCount)
	for i := range ms {
		ms[i] = appMode(i)
	}
	slices.SortStableFunc(ms, func(x, y appMode) int {
		if n := cmp.Compare(l.rank[x], l.rank[y]); n != 0 {
			return n
		}
		return cmp.Compare(defaultModeRank(x), defaultModeRank(y))
	})
	return ms
}

// shown is the modes the lists show, in their order.
func (l modeLayout) shown() []appMode {
	return slices.DeleteFunc(l.ordered(), func(m appMode) bool { return l.hidden[m] })
}

// The main product switcher offers the supported platforms and website template. Older
// integrations remain in the codebase for compatibility with saved settings.
func (a *app) platformModes() []appMode {
	ms := slices.DeleteFunc(a.modes.shown(), func(m appMode) bool {
		return !supportedPlatform(m)
	})
	if len(ms) == 0 {
		return []appMode{modeDouyin}
	}
	return ms
}

// move swaps m with the mode d places from it, if there is one.
func (l *modeLayout) move(m appMode, d int) {
	ms := l.ordered()
	i := slices.Index(ms, m)
	if j := i + d; j >= 0 && j < len(ms) {
		ms[i], ms[j] = ms[j], ms[i]
	}
	for r, m := range ms {
		l.rank[m] = int8(r)
	}
}

// hide leaves m out of the lists, or puts it back; the last mode shown
// stays, so that the lists always offer one.
func (l *modeLayout) hide(m appMode, hidden bool) {
	if hidden && !l.hidden[m] && len(l.shown()) == 1 {
		return
	}
	l.hidden[m] = hidden
}

// names is l as the settings keep it, by appMode.String: nil for the
// order and the hidden of the zero layout.
func (l modeLayout) names() (order, hidden []string) {
	ms := l.ordered()
	for i, m := range ms {
		if m != defaultModeOrder[i] {
			order = make([]string, len(ms))
			for i, m := range ms {
				order[i] = m.String()
			}
			break
		}
	}
	for _, m := range ms {
		if l.hidden[m] {
			hidden = append(hidden, m.String())
		}
	}
	return order, hidden
}

// parseModeLayout reads a layout as names writes it. Modes it does not
// list come after those it does, as one added in an update; a name it
// does not know is left out; and with every mode hidden, the first shows.
func parseModeLayout(order, hidden []string) modeLayout {
	byName := func(s string) (appMode, bool) {
		for i := range modeCount {
			if appMode(i).String() == s {
				return appMode(i), true
			}
		}
		return 0, false
	}
	var ms []appMode
	listed := [modeCount]bool{}
	for _, s := range order {
		if m, ok := byName(s); ok && !listed[m] {
			listed[m] = true
			ms = append(ms, m)
		}
	}
	for _, m := range defaultModeOrder {
		if !listed[m] {
			ms = append(ms, m)
		}
	}
	var l modeLayout
	for r, m := range ms {
		l.rank[m] = int8(r)
	}
	for _, s := range hidden {
		if m, ok := byName(s); ok {
			l.hidden[m] = true
		}
	}
	if len(l.shown()) == 0 {
		l.hidden[l.ordered()[0]] = false
	}
	return l
}

// cycleMode switches to the mode after this one in the lists (#194), past
// the one 分屏 plays beside it and any that cannot open now, as TikTok
// without its client; from a mode they leave out, to their first.
func (a *app) cycleMode() {
	ms := a.platformModes()
	i := slices.Index(ms, a.mode)
	for n := 1; n <= len(ms); n++ {
		next := ms[(i+n)%len(ms)]
		if a.split.on && next == a.split.side {
			continue
		}
		if a.switchMode(next); a.mode == next {
			return
		}
	}
}

// suspendMode lets m's players and streams go as it leaves the window,
// keeping where each got to for when it comes back.
func (a *app) suspendMode(m appMode) {
	if m == modeDouyin {
		a.suspendDouyinCreator()
	}
	switch m {
	case modeDouyin, modeTikTok:
		if len(a.pages) > 0 {
			a.cur().paused = a.paused
		}
		a.setPip(false)
		a.preload.close()
		a.clipPreload.close()
		a.closeLiveRoom()
		if a.held != nil {
			a.release(a.held)
		}
		for _, p := range a.pages {
			for _, s := range p.list {
				a.release(s)
			}
		}
		a.img.clear()
		a.photos.clear()
		a.mainVideo.hide()
		a.mainVideo.player = nil
	case modeHongguo:
		if m == a.mode { // 小窗 shows the main pane's episode, not the side's
			a.setPip(false)
		}
		a.hgSuspend()
	case modeBili:
		if m == a.mode { // as 红果's: 小窗 shows the main pane's video (#297)
			a.setPip(false)
		}
		a.biliSuspend()
	case modeYouTube:
		a.ytSuspend()
	case modeRenren:
		a.rrSuspend()
	case modeTVBox:
		a.tvSuspend()
	case modeFanqie:
		a.fqSuspend()
	case modeLive:
		a.liveSuspend()
	case modeCustomWeb:
		a.customWebSuspend()
	case modeZhihu:
		a.zhihuSuspend()
	case modeXiaohongshu:
		a.xhsSuspend()
	}
}

// enterMode makes m ready to show: its service made once, what it shows
// loaded, its player opened again where it was left.
func (a *app) enterMode(m appMode) {
	if m == modeDouyin && a.dyCreator.open {
		a.ensureDouyinCreator()
	}
	switch m {
	case modeHongguo:
		a.ensureHG()
		a.hgEnsureActiveLoaded()
	case modeBili:
		a.ensureBili()
		a.biliEnsureActiveLoaded()
	case modeYouTube:
		a.ensureYT()
		a.ytEnsureActiveLoaded()
		a.ytPrewarm()
	case modeRenren:
		a.ensureRR()
		a.rrEnsureActiveLoaded()
	case modeTVBox:
		a.ensureTV()
		a.tvEnsureActiveLoaded()
	case modeFanqie:
		a.ensureFQ()
		a.fqEnsureActiveLoaded()
	case modeLive:
		a.ensureLive()
		a.liveEnsureActiveLoaded()
	case modeCustomWeb:
		a.ensureCustomWeb()
	case modeZhihu:
		a.ensureZhihu()
	case modeXiaohongshu:
		a.ensureXHS()
	case modeTikTok:
		if a.win != nil && (!a.signedIn || a.me.ID == "") {
			a.startTikTokLogin()
		}
	default:
		a.startDouyinServices()
	}
}

func brandBarLeftFor(goos string) float32 {
	if goos == "windows" || goos == "linux" {
		return 20
	}
	return contentLeft + 8
}

func brandBarLeft() float32 {
	return brandBarLeftFor(runtime.GOOS)
}

// windowButtonsInset is how far in from the left and right edges a strip
// along a player's top edge keeps, pad clear of the window's own buttons:
// macOS's traffic lights on the left, Windows' on the right. Only 网页全屏
// puts the player under them; full screen hides them, and TitleBar is zero.
func (a *app) windowButtonsInset(c *ui.Context, pad float32) (left, right float32) {
	if !a.theater {
		return pad, pad
	}
	bar := c.TitleBar()
	rightInset := bar.Right
	if a.splitHorizontal() {
		rightInset = 0
	}
	return bar.Left + pad, rightInset + pad
}

func (a *app) brandMenuLeft() float32 {
	return brandBarLeft()
}

// brandSwitcher renders the unified top-left brand pill button that opens the
// mode-switching popover menu. Using ui.ButtonBase ensures clicks are handled
// instead of being swallowed by a parent DragWindow region.
func (a *app) brandSwitcher(c *ui.Context) {
	b := ui.ButtonBase(c.Key("brand-switcher")).Row().Height(34).Padding(0, 10, 0, 6).Gap(7).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Label(tl("切换模式"))
	switch {
	case a.brandMenuOpen:
		b.Background(pal.press).Border(1, pal.hairline)
	case b.Hovered():
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Image(c, a.brandLogo()).Size(22, 22)
		ui.Text(c, tl(a.windowTitle())).FontSize(16).FontWeight(700).TextColor(pal.text).SingleLine()
		ui.Icon(c, iconChevronDown).Size(13, 13).TextColor(onOff(a.brandMenuOpen || b.Hovered(), pal.text, pal.muted))
	})
	if b.Clicked() {
		a.brandMenuOpen = !a.brandMenuOpen
	}
}

// modeAbout is what the brand menu says under each mode's name, and the
// short name the edge dock gives it.
var modeAbout = [modeCount]struct{ short, sub string }{
	modeDouyin:      {"抖音", "刷抖音 · 直播 · 精选"},
	modeHongguo:     {"红果", "免费短剧 · 漫剧 · 榜单"},
	modeTikTok:      {"TikTok", "For You · 字幕翻译 · 直播"},
	modeBili:        {"B站", "B站首页 · 热门 · 弹幕"},
	modeYouTube:     {"YouTube", "YouTube · 双语字幕 · 订阅"},
	modeRenren:      {"人人", "人人视频 · 美剧韩剧 · 弹幕"},
	modeTVBox:       {"MyTV", "TVBox 订阅 · T4 / CMS · 直播"},
	modeFanqie:      {"番茄", "番茄小说 · 书架 · 阅读"},
	modeLive:        {"聚合直播", "聚合直播 · 虎牙 · 斗鱼 · B站 · 抖音"},
	modeZhihu:       {"知乎", "问答 · 发现 · 专栏"},
	modeXiaohongshu: {"小红书", "发现 · 搜索 · 笔记"},
	modeCustomWeb:   {customPlatform.config.Name, "兴趣社区 · 热帖 · 交流"},
}

// modeKeyName is the shortcut for the supported platforms.
func modeKeyName(m appMode) string {
	key := 0
	switch m {
	case modeDouyin:
		key = 1
	case modeBili:
		key = 2
	case modeHongguo:
		key = 3
	case modeXiaohongshu:
		key = 4
	case modeCustomWeb:
		key = 5
	case modeZhihu:
		key = 6
	default:
		return onOff(runtime.GOOS == "darwin", "⌘", "Ctrl+") + strconv.Itoa(int(m)+1)
	}
	return onOff(runtime.GOOS == "darwin", "⌘", "Ctrl+") + strconv.Itoa(key)
}

// brandMenu renders the floating glass mode-switcher popover and an outside
// click-catcher backdrop while a.brandMenuOpen is true.
func (a *app) brandMenu(c *ui.Context, x float32) {
	if !a.brandMenuOpen {
		return
	}
	ui.Box(c.Key("brand-menu-backdrop")).Absolute().Top(0).Left(0).Right(0).Bottom(0).ZIndex(70).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown {
				a.brandMenuOpen = false
				return true
			}
			return false
		})

	ui.Column(c.Key("brand-menu")).Absolute().Top(50).Left(x).Width(272).Padding(6).Gap(4).Radius(14).
		Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 14, 34, -6, pal.cardShadow).ZIndex(75).Children(func() {
		for _, m := range a.platformModes() {
			active := a.mode == m
			subtitle := modeAbout[m].sub
			if a.split.on && m == a.split.side {
				subtitle = "在副栏播放 · 点这里换到主栏"
			}
			b := ui.ButtonBase(c.Key("mode:"+m.String())).Row().Padding(9, 10).Gap(10).Radius(10).
				AlignItems(ui.Center).FocusRing(false).Label(tl("切换到 " + modeTitle(m))).Drag(modeDrag{mode: m})
			switch {
			case b.Hovered():
				b.Background(pal.hover)
			case active:
				b.Background(pal.press)
			}
			b.Children(func() {
				ui.Image(c, modeLogo(m)).Size(28, 28)
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(modeTitle(m))).FontSize(13.5).FontWeight(onOff(active, 700, 600)).
						TextColor(onOff(active, pal.strong, pal.text)).SingleLine()
					ui.Text(c, tl(subtitle)).FontSize(11.5).TextColor(pal.muted).SingleLine()
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(modeKeyName(m))).FontSize(11).TextColor(pal.faint).SingleLine()
					ui.Box(c).Size(14, 14).Center().Children(func() {
						if active {
							ui.Icon(c, iconCheck).Size(14, 14).TextColor(pal.accent)
						}
					})
				})
			})
			if b.Clicked() {
				a.switchMode(m)
			}
			if b.Dragging() { // the menu and its backdrop go, for the drop targets under them
				a.brandMenuOpen = false
			}
		}
		ui.Box(c).Height(1).Margin(2, 6).Background(pal.hairline)
		// 分屏 (#166): what plays in a long-video mode goes beside the main pane.
		// keys is the shortcut that does the same, shown at its right (#288).
		action := func(key string, icon *ui.SVG, title, sub, keys string) bool {
			b := ui.ButtonBase(c.Key(key)).Row().Padding(8, 10).Gap(10).Radius(10).AlignItems(ui.Center).FocusRing(false).Label(tl(title))
			if b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() {
				ui.Box(c).Size(28, 28).Center().Children(func() { ui.Icon(c, icon).Size(18, 18).TextColor(pal.text) })
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(title)).FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
					ui.Text(c, tl(sub)).FontSize(11.5).TextColor(pal.muted).SingleLine()
				})
				if keys != "" {
					ui.Text(c, tl(keys)).FontSize(11).TextColor(pal.faint).SingleLine()
				}
			})
			return b.Clicked()
		}
		_, playing := a.playback(a.mode)
		splitKey, pinKey, closeKey := a.splitKeyName(), "", ""
		if sideable(a.mode) && playing { // what splitKey does now
			pinKey = splitKey
		} else {
			closeKey = splitKey
		}
		if !a.split.on {
			sub := "副栏接着播上次的长视频，主栏照常用"
			if playing {
				sub = "这里在播的挪到副栏，主栏回到上一个模式"
			}
			if action("split-open", iconLayers, "分屏", sub, splitKey) {
				a.brandMenuOpen = false
				a.splitOpen()
			}
		} else {
			if sideable(a.mode) && action("split-pin", iconPin, "固定到分屏", "把这里在播的挪到副栏", pinKey) {
				a.brandMenuOpen = false
				a.splitPin()
			}
			if action("split-close", iconClose, "退出分屏", "副栏停止播放，只留主栏", closeKey) {
				a.brandMenuOpen = false
				a.splitClose()
			}
		}
		// 退出 (#261): the frameless window has no close button of its own.
		if action("quit", iconLogout, "退出软件", "关闭窗口并退出程序", "") {
			a.brandMenuOpen = false
			a.quit()
		}
	})
}

// modeDock is the mode switcher that comes out of the window's left edge
// while a player shows (#197), so that another mode is a click away however
// deep the page: the pointer resting dockDwell at the edge brings it out, and
// it goes once the pointer has been dockLinger away from it.
type modeDock struct {
	edgeAt time.Time // when the pointer came to the edge; zero away from it
	awayAt time.Time // when the pointer left the dock out; zero near it
	open   bool
}

const (
	dockEdge   = 6  // how near the left edge the pointer brings the dock out
	dockReach  = 96 // how near it the pointer keeps the dock out: its width and a margin
	dockDwell  = 150 * time.Millisecond
	dockLinger = 400 * time.Millisecond
)

var dockMotion = ui.ElementTransition{
	Duration: 160 * time.Millisecond,
	Ease:     smoothstep,
	Enter:    &ui.Motion{X: -12},
	Exit:     &ui.Motion{X: -12},
}

// edgeDock brings the dock out, or puts it away, by where the pointer is
// in the window (px, over), and draws it while it is out. offered is false
// where it has no place: no player showing, or a dialog or menu over it.
func (a *app) edgeDock(c *ui.Context, px float32, over, offered bool) {
	d := &a.edge
	if !offered || a.dockOff {
		*d = modeDock{}
		return
	}
	now := c.Now()
	wait := func(since *time.Time, d time.Duration) bool {
		if since.IsZero() {
			*since = now
		}
		left := d - now.Sub(*since)
		if left > 0 {
			c.After(left)
		}
		return left > 0
	}
	switch {
	case !d.open && over && px <= dockEdge:
		if !wait(&d.edgeAt, dockDwell) {
			*d = modeDock{open: true}
		}
	case !d.open:
		d.edgeAt = time.Time{}
	case over && px <= dockReach:
		d.awayAt = time.Time{}
	case !wait(&d.awayAt, dockLinger):
		*d = modeDock{}
	}
	_, h := c.Size()
	ui.Column(c.Key("mode-dock-rail")).Absolute().Top(0).Bottom(0).Left(8).Justify(ui.Center).ZIndex(65).
		HitTest(func(float32, float32, ui.Rect) bool { return false }).Children(func() {
		if !d.open {
			return
		}
		ui.Scroll(c.Key("mode-dock")).MaxHeight(h-16).Padding(6).Gap(4).Radius(14).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 28, -8, pal.cardShadow).
			Transition(dockMotion).Label(tl("切换模式")).Children(func() {
			for _, m := range a.platformModes() {
				a.dockItem(c, m)
			}
		})
	})
}

// dockItem is m in the edge dock: its logo and short name, a click from
// switching to it as the brand menu does.
func (a *app) dockItem(c *ui.Context, m appMode) {
	active := m == a.mode
	name, about := modeAbout[m].short, modeAbout[m].sub
	if a.split.on && m == a.split.side {
		name, about = name+"·副", "在副栏播放 · 点这里换到主栏"
	}
	b := ui.ButtonBase(c.Key("dock:" + m.String())).Column().Width(60).PaddingY(7).Gap(4).Radius(10).
		AlignItems(ui.Center).Label(tl("切换到 " + modeTitle(m))).Tooltip(tl(modeTitle(m) + " · " + about + "（" + modeKeyName(m) + "）")).
		Drag(modeDrag{mode: m})
	switch {
	case b.Hovered():
		b.Background(pal.hover)
	case active:
		b.Background(pal.press)
	}
	b.Children(func() {
		ui.Image(c, modeLogo(m)).Size(26, 26)
		ui.Text(c, tl(name)).FontSize(11).FontWeight(onOff(active, 600, 400)).TextColor(onOff(active, pal.strong, pal.text)).SingleLine()
	})
	if b.Clicked() {
		a.edge = modeDock{}
		a.switchMode(m)
	}
	if b.Dragging() {
		a.edge = modeDock{}
	}
}

// modeSettings is 设置 → 频道与账号's mode ordering, visibility, launch page
// and edge dock controls (#197).
func (a *app) modeSettings(c *ui.Context, group func(string, func()), row func(string, string, func()), seg func(string, string, string, []string, func(string))) {
	group("频道顺序与显示", func() {
		ms := slices.DeleteFunc(a.modes.ordered(), func(m appMode) bool {
			return !supportedPlatform(m)
		})
		lastShown := len(a.platformModes()) == 1
		moveBtn := func(key string, icon *ui.SVG, label string, disabled bool) bool {
			b := ui.ButtonBase(c.Key(key)).Size(26, 26).Radius(6).Center().FocusRing(false).
				Disabled(disabled).Label(tl(label)).Border(1, pal.hairline)
			if disabled {
				b.Opacity(0.32)
			} else if b.Hovered() || b.FocusVisible() {
				b.Background(pal.press)
			} else {
				b.Background(pal.pillBg)
			}
			b.Children(func() {
				ui.Icon(c, icon).Size(13, 13).TextColor(onOff(b.Hovered() && !disabled, pal.strong, pal.muted))
			})
			return !disabled && b.Clicked()
		}
		for i, m := range ms {
			row(modeTitle(m), modeAbout[m].sub, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if moveBtn("mode-up:"+m.String(), iconChevronUp, modeTitle(m)+" 上移", i == 0) {
						a.modes.move(m, -1)
					}
					if moveBtn("mode-down:"+m.String(), iconChevronDown, modeTitle(m)+" 下移", i == len(ms)-1) {
						a.modes.move(m, 1)
					}
					shown := !a.modes.hidden[m]
					sw := ui.Switch(c.Key("mode-shown:"+m.String()), &shown).Label(tl("显示 " + modeTitle(m))).Disabled(shown && lastShown)
					if sw.Changed() {
						a.modes.hide(m, !shown)
					}
				})
			})
		}
		row("恢复默认", "顺序和显示同时用于左上角的模式菜单、左边缘浮窗和「循环切换模式」快捷键，至少留一个", func() {
			order, hidden := a.modes.names()
			if ui.Button(c.Key("modes-reset"), tl("恢复默认")).Disabled(order == nil && hidden == nil).Clicked() {
				a.modes = modeLayout{}
			}
		})
	})
	group("启动与快捷切换", func() {
		row("抖音启动页", "进入抖音时优先打开的页面，下次启动生效", func() {
			labels, cur := make([]string, len(launchPages)), ""
			for i, l := range launchPages {
				labels[i] = l.label
				if l.value == a.launchPage {
					cur = l.label
				}
			}
			seg("startPage", "抖音启动页选择", cur, labels, func(v string) {
				a.launchPage = launchPages[slices.Index(labels, v)].value
			})
		})
		row("左边缘呼出频道浮窗", "播放时把鼠标停在窗口最左边，弹出频道列表", func() {
			on := !a.dockOff
			if ui.Switch(c.Key("edgeDock"), &on).Label(tl("左边缘模式浮窗开关")).Changed() {
				a.dockOff = !on
			}
		})
	})
}
