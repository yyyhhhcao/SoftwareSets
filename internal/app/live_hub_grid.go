package app

import (
	"context"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/media"
)

var (
	iconLive1x1    = strokeIcon(`<rect x="3" y="5" width="18" height="14" rx="2"/>`)
	iconLive1x2    = strokeIcon(`<rect x="3" y="5" width="8" height="14" rx="1.6"/><rect x="13" y="5" width="8" height="14" rx="1.6"/>`)
	iconLive2x1    = strokeIcon(`<rect x="3" y="4" width="18" height="6.5" rx="1.5"/><rect x="3" y="13.5" width="18" height="6.5" rx="1.5"/>`)
	iconLive1Plus2 = strokeIcon(`<rect x="3" y="4" width="9.5" height="16" rx="1.6"/><rect x="14.5" y="4" width="6.5" height="6.8" rx="1.4"/><rect x="14.5" y="13.2" width="6.5" height="6.8" rx="1.4"/>`)
	iconLive2x2    = strokeIcon(`<rect x="3" y="4" width="8" height="7" rx="1.4"/><rect x="13" y="4" width="8" height="7" rx="1.4"/><rect x="3" y="13" width="8" height="7" rx="1.4"/><rect x="13" y="13" width="8" height="7" rx="1.4"/>`)
	iconSidebar    = strokeIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/>`)
)

func liveLayoutIcon(ly liveGridLayout) *ui.SVG {
	switch ly {
	case liveLayout1x2:
		return iconLive1x2
	case liveLayout2x1:
		return iconLive2x1
	case liveLayout1Plus2:
		return iconLive1Plus2
	case liveLayout2x2:
		return iconLive2x2
	default:
		return iconLive1x1
	}
}

// liveCell is one of up to 4 independent live playback slots in MyLive.
type liveCell struct {
	idx int

	channelID  string
	platform   livepkg.Platform
	roomID     string
	realRoomID string
	title      string
	anchor     string
	category   string
	coverURL   string
	state      livepkg.LiveState

	plan      livepkg.StreamPlan
	hasPlan   bool
	qualityID string
	lineID    string

	pl               players
	surface          nativeSurface
	videoFit         string // "contain" or "cover"
	activeURL        string
	activeProto      string // "FLV" or "HLS"
	fallbackStage    int    // 0 = primary FlvURL, 1 = FlvFallbackURL (H.264), 2 = HlsURL
	forceFlvFallback bool   // sticky H.264 preference for current room after primary HEVC failure

	loading   bool
	loadGen   int
	cancel    context.CancelFunc
	errMsg    string
	startedAt time.Time
	healthyAt time.Time

	volume float64
	muted  bool

	paused            bool
	pausedAt          time.Time
	pauseSuspended    bool
	occludedSince     time.Time
	occludedSuspended bool

	danmakuOn   bool
	dm          dmField
	bullets     []dmBullet
	msgSeq      uint64
	messages    []liveChatItem
	chatList    ui.ListState
	chatDraft   string
	chatBox     ui.Handle
	chatSending bool
	wsCancel    context.CancelFunc
	wsGen       int
	wsOnline    bool
	wsStatusTxt string

	menuOpen string     // "", "quality", "line", "volume", "dmset"
	hud      hgStageHUD // its bar's auto-hide, as the other players' bars
}

type liveStreamCand struct {
	stage int
	proto string
	url   string
}

func (cell *liveCell) hasRoom() bool {
	return cell != nil && livepkg.IsLivePlatform(cell.platform) && strings.TrimSpace(cell.roomID) != ""
}

func (cell *liveCell) isCover() bool {
	return cell != nil && cell.videoFit == "cover"
}

func (cell *liveCell) displayTitle() string {
	if cell == nil || !cell.hasRoom() {
		return ""
	}
	a := strings.TrimSpace(cell.anchor)
	t := strings.TrimSpace(cell.title)
	switch {
	case a != "" && t != "" && a != t:
		return a + " · " + t
	case a != "":
		return a
	case t != "":
		return t
	default:
		return livePlatformLabel(cell.platform) + " " + cell.roomID
	}
}

func (cell *liveCell) qualityShown() string {
	if cell == nil {
		return "画质"
	}
	for _, q := range cell.plan.Qualities {
		if q.Active && strings.TrimSpace(q.Label) != "" {
			return q.Label
		}
	}
	if len(cell.plan.Qualities) > 0 && strings.TrimSpace(cell.plan.Qualities[0].Label) != "" {
		return cell.plan.Qualities[0].Label
	}
	return "原画"
}

func (cell *liveCell) lineShown() string {
	if cell == nil {
		return "线路"
	}
	if cell.fallbackStage == 1 {
		return "H.264 备线"
	}
	if cell.fallbackStage == 2 {
		return "HLS 备线"
	}
	for _, ln := range cell.plan.Lines {
		if ln.Active && strings.TrimSpace(ln.Label) != "" {
			return ln.Label
		}
	}
	if len(cell.plan.Lines) > 0 && strings.TrimSpace(cell.plan.Lines[0].Label) != "" {
		return cell.plan.Lines[0].Label
	}
	return "线路"
}

func (cell *liveCell) releaseStreamOnly() {
	if cell == nil {
		return
	}
	if cell.cancel != nil {
		cell.cancel()
		cell.cancel = nil
	}
	cell.loading = false
	cell.loadGen++
	cell.surface.hide()
	cell.surface.player = nil
	cell.pl.close()
	cell.pl = players{}
	cell.healthyAt = time.Time{}
}

func (cell *liveCell) stopDanmaku() {
	if cell == nil {
		return
	}
	cell.wsGen++
	if cell.wsCancel != nil {
		cell.wsCancel()
		cell.wsCancel = nil
	}
	cell.wsOnline = false
	cell.wsStatusTxt = ""
}

func (cell *liveCell) suspendForPause() {
	if cell == nil {
		return
	}
	cell.releaseStreamOnly()
	cell.pauseSuspended = true
}

func (cell *liveCell) suspendForOcclusion() {
	if cell == nil {
		return
	}
	cell.releaseStreamOnly()
	cell.stopDanmaku()
	cell.occludedSuspended = true
}

func (cell *liveCell) clearRoom() {
	if cell == nil {
		return
	}
	cell.releaseStreamOnly()
	cell.stopDanmaku()
	cell.channelID = ""
	cell.platform = ""
	cell.roomID = ""
	cell.realRoomID = ""
	cell.title = ""
	cell.anchor = ""
	cell.category = ""
	cell.coverURL = ""
	cell.state = ""
	cell.plan = livepkg.StreamPlan{}
	cell.hasPlan = false
	cell.qualityID = ""
	cell.lineID = ""
	cell.activeURL = ""
	cell.activeProto = ""
	cell.fallbackStage = 0
	cell.forceFlvFallback = false
	cell.errMsg = ""
	cell.paused = false
	cell.pausedAt = time.Time{}
	cell.pauseSuspended = false
	cell.occludedSince = time.Time{}
	cell.occludedSuspended = false
	cell.dm = dmField{}
	cell.bullets = nil
	cell.messages = nil
	cell.chatList = ui.ListState{}
	cell.chatDraft = ""
	cell.chatSending = false
	cell.menuOpen = ""
}

func (cell *liveCell) applyVolume(gain float64, muted bool) {
	if cell == nil {
		return
	}
	effGain := gain
	if muted {
		effGain = 0
	}
	if cell.pl.live != nil {
		cell.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		cell.pl.live.SetMuted(muted)
		cell.pl.live.SetVolume(effGain)
	}
	if cp, ok := cell.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(effGain)
	}
}

// --- Split Ratios & Audio Routing ---

func clampLivePct(pct float32) float32 {
	if pct <= 0 || math.IsNaN(float64(pct)) {
		return 50
	}
	return max(20, min(80, pct))
}

func (l *liveApp) colRatio() float32 {
	return clampLivePct(l.colPct) / 100
}

func (l *liveApp) rowRatio() float32 {
	return clampLivePct(l.rowPct) / 100
}

func (l *liveApp) setSplitRatios(colRatio, rowRatio float32) {
	l.colPct = clampLivePct(colRatio * 100)
	l.rowPct = clampLivePct(rowRatio * 100)
}

func (l *liveApp) resetSplitRatios() {
	l.colPct = 50
	l.rowPct = 50
}

func (a *app) liveEffectiveCellMuted(l *liveApp, slotIdx int) bool {
	if l == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return true
	}
	_, paneMuted := a.sound(modeLive)
	if paneMuted || l.globalMuted {
		return true
	}
	if l.soloSlot >= 0 {
		return l.soloSlot != slotIdx
	}
	return l.cells[slotIdx].muted
}

func (a *app) liveEffectiveCellGain(l *liveApp, slotIdx int) (float64, bool) {
	if l == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return 0, true
	}
	muted := a.liveEffectiveCellMuted(l, slotIdx)
	if muted {
		return 0, true
	}
	paneGain, _ := a.sound(modeLive)
	vol := max(0, min(1, l.cells[slotIdx].volume))
	return paneGain * vol, false
}

func (a *app) liveApplyVolume() {
	l := a.ml
	if l == nil {
		return
	}
	for i := range l.cells {
		gain, muted := a.liveEffectiveCellGain(l, i)
		l.cells[i].applyVolume(gain, muted)
	}
}

func (a *app) liveCellIsOccluded(l *liveApp, slotIdx int) bool {
	if l == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return true
	}
	if l.modeSuspended {
		return true
	}
	if a.split.on && a.split.side == modeLive {
		return slotIdx != l.focusedPlaySlot()
	}
	vis := l.layout.visibleCount()
	if slotIdx >= vis {
		return true
	}
	if l.maximizedSlot >= 0 && l.maximizedSlot < vis && l.maximizedSlot != slotIdx {
		return true
	}
	return false
}

func (l *liveApp) focusedPlaySlot() int {
	if l == nil {
		return 0
	}
	vis := l.layout.visibleCount()
	if l.focusedSlot >= 0 && l.focusedSlot < vis && l.cells[l.focusedSlot].hasRoom() {
		return l.focusedSlot
	}
	for i := range vis {
		if l.cells[i].hasRoom() {
			return i
		}
	}
	for i := range l.cells {
		if l.cells[i].hasRoom() {
			return i
		}
	}
	return 0
}

func (a *app) livePlaying() bool {
	l := a.ml
	if l == nil {
		return false
	}
	for i := range l.cells {
		if l.cells[i].hasRoom() {
			return true
		}
	}
	return false
}

func (a *app) liveAnyCellPlaying() bool {
	l := a.ml
	if l == nil {
		return false
	}
	for i := range l.cells {
		vp := l.cells[i].pl.vp
		if vp != nil && vp.Playing() {
			return true
		}
	}
	return false
}

// --- Layout, Focus, Solo Audio & Cell Actions ---

func (a *app) liveSetLayout(ly liveGridLayout) {
	l := a.ensureLive()
	if !slices.Contains(allLiveLayouts, ly) {
		return
	}
	l.layout = ly
	l.maximizedSlot = -1
	vis := ly.visibleCount()
	if l.focusedSlot >= vis {
		l.focusedSlot = vis - 1
	}
	if l.soloSlot >= vis {
		l.soloSlot = -1
	}
	for i := vis; i < len(l.cells); i++ {
		l.cells[i].surface.hide()
		l.cells[i].surface.player = nil
	}
	a.liveApplyVolume()
}

func (a *app) liveToggleMaximize(slotIdx int) {
	l := a.ensureLive()
	vis := l.layout.visibleCount()
	if vis <= 1 || slotIdx < 0 || slotIdx >= vis {
		l.maximizedSlot = -1
		return
	}
	if l.maximizedSlot == slotIdx {
		l.maximizedSlot = -1
	} else {
		l.maximizedSlot = slotIdx
		l.focusedSlot = slotIdx
		for i := range l.cells {
			if i != slotIdx {
				l.cells[i].surface.hide()
				l.cells[i].surface.player = nil
			}
		}
	}
}

// visibleRoomSlots are the cells on the stage with a room open, in order.
func (l *liveApp) visibleRoomSlots() []int {
	var out []int
	for i := range l.layout.visibleCount() {
		if l.cells[i].hasRoom() {
			out = append(out, i)
		}
	}
	return out
}

// liveSwapCells puts cells i and j in each other's place, their streams
// and danmaku playing on: 1+2's side cell to the main one with no reload.
// The callbacks in flight find a cell by its place and a generation, so both
// generations move past either cell's, and the danmaku reconnects.
func (a *app) liveSwapCells(i, j int) {
	l := a.ensureLive()
	if i == j || i < 0 || j < 0 || i >= len(l.cells) || j >= len(l.cells) {
		return
	}
	l.cells[i], l.cells[j] = l.cells[j], l.cells[i]
	load := max(l.cells[i].loadGen, l.cells[j].loadGen) + 1
	ws := max(l.cells[i].wsGen, l.cells[j].wsGen) + 1
	for _, k := range []int{i, j} {
		cell := &l.cells[k]
		cell.loadGen, cell.wsGen = load, ws
		cell.menuOpen = ""
		if !cell.hasRoom() {
			continue
		}
		if cell.loading {
			a.liveLoadCellStream(k, false)
		}
		cell.stopDanmaku()
		if l.danmakuOn && cell.danmakuOn && !cell.paused {
			a.liveConnectCellDanmaku(k)
		}
	}
	follow := func(s *int) {
		switch *s {
		case i:
			*s = j
		case j:
			*s = i
		}
	}
	follow(&l.soloSlot)
	follow(&l.pipSlot)
	follow(&l.maximizedSlot)
	l.focusedSlot = i
	a.liveApplyVolume()
}

// liveToggleCellDanmaku turns a cell's 弹幕 on or off as its 弹 shows it:
// on only with the switch for all on too, which turning one on sets.
func (a *app) liveToggleCellDanmaku(slotIdx int) {
	l := a.ensureLive()
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() {
		return
	}
	l.focusedSlot = slotIdx
	if l.danmakuOn && cell.danmakuOn {
		cell.danmakuOn = false
		cell.stopDanmaku()
		return
	}
	cell.danmakuOn = true
	if !l.danmakuOn {
		a.liveSetAllDanmaku(true)
		return
	}
	a.liveConnectCellDanmaku(slotIdx)
}

// liveSetAllDanmaku is 全部弹幕, every cell's danmaku on or off.
func (a *app) liveSetAllDanmaku(on bool) {
	l := a.ensureLive()
	l.danmakuOn = on
	for i := range l.cells {
		if !l.cells[i].hasRoom() {
			continue
		}
		if on && l.cells[i].danmakuOn && !l.cells[i].occludedSuspended {
			a.liveConnectCellDanmaku(i)
		} else {
			l.cells[i].stopDanmaku()
		}
	}
}

// liveChatFor is 互动 at a cell's bottom right: it opens the chat on that
// cell, moves an open one to it, and closes it when it is on it already.
func (a *app) liveChatFor(slotIdx int) {
	l := a.ensureLive()
	if l.chatOpen && l.focusedPlaySlot() == slotIdx {
		l.chatOpen = false
		return
	}
	l.focusedSlot = slotIdx
	l.chatOpen = true
}

// liveTogglePip plays a cell in 小窗, as the other players' 小窗 buttons
// do, or brings it back.
func (a *app) liveTogglePip(slotIdx int) {
	l := a.ensureLive()
	if a.pipOn && l.pipSlot == slotIdx {
		a.liveClosePip()
		return
	}
	if slotIdx < 0 || slotIdx >= len(l.cells) || !l.cells[slotIdx].hasRoom() {
		return
	}
	l.focusedSlot = slotIdx
	l.pipSlot = slotIdx
	if a.pipOn {
		a.pipRatio = 0 // reshaped to the new cell's picture
		a.redraw()
		return
	}
	a.setPip(true)
}

// liveStepPip is 小窗's 上一格 and 下一格: the cell before or after its own
// among those on the stage playing, round.
func (a *app) liveStepPip(d int) {
	l := a.ml
	if l == nil {
		return
	}
	rooms := l.visibleRoomSlots()
	if len(rooms) < 2 {
		return
	}
	i := max(0, slices.Index(rooms, l.pipSlot))
	next := rooms[(i+d+len(rooms))%len(rooms)]
	l.pipSlot, l.focusedSlot = next, next
	a.pipRatio = 0 // reshaped to the cell's picture
}

// liveClosePip closes 小窗 if it plays a MyLive cell.
func (a *app) liveClosePip() {
	if a.ml == nil || a.ml.pipSlot < 0 {
		return
	}
	a.ml.pipSlot = -1
	if a.pipOn {
		a.setPip(false)
	}
}

// livePipCell is the cell 小窗 plays, nil when it plays none of MyLive's.
func (a *app) livePipCell() (int, *liveCell) {
	l := a.ml
	if l == nil || !a.pipOn || a.mode != modeLive || l.pipSlot < 0 || l.pipSlot >= len(l.cells) || !l.cells[l.pipSlot].hasRoom() {
		return -1, nil
	}
	return l.pipSlot, &l.cells[l.pipSlot]
}

// liveNudgeCellVolume turns a cell's sound up or down by d, as the wheel
// over it and the volume keys do.
func (a *app) liveNudgeCellVolume(slotIdx int, d float64) {
	l := a.ensureLive()
	if slotIdx < 0 || slotIdx >= len(l.cells) || !l.cells[slotIdx].hasRoom() {
		return
	}
	cell := &l.cells[slotIdx]
	cell.volume = min(1, max(0, math.Round((cell.volume+d)*20)/20))
	if cell.volume > 0 && cell.muted {
		cell.muted = false
	}
	if cell.volume > 0 && l.soloSlot >= 0 && l.soloSlot != slotIdx {
		l.soloSlot = -1
	}
	if cell.volume > 0 {
		l.globalMuted = false
	}
	a.liveApplyVolume()
	a.toast = fmt.Sprintf("#%d 音量 %d%%", slotIdx+1, int(math.Round(cell.volume*100)))
}

// liveAuthTarget is the platform 账号 opens on: the focused cell's, while it
// is not signed in, else the first not signed in (liveOpenAuthDialog's "").
func (a *app) liveAuthTarget(l *liveApp) livepkg.Platform {
	if cell := &l.cells[l.focusedPlaySlot()]; cell.hasRoom() && !a.livePlatformLoggedIn(l, cell.platform) {
		return cell.platform
	}
	return ""
}

func (a *app) liveToggleSolo(slotIdx int) {
	l := a.ensureLive()
	if slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	if l.soloSlot == slotIdx {
		l.soloSlot = -1
	} else {
		l.soloSlot = slotIdx
		l.globalMuted = false
		if l.cells[slotIdx].volume <= 0 {
			l.cells[slotIdx].volume = 1.0
		}
	}
	a.liveApplyVolume()
	// If the newly soloed cell was suspended while occluded+muted, wake it immediately for background audio!
	cell := &l.cells[slotIdx]
	if cell.hasRoom() && cell.occludedSuspended && !a.liveEffectiveCellMuted(l, slotIdx) {
		cell.occludedSuspended = false
		cell.occludedSince = time.Time{}
		if !cell.paused {
			a.liveLoadCellStream(slotIdx, false)
			a.liveConnectCellDanmaku(slotIdx)
		}
	}
}

func (a *app) liveToggleCellMute(slotIdx int) {
	l := a.ensureLive()
	if slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	if l.soloSlot >= 0 {
		if l.soloSlot == slotIdx {
			l.soloSlot = -1
			l.cells[slotIdx].muted = true
		} else {
			l.soloSlot = -1
			l.cells[slotIdx].muted = false
		}
	} else {
		l.cells[slotIdx].muted = !l.cells[slotIdx].muted
		if !l.cells[slotIdx].muted {
			l.globalMuted = false
			if l.cells[slotIdx].volume <= 0 {
				l.cells[slotIdx].volume = 1.0
			}
		}
	}
	a.liveApplyVolume()
	cell := &l.cells[slotIdx]
	if cell.hasRoom() && cell.occludedSuspended && !a.liveEffectiveCellMuted(l, slotIdx) {
		cell.occludedSuspended = false
		cell.occludedSince = time.Time{}
		if !cell.paused {
			a.liveLoadCellStream(slotIdx, false)
			a.liveConnectCellDanmaku(slotIdx)
		}
	}
}

func (a *app) liveToggleFocusedMute() {
	l := a.ensureLive()
	a.liveToggleCellMute(l.focusedSlot)
}

func (a *app) liveToggleCellPlay(slotIdx int) {
	l := a.ensureLive()
	if slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() {
		return
	}
	now := a.clockNow()
	if cell.paused {
		wasPauseSuspended := cell.pauseSuspended
		pausedDur := time.Duration(0)
		if !cell.pausedAt.IsZero() {
			pausedDur = now.Sub(cell.pausedAt)
		}
		cell.paused = false
		cell.pausedAt = time.Time{}
		cell.pauseSuspended = false

		if wasPauseSuspended || cell.pl.vp == nil {
			if pausedDur > livePauseRefreshAfter || !cell.hasPlan {
				a.liveLoadCellStream(slotIdx, false)
			} else {
				a.liveOpenCellPlanStream(slotIdx, cell.fallbackStage)
			}
			if cell.danmakuOn && l.danmakuOn && cell.wsCancel == nil {
				a.liveConnectCellDanmaku(slotIdx)
			}
			return
		}
		volumeNow.Store(a.loudness())
		cell.pl.vp.Play()
		gain, muted := a.liveEffectiveCellGain(l, slotIdx)
		cell.applyVolume(gain, muted)
		if cell.pl.live != nil {
			cell.pl.live.Play()
		}
		return
	}

	cell.paused = true
	cell.pausedAt = now
	if cell.pl.vp != nil {
		cell.pl.vp.Pause()
	}
	if cell.pl.live != nil {
		cell.pl.live.Pause()
	}
}

func (a *app) liveToggleFocusedPlay() {
	l := a.ensureLive()
	a.liveToggleCellPlay(l.focusedPlaySlot())
}

func (a *app) liveReloadCell(slotIdx int) {
	l := a.ensureLive()
	if slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() {
		return
	}
	cell.paused = false
	cell.pausedAt = time.Time{}
	cell.pauseSuspended = false
	cell.occludedSuspended = false
	cell.occludedSince = time.Time{}
	a.liveLoadCellStream(slotIdx, true)
	a.liveConnectCellDanmaku(slotIdx)
}

// --- Opening Rooms, Stream Fallback & Danmaku Lifecycle ---

func (a *app) livePlayChannelInSlot(slotIdx int, ch livepkg.Channel) {
	l := a.ensureLive()
	st, _ := l.roomStatus(ch)
	title := st.Title
	anchor := firstNonEmptyStr(ch.Name, st.Anchor)
	cover := st.Cover
	a.liveOpenRoomInSlot(slotIdx, ch.Platform, ch.RoomID, title, anchor, cover, ch.ID)
}

func (a *app) liveOpenRoomInSlot(slotIdx int, platform livepkg.Platform, roomID, title, anchor, cover, channelID string) {
	l := a.ensureLive()
	if !livepkg.IsLivePlatform(platform) || strings.TrimSpace(roomID) == "" {
		return
	}
	vis := l.layout.visibleCount()
	if slotIdx < 0 || slotIdx >= len(l.cells) {
		slotIdx = 0
	}
	if slotIdx >= vis {
		switch slotIdx {
		case 1:
			l.layout = liveLayout1x2
		case 2:
			l.layout = liveLayout1Plus2
		default:
			l.layout = liveLayout2x2
		}
	}
	l.focusedSlot = slotIdx

	cell := &l.cells[slotIdx]
	sameRoom := cell.platform == platform && strings.EqualFold(cell.roomID, strings.TrimSpace(roomID))
	cell.releaseStreamOnly()
	cell.stopDanmaku()

	if channelID == "" {
		if sub, ok := l.isChannelSubscribed(platform, roomID); ok {
			channelID = sub.ID
			if anchor == "" {
				anchor = sub.Name
			}
		}
	}

	cell.channelID = channelID
	cell.platform = platform
	cell.roomID = strings.TrimSpace(roomID)
	cell.realRoomID = ""
	if title != "" || !sameRoom {
		cell.title = title
	}
	if anchor != "" || !sameRoom {
		cell.anchor = anchor
	}
	if cover != "" || !sameRoom {
		cell.coverURL = cover
	}
	if !sameRoom {
		cell.category = ""
		cell.state = livepkg.StateUnknown
		cell.plan = livepkg.StreamPlan{}
		cell.hasPlan = false
		cell.qualityID = ""
		cell.lineID = ""
		cell.activeURL = ""
		cell.activeProto = ""
		cell.fallbackStage = 0
		cell.forceFlvFallback = false
		cell.dm = dmField{}
		cell.bullets = nil
		cell.messages = nil
		cell.chatList = ui.ListState{}
		cell.chatDraft = ""
	}
	cell.errMsg = ""
	cell.paused = false
	cell.pausedAt = time.Time{}
	cell.pauseSuspended = false
	cell.occludedSince = time.Time{}
	cell.occludedSuspended = false
	cell.startedAt = a.clockNow()
	cell.menuOpen = ""

	a.recordItem(hub.Item{
		Source:    hub.Live,
		ID:        liveEncodeHubID(cell.platform, cell.roomID),
		Title:     firstNonEmptyStr(cell.title, cell.anchor, livePlatformLabel(cell.platform)+" "+cell.roomID),
		Author:    cell.anchor,
		Cover:     cell.coverURL,
		Live:      true,
		WatchedAt: a.clockNow(),
	})

	a.liveLoadCellStream(slotIdx, false)
	a.liveConnectCellDanmaku(slotIdx)
}

func buildLiveStreamCandidates(plan livepkg.StreamPlan, minStage int, forceFlvFallback bool) []liveStreamCand {
	var out []liveStreamCand
	seen := map[string]bool{}
	add := func(stage int, proto, u string) {
		u = strings.TrimSpace(u)
		if u == "" || stage < minStage || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, liveStreamCand{stage: stage, proto: proto, url: u})
	}
	startPrimary := !forceFlvFallback || strings.TrimSpace(plan.FlvFallbackURL) == ""
	if startPrimary {
		add(0, "FLV", plan.FlvURL)
	}
	add(1, "FLV", plan.FlvFallbackURL)
	add(2, "HLS", plan.HlsURL)
	if len(out) == 0 {
		for _, ln := range plan.Lines {
			if ln.Active && ln.URL != "" {
				proto := "FLV"
				if strings.EqualFold(ln.Protocol, "hls") || strings.Contains(strings.ToLower(ln.URL), ".m3u8") {
					proto = "HLS"
				}
				add(0, proto, ln.URL)
			}
		}
	}
	return out
}

func (a *app) openLiveStreamDefault(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
	return a.openBiliLiveDefault(ctx, rawURL, opts, native)
}

func (a *app) liveLoadCellStream(slotIdx int, resetFallback bool) {
	l := a.ensureLive()
	svc := l.service()
	if slotIdx < 0 || slotIdx >= len(l.cells) || svc == nil {
		return
	}
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() {
		return
	}
	if resetFallback {
		cell.forceFlvFallback = false
		cell.fallbackStage = 0
	}
	cell.releaseStreamOnly()
	ctx, cancel := context.WithCancel(context.Background())
	cell.cancel = cancel
	cell.loading = true
	cell.errMsg = ""

	gen := cell.loadGen
	req := livepkg.StreamRequest{
		Platform:     cell.platform,
		RoomID:       cell.roomID,
		QualityID:    cell.qualityID,
		LineID:       cell.lineID,
		AutoHighest:  cell.qualityID == "" && l.autoHighest,
		SupportsHEVC: !cell.forceFlvFallback,
	}
	forceFallback := cell.forceFlvFallback
	hc := l.mediaClient
	native := a.win != nil && media.NativeAvailable
	openFn := a.openLiveStream
	if openFn == nil {
		openFn = a.openLiveStreamDefault
	}

	go func() {
		rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
		plan, err := svc.ResolveStream(rctx, req)
		rcancel()

		var (
			pl     players
			picked liveStreamCand
		)
		if err == nil && plan.State != livepkg.StateOffline {
			cands := buildLiveStreamCandidates(plan, 0, forceFallback)
			if len(cands) == 0 {
				err = fmt.Errorf("当前房间暂无可用直播流")
			} else {
				headers := make(map[string]string, len(plan.Headers)+2)
				for k, v := range plan.Headers {
					headers[k] = v
				}
				if plan.Referer != "" && headers["Referer"] == "" {
					headers["Referer"] = plan.Referer
				}
				if headers["User-Agent"] == "" {
					headers["User-Agent"] = livepkg.DesktopUA
				}
				opts := media.StreamOptions{
					Headers: headers,
					Client:  hc,
				}
				var lastErr error
				for i, cand := range cands {
					if ctx.Err() != nil {
						lastErr = ctx.Err()
						break
					}
					attemptCtx := ctx
					var attemptCancel context.CancelFunc
					if i < len(cands)-1 {
						attemptCtx, attemptCancel = context.WithTimeout(ctx, 10*time.Second)
					}
					p, perr := openFn(attemptCtx, cand.url, opts, native)
					if attemptCancel != nil {
						attemptCancel()
					}
					if perr == nil {
						pl = p
						picked = cand
						lastErr = nil
						break
					}
					lastErr = perr
				}
				err = lastErr
			}
		}

		a.post(func() {
			if a.ml != l || cell.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			cell.loading = false
			cell.cancel = nil
			cancel()

			cell.plan = plan
			cell.hasPlan = true
			if plan.RealRoomID != "" {
				cell.realRoomID = plan.RealRoomID
			}
			if plan.Title != "" {
				cell.title = plan.Title
			}
			if plan.Anchor != "" {
				cell.anchor = plan.Anchor
			}
			if plan.Category != "" {
				cell.category = plan.Category
			}
			if plan.State != "" {
				cell.state = plan.State
			}

			if l.statuses != nil && cell.channelID != "" {
				prev := l.statuses[cell.channelID]
				if plan.Title != "" {
					prev.Title = plan.Title
				}
				if plan.Anchor != "" {
					prev.Anchor = plan.Anchor
				}
				if plan.Category != "" {
					prev.Category = plan.Category
				}
				if plan.State != "" {
					prev.State = plan.State
				}
				prev.Platform = cell.platform
				prev.RoomID = cell.roomID
				prev.CheckedAt = a.clockNow()
				l.statuses[cell.channelID] = prev
			}

			a.recordItem(hub.Item{
				Source:    hub.Live,
				ID:        liveEncodeHubID(cell.platform, cell.roomID),
				Title:     firstNonEmptyStr(cell.title, cell.anchor, livePlatformLabel(cell.platform)+" "+cell.roomID),
				Author:    cell.anchor,
				Cover:     cell.coverURL,
				Live:      true,
				WatchedAt: a.clockNow(),
			})

			if plan.State == livepkg.StateOffline {
				pl.close()
				cell.errMsg = ""
				return
			}
			if err != nil {
				pl.close()
				cell.errMsg = err.Error()
				return
			}

			cell.pl = pl
			cell.activeURL = picked.url
			cell.activeProto = picked.proto
			cell.fallbackStage = picked.stage
			if picked.stage >= 1 && strings.TrimSpace(plan.FlvURL) != "" {
				cell.forceFlvFallback = true
			}
			cell.errMsg = ""
			cell.healthyAt = time.Time{}

			if cell.paused {
				cell.pl.pause()
				return
			}
			volumeNow.Store(a.loudness())
			cell.pl.vp.Play()
			gain, muted := a.liveEffectiveCellGain(l, slotIdx)
			cell.applyVolume(gain, muted)
			if cell.pl.live != nil {
				cell.pl.live.Play()
			}
		})
	}()
}

// liveOpenCellPlanStream opens an already-resolved StreamPlan starting from minStage
// (used for fast pause<=60s resume and runtime HEVC->H.264->HLS decoder error fallback).
func (a *app) liveOpenCellPlanStream(slotIdx int, minStage int) bool {
	l := a.ml
	if l == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return false
	}
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() || !cell.hasPlan {
		return false
	}
	cands := buildLiveStreamCandidates(cell.plan, minStage, cell.forceFlvFallback)
	if len(cands) == 0 {
		return false
	}
	cell.releaseStreamOnly()
	ctx, cancel := context.WithCancel(context.Background())
	cell.cancel = cancel
	cell.loading = true
	cell.errMsg = ""
	gen := cell.loadGen
	plan := cell.plan
	hc := l.mediaClient
	native := a.win != nil && media.NativeAvailable
	openFn := a.openLiveStream
	if openFn == nil {
		openFn = a.openLiveStreamDefault
	}

	go func() {
		headers := make(map[string]string, len(plan.Headers)+2)
		for k, v := range plan.Headers {
			headers[k] = v
		}
		if plan.Referer != "" && headers["Referer"] == "" {
			headers["Referer"] = plan.Referer
		}
		if headers["User-Agent"] == "" {
			headers["User-Agent"] = livepkg.DesktopUA
		}
		opts := media.StreamOptions{Headers: headers, Client: hc}
		var (
			pl      players
			picked  liveStreamCand
			lastErr error
		)
		for i, cand := range cands {
			if ctx.Err() != nil {
				lastErr = ctx.Err()
				break
			}
			attemptCtx := ctx
			var attemptCancel context.CancelFunc
			if i < len(cands)-1 {
				attemptCtx, attemptCancel = context.WithTimeout(ctx, 10*time.Second)
			}
			p, perr := openFn(attemptCtx, cand.url, opts, native)
			if attemptCancel != nil {
				attemptCancel()
			}
			if perr == nil {
				pl = p
				picked = cand
				lastErr = nil
				break
			}
			lastErr = perr
		}

		a.post(func() {
			if a.ml != l || cell.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			cell.loading = false
			cell.cancel = nil
			cancel()
			if lastErr != nil {
				pl.close()
				cell.errMsg = lastErr.Error()
				return
			}
			cell.pl = pl
			cell.activeURL = picked.url
			cell.activeProto = picked.proto
			cell.fallbackStage = picked.stage
			if picked.stage >= 1 && strings.TrimSpace(plan.FlvURL) != "" {
				cell.forceFlvFallback = true
			}
			cell.errMsg = ""
			cell.healthyAt = time.Time{}
			if cell.paused {
				cell.pl.pause()
				return
			}
			volumeNow.Store(a.loudness())
			cell.pl.vp.Play()
			gain, muted := a.liveEffectiveCellGain(l, slotIdx)
			cell.applyVolume(gain, muted)
			if cell.pl.live != nil {
				cell.pl.live.Play()
			}
		})
	}()
	return true
}

func (a *app) liveConnectCellDanmaku(slotIdx int) {
	l := a.ml
	svc := l.service()
	if l == nil || svc == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	cell := &l.cells[slotIdx]
	cell.stopDanmaku()
	if !cell.hasRoom() || !cell.danmakuOn || !l.danmakuOn || cell.occludedSuspended {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cell.wsCancel = cancel
	cell.wsGen++
	gen := cell.wsGen
	cell.wsOnline = false
	cell.wsStatusTxt = "连接中…"
	plat, rid := cell.platform, cell.roomID

	statusCtx := livepkg.WithDanmakuStatus(ctx, func(online bool, err error) {
		if err != nil && ctx.Err() == nil {
			log.Printf("live: danmaku %s:%s disconnected: %v", plat, rid, err)
		}
		a.post(func() {
			if a.ml != l || cell.wsGen != gen || ctx.Err() != nil {
				return
			}
			cell.wsOnline = online
			if online {
				cell.wsStatusTxt = "弹幕已连接"
			} else if err != nil {
				cell.wsStatusTxt = "弹幕重连中…"
			}
		})
	})

	go func() {
		err := svc.ConnectDanmaku(statusCtx, plat, rid, func(msg livepkg.DanmakuMsg) {
			a.post(func() {
				if a.ml != l || cell.wsGen != gen || ctx.Err() != nil {
					return
				}
				if !cell.wsOnline {
					cell.wsOnline = true
					cell.wsStatusTxt = "弹幕已连接"
				}
				a.liveHandleCellDanmaku(slotIdx, msg)
			})
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("live: danmaku %s:%s failed: %v", plat, rid, err)
		}
		a.post(func() {
			if a.ml == l && cell.wsGen == gen {
				cell.wsOnline = false
				if err != nil && ctx.Err() == nil {
					cell.wsStatusTxt = "弹幕未连接"
				} else {
					cell.wsStatusTxt = ""
				}
			}
		})
	}()
}

func (a *app) liveHandleCellDanmaku(slotIdx int, msg livepkg.DanmakuMsg) {
	l := a.ml
	if l == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	txt := strings.TrimSpace(msg.Text)
	if txt == "" {
		return
	}
	cell := &l.cells[slotIdx]
	cell.msgSeq++
	if cell.startedAt.IsZero() {
		cell.startedAt = a.clockNow()
	}
	at := max(0, a.clockNow().Sub(cell.startedAt))
	mode := msg.Mode
	if mode == 0 {
		mode = dmModeScroll
	}

	b := dmBullet{
		At:    at,
		Text:  txt,
		Color: msg.Color,
		Mode:  mode,
		Seq:   cell.msgSeq,
	}
	cell.bullets = append(cell.bullets, b)
	if drop := len(cell.bullets) - liveMaxCellMessages; drop > 0 {
		for _, old := range cell.bullets[:drop] {
			cell.dm.drop(old)
		}
		cell.bullets = slices.Delete(cell.bullets, 0, drop)
		flightDur := cell.dm.flight
		if flightDur <= 0 {
			flightDur = a.dmVideoFlight()
		}
		cell.dm.prune(at, flightDur)
	}

	kind := liveChatMessage
	if msg.SuperChat {
		kind = liveChatSuperChat
	}
	cell.messages = append(cell.messages, liveChatItem{
		Key:   cell.msgSeq,
		Kind:  kind,
		User:  msg.User,
		Badge: livePlatformLabel(cell.platform),
		BadgeColor: uint32(livePlatformColor(cell.platform).R)<<16 |
			uint32(livePlatformColor(cell.platform).G)<<8 |
			uint32(livePlatformColor(cell.platform).B),
		Text:  txt,
		Color: msg.Color,
		Price: float64(msg.Price),
	})
	if len(cell.messages) > liveMaxCellMessages {
		cell.messages = cell.messages[len(cell.messages)-liveMaxCellMessages:]
	}
}

func (a *app) liveCellFly(cell *liveCell, w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
	if cell == nil || cell.startedAt.IsZero() {
		return nil, 0
	}
	t := max(0, a.clockNow().Sub(cell.startedAt)-late)
	return flyDanmakuBullets(a, &cell.dm, cell.bullets, t, w, h, pt)
}

func (a *app) liveSendCellDanmaku(slotIdx int) {
	l := a.ml
	svc := l.service()
	if l == nil || svc == nil || slotIdx < 0 || slotIdx >= len(l.cells) {
		return
	}
	cell := &l.cells[slotIdx]
	txt := strings.TrimSpace(cell.chatDraft)
	if txt == "" || cell.chatSending || !cell.hasRoom() || !svc.CanSendDanmaku(cell.platform) {
		return
	}
	cell.chatSending = true
	plat, rid := cell.platform, cell.roomID

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := svc.SendDanmaku(ctx, plat, rid, txt)
		cancel()
		a.post(func() {
			if a.ml != l {
				return
			}
			cell.chatSending = false
			if err != nil {
				a.toast = "发送弹幕失败：" + err.Error()
				return
			}
			cell.chatDraft = ""
			a.liveHandleCellDanmaku(slotIdx, livepkg.DanmakuMsg{
				Platform: plat,
				User:     "我",
				Text:     txt,
				Color:    0x10b981,
				At:       a.clockNow(),
			})
		})
	}()
}

// --- Frame Lifecycle Tick (Polling, Pause>10s Suspend, Occluded+Muted>8s Suspend, Fallback) ---

func (a *app) liveTick(c *ui.Context) {
	l := a.ml
	if l == nil {
		return
	}
	now := a.clockNow()

	// 1. Background 90s CheckStatuses polling while active and follows non-empty.
	if !l.modeSuspended && l.follows != nil && len(l.follows.List()) > 0 && !l.checking {
		if l.lastCheckAt.IsZero() {
			l.lastCheckAt = now
		}
		elapsed := now.Sub(l.lastCheckAt)
		if elapsed >= liveStatusPollEvery {
			a.liveRefreshStatuses()
		} else if c != nil {
			c.After(liveStatusPollEvery - elapsed)
		}
	}

	// 2. Per-cell resilience and bandwidth-saving state machine.
	for i := range l.cells {
		cell := &l.cells[i]
		if !cell.hasRoom() {
			continue
		}

		// Update non-native stream frames & check runtime decoder/stream errors.
		if s, ok := cell.pl.vp.(*streamPlayer); ok {
			s.update()
		}
		if cell.pl.vp != nil {
			if verr := cell.pl.vp.Err(); verr != nil && !cell.loading {
				// Primary FlvURL (e.g. Huya HEVC) failed before stable healthy playback -> auto-fallback to H.264 FLV, then HLS!
				if cell.healthyAt.IsZero() || now.Sub(cell.healthyAt) < 8*time.Second {
					if cell.fallbackStage == 0 {
						cell.forceFlvFallback = true
					}
					if a.liveOpenCellPlanStream(i, cell.fallbackStage+1) {
						continue
					}
				}
				cell.errMsg = verr.Error()
			} else if cell.pl.vp.Playing() && cell.healthyAt.IsZero() && videoPictureReady(cell.pl.vp) {
				cell.healthyAt = now
			}
		}

		// Manual pause > 10s -> release stream to drop bandwidth/GPU to 0.
		if cell.paused && !cell.pauseSuspended && (cell.pl.vp != nil || cell.loading) {
			if cell.pausedAt.IsZero() {
				cell.pausedAt = now
			}
			wait := livePauseSuspendAfter - now.Sub(cell.pausedAt)
			if wait <= 0 {
				cell.suspendForPause()
			} else if c != nil {
				c.After(wait)
			}
		}

		// Occluded + muted cell > 8s -> suspend stream & danmaku WebSocket until visible or unmuted!
		occluded := a.liveCellIsOccluded(l, i)
		effMuted := a.liveEffectiveCellMuted(l, i)
		if occluded {
			cell.surface.hide()
			cell.surface.player = nil
		}
		if occluded && effMuted && !cell.paused {
			if !cell.occludedSuspended {
				if cell.occludedSince.IsZero() {
					cell.occludedSince = now
				}
				wait := liveOccludeGrace - now.Sub(cell.occludedSince)
				if wait <= 0 {
					cell.suspendForOcclusion()
				} else if c != nil {
					c.After(wait)
				}
			}
		} else {
			cell.occludedSince = time.Time{}
			if cell.occludedSuspended {
				cell.occludedSuspended = false
				if !cell.paused {
					a.liveLoadCellStream(i, false)
					a.liveConnectCellDanmaku(i)
				}
			}
		}
	}
}

// --- Main MyLive View & Multi-Pane Grid ---

func (a *app) liveTopRight(c *ui.Context) {
	l := a.ml
	if l == nil {
		return
	}
	loggedCnt := a.liveLoggedInCount(l)
	btn := ui.ButtonBase(c.Key("live-top-auth")).Height(32).PaddingX(11).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false).Label(tl("直播账号"))
	on := l.auth.open
	btn.Background(onOff(on || btn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, onOff(on || loggedCnt > 0, pal.accent.Alpha(0.5), pal.pillBorder)).Children(func() {
		ui.Icon(c, iconUser).Size(14, 14).TextColor(onOff(loggedCnt > 0, pal.accent, pal.text))
		label := onOff(loggedCnt > 0, fmt.Sprintf("账号 %d/4", loggedCnt), "登录原画")
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
	})
	if btn.Clicked() {
		a.liveOpenAuthDialog(a.liveAuthTarget(l))
	}
}

func (a *app) liveView(c *ui.Context) {
	l := a.ensureLive()
	a.liveEnsureActiveLoaded()

	// Begin/end each cell's independent nativeSurface for this frame.
	// AVPlayerLayer sits below MyGo's UI canvas and only above WebKit WebViews,
	// so pure UI overlays (brandMenu, drag drop-zones, QR auth card) render
	// cleanly over live video without blanking any playing cell.
	modalBlock := a.settingsOpen || a.hubUI.open ||
		a.picViewer.open || a.liveAuthShowsWebView() || (a.dragTrack.on && !a.split.on)
	for i := range l.cells {
		cell := &l.cells[i]
		cell.surface.begin(a.win)
		cell.surface.off = modalBlock || a.liveCellIsOccluded(l, i) || cell.paused && cell.pauseSuspended
	}
	defer func() {
		for i := range l.cells {
			l.cells[i].surface.end()
		}
	}()

	a.liveTick(c)

	hasNativeHole := false
	for i := range l.cells {
		if !l.cells[i].surface.off && nativePlayer(l.cells[i].pl.vp) {
			hasNativeHole = true
			break
		}
	}

	root := ui.Box(c.Key("live-root")).Fill()
	l.drag.watch(root)
	if !hasNativeHole {
		root.Background(pal.bg)
	}
	root.Children(func() {
		if a.theater && a.livePlaying() {
			a.liveStageRow(c, l) // its cells' top bars move the window, as the top bar would
			return
		}
		a.topRight(c)
		ui.Column(c.Key("live-shell")).Fill().Children(func() {
			a.liveTopBar(c, l)
			ui.Box(c).Height(1).Background(pal.hairline)
			ui.Row(c.Key("live-body")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				if !l.sidebarCollapsed {
					a.liveSidebar(c, l)
					ui.Box(c).Width(1).Background(pal.hairline)
				}
				a.liveStageRow(c, l)
			})
		})
	})
	if l.drag.settle() {
		c.Invalidate()
	}
}

func (a *app) liveTopBar(c *ui.Context, l *liveApp) {
	// The buttons at the right (topRight: 账号, the theme, 置顶, 设置) float over
	// the bar: it ends before them, and in a narrow window the layouts show
	// their icons alone.
	w, _ := a.roomSize(c)
	right := float32(8)
	if a.topRightX > 0 {
		right = max(right, w-a.topRightX+8)
	}
	labels := a.topRightX <= 0 || a.topRightX-a.topLeftEnd > 470
	ui.Row(c.Key("live-topbar")).Height(topBarHeight).Padding(0, right, 0, brandBarLeft()).Gap(8).Clip().
		AlignItems(ui.Center).Background(pal.bg).DragWindow().Children(func() {
		a.topLeft(c, "live-top-left", func() {
			a.brandSwitcher(c)

			sbLbl := onOff(l.sidebarCollapsed, "展开订阅栏", "收起订阅栏")
			sbBtn := ui.ButtonBase(c.Key("live-toggle-sidebar")).Size(30, 30).Radius(8).Center().
				FocusRing(false).Label(tl(sbLbl)).Tooltip(tl(sbLbl))
			if !l.sidebarCollapsed || sbBtn.Hovered() {
				sbBtn.Background(onOff(sbBtn.Hovered(), pal.hover, pal.pillBg))
			}
			sbBtn.Children(func() {
				ui.Icon(c, iconSidebar).Size(15, 15).TextColor(onOff(!l.sidebarCollapsed, pal.accent, pal.muted))
			})
			if sbBtn.Clicked() {
				l.sidebarCollapsed = !l.sidebarCollapsed
			}
		})

		// Layout switcher (1x1 / 1x2 / 2x1 / 1+2 / 2x2)
		ui.Row(c.Key("live-layout-group")).Height(32).Padding(3).Gap(2).Radius(9).AlignItems(ui.Center).
			Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
			for _, ly := range allLiveLayouts {
				mode := ly
				active := l.layout == mode
				btn := ui.ButtonBase(c.Key("live-ly:" + string(mode))).Row().Height(24).PaddingX(onOff(labels, float32(8), 6)).Gap(4).Radius(6).
					AlignItems(ui.Center).FocusRing(false).Label(tl(string(mode))).Tooltip(tl(string(mode) + " · " + mode.description()))
				switch {
				case active:
					btn.Background(pal.accent.Alpha(0.2))
				case btn.Hovered():
					btn.Background(pal.hover)
				}
				btn.Children(func() {
					ui.Icon(c, liveLayoutIcon(mode)).Size(14, 14).TextColor(onOff(active, pal.accent, pal.muted))
					if labels {
						ui.Text(c, tl(string(mode))).FontSize(11.5).FontWeight(onOff(active, 700, 500)).
							TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
					}
				})
				if btn.Clicked() {
					a.liveSetLayout(mode)
				}
			}
		})

		if l.layout != liveLayout1x1 && (math.Abs(float64(l.colPct-50)) > 0.5 || math.Abs(float64(l.rowPct-50)) > 0.5) {
			rstBtn := ui.ButtonBase(c.Key("live-ratio-reset")).Height(28).PaddingX(9).Radius(7).Center().
				FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).
				Label(tl("均分比例")).Tooltip(tl("还原分屏比例为 50% (也可双击分隔条)"))
			rstBtn.Children(func() {
				ui.Text(c, tl("均分比例")).FontSize(11.5).TextColor(pal.text).SingleLine()
			})
			if rstBtn.Clicked() {
				l.resetSplitRatios()
			}
		}

		if l.soloSlot >= 0 {
			soloPill := ui.ButtonBase(c.Key("live-solo-clear")).Row().Height(28).PaddingX(10).Gap(5).Radius(14).
				AlignItems(ui.Center).FocusRing(false).
				Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.55)).
				Label(tl("退出独听"))
			soloPill.Children(func() {
				ui.Icon(c, iconHeadphones).Size(13, 13).TextColor(pal.accent)
				ui.Text(c, tl(fmt.Sprintf("独听 #%d", l.soloSlot+1))).FontSize(11.5).FontWeight(700).TextColor(pal.accent).SingleLine()
			})
			if soloPill.Clicked() {
				l.soloSlot = -1
				a.liveApplyVolume()
			}
		}

		// Global Mute; 弹幕 and 互动 are in each cell's bar, at its bottom
		// right, and 分屏 in the brand menu.
		gmLbl := onOff(l.globalMuted, "取消全局静音", "全局静音")
		gmBtn := ui.ButtonBase(c.Key("live-global-mute")).Size(30, 30).Radius(8).Center().FocusRing(false).
			Background(onOff(l.globalMuted, douyinAccent.Alpha(0.18), pal.pillBg)).
			Border(1, onOff(l.globalMuted, douyinAccent.Alpha(0.5), pal.pillBorder)).
			Label(tl(gmLbl)).Tooltip(tl(gmLbl))
		gmBtn.Children(func() {
			ui.Icon(c, onOff(l.globalMuted, iconMuted, iconVolume)).Size(14, 14).
				TextColor(onOff(l.globalMuted, douyinAccent, pal.text))
		})
		if gmBtn.Clicked() {
			l.globalMuted = !l.globalMuted
			a.liveApplyVolume()
		}
	})
}

func (a *app) liveStageRow(c *ui.Context, l *liveApp) {
	ui.Row(c.Key("live-stage-row")).Grow(1).MinWidth(0).MinHeight(0).Padding(6).Gap(6).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c.Key("live-grid-wrap")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			a.liveGridStage(c, l)
			if l.drag.on {
				a.liveStageDropZones(c, l)
			}
		})

		if l.chatOpen {
			slotIdx := l.focusedPlaySlot()
			cell := &l.cells[slotIdx]
			svc := l.service()
			canSend := cell.hasRoom() && svc != nil && svc.CanSendDanmaku(cell.platform)
			readOnly := "当前未打开直播间"
			var signIn func()
			if cell.hasRoom() {
				if cell.platform == livepkg.PlatformBili {
					readOnly = "登录 B 站账号后可直接发送弹幕"
					if !a.livePlatformLoggedIn(l, livepkg.PlatformBili) {
						signIn = func() { a.liveOpenAuthDialog(livepkg.PlatformBili) }
					}
				} else {
					readOnly = "当前平台支持实时接收弹幕"
				}
			}
			title := "直播互动"
			if cell.hasRoom() {
				title = fmt.Sprintf("#%d %s", slotIdx+1, firstNonEmptyStr(cell.anchor, cell.displayTitle()))
			}
			// #1–#4 put the chat on another cell, where more than one plays.
			var tabs func()
			if rooms := l.visibleRoomSlots(); len(rooms) > 1 {
				tabs = func() {
					ui.Row(c.Key("mylive-chat-tabs")).Height(34).PaddingX(12).Gap(6).AlignItems(ui.Center).Children(func() {
						for _, i := range rooms {
							on := i == slotIdx
							t := ui.ButtonBase(c.Key(fmt.Sprintf("mylive-chat-tab-%d", i))).Row().Height(24).PaddingX(8).Gap(5).Radius(12).
								AlignItems(ui.Center).FocusRing(false).Shrink(1).MinWidth(0).
								Background(onOff(on, pal.accent.Alpha(0.18), pal.pillBg)).Border(1, onOff(on, pal.accent.Alpha(0.55), pal.pillBorder)).
								Label(tl(fmt.Sprintf("互动切到画面 %d", i+1))).Tooltip(rawStr(l.cells[i].displayTitle()))
							t.Children(func() {
								livePlatformBadge(c, l.cells[i].platform, 14)
								ui.Text(c, strconv.Itoa(i+1)).FontSize(11.5).FontWeight(700).TextColor(onOff(on, pal.accent, pal.text)).SingleLine()
							})
							if t.Clicked() {
								l.focusedSlot = i
							}
						}
					})
				}
			}
			a.liveChatDrawer(c, liveChatDrawerSpec{
				SubHeader:           tabs,
				ReadOnlyAction:      signIn,
				ReadOnlyActionLabel: "去登录",
				Key:                 fmt.Sprintf("mylive-chat-%d", slotIdx),
				Width:               304,
				Title:               title,
				Connected:           cell.wsOnline,
				StatusText:          cell.wsStatusTxt,
				OnClose:             func() { l.chatOpen = false },
				List:                &cell.chatList,
				Items:               cell.messages,
				CanSend:             func() bool { return canSend },
				OnSend:              func() { a.liveSendCellDanmaku(slotIdx) },
				Draft:               &cell.chatDraft,
				Input:               &cell.chatBox,
				Sending:             cell.chatSending,
				ReadOnlyHint:        readOnly,
			})
		}
	})
}

func (a *app) liveGridStage(c *ui.Context, l *liveApp) {
	vis := l.layout.visibleCount()
	l.colPct = clampLivePct(l.colPct)
	l.rowPct = clampLivePct(l.rowPct)

	if l.maximizedSlot >= 0 && l.maximizedSlot < vis {
		a.liveCellPane(c, l, l.maximizedSlot)
		return
	}

	roomW, roomH := a.roomSize(c)
	stageW := max(300, roomW-onOff(l.sidebarCollapsed, float32(0), 289)-onOff(l.chatOpen, float32(314), 0))
	stageH := max(240, roomH-topBarHeight)
	colLimits := ui.SplitLimits{FirstMin: stageW * 0.2, SecondMin: stageW * 0.2}
	rowLimits := ui.SplitLimits{FirstMin: stageH * 0.2, SecondMin: stageH * 0.2}

	cellFn := func(idx int) func() {
		return func() { a.liveCellPane(c, l, idx) }
	}

	switch l.layout {
	case liveLayout1x2:
		ui.SplitPercent(c.Key("live-split-1x2"), &l.colPct, cellFn(0), cellFn(1)).
			SplitReset(50).SplitLimits(colLimits).Label(tl("左右分屏分隔条")).Fill()
		l.colPct = clampLivePct(l.colPct)

	case liveLayout2x1:
		ui.SplitVerticalPercent(c.Key("live-split-2x1"), &l.rowPct, cellFn(0), cellFn(1)).
			SplitReset(50).SplitLimits(rowLimits).Label(tl("上下分屏分隔条")).Fill()
		l.rowPct = clampLivePct(l.rowPct)

	case liveLayout1Plus2:
		rightStack := func() {
			ui.SplitVerticalPercent(c.Key("live-split-1p2-row"), &l.rowPct, cellFn(1), cellFn(2)).
				SplitReset(50).SplitLimits(rowLimits).Label(tl("副屏上下分隔条")).Fill()
		}
		ui.SplitPercent(c.Key("live-split-1p2-col"), &l.colPct, cellFn(0), rightStack).
			SplitReset(50).SplitLimits(colLimits).Label(tl("主副屏左右分隔条")).Fill()
		l.colPct = clampLivePct(l.colPct)
		l.rowPct = clampLivePct(l.rowPct)

	case liveLayout2x2:
		topRow := func() {
			ui.SplitPercent(c.Key("live-split-2x2-top"), &l.colPct, cellFn(0), cellFn(1)).
				SplitReset(50).SplitLimits(colLimits).Label(tl("上方左右分隔条")).Fill()
		}
		botRow := func() {
			ui.SplitPercent(c.Key("live-split-2x2-bot"), &l.colPct, cellFn(2), cellFn(3)).
				SplitReset(50).SplitLimits(colLimits).Label(tl("下方左右分隔条")).Fill()
		}
		ui.SplitVerticalPercent(c.Key("live-split-2x2-row"), &l.rowPct, topRow, botRow).
			SplitReset(50).SplitLimits(rowLimits).Label(tl("上下行分隔条")).Fill()
		l.colPct = clampLivePct(l.colPct)
		l.rowPct = clampLivePct(l.rowPct)

	default:
		a.liveCellPane(c, l, 0)
	}
}

func (a *app) liveCellPane(c *ui.Context, l *liveApp, slotIdx int) {
	cell := &l.cells[slotIdx]
	vis := l.layout.visibleCount()
	focused := l.focusedSlot == slotIdx
	isSolo := l.soloSlot == slotIdx
	effMuted := a.liveEffectiveCellMuted(l, slotIdx)
	isMax := l.maximizedSlot == slotIdx
	hasRoom := cell.hasRoom()

	paneKey := fmt.Sprintf("live-cell-%d", slotIdx)
	pane := ui.Column(c.Key(paneKey)).Fill().Radius(10).Clip()
	if focused && vis > 1 && !isMax { // which cell the keys, 互动 and the list's clicks go to
		pane.Border(1.5, pal.accent.Alpha(0.75))
	} else {
		pane.Border(1, pal.hairline)
	}
	if cell.surface.off || !nativePlayer(cell.pl.vp) {
		pane.Background(pal.raised)
	}

	pane.Children(func() {
		// 1. Cell Header Bar (focus on click, toggle maximize on double-click)
		head := ui.Row(c.Key(paneKey + "-head")).Height(34).PaddingX(8).Gap(5).AlignItems(ui.Center).
			Background(pal.raised).Cursor(ui.CursorPointer)
		if a.theater && !a.fullScreen() { // 网页全屏 draws no top bar to move the window by
			head.DragWindow()
			// The window's buttons sit over the cells at its top corners.
			padL, padR := a.windowButtonsInset(c, 8)
			atLeft := slotIdx == 0 || isMax
			atRight := isMax || vis == 1 || l.layout == liveLayout2x1 && slotIdx == 0 || l.layout != liveLayout2x1 && slotIdx == 1
			head.Padding(0, onOff(atRight, padR, 8), 0, onOff(atLeft, padL, 8))
		}
		head.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				l.focusedSlot = slotIdx
				if ev.Clicks == 2 && vis > 1 {
					a.liveToggleMaximize(slotIdx)
					return true
				}
			}
			return false
		})
		head.Children(func() {
			// Slot number badge (click toggles solo audio!)
			numBtn := ui.ButtonBase(c.Key(paneKey+"-solo")).Height(20).PaddingX(6).Gap(3).Radius(5).
				AlignItems(ui.Center).FocusRing(false).
				Background(onOff(isSolo, pal.accent, pal.pillBg)).
				Border(1, onOff(isSolo, pal.accent, pal.pillBorder)).
				Label(tl(fmt.Sprintf("独听画面 %d", slotIdx+1))).
				Tooltip(tl(fmt.Sprintf("独听 #%d（快捷键 %d）", slotIdx+1, slotIdx+1)))
			numBtn.Children(func() {
				if isSolo {
					ui.Icon(c, iconHeadphones).Size(10, 10).TextColor(white)
				}
				ui.Text(c, strconv.Itoa(slotIdx+1)).FontSize(11).FontWeight(700).
					TextColor(onOff(isSolo, white, onOff(focused, pal.accent, pal.muted))).SingleLine()
			})
			if numBtn.Clicked() {
				l.focusedSlot = slotIdx
				a.liveToggleSolo(slotIdx)
			}

			if !hasRoom {
				ui.Text(c, tl("空闲画面")).FontSize(12).TextColor(pal.faint).SingleLine().Grow(1)
				if vis > 1 {
					maxLbl := onOff(isMax, "还原网格", "放大画面")
					if iconButton(c.Key(paneKey+"-max-empty"), onOff(isMax, iconShrink, iconExpand), 13, pal.muted, maxLbl).Clicked() {
						a.liveToggleMaximize(slotIdx)
					}
				}
				return
			}

			livePlatformBadge(c, cell.platform, 18).Tooltip(tl(livePlatformLabel(cell.platform)))

			rawText(c, cell.displayTitle()).FontSize(12).FontWeight(600).TextColor(pal.strong).
				SingleLine().Grow(1).Shrink(1).MinWidth(32)

			// Subscribe quick button if not yet in follows
			if _, subbed := l.isChannelSubscribed(cell.platform, cell.roomID); !subbed {
				subBtn := ui.ButtonBase(c.Key(paneKey+"-sub")).Height(20).PaddingX(6).Radius(5).Center().
					FocusRing(false).Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.5)).
					Label(tl("订阅"))
				subBtn.Children(func() {
					ui.Text(c, tl("订阅")).FontSize(10.5).FontWeight(600).TextColor(pal.accent).SingleLine()
				})
				if subBtn.Clicked() {
					l.focusedSlot = slotIdx
					a.liveSubscribeCell(slotIdx)
				}
			}

			// Quality menu trigger
			if len(cell.plan.Qualities) > 0 {
				a.liveCellQualityMenu(c, l, slotIdx, paneKey)
			}

			// Line menu trigger (shown directly in single-pane / maximized header)
			if len(cell.plan.Lines) > 1 && (vis == 1 || isMax) {
				a.liveCellLineMenu(c, l, slotIdx, paneKey)
			}

			// Mute & Volume popover, in every layout: a mix of the cells' sounds
			a.liveCellVolumeControl(c, l, slotIdx, paneKey, effMuted, true)

			// A side cell to the main one's place, the main one to its place
			if vis > 1 && slotIdx > 0 && !isMax {
				if iconButton(c.Key(paneKey+"-swap"), iconSwap, 13, pal.muted, "与主画面互换").
					Tooltip(tl("与 #1 主画面互换位置，不重新缓冲")).Clicked() {
					a.liveSwapCells(0, slotIdx)
				}
			}

			// Reload stream
			if iconButton(c.Key(paneKey+"-reload"), iconRefresh, 13, pal.muted, "刷新画面").
				Tooltip(tl("重新连接直播流 (R)")).Clicked() {
				l.focusedSlot = slotIdx
				a.liveReloadCell(slotIdx)
			}

			// Maximize / Restore
			if vis > 1 {
				maxLbl := onOff(isMax, "还原网格", "放大画面")
				if iconButton(c.Key(paneKey+"-max"), onOff(isMax, iconShrink, iconExpand), 13, pal.muted, maxLbl).
					Tooltip(tl(maxLbl)).Clicked() {
					a.liveToggleMaximize(slotIdx)
				}
			}

			// Clear slot
			if iconButton(c.Key(paneKey+"-close"), iconClose, 13, pal.muted, "关闭画面").
				Tooltip(tl("关闭该画面直播")).Clicked() {
				a.liveCloseCell(slotIdx)
			}
		})

		ui.Box(c).Height(1).Background(pal.hairline)

		// 2. Cell Video Stage (clicking selects focus WITHOUT unintended pause!)
		stage := ui.Box(c.Key(paneKey + "-stage")).Grow(1).MinHeight(0).Clip()
		// A click focuses the cell, not pausing it; a double click makes it
		// the whole stage (网页全屏 with one cell), the wheel turns its sound.
		stage.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				l.focusedSlot = slotIdx
				if ev.Clicks == 2 && hasRoom {
					if vis > 1 {
						a.liveToggleMaximize(slotIdx)
					} else {
						a.toggleTheater()
					}
					return true
				}
			}
			if d, ok := wheelVolume(ev); ok && hasRoom {
				a.liveNudgeCellVolume(slotIdx, d)
				return true
			}
			return false
		})
		if hasRoom {
			stage.ContextMenu(func(m *ui.Menu) { a.liveCellMenu(m, slotIdx) })
		}
		bounds := stage.Bounds()
		px, py, over := stage.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-52
		pinned := cell.paused || cell.menuOpen != "" || overBar || cell.state == livepkg.StateOffline
		wantControls, hideIn := cell.hud.want(string(cell.platform)+":"+cell.roomID, c.Now(), px, py, over, pinned)
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := stage.AnimateTo("live-ctrl-alpha", onOff(wantControls, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})
		pipSlot, _ := a.livePipCell()
		inPip := hasRoom && pipSlot == slotIdx

		stageBg := pal.bg
		if hasRoom {
			stageBg = ui.RGB(10, 12, 18)
		}
		stage.Children(func() {
			cell.surface.background(c, stageBg)

			if !hasRoom {
				a.liveEmptyCellStage(c, l, slotIdx)
				return
			}

			// Optional cover backdrop when stream has no pixel surface yet (loading, paused-suspended, offline, or headless mock player).
			showCover := cell.pl.vp == nil || !hasRenderedVideoSurface(cell.pl.vp) || cell.pauseSuspended || cell.state == livepkg.StateOffline
			if showCover && cell.coverURL != "" && l.img != nil {
				if bmp := l.img.getSized(cell.coverURL, coverEdge); bmp != nil {
					alpha := float32(0.55)
					if cell.pl.vp != nil && !cell.paused && !cell.loading && cell.state == livepkg.StateLive {
						alpha = 0.94
					}
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Opacity(alpha)
				}
			}

			if inPip { // playing in 小窗: its cover here, and a way back
				var cover *ui.Bitmap
				if cell.coverURL != "" && l.img != nil {
					cover = l.img.getSized(cell.coverURL, coverEdge)
				}
				a.inPip(c, cover)
				return
			}
			if cell.pl.vp != nil {
				fit := onOff(cell.isCover(), ui.Cover, ui.Contain)
				cell.surface.video(c, cell.pl.vp, cell.isCover(), stage, 0).Fill().Fit(fit)
			} else if cell.state == livepkg.StateLive && !cell.loading && cell.errMsg == "" && !cell.paused {
				// Rich broadcast stage backdrop when live plan succeeded without an attached OS decoder (e.g. headless render).
				pCol := livePlatformColor(cell.platform)
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
					Gradient(pCol.Alpha(0.22), ui.RGBA(8, 10, 16, 0.92), 145)
			}

			// Flying colored danmaku overlay
			if l.danmakuOn && cell.danmakuOn && !a.clear && cell.state != livepkg.StateOffline && !cell.paused {
				ui.Box(c.Key(paneKey + "-dm-wrap")).Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough().Children(func() {
					a.danmakuLayer(c, fmt.Sprintf("mylive-dm-%d", slotIdx), true, func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
						return a.liveCellFly(cell, w, h, late, pt)
					})
				})
			}

			// Top-left LIVE status & category overlay pill: a paused or
			// offline one stays, LIVE goes with the bar.
			badge := ui.Row(c.Key(paneKey + "-badge")).Absolute().Top(8).Left(8).Gap(6).AlignItems(ui.Center).PassThrough()
			if cell.state != livepkg.StateOffline && !cell.paused {
				badge.Opacity(alpha)
			}
			badge.Children(func() {
				switch {
				case cell.state == livepkg.StateOffline:
					ui.Row(c).Height(20).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.68)).Children(func() {
						ui.Text(c, tl("未开播")).FontSize(10.5).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.8)).SingleLine()
					})
				case cell.paused:
					ui.Row(c).Height(20).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.68)).Children(func() {
						txt := onOff(cell.pauseSuspended, "已暂停 · 省流待机", "已暂停")
						ui.Text(c, tl(txt)).FontSize(10.5).FontWeight(600).TextColor(white).SingleLine()
					})
				default:
					liveTxt := "LIVE"
					if cell.fallbackStage == 1 {
						liveTxt = "LIVE · H.264"
					} else if cell.activeProto != "" {
						liveTxt = "LIVE · " + cell.activeProto
					}
					ui.Row(c).Height(20).PaddingX(7).Gap(4).Radius(4).AlignItems(ui.Center).Background(livePlatformColor(cell.platform)).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(white)
						rawText(c, liveTxt).FontSize(9.5).FontWeight(800).TextColor(white).SingleLine()
					})
				}
				if cell.category != "" {
					ui.Row(c).Height(20).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
						rawText(c, cell.category).FontSize(10.5).TextColor(ui.RGBA(255, 255, 255, 0.9)).SingleLine()
					})
				}
			})

			// Center state overlays: Loading / Offline / Error / Paused Resume Button
			switch {
			case cell.loading:
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).PassThrough().Children(func() {
					ui.Spinner(c).Size(24, 24).TextColor(white).Label(tl("正在连接直播流"))
					ui.Text(c, tl("正在连接纯净直连流…")).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.86))
				})
			case cell.state == livepkg.StateOffline:
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).Padding(16).Children(func() {
					ui.Text(c, tl("主播当前未开播")).FontSize(14).FontWeight(600).TextColor(white)
					if ui.Button(c.Key(paneKey+"-check-again"), tl("重新检测")).Clicked() {
						l.focusedSlot = slotIdx
						a.liveReloadCell(slotIdx)
					}
				})
			case cell.errMsg != "":
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).Padding(16).Children(func() {
					ui.Text(c, tl("直播流连接失败")).FontSize(13.5).FontWeight(600).TextColor(white)
					rawText(c, cell.errMsg).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.78)).TextAlign(ui.Center).MaxLines(3)
					ui.Row(c).Gap(8).Children(func() {
						if ui.Button(c.Key(paneKey+"-retry"), tl("重试连接")).Clicked() {
							l.focusedSlot = slotIdx
							a.liveReloadCell(slotIdx)
						}
						if !a.livePlatformLoggedIn(l, cell.platform) {
							if ui.Button(c.Key(paneKey+"-err-login"), tl("账号登录")).Clicked() {
								a.liveOpenAuthDialog(cell.platform)
							}
						}
					})
				})
			case cell.paused:
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Children(func() {
					playBtn := ui.ButtonBase(c.Key(paneKey+"-center-play")).Size(52, 52).Radius(26).Center().
						FocusRing(false).Background(ui.RGBA(0, 0, 0, 0.62)).Border(1, ui.RGBA(255, 255, 255, 0.25)).
						Label(tl("继续播放"))
					playBtn.Children(func() {
						ui.Icon(c, iconPlay).Size(22, 22).TextColor(white)
					})
					if playBtn.Clicked() {
						l.focusedSlot = slotIdx
						a.liveToggleCellPlay(slotIdx)
					}
				})
			}

			// The bar, as the other players': at the bottom, gone 2.5 s after
			// the pointer stops. 弹幕 and 互动 are at its right, 互动 last, at
			// the cell's bottom right, where the hand already is.
			if alpha > 0.01 || wantControls {
				a.liveCellBar(c, l, slotIdx, paneKey, bounds.W, alpha, wantControls)
			}
		})
	})
}

// liveCellBar is a cell's bar, at its bottom over the picture as the other
// players' bars are: play, 弹 and its settings at the left; 线路, 适应/铺满,
// 小窗, 网页全屏 and 互动 at the right, 互动 at the very corner. A cell w
// wide under 380 drops the settings and 适应, and 互动 its word.
func (a *app) liveCellBar(c *ui.Context, l *liveApp, slotIdx int, paneKey string, w, alpha float32, want bool) {
	cell := &l.cells[slotIdx]
	vis := l.layout.visibleCount()
	isMax := l.maximizedSlot == slotIdx
	live := cell.state != livepkg.StateOffline
	narrow := w < 380
	pipSlot, _ := a.livePipCell()
	inPip := pipSlot == slotIdx
	bar := ui.Row(c.Key(paneKey+"-hud")).Absolute().Left(0).Right(0).Bottom(0).Height(44).PaddingX(8).Gap(2).
		AlignItems(ui.Center).Opacity(alpha).Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.68), 180)
	if !want {
		bar.PassThrough()
	}
	bar.Children(func() {
		if live {
			if iconButton(c.Key(paneKey+"-pp"), onOff(cell.paused, iconPlay, iconPause), 15, white, onOff(cell.paused, "继续播放", "暂停播放")).Clicked() {
				l.focusedSlot = slotIdx
				a.liveToggleCellPlay(slotIdx)
			}
			dmOn := l.danmakuOn && cell.danmakuOn
			if chip(c.Key(paneKey+"-dm-tog"), "弹", dmOn).Label(tl(onOff(dmOn, "关闭本窗弹幕", "开启本窗弹幕"))).
				Tooltip(tl(onOff(dmOn, "关闭本窗弹幕 (B)", "开启本窗弹幕 (B)"))).Clicked() {
				a.liveToggleCellDanmaku(slotIdx)
			}
			if !narrow {
				open := cell.menuOpen == "dmset"
				a.danmakuSettingsButton(c, paneKey+"-dm-set", &open, func() { l.focusedSlot = slotIdx })
				switch {
				case open:
					cell.menuOpen = "dmset"
				case cell.menuOpen == "dmset":
					cell.menuOpen = ""
				}
			}
		}
		ui.Box(c).Grow(1)
		if live && !inPip {
			// 线路 is in the cell's top bar alone on the stage or made big.
			if len(cell.plan.Lines) > 1 && vis > 1 && !isMax {
				a.liveCellLineMenu(c, l, slotIdx, paneKey+"-hud")
			}
			if !narrow {
				fitLbl := onOff(cell.isCover(), "适应画面", "铺满去黑边")
				if chip(c.Key(paneKey+"-fit"), onOff(cell.isCover(), "铺满", "适应"), cell.isCover()).Label(tl(fitLbl)).Tooltip(tl(fitLbl)).Clicked() {
					l.focusedSlot = slotIdx
					cell.videoFit = onOff(cell.isCover(), "contain", "cover")
				}
			}
		}
		if live {
			if iconButton(c.Key(paneKey+"-pip"), iconPip, 15, onOff(inPip, vid.accent, white), onOff(inPip, "关闭小窗", "小窗 (P)")).Clicked() {
				a.liveTogglePip(slotIdx)
			}
			theater := a.theater && !a.fullScreen()
			if iconButton(c.Key(paneKey+"-theater"), onOff(theater, iconUnfill, iconFillWindow), 15, white, onOff(theater, "退出网页全屏 (Y)", "网页全屏 (Y)")).Clicked() {
				l.focusedSlot = slotIdx
				a.toggleTheater()
			}
		}
		chatHere := l.chatOpen && l.focusedPlaySlot() == slotIdx
		chatLbl := onOff(chatHere, "收起互动栏 (X)", "互动：看弹幕、发弹幕 (X)")
		b := ui.ButtonBase(c.Key(paneKey + "-chat")).Row().Height(26).PaddingX(onOff(narrow, float32(7), 10)).Gap(5).Radius(13).
			AlignItems(ui.Center).FocusRing(false).Label(tl(onOff(chatHere, "收起互动栏", "互动"))).Tooltip(tl(chatLbl))
		switch {
		case chatHere:
			b.Background(pal.accent)
		case b.Hovered():
			b.Background(ui.RGBA(255, 255, 255, 0.24))
		default:
			b.Background(ui.RGBA(255, 255, 255, 0.14))
		}
		b.Children(func() {
			ui.Icon(c, iconComment).Size(13, 13).TextColor(white)
			if !narrow {
				ui.Text(c, tl("互动")).FontSize(12).FontWeight(600).TextColor(white).SingleLine()
			}
		})
		if b.Clicked() {
			a.liveChatFor(slotIdx)
		}
	})
}

// liveCellMenu is a cell's right-click menu: what its bars do, and what
// they have no room for (画质, 线路, 互换, 复制链接).
func (a *app) liveCellMenu(m *ui.Menu, slotIdx int) {
	l := a.ensureLive()
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() {
		return
	}
	vis := l.layout.visibleCount()
	isMax := l.maximizedSlot == slotIdx
	pipSlot, _ := a.livePipCell()
	if m.Item(tl(onOff(cell.paused, "继续播放", "暂停播放"))).Chosen() {
		l.focusedSlot = slotIdx
		a.liveToggleCellPlay(slotIdx)
	}
	if m.Item(tl("刷新画面")).Shortcut(0, ui.KeyR).Chosen() {
		l.focusedSlot = slotIdx
		a.liveReloadCell(slotIdx)
	}
	m.Separator()
	if m.Item(tl("独听这一格")).Checked(l.soloSlot == slotIdx).Chosen() {
		l.focusedSlot = slotIdx
		a.liveToggleSolo(slotIdx)
	}
	if m.Item(tl("本窗弹幕")).Checked(l.danmakuOn && cell.danmakuOn).Shortcut(0, ui.KeyB).Chosen() {
		a.liveToggleCellDanmaku(slotIdx)
	}
	if m.Item(tl("全部弹幕")).Checked(l.danmakuOn).Chosen() {
		a.liveSetAllDanmaku(!l.danmakuOn)
	}
	if m.Item(tl("互动")).Checked(l.chatOpen && l.focusedPlaySlot() == slotIdx).Shortcut(0, ui.KeyX).Chosen() {
		a.liveChatFor(slotIdx)
	}
	if m.Item(tl("小窗播放")).Checked(pipSlot == slotIdx).Shortcut(0, ui.KeyP).Chosen() {
		a.liveTogglePip(slotIdx)
	}
	if len(cell.plan.Qualities) > 1 {
		m.Submenu(tl("画质"), func(m *ui.Menu) {
			for _, q := range cell.plan.Qualities {
				label := q.Label
				if q.Locked {
					label += " · 扫码解锁"
				}
				if m.Item(rawStr(label)).Radio(q.Active).Chosen() {
					a.livePickQuality(slotIdx, q)
				}
			}
		})
	}
	if len(cell.plan.Lines) > 1 {
		m.Submenu(tl("线路"), func(m *ui.Menu) {
			for _, ln := range cell.plan.Lines {
				if m.Item(rawStr(ln.Label)).Radio(ln.Active && cell.fallbackStage == 0).Chosen() {
					cell.lineID = ln.ID
					a.liveLoadCellStream(slotIdx, true)
				}
			}
		})
	}
	m.Separator()
	if vis > 1 && slotIdx > 0 && !isMax && m.Item(tl("与 #1 主画面互换")).Chosen() {
		a.liveSwapCells(0, slotIdx)
	}
	if vis > 1 && m.Item(tl(onOff(isMax, "还原网格", "放大画面"))).Chosen() {
		a.liveToggleMaximize(slotIdx)
	}
	if m.Item(tl("复制直播间链接")).Chosen() {
		a.biliCopy(livepkg.CanonicalURL(cell.platform, cell.roomID), "已复制直播间链接")
	}
	if m.Item(tl("关闭画面")).Danger().Chosen() {
		a.liveCloseCell(slotIdx)
	}
}

// livePickQuality plays a cell at quality q; one locked behind signing in
// opens that platform's 扫码 instead.
func (a *app) livePickQuality(slotIdx int, q livepkg.Quality) {
	l := a.ensureLive()
	cell := &l.cells[slotIdx]
	cell.menuOpen = ""
	if q.Locked {
		a.liveOpenAuthDialog(cell.platform)
		return
	}
	cell.qualityID = q.ID
	a.liveLoadCellStream(slotIdx, false)
}

// liveCloseCell stops a cell and empties it, and what pointed at it.
func (a *app) liveCloseCell(slotIdx int) {
	l := a.ensureLive()
	if l.pipSlot == slotIdx {
		a.liveClosePip()
	}
	l.cells[slotIdx].clearRoom()
	if l.maximizedSlot == slotIdx {
		l.maximizedSlot = -1
	}
	if l.soloSlot == slotIdx {
		l.soloSlot = -1
		a.liveApplyVolume()
	}
}

func hasRenderedVideoSurface(p videoPlayer) bool {
	if s, ok := p.(*streamPlayer); ok {
		return s.engine != nil || s.native || s.bitmap != nil
	}
	_, ok := p.(*ui.VideoPlayer)
	return ok
}

func (a *app) liveEmptyCellStage(c *ui.Context, l *liveApp, slotIdx int) {
	ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Padding(20).Gap(8).Children(func() {
		ui.Box(c).Size(38, 38).Radius(19).Center().Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
			ui.Icon(c, iconLive).Size(18, 18).TextColor(pal.muted)
		})
		ui.Text(c, tl(fmt.Sprintf("画面 #%d 待播放", slotIdx+1))).FontSize(13.5).FontWeight(600).TextColor(pal.muted)
		ui.Text(c, tl("点击左侧已关注主播，或粘贴直播间链接 / 口令立即开看")).FontSize(11.5).TextColor(pal.faint).TextAlign(ui.Center).MaxLines(2)

		// Offer quick-open pills for up to 3 live followed streamers not currently playing.
		var quick []livepkg.Channel
		for _, ch := range l.filteredChannels() {
			if l.isChannelPlaying(ch) {
				continue
			}
			if st, ok := l.roomStatus(ch); ok && st.State == livepkg.StateLive {
				quick = append(quick, ch)
				if len(quick) == 3 {
					break
				}
			}
		}
		if len(quick) > 0 {
			ui.Row(c).Gap(6).Wrap().Justify(ui.Center).Padding(4, 0, 0, 0).Children(func() {
				for _, qch := range quick {
					ch := qch
					pCol := livePlatformColor(ch.Platform)
					b := ui.ButtonBase(c.Key(fmt.Sprintf("empty-quick-%d-%s", slotIdx, ch.ID))).
						Row().Height(24).PaddingX(9).Gap(4).Radius(12).AlignItems(ui.Center).FocusRing(false).
						Background(pCol.Alpha(0.14)).Border(1, pCol.Alpha(0.45)).Label(rawStr(ch.Name))
					b.Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(ui.Hex("#10b981"))
						rawText(c, ch.Name).FontSize(11.5).FontWeight(600).TextColor(pal.text).SingleLine()
					})
					if b.Clicked() {
						a.livePlayChannelInSlot(slotIdx, ch)
					}
				}
			})
		}
	})
}

func (a *app) liveCellQualityMenu(c *ui.Context, l *liveApp, slotIdx int, paneKey string) {
	cell := &l.cells[slotIdx]
	btn := ui.ButtonBase(c.Key(paneKey+"-qbtn")).Height(20).PaddingX(6).Radius(5).Center().
		FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).Label(tl("切换画质"))
	btn.Children(func() {
		rawText(c, cell.qualityShown()).FontSize(10.5).FontWeight(500).TextColor(pal.text).SingleLine()
	})
	if btn.Clicked() {
		l.focusedSlot = slotIdx
		cell.menuOpen = onOff(cell.menuOpen == "quality", "", "quality")
	}
	open := cell.menuOpen == "quality"
	ui.PopoverBase(c.Key(paneKey+"-qmenu"), btn, &open, func(panel ui.Element) {
		panel.AttachTo(btn, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Padding(5).Gap(2).
			Width(156).Radius(10).Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 24, -6, pal.cardShadow)
		panel.Children(func() {
			for _, q := range cell.plan.Qualities {
				opt := q
				// A locked one is no dead end: it opens the platform's 扫码.
				item := ui.ButtonBase(c.Key(paneKey + "-q:" + opt.ID)).Row().Height(28).PaddingX(8).Gap(6).Radius(6).
					AlignItems(ui.Center).FocusRing(false).Label(rawStr(opt.Label))
				if opt.Active {
					item.Background(pal.accent.Alpha(0.14))
				} else if item.Hovered() {
					item.Background(pal.popoverHover)
				}
				item.Children(func() {
					rawText(c, opt.Label).FontSize(12).FontWeight(onOff(opt.Active, 700, 500)).
						TextColor(onOff(opt.Active, pal.accent, onOff(opt.Locked, pal.muted, pal.text))).Grow(1).SingleLine()
					if opt.Locked {
						ui.Text(c, tl("扫码解锁")).FontSize(10.5).FontWeight(600).TextColor(pal.accent).SingleLine()
					}
					if opt.Active {
						ui.Icon(c, iconCheck).Size(12, 12).TextColor(pal.accent)
					}
				})
				if item.Clicked() {
					a.livePickQuality(slotIdx, opt)
				}
			}
		})
	})
	if !open && cell.menuOpen == "quality" {
		cell.menuOpen = ""
	}
}

func (a *app) liveCellLineMenu(c *ui.Context, l *liveApp, slotIdx int, paneKey string) {
	cell := &l.cells[slotIdx]
	btn := ui.ButtonBase(c.Key(paneKey+"-lbtn")).Height(20).PaddingX(6).Radius(5).Center().
		FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).Label(tl("切换线路"))
	btn.Children(func() {
		rawText(c, cell.lineShown()).FontSize(10.5).FontWeight(500).TextColor(pal.text).SingleLine()
	})
	if btn.Clicked() {
		l.focusedSlot = slotIdx
		cell.menuOpen = onOff(cell.menuOpen == "line", "", "line")
	}
	open := cell.menuOpen == "line"
	ui.PopoverBase(c.Key(paneKey+"-lmenu"), btn, &open, func(panel ui.Element) {
		panel.AttachTo(btn, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Padding(5).Gap(2).
			Width(172).Radius(10).Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 24, -6, pal.cardShadow)
		panel.Children(func() {
			for _, ln := range cell.plan.Lines {
				opt := ln
				item := ui.ButtonBase(c.Key(paneKey + "-ln:" + opt.ID)).Row().Height(28).PaddingX(8).Gap(6).Radius(6).
					AlignItems(ui.Center).FocusRing(false).Label(rawStr(opt.Label))
				if opt.Active && cell.fallbackStage == 0 {
					item.Background(pal.accent.Alpha(0.14))
				} else if item.Hovered() {
					item.Background(pal.popoverHover)
				}
				item.Children(func() {
					rawText(c, opt.Label).FontSize(12).FontWeight(onOff(opt.Active, 700, 500)).
						TextColor(onOff(opt.Active, pal.accent, pal.text)).Grow(1).SingleLine()
					if opt.Active && cell.fallbackStage == 0 {
						ui.Icon(c, iconCheck).Size(12, 12).TextColor(pal.accent)
					}
				})
				if item.Clicked() {
					cell.lineID = opt.ID
					cell.menuOpen = ""
					a.liveLoadCellStream(slotIdx, true)
				}
			}
		})
	})
	if !open && cell.menuOpen == "line" {
		cell.menuOpen = ""
	}
}

func (a *app) liveCellVolumeControl(c *ui.Context, l *liveApp, slotIdx int, paneKey string, effMuted, showPct bool) {
	cell := &l.cells[slotIdx]
	muteLbl := onOff(effMuted, "取消静音", "静音")
	btn := ui.ButtonBase(c.Key(paneKey+"-mute")).Size(22, 22).Radius(5).Center().FocusRing(false).
		Label(tl(muteLbl)).Tooltip(tl(muteLbl + " (M)"))
	if btn.Hovered() {
		btn.Background(pal.hover)
	}
	btn.Children(func() {
		ui.Icon(c, onOff(effMuted, iconMuted, iconVolume)).Size(13, 13).
			TextColor(onOff(effMuted, pal.muted, pal.accent))
	})
	if btn.Clicked() {
		l.focusedSlot = slotIdx
		a.liveToggleCellMute(slotIdx)
	}

	if !showPct {
		return
	}
	volBtn := ui.ButtonBase(c.Key(paneKey + "-vol-pop")).Height(20).PaddingX(4).Radius(4).Center().
		FocusRing(false).Label(tl("调节本窗音量"))
	volBtn.Children(func() {
		pct := int(math.Round(cell.volume * 100))
		if effMuted {
			pct = 0
		}
		ui.Text(c, fmt.Sprintf("%d%%", pct)).FontSize(10).TextColor(pal.faint).SingleLine()
	})
	if volBtn.Clicked() {
		l.focusedSlot = slotIdx
		cell.menuOpen = onOff(cell.menuOpen == "volume", "", "volume")
	}
	open := cell.menuOpen == "volume"
	ui.PopoverBase(c.Key(paneKey+"-vmenu"), volBtn, &open, func(panel ui.Element) {
		panel.AttachTo(volBtn, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Padding(10, 12).
			Width(168).Radius(10).Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 24, -6, pal.cardShadow)
		panel.Children(func() {
			vol := cell.volume
			if ui.Slider(c.Key(paneKey+"-vslider"), &vol, 0, 1).Step(0.05).FillWidth().Label(tl("画面音量")).Changed() {
				cell.volume = vol
				if vol > 0 && cell.muted {
					cell.muted = false
					if l.soloSlot >= 0 && l.soloSlot != slotIdx {
						l.soloSlot = -1
					}
				}
				a.liveApplyVolume()
			}
		})
	})
	if !open && cell.menuOpen == "volume" {
		cell.menuOpen = ""
	}
}

// --- Cross-Mode Split Side Pane Integration (split.go & split_picker.go) ---

func (a *app) liveSidePlayback() (sidePlay, bool) {
	l := a.ml
	if l == nil {
		return sidePlay{}, false
	}
	idx := l.focusedPlaySlot()
	cell := &l.cells[idx]
	if !cell.hasRoom() {
		return sidePlay{}, false
	}
	errMsg := cell.errMsg
	if errMsg == "" && cell.pl.vp != nil && cell.pl.vp.Err() != nil {
		errMsg = cell.pl.vp.Err().Error()
	}
	var qualities func() []sideOption
	if len(cell.plan.Qualities) > 1 {
		qs := append([]livepkg.Quality(nil), cell.plan.Qualities...)
		labels := make([]string, len(qs))
		cur := 0
		for i, q := range qs {
			labels[i] = q.Label
			if q.Active {
				cur = i
			}
		}
		slotIdx := idx
		qualities = func() []sideOption {
			return sideOptions(labels, cur, func(pick int) {
				if pick >= 0 && pick < len(qs) {
					l.cells[slotIdx].qualityID = qs[pick].ID
					a.liveLoadCellStream(slotIdx, false)
				}
			})
		}
	}
	slotIdx := idx
	return sidePlay{
		vp:        cell.pl.vp,
		title:     cell.displayTitle(),
		err:       errMsg,
		paused:    cell.paused,
		loading:   cell.loading,
		toggle:    func() { a.liveToggleCellPlay(slotIdx) },
		tick:      func() { a.liveTick(nil) },
		live:      true,
		quality:   cell.qualityShown(),
		qualities: qualities,
		dmFly: func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
			return a.liveCellFly(&l.cells[slotIdx], w, h, late, pt)
		},
	}, true
}

func (a *app) liveSplitFeed() ([]hub.Item, bool, string) {
	l := a.ensureLive()
	if !l.initialLoaded {
		a.liveEnsureActiveLoaded()
	}
	channels := l.filteredChannels()
	items := make([]hub.Item, 0, len(channels))
	for _, ch := range channels {
		st, _ := l.roomStatus(ch)
		title := firstNonEmptyStr(st.Title, ch.Name)
		items = append(items, hub.Item{
			Source: hub.Live,
			ID:     liveEncodeHubID(ch.Platform, ch.RoomID),
			Title:  title,
			Author: ch.Name,
			Cover:  st.Cover,
			Live:   true,
		})
	}
	return items, l.checking, l.err
}

// --- Drag-to-Partition Spatial Drop Overlay ---

type liveDropKind uint8

const (
	liveDropSlot0 liveDropKind = iota
	liveDropSlot1
	liveDropSlot2
	liveDropSlot3
	liveDropSplitLeft  // 1x1 -> 1x2, move existing #1 to #2, open dragged in #1
	liveDropSplitRight // 1x1 -> 1x2, keep #1, open dragged in #2
	liveDropSub1Plus2  // expand to 1+2, open dragged in #3 (or #2 if empty)
	liveDropQuad4      // expand to 2x2, open dragged in #4 (or #3 if empty)
)

func (a *app) liveApplyDrop(kind liveDropKind, d liveChanDrag) {
	l := a.ensureLive()
	if !livepkg.IsLivePlatform(d.Platform) || strings.TrimSpace(d.RoomID) == "" {
		return
	}
	l.maximizedSlot = -1

	switch kind {
	case liveDropSlot0:
		a.liveOpenRoomInSlot(0, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropSlot1:
		if l.layout == liveLayout1x1 {
			l.layout = liveLayout1x2
		}
		a.liveOpenRoomInSlot(1, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropSlot2:
		if l.layout.visibleCount() < 3 {
			l.layout = liveLayout1Plus2
		}
		a.liveOpenRoomInSlot(2, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropSlot3:
		l.layout = liveLayout2x2
		a.liveOpenRoomInSlot(3, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropSplitLeft:
		// Shift active #1 stream to right pane (#2), switch to 1x2, and open dragged stream on left (#1).
		c0 := &l.cells[0]
		oldHas := c0.hasRoom()
		oldPlat, oldRoom, oldTitle, oldAnchor, oldCover, oldChanID := c0.platform, c0.roomID, c0.title, c0.anchor, c0.coverURL, c0.channelID
		l.layout = liveLayout1x2
		if oldHas && !(oldPlat == d.Platform && strings.EqualFold(oldRoom, d.RoomID)) {
			a.liveOpenRoomInSlot(1, oldPlat, oldRoom, oldTitle, oldAnchor, oldCover, oldChanID)
		}
		a.liveOpenRoomInSlot(0, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropSplitRight:
		l.layout = liveLayout1x2
		a.liveOpenRoomInSlot(1, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropSub1Plus2:
		l.layout = liveLayout1Plus2
		target := 2
		if !l.cells[1].hasRoom() {
			target = 1
		}
		a.liveOpenRoomInSlot(target, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)

	case liveDropQuad4:
		l.layout = liveLayout2x2
		target := 3
		for _, idx := range []int{1, 2, 3} {
			if !l.cells[idx].hasRoom() {
				target = idx
				break
			}
		}
		a.liveOpenRoomInSlot(target, d.Platform, d.RoomID, d.Title, d.Name, d.Cover, d.ChanID)
	}
}

func (a *app) liveDropZoneCard(c *ui.Context, l *liveApp, key string, kind liveDropKind, icon *ui.SVG, title, subtitle string) ui.Element {
	zone := ui.Column(c.Key(key)).Center().Gap(6).Padding(12).Radius(12)
	v, over := ui.DragOver[liveChanDrag](zone)
	l.drag.see(v, over)
	if dropped, ok := ui.Drop[liveChanDrag](zone); ok {
		a.liveApplyDrop(kind, dropped)
	}
	pCol := livePlatformColor(l.drag.cur.Platform)
	if !livepkg.IsLivePlatform(l.drag.cur.Platform) {
		pCol = pal.accent
	}
	bgAlpha := float32(0.76)
	bdCol := pal.hairline
	bdW := float32(1)
	if over {
		bgAlpha = 0.92
		bdCol = pal.accent
		bdW = 2
	}
	zone.Background(pal.bg.Alpha(bgAlpha)).Border(bdW, bdCol)
	zone.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if icon != nil {
				ui.Icon(c, icon).Size(16, 16).TextColor(onOff(over, pal.accent, pal.muted))
			}
			ui.Text(c, tl(title)).FontSize(13.5).FontWeight(600).TextColor(onOff(over, pal.strong, pal.text)).SingleLine()
		})
		if subtitle != "" {
			rawText(c, subtitle).FontSize(11.5).TextColor(onOff(over, pCol, pal.faint)).SingleLine()
		}
	})
	return zone
}

func (a *app) liveSlotDropSubtitle(l *liveApp, slotIdx int) string {
	if slotIdx >= 0 && slotIdx < len(l.cells) && l.cells[slotIdx].hasRoom() {
		return firstNonEmptyStr(l.cells[slotIdx].anchor, l.cells[slotIdx].title)
	}
	return "空闲分区"
}

func (a *app) liveStageDropZones(c *ui.Context, l *liveApp) {
	overlay := ui.Column(c.Key("live-drop-overlay")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
		Padding(10).Gap(10).ZIndex(60).Background(ui.RGBA(6, 8, 14, 0.42))

	overlay.Children(func() {
		switch {
		case l.layout == liveLayout1x1 && !l.cells[0].hasRoom():
			a.liveDropZoneCard(c, l, "drop-main-empty", liveDropSlot0, iconLive1x1,
				"放入主画面播放", firstNonEmptyStr(l.drag.cur.Name, l.drag.cur.RoomID)).Fill()

		case l.layout == liveLayout1x1:
			// Smart 4-zone spatial partitioner on 1x1: Left split | Center replace | Right split + 1+2 sub-pane!
			ui.Row(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
				a.liveDropZoneCard(c, l, "drop-1x1-left", liveDropSplitLeft, iconLive1x2,
					"左半屏分屏", "自动开启 1x2 左右双屏").Grow(3)
				a.liveDropZoneCard(c, l, "drop-1x1-replace", liveDropSlot0, iconLive1x1,
					"替换主画面 #1", a.liveSlotDropSubtitle(l, 0)).Grow(4)
				ui.Column(c).Grow(3).Gap(10).AlignItems(ui.Stretch).Children(func() {
					a.liveDropZoneCard(c, l, "drop-1x1-right", liveDropSplitRight, iconLive1x2,
						"右半屏分屏", "开启 1x2 双屏同看").Grow(1)
					a.liveDropZoneCard(c, l, "drop-1x1-sub", liveDropSub1Plus2, iconLive1Plus2,
						"主副三屏 (1+2)", "开启右侧副屏分区").Grow(1)
				})
			})

		case l.layout == liveLayout1x2:
			ui.Row(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
				a.liveDropZoneCard(c, l, "drop-1x2-0", liveDropSlot0, iconLive1x2,
					"放入左画面 #1", a.liveSlotDropSubtitle(l, 0)).Grow(1)
				a.liveDropZoneCard(c, l, "drop-1x2-1", liveDropSlot1, iconLive1x2,
					"放入右画面 #2", a.liveSlotDropSubtitle(l, 1)).Grow(1)
			})
			ui.Row(c).Height(74).Gap(10).AlignItems(ui.Stretch).Children(func() {
				a.liveDropZoneCard(c, l, "drop-1x2-to1p2", liveDropSub1Plus2, iconLive1Plus2,
					"扩展为主副三屏 (1+2)", "放入第 3 分区").Grow(1)
				a.liveDropZoneCard(c, l, "drop-1x2-to2x2", liveDropQuad4, iconLive2x2,
					"扩展为四宫格 (2x2)", "开启四分屏同看").Grow(1)
			})

		case l.layout == liveLayout2x1:
			a.liveDropZoneCard(c, l, "drop-2x1-0", liveDropSlot0, iconLive2x1,
				"放入上画面 #1", a.liveSlotDropSubtitle(l, 0)).Grow(1)
			a.liveDropZoneCard(c, l, "drop-2x1-1", liveDropSlot1, iconLive2x1,
				"放入下画面 #2", a.liveSlotDropSubtitle(l, 1)).Grow(1)
			a.liveDropZoneCard(c, l, "drop-2x1-to2x2", liveDropQuad4, iconLive2x2,
				"扩展为四宫格 (2x2)", "放入新分区").Height(68)

		case l.layout == liveLayout1Plus2:
			ui.Row(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
				a.liveDropZoneCard(c, l, "drop-1p2-0", liveDropSlot0, iconLive1Plus2,
					"放入主画面 #1", a.liveSlotDropSubtitle(l, 0)).Grow(1)
				ui.Column(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
					a.liveDropZoneCard(c, l, "drop-1p2-1", liveDropSlot1, iconLive1Plus2,
						"放入右上副屏 #2", a.liveSlotDropSubtitle(l, 1)).Grow(1)
					a.liveDropZoneCard(c, l, "drop-1p2-2", liveDropSlot2, iconLive1Plus2,
						"放入右下副屏 #3", a.liveSlotDropSubtitle(l, 2)).Grow(1)
				})
			})
			a.liveDropZoneCard(c, l, "drop-1p2-to2x2", liveDropSlot3, iconLive2x2,
				"扩展为四宫格 (2x2) · 放入画面 #4", "自动切换四分屏").Height(68)

		default: // 2x2 quad grid
			ui.Row(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
				a.liveDropZoneCard(c, l, "drop-2x2-0", liveDropSlot0, iconLive2x2,
					"画面 #1（左上）", a.liveSlotDropSubtitle(l, 0)).Grow(1)
				a.liveDropZoneCard(c, l, "drop-2x2-1", liveDropSlot1, iconLive2x2,
					"画面 #2（右上）", a.liveSlotDropSubtitle(l, 1)).Grow(1)
			})
			ui.Row(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
				a.liveDropZoneCard(c, l, "drop-2x2-2", liveDropSlot2, iconLive2x2,
					"画面 #3（左下）", a.liveSlotDropSubtitle(l, 2)).Grow(1)
				a.liveDropZoneCard(c, l, "drop-2x2-3", liveDropSlot3, iconLive2x2,
					"画面 #4（右下）", a.liveSlotDropSubtitle(l, 3)).Grow(1)
			})
		}
	})
}
