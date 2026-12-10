// Package app is the window: the recommend feed, one video at a time, scrolled
// with the wheel or arrow keys, and searches opened over it.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/live/livehub"
	"douyin/internal/media"
	"douyin/internal/rr"
	"douyin/internal/tiktok"
	"douyin/internal/tvbox"
	"douyin/internal/yt"
)

// slot holds a feed entry, its playback state, and its player while visible.
type slot struct {
	v dy.Video
	players
	loading     bool
	cached      bool // seeded from disk fast-start cache: refresh PlayURL before playing
	cancel      context.CancelFunc
	loadGen     int
	gone        bool // dropped while loading: close what arrives
	err         error
	liveFreshAt time.Time // when LiveRoom last refreshed this live slot's streams
	liveFrom    int       // the first of liveCandidates to open: those before showed no picture
	saved       string    // what saving to Downloads came to: "" before the click

	liking, saving bool // a like or a save of it on its way to Douyin

	resume time.Duration // where to go on from once opened again
	// stallReloadAt is when the feed last opened this video again for
	// showing no picture (reloadStalledVideo).
	stallReloadAt time.Time
	seekTarget    time.Duration
	seeking       bool
	dmGen         int // counts seeks: bullet comments loaded before one are let go

	danmaku   []dy.Danmaku  // the bullet comments loaded, in time order
	dm        dmField       // where they fly
	dmTo      time.Duration // how far into the video they are loaded
	dmLoading bool
	lastAt    time.Duration // where the view last saw it, which a loop goes back from
	reported  bool          // queued to tell Douyin it was watched (watched.go)
	comments  *sheet        // its comments, fetched ahead once it played a moment

	clock       albumClock // a 图文 post's slideshow (album.go)
	photosFresh bool       // its pictures were read again once one failed to load

	subRawCues      []tiktok.SubtitleCue
	subTransCues    []tiktok.SubtitleCue
	subTrack        int
	subPicked       bool
	subLoading      bool
	subTranslating  bool
	subTransFailed  bool
	subLoadedURL    string
	descTrans       string
	descShowTrans   bool
	descTranslating bool
}

// players are what plays a video once it is opened: vp shows it, ap plays
// its sound if it has any, dec decodes a file, live a stream.
type players struct {
	file *media.File
	vp   videoPlayer
	ap   *audio.Player // nil when the clip has no audio, and for a stream, whose sound live plays
	dec  *paced        // vp's decoder for a file, whose clock stands in for a missing audio's
	live *media.Live   // AVPlayer for a streamed video or live room
	// stream is which of liveCandidates a live room plays, more whether
	// others are left after it.
	stream int
	more   bool
	// album is a 图文 post opened, which shows its pictures rather than vp;
	// music plays its music, nil for a post without (album.go).
	album bool
	music musicPlayer
	// shownErr is the error the screen last showed for this load, logged
	// once (logShown).
	shownErr string
}

// close stops and lets go of whatever of pl there is.
func (pl players) close() {
	// Next may be waiting on a paused stream; stop it before VideoPlayer waits for it.
	if pl.live != nil {
		pl.live.Close()
	}
	if pl.vp != nil {
		pl.vp.Close() // closes its decoder, a stream with it
	}
	if pl.ap != nil {
		pl.ap.Close()
	}
	if pl.music != nil {
		pl.music.Close()
	}
	if pl.file != nil {
		pl.file.Close()
	}
}

// paced is a video's decoder whose frames last as long as the speed says:
// their own time divided by it. It counts the video's time it has decoded,
// a clock where the video has no sound to give one. It moves to another
// time as the player plays it again: asked to (seek), it says the video
// ended, which a looping player answers with Rewind, and Rewind goes there.
type paced struct {
	*media.VideoDecoder
	speed *atomic.Uint64 // the float64 bits, read on the player's goroutine
	done  atomic.Int64   // the video's time decoded, at its own speed
	to    atomic.Int64   // where to go, plus one; 0 for nowhere
}

// seek has the player go on from t, a few frames on.
func (p *paced) seek(t time.Duration) { p.to.Store(int64(t) + 1) }

func (p *paced) Next() (ui.VideoFrame, error) {
	if p.to.Load() != 0 {
		return ui.VideoFrame{}, io.EOF
	}
	f, err := p.VideoDecoder.Next()
	p.done.Add(int64(f.Duration))
	if s := math.Float64frombits(p.speed.Load()); s > 0 {
		f.Duration = time.Duration(float64(f.Duration) / s)
	}
	return f, err
}

func (p *paced) Rewind() error {
	if to := p.to.Swap(0); to != 0 {
		p.done.Store(to - 1)
		return p.VideoDecoder.RewindTo(time.Duration(to - 1))
	}
	p.done.Store(0)
	return p.VideoDecoder.Rewind()
}

// at is how far s has played: its sound's position, else what its video
// has decoded, a few frames ahead of the one shown.
func (s *slot) at() time.Duration {
	switch {
	case s.live != nil:
		if p, ok := s.vp.(*streamPlayer); ok {
			p.update()
		}
		return s.live.Position()
	case s.ap != nil:
		return s.ap.Position()
	case s.dec != nil:
		return time.Duration(s.dec.done.Load())
	}
	return s.resume
}

// speeds are the choices of the speed menu, fastest first: Douyin's, with
// 1.75x between them and 2.5x and 3x above them (#50).
var speeds = []float64{3, 2.5, 2, 1.75, 1.5, 1.25, 1, 0.75}

const (
	ahead               = 2 // fetch another page before reaching the end of the list
	maxEmptySkipBatches = 4 // consecutive batches all skipped (live rooms, ads) before auto-refetch pauses
)

// page is a list of videos: the picks (精选) or the recommend feed at the
// bottom, and search results or a user's videos opened over it. A grid page
// shows covers until one is clicked, then plays as the feed does, until
// Escape brings the covers back.
type page struct {
	title        string
	next         dy.Pager[dy.Video]
	list         []*slot
	grid         bool
	playing      bool   // a grid page playing its idx
	liveOnly     bool   // dedicated 直播 page: never filtered by skipLive
	sheetAway    *sheet // the panel the live room at idx put away: the next video opens it again (#29)
	gridList     ui.ListState
	idx          int
	fetching     bool
	emptyBatches int  // consecutive upstream batches emptied by what the page skips
	gen          int  // counts refreshes: a page fetched before one is dropped
	done         bool // next returned its last page
	msg          string
	paused       bool       // playback state while another page is open
	authorID     string     // an author's works, where is_top is meaningful
	covers       coverShape // the shape of the covers Douyin serves this list, which its cards take

	restart func() dy.Pager[dy.Video] // a root's list from the top, as refresh takes it; nil goes on with next

	// A video played from 引力场 plays over its source's list, which fetches
	// for both (playFromOrbit); fromGen is the source's gen then: refreshed
	// since, its list is another.
	from    *page
	fromGen int

	user  *dy.User  // an author's page: their profile atop the videos, once loaded
	users []dy.User // a search's: the accounts found, atop the videos

	// verifyPath is the read the app's page asks to pass Douyin's
	// verification when next is held back for it (dy.ErrVerify), a search's;
	// verified, that it passed once: held back again, it is not asked again.
	verifyPath string
	verified   bool

	query string // a Douyin search's keyword, which its 综合/视频 select searches anew (#358)
}

// stageHUD tracks auto-hide state for the video stage overlays (controls,
// caption, rail) and cursor.
type stageHUD struct {
	slot           *slot
	activeAt       time.Time
	pointerX       float32
	pointerY       float32
	wasOver        bool
	overlayHovered bool
}

// want updates stage pointer activity for s and reports whether the HUD should
// be visible and how long until it should auto-hide. In clear screen mode (#247),
// switching videos does not wake the bottom controls bar so browsing stays
// picture-only until the user moves the pointer or hovers the bar.
func (h *stageHUD) want(s *slot, now time.Time, px, py float32, over, pinned, clear bool) (show bool, hideIn time.Duration) {
	if h.slot != s {
		h.slot = s
		if !clear {
			h.activeAt = now
		}
	}
	switch {
	case over && (!h.wasOver || px != h.pointerX || py != h.pointerY):
		h.activeAt = now
		h.pointerX, h.pointerY = px, py
	case !over && h.wasOver:
		h.activeAt = time.Time{}
	}
	h.wasOver = over
	if pinned {
		return true, 0
	}
	if h.activeAt.IsZero() {
		return false, 0
	}
	elapsed := now.Sub(h.activeAt)
	if elapsed < controlsHideAfter {
		return true, controlsHideAfter - elapsed
	}
	return false, 0
}

// setClear switches 清屏 (#247): hides captions, rail, and danmaku, and drops
// the idle controls timer so enabling it via J or settings immediately leaves
// only the video (while hovering the bottom bar or pausing still shows it).
func (a *app) setClear(on bool) {
	a.clear = on
	if on {
		a.stageHUD.activeAt = time.Time{}
	}
}

// syncWindowButtons hides the window's minimize, maximize and close buttons
// until the pointer comes over them while a player shows picture-only, in
// 清屏 (#350): as the cursor hides over the still picture, or leaves the
// corner, so do they. Only Windows draws them itself; elsewhere mygo leaves
// the system's.
func (a *app) syncWindowButtons() {
	hide := a.clear && a.clearStage
	if a.buttonsHide == hide {
		return
	}
	a.buttonsHide = hide
	if a.win != nil {
		a.win.SetWindowButtonsAutoHide(hide)
	}
}

