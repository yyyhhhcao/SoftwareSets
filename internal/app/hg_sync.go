package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

const (
	hgCloudUploadInterval = 30 * time.Second
	hgCloudUploadMinDelta = 5 * time.Second
)

const (
	hgWebLoginDomain = "hongguoduanju.com"
	hgWebLoginURL    = "https://" + hgWebLoginDomain + "/"

	hgWebLoginScrollableDialog = `document.addEventListener("DOMContentLoaded", () => {
	const style = document.createElement("style");
	style.textContent = '[role="dialog"]{overflow-x:hidden!important;overflow-y:auto!important;overscroll-behavior:contain}';
	document.head.appendChild(style);
});`
)

var (
	hgQRPollInterval  = 2 * time.Second
	hgWebPollInterval = 700 * time.Millisecond
	hgSiteCookies     = func() ([]mygo.Cookie, error) { return siteCookies(hgWebLoginDomain) }
	hgClearWebCookies = clearHongguoWebCookies
)

type hgLoginMode uint8

const (
	hgLoginQR hgLoginMode = iota
	hgLoginWeb
)

type hgWebLoginPhase uint8

const (
	hgWebIdle hgWebLoginPhase = iota
	hgWebPreparing
	hgWebWaiting
	hgWebVerifying
	hgWebFailed
)

// hgAccountAPI is what MyHongguo needs from the signed-in account side;
// *hg.AccountService implements it.
type hgAccountAPI interface {
	Reconfigure(cfg hg.Config)
	LoggedIn() bool
	CurrentAccount() hg.Account
	Logout() error
	QRGenerate(ctx context.Context) (hg.QRCode, error)
	QRPoll(ctx context.Context, attemptID string) (hg.QRPollResult, error)
	QRComplete(ctx context.Context, attemptID string) (hg.Account, error)
	CompleteCookieLogin(ctx context.Context, cookies map[string]string) (hg.Account, error)
	QRCancel(attemptID string)
	AccountProfile(ctx context.Context) (hg.Account, error)
	CloudHistory(ctx context.Context, bookType, offset, limit int) (hg.CloudHistoryPage, error)
	UploadCloudProgress(ctx context.Context, p hg.CloudProgress) error
	CloudFavorites(ctx context.Context) ([]hg.CloudFavorite, error)
	SetCloudFavorite(ctx context.Context, seriesID string, add bool) ([]hg.CloudFavorite, error)
	CloudReservations(ctx context.Context, online bool) ([]hg.CloudReservation, error)
	CloudReserve(ctx context.Context, seriesID string) error
	SendDanmaku(ctx context.Context, seriesID, episodeID string, at time.Duration, text string) (hg.Danmaku, error)
}

// hgAuth is the signed-in account state. Logout replaces it wholesale, so
// the cloud caches go with the account and gen moves on.
type hgAuth struct {
	api      hgAccountAPI
	checked  bool
	gen      int
	signedIn bool
	account  hg.Account

	loginOpen   bool
	accountOpen bool
	loginMode   hgLoginMode
	qrID        string
	qrBmp       *ui.Bitmap
	qrStatus    hg.QRStatus
	qrMsg       string
	qrErr       string
	qrLoading   bool
	qrGen       int
	qrCancel    context.CancelFunc

	webPhase  hgWebLoginPhase
	webView   *mygo.WebView
	webCancel context.CancelFunc
	webGen    int
	webStatus string
	webErr    string
	webDone   <-chan struct{} // next attempt waits for previous cookie work to finish

	profileLoading bool
	profileErr     string
	hist           []hg.CloudProgress
	histBy         map[string]hg.CloudProgress
	histLoaded     bool
	histLoading    bool
	histErr        string
	favs           []hg.CloudFavorite
	favLoaded      bool
	favLoading     bool
	favErr         string
	resvOnline     []hg.CloudReservation
	resvUpcoming   []hg.CloudReservation
	resvLoaded     bool
	resvLoading    bool
	resvErr        string
	reserveBusy    map[string]bool
	trackRev       uint64
	resRev         uint64

	upBusy    bool
	upPending []hg.CloudProgress
	upCancel  context.CancelFunc
	upLastAt  time.Time
	upLastPos time.Duration
	upLastEp  string
}

// hgAccount returns the account service, creating it on first use. It is
// nil when the service cannot hold an account (no profile directory).
func (a *app) hgAccount() hgAccountAPI {
	h := a.hg
	if h == nil || h.svc == nil {
		return nil
	}
	if h.auth.api == nil {
		if a.newHGAccount != nil {
			h.auth.api = a.newHGAccount(h.svc)
		} else if c, ok := h.svc.(*hg.Client); ok && h.cfg.ProfileDir != "" {
			h.auth.api = hg.NewAccountService(c)
		}
	}
	return h.auth.api
}

