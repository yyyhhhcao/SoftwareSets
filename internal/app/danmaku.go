package app

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// flight is how long a bullet comment takes to cross the video at 1x speed.
const flight = 8 * time.Second

const dmLanes, dmLanesMax, dmGap = 7, 24, 24 // default/max lanes over the video; px kept between two in a lane

const (
	dmTop, dmLaneH = 14, 30 // default first lane offset and lane height
	dmSize         = 18     // default font size in DIPs
	dmWeightBold   = 700    // Bilibili-style bold default
	dmWeightNormal = 500
	dmAreaDefault  = 0.5 // half screen
)

const (
	dmStrokeThick  = "thick"  // 重墨 (Bilibili default: crisp 8-dir 1px outline + subtle shadow)
	dmStrokeThin   = "thin"   // 描边 (tight 8-dir crisp outline)
	dmStrokeShadow = "shadow" // 45°投影 (crisp rim + 45° drop shadow)
	dmStrokeNone   = "none"   // 无
)

const (
	dmModeScroll  uint8 = 1 // 0 or 1: right-to-left scrolling
	dmModeBottom  uint8 = 4 // bottom-pinned, centered horizontally, stacked upward
	dmModeTop     uint8 = 5 // top-pinned, centered horizontally, stacked downward
	dmPinMaxDwell       = 4 * time.Second
)

// dmBullet is one desktop flying or pinned bullet comment.
type dmBullet struct {
	At    time.Duration
	Text  string
	Color uint32 // 0xRRGGBB; 0 or 0xffffff means default white
	Mode  uint8  // 0 or 1 = right-to-left scroll, 5 = top-pinned, 4 = bottom-pinned
	Seq   uint64 // optional monotonic disambiguator so identical live bullets at the same At never collide in dmField maps
}

func normalizeDanmakuColor(c uint32) uint32 {
	c &= 0xffffff
	if c == 0xffffff {
		return 0
	}
	return c
}

func danmakuFillColor(c uint32) ui.Color {
	c = normalizeDanmakuColor(c)
	if c == 0 {
		return white
	}
	return ui.RGBA(uint8(c>>16), uint8(c>>8), uint8(c), 1)
}

func dmEffectiveMode(mode uint8) uint8 {
	switch mode {
	case dmModeTop, dmModeBottom:
		return mode
	default:
		return 0
	}
}

func (b dmBullet) mapKey() any {
	c := normalizeDanmakuColor(b.Color)
	m := dmEffectiveMode(b.Mode)
	if c == 0 && m == 0 && b.Seq == 0 {
		return dy.Danmaku{At: b.At, Text: b.Text}
	}
	return dmBullet{At: b.At, Text: b.Text, Color: c, Mode: m, Seq: b.Seq}
}

func dmBulletFromKey(k any) dmBullet {
	switch v := k.(type) {
	case dmBullet:
		return v
	case dy.Danmaku:
		return dmBullet{At: v.At, Text: v.Text}
	default:
		return dmBullet{}
	}
}

// danmakuStyle is the user's bullet-comment appearance and crossing speed.
type danmakuStyle struct {
	Speed   float64 // crossing speed multiplier relative to 1x (0.5..1.5)
	Size    float32 // font size in DIPs (12..32)
	Weight  int     // font weight: dmWeightBold (700) or dmWeightNormal (500)
	Stroke  string  // dmStrokeThick, dmStrokeThin, dmStrokeShadow, dmStrokeNone
	Opacity float32 // group opacity (dmMinOpacity..1.0)
	Area    float32 // display height fraction (dmMinArea..1.0)
}

// The sliders' ends (#349): what 弹幕设置 offers past its old steps.
const (
	dmMinSize, dmMaxSize   = 12, 32
	dmMinSpeed, dmMaxSpeed = 0.5, 2
	dmMinOpacity           = 0.1
	dmMinArea              = 0.1
)

var defaultDanmakuStyle = danmakuStyle{
	Speed:   1,
	Size:    dmSize,
	Weight:  dmWeightBold,
	Stroke:  dmStrokeThick,
	Opacity: 1,
	Area:    dmAreaDefault,
}

type dmChoice[T comparable] struct {
	val   T
	label string
}

var (
	dmWeightChoices = []dmChoice[int]{
		{dmWeightBold, "粗体"},
		{dmWeightNormal, "常规"},
	}
	dmStrokeChoices = []dmChoice[string]{
		{dmStrokeThick, "重墨"},
		{dmStrokeThin, "描边"},
		{dmStrokeShadow, "45°投影"},
		{dmStrokeNone, "无"},
	}
)

func normalizeDanmakuStyle(s danmakuStyle) danmakuStyle {
	if math.IsNaN(s.Speed) || math.IsInf(s.Speed, 0) || s.Speed <= 0 {
		s.Speed = defaultDanmakuStyle.Speed
	} else {
		s.Speed = max(dmMinSpeed, min(dmMaxSpeed, s.Speed))
	}
	if s.Size <= 0 {
		s.Size = defaultDanmakuStyle.Size
	} else {
		s.Size = max(dmMinSize, min(dmMaxSize, s.Size))
	}
	switch {
	case s.Weight <= 0, s.Weight >= 600:
		s.Weight = dmWeightBold
	default:
		s.Weight = dmWeightNormal
	}
	switch s.Stroke {
	case dmStrokeThick, dmStrokeThin, dmStrokeShadow, dmStrokeNone:
	default:
		s.Stroke = defaultDanmakuStyle.Stroke
	}
	if s.Opacity <= 0 {
		s.Opacity = defaultDanmakuStyle.Opacity
	} else {
		s.Opacity = max(dmMinOpacity, min(1, s.Opacity))
	}
	if s.Area <= 0 {
		s.Area = defaultDanmakuStyle.Area
	} else {
		s.Area = max(dmMinArea, min(1, s.Area))
	}
	return s
}

func (a *app) danmakuStyle() danmakuStyle {
	return normalizeDanmakuStyle(a.dmStyle)
}

func (a *app) setDanmakuStyle(s danmakuStyle) {
	next := normalizeDanmakuStyle(s)
	if next.Size != a.dmStyle.Size || next.Weight != a.dmStyle.Weight || next.Stroke != a.dmStyle.Stroke {
		a.dmSprites.clear()
	}
	if next.Size != a.dmStyle.Size {
		a.dmBadges = nil
	}
	a.dmStyle = next
}

// playSpeed is the speed chosen for the mode showing.
func (a *app) playSpeed() float64 {
	return a.speedOf(a.mode)
}

// speedOf is the speed chosen for m's videos, each mode its own (#217).
func (a *app) speedOf(m appMode) float64 {
	if int(m) >= modeCount || a.speeds[m] <= 0 {
		return 1
	}
	return a.speeds[m]
}

// dmRealFlight is how long a bullet comment takes to cross the video in wall-clock time.
func (a *app) dmRealFlight() time.Duration {
	return time.Duration(float64(flight) / a.danmakuStyle().Speed)
}

// dmVideoFlight is the video-time span of one crossing, compensated by playback
// speed so 2x playback keeps bullet comments moving at the same readable speed.
func (a *app) dmVideoFlight() time.Duration {
	return time.Duration(float64(a.dmRealFlight()) * a.rate())
}

func (a *app) dmLaneHeight() int {
	return int(math.Round(float64(a.danmakuStyle().Size))) + (dmLaneH - dmSize)
}

func (a *app) dmLaneCount(h float32) int {
	st := a.danmakuStyle()
	if h <= 0 {
		return max(2, min(dmLanesMax, int(math.Round(float64(dmLanes*2)*float64(st.Area)))))
	}
	usable := h*st.Area - dmTop
	if usable <= 0 {
		return 2
	}
	return max(2, min(dmLanesMax, int(usable)/max(1, a.dmLaneHeight())))
}