// app is read and changed on the main thread: by the view, and by goroutines through post.
type app struct {
	win                 *mygo.Window
	mainVideo, pipVideo nativeSurface
	splitVideo          nativeSurface // 分屏's side pane, in the main window (split.go)
	split               splitState
	videoRotation       videoRotation
	captureMu           sync.Mutex
	c                   *dy.Client
	dir                 string
	cacheDir            string            // persistent cache root (empty in tests unless explicitly configured)
	pages               []*page           // the window shows the last
	stacks              map[*page][]*page // each root's pages, as they were when another root was shown, by root
	query               string            // the search box every mode shows, one text for all
	paused              bool
	held                *slot // at most one paused video behind a grid or child page
	preload             nextVideo
	lastNav             time.Time
	slide               *slide    // the step to the video shown, sliding in over the last, or nil
	slides              int       // steps so far, each slide's own
	swipeAt             time.Time // the last trackpad scroll of the swipe on the stage
	picturePress        picturePress
	pictureTap          pictureTap
	likeHeart           likeHeart
	sheet               *sheet // the comments open beside the video, or nil
	group               groupPreview
	picViewer           picViewer
	liveChat            *liveRoomView

	searchBox      ui.Handle
	toast          string     // a message to show once
	indicator      indicator  // the speed or volume a key set, in the stage's middle (#26)
	me             dy.User    // the account logged in, once known
	follows        []dy.User  // the accounts it follows, atop 关注
	followMsg      string     // why they did not load
	followLive     []dy.Video // the followed accounts currently broadcasting
	followLiveSync syncGate

	// saveToasts are a download's progress and outcome, each changing the
	// toast of its ID in place, for the view to add (#57).
	saveToasts []ui.Toast

	dySync, ttSync accountSync    // when each platform's account and follows were last fetched (platform.go)
	relations      relationDialog // the 关注 / 粉丝 lists, opened from the counts (orbit.go)

	pickPrev pickPreview // which of 精选's covers plays, and how (#210)

	picks, feed  *page                    // the roots: 精选's covers, 推荐's videos one by one
	home         *page                    // 引力场: centered search with orbiting covers
	launchPage   string                   // the root 抖音 opens on at launch, a value of launchPages (#257)
	orbitPicks   *page                    // 引力场's own deduplicated, infinitely refreshable 精选 stream
	picksIDs     sync.Map                 // video IDs already shown in sidebar 精选 (race-free lookup from orbit pager)
	orbit        orbitState               // 引力场 state (orbit.go)
	winBg        string                   // the window's background color, as last set (view)
	clearStage   bool                     // a player showed in this frame, which 清屏 leaves picture-only (view, #350)
	buttonsHide  bool                     // the window's buttons hide until hovered, as last set (syncWindowButtons)
	img          *images                  // covers and avatars
	imgFailShown bool                     // a TikTok picture's failure was told once (imageFailed)
	emoji        map[string]string        // Douyin's emoji by name, as [微笑], once a text asked for them (emojiSpans)
	emojiList    []dy.Emoji               // Douyin's emojis in official order for the picker
	emojiLoading bool                     // emoji list request in flight
	emojiCache   map[emojiKey]emojiCached // parsed emoji spans, bounded and cleared when emoji loads
	dmShapes     danmakuShapeCache
	biliLinks    map[string][]bili.CommentSegment

	// 图文 posts (album.go): their pictures' cache of their own, the
	// slideshows' clock (a test puts its Tester's), and how their music
	// opens (nil without a window, where a test puts its own).
	photos    *images
	now       func() time.Time
	openMusic func(ctx context.Context, url string, opts media.StreamOptions, start, end time.Duration) (musicPlayer, error)
	// clip is the 实况 clip of the picture shown, at most one open, and
	// openLivePhoto how it opens (nil without a window, a test's own).
	// clipPreload warms at most one next 实况 clip without opening a decoder.
	clip             *liveClip
	clipPreload      clipPreload
	openLivePhoto    func(ctx context.Context, url string, opts media.StreamOptions, preload *media.WarmVideo) (players, error)
	preloadLivePhoto func(ctx context.Context, url string, opts media.StreamOptions) *media.WarmVideo

	// The dock's other roots, each a grid; nil where there is no client.
	follow, friends, live, drama *page
	mine                         map[string]*page // 我的's tabs, by name, once the account is known
	mineTab                      string

	tab      int           // 精选's tab shown, a dy.Tabs ID
	tabPages map[int]*page // 精选's tabs opened, kept as they were scrolled

	notes  *notes // the notifications open beside the page, or nil
	unread int
	hot    []dy.Hot // the hot search list, under the search box
	sugs   []string // what Douyin suggests for sugFor, under the search box
	sugFor string
	sugSeq int  // the search box's changes, the last of which a suggestion waits for
	dms    *dms // the direct messages open beside the page, or nil

	mentionSeq int // invalidates a pending mention lookup on another click or navigation

	speeds         [modeCount]float64 // each mode's own speed (#217); 0 plays at 1x
	speedStep      float64            // 调速步进, one of speedSteps; 0 for the default
	keys           keyBindings        // every action's keys (shortcuts.go); zero for the defaults
	keyOverrides   map[string]string
	keyRec         *keyRecording      // 快捷键 waiting for a key, nil otherwise
	speedBits      atomic.Uint64      // speed for the decoders
	speedDue       time.Time          // when the speed the keys set reaches the players; zero once it has
	fwd            forward            // → held down (shortcuts.go)
	autoNext       bool               // 连播: the next video once one ends, rather than again
	reverseNext    bool               // 倒序连播: in an author's works or a 合集, 连播 goes up the list (#229)
	followLatest   bool               // 关注 sorted 最新: the newest videos first, not Douyin's order (#227)
	searchVideos   bool               // 抖音 searches 视频 only, not 综合 (#358)
	blurAction     string             // 切走窗口时, one of blurActions (#220)
	biliRight      [2]biliRightAction // a right click and a right double click on MyBili's picture (#361)
	biliRightGen   int                // a right click waiting to see whether a second follows
	blurResume     func()             // plays on what leaving the app paused, as it comes back
	blurPip        bool               // 小窗 opened as the app was left, closed as it comes back
	skipLive       bool               // 跳过直播: skip live rooms in mixed feeds (not 直播 tab)
	skipAds        bool               // 跳过广告带货: skip Douyin's ads in 推荐 (#183)
	loudnessNorm   bool               // 音量均衡: level every stream's loudness
	comp           companionSvc       // 客厅伴侣服务 (companion.go)
	dmOff          bool               // bullet comments hidden
	dmStyle        danmakuStyle       // bullet-comment speed, font size, stroke, opacity
	dmMergeOff     bool               // repeats each shown, rather than folded into one as 来了×12
	dmMergeText    bool               // a folded one's count as 来了(12) in its own white, not a pill (#349)
	dmOverBars     bool               // comments fly from the stage's top, over the black bar above a wide picture (#349)
	dmBlock        []string           // words whose bullet comments are not shown, kept on this computer
	dmBlockText    string             // the blocked word being written in the settings
	dmBlockBox     ui.Handle
	dmBadges       map[dmBadgeKey]*dmBadge // merged comments' count pills, by count and size
	dmSprites      dmSpriteCache           // cached GPU canvases for flying bullet comments
	dmSettingsOpen bool                    // the bar's danmaku style popover

	quality     string  // the definition chosen, "" or "智能" for Douyin's pick
	liveQuality string  // the live room definition chosen, "" or "智能" for live default
	ytQuality   int     // MyYouTube's 固定画质: the height each video starts at, 0 for 自动 (#128)
	ytTheater   bool    // MyYouTube opens videos in 剧场, as its 剧场 button last left it (#130)
	volume      float64 // 0 to 1
	muted       bool
	clear       bool    // 清屏: the video alone, without its text, rail or bullet comments
	keepOverlay bool    // 沉浸播放 off: Douyin's bar, caption and rail stay while it plays (#143)
	dockLabels  bool    // 侧栏显示文字: the dock's names stay under its icons (#151)
	theater     bool    // 网页全屏: the video fills the window, the dock and bars away
	theaterPrev bool    // theater as it was when full screen came on, which leaving it by toggle restores (#24)
	winFS       bool    // window full-screen state when win is nil (tests)
	topLeftEnd  float32 // the top bar's left group's right edge, as laid out last (searchField)
	topRightX   float32 // the top-right buttons' left edge, as laid out last
	accountRect ui.Rect // the account card's box as laid out last, which the pointer may cross into from the picture (orbit.go)
	accountMute bool    // a press put the account card away until the pointer leaves the picture
	mineFrom    []*page // the pages 我的 was opened over, which its back button returns to
	autoTheater bool    // 网页全屏 came on as the window shrank, and goes as it grows (syncMinSize)
	wasSmall    bool    // the window was smaller than the regular layout needs, as last laid out
	regularSize [2]int  // the window's size as the regular layout last had it
	minSize     [2]int  // the least size last given the window
	qualityOpen bool    // the bar's menus
	speedOpen   bool
	volumeOpen  bool
	volumeRect  ui.Rect      // the volume slider's box as laid out last, so the speaker and it hover as one
	volumeHeld  bool         // the volume slider pressed: it stays open while the drag strays
	pip         *mygo.Window // 小窗, which shows the current video over other windows
	pipOn       bool
	pipRatio    float64   // the width/height 小窗 was last shaped to (fitPip), 0 for none yet
	pipShape    string    // 小窗方向, a pipShapes value: "" follows the picture (#371)
	pipNavAt    time.Time // 小窗's last wheel or ↑/↓ step (pipStep)
	stealth     stealth   // 隐身模式 (#370)
	alwaysOnTop bool      // 窗口置顶: session-only, resets to false on restart
	seeThrough  float64   // how see-through the pinned window and 小窗 are, 0 (opaque) to maxSeeThrough (#15)
	// minimizeToTray hides the window in the tray as it is minimized, and
	// trayKeepsPlaying keeps what plays playing there (#362).
	minimizeToTray, trayKeepsPlaying bool
	inTray                           bool          // the window is hidden in the tray (hideToTray)
	awayStop                         chan struct{} // ends following the video while no frame does (followAway)
	// closeToTray keeps the app in the tray when the window closes (#33);
	// quitting is set once a quit is under way, which closes it all the same.
	closeToTray bool
	quitting    bool
	uiScale     float32 // 界面大小, one of uiScales; 0 for 100% (#37)
	tray        *mygo.Tray

	screenLocked bool
	screenLocks  uint64
	// 老板键 (#48): bossHidden while it hid the window, bossResume plays
	// on what it paused; bossAcc is the key it took system wide, bossErr
	// why it could not.
	bossHidden       bool
	bossResume       func()
	bossAcc, bossErr string
	dmText           string // the bullet comment being written
	dmBox            ui.Handle
	later            map[string]bool // the videos in 稍后再看, by ID, as far as known
	laterBusy        map[string]bool // those with a change on its way
	// sendDanmaku and setLater write to Douyin; a test puts its own.
	sendDanmaku func(id string, at time.Duration, text string) error
	setLater    func(id string, on bool) error
	// quit closes every window, the main one saving the settings as it
	// closes, and ends the app: the tray's 退出 and the brand menu's (#261).
	// A test puts its own.
	quit     func()
	dragging bool    // the progress pressed, being dragged
	dragAt   float32 // where along it, 0 to 1

	commentsBelow bool    // 互动面板位置 下方: every mode's comments and live chat open under the video (#207, #325)
	commentsH     float32 // their height there; 0 until first laid out
	commentsW     float32 // 抖音's comments' width beside the video, as the divider left it; 0 for sideW's (#226)
	biliDrawerW   float32 // MyBili video's side panel's, as its edge left it; 0 for sideW's (#349)

	// 播放时隐藏侧栏: while a video plays the dock waits past the window's
	// left edge, and the page takes its room (dockAway, #331).
	dockAwayWhilePlaying bool

	stageHUD stageHUD // Stage HUD (controls, caption, rail, cursor) auto-hide state (ui.go).

	posted chan func() // what post runs, in a test without a window

	collectFolders *collectFolderMenu

	// The rail's share panel: open, its search, whom Douyin's panel offers
	// (loaded as it opens, or why not), and how sending a video to an
	// account went, by video and account ID: "sending", "done".
	shareOpen    bool
	shareQuery   string
	shareBox     ui.Handle
	shareFriends []dy.Sharee
	shareLoading bool
	shareMsg     string
	shared       map[string]string
	// friendsToShare, prepareShare and sendShare are dy's ShareFriends,
	// PrepareShare and ShareTo; a test puts its own.
	friendsToShare func() ([]dy.Sharee, error)
	prepareShare   func(v dy.Video) error
	sendShare      func(v dy.Video, u dy.Sharee) error

	markNotInterested func(id string) error
	setRecommended    func(id string, on bool) error
	videoFeedback     map[string]*videoFeedbackState
	feedbackNotice    *videoFeedbackNotice

	// setLiked, setSaved, and setFollowed write to Douyin; a test puts its own.
	// setSaved takes the whole item: Douyin wants its AwemeType (68 for a 图文
	// post), TikTok its author's secUid.
	setLiked           func(id string, on bool) error
	setSaved           func(v dy.Video, on bool) error
	setFollowed        func(uid, secUID string, on bool) (int, error)
	followState        map[string]int  // latest follow_status by sec_uid (0, 1, 2)
	followBusy         map[string]bool // follow/unfollow request in flight by sec_uid
	followConfirmation followConfirmation
	// likeComment likes a comment or a reply of a video, or takes it back; a test puts its own.
	likeComment func(videoID, cid string, reply, on bool) error
	// publishComment posts a comment or reply; a test puts its own.
	publishComment func(req dy.PublishCommentReq) (dy.Comment, error)
	// uploadCommentImage uploads a comment image to ImageX; a test puts its own.
	uploadCommentImage func(data []byte, fileName, userID string, measured dy.CommentImage) (dy.CommentImage, error)
	// replies pages through a comment's replies; a test puts its own.
	replies       func(videoID, commentID string) dy.Pager[dy.Comment]
	openAuthorFn  func(p *page, name, id string) // test override for openAuthor
	fetchLiveRoom func(ctx context.Context, webRID string) (dy.Video, error)
	openLive      func(ctx context.Context, url string, native bool) (players, error)
	// keepAwake keeps the computer, and with display the display, from
	// sleeping until release; a test puts its own.
	keepAwake func(reason string, display bool) (release func())
	// awake releases what keeps the computer awake while a video plays,
	// which also kept the display on if awakeDisplay (syncAwake).
	awake        func()
	awakeDisplay bool

	listen   bool // 听抖音: the cover in the picture's place, the sound on
	moreOpen bool // the rail's 更多 menu

	// sendWatched tells Douyin a video was watched; a test puts its own (watched.go).
	sendWatched func(id, authorUID string, awemeType int) error
	watched     []dy.Video // watched, not yet told
	telling     []dy.Video // the batch being told, nil when none
	watchTimer  *time.Timer
	historyWait int    // 观看历史's gen while it waits for them to be told to load (freshHistory), 0 none
	historyFind string // what is typed in 观看历史's search field (#61)

	fourPlatformsOnly   bool         // production desktop limits navigation to supported integrations
	settingsOpen        bool         // the settings dialog (settings.go)
	settingsPage        settingsPage // the page of it shown
	settingsKeyQuery    string       // live search query on 快捷键
	settingsKeyBox      ui.Handle    // focus handle for 快捷键 search input
	settingsAISubOpen   bool         // collapsible AI 实时字幕接口 panel
	settingsChanAdvOpen bool         // collapsible 红果签名与 MyTV 引擎 panel
	settingsExtAdvOpen  bool         // collapsible 外部播放器高级选项 panel
	settingsCompOpen    bool         // collapsible 客厅电视伴侣 panel
	settingsDAVOpen     bool         // collapsible WebDAV 云同步 panel
	settingsSponsorOpen bool         // collapsible B 站空降助手 panel (#278)
	settingsFQTTSOpen   bool         // collapsible 番茄小说听书 panel (#355)
	sponsor             sponsorSettings
	settingsFile        string      // where the settings are kept, "" not to keep them
	dl                  dyDownloads // 抖音 and TikTok's 下载列表 (dy_download.go)
	lv                  localVideos // 抖音's 本地, the videos of folders here (dy_local.go)
	saved               settings    // latest settings queued for disk
	settingsSave        settingsWriter
	backup              backupState // the settings' 备份 page (#189)

	hub     *hub.Log   // the cross-mode watch timeline and recent searches (hub_ui.go)
	hubUI   hubUIState // its 历史 / 全部来源搜索 panel
	hubRev  int        // counts what was recorded, so the panel reloads after one
	hubLast hub.Item   // the item recorded last, which a relaunch for an update opens again (#131)

	mode          appMode
	brandMenuOpen bool
	modes         modeLayout    // their order and the ones hidden from the lists (#197)
	edge          modeDock      // the mode switcher out of the window's left edge
	dockOff       bool          // 边缘浮窗 off: the left edge brings no dock out
	dragTrack     modeDragTrack // a mode dragged out of the menu or the dock, to go beside (split_drag.go)
	hg            *hgApp
	bili          *biliApp
	xhs           *xhsApp
	zhihu         *zhihuApp
	customWeb     *customWebApp
	dyCreator     douyinCreator
	yt            *ytApp
	ytWeb         ytWeb
	rr            *rrApp
	tv            *tvApp
	fq            *fqApp
	ml            *liveApp
	guestSigner   guestLiveSigner

	// MyTikTok's state (platform.go, tt_web.go).
	tt                   *tiktok.Client
	ttWeb                ttWeb
	proxyURL             string
	proxyDraft           string
	ttRegion             string
	ttFeed               *page
	ttFollow             *page
	ttFollows            []dy.User // the TikTok accounts followed, atop its 关注
	ttFollowMsg          string    // why they did not load
	ttLive               *page
	dySnap               *platformSnapshot
	ttSnap               *platformSnapshot
	subtitlesOff         bool
	subSize              float32 // 字幕大小, a scale of subSizes; 0 for 标准
	subTranslateOff      bool
	subtitleLang         string
	subtitleOpen         bool
	aiSub                aiSubState
	fetchSubtitle        func(string) ([]tiktok.SubtitleCue, error)
	translateCues        func([]tiktok.SubtitleCue, string) ([]tiktok.SubtitleCue, error)
	translateText        func(string, string) (string, error)
	hgDirect             bool
	hgSignerURL          string
	hgSignerToken        string
	hgFeedScope          string // what 红果刷剧 plays, one of hgFeedScopes' values (#62)
	hgFeedEpisodes       bool   // 刷剧's wheel and ↑/↓ go to another episode before another drama (#62)
	hgNextSeasonOff      bool   // a season's last episode ends there, not on the next season's first (#189)
	hgSourceReader       bool   // Media Engine here rejected 红果's HEVC: open episodes with Source Reader (#52)
	hgGridDensity        string
	dmWatch              dmWatcher
	dmUnread             int
	hgDenseGrid          bool // 红果's series grids show smaller cards, more to a screen (#199)
	hgSignerURLBox       ui.Handle
	hgSignerTokenBox     ui.Handle
	hgSignerURLFocused   bool
	hgSignerTokenFocused bool
	settingsWasOpen      bool // as of the last frame, so the dialog knows it opened or closed
	hgResetBusy          bool
	hevc                 hevcFix                                              // the one-click HEVC Video Extension install, Windows only
	installHEVCExt       func(context.Context, bool, func(int)) (bool, error) // test hook; nil means media.InstallHEVC
	douyinStarted        bool
	newHGService         func(hg.Config) (hg.Service, error) // test hook for lazy Hongguo service creation
	newHGAccount         func(hg.Service) hgAccountAPI       // test hook for the Hongguo account service
	openHGStream         func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error)
	newBiliService       func(bili.Config) bili.Service // test hook for lazy Bilibili service creation
	openBiliStream       func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error)
	biliGridDensity      string                     // "", "medium", or "compact" (MyBili wide feed grid density)
	biliWatchLayout      string                     // "" (classic wide) or "immersive" (full-height player + integrated sidebar)
	newYTService         func(yt.Config) yt.Service // test hook for lazy YouTube service creation
	openYTStream         func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error)
	prepareYTSABR        func(ctx context.Context, svc yt.Service, ws *yt.WatchSession) (string, []byte, error)
	// saveYTSABR is media.DownloadSABR; tests can supply a local downloader.
	saveYTSABR           func(ctx context.Context, client *http.Client, headers map[string]string, src media.SABRSource, dst string, progress func(done, total time.Duration)) error
	newRRService         func(rr.Config) rr.Service // test hook for lazy Renren Video service creation
	openRRStream         func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error)
	openExternalURL      func(rawURL string) error // test hook for external browser launches
	newTVService         func(tvbox.Config) tvbox.Service
	newFQService         func(fq.Config) (*fq.Service, error) // test hook for lazy Fanqie novel service creation
	newLiveHub           func(livehub.Config) (*livehub.Hub, error)
	newLiveService       func(livehub.Config, *livehub.Hub) liveService
	openLiveStream       func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error)
	fqFontSize           int    // default 18 (13..32)
	fqLineHeightPct      int    // default 175 (130..240 -> 1.30..2.40)
	fqPageWidth          int    // default 760 (520..1200)
	fqPaperTheme         string // "", "follow", "paper", "sepia", "green", "night"
	fqPageMode           string // "", "scroll", "paged"
	fqCacheLimitMB       int    // default 100 (0..2048); paired with fqCacheLimitSet
	fqCacheLimitSet      bool   // true once explicitly configured (keeps 0 distinct from default)
	fqRecordHistoryOff   bool   // inverted so zero-value app records reading history
	fqSidecarURL         string
	fqSidecarAllowRemote bool
	fqSidecarChapterPath string
	fqTTS                fqTTSSettings
	openTVStream         func(ctx context.Context, rawURL string, opts media.StreamOptions, native, vod bool) (players, error)
	launchExternalPlayer func(p tvbox.ExternalPlayer, url, title string, headers map[string]string) error                     // defaults to tvbox.LaunchExternalPlayer
	exposeStream         func(ctx context.Context, source string, opts media.StreamOptions, vod bool) (string, func(), error) // defaults to media.ExposeProxy
	ext                  extPlayback                                                                                          // 外部播放器 for 红果 (ext_player.go)

	web       web  // the app's Douyin page, which logs in and writes (web.go)
	signedIn  bool // WebKit holds a login
	loginOpen bool // Douyin's login shows over the window
	loginGen  int  // counts the logins shown, each waited for once
	login     login

	// The Douyin accounts kept and the one in use (dy_accounts.go).
	accounts dy.Accounts
	acctBack *string // the account to go back to if the login shown to add or switch closes without one
	acctBusy bool    // the client's login is being read or changed
	acctGen  int     // counts the accounts used: what one before asked for lands nowhere

	feedSeen map[string][]string // per account session, the IDs 推荐 showed (feed_seen.go); nil until read
}

// notes is the notifications, loaded a page at a time.
type notes struct {
	items    []dy.Notice
	next     dy.Pager[dy.Notice]
	fetching bool
	done     bool
	msg      string
}

// dms is the inbox, and the chat open in it, -1 for the list. works are
// the works its chats share, by ID, read as a chat opens: what the cards
// show of them that the messages leave out, and what a click plays at once;
// one asked for and not yet read has no ID.
type dms struct {
	readBusy   bool
	readChatID string
	readIndex  uint64
	readMsg    string
	revision   uint64
	chats      []dy.Chat
	open       int
	loading    bool
	msg        string
	works      map[string]dy.Video

	// the reply being composed to the open chat
	buf       ui.TextBuffer
	input     ui.Handle
	image     *draftImage
	sending   bool
	picking   bool
	err       string
	wantFocus bool
}