// hgCheckAuth restores a saved session once per app run and refreshes the
// account's cloud data behind it.
func (a *app) hgCheckAuth() {
	h := a.hg
	if h == nil || h.auth.checked {
		return
	}
	api := a.hgAccount()
	if api == nil {
		return
	}
	h.auth.checked = true
	h.auth.signedIn = api.LoggedIn()
	h.auth.account = api.CurrentAccount()
	if h.auth.signedIn {
		a.hgRefreshCloud()
	}
}

// hgRefreshCloud rereads the profile, history, shelf and reservations of the
// signed-in account. Each part skips while its last read is in flight.
func (a *app) hgRefreshCloud() {
	h := a.hg
	if h == nil || h.auth.api == nil || !h.auth.signedIn {
		return
	}
	au, api, gen := &h.auth, h.auth.api, h.auth.gen
	stale := func() bool { return a.hg != h || h.auth.gen != gen }
	if !au.profileLoading {
		au.profileLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
			acc, err := api.AccountProfile(ctx)
			cancel()
			a.post(func() {
				if stale() {
					return
				}
				au.profileLoading = false
				au.profileErr = errText(err)
				if err == nil {
					au.account = acc
				}
			})
		}()
	}
	if !au.histLoading {
		au.histLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*hgRequestTimeout)
			items, err := hg.ReadCloudHistory(ctx, api)
			cancel()
			a.post(func() {
				if stale() {
					return
				}
				au.histLoading = false
				au.histErr = errText(err)
				if err == nil {
					au.setCloudHistory(items)
				}
			})
		}()
	}
	if !au.favLoading {
		au.favLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
			favs, err := api.CloudFavorites(ctx)
			cancel()
			a.post(func() {
				if stale() {
					return
				}
				au.favLoading = false
				au.favErr = errText(err)
				if err == nil {
					au.favs, au.favLoaded = favs, true
					au.trackRev++
				}
			})
		}()
	}
	if !au.resvLoading {
		au.resvLoading = true
		go func() {
			// Both lists read every page, 20 a request (#344).
			ctx, cancel := context.WithTimeout(context.Background(), 2*hgRequestTimeout)
			upcoming, err := api.CloudReservations(ctx, false)
			var online []hg.CloudReservation
			if err == nil {
				online, err = api.CloudReservations(ctx, true)
			}
			cancel()
			a.post(func() {
				if stale() {
					return
				}
				au.resvLoading = false
				au.resvErr = errText(err)
				if err == nil {
					au.resvUpcoming, au.resvOnline, au.resvLoaded = upcoming, online, true
					au.resRev++
					a.hgApplyCloudOnlineReservations(h, online)
				}
			})
		}()
	}
}