func dmChoiceLabels[T comparable](choices []dmChoice[T]) []string {
	out := make([]string, len(choices))
	for i, ch := range choices {
		out[i] = ch.label
	}
	return out
}

func dmLabelFor[T comparable](choices []dmChoice[T], val T, fallback string) string {
	for _, ch := range choices {
		if ch.val == val {
			return ch.label
		}
	}
	return fallback
}

func dmValueFor[T comparable](choices []dmChoice[T], label string, fallback T) T {
	for _, ch := range choices {
		if ch.label == label {
			return ch.val
		}
	}
	return fallback
}

// laneTail is the last comment given a lane: when it set off, how wide it was
// then, which sets how fast it flies, and the merged comment it is, if it is
// one, whose count's pill can widen it as it flies.
type laneTail struct {
	at   time.Duration
	w    float32
	g    *dmGroup
	used bool
}

// room is how wide t is now.
func (t laneTail) room() float32 {
	if t.g != nil {
		return t.g.w
	}
	return t.w
}

// keepsClear reports whether a comment setting off at at, tw wide, stays dmGap
// behind t from from on while t is room wide: neither on t's tail nor, being
// faster, catching it up before all of t has gone, every comment crossing w px
// in flightDur.
func (t laneTail) keepsClear(room float32, from, at time.Duration, tw, w float32, flightDur time.Duration) bool {
	if !t.used {
		return true
	}
	sec := float32(flightDur.Seconds())
	v0, v := (w+t.w)/sec, (w+tw)/sec // px a second: wider ones fly faster
	if float32((from-t.at).Seconds())*v0-float32((from-at).Seconds())*v < room+dmGap {
		return false
	}
	gone := (w + room) / v0 // seconds after t set off until all of it has left
	return v <= v0 || (gone-float32((at-t.at).Seconds()))*v <= w-dmGap
}

// pinTail tracks when a stationary top or bottom pinned lane becomes free.
type pinTail struct {
	until time.Duration
	used  bool
}

type dmRepeatKey struct {
	mode uint8
	key  string
}

// dmGroup is a shown bullet comment and the identical ones folded into it:
// how many it stands for, how wide it flies with its count's pill, until when
// repeats fold in, and what set off next behind it in its lane, which a wider
// pill must not run into.
type dmGroup struct {
	d      dmBullet
	n      int
	w      float32
	until  time.Duration
	behind laneTail
}

// dmField is where the bullet comments over a video fly: the lane each took
// as it set off, kept as it flies.
type dmField struct {
	lane         map[any]int // -1: blocked, folded into a repeat, or no room: not shown
	tail         [dmLanesMax]laneTail
	topPin       [dmLanesMax]pinTail
	botPin       [dmLanesMax]pinTail
	own          dy.Danmaku // the user's last sent: shown even when the lanes are full
	ownBullet    dmBullet
	hasOwnBullet bool
	flight       time.Duration // flight duration used when these lanes were computed
	size         float32       // font size used when these lanes were computed
	lanes        int           // active lane count used when these lanes were computed
	merge        bool          // repeats merging when these lanes were computed
	mergeText    bool          // and their counts in 同色括号, which are not as wide as pills
	block        []string      // blocked words when these lanes were computed
	group        map[any]*dmGroup
	repeat       map[dmRepeatKey]*dmGroup // by mode + dmFoldKey: the latest shown, which repeats fold into
	linger       time.Duration            // how long past its flight a merged comment's pill can be on screen
	held         map[any]*dmHeld          // those the pointer held still, until they have flown on and gone
}

// dmPointer is where the pointer is over the comments' layer, when over it.
type dmPointer struct {
	x, y float32
	over bool
}

// dmHeld is a comment the pointer held still: how long it stood, which it
// flies behind its time by, and while it stands now since when.
type dmHeld struct {
	by    time.Duration
	since time.Duration
	still bool
}

// age is how far into its flight b, held as h, is at at.
func (h *dmHeld) age(b dmBullet, at time.Duration) time.Duration {
	if h.still {
		at = h.since
	}
	return at - b.At - h.by
}

func (f *dmField) isOwn(b dmBullet) bool {
	if f.hasOwnBullet && b == f.ownBullet {
		return true
	}
	return b.Seq == 0 && f.own.Text != "" && b.At == f.own.At && b.Text == f.own.Text
}

func (f *dmField) hide(b dmBullet) {
	if f.lane == nil {
		f.lane = map[any]int{}
	}
	f.lane[b.mapKey()] = -1
}

func (f *dmField) drop(b dmBullet) {
	mk := b.mapKey()
	if f.held[mk] != nil {
		return
	}
	delete(f.lane, mk)
	delete(f.group, mk)
}

// prune drops expired entries from lane, group, and repeat so long VODs and
// live streams do not grow dmField maps without bound.
func (f *dmField) prune(at, flightDur time.Duration) {
	if flightDur <= 0 {
		flightDur = flight
	}
	gone := at - flightDur - f.linger
	for k := range f.lane {
		b := dmBulletFromKey(k)
		if b.At <= gone && f.held[k] == nil {
			delete(f.lane, k)
			delete(f.group, k)
		}
	}
	for k := range f.group {
		b := dmBulletFromKey(k)
		if b.At <= gone && f.held[k] == nil {
			delete(f.group, k)
		}
	}
	for k, g := range f.repeat {
		if g.until < at {
			delete(f.repeat, k)
		}
	}
}

// dmFoldKey is what two bullet comments share when they say the same: their
// letters, digits and emoji, any case, so 来了, 来了！ and 来 了~ are one.
func dmFoldKey(text string) string {
	k := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || unicode.Is(unicode.So, r) {
			return unicode.ToLower(r)
		}
		return -1
	}, text)
	if k == "" { // ？？？ is said by itself
		return text
	}
	return k
}

const dmBadgeGap = 5 // px between a merged comment's text and its count

// dmBadge is the pill a merged comment's count is drawn in after its text,
// hotter as more say it: gold, then orange from 10, then Douyin's red from 50.
type dmBadge struct {
	l             *ui.TextLayout // ×12, the × smaller, on one baseline
	lw, lh, w, h  float32        // the text's size; the pill's
	from, to, ink ui.Color
	cv            *ui.Canvas
	scale         float32
	pxW, pxH      int
	bakedNow      time.Time
	bakedPass     uint32
}

type dmBadgeKey struct {
	n    int
	size float32
}

// danmakuBadge is the count n's pill at the style's size, shaped once.
func (a *app) danmakuBadge(n int) *dmBadge {
	size := a.danmakuStyle().Size
	k := dmBadgeKey{n, size}
	if b := a.dmBadges[k]; b != nil {
		return b
	}
	b := &dmBadge{from: ui.Hex("#ffe58a"), to: ui.Hex("#ffc23d"), ink: ui.Hex("#5a3300")}
	switch {
	case n >= 50:
		b.from, b.to, b.ink = ui.Hex("#ff6b8b"), ui.Hex("#fe2c55"), white
	case n >= 10:
		b.from, b.to, b.ink = ui.Hex("#ffb547"), ui.Hex("#ff7a1a"), white
	}
	b.l = ui.ShapeRichText([]ui.Span{
		{Text: "×", Size: size * 0.62, Weight: 800, Italic: true, Color: b.ink},
		{Text: strconv.Itoa(n), Size: size * 0.84, Weight: 900, Italic: true, Color: b.ink},
	}, ui.Font{Size: size * 0.84, Weight: 900}, 0)
	b.lw, b.lh = b.l.Size()
	b.h = size * 1.02
	b.w = b.lw + b.h*0.62
	if a.dmBadges == nil {
		a.dmBadges = map[dmBadgeKey]*dmBadge{}
	} else if len(a.dmBadges) >= dmMaxBadges {
		clear(a.dmBadges)
	}
	a.dmBadges[k] = b
	return b
}