// openChat shows chat i of the inbox and reads the works it shares, the
// latest first, as the latest are what shows.
func (a *app) openChat(d *dms, i int) {
	if d.sending || i < 0 || i >= len(d.chats) {
		return
	}
	if d.open != i {
		d.buf.Set("")
		d.readMsg = ""
		d.image, d.err, d.picking, d.wantFocus = nil, "", false, true
	}
	d.open = i
	a.refreshDMRead(d)
	if d.works == nil {
		d.works = map[string]dy.Video{}
	}
	var ids []string
	msgs := d.chats[i].Msgs
	for j := len(msgs) - 1; j >= 0; j-- {
		if id := msgs[j].Share.ID; id != "" {
			if _, asked := d.works[id]; !asked {
				d.works[id] = dy.Video{}
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	go func() {
		for _, id := range ids {
			if v, err := a.c.Video(id); err == nil {
				a.post(func() { d.works[id] = v })
			}
		}
	}()
}

// playShare opens what a message shares: at once once read, else when it is.
func (a *app) playShare(d *dms, s dy.Share) {
	if v := d.works[s.ID]; v.ID != "" {
		a.open(&page{title: "视频", done: true, list: []*slot{{v: v}}})
		return
	}
	a.openVideoByID(s.ID, a.c.Video)
}

// openDMs shows the direct messages, in the place of the comments and the
// notifications. Opening the list alone does not mark any conversation read.
func (a *app) openDMs() {
	a.sheet, a.notes = nil, nil
	a.dmUnread = 0
	d := &dms{open: -1}
	a.dms = d
	a.refreshDMs(d)
}

// refreshDMs fetches incoming messages again without changing the open chat
// or its draft. A send and a refresh cannot replace the same chat at once.
func (a *app) refreshDMs(d *dms) {
	if d == nil || d.loading || d.sending || a.c == nil {
		return
	}
	d.loading = true
	d.msg = ""
	go func() {
		chats, err := a.c.Chats()
		a.post(func() {
			if a.dms != d {
				return
			}
			d.loading = false
			if err != nil {
				d.msg = err.Error()
				return
			}
			d.replaceChats(chats)
			a.refreshDMRead(d)
		})
	}()
}

func (d *dms) replaceChats(chats []dy.Chat) {
	var openID string
	if d.open >= 0 && d.open < len(d.chats) {
		openID = d.chats[d.open].ID
	}
	d.chats, d.open = chats, -1
	for i := range chats {
		if chats[i].ID == openID && openID != "" {
			d.open = i
			break
		}
	}
	if d.open == -1 {
		d.buf.Set("")
		d.image, d.err = nil, ""
	}
}

// openNotes shows the notifications, in the place of the comments.
func (a *app) openNotes() {
	a.sheet, a.dms, a.unread = nil, nil, 0
	a.notes = &notes{next: a.c.Notices()}
	a.moreNotes()
}

func (a *app) moreNotes() {
	n := a.notes
	if n == nil || n.fetching || n.done {
		return
	}
	n.fetching = true
	go func() {
		ns, err := n.next()
		a.post(func() {
			n.fetching = false
			if err != nil {
				n.msg = err.Error()
				return
			}
			n.msg, n.done = "", len(ns) == 0
			n.items = append(n.items, ns...)
		})
	}()
}

// mineTabs are 我的's tabs, in order.
var mineTabs = []string{"作品", "喜欢", "收藏", "观看历史", "稍后再看"}

// isMine tells whether p is one of 我的's tabs.
func (a *app) isMine(p *page) bool {
	for _, q := range a.mine {
		if p == q {
			return true
		}
	}
	return false
}

// showMine shows 我的, at its tab name, as it was left; 观看历史 shown from
// elsewhere loads anew. 我的 is still a root, so a dock root pressed after it
// restores what was over that root; the pages it was opened over are kept in
// mineFrom, which its back button returns to.
func (a *app) showMine(name string) {
	if p := a.mine[name]; p != nil {
		a.mineTab = name
		if name == "观看历史" && a.pages[0] != p {
			a.freshHistory()
		}
		from := a.mineFrom // a tab of 我的 pressed in it keeps where 我的 came from
		if !a.isMine(a.cur()) {
			from = a.pages
		}
		a.root(p)
		a.mineFrom = from
	}
}

// backMine returns from 我的 to the pages it was opened over: the one it came
// from, and any over it.
func (a *app) backMine() {
	pages := a.mineFrom
	if len(pages) == 0 {
		return
	}
	a.cur().paused = a.paused
	if a.held != nil {
		a.release(a.held)
	}
	for _, s := range a.cur().list { // as root does: 我的's videos stop
		a.release(s)
	}
	a.mineFrom = nil
	a.sheet = nil
	a.pages = pages
	a.paused = pages[len(pages)-1].paused
	a.fill()
}

// findInHistory opens the videos of 观看历史 whose caption or author holds
// every word of query, paging through it from the top on a pager of its
// own, so that 观看历史 itself stays as it was scrolled (#61).
func (a *app) findInHistory(query string) {
	h := a.mine["观看历史"]
	words := strings.Fields(strings.ToLower(query))
	if h == nil || h.restart == nil || len(words) == 0 {
		return
	}
	q := &page{title: "观看历史里的「" + strings.Join(strings.Fields(query), " ") + "」", grid: true, covers: h.covers}
	q.next = historyMatches(h.restart(), words, func(n int) {
		a.post(func() {
			if q.fetching {
				q.msg = fmt.Sprintf("已找过 %d 条观看记录…", n)
			}
		})
	})
	a.open(q)
}

// historyMatches pages through src giving only the videos whose caption or
// author holds every one of words (lower-cased). A page of src with none goes
// on to the next, since an empty page ends a list; scanned is told how many
// videos it has looked at so far.
func historyMatches(src dy.Pager[dy.Video], words []string, scanned func(int)) dy.Pager[dy.Video] {
	n := 0
	return func() ([]dy.Video, error) {
		for {
			vs, err := src()
			if err != nil || len(vs) == 0 {
				return nil, err
			}
			n += len(vs)
			var out []dy.Video
			for _, v := range vs {
				text := strings.ToLower(v.Desc + "\n" + v.Author)
				if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
					out = append(out, v)
				}
			}
			if len(out) > 0 {
				return out, nil
			}
			scanned(n)
		}
	}
}

// showTab shows 精选's tab id, as it was left if it was open before.
func (a *app) showTab(id int) {
	p := a.tabPages[id]
	if p == nil {
		p = picksPage(a.c, "精选", id)
		a.tabPages[id] = p
	}
	a.tab, a.picks = id, p
	a.root(p)
}

// like likes s's video, or takes the like back: at once on screen, then on
// Douyin, the screen put back if Douyin did not take it.
func (a *app) like(s *slot) {
	if isLocalVideo(s.v) {
		a.toggleLocal(s, false)
		return
	}
	a.write(s, &s.liking, &s.v.Liked, &s.v.Likes, a.setLiked, "点赞")
}

// likeOn likes s's video as a double click on it does, as Douyin's: one
// liked already stays liked.
func (a *app) likeOn(s *slot) {
	if !s.v.Liked {
		a.like(s)
	}
}

// collect saves s's video (收藏), or takes it out, as like does; save is
// keeping its file in Downloads.
func (a *app) collect(s *slot) {
	if isLocalVideo(s.v) {
		a.toggleLocal(s, true)
		return
	}
	if a.setSaved == nil {
		return
	}
	save, v := a.setSaved, s.v
	a.write(s, &s.saving, &s.v.Saved, &s.v.Collects, func(_ string, on bool) error { return save(v, on) }, "收藏")
}

func (a *app) douyinFollowingUser(secUID string) dy.User {
	if secUID != "" && !a.isTikTok() {
		for _, u := range a.follows {
			if u.ID == secUID {
				return u
			}
		}
	}
	return dy.User{}
}

// followStatus also uses membership in 关注 when an entry carries no positive relation.
func (a *app) followStatus(secUID string, fallback int) int {
	if st, ok := a.followState[secUID]; ok {
		return st
	}
	if fallback == 0 {
		if u := a.douyinFollowingUser(secUID); u.ID != "" {
			return max(1, u.FollowStatus)
		}
	}
	return fallback
}

const followConfirmationTime = 800 * time.Millisecond

type followConfirmation struct {
	slot  *slot
	until time.Time
}

// toggleFollow follows or unfollows a user from a video or their profile page,
// syncing the result across all views referencing the same secUID.
func (a *app) toggleFollow(secUID, uid, name string, fallback int) {
	if secUID == "" || (a.me.ID != "" && secUID == a.me.ID) || a.followBusy[secUID] {
		return
	}
	if !a.signedIn {
		a.openActiveLogin()
		return
	}
	send := a.setFollowed
	if send == nil && a.c != nil {
		send = a.c.SetFollowed
	}
	if send == nil {
		return
	}
	prev, hadOverride := a.followState[secUID]
	want := a.followStatus(secUID, fallback) == 0
	if uid == "" {
		uid = a.douyinFollowingUser(secUID).UID
	}
	optimistic := 0
	step := -1
	if want {
		optimistic = 1
		step = 1
	}
	if a.followState == nil {
		a.followState = map[string]int{}
	}
	if a.followBusy == nil {
		a.followBusy = map[string]bool{}
	}
	a.followState[secUID] = optimistic
	a.followBusy[secUID] = true
	a.adjustProfileFollowers(secUID, step)

	isTT := a.isTikTok()
	ttClient := a.tt
	var video *slot
	nav := a.lastNav
	if want && a.mode == modeDouyin {
		video = a.shownVideo()
	}
	go func() {
		targetUID := uid
		if targetUID == "" {
			if isTT && ttClient != nil {
				if u, err := ttClient.Profile(secUID); err == nil {
					targetUID = u.UID
				}
			} else if !isTT && a.c != nil {
				if u, err := a.c.Profile(secUID); err == nil {
					targetUID = u.UID
				}
			}
		}
		st, err := send(targetUID, secUID, want)
		a.post(func() {
			delete(a.followBusy, secUID)
			if err != nil {
				if hadOverride {
					a.followState[secUID] = prev
				} else {
					delete(a.followState, secUID)
				}
				a.adjustProfileFollowers(secUID, -step)
				a.toast = onOff(want, "关注", "取消关注") + "没成功：" + err.Error()
				switch {
				case errors.Is(err, tiktok.ErrNeedLogin):
					a.signedIn = false
					a.openTikTokLogin()
				case errors.Is(err, dy.ErrNeedLogin):
					a.recheckLogin(onOff(want, "关注", "取消关注"))
				case a.verifyPassport(err, func(b []byte) {
					st, err := dy.FollowStatus(b, want)
					if err != nil {
						a.toast = onOff(want, "关注", "取消关注") + "没成功：" + err.Error()
						return
					}
					a.adjustProfileFollowers(secUID, step)
					a.followed(secUID, name, st, want, isTT, nil, time.Time{})
				}):
				}
				return
			}
			a.followed(secUID, name, st, want, isTT, video, nav)
		})
	}()
}

// followed shows secUID's follow, st, as Douyin took it, and on a follow
// from video's slot, still shown as nav left it, the follow's confirmation.
// isTT is the platform the follow was sent on.
func (a *app) followed(secUID, name string, st int, want, isTT bool, video *slot, nav time.Time) {
	a.followState[secUID] = st
	step := -1
	if want {
		step = 1
	}
	if a.me.Following+step >= 0 {
		a.me.Following += step
	}
	if want {
		if video != nil && video.v.AuthorID == secUID && a.mode == modeDouyin && a.shownVideo() == video && a.lastNav == nav {
			a.followConfirmation = followConfirmation{video, a.clockNow().Add(followConfirmationTime)}
		}
		if name != "" {
			a.toast = "已关注 " + name
		} else {
			a.toast = "已关注"
		}
	} else {
		a.toast = "已取消关注"
	}
	// 关注's list has changed: fetched now, or as 关注 is next entered.
	if a.isTikTok() == isTT {
		a.accountSync().follows.at = time.Time{}
		a.refreshFollows()
	}
}

func (a *app) adjustProfileFollowers(secUID string, delta int) {
	for _, p := range a.pages {
		if p.user != nil && p.user.ID == secUID && p.user.Followers+delta >= 0 {
			p.user.Followers += delta
		}
	}
	for _, stack := range a.stacks {
		for _, p := range stack {
			if p.user != nil && p.user.ID == secUID && p.user.Followers+delta >= 0 {
				p.user.Followers += delta
			}
		}
	}
}

// write turns s's on (its like or save) the other way, n (its count) with
// it, at once on screen, and has send tell Douyin. Pressed again while a
// write is on its way, the screen turns at once too, and once that write is
// back what the screen shows goes next, so Douyin keeps the last press.
// A write Douyin did not take puts the screen back as Douyin has it.
func (a *app) write(s *slot, busy, on *bool, n *int, send func(string, bool) error, what string) {
	if send == nil || s.v.Live != nil {
		return
	}
	turn(on, n, !*on)
	if !*busy {
		a.sendWrite(s, busy, on, n, send, what, !*on)
	}
}

// turn sets on to want, n counting it.
func turn(on *bool, n *int, want bool) {
	if *on != want {
		*on, *n = want, *n+onOff(want, 1, -1)
	}
}

// sendWrite sends what on shows; had is what Douyin has till it takes it.
func (a *app) sendWrite(s *slot, busy, on *bool, n *int, send func(string, bool) error, what string, had bool) {
	want, id := *on, s.v.ID
	*busy = true
	go func() {
		err := send(id, want)
		a.post(func() {
			*busy = false
			if err == nil {
				if *on != want { // pressed again meanwhile
					a.sendWrite(s, busy, on, n, send, what, want)
				}
				return
			}
			turn(on, n, had)
			a.toast = onOff(want, "", "取消") + what + "没成功：" + err.Error()
			switch {
			case errors.Is(err, tiktok.ErrNeedLogin):
				a.signedIn = false
				a.openTikTokLogin()
			case errors.Is(err, tiktok.ErrVerify):
				a.verifyTikTok(id, nil)
			case errors.Is(err, dy.ErrNeedLogin):
				a.recheckLogin(onOff(want, "", "取消") + what)
			case a.verifyPassport(err, func([]byte) {
				turn(on, n, want)
				a.toast = "验证通过，已" + onOff(want, "", "取消") + what
			}):
			}
		})
	}()
}

// find is the comment or the reply of sh with the given ID, or nil.
func (sh *sheet) find(id string) *dy.Comment {
	for i := range sh.items {
		if sh.items[i].ID == id {
			return &sh.items[i]
		}
	}
	for _, th := range sh.threads {
		for i := range th.items {
			if th.items[i].ID == id {
				return &th.items[i]
			}
		}
	}
	return nil
}

// toggleCommentLike likes the comment of sh with the given ID, or takes the like
// back, as like does a video's: at once on screen, put back if Douyin did
// not take it.
func (a *app) toggleCommentLike(sh *sheet, id string, reply bool) {
	cm := sh.find(id)
	if cm == nil || sh.liking[id] || a.likeComment == nil {
		return
	}
	want, step := !cm.Liked, 1
	if !want {
		step = -1
	}
	cm.Liked, cm.Likes = want, cm.Likes+step
	if sh.liking == nil {
		sh.liking = map[string]bool{}
	}
	sh.liking[id] = true
	video := sh.v.ID
	go func() {
		err := a.likeComment(video, id, reply, want)
		a.post(func() {
			delete(sh.liking, id)
			if err == nil {
				return
			}
			if cm := sh.find(id); cm != nil { // the list may have grown meanwhile: find it again
				cm.Liked, cm.Likes = !want, cm.Likes-step
			}
			a.toast = onOff(want, "", "取消") + "赞评论没成功：" + err.Error()
			switch {
			case errors.Is(err, tiktok.ErrNeedLogin):
				a.signedIn = false
				a.openTikTokLogin()
			case errors.Is(err, tiktok.ErrVerify):
				a.verifyTikTok(video, nil)
			case errors.Is(err, dy.ErrNeedLogin):
				a.recheckLogin(onOff(want, "", "取消") + "赞评论")
			case a.verifyPassport(err, func([]byte) {
				if cm := sh.find(id); cm != nil && cm.Liked != want {
					cm.Liked, cm.Likes = want, cm.Likes+step
				}
				a.toast = "验证通过，已" + onOff(want, "", "取消") + "赞评论"
			}):
			}
		})
	}()
}

func (a *app) recheckLogin(what string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		st := a.web.checkSignedIn(ctx)
		cancel()
		a.post(func() {
			a.applyLoginRecheck(what, st)
		})
	}()
}

func (a *app) applyLoginRecheck(what string, st loginCheck) {
	if st != loginCheckInvalid {
		a.toast = what + "没成功：抖音没接受，登录还在，请稍后再试"
		return
	}
	a.signedIn = false
	a.openLogin()
}

// verifyPassport, for a write Douyin held for the account's identity
// verification (dy.ErrVerifyPassport, #260), shows douyinHome over the
// window and has it send the held write again: on that answer Douyin's SDK
// brings its 短信 / 扫码 verification up over the page, and once the user is
// through the write goes once more. landed runs with Douyin's answer when
// it took the write; nothing else sends it again, so it lands at most once.
// It tells whether err was such a write.
func (a *app) verifyPassport(err error, landed func([]byte)) bool {
	var pe *dy.PassportError
	if !errors.As(err, &pe) {
		return false
	}
	if a.loginOpen { // the panel holds the page for something else: this write stays refused
		return true
	}
	wasFull := a.web.v != nil && !a.web.signOnly
	if err := a.web.open(douyinHome); err != nil {
		a.toast = "验证页打不开：" + err.Error()
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	a.loginOpen, a.web.layout = true, true
	a.login = login{verify: true, stop: cancel}
	a.loginGen++
	gen := a.loginGen
	go func() {
		defer cancel()
		if wasFull { // past the old document, as verify waits
			select {
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
			}
		}
		b, err := a.passPassport(ctx, pe)
		if err == nil && a.c != nil {
			_ = a.c.RefreshGuard()
		}
		a.post(func() {
			if a.loginGen != gen { // closed already
				return
			}
			a.loginOpen, a.web.layout, a.login = false, false, login{}
			a.loginGen++
			if err != nil {
				a.web.destroy() // not its failed verification for the next try
				a.toast = "身份验证没有完成：" + err.Error()
				return
			}
			a.web.touch()
			landed(b)
		})
	}()
	return true
}

// passPassport sends pe's write from the laid-out page until Douyin takes
// it: held again, it waits for Douyin's verification to come up over the
// page and go, then sends it once more, three times at most.
func (a *app) passPassport(ctx context.Context, pe *dy.PassportError) ([]byte, error) {
	if _, err := a.web.Eval(ctx, `while (!(innerWidth > 0 && innerHeight > 0)) await new Promise(r => setTimeout(r, 100));
while (document.readyState !== "complete") await new Promise(r => setTimeout(r, 100));
return true;`); err != nil {
		return nil, err
	}
	for round := 1; ; round++ {
		b, err := pe.Resend(ctx)
		if !errors.Is(err, dy.ErrVerifyPassport) || round == 3 {
			return b, err
		}
		if !a.web.waitCaptcha(ctx, true, 15*time.Second) {
			return nil, errors.New("抖音的身份验证没有出现，可在抖音 App 里完成验证后再试")
		}
		if !a.web.waitCaptcha(ctx, false, 0) {
			return nil, ctx.Err()
		}
	}
}

// waitCaptcha waits, up to within (none: as long as ctx), until the page
// shows Douyin's verification, or with shown false until it no longer does.
func (w *web) waitCaptcha(ctx context.Context, shown bool, within time.Duration) bool {
	if within > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, within)
		defer cancel()
	}
	for {
		switch w.captchaState(ctx) {
		case captchaShown, captchaHidden:
			if shown {
				return true
			}
		case captchaNone:
			if !shown {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// loadShareFriends asks again whom Douyin's share panel offers, as the
// panel opens: they change as the user messages people (#53).
func (a *app) loadShareFriends() {
	if a.friendsToShare == nil || a.shareLoading {
		return
	}
	a.shareLoading = true
	go func() {
		us, err := a.friendsToShare()
		a.post(func() {
			a.shareLoading = false
			if err != nil {
				a.shareMsg = "朋友列表没载入：" + err.Error()
				return
			}
			a.shareFriends, a.shareMsg = us, ""
		})
	}()
}

// openShare opens v's share panel: whom to share to asked again, and v's
// page loaded meanwhile, where the sharing goes, so a pick finds it up (#134).
func (a *app) openShare(v dy.Video) {
	a.loadShareFriends()
	if a.prepareShare == nil || !a.signedIn {
		return
	}
	go func() {
		if err := a.prepareShare(v); err != nil {
			log.Printf("douyin: share page not loaded ahead: %v", err)
		}
	}()
}

// shareTo sends v to u in a direct message, the panel's button showing how
// it goes; one that fails can be tried again, and says why.
func (a *app) shareTo(v dy.Video, u dy.Sharee) {
	if a.sendShare == nil {
		return
	}
	if a.shared == nil {
		a.shared = map[string]string{}
	}
	key := v.ID + "|" + u.ID
	a.shared[key] = "sending"
	go func() {
		err := a.sendShare(v, u)
		a.post(func() {
			if err != nil {
				delete(a.shared, key)
				a.toast = "没分享给" + u.Name + "：" + err.Error()
				return
			}
			a.shared[key] = "done"
		})
	}()
}

// seek has s's video go on from t: its picture a few frames on, its sound
// at once, its bullet comments loaded again from there.
func (a *app) seek(s *slot, t time.Duration) {
	if s.dec == nil && (s.live == nil || s.v.Live != nil) {
		return
	}
	t = max(0, min(t, s.v.Duration-time.Second))
	if s.live != nil {
		s.live.Seek(t)
	} else {
		s.dec.seek(t)
	}
	if s.ap != nil {
		s.ap.Seek(t)
	}
	s.lastAt = t // not a loop, which 连播 would take for the end
	s.seekTarget, s.seeking = t, true
	s.clearDanmaku()
	s.dmTo, s.dmLoading = max(0, t-a.dmVideoFlight())/(32*time.Second)*(32*time.Second), false
	s.dmGen++
}

// setQuality reopens in q at the saved position, canceling obsolete loads.
func (a *app) setQuality(q string) {
	if q == a.quality {
		return
	}
	a.quality = q
	if a.held != nil {
		a.release(a.held)
	}
	for _, p := range a.pages {
		for _, s := range p.list {
			if s.v.Live == nil {
				a.release(s)
			}
		}
	}
	a.fill()
}

// setLiveQuality reopens live rooms in q, keeping fresh room streams intact.
func (a *app) setLiveQuality(q string) {
	if q == a.liveQuality {
		return
	}
	a.liveQuality = q
	if a.held != nil && a.held.v.Live != nil {
		a.held.liveFrom = 0 // the chosen stream comes first
		a.release(a.held)
	}
	for _, p := range a.pages {
		for _, s := range p.list {
			if s.v.Live != nil {
				s.liveFrom = 0
				a.release(s)
			}
		}
	}
	a.fill()
}

// volumeNow is the volume streams play at, which the player of a stream
// reads as it plays; the view sets it.
var volumeNow atomicFloat

// loudnessNormNow is whether streams level their loudness (音量均衡): a
// stream takes it as it opens, and again whenever its sound is set.
var loudnessNormNow atomic.Bool

// atomicFloat is a float64 that goroutines read and write.
type atomicFloat struct{ bits atomic.Uint64 }

func (f *atomicFloat) Load() float64   { return math.Float64frombits(f.bits.Load()) }
func (f *atomicFloat) Store(v float64) { f.bits.Store(math.Float64bits(v)) }

// loudness is the gain the sound plays at: the volume, or none when muted.
func (a *app) loudness() float64 {
	if a.muted {
		return 0
	}
	return a.volume
}

// setVolume sets the sound of every video, muted or at v from 0 to 1.
func (a *app) setVolume(v float64, muted bool) {
	a.volume, a.muted = max(0, min(1, v)), muted
	g := a.loudness()
	volumeNow.Store(g)
	for _, p := range a.pages {
		for _, s := range p.list {
			if s.ap != nil {
				s.ap.SetVolume(g)
			}
			if s.live != nil {
				s.live.SetLoudnessNorm(loudnessNormNow.Load())
				s.live.SetVolume(g)
			}
			if s.music != nil {
				s.music.SetLoudnessNorm(loudnessNormNow.Load())
				s.music.SetVolume(g)
			}
		}
	}
	if a.clip != nil {
		if a.clip.pl.ap != nil {
			a.clip.pl.ap.SetVolume(g)
		}
		if a.clip.pl.live != nil {
			a.clip.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
			a.clip.pl.live.SetVolume(g)
		}
	}
	a.hgApplyVolume(a.sound(modeHongguo))
	a.biliApplyVolume(a.sound(modeBili))
	a.ytApplyVolume(a.sound(modeYouTube))
	a.rrApplyVolume(a.sound(modeRenren))
	a.tvApplyVolume(a.sound(modeTVBox))
	a.liveApplyVolume()
}

// setLoudnessNorm turns 音量均衡 on or off for every stream, open or not.
func (a *app) setLoudnessNorm(on bool) {
	a.loudnessNorm = on
	loudnessNormNow.Store(on)
	a.setVolume(a.volume, a.muted) // each player sets its sound with loudnessNormNow
}

// toggleLater puts v in 稍后再看, or takes it out: at once on screen, then
// on Douyin, the screen put back if Douyin did not take it.
func (a *app) toggleLater(v dy.Video) {
	if a.setLater == nil || a.isTikTok() || a.laterBusy[v.ID] || v.Live != nil { // setLater is Douyin's
		return
	}
	if a.later == nil {
		a.later, a.laterBusy = map[string]bool{}, map[string]bool{}
	}
	on := !a.later[v.ID]
	a.later[v.ID], a.laterBusy[v.ID] = on, true
	go func() {
		err := a.setLater(v.ID, on)
		a.post(func() {
			delete(a.laterBusy, v.ID)
			if err != nil {
				a.later[v.ID] = !on
				a.toast = onOff(on, "加入", "移出") + "稍后再看没成功：" + err.Error()
				a.verifyPassport(err, func([]byte) {
					a.later[v.ID] = on
					a.toast = onOff(on, "已加入稍后再看", "已移出稍后再看")
				})
				return
			}
			a.toast = onOff(on, "已加入稍后再看", "已移出稍后再看")
		})
	}()
}

// sendBullet posts what is written as a bullet comment on s's video, where
// it plays: it flies at once, and goes back off it if Douyin refused it.
func (a *app) sendBullet(s *slot) {
	text := strings.TrimSpace(a.dmText)
	if text == "" || a.sendDanmaku == nil || s.v.Live != nil {
		return
	}
	if n := len([]rune(text)); n > 50 {
		a.toast = fmt.Sprintf("弹幕最多 50 个字，现在 %d 个", n)
		return
	}
	at := s.at()
	d := dy.Danmaku{At: at + 300*time.Millisecond, Text: text}
	i := sort.Search(len(s.danmaku), func(i int) bool { return s.danmaku[i].At > d.At })
	s.danmaku = slices.Insert(s.danmaku, i, d)
	s.dm.own = d
	a.dmText, a.dmOff = "", false
	id := s.v.ID
	go func() {
		err := a.sendDanmaku(id, at, text)
		a.post(func() {
			if err != nil {
				if j := slices.Index(s.danmaku, d); j >= 0 {
					s.danmaku = slices.Delete(s.danmaku, j, j+1)
				}
				a.toast = "弹幕没发出去：" + err.Error()
				a.verifyPassport(err, func([]byte) { a.toast = "弹幕已发送" })
				return
			}
			a.toast = "弹幕已发送"
		})
	}()
}

// setPip opens 小窗, which plays the current video over other windows, or
// closes it; the main window shows the video's cover meanwhile, minimized
// out of the way as 小窗 opens (#177): leavePip brings it back.
func (a *app) setPip(on bool) {
	if on == a.pipOn {
		return
	}
	a.pipOn = on
	if !on {
		a.pipVideo.hide()
		if a.pip != nil {
			w := a.pip
			a.pip = nil
			w.Close()
		}
		a.redraw()
		return
	}
	a.pipRatio = 0    // shaped to the picture as it first shows
	if a.win == nil { // a test's view
		return
	}
	a.pip = mygo.NewWindow(mygo.WindowOptions{
		Title:           tl("MyEnjoy 小窗"),
		Width:           480,
		Height:          270,
		MinWidth:        240,
		MinHeight:       135,
		StateKey:        "pip",
		Frameless:       true,
		BackgroundColor: "#000000",
		Content:         ui.View(a.pipView),
	})
	a.pip.SetAlwaysOnTop(true)
	a.pip.SetOpacity(1 - a.seeThrough)
	w := a.pip
	w.OnClosed(func() {
		if a.pip == w { // closed from its own window
			a.pipVideo.hide()
			a.pip, a.pipOn = nil, false
			a.showMain()
			a.redraw()
		}
	})
	a.win.Minimize()
}

// pipMinSide is the least 小窗's shorter side can be.
const pipMinSide = 135

// fitPip shapes 小窗 to a picture w×h as it shows, and again as another of
// another shape plays or a live stream's size comes (#252): a portrait
// picture gets a portrait window, not a landscape one with bars beside it,
// and resizing keeps that shape. 小窗方向 fixed to 竖屏 or 横屏 (#371)
// keeps 9:16 or 16:9 whatever plays, the picture contained in it.
func (a *app) fitPip(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	w, h = pipFrame(a.pipShape, w, h)
	r := float64(w) / float64(h)
	if math.Abs(r-a.pipRatio) < 0.01 {
		return
	}
	a.pipRatio = r
	if a.pip == nil {
		return
	}
	cw, ch := a.pip.ContentSize()
	nw, nh := pipFit(cw, ch, w, h)
	a.pip.SetMinimumSize(onOff(w >= h, pipMinSide*16/9, pipMinSide), onOff(w >= h, pipMinSide, pipMinSide*16/9))
	a.pip.SetAspectRatio(r)
	a.pip.SetContentSize(nw, nh)
}

// pipShapes are 小窗方向's choices, in the order its button goes through
// them (#371).
var pipShapes = []struct{ value, label string }{{"", "自动"}, {"portrait", "竖屏"}, {"landscape", "横屏"}}

// pipFrame is the shape 小窗 takes for a picture w×h: its own, or 9:16 or
// 16:9 as 小窗方向 fixes it.
func pipFrame(shape string, w, h int) (int, int) {
	switch shape {
	case "portrait":
		return 9, 16
	case "landscape":
		return 16, 9
	}
	return w, h
}

// setPipShape picks 小窗方向, 小窗 reshaped as its next frame shows.
func (a *app) setPipShape(shape string) {
	a.pipShape, a.pipRatio = shape, 0
	a.redraw()
}

// pipStep is 小窗's wheel and ↑/↓ (#371): step, its 上一个 or 下一个,
// at most once in 400 ms, as the main window's wheel steps, a
// trackpad's swipe once.
func (a *app) pipStep(step func(int), d int) {
	if now := a.clockNow(); now.Sub(a.pipNavAt) >= 400*time.Millisecond {
		a.pipNavAt = now
		step(d)
		a.redraw()
	}
}

// pipFit is the size 小窗 of cw×ch takes for a picture w×h: its longer side
// kept, so a 小窗 made bigger stays so, the other one to the picture's
// shape, never under pipMinSide.
func pipFit(cw, ch, w, h int) (int, int) {
	long := max(cw, ch, pipMinSide*16/9)
	if w >= h {
		return long, max(pipMinSide, long*h/w)
	}
	return max(pipMinSide, long*w/h), long
}

// leavePip, from 小窗's 回到主窗口 and Escape, plays the video in the main
// window again, brought back from where setPip minimized it.
func (a *app) leavePip() {
	a.setPip(false)
	a.showMain()
}

// showMain brings the main window back up, minimized or not.
func (a *app) showMain() {
	if a.win != nil {
		a.win.Restore()
		a.win.Focus()
	}
}

// syncAlwaysOnTop applies the main window's always-on-top state without
// changing workspace visibility (stays on the current macOS Space).
// A pinned window is as see-through as the user set, an unpinned one opaque.
func (a *app) syncAlwaysOnTop() {
	if a.win != nil {
		a.win.SetAlwaysOnTop(a.alwaysOnTop)
		if !a.stealth.hides(a.win) { // 隐身模式 gives it back as it shows
			a.win.SetOpacity(1 - onOff(a.alwaysOnTop, a.seeThrough, 0))
		}
	}
	if a.pip != nil && !a.stealth.hides(a.pip) {
		a.pip.SetOpacity(1 - a.seeThrough)
	}
}

const maxSeeThrough = 0.7

// seeThroughSteps are the pin button's menu's, opaque first.
var seeThroughSteps = []float64{0, 0.2, 0.4, 0.6}

func seeThroughLabel(v float64) string {
	if v == 0 {
		return "不透明"
	}
	return fmt.Sprintf("透明度 %d%%", int(math.Round(v*100)))
}

// setSeeThrough makes the windows on top v see-through, in tenths, for
// watching over other work (#15), as the keys, the pin button's menu and
// the settings' slider do.
func (a *app) setSeeThrough(v float64) {
	a.seeThrough = min(maxSeeThrough, max(0, math.Round(v*10)/10))
	a.syncAlwaysOnTop()
}

// pickSeeThrough sets it from the keys or the pin button's menu, and out of
// 小窗 pins the main window if it is to be see-through, as one under the
// others has no use for it.
func (a *app) pickSeeThrough(v float64) {
	if a.pip == nil && v > 0.05 {
		a.alwaysOnTop = true
	}
	a.setSeeThrough(v)
	a.toast = seeThroughLabel(a.seeThrough)
}

// toggleAlwaysOnTop pins the main window over the others, or not, for this
// session.
func (a *app) toggleAlwaysOnTop() {
	a.alwaysOnTop = !a.alwaysOnTop
	a.syncAlwaysOnTop()
	a.toast = onOff(a.alwaysOnTop, "已置顶窗口，"+seeThroughKeyName+" 调透明度", "已取消置顶")
}

// minSpeed and maxSpeed bound the speed; the menus' speeds are presets in it.
const minSpeed, maxSpeed = 0.25, 4.0

// setSpeed plays m's videos at s, kept within the bounds to the hundredth,
// and the ones to come; the other modes keep their own (#217). What is not a
// speed plays at 1x.
func (a *app) setSpeed(m appMode, s float64) {
	a.speeds[m] = clampSpeed(s)
	a.speedDue = time.Time{}
	a.applyRate()
}

func clampSpeed(s float64) float64 {
	if math.IsNaN(s) || math.IsInf(s, 0) || s <= 0 {
		return 1
	}
	return math.Round(min(max(s, minSpeed), maxSpeed)*100) / 100
}

// speedSettle is how long the speed keys wait for another press before the
// players take the speed, so a run of presses changes each rate once (#26).
const speedSettle = 120 * time.Millisecond

// keySpeed records the speed a key chose; settleSpeed plays it once the
// presses stop.
func (a *app) keySpeed(s float64) {
	a.speeds[a.mode] = clampSpeed(s)
	a.speedDue = time.Now().Add(speedSettle)
}

// settleSpeed plays the speed the keys chose once speedSettle has passed
// since the last press. Run every frame.
func (a *app) settleSpeed(c *ui.Context) {
	if a.speedDue.IsZero() {
		return
	}
	if wait := time.Until(a.speedDue); wait > 0 {
		c.After(wait)
		return
	}
	a.speedDue = time.Time{}
	a.applyRate()
}

// applyRate plays every mode's videos at its rateOf, and the ones to come.
// 抖音 and TikTok share a.pages, which hold the one of them showing.
func (a *app) applyRate() {
	a.speedBits.Store(math.Float64bits(a.rate()))
	r := a.rateOf(onOff(a.mode == modeTikTok, modeTikTok, modeDouyin))
	for _, p := range a.pages {
		for _, sl := range p.list {
			if sl.ap != nil {
				sl.ap.SetSpeed(r)
			}
			if sl.live != nil && sl.v.Live == nil {
				sl.live.SetSpeed(r)
			}
		}
	}
	a.hgApplySpeed(a.rateOf(modeHongguo))
	a.biliApplySpeed(a.rateOf(modeBili))
	a.ytApplySpeed(a.rateOf(modeYouTube))
	a.rrApplySpeed(a.rateOf(modeRenren))
	a.tvApplySpeed(a.rateOf(modeTVBox))
}

func (s *slot) pruneDanmaku(at, flightDur time.Duration) {
	if flightDur <= 0 {
		flightDur = flight
	}
	gone := at - flightDur - s.dm.linger
	if i := sort.Search(len(s.danmaku), func(i int) bool { return s.danmaku[i].At >= gone }); i > 0 {
		for _, d := range s.danmaku[:i] {
			if s.dm.held[d] != nil { // flies behind its time: the layer lets go of it once gone
				continue
			}
			delete(s.dm.lane, d)
			delete(s.dm.group, d)
		}
		s.danmaku = slices.Delete(s.danmaku, 0, i)
		for k, g := range s.dm.repeat {
			if g.until < at {
				delete(s.dm.repeat, k)
			}
		}
	}
}

// loadDanmaku loads s's bullet comments for the next 32 seconds, as Douyin's
// page does, once the video nears where they end.
func (a *app) loadDanmaku(s *slot, at time.Duration) {
	flightDur := a.dmVideoFlight()
	s.pruneDanmaku(at, flightDur)
	if !s.dmLoading { // Skip windows missed while hidden, keeping comments still in flight.
		s.dmTo = max(s.dmTo, max(0, at-flightDur)/(32*time.Second)*(32*time.Second))
	}
	if a.dmOff || a.c == nil || s.dmLoading || isLocalVideo(s.v) || s.dmTo >= s.v.Duration || at+5*time.Second < s.dmTo {
		return
	}
	s.dmLoading = true
	from, gen := s.dmTo, s.dmGen
	go func() {
		ds, err := a.c.Danmaku(s.v.ID, s.v.Duration, from, from+32*time.Second)
		a.post(func() {
			if gen != s.dmGen { // a seek came meanwhile
				return
			}
			s.dmLoading = false
			if err != nil {
				log.Printf("danmaku %s: %v", s.v.ID, err)
				s.dmTo = s.v.Duration // not again for this video
				return
			}
			s.danmaku, s.dmTo = append(s.danmaku, ds...), from+32*time.Second
		})
	}()
}

type commentRowKind uint8

const (
	rowComment commentRowKind = iota
	rowReply
	rowReplyActions
	rowFooter
)

type commentRow struct {
	kind commentRowKind
	ci   int
	ri   int
}

// sheet is the comments of the current video, loaded a page at a time.
type sheet struct {
	total    int
	items    []dy.Comment
	next     dy.Pager[dy.Comment]
	fetching bool
	done     bool
	msg      string
	verified bool // Douyin's verification passed for comments once: not asked again
	list     ui.ListState
	rows     []commentRow

	threads map[string]*thread       // the replies of comments, by comment ID, once asked for
	liking  map[string]bool          // the comments, by ID, whose like is on its way
	trans   map[string]*commentTrans // TikTok comments' translations, by comment ID, once asked for (#51)
	draft   commentDraft             // the comment being composed at the bottom of the panel

	// tab is the tab asked for, which the tabs mark at once. While fading,
	// from is still on screen until it has faded out (commentPanel).
	tab              sheetTab
	from             sheetTab
	fading           bool
	v                dy.Video
	mix, author, rel *sheetFeed // the other tabs' videos, loaded once each shows (feed)

	searchPrompt dy.SearchPrompt // the 大家都在搜 word atop the comments
	searchAsked  bool            // Douyin asked for one, v carrying none
}

// sheetTab is what the panel beside the video shows, in Douyin's order.
type sheetTab uint8

const (
	sheetTabComments sheetTab = iota
	sheetTabMix
	sheetTabAuthor
	sheetTabRelated
)

// sheetTabs are the tabs' labels, and what each says with no videos.
var sheetTabs = [...]struct{ label, empty string }{
	sheetTabComments: {"评论", ""},
	sheetTabMix:      {"合集", "合集里还没有视频"},
	sheetTabAuthor:   {"TA的作品", "还没有作品"},
	sheetTabRelated:  {"相关推荐", "没有相关推荐"},
}

// sheetTabOrder is where each tab shows beside the video. TA的作品 leads,
// left of 评论; the enum stays as it is so its values keep their meaning.
var sheetTabOrder = []sheetTab{sheetTabAuthor, sheetTabComments, sheetTabMix, sheetTabRelated}

// tabShows reports whether tab t has a place beside v.
func (a *app) tabShows(t sheetTab, v dy.Video) bool {
	switch t {
	case sheetTabMix:
		return !a.isTikTok() && v.Mix.ID != ""
	case sheetTabAuthor:
		return v.AuthorID != ""
	case sheetTabRelated:
		return !a.isTikTok()
	}
	return true
}

// sheetFeed is the videos of a tab beside the comments, loaded a page at a
// time. Once one of them plays from the tab, page plays them and fetches
// for both: a pager gives each page once, so two fetching would each miss
// what the other got.
type sheetFeed struct {
	items       []dy.Video
	next        dy.Pager[dy.Video]
	busy        bool
	done        bool
	msg         string
	startCursor int64 // where it begins, 0 its start: 合集's episodes skipped, a late one opened; TA的作品's publish time in ms, 正在播放 jumped (jumpWorks)
	page        *page

	// TA的作品's: its author, asked for once and filled in when Douyin
	// answers (loadAuthorProfile), and where the grid is scrolled to.
	profile *dy.User
	list    ui.ListState

	// TA的作品's 正在播放 pressed: the video playing is looked for until it
	// shows (locatePlaying), and how many pages that has fetched.
	seeking   bool
	seekPages int
	recenter  int // the row to centre again once the page after it loads, or 0
}

// feed is the videos of tab t, made empty the first time.
func (sh *sheet) feed(t sheetTab) *sheetFeed {
	var f **sheetFeed
	switch t {
	case sheetTabMix:
		f = &sh.mix
	case sheetTabAuthor:
		f = &sh.author
	case sheetTabRelated:
		f = &sh.rel
	default:
		return nil
	}
	if *f == nil {
		*f = &sheetFeed{}
		if t == sheetTabMix && sh.v.Mix.Episode > 15 {
			(*f).startCursor = int64(sh.v.Mix.Episode - 4)
		}
	}
	return *f
}

// videos is f's list, its page's once one plays it, and whether more are
// loading, all there, or failed.
func (f *sheetFeed) videos() (vs []dy.Video, busy, done bool, msg string) {
	p := f.page
	if p == nil {
		return f.items, f.busy, f.done, f.msg
	}
	if len(p.list) != len(f.items) {
		f.items = f.items[:0]
		for _, s := range p.list {
			f.items = append(f.items, s.v)
		}
	}
	return f.items, p.fetching, p.done || p.next == nil, p.msg
}

// thread is a comment's replies, shown under it while open, loaded a page
// at a time.
type thread struct {
	video, cid string // the comment's
	items      []dy.Comment
	next       dy.Pager[dy.Comment]
	open       bool
	fetching   bool
	done       bool
	msg        string
	verified   bool // Douyin's verification passed for it once: not asked again
}

// videoSheet reuses the tabs and any prefetched comments for this video.
func (a *app) videoSheet(s *slot) *sheet {
	if s.comments == nil {
		var next dy.Pager[dy.Comment]
		if a.isTikTok() && a.tt != nil {
			next = a.tt.Comments(s.v.ID)
		} else if a.c != nil {
			next = a.c.Comments(s.v.ID)
		}
		s.comments = &sheet{total: s.v.Comments, next: next, done: next == nil, v: s.v, searchPrompt: s.v.CommentSearch}
	}
	return s.comments
}

func (a *app) comments(s *slot) {
	a.notes, a.dms = nil, nil
	a.sheet = a.videoSheet(s)
	a.showSheetTab(a.sheet, sheetTabComments)
}

func (a *app) toggleVideoSheet(s *slot, tab sheetTab) {
	if s.v.Live != nil || !a.tabShows(tab, s.v) {
		return
	}
	switch {
	case a.sheet == nil:
		a.notes, a.dms = nil, nil
		a.sheet = a.videoSheet(s)
		a.showSheetTab(a.sheet, tab)
	case a.sheet.tab == tab:
		a.sheet = nil
	default:
		a.pickSheetTab(a.sheet, tab)
	}
}

// followSheet opens the panel beside s as prev was beside the video before:
// on its tab, where s has it, with the series and the works prev loaded
// where s shares them. A live room has no panel.
func (a *app) followSheet(s *slot, prev *sheet) {
	if s == nil || s.v.Live != nil {
		a.sheet = nil
		return
	}
	if prev == nil {
		a.comments(s)
		return
	}
	a.notes, a.dms = nil, nil
	sh := a.videoSheet(s)
	a.sheet = sh
	if prev == sh {
		return
	}
	if prev.mix != nil && prev.v.Mix.ID != "" && prev.v.Mix.ID == sh.v.Mix.ID {
		sh.mix = prev.mix
	}
	if prev.author != nil && prev.v.AuthorID != "" && prev.v.AuthorID == sh.v.AuthorID {
		sh.author = prev.author
	}
	a.showSheetTab(sh, prev.tab)
}

// showSheetTab shows tab t of sh, the comments where sh's video has no such tab,
// its videos loading the first time.
func (a *app) showSheetTab(sh *sheet, t sheetTab) {
	if !a.tabShows(t, sh.v) {
		t = sheetTabComments
	}
	sh.tab, sh.fading, sh.draft.emojiOpen = t, false, false
	if t == sheetTabComments {
		if len(sh.items) == 0 && sh.next != nil {
			a.moreComments(sh)
		}
		if a.signedIn && !a.isTikTok() {
			a.web.warm()
		}
	} else if f := sh.feed(t); len(f.items) == 0 && f.page == nil {
		a.moreFeed(sh, t)
	}
}

// pickSheetTab shows tab t of sh as its tab was pressed: the tab on screen
// fades out before t fades in. A press before it has faded goes to its own
// tab from the one still on screen.
func (a *app) pickSheetTab(sh *sheet, t sheetTab) {
	shown := sh.shown()
	a.showSheetTab(sh, t)
	sh.from, sh.fading = shown, shown != sh.tab
}

// shown is the tab on screen: the one fading out, else the one asked for.
func (sh *sheet) shown() sheetTab { return onOff(sh.fading, sh.from, sh.tab) }

// loadAuthorProfile asks once for the profile atop sh's TA的作品. The
// author's feed holds it, and the videos stepped through by the same
// author share that feed (followSheet), so they don't ask again.
func (a *app) loadAuthorProfile(sh *sheet) {
	f := sh.feed(sheetTabAuthor)
	if f.profile != nil || sh.v.AuthorID == "" {
		return
	}
	var get func(string) (dy.User, error)
	switch {
	case a.isTikTok() && a.tt != nil:
		tt, handle := a.tt, sh.v.AuthorHandle
		get = func(id string) (dy.User, error) { return tt.ProfileWithHandle(id, handle) }
	case !a.isTikTok() && a.c != nil:
		get = a.c.Profile
	default:
		return
	}
	u, id := &dy.User{}, sh.v.AuthorID
	f.profile = u
	go func() {
		if got, err := get(id); err == nil {
			a.post(func() { *u = got })
		}
	}()
}

// loadCommentSearchPrompt asks Douyin for the 大家都在搜 word of sh's video,
// once, when its feed entry carried none.
func (a *app) loadCommentSearchPrompt(sh *sheet) {
	if sh.searchAsked || sh.searchPrompt.Word != "" || a.isTikTok() || a.c == nil || sh.v.ID == "" {
		return
	}
	sh.searchAsked = true
	c, id := a.c, sh.v.ID
	go func() {
		if p, err := c.CommentSearchPrompt(id); err == nil && p.Word != "" {
			a.post(func() { sh.searchPrompt = p })
		}
	}()
}

// prefetchComments fetches the first page of s's comments: Douyin takes some
// 0.3–0.45 s to give them (measured 2026-11-19), which the panel waited
// out empty. Not before s has played a moment, so as not to ask for every
// video flicked past.
func (a *app) prefetchComments(s *slot) {
	if s.comments != nil || s.v.Live != nil {
		return
	}
	var next dy.Pager[dy.Comment]
	if a.isTikTok() && a.tt != nil {
		next = a.tt.Comments(s.v.ID)
	} else if a.c != nil {
		next = a.c.Comments(s.v.ID)
	}
	if next == nil {
		return
	}
	s.comments = &sheet{total: s.v.Comments, next: next, v: s.v, searchPrompt: s.v.CommentSearch}
	a.moreComments(s.comments)
}

// toggleReplies shows the replies to cm under it, or hides them.
func (a *app) toggleReplies(cm dy.Comment) {
	sh := a.sheet
	if sh.threads == nil {
		sh.threads = map[string]*thread{}
	}
	th := sh.threads[cm.ID]
	if th == nil {
		th = &thread{video: sh.v.ID, cid: cm.ID, next: a.replies(sh.v.ID, cm.ID)}
		sh.threads[cm.ID] = th
	}
	th.open = !th.open
	if th.open && len(th.items) == 0 {
		a.moreReplies(th)
	}
}

// moreReplies loads the next page of th.
func (a *app) moreReplies(th *thread) {
	if th.fetching || th.done {
		return
	}
	th.fetching = true
	go func() {
		cs, err := th.next()
		a.post(func() {
			th.fetching = false
			if err != nil {
				th.msg = err.Error()
				switch {
				case errors.Is(err, tiktok.ErrVerify):
					if th.verified {
						th.msg = "验证过了，TikTok 仍限制回复加载，稍后可点「展开」重试"
						th.verified = false
					} else {
						th.msg = "TikTok 需要验证，完成后会自动载入"
						a.verifyTikTok(th.video, func() { th.verified = true; a.moreReplies(th) })
					}
				case !errors.Is(err, dy.ErrVerify):
				case th.verified: // passed, and held back still: asking again would only flash the verification
					th.msg = "验证过了，抖音仍没给回复，稍后点「展开」再试"
					th.verified = false
				default:
					th.msg += "，完成后会自动载入"
					a.verify("/aweme/v1/web/comment/list/reply/?device_platform=webapp&aid=6383&channel=channel_pc_web&item_id="+th.video+
						"&comment_id="+th.cid+"&cut_version=1&cursor=0&count=20&item_type=0", func() { th.verified = true; a.moreReplies(th) })
				}
				return
			}
			th.msg, th.done, th.verified = "", len(cs) == 0, false
			th.items = append(th.items, cs...)
		})
	}()
}

// feedPager is where tab t's videos beside sh's come from; nil without a
// client. The logged-in user's own works come back none asked for as
// another's (MyPosts).
func (a *app) feedPager(sh *sheet, t sheetTab, start int64) dy.Pager[dy.Video] {
	if a.isTikTok() {
		if t == sheetTabAuthor && a.tt != nil {
			return a.tt.Posts(sh.v.AuthorID)
		}
		return nil
	}
	if a.c == nil {
		return nil
	}
	switch t {
	case sheetTabMix:
		return a.c.MixVideosFrom(sh.v.Mix.ID, start)
	case sheetTabAuthor:
		if sh.v.AuthorID == a.me.ID {
			return a.c.MyPostsFrom(sh.v.AuthorID, start)
		}
		return a.c.PostsFrom(sh.v.AuthorID, start)
	case sheetTabRelated:
		return a.c.Related(sh.v.ID)
	}
	return nil
}

// ttPostsHeldBack is what an author's videos say when TikTok answers them
// empty, as it does a device it has flagged: its own web page shows the
// profile with no videos and no captcha to pass, past five minutes and a
// new ttwid, while For You and the comments still load (#60, 2026-12-03).
// Nothing the app asks gets them, so it says so, not TikTok's raw reply.
const ttPostsHeldBack = "TikTok 暂时不让这台设备看 TA 的作品（TikTok 网页上也一样），稍后再试"

// moreFeed loads the next page of tab t's videos, through the page playing
// them once there is one.
func (a *app) moreFeed(sh *sheet, t sheetTab) {
	f := sh.feed(t)
	if f.page != nil {
		a.more(f.page)
		return
	}
	if f.busy || f.done {
		return
	}
	if f.next == nil {
		if f.next = a.feedPager(sh, t, f.startCursor); f.next == nil {
			f.done = true
			return
		}
	}
	f.busy = true
	next := f.next
	go func() {
		vs, err := next()
		a.post(func() {
			f.busy = false
			p := f.page // took the list over while this loaded: it is its
			if p != nil {
				p.fetching = false
			}
			if err != nil {
				f.msg = err.Error()
				if errors.Is(err, tiktok.ErrVerify) {
					f.msg = ttPostsHeldBack
				}
				if p != nil {
					p.msg = f.msg
				}
				return
			}
			f.msg, f.done = "", len(vs) == 0
			if p == nil {
				f.items = append(f.items, vs...)
				return
			}
			p.done = f.done
			for _, v := range vs {
				p.list = append(p.list, &slot{v: v})
			}
		})
	}()
}

// earlierEpisodes lists sh's series from its first episode, rather than
// near the one playing.
func (a *app) earlierEpisodes(sh *sheet) {
	sh.mix = &sheetFeed{}
	a.moreFeed(sh, sheetTabMix)
}

// playSheetVideo plays video i of tab t, the panel staying open on it: in
// the page already playing that list, else in a page of it, which goes on
// with more as it nears their end. 相关推荐 opens its page without the panel.
func (a *app) playSheetVideo(sh *sheet, t sheetTab, i int) {
	f := sh.feed(t)
	if p := a.cur(); p == f.page && p.plays() && i < len(p.list) {
		p.idx, p.emptyBatches, a.paused = i, 0, false
		a.followSheet(p.list[i], sh)
		a.fill()
		return
	}
	p := &page{title: "相关推荐", idx: i, next: f.next, done: f.done || f.next == nil, fetching: f.busy}
	if q := f.page; q != nil { // played before, from a page since left
		p.next, p.done, p.fetching = q.next, q.done || q.next == nil, q.fetching
	}
	for _, v := range f.items {
		p.list = append(p.list, &slot{v: v})
	}
	switch t {
	case sheetTabMix:
		p.title = mixTitle + sh.v.Mix.Name
	case sheetTabAuthor:
		p.title, p.authorID = "@"+sh.v.Author, sh.v.AuthorID
	}
	a.open(p)
	if t == sheetTabRelated {
		return
	}
	f.page = p
	a.followSheet(p.list[i], sh)
}

func (a *app) moreComments(sh *sheet) {
	if sh == nil || sh.fetching || sh.done {
		return
	}
	sh.fetching = true
	go func() {
		cs, err := sh.next()
		a.post(func() {
			sh.fetching = false
			if err != nil {
				sh.msg = err.Error()
				switch {
				case errors.Is(err, tiktok.ErrVerify):
					if sh.verified {
						sh.msg = "验证过了，TikTok 仍限制评论加载，稍后可点「重试」或在设置中登录 TikTok"
						sh.verified = false
					} else if a.sheet == sh {
						sh.msg = "TikTok 需要验证，完成后会自动载入"
						a.verifyTikTok(sh.v.ID, func() { sh.verified = true; a.moreComments(sh) })
					}
				case !errors.Is(err, dy.ErrVerify):
				case sh.verified:
					sh.msg = "验证过了，抖音仍没给评论，稍后点「重试」再试"
					sh.verified = false
				default:
					if a.sheet == sh {
						sh.msg += "，完成后会自动载入"
						a.verify("/aweme/v1/web/comment/list/?device_platform=webapp&aid=6383&channel=channel_pc_web&aweme_id="+sh.v.ID+
							"&cursor=0&count=20&item_type=0&insert_ids=&whale_cut_token=&cut_version=1&rcFT=", func() { sh.verified = true; a.moreComments(sh) })
					}
				}
				return
			}
			sh.msg, sh.done, sh.verified = "", len(cs) == 0, false
			sh.items = append(sh.items, cs...)
		})
	}()
}

// escape leaves a chat for the inbox, closes what is open beside the page,
// or else the page on top.
func (a *app) escape() {
	if a.mode == modeDouyin && a.dyCreator.open && !a.brandMenuOpen {
		a.hideDouyinCreator()
		return
	}
	if a.hubUI.open {
		a.hubUI.open = false
		return
	}
	if a.ttWeb.layout {
		a.ttWeb.layout = false
		return
	}
	if a.brandMenuOpen {
		a.brandMenuOpen = false
		return
	}
	if a.edge.open {
		a.edge = modeDock{}
		return
	}
	if a.split.on && a.split.menu != sideMenuNone { // the side bar's menu, before the side's full screen
		a.split.menu = sideMenuNone
		return
	}
	if a.split.zoomed {
		a.split.zoomed = false
		return
	}
	if a.picViewer.open {
		a.picViewer.open = false
		return
	}
	if a.settingsOpen {
		a.settingsOpen = false
		return
	}
	if a.mode == modeHongguo {
		if a.hgCloseAuthDialogs() {
			return
		}
		if a.theater || a.fullScreen() {
			a.setFullScreen(false)
			return
		}
		if a.hg != nil && a.hg.player != nil {
			hp := a.hg.player
			if hp.qualityOpen || hp.speedOpen || hp.volumeOpen || hp.dmSettingsOpen {
				hp.qualityOpen, hp.speedOpen, hp.volumeOpen, hp.dmSettingsOpen = false, false, false, false
				return
			}
		}
		if a.hg != nil && a.hg.root == hgRootOrbit && len(a.hg.stack) == 0 && a.hg.orbit.hotOpen {
			a.hg.orbit.hotOpen = false
			return
		}
		a.hgPop()
		return
	}
	if a.mode == modeBili {
		if a.bili != nil {
			if a.bili.loginOpen {
				a.biliCloseLogin()
				return
			}
			if a.bili.accountOpen {
				a.bili.accountOpen = false
				return
			}
		}
		if a.theater || a.fullScreen() {
			a.setFullScreen(false)
			return
		}
		if a.bili != nil && a.bili.player != nil {
			bp := a.bili.player
			if bp.favOpen {
				bp.favOpen = false
				return
			}
			if bp.qualityOpen || bp.speedOpen || bp.volumeOpen || bp.dmSettingsOpen || bp.subtitleOpen || bp.coinOpen {
				bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.subtitleOpen, bp.coinOpen = false, false, false, false, false, false
				return
			}
		}
		if a.bili != nil && a.bili.live != nil {
			lp := a.bili.live
			if lp.qualityOpen || lp.volumeOpen || lp.dmSettingsOpen {
				lp.qualityOpen, lp.volumeOpen, lp.dmSettingsOpen = false, false, false
				return
			}
		}
		a.biliPop()
		return
	}
	if a.mode == modeYouTube {
		if a.yt != nil {
			if a.yt.loginOpen {
				a.ytCloseLogin()
				return
			}
			if a.yt.accountOpen {
				a.yt.accountOpen = false
				return
			}
		}
		if a.theater || a.fullScreen() {
			a.setFullScreen(false)
			return
		}
		if a.yt != nil && a.yt.player != nil {
			yp := a.yt.player
			if yp.qualityOpen || yp.speedOpen || yp.volumeOpen || yp.subtitleOpen {
				yp.qualityOpen, yp.speedOpen, yp.volumeOpen, yp.subtitleOpen = false, false, false, false
				return
			}
		}
		a.ytPop()
		return
	}
	if a.mode == modeRenren {
		if a.rr != nil {
			if a.rr.loginOpen {
				a.rrCloseLogin()
				return
			}
			if a.rr.accountOpen {
				a.rr.accountOpen = false
				return
			}
		}
		if a.theater || a.fullScreen() {
			a.setFullScreen(false)
			return
		}
		if a.rrPlayerEscape() {
			return
		}
		a.rrPop()
		return
	}
	if a.mode == modeTVBox {
		a.tvEscape()
		return
	}
	if a.mode == modeFanqie {
		a.fqEscape()
		return
	}
	if a.mode == modeLive {
		a.liveEscape()
		return
	}
	if a.dmSettingsOpen || a.subtitleOpen || a.qualityOpen || a.speedOpen || a.volumeOpen || a.moreOpen || a.shareOpen {
		a.dmSettingsOpen, a.subtitleOpen, a.qualityOpen, a.speedOpen, a.volumeOpen, a.moreOpen, a.shareOpen = false, false, false, false, false, false, false
		return
	}
	if chat := a.liveChat; chat != nil && chat.gifts.open {
		chat.gifts.open = false
		return
	}
	if a.group.open {
		a.group.open = false
		return
	}
	if a.relations.open {
		a.relations.open = false
		return
	}
	if a.sheet != nil && a.sheet.draft.emojiOpen {
		a.sheet.draft.emojiOpen = false
		return
	}
	if a.theater { // out of 网页全屏 or full screen first
		a.setFullScreen(false)
		return
	}
	if a.dms != nil && a.dms.open >= 0 {
		if !a.dms.sending {
			a.dms.open = -1
		}
		return
	}
	if a.sheet != nil || a.notes != nil || a.dms != nil {
		if a.dms != nil && a.dms.sending {
			return
		}
		a.sheet, a.notes, a.dms = nil, nil, nil
		return
	}
	if a.isHome(a.cur()) && a.orbit.hotOpen {
		a.orbit.hotOpen = false
		return
	}
	a.back()
}

func (a *app) cur() *page { return a.pages[len(a.pages)-1] }

// plays reports whether p shows a video rather than its covers.
func (p *page) plays() bool { return !p.grid || p.playing }

// mixTitle starts the title of a 合集's page.
const mixTitle = "合集："

// ordered reports whether p lists videos in an order of their own, an
// author's works by date or a 合集's episodes, which 倒序连播 plays up
// (#229); a feed has none to turn around.
func (p *page) ordered() bool { return p.authorID != "" || strings.HasPrefix(p.title, mixTitle) }

// autoStep is where 连播 goes from p's video: up the list with 倒序连播
// in an ordered page, else down it.
func (a *app) autoStep(p *page) int { return onOff(a.reverseNext && p.ordered(), -1, 1) }

// hasAutoNext reports whether p has a video for 连播 to go to next.
func (a *app) hasAutoNext(p *page) bool {
	i := p.idx + a.autoStep(p)
	return i >= 0 && i < len(p.list)
}

// isLiveOnly reports whether p (or its orbit source) is a dedicated live tab.
func (p *page) isLiveOnly() bool {
	return p != nil && (p.liveOnly || (p.from != nil && p.from.liveOnly))
}

// skipsLive reports whether live rooms should be filtered out of p.
func (a *app) skipsLive(p *page) bool {
	return a.skipLive && p != nil && !p.isLiveOnly()
}

// skipsAds reports whether Douyin's ads should be filtered out of p: 推荐's
// list, and a page playing over it. An author's videos, a search's and a
// video opened by itself show what they are.
func (a *app) skipsAds(p *page) bool {
	return a.skipAds && p != nil && a.feed != nil && (p == a.feed || p.from == a.feed)
}

// skips reports whether p leaves v out of its list.
func (a *app) skips(p *page, v dy.Video) bool {
	return (v.Live != nil && a.skipsLive(p)) || (v.Ad && a.skipsAds(p))
}

// filters reports whether p leaves anything out, which can empty a batch:
// 推荐 always leaves out what it showed before (feed_seen.go).
func (a *app) filters(p *page) bool {
	return a.skipsLive(p) || a.skipsAds(p) || (p != nil && p == a.feed)
}

// setSkipLive enables or disables automatic skipping of live rooms across mixed
// video feeds while leaving dedicated live tabs untouched.
func (a *app) setSkipLive(on bool) {
	a.skipLive = on
	if on {
		a.pruneSkipped()
	}
}

// setSkipAds enables or disables skipping the ads in 推荐.
func (a *app) setSkipAds(on bool) {
	a.skipAds = on
	if on {
		a.pruneSkipped()
	}
}

// pruneSkipped takes what the pages now skip out of the lists already loaded.
func (a *app) pruneSkipped() {
	var cur *page
	if len(a.pages) > 0 {
		cur = a.cur()
	}
	curTouched := false
	orbitTouched := false
	orbitSrc := a.orbitSourcePage(a.orbit.source)
	seen := map[*page]bool{}
	var prune func(p *page)
	prune = func(p *page) {
		if p == nil || seen[p] {
			return
		}
		seen[p] = true
		if p.from != nil {
			prune(p.from)
		}
		if !a.filters(p) {
			return
		}
		oldCurSkipped := p.idx >= 0 && p.idx < len(p.list) && a.skips(p, p.list[p.idx].v)
		removedBefore := 0
		pruned := 0
		kept := p.list[:0]
		for i, s := range p.list {
			if a.skips(p, s.v) {
				a.release(s)
				if i < p.idx {
					removedBefore++
				}
				pruned++
				continue
			}
			kept = append(kept, s)
		}
		if pruned == 0 {
			return
		}
		clear(p.list[len(kept):])
		p.list = kept
		p.idx -= removedBefore
		if p.idx < 0 {
			p.idx = 0
		}
		switch {
		case len(p.list) == 0:
			p.idx = 0
			if p.grid && p.done {
				p.playing = false
			}
		case p.idx >= len(p.list):
			if p.done {
				p.idx = len(p.list) - 1
			} else {
				p.idx = len(p.list)
			}
		}
		if p == orbitSrc {
			if a.orbit.offset >= len(p.list) {
				a.orbit.offset = 0
			}
			orbitTouched = true
		}
		if p == cur {
			if oldCurSkipped {
				a.sheet = nil
				a.paused = false
				a.slide = nil
			}
			curTouched = true
		}
	}
	pruneSnap := func(snap *platformSnapshot) {
		if snap == nil {
			return
		}
		for _, p := range snap.pages {
			prune(p)
		}
		for _, stack := range snap.stacks {
			for _, p := range stack {
				prune(p)
			}
		}
		for _, p := range snap.mine {
			prune(p)
		}
	}

	for _, p := range a.pages {
		prune(p)
	}
	for _, stack := range a.stacks {
		for _, p := range stack {
			prune(p)
		}
	}
	for _, p := range []*page{a.feed, a.picks, a.orbitPicks, a.follow, a.friends, a.drama, a.ttFeed, a.ttFollow} {
		prune(p)
	}
	for _, p := range a.tabPages {
		prune(p)
	}
	for _, p := range a.mine {
		prune(p)
	}
	pruneSnap(a.dySnap)
	pruneSnap(a.ttSnap)

	if curTouched && len(a.pages) > 0 {
		a.fill()
		a.syncLiveRoom(a.cur())
	} else if orbitTouched && cur != nil && a.isHome(cur) {
		a.ensureOrbitLoaded()
	}
}

func (a *app) post(fn func()) {
	if a.win == nil { // a test's view without a window: its own queue, if it keeps one
		if a.posted != nil {
			a.posted <- fn
		}
		return
	}
	a.win.Update(func() {
		fn()
		if a.pip != nil {
			a.pip.Invalidate()
		}
	})
}

// more fetches the next page of p's list.
func (a *app) more(p *page) {
	if p.from != nil {
		p = p.from
	}
	if p.fetching || p.done || (a.filters(p) && p.emptyBatches >= maxEmptySkipBatches) {
		return
	}
	p.fetching = true
	next, gen := p.next, p.gen
	go func() {
		vs, err := next()
		a.post(func() {
			if gen != p.gen {
				return
			}
			p.fetching = false
			if err != nil {
				log.Printf("%s: %s: %v", a.mode, p.title, err)
				p.msg = err.Error()
				switch {
				case errors.Is(err, tiktok.ErrVerify) && p.authorID != "":
					p.msg = ttPostsHeldBack
				case errors.Is(err, tiktok.ErrNoSuchAPI): // asking again gets the same: stop, not retry each frame
					p.msg, p.done = "TikTok 网页版已经没有这个列表的接口了，暂时看不了", true
				case errors.Is(err, tiktok.ErrLiveList): // asking again only repeats it: stop, keeping the reason up
					p.done = true
				case !errors.Is(err, dy.ErrVerify) || p.verifyPath == "":
				case p.verified: // passed, and held back still: asking again would only flash the verification
					p.msg, p.verified = "验证过了，抖音仍没给结果，稍后再搜一次", false
				default:
					p.msg += "，完成后会自动载入"
					a.verify(p.verifyPath, func() { p.verified = true; a.more(p) })
				}
				return
			}
			p.msg, p.done, p.verified = "", len(vs) == 0, false
			existing := make(map[string]bool, len(p.list))
			for _, s := range p.list {
				if s.v.ID != "" {
					existing[s.v.ID] = true
				}
			}
			isFeed := p == a.feed
			if isFeed {
				for _, id := range a.shownInFeed() {
					existing[id] = true
				}
			}
			added, skipped := 0, 0
			var shown []string
			for _, v := range vs {
				if a.skips(p, v) {
					skipped++
					continue
				}
				if v.ID != "" && existing[v.ID] {
					continue
				}
				if v.ID != "" {
					existing[v.ID] = true
					if p == a.picks {
						a.picksIDs.Store(v.ID, struct{}{})
					}
					if isFeed && v.Live == nil { // a live room goes on, and may well be worth showing again
						shown = append(shown, v.ID)
					}
				}
				p.list = append(p.list, &slot{v: v})
				added++
			}
			if len(shown) > 0 {
				a.keepShownInFeed(shown)
			}
			if added > 0 {
				p.emptyBatches = 0
			}
			a.onOrbitSourceLoaded(p, added)
			var c *page
			if len(a.pages) > 0 {
				c = a.cur()
			}
			if added == 0 && !p.done && a.filters(p) && p.emptyBatches < maxEmptySkipBatches {
				p.emptyBatches++
				if p.emptyBatches == maxEmptySkipBatches {
					what := "看过的视频"
					switch {
					case skipped == 0 && isFeed:
					case a.skipsAds(p):
						what = onOff(a.skipsLive(p), "直播和广告", "广告")
					default:
						what = "直播"
					}
					p.msg = "接连几批都是" + what + "，已先停下。再点一次左侧栏可刷新"
				}
				if p.emptyBatches < maxEmptySkipBatches && (c == p || (c != nil && c.from == p) || (c != nil && a.isHome(c) && p == a.orbitSourcePage(a.orbit.source))) {
					a.more(p)
				}
			}
			if c == p || (c != nil && c.from == p) { // a page opened over p while it loaded prepares nothing of p
				a.fill()
			}
		})
	}()
}

// fill only opens the visible video. The next item can preload its track data
// without creating another decoder.
func (a *app) fill() {
	if !a.isShortVideo() {
		return
	}
	p := a.cur()
	if f := p.from; f != nil {
		if f.gen == p.fromGen {
			if len(p.list) < len(f.list) {
				p.list = append(p.list, f.list[len(p.list):]...)
			}
		} else {
			p.from, p.done = nil, true
		}
	}
	defer a.preloadNextVideo(p)
	if !p.plays() { // covers, the grid asking for more as it scrolls; only 精选's card previewing plays
		if a.isHome(p) {
			a.ensureOrbitLoaded()
			a.sync()
			return
		}
		for i, s := range p.list {
			if a.previews(p, i) {
				a.prepare(s)
			} else if s != a.held {
				a.release(s)
			}
		}
		if len(p.list) == 0 {
			a.more(p)
		}
		a.sync()
		return
	}
	for i, s := range p.list {
		if i != p.idx && s != a.held {
			a.release(s)
		}
	}
	if p.idx < len(p.list) {
		s := p.list[p.idx]
		if a.held == s {
			a.held = nil
		}
		a.prepare(s)
	}
	if len(p.list)-p.idx <= ahead+2 {
		a.more(p)
	}
	a.sync()
}

// hold keeps one paused on-demand player for an immediate return. A live room
// reopens at the current live edge, so there is no playback position to retain.
func (a *app) hold(s *slot) {
	if !s.opened() || s.v.Live != nil {
		return
	}
	if a.held != nil && a.held != s {
		a.release(a.held)
	}
	a.held = s
	s.pause()
	s.clock.stop(a.clockNow())
}

// open preserves the current video while browsing a child page.
func (a *app) open(p *page) {
	a.mentionSeq++
	old := a.cur()
	old.paused = a.paused
	if old.plays() && old.idx < len(old.list) {
		a.hold(old.list[old.idx])
	}
	for _, s := range old.list {
		if s != a.held {
			a.release(s)
		}
	}
	a.pages = append(a.pages, p)
	a.sheet = nil
	a.paused = false
	a.fill()
}

// followHold is how many videos 关注 sorted 最新 reads ahead of those it
// shows, two or three of Douyin's pages, for those it gives out of order.
const followHold = 12

// followPage is 关注, its videos from feed: in Douyin's order, or the newest
// first while it is sorted 最新 (#227).
func (a *app) followPage(feed func() dy.Pager[dy.Video]) *page {
	p := &page{title: "关注", grid: true}
	p.restart = func() dy.Pager[dy.Video] {
		if a.followLatest {
			return dy.NewestFirst(feed(), followHold)
		}
		return feed()
	}
	p.next = p.restart()
	return p
}

// setFollowLatest sorts 关注 最新 or as Douyin does, loading it anew.
func (a *app) setFollowLatest(on bool) {
	if a.followLatest == on {
		return
	}
	a.followLatest = on
	if a.follow != nil && a.follow.restart != nil {
		a.refresh(a.follow)
	}
}

// searchPage is what Douyin finds for q: 综合, as Douyin's own search page
// opens, or 视频 only while the select atop it says so (#358).
func (a *app) searchPage(q string) *page {
	p := &page{title: "搜索：" + q, grid: true, query: q}
	p.restart = func() dy.Pager[dy.Video] {
		if a.searchVideos {
			p.verifyPath = dy.SearchVerifyPath(q)
			return a.c.Search(q)
		}
		p.verifyPath = dy.SearchGeneralVerifyPath(q)
		return a.c.SearchGeneral(q)
	}
	p.next = p.restart()
	return p
}

// setSearchVideos searches 视频 only or 综合 from then on, p's search anew.
func (a *app) setSearchVideos(p *page, on bool) {
	if a.searchVideos == on {
		return
	}
	a.searchVideos = on
	a.refresh(p)
}

// launchPages are the roots 抖音 can open on at launch (#257), 引力场 as
// before unless the settings pick another.
var launchPages = []struct{ value, label string }{{"", "引力场"}, {"picks", "精选"}, {"feed", "推荐"}}

// launchRoot is the root 抖音 opens on at launch.
func (a *app) launchRoot() *page {
	switch a.launchPage {
	case "picks":
		return a.picks
	case "feed":
		return a.feed
	}
	return a.home
}

// picksPage is 精选's tab id, which refresh takes from the top again.
func picksPage(c *dy.Client, title string, id int) *page {
	return &page{title: title, next: c.Picks(id), grid: true, restart: func() dy.Pager[dy.Video] { return c.Picks(id) }}
}

// root shows r with the pages that were over it when another root was
// shown; pressed with pages over it, r alone; r shown already, it is
// refreshed, as Douyin's sidebar does pressed again; the dock does the same.
func (a *app) root(r *page) {
	a.mentionSeq++
	a.mineFrom = nil
	if r == a.follow || r == a.ttFollow { // who is followed may have changed elsewhere
		a.refreshMe()
		a.refreshFollows()
	}
	if len(a.pages) == 1 && a.cur() == r {
		if r.grid && r.playing {
			a.back() // to the covers first
		} else {
			a.refresh(r)
		}
		return
	}
	a.cur().paused = a.paused
	if a.held != nil {
		a.release(a.held)
	}
	for _, p := range a.pages {
		for _, s := range p.list {
			a.release(s)
		}
	}
	pages := []*page{r}
	if a.pages[0] != r {
		if a.stacks == nil {
			a.stacks = map[*page][]*page{}
		}
		a.stacks[a.pages[0]] = a.pages
		if s := a.stacks[r]; s != nil {
			pages = s
		}
	}
	delete(a.stacks, r)
	a.pages, a.sheet, a.paused = pages, nil, pages[len(pages)-1].paused
	a.emojiCache = nil
	a.dmShapes = danmakuShapeCache{}
	a.clearDanmakuCanvases()
	a.fill()
}

// refresh empties p and loads it anew, from the top where it has a restart:
// what comes is new, as Douyin's lists are recommendations (2026-11-19,
// 精选 and 关注 shared nothing with the page before).
func (a *app) refresh(p *page) {
	a.empty(p)
	a.sheet, a.paused = nil, false
	a.fill()
}

// empty drops p's list, which loads anew once p shows.
func (a *app) empty(p *page) {
	p.gen++
	p.fetching = false
	p.emptyBatches = 0
	for _, s := range p.list {
		a.release(s)
	}
	if p.restart != nil {
		p.next = p.restart()
	}
	p.list, p.idx, p.playing, p.done, p.msg, p.paused = nil, 0, false, false, "", false
	p.gridList = ui.ListState{}
}

// play plays p's video i, from its covers.
func (a *app) play(p *page, i int) {
	p.idx, p.playing, a.paused, a.sheet = i, true, false, nil
	a.fill()
}

// loadAccount fetches the account logged in and all it follows, for the dock and 关注.
// shortcut: loads every account followed at once; page it on scroll if lists of thousands matter.
func (a *app) loadAccount() {
	gen := a.acctGen
	go func() {
		me, err := a.c.Self()
		var us []dy.User
		later, _ := a.c.WatchLater()() // the first page, enough to mark most
		unread, _ := a.c.Unread()
		if err == nil {
			us, err = allUsers(a.c.Following(me.ID))
		}
		a.post(func() {
			if a.acctGen != gen { // another account's now
				return
			}
			if me.ID != "" {
				a.rememberAccount(me)
			}
			a.setFollows(false, us, err)
			if a.isTikTok() {
				if a.dySnap == nil {
					a.dySnap = &platformSnapshot{}
				}
				a.dySnap.me = me
				if me.ID != "" && a.dySnap.mine == nil {
					list := func(title string, from func() dy.Pager[dy.Video]) *page {
						return &page{title: title, next: from(), grid: true, restart: from, covers: portraitCovers}
					}
					posts := list("作品", func() dy.Pager[dy.Video] { return a.c.MyPosts(me.ID) })
					posts.authorID = me.ID
					a.dySnap.mine = map[string]*page{
						"作品":   posts,
						"喜欢":   list("喜欢", func() dy.Pager[dy.Video] { return a.c.Liked(me.ID) }),
						"收藏":   list("收藏", a.c.Collected),
						"观看历史": list("观看历史", a.c.History),
						"稍后再看": list("稍后再看", a.c.WatchLater),
					}
					a.dySnap.mineTab = "作品"
				}
				return
			}
			a.me, a.unread = me, unread
			if me.ID != "" {
				a.resumeWatched(me.ID)
			}
			if a.later == nil {
				a.later, a.laterBusy = map[string]bool{}, map[string]bool{}
			}
			for _, v := range later {
				a.later[v.ID] = true
			}
			if me.ID != "" && a.mine == nil {
				list := func(title string, from func() dy.Pager[dy.Video]) *page {
					return &page{title: title, next: from(), grid: true, restart: from, covers: portraitCovers}
				}
				posts := list("作品", func() dy.Pager[dy.Video] { return a.c.MyPosts(me.ID) })
				posts.authorID = me.ID
				a.mine = map[string]*page{
					"作品":   posts,
					"喜欢":   list("喜欢", func() dy.Pager[dy.Video] { return a.c.Liked(me.ID) }),
					"收藏":   list("收藏", a.c.Collected),
					"观看历史": list("观看历史", a.c.History),
					"稍后再看": list("稍后再看", a.c.WatchLater),
				}
				a.mineTab = "作品"
			}
		})
	}()
}

// back closes the page on top and goes on with the one under it.
// A grid page playing goes back to its covers first.
func (a *app) back() {
	a.mentionSeq++
	if p := a.cur(); p.grid && p.playing {
		p.paused = a.paused
		if p.idx < len(p.list) {
			a.hold(p.list[p.idx])
		}
		p.playing, a.sheet = false, nil
		a.fill()
		return
	}
	if len(a.pages) == 1 {
		return
	}
	for _, s := range a.cur().list {
		a.release(s)
	}
	a.pages[len(a.pages)-1] = nil
	a.pages = a.pages[:len(a.pages)-1]
	a.sheet = nil
	a.paused = a.cur().paused
	a.fill()
}

func (a *app) prepare(s *slot) {
	s.gone = false // back in range while still loading: keep what arrives
	if s.loading || s.opened() || s.err != nil {
		return
	}
	s.loading = true
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.loadGen++
	if s.v.IsAlbum() {
		a.prepareAlbum(ctx, s)
		return
	}
	gen, v, quality, resume, from, cached := s.loadGen, s.v, a.quality, s.resume, s.liveFrom, s.cached
	var fetchLive func(context.Context, string) (dy.Video, error)
	if v.Live != nil {
		quality = a.liveQuality
		lv := *v.Live
		v.Live = &lv
		if v.Live.WebRID != "" && (s.liveFreshAt.IsZero() || time.Since(s.liveFreshAt) > 2*time.Minute) {
			fetchLive = a.fetchLiveRoom
			if fetchLive == nil && a.c != nil {
				fetchLive = a.c.LiveRoom
			}
		}
	}
	var preload *media.WarmVideo
	if v.Live == nil && a.preload.slot == s && a.preload.url == videoQuality(v, quality).URL {
		preload = a.preload.asset
		a.preload = nextVideo{}
	}
	go func() {
		var fresh *dy.Video
		var freshAt time.Time
		var liveRefreshErr error
		var refreshedVideo *dy.Video
		if cached && v.Live == nil && v.ID != "" && v.PlayURL == "" && a.c != nil {
			if fv, ferr := a.c.Video(v.ID); ferr == nil && fv.PlayURL != "" {
				v = fv
				refreshedVideo = &fv
			}
		}
		if fetchLive != nil {
			rctx, rcancel := context.WithTimeout(ctx, 6*time.Second)
			fv, ferr := fetchLive(rctx, v.Live.WebRID)
			rcancel()
			if errors.Is(ferr, dy.ErrLiveEnded) {
				a.post(func() {
					if gen != s.loadGen || s.gone {
						cancel()
						return
					}
					s.loading, s.cancel = false, nil
					cancel()
					if s.v.Live != nil {
						s.v.Live.Ended = true
					}
					s.err = dy.ErrLiveEnded
					a.fill()
				})
				return
			}
			if ferr != nil && len(liveCandidates(v, quality, media.PreferH264)) == 0 {
				liveRefreshErr = ferr
			}
			if ferr == nil && fv.Live != nil {
				fresh = &fv
				freshAt = time.Now()
				lv := *fv.Live
				v.Live = &lv
				v.Qualities = fv.Qualities
			}
		}
		var pl players
		err := liveRefreshErr
		if err == nil {
			pl, err = a.build(ctx, v, quality, resume, from, preload)
		}
		if err != nil && cached && refreshedVideo == nil && v.Live == nil && v.ID != "" && a.c != nil && ctx.Err() == nil {
			if fv, ferr := a.c.Video(v.ID); ferr == nil && fv.PlayURL != "" {
				v = fv
				refreshedVideo = &fv
				pl, err = a.build(ctx, v, quality, resume, from, nil)
			}
		}
		a.post(func() {
			if gen != s.loadGen || s.gone {
				pl.close()
				cancel()
				return
			}
			if fresh != nil && s.v.Live != nil && fresh.Live != nil {
				// Update Live fields in place so a.liveChat.room == s.v.Live stays intact.
				if s.v.Desc == "" {
					s.v.Desc = fresh.Desc
				}
				if s.v.Poster == "" {
					s.v.Poster = fresh.Poster
				}
				if fresh.Live.RoomID != "" {
					s.v.Live.RoomID = fresh.Live.RoomID
				}
				if fresh.Live.OwnerID != "" {
					s.v.Live.OwnerID = fresh.Live.OwnerID
				}
				if fresh.Live.Viewers != "" {
					s.v.Live.Viewers = fresh.Live.Viewers
				}
				s.v.Live.HLS = fresh.Live.HLS
				s.v.Live.H264HLS = fresh.Live.H264HLS
				s.v.Live.DefaultQuality = fresh.Live.DefaultQuality
				s.v.Live.Ended = fresh.Live.Ended
				s.v.Live.Streams = fresh.Live.Streams
				s.v.Qualities = fresh.Qualities
				if err == nil {
					s.liveFreshAt = freshAt
				}
			}
			if refreshedVideo != nil {
				s.v = *refreshedVideo
			}
			s.cached = false
			s.loading, s.cancel = false, nil
			cancel()
			s.players, s.err = pl, err
			if err == nil {
				s.lastAt, s.resume = 0, 0
				s.seekTarget, s.seeking = resume, resume > 0 && s.live != nil
			}
			if s.live != nil && s.v.Live == nil {
				s.live.SetSpeed(a.rate())
			}
			a.fill()
		})
	}()
}

// downloadProgress is what a download's toast says: the share done, by
// whole percents so that it changes a hundred times at most, and the size.
func downloadProgress(done, total int64) string {
	const mb = 1 << 20
	if total <= 0 {
		return fmt.Sprintf("下载中 %.0f MB", float64(done)/mb)
	}
	return fmt.Sprintf("下载中 %d%%（共 %.1f MB）", done*100/total, float64(total)/mb)
}

// fileName is a video's name in Downloads: its platform, author and id,
// without the characters a file name cannot have.
func fileName(platform string, v dy.Video) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
			return '_'
		}
		return r
	}, v.Author)
	return platform + "-" + name + "-" + v.ID + ".mp4"
}