func (au *hgAuth) setCloudHistory(items []hg.CloudProgress) {
	au.hist, au.histLoaded = items, true
	au.trackRev++
	au.histBy = make(map[string]hg.CloudProgress, len(items))
	for _, p := range items {
		au.histBy[p.Series.ID] = p
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// hgLogout drops the session and everything read under it.
func (a *app) hgLogout() {
	h := a.hg
	if h == nil || h.auth.api == nil {
		return
	}
	a.hgCloseLogin()
	if h.auth.upCancel != nil {
		h.auth.upCancel()
	}
	err := h.auth.api.Logout()
	previous := h.auth.webDone
	h.auth = hgAuth{api: h.auth.api, checked: true, gen: h.auth.gen + 1}
	if a.win != nil || previous != nil {
		done := make(chan struct{})
		h.auth.webDone = done
		clearCookies := hgClearWebCookies
		go func() {
			defer close(done)
			if previous != nil {
				<-previous
			}
			_ = clearCookies()
		}()
	}
	if err != nil {
		a.toast = "红果账号退出时没能删除登录文件：" + err.Error()
		return
	}
	a.toast = "已退出红果账号"
}

// hgMergedProgress is where a series resumes: the newer of this device's
// record and the account's, this device winning a tie.
func hgMergedProgress(h *hgApp, seriesID string) (hg.WatchEntry, bool) {
	var local hg.WatchEntry
	hasLocal := false
	if h.hist != nil {
		local, hasLocal = h.hist.Get(seriesID)
	}
	cloud, hasCloud := h.auth.histBy[seriesID]
	if !hasCloud || cloud.EpisodeIndex <= 0 || (hasLocal && !cloud.UpdatedAt.After(local.UpdatedAt)) {
		return local, hasLocal
	}
	e := local
	if cloud.EpisodeID != local.EpisodeID || cloud.EpisodeIndex != local.EpisodeIndex {
		e.Finished, e.Duration = false, 0
	}
	if cloud.Duration > 0 {
		e.Duration = cloud.Duration
	}
	e.SeriesID = seriesID
	e.Title = hgFirstNonEmpty(local.Title, cloud.Series.Title)
	e.CoverURL = hgFirstNonEmpty(local.CoverURL, cloud.Series.CoverURL)
	if e.EpisodeCount == 0 {
		e.EpisodeCount = cloud.EpisodeCount
	}
	e.EpisodeID, e.EpisodeIndex, e.Position, e.UpdatedAt = cloud.EpisodeID, cloud.EpisodeIndex, cloud.Position, cloud.UpdatedAt
	e.Positions = maps.Clone(local.Positions)
	if cloud.EpisodeID != "" {
		if e.Positions == nil {
			e.Positions = map[string]time.Duration{}
		}
		e.Positions[cloud.EpisodeID] = cloud.Position
	}
	return e, true
}

// hgTrackEntry is one card of 追剧's 我的追剧 or 最近观看: what this device
// and the signed-in account know of a series, merged. Neither side's store
// changes; the merge is redone each frame.
type hgTrackEntry struct {
	hg.WatchEntry
	InLocal, InCloud bool
}

func (e *hgTrackEntry) fill(s hg.Series) {
	e.Title = hgFirstNonEmpty(e.Title, s.Title)
	e.CoverURL = hgFirstNonEmpty(e.CoverURL, s.CoverURL)
	if e.EpisodeCount == 0 {
		e.EpisodeCount = s.EpisodeCount
	}
}

func (e hgTrackEntry) series() hg.Series {
	return hg.Series{ID: e.SeriesID, Title: e.Title, CoverURL: e.CoverURL, EpisodeCount: e.EpisodeCount}
}

// hgFinishTail is how near the end of a known duration a single episode's
// position must be for a record without Finished to count as watched.
const hgFinishTail = 5 * time.Second

// hgSeriesDone tells whether e's whole series is watched (#343). A series of
// several episodes is done once its record is at the last episode, however
// far into it, so replaying that episode from its start keeps it done and
// going back to an earlier one undoes it (#346). A single episode is done
// once it played to its end, as this device saw it (Finished) or as the
// position says. Nothing started and nothing with an unknown episode count
// is done.
func hgSeriesDone(e hg.WatchEntry) bool {
	if e.EpisodeCount <= 0 || e.EpisodeIndex < e.EpisodeCount {
		return false
	}
	return e.EpisodeCount > 1 || e.Finished || e.Duration > 0 && e.Position >= e.Duration-hgFinishTail
}

// hgSplit is items under each pill of a 全部 / A / B row, in their order:
// all of them, those without b, those with b.
func hgSplit[T any](items []T, b func(T) bool) [3][]T {
	var out [3][]T
	out[0] = items
	for _, it := range items {
		i := 1
		if b(it) {
			i = 2
		}
		out[i] = append(out[i], it)
	}
	return out
}

var (
	hgWatchPills = [3]string{"全部", "未看完", "已看完"}
	hgResPills   = [3]string{"全部", "待上线", "已上线"}
)

func hgSplitWatched(entries []hgTrackEntry) [3][]hgTrackEntry {
	return hgSplit(entries, func(e hgTrackEntry) bool { return hgSeriesDone(e.WatchEntry) })
}

func hgSortTrack(out []hgTrackEntry) {
	slices.SortStableFunc(out, func(x, y hgTrackEntry) int { return y.UpdatedAt.Compare(x.UpdatedAt) })
}

// hgMergedFavorites is 我的追剧: this device's favorites and, signed in, the
// account's shelf, each with where it resumes.
func hgMergedFavorites(h *hgApp) []hgTrackEntry {
	var out []hgTrackEntry
	at := map[string]int{}
	if h.hist != nil {
		for _, f := range h.hist.Favorites() {
			e, _ := hgMergedProgress(h, f.SeriesID)
			at[f.SeriesID] = len(out)
			out = append(out, hgTrackEntry{WatchEntry: e, InLocal: true})
		}
	}
	if h.auth.signedIn {
		for _, f := range h.auth.favs {
			i, ok := at[f.Series.ID]
			if !ok {
				e, _ := hgMergedProgress(h, f.Series.ID)
				e.SeriesID = f.Series.ID
				i = len(out)
				at[f.Series.ID] = i
				out = append(out, hgTrackEntry{WatchEntry: e})
			}
			out[i].InCloud = true
			out[i].fill(f.Series)
			if f.CollectedAt.After(out[i].UpdatedAt) {
				out[i].UpdatedAt = f.CollectedAt
			}
		}
	}
	hgSortTrack(out)
	return out
}

// hgMergedHistory is 最近观看: this device's history and, signed in, the
// account's, one card a series at its newer record. An account record no
// newer than the series' removal here stays out (#348).
func hgMergedHistory(h *hgApp) []hgTrackEntry {
	var out []hgTrackEntry
	at := map[string]int{}
	if h.hist != nil {
		for _, e := range h.hist.Recent() {
			at[e.SeriesID] = len(out)
			out = append(out, hgTrackEntry{WatchEntry: e, InLocal: true})
		}
	}
	if h.auth.signedIn {
		for _, p := range h.auth.hist {
			if h.hist != nil {
				if gone, hidden := h.hist.HiddenAt(p.Series.ID); hidden && !p.UpdatedAt.After(gone) {
					continue
				}
			}
			i, ok := at[p.Series.ID]
			if ok {
				e, _ := hgMergedProgress(h, p.Series.ID)
				out[i].EpisodeID, out[i].EpisodeIndex, out[i].Position, out[i].UpdatedAt = e.EpisodeID, e.EpisodeIndex, e.Position, e.UpdatedAt
				out[i].Duration, out[i].Finished = e.Duration, e.Finished
			} else {
				i = len(out)
				at[p.Series.ID] = i
				out = append(out, hgTrackEntry{WatchEntry: hg.WatchEntry{
					SeriesID:     p.Series.ID,
					EpisodeID:    p.EpisodeID,
					EpisodeIndex: p.EpisodeIndex,
					Position:     p.Position,
					Duration:     p.Duration,
					UpdatedAt:    p.UpdatedAt,
					EpisodeCount: p.EpisodeCount,
				}})
			}
			out[i].InCloud = true
			out[i].fill(p.Series)
		}
	}
	hgSortTrack(out)
	return out
}

// hgReservation is one card of 我的预约: a reservation on this device, in
// the account, or both.
type hgReservation struct {
	Series           hg.Series
	SeasonLabel      string
	InLocal, InCloud bool
	Online, Unread   bool
	Playable         bool // false for an account entry without a series id
	When             string
	publish          time.Time
}

// hgMergedReservations lists this device's reservations and, signed in, the
// account's: unread releases first, then what is to come, the soonest
// first, then releases already opened.
func hgMergedReservations(h *hgApp) []hgReservation {
	var out []hgReservation
	at := map[string]int{}
	if h.res != nil {
		for _, e := range h.res.List() {
			at[strings.TrimPrefix(e.SeriesID, "reservation:")] = len(out)
			out = append(out, hgReservation{
				Series:      hg.Series{ID: e.SeriesID, Title: e.Title, CoverURL: e.CoverURL, EpisodeCount: e.EpisodeCount},
				SeasonLabel: e.SeasonLabel,
				InLocal:     true,
				Online:      e.Online(),
				Unread:      e.Online() && !e.SeenOnline,
				Playable:    !strings.HasPrefix(e.SeriesID, "reservation:"),
				When:        hgExpectedRelease(e),
				publish:     e.ExpectedPublishAt,
			})
		}
	}
	if h.auth.signedIn {
		for _, r := range slices.Concat(h.auth.resvUpcoming, h.auth.resvOnline) {
			key := strings.TrimPrefix(r.Series.ID, "reservation:")
			i, ok := at[key]
			if !ok {
				i = len(out)
				at[key] = i
				out = append(out, hgReservation{Series: r.Series})
			}
			it := &out[i]
			it.InCloud = true
			if r.Playable && !it.Playable {
				it.Series.ID, it.Playable = r.Series.ID, true
			}
			it.Series.Title = hgFirstNonEmpty(it.Series.Title, r.Series.Title)
			it.Series.CoverURL = hgFirstNonEmpty(it.Series.CoverURL, r.Series.CoverURL)
			it.Series.EpisodeCount = cmp.Or(it.Series.EpisodeCount, r.Series.EpisodeCount)
			it.Online = it.Online || r.Online
			if it.publish.IsZero() {
				it.publish = r.PublishAt
			}
			if !it.InLocal {
				it.When = hgFirstNonEmpty(r.PublishText, it.When)
				if it.When == "" && !r.PublishAt.IsZero() {
					it.When = r.PublishAt.Local().Format("1月2日上线")
				}
			}
		}
	}
	group := func(r hgReservation) int {
		switch {
		case r.Unread:
			return 0
		case !r.Online:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(x, y hgReservation) int {
		if c := cmp.Compare(group(x), group(y)); c != 0 || x.Online {
			return c
		}
		return cmp.Compare(hgPublishOrder(x.publish), hgPublishOrder(y.publish))
	})
	return out
}

func hgPublishOrder(t time.Time) int64 {
	if t.IsZero() {
		return math.MaxInt64
	}
	return t.Unix()
}

// hgSyncProgress reports the playing episode to the account: at once on a
// forced checkpoint (switch, pause, stop), otherwise every 30 s once the
// position moved 5 s. Reports never overlap; waiting updates coalesce per
// series and are sent in queue order.
func (a *app) hgSyncProgress(series hg.Series, ep hg.Episode, pos, dur time.Duration, force bool) {
	h := a.hg
	if h == nil || h.auth.api == nil || !h.auth.signedIn || series.ID == "" || ep.Index <= 0 {
		return
	}
	au := &h.auth
	now := time.Now()
	moved := au.upLastEp != ep.ID || (pos-au.upLastPos).Abs() >= hgCloudUploadMinDelta
	if !force && (now.Sub(au.upLastAt) < hgCloudUploadInterval || !moved) {
		return
	}
	if force && au.upLastEp == ep.ID && (pos-au.upLastPos).Abs() < time.Second {
		return
	}
	au.upLastAt, au.upLastPos, au.upLastEp = now, pos, ep.ID
	p := hg.CloudProgress{
		Series:       series,
		EpisodeID:    ep.ID,
		EpisodeIndex: ep.Index,
		Position:     pos,
		Duration:     dur,
		UpdatedAt:    now,
		EpisodeCount: series.EpisodeCount,
		BookType:     cmp.Or(au.histBy[series.ID].BookType, hg.BookTypeForContent(ep.ContentType), hg.BookTypeForContent(series.ContentType)),
	}
	if au.upBusy {
		if i := slices.IndexFunc(au.upPending, func(x hg.CloudProgress) bool { return x.Series.ID == p.Series.ID }); i >= 0 {
			au.upPending[i] = p
		} else {
			au.upPending = append(au.upPending, p)
		}
		return
	}
	a.hgSendProgress(p)
}

func (a *app) hgSendProgress(p hg.CloudProgress) {
	h := a.hg
	au, api, gen := &h.auth, h.auth.api, h.auth.gen
	ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
	au.upBusy, au.upCancel = true, cancel
	go func() {
		err := api.UploadCloudProgress(ctx, p)
		cancel()
		a.post(func() {
			if a.hg != h || h.auth.gen != gen {
				return
			}
			au.upBusy, au.upCancel = false, nil
			if err == nil {
				if au.histBy == nil {
					au.histBy = map[string]hg.CloudProgress{}
				}
				au.histBy[p.Series.ID] = p
				au.hist = slices.DeleteFunc(au.hist, func(x hg.CloudProgress) bool { return x.Series.ID == p.Series.ID })
				au.hist = slices.Insert(au.hist, 0, p)
				au.trackRev++
			}
			if len(au.upPending) > 0 {
				next := au.upPending[0]
				au.upPending = slices.Delete(au.upPending, 0, 1)
				a.hgSendProgress(next)
			}
		})
	}()
}

// hgSyncFavorite mirrors a 追剧 toggle on the account's shelf. The device's
// own favorite stays as the user set it whatever the account answers. A
// removal leaves the shelf at once and comes back if the account refuses.
func (a *app) hgSyncFavorite(series hg.Series, add bool) {
	h := a.hg
	if h == nil || h.auth.api == nil || !h.auth.signedIn || series.ID == "" {
		return
	}
	au, api, gen := &h.auth, h.auth.api, h.auth.gen
	before := au.favs
	if !add {
		au.favs = slices.DeleteFunc(slices.Clone(au.favs), func(f hg.CloudFavorite) bool { return f.Series.ID == series.ID })
		au.trackRev++
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		favs, err := api.SetCloudFavorite(ctx, series.ID, add)
		cancel()
		a.post(func() {
			if a.hg != h || h.auth.gen != gen {
				return
			}
			if err != nil {
				a.toast = "红果账号追剧没同步上：" + err.Error()
				if !add {
					au.favs = before
					au.trackRev++
				}
				return
			}
			au.favs, au.favLoaded, au.favErr = favs, true, ""
			au.trackRev++
		})
	}()
}

// hgReserve asks the account to reserve an upcoming series, then rereads the
// upcoming list: only a listed reservation counts as done.
func (a *app) hgReserve(series hg.Series) {
	h := a.hg
	if h == nil || h.auth.api == nil || !h.auth.signedIn || series.ID == "" || h.auth.reserveBusy[series.ID] {
		return
	}
	au, api, gen := &h.auth, h.auth.api, h.auth.gen
	if au.reserveBusy == nil {
		au.reserveBusy = map[string]bool{}
	}
	au.reserveBusy[series.ID] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		defer cancel()
		err := api.CloudReserve(ctx, series.ID)
		var upcoming []hg.CloudReservation
		var listErr error
		if err == nil {
			upcoming, listErr = api.CloudReservations(ctx, false)
		}
		a.post(func() {
			if a.hg != h || h.auth.gen != gen {
				return
			}
			delete(au.reserveBusy, series.ID)
			switch {
			case err != nil:
				a.toast = "预约失败：" + err.Error()
			case listErr != nil:
				a.toast = "红果已接受预约请求，尚未在账号列表确认"
			default:
				au.resvUpcoming, au.resvLoaded = upcoming, true
				au.resRev++
				a.toast = onOff(hgCloudReservedIn(au, series.ID), "已预约「"+series.Title+"」", "红果已接受预约请求，尚未在账号列表确认")
			}
		})
	}()
}

func hgCloudReservedIn(au *hgAuth, seriesID string) bool {
	return slices.ContainsFunc(au.resvUpcoming, func(r hg.CloudReservation) bool {
		return r.Series.ID == seriesID || r.Series.ID == "reservation:"+seriesID
	})
}

// hgStartQR fetches a fresh login code and polls it until it is confirmed,
// expires or the dialog closes.
func (a *app) hgStartQR() {
	h := a.hg
	api := a.hgAccount()
	if h == nil || api == nil {
		return
	}
	au := &h.auth
	a.hgStopQR()
	ctx, cancel := context.WithCancel(context.Background())
	au.qrCancel = cancel
	au.qrGen++
	gen := au.qrGen
	au.qrLoading, au.qrErr, au.qrBmp, au.qrStatus = true, "", nil, hg.QRWaiting
	au.qrMsg = "正在生成登录二维码…"
	interval := hgQRPollInterval
	live := func() bool { return ctx.Err() == nil && a.hg == h && au.qrGen == gen && au.loginOpen }
	go func() {
		gctx, gcancel := context.WithTimeout(ctx, hgRequestTimeout)
		qr, err := api.QRGenerate(gctx)
		gcancel()
		completed := false
		if err == nil {
			defer func() {
				if !completed {
					api.QRCancel(qr.AttemptID)
				}
			}()
		}
		bmp := decodeQRBitmap(qr.ImageBytes, err)
		if err == nil && bmp == nil {
			err = errors.New("二维码图片无法显示，请刷新")
		}
		a.post(func() {
			if !live() {
				return
			}
			au.qrLoading = false
			if err != nil {
				au.qrErr, au.qrMsg = err.Error(), ""
				return
			}
			au.qrID, au.qrBmp, au.qrMsg = qr.AttemptID, bmp, "请使用红果短剧 App 扫码登录"
		})
		if err != nil {
			return
		}
		tk := time.NewTicker(interval)
		defer tk.Stop()
		lastStatus := hg.QRWaiting
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			pctx, pcancel := context.WithTimeout(ctx, 15*time.Second)
			res, perr := api.QRPoll(pctx, qr.AttemptID)
			pcancel()
			if ctx.Err() != nil {
				return
			}
			if perr != nil && !errors.Is(perr, hg.ErrQRAttemptGone) {
				continue
			}
			if perr == nil && res.Status == lastStatus && (res.Status == hg.QRWaiting || res.Status == hg.QRScanned) {
				continue
			}
			lastStatus = res.Status
			refreshed := decodeQRBitmap(res.ImageBytes, nil)
			var acc hg.Account
			var cerr error
			if perr == nil && res.Status == hg.QRConfirmed {
				completed = true
				a.post(func() {
					if live() {
						au.qrStatus, au.qrMsg = hg.QRConfirmed, "正在校验账号数据…"
					}
				})
				cctx, ccancel := context.WithTimeout(ctx, hgRequestTimeout)
				acc, cerr = api.QRComplete(cctx, qr.AttemptID)
				ccancel()
			}
			a.post(func() {
				if !live() {
					return
				}
				a.hgApplyQRPoll(res, perr, refreshed, acc, cerr)
			})
			if perr != nil || res.Status == hg.QRExpired || res.Status == hg.QRCancelled || res.Status == hg.QRConfirmed {
				return
			}
		}
	}()
}

func decodeQRBitmap(img []byte, err error) *ui.Bitmap {
	if err != nil || len(img) == 0 {
		return nil
	}
	bmp, derr := ui.DecodeBitmap(img)
	if derr != nil {
		return nil
	}
	return bmp
}

func (a *app) hgApplyQRPoll(res hg.QRPollResult, perr error, refreshed *ui.Bitmap, acc hg.Account, cerr error) {
	au := &a.hg.auth
	if perr != nil {
		au.qrStatus, au.qrMsg = hg.QRExpired, "二维码已失效，请刷新二维码"
		return
	}
	au.qrStatus = res.Status
	switch res.Status {
	case hg.QRWaiting:
		au.qrMsg = "请使用红果短剧 App 扫码登录"
	case hg.QRScanned:
		au.qrMsg = "已扫码，请在手机确认"
	case hg.QRRefreshed:
		if refreshed != nil {
			au.qrBmp = refreshed
		}
		au.qrStatus, au.qrMsg = hg.QRWaiting, "二维码已更新，请重新扫码"
	case hg.QRExpired:
		au.qrMsg = "二维码已过期"
	case hg.QRCancelled:
		au.qrStatus, au.qrMsg = hg.QRExpired, "已在手机上取消，请刷新二维码"
	case hg.QRConfirmed:
		if cerr != nil {
			au.qrStatus, au.qrMsg, au.qrErr = hg.QRExpired, "", cerr.Error()
			return
		}
		a.hgOnLoginSuccess(acc)
	}
}

func (a *app) hgOnLoginSuccess(acc hg.Account) {
	h := a.hg
	api := h.auth.api
	a.hgCloseLogin()
	h.auth = hgAuth{api: api, checked: true, gen: h.auth.gen + 1, signedIn: true, account: acc, webDone: h.auth.webDone}
	a.toast = "已登录红果账号：" + hgFirstNonEmpty(acc.Name, "红果用户")
	a.hgRefreshCloud()
}

func (a *app) hgOpenLogin() {
	h := a.ensureHG()
	if a.hgAccount() == nil {
		a.toast = "红果账号不可用：" + hgFirstNonEmpty(h.err, "没有可写的配置目录")
		return
	}
	a.hgCloseLogin()
	h.auth.accountOpen = false
	h.auth.loginOpen = true
	h.auth.loginMode = hgLoginQR
	a.hgStartQR()
}

func (a *app) hgStopQR() {
	au := &a.hg.auth
	au.qrGen++
	if au.qrCancel != nil {
		au.qrCancel()
		au.qrCancel = nil
	}
	au.qrID = ""
	au.qrLoading = false
}

func (a *app) hgCloseLogin() {
	if a.hg == nil {
		return
	}
	a.hg.auth.loginOpen = false
	a.hgStopQR()
	a.hgCloseWebLogin()
}

func (a *app) hgSwitchLoginMode(mode hgLoginMode) {
	if a.hg == nil || !a.hg.auth.loginOpen || a.hg.auth.loginMode == mode {
		return
	}
	a.hg.auth.loginMode = mode
	if mode == hgLoginWeb {
		a.hgStopQR()
		a.hgOpenWebLogin()
	} else {
		a.hgCloseWebLogin()
		a.hgStartQR()
	}
}

func (a *app) hgCloseWebLogin() {
	au := &a.hg.auth
	au.webGen++
	if au.webCancel != nil {
		au.webCancel()
		au.webCancel = nil
	}
	if au.webView != nil {
		au.webView.Destroy()
		au.webView = nil
	}
	au.webPhase, au.webStatus, au.webErr = hgWebIdle, "", ""
}

func (a *app) hgReloadWebLogin() {
	if a.hg != nil && a.hg.auth.loginOpen && a.hg.auth.loginMode == hgLoginWeb {
		a.hgOpenWebLogin()
	}
}

func (a *app) hgOpenWebLogin() {
	h := a.hg
	au := &h.auth
	a.hgCloseWebLogin()
	au.webPhase, au.webStatus = hgWebPreparing, "正在准备官网登录页…"
	var p *mygo.Page
	if a.win != nil {
		v, err := a.win.NewWebView(mygo.WebViewOptions{
			URL:             "about:blank",
			Page:            mygo.PageOptions{UserAgentSuffix: safariUA, PreloadScript: hgWebLoginScrollableDialog},
			BackgroundColor: onOff(pal.dark, "#1b1c23", "#ffffff"),
		})
		if err != nil {
			au.webPhase, au.webStatus, au.webErr = hgWebFailed, "官网登录页打开失败", err.Error()
			return
		}
		au.webView = v
		p = v.Page()
		p.SetAudioMuted(true)
	}

	ctx, cancel := context.WithCancel(context.Background())
	au.webCancel = cancel
	gen, previous := au.webGen, au.webDone
	done := make(chan struct{})
	au.webDone = done
	live := func() bool { return ctx.Err() == nil && a.hg == h && au.webGen == gen && au.loginOpen }
	post := func(fn func()) {
		a.post(func() {
			if live() {
				fn()
			}
		})
	}
	if p != nil {
		p.OnDidFinishLoad(func() {
			post(func() {
				if !p.IsLoading() {
					go hgOpenOfficialLoginModal(ctx, p)
				}
			})
		})
		p.OnDidFailLoad(func(e *mygo.LoadError) {
			if e == nil || e.URL == "about:blank" {
				return
			}
			desc := e.Description
			post(func() {
				if au.webPhase == hgWebWaiting {
					au.webPhase, au.webStatus, au.webErr = hgWebFailed, "官网登录页加载失败", desc
				}
			})
		})
	}

	api, interval := au.api, hgWebPollInterval
	readCookies, clearCookies := hgSiteCookies, hgClearWebCookies
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if ctx.Err() != nil {
			return
		}
		if err := clearCookies(); err != nil {
			post(func() {
				au.webPhase, au.webStatus, au.webErr = hgWebFailed, "无法清理官网登录状态，请刷新重试", err.Error()
			})
			return
		}
		ready := make(chan struct{})
		post(func() {
			au.webPhase, au.webStatus = hgWebWaiting, "请在官网页面完成登录"
			if p != nil {
				_ = p.LoadURL(hgWebLoginURL)
			}
			close(ready)
		})
		select {
		case <-ctx.Done():
			return
		case <-ready:
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		var lastFailedFP [sha256.Size]byte
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			list, err := readCookies()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				continue
			}
			cookies, fp := hgWebSessionCookies(list)
			if cookies == nil || fp == lastFailedFP {
				continue
			}
			post(func() { au.webPhase, au.webStatus, au.webErr = hgWebVerifying, "正在校验账号数据…", "" })
			verifyCtx, stop := context.WithTimeout(ctx, hgRequestTimeout)
			acc, err := api.CompleteCookieLogin(verifyCtx, cookies)
			stop()
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				post(func() { a.hgOnLoginSuccess(acc) })
				return
			}
			lastFailedFP = fp
			post(func() {
				au.webPhase, au.webStatus, au.webErr = hgWebFailed, "账号校验失败，请重新登录", err.Error()
			})
			if clearCookies() == nil && p != nil {
				post(func() { _ = p.LoadURL(hgWebLoginURL) })
			}
		}
	}()
}