// paint draws the pill at x, centered on a line of text textH tall, from a
// cached canvas so its shadow, gradient, border and text render once per scale.
func (b *dmBadge) paint(p *ui.Painter, x, textH float32, tint ui.Color, now time.Time, pass uint32) {
	scale := painterScale(p)
	dipW := float32(math.Ceil(float64(b.w))) + 2*dmBadgePad
	dipH := float32(math.Ceil(float64(b.h))) + 2*dmBadgePad
	pxW := max(1, int(math.Ceil(float64(dipW*scale))))
	pxH := max(1, int(math.Ceil(float64(dipH*scale))))
	stalePass := b.cv != nil && !now.IsZero() && b.bakedNow.Equal(now) && b.bakedPass < pass
	if b.cv == nil || b.scale != scale || b.pxW != pxW || b.pxH != pxH || stalePass {
		if b.cv == nil || b.pxW != pxW || b.pxH != pxH {
			b.cv = ui.NewCanvas(pxW, pxH)
		}
		b.scale, b.pxW, b.pxH = scale, pxW, pxH
		b.bakedNow, b.bakedPass = now, pass
		b.cv.Draw(p, func(cp *ui.Painter) {
			paintScaled(cp, scale, func() {
				r := ui.Rect{X: dmBadgePad, Y: dmBadgePad, W: b.w, H: b.h}
				cp.Shadow(r, b.h/2, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.5))
				cp.FillGradient(r, ui.LinearGradient{Angle: 90, From: b.from, To: b.to}, b.h/2)
				cp.Stroke(r, ui.RGBA(255, 255, 255, 0.28), b.h/2, 1)
				cp.TextLayout(b.l, r.X+(b.w-b.lw)/2, r.Y+(b.h-b.lh)/2, b.ink)
			})
		})
	}
	dst := ui.Rect{
		X: x + dmBadgeGap - dmBadgePad,
		Y: (textH-b.h)/2 - dmBadgePad,
		W: float32(b.pxW) / scale,
		H: float32(b.pxH) / scale,
	}
	p.ImageRegion(b.cv.Bitmap(), ui.Rect{W: float32(b.pxW), H: float32(b.pxH)}, dst, ui.ImageOptions{Tint: tint})
}

// danmakuWidth is how wide a comment standing for n is, its count with it.
func (a *app) danmakuWidth(text string, n int) float32 {
	w := a.danmakuText(text).w
	switch {
	case n < 2:
	case a.dmMergeText:
		w += dmCountGap + a.danmakuCount(n).w
	default:
		w += dmBadgeGap + a.danmakuBadge(n).w
	}
	return w
}

// dmCountGap is the room between a merged comment and its count in 同色括号.
const dmCountGap = 2

// danmakuCount is a merged comment's count in 同色括号 (#349), as pakku
// writes it: (12) after the text, smaller, in the comment's own white and
// outline rather than a colored pill.
func (a *app) danmakuCount(n int) *dmShaped {
	return a.danmakuTextSized("("+strconv.Itoa(n)+")", a.danmakuStyle().Size*0.72)
}

// danmakuRoom is how wide a comment standing for n flies in its lane: from 2
// on, its pill kept as wide as for 99 (or 999, …), so that its count grows
// digit by digit without the pill running into what follows.
func (a *app) danmakuRoom(text string, n int) float32 {
	if n < 2 {
		return a.danmakuText(text).w
	}
	nines := 99
	for nines < n {
		nines = nines*10 + 9
	}
	return max(a.danmakuWidth(text, n), a.danmakuWidth(text, nines))
}

// dmBlocked reports whether text has one of the user's blocked words.
func (a *app) dmBlocked(text string) bool {
	if len(a.dmBlock) == 0 {
		return false
	}
	text = strings.ToLower(text)
	for _, w := range a.dmBlock {
		if strings.Contains(text, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

// setDanmakuBlock keeps words, trimmed, once each, as the blocked words. It
// always makes a new slice: a dmField compares the one it was laid out with.
func (a *app) setDanmakuBlock(words []string) {
	var out []string
	for _, w := range words {
		w = strings.TrimSpace(w)
		if w != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, w) }) {
			out = append(out, w)
		}
	}
	a.dmBlock = out
}

// dmSetOff decides where b flies or pins as it sets off: -1 when it is not
// shown, for a blocked word, for folding into an identical one still active,
// or for the lanes being full. A folded one keeps its room in a lane empty, so
// merging only takes comments away and never lets in one the lanes had no
// room for.
func (a *app) dmSetOff(f *dmField, b dmBullet, w float32, flightDur, pinDur time.Duration, lanes int) int {
	own := f.isOwn(b)
	if !own && a.dmBlocked(b.Text) {
		f.hide(b)
		return -1
	}
	mode := dmEffectiveMode(b.Mode)
	tw := a.danmakuText(b.Text).w
	place := func() int {
		if mode != 0 {
			return f.placePin(b, pinDur, lanes)
		}
		return f.placeBulletIn(b, tw, w, flightDur, lanes)
	}
	if !f.merge || own {
		return place()
	}
	rk := dmRepeatKey{mode: mode, key: dmFoldKey(b.Text)}
	if g := f.repeat[rk]; g != nil && b.At <= g.until && a.dmFold(f, g, b.At, w, flightDur) {
		place()
		f.hide(b)
		return -1
	}
	l := place()
	if l < 0 {
		return -1
	}
	until := b.At + time.Duration(float64(flightDur)*float64(w/2)/float64(w+tw))
	if mode != 0 {
		until = b.At + pinDur/2
	}
	g := &dmGroup{d: b, n: 1, w: tw, until: until}
	if mode == 0 {
		f.tail[l].g = g
	}
	if f.group == nil {
		f.group = map[any]*dmGroup{}
	}
	if f.repeat == nil {
		f.repeat = map[dmRepeatKey]*dmGroup{}
	}
	f.group[b.mapKey()], f.repeat[rk] = g, g
	return l
}

// dmFold counts one more, said at at, into g, when g's pill can widen as the
// count needs without running into what set off behind it.
func (a *app) dmFold(f *dmField, g *dmGroup, at time.Duration, w float32, flightDur time.Duration) bool {
	room := a.danmakuRoom(g.d.Text, g.n+1)
	if room > g.w {
		if dmEffectiveMode(g.d.Mode) == 0 {
			tw := a.danmakuText(g.d.Text).w
			if b := g.behind; b.used && !(laneTail{at: g.d.At, w: tw, used: true}).keepsClear(room, at, b.at, b.w, w, flightDur) {
				return false
			}
			f.linger = max(f.linger, time.Duration(float64(flightDur)*float64(room-tw)/float64(w+tw)))
		}
		g.w = room
	}
	g.n++
	return true
}

// place assigns d a lane using the default flight duration.
func (f *dmField) place(d dy.Danmaku, tw, w float32) int {
	return f.placeIn(d, tw, w, flight, dmLanes)
}

// placeIn gives a comment setting off at at, tw wide, the topmost lane where it
// keeps clear of the last one: -1 when none, as Douyin's drops a crowd's excess.
func (f *dmField) placeIn(d dy.Danmaku, tw, w float32, flightDur time.Duration, maxLanes int) int {
	return f.placeBulletIn(dmBullet{At: d.At, Text: d.Text}, tw, w, flightDur, maxLanes)
}