var qualityRank = map[string]int{"4K": 5, "2K": 4, "1080P": 3, "720P": 2, "540P": 1}

// videoQuality is what v plays in for the definition chosen: the one named,
// else the best below it, as 1080P for 4K where the video has none, else
// Douyin's pick (智能), which has no name. The bar shows its name.
func videoQuality(v dy.Video, quality string) dy.Quality {
	pick := dy.Quality{URL: v.PlayURL}
	if quality == "" || quality == "智能" {
		return pick
	}
	for _, q := range v.Qualities {
		if q.Name == quality {
			return q
		}
	}
	if want := qualityRank[quality]; want > 0 {
		var best dy.Quality
		for _, q := range v.Qualities {
			if r := qualityRank[q.Name]; r > 0 && r <= want && r > qualityRank[best.Name] {
				best = q
			}
		}
		if best.URL != "" {
			return best
		}
	}
	return pick
}

func liveCandidates(v dy.Video, quality string, preferH264 bool) []string {
	if v.Live == nil {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	add := func(u string) bool {
		if u == "" || seen[u] {
			return false
		}
		seen[u] = true
		out = append(out, u)
		return true
	}
	addStream := func(st dy.LiveStream) bool {
		if len(out) == 0 {
			// The room's pick plays as FLV, nearest its edge (#41), each
			// with its HLS after it: a FLV that fails falls back to HLS
			// within the 4 streams build tries.
			f := add(st.FLV)
			a := add(st.URL)
			bf := add(st.BackupFLV)
			b := add(st.BackupURL)
			return f || a || bf || b
		}
		a := add(st.URL)
		b := add(st.BackupURL)
		return a || b
	}
	// addURL adds an HLS as the stream it is of, where it is one.
	addURL := func(u string) bool {
		for _, st := range v.Live.Streams {
			if u != "" && st.URL == u {
				return addStream(st)
			}
		}
		return add(u)
	}
	if quality != "" && quality != "智能" {
		for _, st := range v.Live.Streams {
			if st.Name == quality {
				addStream(st)
				break
			}
		}
	}
	hasH264 := false
	if preferH264 {
		if def := v.Live.DefaultQuality; def != "" {
			for _, st := range v.Live.Streams {
				if st.Name == def && st.H264 {
					if addStream(st) || st.URL != "" || st.BackupURL != "" {
						hasH264 = true
					}
					break
				}
			}
		}
		for _, st := range v.Live.Streams {
			if st.H264 {
				if addStream(st) || st.URL != "" || st.BackupURL != "" {
					hasH264 = true
				}
			}
		}
		if addURL(v.Live.H264HLS) || v.Live.H264HLS != "" {
			hasH264 = true
		}
	} else {
		if def := v.Live.DefaultQuality; def != "" {
			for _, st := range v.Live.Streams {
				if st.Name == def {
					addStream(st)
					break
				}
			}
		}
		for _, st := range v.Live.Streams {
			addStream(st)
		}
	}
	addURL(v.Live.HLS)
	if !preferH264 || !hasH264 {
		for _, st := range v.Live.Streams {
			addStream(st)
		}
	}
	return out
}

func (a *app) openLiveCandidate(ctx context.Context, url string, native bool) (players, error) {
	var pl players
	var err error
	opts := a.liveOptions()
	opts.LoudnessNorm = loudnessNormNow.Load()
	if native {
		pl.live, err = media.OpenNativeWithOptions(ctx, url, opts, false)
	} else {
		pl.live, err = media.OpenLiveWithOptions(ctx, url, opts)
	}
	if err != nil {
		return players{}, err
	}
	stream := pl.live
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	newPlayer := newStreamPlayer
	if native {
		newPlayer = newNativePlayer
	}
	vp, err := newPlayer(stream, false)
	stop() // a close it did not stop has begun: ctx is done
	if err == nil {
		pl.vp = vp
		err = ctx.Err()
	} else if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		pl.close()
		return players{}, err
	}
	vp.room = true
	pl.vp.Pause()
	if !native {
		stream.Pause()
	}
	return pl, nil
}