func hgOpenOfficialLoginModal(ctx context.Context, p *mygo.Page) {
	u, err := url.Parse(p.URL())
	if ctx.Err() != nil || err != nil || u.Scheme != "https" || (u.Host != hgWebLoginDomain && u.Host != "www."+hgWebLoginDomain) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, _ = p.EvalContext(ctx, `
if (location.origin !== "https://hongguoduanju.com" && location.origin !== "https://www.hongguoduanju.com") return;
if (window.__mygoHongguoLoginOpened || document.querySelector('[role="dialog"]')) return;
const btn = Array.from(document.querySelectorAll('button')).find((b) => b.textContent && b.textContent.trim() === '登录' && String(b.className || '').includes('pc-entry'));
if (!btn) return;
window.__mygoHongguoLoginOpened = true;
btn.click();`)
}

func hgWebSessionCookies(list []mygo.Cookie) (map[string]string, [sha256.Size]byte) {
	cookies := make(map[string]string)
	now := time.Now()
	for _, ck := range list {
		host := strings.TrimPrefix(strings.ToLower(ck.Domain), ".")
		if host != hgWebLoginDomain && !strings.HasSuffix(host, "."+hgWebLoginDomain) {
			continue
		}
		if ck.Value != "" && (ck.Expires.IsZero() || ck.Expires.After(now)) && cookies[ck.Name] == "" {
			cookies[ck.Name] = ck.Value
		}
	}
	fp := sha256.New()
	hasSession := false
	for _, name := range slices.Sorted(maps.Keys(cookies)) {
		if hg.IsSessionCookie(name) {
			fmt.Fprintf(fp, "%q=%q;", name, cookies[name])
			hasSession = true
		}
	}
	if !hasSession {
		return nil, [sha256.Size]byte{}
	}
	return cookies, [sha256.Size]byte(fp.Sum(nil))
}

func clearHongguoWebCookies() error {
	list, err := siteCookies(hgWebLoginDomain)
	if err != nil {
		return err
	}
	for _, ck := range list {
		if err := mygo.Cookies.Delete(ck); err != nil {
			return err
		}
	}
	return nil
}

// hgCloseAuthDialogs closes the login or account dialog; it reports whether
// one was open.
func (a *app) hgCloseAuthDialogs() bool {
	if a.hg == nil {
		return false
	}
	switch {
	case a.hg.auth.loginOpen:
		a.hgCloseLogin()
	case a.hg.auth.accountOpen:
		a.hg.auth.accountOpen = false
	default:
		return false
	}
	return true
}

func (a *app) hgModalOpen() bool {
	return a.mode == modeHongguo && a.hg != nil && (a.hg.auth.loginOpen || a.hg.auth.accountOpen)
}