func (f *dmField) placeBulletIn(b dmBullet, tw, w float32, flightDur time.Duration, maxLanes int) int {
	if flightDur <= 0 {
		flightDur = flight
	}
	if maxLanes <= 0 {
		maxLanes = dmLanes
	}
	maxLanes = min(maxLanes, dmLanesMax)
	lane := -1
	for i := range maxLanes {
		if t := f.tail[i]; t.keepsClear(t.room(), b.At, b.At, tw, w, flightDur) {
			lane = i
			break
		}
	}
	if lane < 0 && f.isOwn(b) { // the user's own shows anyway, where the last one set off longest ago
		lane = 0
		for i := range maxLanes {
			if f.tail[i].at < f.tail[lane].at {
				lane = i
			}
		}
	}
	if lane >= 0 {
		t := laneTail{at: b.At, w: tw, used: true}
		if g := f.tail[lane].g; g != nil {
			g.behind = t
		}
		f.tail[lane] = t
	}
	if f.lane == nil {
		f.lane = map[any]int{}
	}
	f.lane[b.mapKey()] = lane
	return lane
}

func (f *dmField) placePin(b dmBullet, pinDur time.Duration, maxLanes int) int {
	if pinDur <= 0 {
		pinDur = dmPinMaxDwell
	}
	if maxLanes <= 0 {
		maxLanes = dmLanes
	}
	maxLanes = min(maxLanes, dmLanesMax)
	pins := &f.topPin
	if dmEffectiveMode(b.Mode) == dmModeBottom {
		pins = &f.botPin
	}
	lane := -1
	for i := range maxLanes {
		if p := pins[i]; !p.used || p.until <= b.At {
			lane = i
			break
		}
	}
	if lane < 0 && f.isOwn(b) {
		lane = 0
		for i := range maxLanes {
			if pins[i].until < pins[lane].until {
				lane = i
			}
		}
	}
	if lane >= 0 {
		pins[lane] = pinTail{until: b.At + pinDur, used: true}
	}
	if f.lane == nil {
		f.lane = map[any]int{}
	}
	f.lane[b.mapKey()] = lane
	return lane
}

func dmPinnedLaneY(mode uint8, l, lanes, laneH int, h float32) float32 {
	if mode == dmModeBottom {
		if h > 0 {
			return max(float32(dmTop), h-float32(dmTop+(l+1)*laneH))
		}
		return float32(dmTop + max(0, lanes-1-l)*laneH)
	}
	return float32(dmTop + l*laneH)
}

// dmFlying is a bullet comment where it is at a moment, in the layer, how
// many identical ones it stands for, and whether the pointer holds it still.
type dmFlying struct {
	d      dy.Danmaku
	bullet dmBullet
	x, y   float32
	n      int
	held   bool
}

// flyDanmaku returns the VOD comments of list, in time order, flying at at over
// a video w wide, using the playback-speed-compensated flight duration.
func flyDanmaku[D any](a *app, f *dmField, list []D, key func(D) dy.Danmaku, at time.Duration, w float32) (out []dmFlying, next time.Duration) {
	return flyDanmakuIn(a, f, list, key, at, w, 0, a.dmVideoFlight(), dmPointer{})
}

// flyDanmakuArea returns the VOD comments flying at at over a video w×h,
// sizing the number of lanes to the user's configured display area.
func flyDanmakuArea[D any](a *app, f *dmField, list []D, key func(D) dy.Danmaku, at time.Duration, w, h float32, pt dmPointer) (out []dmFlying, next time.Duration) {
	return flyDanmakuIn(a, f, list, key, at, w, h, a.dmVideoFlight(), pt)
}

// flyDanmakuIn returns the comments of list flying at at over a video w×h.
func flyDanmakuIn[D any](a *app, f *dmField, list []D, key func(D) dy.Danmaku, at time.Duration, w, h float32, flightDur time.Duration, pt dmPointer) (out []dmFlying, next time.Duration) {
	return flyDanmakuBulletsBy(a, f, list, func(item D) dmBullet {
		d := key(item)
		return dmBullet{At: d.At, Text: d.Text}
	}, at, w, h, flightDur, pt)
}

// flyDanmakuBullets returns the colored, scrolling or pinned bullets of list
// active at at over a video w×h, using the playback-speed-compensated duration.
func flyDanmakuBullets(a *app, f *dmField, list []dmBullet, at time.Duration, w, h float32, pt dmPointer) (out []dmFlying, next time.Duration) {
	return flyDanmakuBulletsIn(a, f, list, at, w, h, a.dmVideoFlight(), pt)
}

// flyDanmakuBulletsIn returns the colored, scrolling or pinned bullets of list
// active at at over a video w×h with an explicit crossing duration flightDur.
func flyDanmakuBulletsIn(a *app, f *dmField, list []dmBullet, at time.Duration, w, h float32, flightDur time.Duration, pt dmPointer) (out []dmFlying, next time.Duration) {
	return flyDanmakuBulletsBy(a, f, list, func(b dmBullet) dmBullet { return b }, at, w, h, flightDur, pt)
}

// flyDanmakuBulletsBy returns the comments of list active at at over a video
// w×h, scrolling right-to-left in flightDur (Mode 0/1) or pinned stationary at
// top (Mode 5) / bottom (Mode 4) for min(flightDur, 4s). The one under pt
// stands still while the pointer stays on it; let go, it resumes from there
// (holdUnder). Those held come last, over the rest. next is how long until the
// next one sets off, -1 when none is to come.
func flyDanmakuBulletsBy[D any](a *app, f *dmField, list []D, key func(D) dmBullet, at time.Duration, w, h float32, flightDur time.Duration, pt dmPointer) (out []dmFlying, next time.Duration) {
	next = -1
	if w <= 0 {
		return nil, next
	}
	if flightDur <= 0 {
		flightDur = flight
	}
	pinDur := min(flightDur, dmPinMaxDwell)
	st := a.danmakuStyle()
	lanes := a.dmLaneCount(h)
	merge := !a.dmMergeOff
	if f.flight != flightDur || f.size != st.Size || f.lanes != lanes || f.merge != merge || f.mergeText != a.dmMergeText || !slices.Equal(f.block, a.dmBlock) {
		f.lane, f.group, f.repeat, f.held = nil, nil, nil, nil
		f.tail = [dmLanesMax]laneTail{}
		f.topPin = [dmLanesMax]pinTail{}
		f.botPin = [dmLanesMax]pinTail{}
		f.flight, f.size, f.lanes, f.merge, f.mergeText, f.block = flightDur, st.Size, lanes, merge, a.dmMergeText, a.dmBlock
	}
	laneH := a.dmLaneHeight()
	fly := func(b dmBullet, mk any, l int, age time.Duration) {
		d := dy.Danmaku{At: b.At, Text: b.Text}
		mode := dmEffectiveMode(b.Mode)
		if mode != 0 {
			if age < pinDur {
				tw := a.danmakuText(b.Text).w
				out = append(out, dmFlying{
					d:      d,
					bullet: b,
					x:      (w - tw) / 2,
					y:      dmPinnedLaneY(mode, l, lanes, laneH, h),
					n:      1,
				})
			}
			return
		}
		tw := a.danmakuText(b.Text).w
		x, room := w-float32(age)/float32(flightDur)*(w+tw), tw
		if g := f.group[mk]; g != nil {
			room = g.w
		}
		if x+room > 0 {
			out = append(out, dmFlying{d: d, bullet: b, x: x, y: float32(dmTop + l*laneH), n: 1})
		}
	}
	// list is time-ordered: jump straight to the first comment still in flight.
	from := at - flightDur - f.linger
	start := sort.Search(len(list), func(i int) bool { return key(list[i]).At > from })
	for i := start; i < len(list); i++ {
		b := key(list[i])
		age := at - b.At
		if age < 0 {
			next = -age
			break
		}
		mk := b.mapKey()
		if f.held[mk] != nil { // flies behind its time, below
			continue
		}
		dur := flightDur
		if dmEffectiveMode(b.Mode) != 0 {
			dur = pinDur
		}
		l, ok := f.lane[mk]
		if !ok {
			if age >= dur { // crossed before it was seen: skipped past
				continue
			}
			l = a.dmSetOff(f, b, w, flightDur, pinDur, lanes)
		}
		if l >= 0 {
			fly(b, mk, l, age)
		}
	}
	if len(f.held) > 0 {
		for _, mk := range slices.SortedFunc(maps.Keys(f.held), func(ka, kb any) int {
			x, y := dmBulletFromKey(ka), dmBulletFromKey(kb)
			return cmp.Or(
				cmp.Compare(x.At, y.At),
				cmp.Compare(x.Seq, y.Seq),
				strings.Compare(x.Text, y.Text),
				cmp.Compare(x.Mode, y.Mode),
				cmp.Compare(x.Color, y.Color),
			)
		}) {
			b := dmBulletFromKey(mk)
			hh := f.held[mk]
			dur := flightDur + f.linger
			if dmEffectiveMode(b.Mode) != 0 {
				dur = pinDur
			}
			if age := hh.age(b, at); age >= 0 && age < dur {
				fly(b, mk, f.lane[mk], age)
				continue
			}
			// crossed, or a seek went back before it: on its own time again
			delete(f.held, mk)
			if b.At <= from {
				delete(f.lane, mk)
				delete(f.group, mk)
			}
		}
	}
	for i := range out { // counted now, with the repeats that set off after it this frame
		mk := out[i].bullet.mapKey()
		if g := f.group[mk]; g != nil {
			out[i].n = g.n
			if dmEffectiveMode(out[i].bullet.Mode) != 0 {
				out[i].x = (w - a.danmakuWidth(out[i].bullet.Text, out[i].n)) / 2
			}
		}
	}
	out = f.holdUnder(a, out, pt, at, w, flightDur, pinDur, lanes, laneH)
	if len(f.lane) > dmPruneLaneLimit || len(f.repeat) > dmPruneRepeatLimit {
		f.prune(at, flightDur)
	}
	return out, next
}