// build opens v; a live room from the stream of its liveCandidates at from.
func (a *app) build(ctx context.Context, v dy.Video, quality string, resume time.Duration, from int, preload *media.WarmVideo) (pl players, err error) {
	if preload != nil {
		defer preload.Close()
	}
	if err = ctx.Err(); err != nil {
		return
	}
	native := a.win != nil && media.NativeAvailable
	if v.Live != nil {
		candidates := liveCandidates(v, quality, media.PreferH264)
		if len(candidates) == 0 {
			return players{}, errors.New("media: empty stream address")
		}
		if len(candidates) > 4 {
			candidates = candidates[:4]
		}
		open := a.openLive
		if open == nil {
			open = a.openLiveCandidate
		}
		lastErr := errors.New("media: no stream of the room showed a picture")
		for i := from; i < len(candidates); i++ {
			if err = ctx.Err(); err != nil {
				return players{}, err
			}
			attemptCtx := ctx
			var attemptCancel context.CancelFunc
			if i < len(candidates)-1 {
				attemptCtx, attemptCancel = context.WithTimeout(ctx, 8*time.Second)
			}
			pl, err = open(attemptCtx, candidates[i], native)
			if attemptCancel != nil {
				attemptCancel()
			}
			if err == nil {
				pl.stream, pl.more = i, i < len(candidates)-1
				return pl, nil
			}
			lastErr = err
			if ctx.Err() != nil {
				return players{}, ctx.Err()
			}
		}
		return players{}, lastErr
	}
	url, opts := videoQuality(v, quality).URL, a.vodOptions(v)
	// A native player shows AVPlayerLayer, TikTok's too: a stream opened
	// with pixels for it would keep a BGRA pool it never reads.
	var stream *media.Live
	if preload != nil {
		stream, _ = preload.OpenContext(ctx, native)
	}
	if stream == nil {
		if stream, err = openVOD(ctx, url, opts, native); err != nil {
			return players{}, err
		}
	}
	return vodPlayers(ctx, stream, native, resume)
}

// openVOD opens an on-demand video's stream: for AVPlayerLayer where native,
// else for its pictures.
func openVOD(ctx context.Context, url string, opts media.StreamOptions, native bool) (*media.Live, error) {
	if native {
		return media.OpenNativeWithOptions(ctx, url, opts, true)
	}
	return media.OpenVideoWithOptions(ctx, url, opts)
}

// vodPlayers is what plays stream, an on-demand video, looping: paused at
// resume, or nothing once ctx is done, the stream closed.
func vodPlayers(ctx context.Context, stream *media.Live, native bool, resume time.Duration) (players, error) {
	pl := players{live: stream}
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	if resume > 0 {
		stream.Seek(resume)
	}
	newPlayer := newStreamPlayer
	if native {
		newPlayer = newNativePlayer
	}
	vp, err := newPlayer(stream, true)
	stop() // a close it did not stop has begun: ctx is done
	if err == nil {
		pl.vp = vp
		err = ctx.Err()
	}
	if err != nil {
		pl.close()
		return players{}, err
	}
	pl.vp.Pause()
	stream.Pause()
	return pl, nil
}

// A room that never produced a picture tries the next candidate. Once it
// has played, reopen at the live edge with the room's current stream URLs.
// An on-demand video reopens where it got to (reloadStalledVideo).
func (a *app) switchStream(s *slot) bool {
	if s.vp == nil || a.paused {
		return false
	}
	if s.v.Live == nil {
		return a.reloadStalledVideo(s)
	}
	vp := s.vp
	ready, cause := videoPictureReady(vp), vp.Err()
	if cause == nil && (ready || !s.more || pictureWait(vp) <= 8*time.Second) {
		return false
	}
	a.post(func() {
		if s.vp == vp && !a.paused {
			if ready {
				if vp.Err() == nil {
					return
				}
				log.Printf("douyin: reconnect live room %s: %v", s.v.Live.WebRID, cause)
				s.liveFreshAt, s.liveFrom = time.Time{}, 0
			} else {
				s.liveFrom = s.stream + 1
			}
			a.release(s)
			a.prepare(s)
		}
	})
	return true
}