// holdUnder holds still the comment of out under pt, keeping the one held
// already while the pointer stays on it, and marks it. One held before lets
// go: it flies on from where it stood, behind its time by how long it stood,
// all the way across. Where one in its lane came up on it as it stood, it
// moves to the nearest lane it flies clear in (fliesClear), and when none is
// clear it flies on in its own, over the rest; it never just goes.
func (f *dmField) holdUnder(a *app, out []dmFlying, pt dmPointer, at time.Duration, w float32, flightDur, pinDur time.Duration, lanes, laneH int) []dmFlying {
	still := func(b dmBullet) bool { h := f.held[b.mapKey()]; return h != nil && h.still }
	hit := -1
	if pt.over {
		for i, fl := range out {
			if pt.x >= fl.x && pt.x < fl.x+a.danmakuWidth(fl.bullet.Text, fl.n) && pt.y >= fl.y && pt.y < fl.y+float32(laneH) && (hit < 0 || !still(out[hit].bullet)) {
				hit = i
			}
		}
	}
	for mk, h := range f.held {
		if !h.still || hit >= 0 && mk == out[hit].bullet.mapKey() {
			continue
		}
		b := dmBulletFromKey(mk)
		was := b.At + h.by
		h.by += max(0, at-h.since)
		h.still = false
		l := f.lane[mk]
		if mode := dmEffectiveMode(b.Mode); mode != 0 {
			if l >= 0 && l < dmLanesMax {
				pins := &f.topPin
				if mode == dmModeBottom {
					pins = &f.botPin
				}
				if until := b.At + h.by + pinDur; !pins[l].used || pins[l].until < until {
					pins[l] = pinTail{until: until, used: true}
				}
			}
			continue
		}
		if i := slices.IndexFunc(out, func(fl dmFlying) bool { return fl.bullet.mapKey() == mk }); i >= 0 && l >= 0 && !f.fliesClear(a, out, i, h, at, w, flightDur) {
			for k := 1; k <= 2*lanes; k++ { // the nearest clear lane: one below, one above, two below…
				to := l - k/2
				if k%2 == 1 {
					to = l + (k+1)/2
				}
				if to < 0 || to >= lanes {
					continue
				}
				out[i].y = float32(dmTop + to*laneH)
				if f.fliesClear(a, out, i, h, at, w, flightDur) {
					f.lane[mk] = to
					if t := f.tail[to]; !t.used || t.at < b.At+h.by { // the next to set off there keeps clear of it
						f.tail[to] = laneTail{at: b.At + h.by, w: a.danmakuText(b.Text).w, g: f.group[mk], used: true}
					}
					break
				}
				out[i].y = float32(dmTop + l*laneH)
			}
			if f.lane[mk] != l {
				continue
			}
		}
		if l >= 0 && f.tail[l].used && f.tail[l].at == was { // the next to set off in its lane keeps clear of where it is
			f.tail[l].at = b.At + h.by
		}
	}
	if hit >= 0 {
		mk := out[hit].bullet.mapKey()
		h := f.held[mk]
		if h == nil {
			if f.held == nil {
				f.held = map[any]*dmHeld{}
			}
			h = &dmHeld{}
			f.held[mk] = h
		}
		if !h.still {
			h.still, h.since = true, at
		}
		out[hit].held = true
	}
	return out
}

// fliesClear reports whether out[i], let go at at and flying on behind its
// time by h.by, stays clear of the others of out in the lane at its y: those
// behind it, and those ahead of it, as ones that flew past it as it stood.
func (f *dmField) fliesClear(a *app, out []dmFlying, i int, h *dmHeld, at time.Duration, w float32, flightDur time.Duration) bool {
	b := out[i].bullet
	mk := b.mapKey()
	tw := a.danmakuText(b.Text).w
	room := tw
	if g := f.group[mk]; g != nil {
		room = g.w
	}
	me := laneTail{at: b.At + h.by, w: tw, used: true}
	for _, o := range out {
		omk := o.bullet.mapKey()
		if dmEffectiveMode(o.bullet.Mode) != 0 || o.y != out[i].y || omk == mk {
			continue
		}
		them := laneTail{at: o.bullet.At, w: a.danmakuText(o.bullet.Text).w, used: true}
		if hb := f.held[omk]; hb != nil {
			them.at += hb.by
		}
		clear := me.keepsClear(room, at, them.at, them.w, w, flightDur) // one behind keeps clear of it
		if o.x <= out[i].x {
			clear = them.keepsClear(a.danmakuWidth(o.bullet.Text, o.n), at, me.at, tw, w, flightDur) // it keeps clear of one ahead
		}
		if !clear {
			return false
		}
	}
	return true
}

const (
	dmSpritePad        = 6   // DIPs around text for outline, drop shadow, and glyph overhang
	dmBadgePad         = 8   // DIPs around a count pill for its drop shadow
	dmMaxSprites       = 96  // upper bound on retained bullet-comment GPU canvases
	dmMaxBadges        = 64  // upper bound on cached repeat-count badge canvases
	dmPruneLaneLimit   = 512 // prune expired lane/group entries once map exceeds this size
	dmPruneRepeatLimit = 256 // prune expired repeat entries once map exceeds this size
)

// dmShaped is a bullet comment's text shaped once to paint in every frame
// that it flies, and the pictures of its emoji, in the order of its objects.
type dmShaped struct {
	l        *ui.TextLayout
	outline  *ui.TextLayout // non-nil when stroke mode draws an outline pass
	offsets  [][2]float32
	outColor ui.Color
	w, h     float32
	pics     []string
	stroke   string
}

type dmSpriteKey struct {
	sh    *dmShaped
	color uint32
}

func danmakuSpriteCacheKey(sh *dmShaped, color uint32) any {
	c := normalizeDanmakuColor(color)
	if c == 0 {
		return sh
	}
	return dmSpriteKey{sh: sh, color: c}
}

// dmSprite caches one bullet comment's pre-composited outline, shadow, text,
// and emoji in a GPU canvas so each flying frame blits one textured quad.
type dmSprite struct {
	sh          *dmShaped
	color       uint32
	cv          *ui.Canvas
	scale       float32
	pxW, pxH    int
	picsReady   []bool
	picsMissing int
	used        uint64
	bakedNow    time.Time
	bakedPass   uint32
}

type danmakuShapeCache struct {
	items map[emojiKey]*dmShaped
	order []emojiKey
	next  int
}

func (c *danmakuShapeCache) put(key emojiKey, shape *dmShaped) {
	const capacity = 512
	if c.items == nil {
		c.items = make(map[emojiKey]*dmShaped)
	}
	if _, ok := c.items[key]; !ok {
		if len(c.order) < capacity {
			c.order = append(c.order, key)
		} else {
			delete(c.items, c.order[c.next])
			c.order[c.next] = key
			c.next = (c.next + 1) % capacity
		}
	}
	c.items[key] = shape
}

type dmSpriteCache struct {
	m         map[any]*dmSprite
	scale     float32
	seq       uint64
	frameNow  time.Time
	framePass uint32
	// frameLayers are the layers painted in frameNow's pass: a second layer
	// of the same frame, as 分屏's other pane, is not a repaint.
	frameLayers []string
}

func (c *dmSpriteCache) clear() {
	c.m = nil
}

func (a *app) clearDanmakuCanvases() {
	a.dmSprites.clear()
	a.dmBadges = nil
}

func (a *app) beginDanmakuFrame(now time.Time, layer string) {
	c := &a.dmSprites
	switch {
	case c.frameNow.IsZero() || !now.Equal(c.frameNow):
		c.frameNow = now
		c.framePass = 0
		c.frameLayers = c.frameLayers[:0]
	case slices.Contains(c.frameLayers, layer):
		// Same-frame recovery repaint (e.g. after MyGo's glyph atlas MakeRoom):
		// canvases baked in an earlier pass of this frame lack the glyphs the
		// full atlas left out, so they must re-bake before present.
		c.framePass++
		c.frameLayers = c.frameLayers[:0]
	}
	c.frameLayers = append(c.frameLayers, layer)
}

func painterScale(p *ui.Painter) float32 {
	if s := p.Scale(); s > 0 {
		return s
	}
	return 1
}

func paintScaled(cp *ui.Painter, scale float32, fn func()) {
	if scale != 1 {
		cp.Transform(ui.Scaling(scale, scale), 0, 0, fn)
		return
	}
	fn()
}

func (a *app) danmakuSprite(p *ui.Painter, sh *dmShaped, color uint32) *dmSprite {
	normColor := normalizeDanmakuColor(color)
	cacheKey := danmakuSpriteCacheKey(sh, normColor)
	scale := painterScale(p)
	c := &a.dmSprites
	if c.scale != scale {
		c.m = nil
		c.scale = scale
	}
	c.seq++
	sp := c.m[cacheKey]
	stalePass := sp != nil && !c.frameNow.IsZero() && sp.bakedNow.Equal(c.frameNow) && sp.bakedPass < c.framePass
	needBake := sp == nil || sp.sh != sh || sp.color != normColor || sp.scale != scale || stalePass
	if !needBake && sp.picsMissing > 0 {
		for i, u := range sh.pics {
			if i < len(sp.picsReady) && !sp.picsReady[i] && a.img.getSized(u, emojiEdge) != nil {
				needBake = true
				break
			}
		}
	}
	if !needBake {
		sp.used = c.seq
		return sp
	}
	dipW := float32(math.Ceil(float64(sh.w))) + 2*dmSpritePad
	dipH := float32(math.Ceil(float64(sh.h))) + 2*dmSpritePad
	pxW := max(1, int(math.Ceil(float64(dipW*scale))))
	pxH := max(1, int(math.Ceil(float64(dipH*scale))))
	var cv *ui.Canvas
	if stalePass && sp.cv != nil && sp.pxW == pxW && sp.pxH == pxH {
		cv = sp.cv
	} else {
		cv = ui.NewCanvas(pxW, pxH)
	}
	var ready []bool
	missing := 0
	if len(sh.pics) > 0 {
		ready = make([]bool, len(sh.pics))
	}
	fill := danmakuFillColor(normColor)
	cv.Draw(p, func(cp *ui.Painter) {
		paintScaled(cp, scale, func() {
			cp.Transform(ui.Translation(dmSpritePad, dmSpritePad), 0, 0, func() {
				if sh.outline != nil {
					for _, off := range sh.offsets {
						cp.TextLayout(sh.outline, off[0], off[1], sh.outColor)
					}
				}
				cp.TextLayout(sh.l, 0, 0, fill)
				for i, o := range sh.l.Objects() {
					if i < len(sh.pics) {
						if bmp := a.img.getSized(sh.pics[i], emojiEdge); bmp != nil {
							cp.Image(bmp, ui.Rect{X: o.Rect.X, Y: o.Rect.Y, W: o.Rect.W, H: o.Rect.H}, ui.Contain)
							ready[i] = true
						} else {
							missing++
						}
					}
				}
			})
		})
	})
	sp = &dmSprite{
		sh:          sh,
		color:       normColor,
		cv:          cv,
		scale:       scale,
		pxW:         pxW,
		pxH:         pxH,
		picsReady:   ready,
		picsMissing: missing,
		used:        c.seq,
		bakedNow:    c.frameNow,
		bakedPass:   c.framePass,
	}
	if c.m == nil {
		c.m = make(map[any]*dmSprite, 32)
	}
	if len(c.m) >= dmMaxSprites {
		c.evict()
	}
	c.m[cacheKey] = sp
	return sp
}

func (c *dmSpriteCache) evict() {
	if len(c.m) == 0 {
		return
	}
	used := make([]uint64, 0, len(c.m))
	for _, sp := range c.m {
		used = append(used, sp.used)
	}
	slices.Sort(used)
	cutoff := used[len(used)/2]
	for k, sp := range c.m {
		if sp.used <= cutoff {
			delete(c.m, k)
		}
	}
}

var (
	dmHeavyOffsets = [][2]float32{
		{-1, 0}, {1, 0}, {0, -1}, {0, 1},
		{-0.75, -0.75}, {0.75, -0.75}, {-0.75, 0.75}, {0.75, 0.75},
	}
	dmThinOffsets = [][2]float32{
		{-0.85, 0}, {0.85, 0}, {0, -0.85}, {0, 0.85},
		{-0.6, -0.6}, {0.6, -0.6}, {-0.6, 0.6}, {0.6, 0.6},
	}
	dmShadowOffsets = [][2]float32{
		{-0.7, 0}, {0.7, 0}, {0, -0.7}, {0, 0.7},
		{1.0, 1.0}, {1.4, 1.4},
	}
)