// reloadStalledVideo opens an on-demand video again, where it got to, once
// it played vodStallReload with no new picture: a stream that stopped
// sending on a reused connection waits out timeouts longer than the 20 s
// before 重新加载 shows (#121). The pooled connections go too, as suspect
// as the one that stalled. One reload per vodReloadGap, so a video that
// stalls again shows 重新加载.
func (a *app) reloadStalledVideo(s *slot) bool {
	vp := s.vp
	wait := pictureWait(vp)
	if wait < vodStallReload || time.Since(s.stallReloadAt) < vodReloadGap {
		return false
	}
	s.stallReloadAt = time.Now()
	a.post(func() {
		if s.vp != vp || a.paused {
			return
		}
		log.Printf("douyin: reopen video %s: no picture for %v", s.v.ID, wait.Round(100*time.Millisecond))
		media.DropIdleConnections()
		a.release(s)
		a.prepare(s)
	})
	return true
}

// release remembers progress and cancels work that can no longer be shown.
func (a *app) release(s *slot) {
	if a.held == s {
		a.held = nil
	}
	s.gone = s.loading
	if s.cancel != nil {
		s.cancel()
		s.cancel, s.loading = nil, false
		s.loadGen++
	}
	if s.vp != nil && s.v.Live == nil {
		s.resume = s.at()
		if s.seeking && s.live != nil && s.live.Seeking() {
			s.resume = s.seekTarget
		}
	}
	s.players.close()
	s.players = players{}
	s.clock.stop(a.clockNow())
	if a.clip != nil && a.clip.s == s {
		a.closeClip()
	}
	if a.clipPreload.slot == s {
		a.clipPreload.close()
	}
	s.err = nil
	s.clearDanmaku()
	if s.comments != nil && a.sheet != s.comments {
		s.comments = nil
	}
	s.dmLoading, s.seeking = false, false
	s.dmTo = max(0, s.resume-a.dmVideoFlight()) / (32 * time.Second) * (32 * time.Second)
	s.dmGen++
}

// sync plays the current video and holds the others; 精选's covers play
// the one card previewing, silent until its 声音 is turned on (#210).
func (a *app) sync() {
	if !a.isShortVideo() {
		return
	}
	p := a.cur()
	now := a.clockNow()
	for i, s := range p.list {
		switch {
		case !s.opened():
		case !p.plays() && a.previews(p, i):
			if a.pickPrev.paused {
				s.pause()
			} else {
				s.play(a.pickPrev.sound)
			}
		case i == p.idx && !a.paused && p.plays():
			s.play(true)
			s.clock.run(now)
		default:
			s.pause()
			s.clock.stop(now)
		}
	}
	a.syncClip()
	a.syncPhotos(p)
}

// syncAwake keeps the computer from sleeping while the video shown plays,
// and the display on too unless it plays as sound alone (听抖音), as each
// frame finds it: a pause, an error or leaving the video lets them sleep.
func (a *app) syncAwake() {
	on, display := false, false
	switch {
	case a.isShortVideo():
		if p := a.cur(); p.plays() && p.idx < len(p.list) {
			s := p.list[p.idx]
			on, display = s.vp != nil && s.vp.Playing() || s.albumOpen() && s.clock.running(), !a.listen
		}
	case a.hgPlaying() && a.hg.player != nil:
		vp := a.hg.player.pl.vp
		on, display = vp != nil && vp.Playing(), true
	case a.biliPlaying() && a.bili.player != nil:
		vp := a.bili.player.pl.vp
		on, display = vp != nil && vp.Playing(), true
	case a.biliLivePlaying() && a.bili.live != nil:
		vp := a.bili.live.pl.vp
		on, display = vp != nil && vp.Playing(), true
	case a.ytPlaying() && a.yt.player != nil:
		vp := a.yt.player.pl.vp
		on, display = vp != nil && vp.Playing(), true
	case a.rrPlaying() && a.rr.player != nil:
		vp := a.rr.player.pl.vp
		on, display = vp != nil && vp.Playing(), true
	case (a.tvPlaying() || a.tvLivePlaying()) && a.tv.player != nil:
		vp := a.tv.player.pl.vp
		on, display = vp != nil && vp.Playing(), true
	case a.mode == modeLive && a.liveAnyCellPlaying():
		on, display = true, true
	}
	if sp, ok := a.sidePlayback(); !on && ok && sp.vp != nil && sp.vp.Playing() { // 分屏's side plays on
		on, display = true, true
	}
	if on == (a.awake != nil) && (!on || display == a.awakeDisplay) {
		return
	}
	if a.awake != nil {
		a.awake()
		a.awake = nil
	}
	hold := a.keepAwake
	if hold == nil && a.win != nil {
		hold = mygo.Power.KeepAwake
	}
	if on && hold != nil {
		a.awake, a.awakeDisplay = hold("播放视频", display), display
	}
}

// play plays pl's picture, and its sound if sound, else none of it.
func (pl players) play(sound bool) {
	if pl.vp != nil {
		pl.vp.Play()
	}
	if pl.music != nil {
		pl.music.SetLoudnessNorm(loudnessNormNow.Load())
		pl.music.SetMuted(!sound)
		pl.music.SetVolume(volumeNow.Load())
		pl.music.Play()
	}
	if pl.live != nil {
		pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		pl.live.SetMuted(!sound)
		pl.live.SetVolume(volumeNow.Load())
		pl.live.Play()
	}
	if pl.ap != nil {
		if sound {
			pl.ap.Play()
		} else {
			pl.ap.Pause()
		}
	}
}

func (pl players) pause() {
	if pl.vp != nil {
		pl.vp.Pause()
	}
	if pl.music != nil {
		pl.music.Pause()
	}
	if pl.live != nil {
		pl.live.Pause()
	}
	if pl.ap != nil {
		pl.ap.Pause()
	}
}

// step moves to the next (+1) or previous (-1) video. A wheel's momentum sends
// events for a second after the finger lifts, so one step per 400 ms.
func (a *app) step(d int) {
	now := time.Now()
	if now.Sub(a.lastNav) < 400*time.Millisecond {
		return
	}
	a.stepVideo(a.cur(), d, now)
}

func (a *app) stepVideo(p *page, d int, now time.Time) {
	i := p.idx + d
	if p.plays() && i >= 0 && i < len(p.list) {
		a.moveVideo(p, i, d, now)
	}
}

func (a *app) moveVideo(p *page, i, d int, now time.Time) {
	a.lastNav = now
	prev := a.sheet
	if prev == nil {
		prev = p.sheetAway
	}
	p.sheetAway = nil
	if p.idx < len(p.list) && i < len(p.list) {
		a.slides++
		a.slide = &slide{n: a.slides, from: p.list[p.idx].v.Poster, to: p.list[i], dir: d}
	}
	p.idx, p.emptyBatches, a.paused = i, 0, false
	if p.from != nil {
		p.from.emptyBatches = 0
	}
	if i >= len(p.list) {
		a.slide, a.sheet = nil, nil
	} else if prev != nil {
		a.followSheet(p.list[i], prev)
		if a.sheet == nil { // a live room, which has no panel
			p.sheetAway = prev
		}
	}
	a.fill()
}

// minimizedTick is how often a minimized window follows its video.
const minimizedTick = 250 * time.Millisecond

// followWhileMinimized follows the feed's video while w is minimized, as
// its stage does each frame, which a minimized window builds none of
// (#153): the sound Windows plays apart from the picture keeps with it and
// starts again as it loops, rather than falling silent until the window
// shows and seeking there, and 连播 moves on as the video ends, not as
// the window shows again. A window in the tray is followed too (hideToTray).
func (a *app) followWhileMinimized(w *mygo.Window) {
	w.OnMinimize(func() { a.followAway(true) })
	w.OnRestore(func() { a.followAway(a.inTray) })
}

// followAway starts following the video with no frame to do it, or stops.
func (a *app) followAway(on bool) {
	switch {
	case on && a.awayStop == nil:
		stop := make(chan struct{})
		a.awayStop = stop
		go func() {
			t := time.NewTicker(minimizedTick)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					a.post(a.followVideo)
				}
			}
		}()
	case !on && a.awayStop != nil:
		close(a.awayStop)
		a.awayStop = nil
	}
}

// followVideo does for the video showing what its stage does each frame:
// where it plays, which keeps a stream's sound with its picture, in the
// feed 连播 once it looped, and in 红果 the next episode once one ended. Hongguo's Source Reader and TVBox play their
// sound apart too.
func (a *app) followVideo() {
	follow := func(vp videoPlayer) {
		if s, ok := vp.(*streamPlayer); ok {
			s.update()
		}
	}
	switch {
	case a.hgPlaying():
		if hp := a.hg.player; hp != nil {
			follow(hp.pl.vp)
			a.hgTick(hp, hp.at(), hp.duration()) // 下一集 as one ends, with 小窗 playing it (#177)
		}
	case a.biliPlaying():
		if bp := a.bili.player; bp != nil {
			follow(bp.pl.vp)
			a.biliTick(bp, bp.at(), bp.duration()) // the next part, episode or 合集 video, and the progress, with 小窗 playing it (#297)
		}
	case a.biliLivePlaying():
		if lp := a.bili.live; lp != nil {
			follow(lp.pl.vp)
		}
	case a.tvPlaying():
		if tp := a.tv.player; tp != nil {
			follow(tp.pl.vp)
		}
	case a.isShortVideo() && !a.paused && len(a.pages) > 0:
		p := a.cur()
		if !p.plays() || p.idx >= len(p.list) {
			return
		}
		s := p.list[p.idx]
		if s.vp == nil || s.albumOpen() {
			return
		}
		at := s.at()
		if s.v.Live == nil && a.watch(s, at) {
			a.advanceAfterFrame(p, s)
		}
	}
}

// advanceAfterFrame lets a manual selection made after this frame take precedence.
func (a *app) advanceAfterFrame(p *page, s *slot) {
	a.post(func() {
		if !a.autoNext || a.paused || !a.isShortVideo() || a.cur() != p || !p.plays() || p.idx >= len(p.list) || p.list[p.idx] != s {
			return
		}
		d := a.autoStep(p)
		if p.idx+d < 0 { // 倒序连播 at the top: the video plays again
			a.toast = "倒序连播已到第一个视频"
			return
		}
		a.lastNav = time.Time{}
		a.step(d)
	})
}

// watch follows where s plays, at, and reports whether it has looped back
// to its start with 连播 on: the next video is to play instead.
func (a *app) watch(s *slot, at time.Duration) bool {
	if s.seeking {
		// AVPlayer seeks asynchronously; the old position is not a loop.
		if s.live != nil {
			if s.live.Seeking() {
				return false
			}
		} else if at < s.seekTarget-500*time.Millisecond || at > s.seekTarget+500*time.Millisecond {
			return false
		}
		s.seeking, s.lastAt = false, at
		return false
	}
	local := isLocalVideo(s.v) // counted here, nothing of it told Douyin
	if at >= time.Second && !local {
		a.prefetchComments(s)
	}
	if !s.reported && at >= watchedAfter && !local {
		s.reported = true
		a.markWatched(s.v)
	}
	looped := at+time.Second < s.lastAt
	if looped {
		s.clearDanmaku()
		s.dmTo, s.dmLoading = 0, false
		s.dmGen++
	}
	if local {
		a.watchLocal(s, at, looped)
	}
	s.lastAt = at
	return looped && a.autoNext
}

func (a *app) toggle() {
	a.pictureTap.pending = false // a click's pause waiting for a second press: this one is it
	a.paused = !a.paused
	a.sync()
	a.preloadNextVideo(a.cur())
}

// search opens what is found for q, and the accounts above it; from
// Douyin's 直播 tab or a search of it, the rooms on air found for q.
func (a *app) search(q string) {
	if q = strings.TrimSpace(q); q != "" {
		a.query = q
		if a.hub != nil {
			a.hub.RecordSearch(q, a.shortVideoSource())
		}
		if !a.isTikTok() && len(a.pages) > 0 && a.cur().isLiveOnly() {
			a.open(&page{title: "直播搜索：" + q, next: a.c.SearchLive(q), grid: true, liveOnly: true, covers: liveCovers, verifyPath: dy.SearchLiveVerifyPath(q)})
			return
		}
		if a.isTikTok() && a.tt != nil {
			p := &page{title: "搜索：" + q, next: a.tt.Search(q), grid: true}
			a.open(p)
			go func() {
				if us, err := a.tt.SearchUsers(q); err == nil {
					a.post(func() { p.users = us })
				}
			}()
			return
		}
		p := a.searchPage(q)
		a.open(p)
		go func() {
			if us, err := a.c.SearchUsers(q); err == nil {
				a.post(func() { p.users = us })
			}
		}()
	}
}

// suggest asks Douyin what it suggests for the search box's text once the
// typing rests a moment.
func (a *app) suggest() {
	if a.isTikTok() || a.c == nil {
		return
	}
	a.sugSeq++
	seq, q := a.sugSeq, strings.TrimSpace(a.query)
	if q == "" || q == a.sugFor {
		return
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		a.post(func() {
			if seq != a.sugSeq {
				return // typed on
			}
			go func() {
				ws, err := a.c.Suggest(q)
				if err == nil {
					a.post(func() { a.sugs, a.sugFor = ws, q })
				}
			}()
		})
	}()
}

// openAuthor opens a user's videos, their profile above, unless p is that
// page already.
func (a *app) openAuthor(p *page, name, id string) {
	a.openAuthorHandle(p, name, id, "")
}

// openAuthorHandle is openAuthor with an optional handle (TikTok uniqueId)
// for falling back to /@handle when /api/user/detail/ returns empty.
func (a *app) openAuthorHandle(p *page, name, id, handle string) {
	if id == "" || p.authorID == id {
		return
	}
	if a.openAuthorFn != nil {
		a.openAuthorFn(p, name, id)
		return
	}
	if a.isTikTok() && a.tt != nil {
		q := &page{title: "@" + name, authorID: id, next: a.tt.Posts(id), grid: true, covers: portraitCovers}
		a.open(q)
		go func() {
			if u, err := a.tt.ProfileWithHandle(id, handle); err == nil {
				a.post(func() { q.user = &u })
			}
		}()
		return
	}
	if a.c != nil {
		q := &page{title: "@" + name, authorID: id, next: a.c.Posts(id), grid: true, covers: portraitCovers}
		a.open(q)
		go func() {
			if u, err := a.c.Profile(id); err == nil {
				a.post(func() { q.user = &u })
			}
		}()
	}
}

// selfCheck (DY_SHOT=dir) walks through what the last change touched, as
// clicks would, saves a shot of each step and quits: now the replies, which
// go through the page kept warm while the comments show. For each video
// DY_SHOT_VIDEOS names, comma separated, it opens the comments, expands the
// replies of the first comment that has some at once and of the second one
// past webIdle, logs how long each took, and saves a shot after each
// (1-1.png, 1-2.png…). A verification Douyin asks for waits for the user.
func (a *app) selfCheck(dir string) {
	time.Sleep(3 * time.Second) // the feed up
	for in, start := false, time.Now(); !in && time.Since(start) < 30*time.Second; time.Sleep(200 * time.Millisecond) {
		a.call(func() { in = a.signedIn }) // the page is warmed for a login only
	}
	for i, id := range strings.Split(os.Getenv("DY_SHOT_VIDEOS"), ",") {
		v, err := a.c.Video(id)
		if err != nil {
			log.Println("video:", err)
			os.Exit(1)
		}
		var sh *sheet
		a.call(func() {
			mygo.App.Focus() // a window under others is not drawn, nor its shot
			s := &slot{v: v}
			a.open(&page{title: "评论", done: true, list: []*slot{s}})
			a.comments(s)
			sh = a.sheet
		})
		var withReplies []dy.Comment
		for start := time.Now(); len(withReplies) < 2 && time.Since(start) < 15*time.Second; time.Sleep(100 * time.Millisecond) {
			a.call(func() {
				withReplies = withReplies[:0]
				for _, cm := range sh.items {
					if cm.Replies > 0 {
						withReplies = append(withReplies, cm)
					}
				}
			})
		}
		for j, wait := range []time.Duration{0, webIdle + 2*time.Second} {
			if j >= len(withReplies) {
				log.Printf("self check: %s: %d comments with replies, wanted %d", id, len(withReplies), j+1)
				os.Exit(1)
			}
			time.Sleep(wait)
			cm := withReplies[j]
			var th *thread
			var n int
			var msg string
			var asked, asking bool
			start := time.Now()
			a.call(func() { a.toggleReplies(cm); th = sh.threads[cm.ID] })
			for time.Since(start) < 2*time.Minute {
				a.call(func() { n, msg, asking = len(th.items), th.msg, a.loginOpen && a.login.verify })
				asked = asked || asking
				if n > 0 || msg != "" && !asking {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			log.Printf("self check: %s replies %d (waited %v): %d in %v, verification asked %v, msg %q",
				id, j+1, wait, n, time.Since(start).Round(10*time.Millisecond), asked, msg)
			b, err := a.capture(a.win)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d-%d.png", i+1, j+1)), b, 0o644)
			}
			log.Println("shot", i+1, j+1, err)
		}
	}
	os.Exit(0)
}

// ytCheck (DY_YT_CHECK=id,id…) opens each YouTube video in turn as a click
// would, logs when its picture first shows, then seeks to 60% (DY_YT_SEEK=s
// to that second) as the progress bar does and logs when the picture plays
// on from there, or with DY_YT_PLAY=s plays on to that second unseeked, and
// quits. DY_YT_SAVE=1 downloads each instead, as the 下载 button does
// (#58). DY_YT_SHOT=file.png saves the home first, once its avatars are in. Run it with HOME pointed at a copy holding youtube-session.json and
// settings in the YouTube mode, so the user's own logins are not touched.
func (a *app) ytCheck(ids []string) {
	time.Sleep(2 * time.Second) // the window up
	wait := func(what string, start time.Time, limit time.Duration, done func(yp *ytPlayer) bool) bool {
		for time.Since(start) < limit {
			var ok bool
			var msg string
			a.call(func() {
				if yp := a.yt.player; yp != nil {
					ok, msg = done(yp), yp.errMsg
				}
			})
			if ok {
				log.Printf("yt check: %s after %v", what, time.Since(start).Round(10*time.Millisecond))
				return true
			}
			if msg != "" {
				log.Printf("yt check: %s failed after %v: %s", what, time.Since(start).Round(10*time.Millisecond), msg)
				return false
			}
			time.Sleep(20 * time.Millisecond)
		}
		log.Printf("yt check: %s not within %v", what, limit)
		return false
	}
	if shot := os.Getenv("DY_YT_SHOT"); shot != "" { // the home, once its avatars are in
		a.call(func() { mygo.App.Focus(); a.switchMode(modeYouTube) })
		for start := time.Now(); time.Since(start) < 20*time.Second; time.Sleep(200 * time.Millisecond) {
			var n, with int
			a.call(func() {
				for _, v := range a.yt.home.items {
					n++
					if v.AuthorAvatar != "" {
						with++
					}
				}
			})
			if n > 0 && with == n {
				break
			}
		}
		time.Sleep(2 * time.Second) // the avatar pictures down
		b, err := a.capture(a.win)
		if err == nil {
			err = os.WriteFile(shot, b, 0o644)
		}
		log.Println("yt check: home shot", err)
	}
	for _, id := range ids {
		start := time.Now()
		a.call(func() {
			mygo.App.Focus()
			a.switchMode(modeYouTube)
			a.ytOpenVideo(yt.Video{ID: id})
		})
		if !wait(id+" first picture", start, time.Minute, func(yp *ytPlayer) bool { return videoPictureReady(yp.pl.vp) }) {
			os.Exit(1)
		}
		if os.Getenv("DY_YT_SAVE") != "" {
			start := time.Now()
			a.call(func() {
				a.ytChooseDownload(a.yt.player)
				if a.yt.downloadOptionsOpen {
					a.yt.downloadOptionsOpen = false
					a.ytQueueDownload(a.yt.downloadOptions)
				}
			})
			for saving := true; saving && time.Since(start) < time.Hour; time.Sleep(200 * time.Millisecond) {
				a.call(func() { saving = a.yt.downloading(id) })
			}
			continue
		}
		if sec, err := strconv.Atoi(os.Getenv("DY_YT_PLAY")); err == nil {
			until := time.Duration(sec) * time.Second
			if !wait(fmt.Sprintf("%s plays to %v", id, until), time.Now(), until+30*time.Second, func(yp *ytPlayer) bool {
				return yp.pl.live != nil && yp.pl.live.Position() > until
			}) {
				os.Exit(1)
			}
			continue
		}
		time.Sleep(3 * time.Second)
		var target time.Duration
		start = time.Now()
		a.call(func() {
			yp := a.yt.player
			target = yp.duration() * 6 / 10
			if sec, err := strconv.Atoi(os.Getenv("DY_YT_SEEK")); err == nil {
				target = time.Duration(sec) * time.Second
			}
			yp.jump(target)
		})
		shot := os.Getenv("DY_YT_SEEK_SHOT") // the window as the seek waits, once its spinner shows
		if !wait(fmt.Sprintf("%s plays on from %v", id, target.Round(time.Second)), start, time.Minute, func(yp *ytPlayer) bool {
			if yp.seekWait.waits && time.Since(start) > seekSpinnerAfter+150*time.Millisecond && shot != "" {
				b, err := a.capture(a.win)
				if err == nil {
					err = os.WriteFile(shot, b, 0o644)
				}
				log.Printf("yt check: seek shot at %v: %v", time.Since(start).Round(10*time.Millisecond), err)
				shot = ""
			}
			return !yp.seeking && !yp.seekWait.waits && yp.pl.live != nil && yp.pl.live.Position() > target+time.Second
		}) {
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func (a *app) startDouyinServices() {
	if a.douyinStarted || a.win == nil || a.c == nil {
		return
	}
	a.douyinStarted = true
	switch {
	case len(a.pages) == 0:
	case a.isHome(a.cur()):
		a.prefetchOrbitCovers()
		a.ensureOrbitLoaded()
	default: // 推荐 as the launch page (#257) loads as the dock would show it
		a.fill()
	}
	a.startLogin()
	go func() {
		if hot, err := a.c.HotSearch(); err == nil {
			a.post(func() { a.hot = hot })
		}
	}()
}

// Run opens the window and blocks until it closes.
func Run() error {
	// One runs: two would share the login, and Douyin's scripts in each page
	// renew the device's signing keys, which Douyin then holds the other's
	// writes against, answering 用户未登录 and ending the session (2026-11-17,
	// a login lost after test builds ran beside the installed app).
	if !mygo.App.RequestSingleInstanceLock() {
		log.Println("douyin: already running")
		return nil
	}
	mygo.App.OnSecondInstance(func([]string, string) { mygo.App.Focus() })
	startLog(logDir()) // after the lock: a second instance would rotate the first's log
	c, err := dy.New()
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	a := &app{c: c, dir: filepath.Join(cache, "Douyin", "videos"), cacheDir: filepath.Join(cache, "Douyin"),
		feed: &page{title: "推荐", next: c.Feed}, tabPages: map[int]*page{}}
	a.picks = picksPage(c, "精选", 0)
	a.tabPages[0] = a.picks
	a.home = &page{title: "引力场", grid: true}
	a.orbitPicks = a.orbitPicksPage(c)
	a.orbit = orbitState{source: orbitPicks}
	a.loadOrbitCache()
	a.follow = a.followPage(c.FollowFeed)
	a.friends = &page{title: "朋友", next: c.FriendFeed(), grid: true, restart: c.FriendFeed}
	a.live = &page{title: "直播", next: c.LiveRooms(), grid: true, liveOnly: true, restart: c.LiveRooms, covers: liveCovers}
	a.drama = picksPage(c, "短剧", 300214) // 精选's 小剧场: Douyin's own 短剧 page comes rendered, with no list to read
	a.img = newImages(a.fetchImage, a.post)
	a.img.failed = a.imageFailed
	a.img.cacheDir = a.coverCacheDir()
	a.img.releasePixels = true
	a.photos = newImages(a.fetchImage, a.post)
	a.photos.keep, a.photos.budget, a.photos.releasePixels = photoKeep, photoBudget, true
	a.openMusic = openMusic
	a.openLivePhoto = a.openLiveClip
	a.setLiked, a.setSaved, a.likeComment = c.SetLiked, douyinSave(c), c.SetCommentLiked
	a.setFollowed = c.SetFollowed
	a.publishComment, a.uploadCommentImage = c.PublishComment, c.UploadCommentImage
	a.replies = c.Replies
	a.friendsToShare = c.ShareFriends
	a.prepareShare = c.PrepareShare
	a.sendShare = func(v dy.Video, u dy.Sharee) error { return c.ShareTo(v, u, false) }
	a.markNotInterested, a.setRecommended = c.MarkNotInterested, c.SetRecommended
	a.setLater = c.SetWatchLater
	a.sendWatched = c.Watched
	a.sendDanmaku = func(id string, at time.Duration, text string) error {
		if a.me.UID == "" {
			return errors.New("账号还没载入")
		}
		return c.SendDanmaku(id, a.me.UID, at, text)
	}
	a.web.a = a
	a.accounts = c.Accounts()
	a.web.session.Store(douyinSession(a.accounts.Current))
	a.ttWeb.a = a
	a.ytWeb.a = a
	c.SetWeb(&a.web)
	a.loadSettings(settingsFile())
	a.fourPlatformsOnly = true
	if !supportedPlatform(a.mode) {
		a.mode = modeDouyin
	}
	a.loadDyDownloads()
	a.loadLocalVideos()
	a.pages = []*page{a.launchRoot()}
	a.follow.next = a.follow.restart() // in the order the settings keep
	a.openHubLog()
	a.setCompanion(a.comp.on, false)
	os.RemoveAll(a.dir) // leftovers of a crashed run
	if os.Getenv("DY_LIVE_WRITE") != "" {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyProhibited)
	}
	a.installZoomMenu()
	// A click on a notification of a reserved series coming out opens it; one
	// that launched the app comes before the window, which opens it then.
	var launchNotice string
	mygo.App.OnNotificationClick(func(id string) {
		if a.win == nil {
			launchNotice = id
			return
		}
		if a.openDMNotice(id) || a.hgOpenReleaseNotice(id) {
			mygo.App.Focus()
			a.win.Invalidate()
		}
	})
	mygo.App.WhenReady(func() {
		// mygo.App.Run points SetCrashOutput at PathLogs/crash.log (MyEnjoy/logs);
		// restore Douyin/logs/crash.log so crashes and diagnostics stay together.
		setCrashLog(logDir())
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     tl(a.windowTitle()),
			Hidden:    os.Getenv("DY_LIVE_WRITE") != "",
			Width:     1280,
			Height:    820,
			MinWidth:  minWinW,
			MinHeight: minWinH,
			StateKey:  "main",
			// As MySpotify's: no title bar, the window buttons inset at the top left.
			TitleBarStyle:        mygo.TitleBarHidden,
			TitleBarHeight:       topBarHeight,
			TrafficLightPosition: &mygo.Point{X: 18, Y: 18},
			BackgroundColor:      onOff(a.orbit.theme == "dark" || a.orbit.theme == "" && mygo.Theme.IsDark(), darkPal.bgHex, lightPal.bgHex),
			Content:              ui.View(a.view),
		})
		// loadSettings ran before the window, when applyThemeSource could not
		// reach the native parts: without this, Windows' caption buttons are
		// drawn for the system's appearance, black on a dark page (#57, #59).
		a.applyThemeSource()
		stopReleases := a.hgWatchReleases()
		stopDMWatch := a.watchDMs()
		mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.quitting = true })
		a.quit = mygo.App.Quit
		a.applyBossKey()
		a.applyStealthKey()
		if runtime.GOOS == "windows" {
			offLock := mygo.Power.OnLockScreen(a.pauseOnScreenLock)
			offUnlock := mygo.Power.OnUnlockScreen(func() { a.screenLocked = false })
			a.win.OnClosed(func() {
				offLock()
				offUnlock()
			})
		}
		a.win.OnClose(func(e *mygo.CloseEvent) {
			if a.keepInTray() {
				e.PreventDefault()
				a.hideToTray()
			}
		})
		// Leaving the window, the user may look for what was watched on the phone.
		a.win.OnBlur(a.sendWatchedNow)
		// 切走窗口时 (#220): Windows reports no app going inactive, so the
		// window's blur, and the app no longer active once things settle.
		a.win.OnBlur(func() {
			if a.blurAction != blurKeep {
				time.AfterFunc(blurSettle, func() {
					a.post(func() {
						if !mygo.App.IsActive() {
							a.leftApp()
						}
					})
				})
			}
		})
		a.win.OnFocus(a.cameBack)
		a.followWhileMinimized(a.win)
		a.win.OnMinimize(func() { a.post(a.minimizedToTray) }) // out of the minimize's own messages
		a.win.OnClosed(func() {
			stopReleases()
			stopDMWatch()
			a.hgClose()
			a.biliClose()
			a.xhsClose()
			a.zhihuClose()
			a.customWebClose()
			a.closeDouyinCreator()
			a.ytClose()
			a.rrClose()
			a.tvClose()
			a.fqClose()
			a.liveClose()
			a.stopCompanion()
			a.keepWatched()
			if a.hub != nil {
				_ = a.hub.Flush()
			}
			a.preload.close()
			a.clipPreload.close()
			a.closeLiveRoom()
			if a.watchTimer != nil {
				a.watchTimer.Stop()
				a.watchTimer = nil
			}
			a.web.closed = true
			a.web.destroy()
			a.ttWeb.closed = true
			a.ttWeb.destroy()
			a.ytWeb.closed = true
			a.ytWeb.destroy()
			a.guestSigner.closed = true
			a.destroyGuestLiveSigner()
			for _, p := range a.pages {
				for _, s := range p.list {
					a.release(s)
				}
			}
			a.closeAISubSession()
			a.setPip(false)
			if err := a.flushSettings(); err != nil {
				log.Printf("settings: %v", err)
			}
		})
		a.win.OnLeaveFullScreen(func() {
			a.syncAlwaysOnTop()
		})
		switch a.mode {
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
		case modeTikTok: // from Douyin's state, which it puts aside
			a.mode = modeDouyin
			a.switchMode(modeTikTok)
		default:
			a.startDouyinServices()
		}
		if launchNotice != "" {
			if !a.openDMNotice(launchNotice) {
				a.hgOpenReleaseNotice(launchNotice)
			}
		}
		if port := os.Getenv("MYDOUYIN_DM_PORT"); port != "" {
			if srv, link, err := a.startDMWeb(port); err != nil {
				log.Printf("douyin: private message web: %v", err)
			} else {
				log.Printf("douyin: private message web: %s", link)
				a.win.OnClosed(func() { _ = srv.Close() })
			}
		}
		if f := stallFile(); f != "" {
			go watchMainThread(context.Background(), func(fn func()) { go mygo.RunOnMain(fn) }, f, mainStallAfter)
		}
		mygo.Theme.OnUpdated(func() { a.post(func() {}) })
		if dir := os.Getenv("DY_SHOT"); dir != "" {
			go a.selfCheck(dir)
		}
		if id := os.Getenv("DY_LIVE_WRITE"); id != "" {
			go a.liveWriteCheck(id)
		}
		if id := os.Getenv("DY_WATCHED_CHECK"); id != "" {
			go a.watchedCheck(id)
		}
		if ids := os.Getenv("DY_YT_CHECK"); ids != "" {
			go a.ytCheck(strings.Split(ids, ","))
		}
	})
	log.Println("douyin: running")
	return mygo.App.Run()
}