// danmakuText is text shaped as a bullet comment, kept with its emoji spans,
// so that loading the emoji or changing style shapes it again.
// Text and outline are always shaped at full opacity; st.Opacity is applied as
// a composited group in danmakuLayer so semi-transparent white never grays out
// over its own black outline.
func (a *app) danmakuText(text string) *dmShaped {
	return a.danmakuTextSized(text, a.danmakuStyle().Size)
}

// danmakuTextSized is danmakuText at size, as a merged comment's count is
// in 同色括号 (#349).
func (a *app) danmakuTextSized(text string, size float32) *dmShaped {
	st := a.danmakuStyle()
	st.Size = size
	key := emojiKey{text: text, size: st.Size, weight: st.Weight}
	if shape := a.dmShapes.items[key]; shape != nil && shape.stroke == st.Stroke {
		return shape
	}
	a.emojiSpans(text, st.Size, st.Weight)
	e := a.emojiCache[key]
	var (
		shadow   ui.TextShadow
		offsets  [][2]float32
		outColor ui.Color
	)
	switch st.Stroke {
	case dmStrokeThick:
		offsets = dmHeavyOffsets
		outColor = ui.RGBA(0, 0, 0, 0.92)
		shadow = ui.NewTextShadow(0, 1, 1.5, ui.RGBA(0, 0, 0, 0.5))
	case dmStrokeThin:
		offsets = dmThinOffsets
		outColor = ui.RGBA(0, 0, 0, 0.88)
	case dmStrokeShadow:
		offsets = dmShadowOffsets
		outColor = ui.RGBA(0, 0, 0, 0.78)
		shadow = ui.NewTextShadow(1.2, 1.4, 1.8, ui.RGBA(0, 0, 0, 0.75))
	}
	spans := make([]ui.Span, len(e.spans))
	for i, sp := range e.spans {
		sp.Color, sp.Shadow = ui.Color{}, shadow
		spans[i] = sp
	}
	font := ui.Font{Size: st.Size, Weight: st.Weight}
	l := ui.ShapeRichText(spans, font, 0)
	var outline *ui.TextLayout
	if len(offsets) > 0 {
		outSpans := make([]ui.Span, len(e.spans))
		for i, sp := range e.spans {
			sp.Color, sp.Shadow = outColor, ui.TextShadow{}
			outSpans[i] = sp
		}
		outline = ui.ShapeRichText(outSpans, font, 0)
	}
	sh := &dmShaped{
		l:        l,
		outline:  outline,
		offsets:  offsets,
		outColor: outColor,
		pics:     make([]string, len(e.refs)),
		stroke:   st.Stroke,
	}
	sh.w, sh.h = l.Size()
	for i, r := range e.refs {
		sh.pics[i] = r.url
	}
	a.dmShapes.put(key, sh)
	return sh
}

// danmakuLayer paints over the video the bullet comments fly gives for the
// layer's size and, while they move, where the pointer is over it, the one it
// holds still on a dark pill. They move in repaint-only frames at the
// display's native refresh rate: each comment is pre-composited into its own
// cached GPU canvas (outline, shadow, text, emoji), so a frame blits one
// textured quad per comment with GPU subpixel translation and direct opacity
// tinting, keeping partial GPU dirty rects intact even below 100% opacity.
//
// fly gets late, how long ago the frame began while they move: the layer
// paints up to a frame's length after that (9 ms measured at 144 Hz), so a
// clock read in fly, set back by late, places each frame's comments at the
// frame's own time and they move evenly, not by how late their layer painted.
// During a pending seek, fly skips layout because the player clock can still
// report the old position and fill the lanes that the seek just reset.
func (a *app) danmakuLayer(c *ui.Context, key string, moving bool, fly func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration)) {
	if a.dmOff {
		a.clearDanmakuCanvases()
		return
	}
	st := a.danmakuStyle()
	var tint ui.Color
	if st.Opacity < 0.999 {
		tint = ui.RGBA(255, 255, 255, st.Opacity)
	}
	var canvas ui.Element
	draw := func(p *ui.Painter, r ui.Rect) {
		a.beginDanmakuFrame(p.Now(), key)
		var late time.Duration
		var pt dmPointer
		if moving {
			late = a.clockNow().Sub(p.Now())
			pt.x, pt.y, pt.over = canvas.PointerPosition()
		}
		flying, next := fly(r.W, r.H, late, pt)
		for _, f := range flying {
			sh := a.danmakuText(f.d.Text)
			if f.x+a.danmakuWidth(f.d.Text, f.n) <= 0 || f.x >= r.W {
				continue
			}
			x := r.X + f.x
			y := float32(math.Round(float64(r.Y + f.y)))
			if !moving {
				x = float32(math.Round(float64(x)))
			}
			sp := a.danmakuSprite(p, sh, f.bullet.Color)
			dst := ui.Rect{
				X: -dmSpritePad,
				Y: -dmSpritePad,
				W: float32(sp.pxW) / sp.scale,
				H: float32(sp.pxH) / sp.scale,
			}
			src := ui.Rect{W: float32(sp.pxW), H: float32(sp.pxH)}
			p.Transform(ui.Translation(x, y), 0, 0, func() {
				if f.held {
					hl := ui.Rect{X: -7, Y: -3, W: a.danmakuWidth(f.d.Text, f.n) + 14, H: sh.h + 6}
					p.Fill(hl, ui.RGBA(0, 0, 0, 0.8*st.Opacity), hl.H/2) // dark enough that those flying on under it do not show through
					p.Stroke(hl, ui.RGBA(255, 255, 255, 0.6*st.Opacity), hl.H/2, 1)
				}
				p.ImageRegion(sp.cv.Bitmap(), src, dst, ui.ImageOptions{Tint: tint})
				switch {
				case f.n < 2:
				case a.dmMergeText:
					cs := a.danmakuCount(f.n)
					csp := a.danmakuSprite(p, cs, f.bullet.Color)
					p.ImageRegion(csp.cv.Bitmap(), ui.Rect{W: float32(csp.pxW), H: float32(csp.pxH)}, ui.Rect{
						X: sh.w + dmCountGap - dmSpritePad,
						Y: sh.h - cs.h - dmSpritePad, // on the text's foot
						W: float32(csp.pxW) / csp.scale,
						H: float32(csp.pxH) / csp.scale,
					}, ui.ImageOptions{Tint: tint})
				default:
					a.danmakuBadge(f.n).paint(p, sh.w, sh.h, tint, a.dmSprites.frameNow, a.dmSprites.framePass)
				}
			})
		}
		switch {
		case !moving:
		case len(flying) > 0:
			p.AnimationFrame()
		case next >= 0:
			p.After(next)
		}
	}
	canvas = ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough().Draw(draw)
}

// danmakuSettingsButton draws the compact gear trigger beside the 弹幕 chip
// and rises a popover to tune speed, size, weight, stroke, opacity, and area live.
func (a *app) danmakuSettingsButton(c *ui.Context, key string, open *bool, onOpen func()) {
	b := iconButton(c.Key(key), iconSettings, 14, onOff(*open, vid.accent, ui.RGBA(255, 255, 255, 0.78)), "弹幕设置")
	if b.Clicked() {
		*open = !*open
		if *open && onOpen != nil {
			onOpen()
		}
	}
	barMenu(c, key+"-menu", b, open, 268, func() {
		st := a.danmakuStyle()
		ui.Column(c).Padding(6, 8).Gap(9).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("弹幕设置")).FontSize(13).FontWeight(700).TextColor(white).Grow(1)
				if st != defaultDanmakuStyle {
					r := ui.ButtonBase(c.Key(key + "-reset")).Height(22).PaddingX(7).Radius(6).Center().FocusRing(false).Label(tl("重置弹幕设置"))
					if r.Hovered() {
						r.Background(vid.hover)
					}
					r.Children(func() {
						ui.Text(c, tl("重置")).FontSize(11.5).TextColor(vid.muted)
					})
					if r.Clicked() {
						a.setDanmakuStyle(defaultDanmakuStyle)
					}
				}
			})
			dmOptionRow(c, key+"-stroke", "描边", dmStrokeChoices, st.Stroke, func(v string) {
				st.Stroke = v
				a.setDanmakuStyle(st)
			})
			ui.Column(c.Key(key + "-size")).Gap(5).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, tl("字号")).FontSize(11.5).FontWeight(600).TextColor(vid.muted).Grow(1)
					ui.Text(c, strconv.Itoa(int(st.Size))).FontSize(11.5).TextColor(vid.text)
					bold := st.Weight >= dmWeightBold
					if dmToggle(c, key+"-bold", "粗体", "字重：粗体", bold).Clicked() {
						if bold {
							st.Weight = dmWeightNormal
						} else {
							st.Weight = dmWeightBold
						}
						a.setDanmakuStyle(st)
					}
				})
				size := float64(st.Size)
				if dmSlider(c, key+"-size", "弹幕字号", &size, dmMinSize, dmMaxSize, 1) {
					st.Size = float32(size)
					a.setDanmakuStyle(st)
				}
			})
			var overBars func() // where danmakuBand places the comments: B站's and 人人's wide pictures
			if a.mode == modeBili || a.mode == modeRenren {
				overBars = func() {
					if dmToggle(c, key+"-over-bars", "占上方黑边", "弹幕占用画面上方黑边", a.dmOverBars).Clicked() {
						a.dmOverBars = !a.dmOverBars
					}
				}
			}
			for _, r := range []struct {
				key, title, label string
				v                 *float32
				lo, hi, step      float64
				text              func(float32) string
				extra             func() // beside the value
			}{
				{"-opacity", "不透明度", "弹幕不透明度", &st.Opacity, dmMinOpacity, 1, 0.05, dmPercent, nil},
				{"-area", "显示区域", "弹幕显示区域", &st.Area, dmMinArea, 1, 0.05, dmPercent, overBars},
			} {
				ui.Column(c.Key(key + r.key)).Gap(5).Children(func() {
					dmSliderTitle(c, r.title, r.text(*r.v), r.extra)
					v := float64(*r.v)
					if dmSlider(c, key+r.key, r.label, &v, r.lo, r.hi, r.step) {
						*r.v = float32(v)
						a.setDanmakuStyle(st)
					}
				})
			}
			ui.Column(c.Key(key + "-speed")).Gap(5).Children(func() {
				dmSliderTitle(c, "速度", strconv.FormatFloat(st.Speed, 'f', -1, 64)+"x", nil)
				if dmSlider(c, key+"-speed", "弹幕速度", &st.Speed, dmMinSpeed, dmMaxSpeed, 0.05) {
					a.setDanmakuStyle(st)
				}
			})
			ui.Text(c, tl("倍速播放时自动保持弹幕阅读速度")).FontSize(11).TextColor(vid.faint)
			ui.Row(c.Key(key + "-filter")).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("过滤")).FontSize(11.5).FontWeight(600).TextColor(vid.muted).Grow(1)
				if dmToggle(c, key+"-merge", "合并重复", "合并重复弹幕", !a.dmMergeOff).Clicked() {
					a.dmMergeOff = !a.dmMergeOff
				}
				if !a.dmMergeOff && dmToggle(c, key+"-merge-text", "同色括号", "合并计数显示为同色括号", a.dmMergeText).Clicked() {
					a.dmMergeText = !a.dmMergeText
				}
				block := "屏蔽词"
				if n := len(a.dmBlock); n > 0 {
					block += " " + strconv.Itoa(n)
				}
				if dmToggle(c, key+"-block", block, "管理屏蔽词", len(a.dmBlock) > 0).Clicked() {
					*open = false
					a.openSettings(settingsWatch)
				}
			})
		})
	})
}

// dmToggle is a small pill of the danmaku popover, lit while on.
func dmToggle(c *ui.Context, key, text, label string, on bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(20).PaddingX(8).Radius(5).Center().FocusRing(false).Label(tl(label))
	switch {
	case on:
		b.Background(vid.accent.Alpha(0.22)).Border(1, vid.accent.Alpha(0.55))
	case b.Hovered():
		b.Background(vid.press)
	default:
		b.Background(ui.RGBA(255, 255, 255, 0.08))
	}
	return b.Children(func() {
		ui.Text(c, tl(text)).FontSize(11).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, white, vid.muted)).SingleLine()
	})
}

func dmPercent(v float32) string { return strconv.Itoa(int(math.Round(float64(v)*100))) + "%" }

// dmSliderTitle is a slider's title in the danmaku popover, its value at the right.
func dmSliderTitle(c *ui.Context, title, value string, extra func()) {
	ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, tl(title)).FontSize(11.5).FontWeight(600).TextColor(vid.muted).Grow(1)
		ui.Text(c, tl(value)).FontSize(11.5).TextColor(vid.text)
		if extra != nil {
			extra()
		}
	})
}

// dmSlider is a slider of the danmaku popover (#349), drawn for its dark
// look; it reports a change to *v.
func dmSlider(c *ui.Context, key, label string, v *float64, lo, hi, step float64) bool {
	const knob, track = 12, 4
	sl := ui.SliderBase(c.Key(key+"-slider"), v, lo, hi).FillWidth().Height(knob + 8).PaddingX(knob / 2).Step(step).
		FocusRing(false).Label(tl(label))
	f := float32((*v - lo) / (hi - lo))
	accent := vid.accent
	sl.Draw(func(p *ui.Painter, r ui.Rect) {
		left, right := r.X+knob/2, r.X+r.W-knob/2
		y := r.Y + (r.H-track)/2
		x := left + (right-left)*f
		p.Fill(ui.Rect{X: left - track/2, Y: y, W: right - left + track, H: track}, ui.RGBA(255, 255, 255, 0.22), track/2)
		p.Fill(ui.Rect{X: left - track/2, Y: y, W: x - left + track/2, H: track}, accent, track/2)
		p.Fill(ui.Rect{X: x - knob/2, Y: r.Y + (r.H-knob)/2, W: knob, H: knob}, white, knob/2)
	})
	if !sl.Changed() {
		return false
	}
	*v = math.Round(*v*100) / 100 // 0.75, not 0.7500000000000001
	return true
}

func dmOptionRow[T comparable](c *ui.Context, key, title string, choices []dmChoice[T], cur T, onPick func(T)) {
	ui.Column(c.Key(key)).Gap(5).Children(func() {
		ui.Text(c, tl(title)).FontSize(11.5).FontWeight(600).TextColor(vid.muted)
		dmOptionButtons(c, key, title, choices, cur, onPick)
	})
}

func dmOptionButtons[T comparable](c *ui.Context, key, title string, choices []dmChoice[T], cur T, onPick func(T)) {
	ui.Row(c).Gap(4).Children(func() {
		for i, ch := range choices {
			on := ch.val == cur
			b := ui.ButtonBase(c.Key(key + ":" + strconv.Itoa(i))).Grow(1).Height(26).Radius(6).Center().FocusRing(false).Label(tl(title + "：" + ch.label))
			switch {
			case on:
				b.Background(vid.accent)
			case b.Hovered():
				b.Background(vid.press)
			default:
				b.Background(ui.RGBA(255, 255, 255, 0.08))
			}
			b.Children(func() {
				ui.Text(c, tl(ch.label)).FontSize(11.5).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, white, vid.text)).SingleLine()
			})
			if b.Clicked() && !on {
				onPick(ch.val)
			}
		}
	})
}
