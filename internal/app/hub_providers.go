package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/yt"
)

// hubEnsure sets up src's mode without entering it, so the hub can search it
// and load its covers, as entering it the first time would.
func (a *app) hubEnsure(src hub.Source) {
	switch src {
	case hub.TikTok:
		a.ensureTikTokClient()
	case hub.Hongguo:
		a.ensureHG()
	case hub.Bili:
		a.ensureBili()
	case hub.YouTube:
		a.ensureYT()
	case hub.Renren:
		a.ensureRR()
	case hub.TVBox:
		a.ensureTV()
	case hub.Fanqie:
		a.ensureFQ()
	case hub.Live:
		a.ensureLive()
	}
}

// hubProviders are the modes that can answer right now: their client is up,
// and for a history, signed in. Search works signed out on every site.
func (a *app) hubProviders() []hub.Provider {
	var ps []hub.Provider
	if a.c != nil {
		ps = append(ps, dyHubProvider{a: a})
	}
	if a.tt != nil {
		ps = append(ps, ttHubProvider{a: a})
	}
	if a.hg != nil && a.hg.svc != nil {
		ps = append(ps, hgHubProvider{a: a, h: a.hg})
	}
	if a.bili != nil && a.bili.svc != nil {
		ps = append(ps, biliHubProvider{a: a, b: a.bili})
	}
	if a.yt != nil && a.yt.svc != nil {
		ps = append(ps, ytHubProvider{a: a, y: a.yt})
	}
	if a.rr != nil && a.rr.svc != nil {
		ps = append(ps, rrHubProvider{a: a, r: a.rr})
	}
	if a.tv != nil && a.tv.svc != nil {
		ps = append(ps, newTVHubProvider(a.tv))
	}
	if a.fq != nil && a.fq.svc != nil {
		ps = append(ps, fqHubProvider{svc: a.fq.svc})
	}
	if a.ml != nil && a.ml.service() != nil {
		ps = append(ps, liveHubProvider{a: a, l: a.ml})
	}
	return ps
}

// hubHistoryNow merges the local watch log with every server history ready,
// newest first. Local always wins on time; a server copy adds metadata.
func (a *app) hubHistoryNow(ctx context.Context) []hub.Item {
	var local []hub.Item
	if a.hub != nil {
		local = a.hub.Recent(0)
	}
	server, _ := hub.RecentAll(ctx, a.hubProviders())
	return a.hub.Visible(hub.Merge(local, server))
}

// dyHubProvider is MyDouyin's (and, swapped in, MyTikTok's) way into the hub.
type dyHubProvider struct{ a *app }

func (p dyHubProvider) Source() hub.Source { return hub.Douyin }

func (p dyHubProvider) Recent(context.Context) ([]hub.Item, error) {
	c := p.a.c
	if c == nil || !p.a.signedIn {
		return nil, nil
	}
	vs, err := c.History()()
	if err != nil {
		return nil, err
	}
	// 观看历史 carries no watch time: its items stay undated, so they fill in
	// metadata and follow the timed ones rather than pass for just watched.
	return dyHubItems(vs, hub.Douyin), nil
}

func (p dyHubProvider) Search(_ context.Context, q string) ([]hub.Item, error) {
	c := p.a.c
	if c == nil {
		return nil, nil
	}
	vs, err := c.SearchGeneralElseVideos(q)()
	if err != nil {
		return nil, err
	}
	return dyHubItems(vs, hub.Douyin), nil
}

func dyHubItems(vs []dy.Video, src hub.Source) []hub.Item {
	out := make([]hub.Item, 0, len(vs))
	for _, v := range vs {
		if v.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:   src,
			ID:       v.ID,
			Title:    v.Desc,
			Author:   v.Author,
			UID:      v.AuthorUID,
			Cover:    v.Cover,
			Live:     v.Live != nil,
			Duration: v.Duration,
		})
	}
	return out
}

// ttHubProvider serves MyTikTok's search; TikTok has no history API, so its
// timeline comes from the local log alone.
type ttHubProvider struct{ a *app }

func (p ttHubProvider) Source() hub.Source { return hub.TikTok }

func (p ttHubProvider) Recent(context.Context) ([]hub.Item, error) { return nil, nil }

func (p ttHubProvider) Search(_ context.Context, q string) ([]hub.Item, error) {
	if p.a.tt == nil {
		return nil, nil
	}
	vs, err := p.a.tt.Search(q)()
	if err != nil {
		return nil, err
	}
	return dyHubItems(vs, hub.TikTok), nil
}

// hgHubProvider serves MyHongguo. Its history is local already, so Recent
// just reads the same store the 追剧 tab does.
type hgHubProvider struct {
	a *app
	h *hgApp
}

func (p hgHubProvider) Source() hub.Source { return hub.Hongguo }

func (p hgHubProvider) Recent(context.Context) ([]hub.Item, error) {
	if p.h.hist == nil {
		return nil, nil
	}
	entries := p.h.hist.Recent()
	out := make([]hub.Item, 0, len(entries))
	for _, e := range entries {
		out = append(out, hgHubItem(e))
	}
	return out, nil
}

func hgHubItem(e hg.WatchEntry) hub.Item {
	return hub.Item{
		Source:    hub.Hongguo,
		ID:        e.SeriesID,
		Episode:   e.EpisodeIndex,
		Title:     e.Title,
		Author:    "",
		Cover:     e.CoverURL,
		Duration:  e.Duration,
		Progress:  e.Position,
		WatchedAt: e.UpdatedAt,
	}
}

func (p hgHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	page, err := p.h.svc.Search(ctx, q, "", hg.SearchAll)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, s := range page.Items {
		if s.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source: hub.Hongguo,
			ID:     s.ID,
			Title:  s.Title,
			Author: strings.Join(s.Actors, " "),
			Cover:  s.CoverURL,
		})
	}
	return out, nil
}

// biliHubProvider serves MyBili: its search, and its history when signed in.
// A Bangumi episode goes on the timeline as its season, with the episode in
// Ref, so the card reopens it in the Bangumi player.
type biliHubProvider struct {
	a *app
	b *biliApp
}

func (p biliHubProvider) Source() hub.Source { return hub.Bili }

func (p biliHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if !p.b.signedIn {
		return nil, nil
	}
	page, err := p.b.svc.History(ctx, bili.HistoryCursor{})
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, it := range page.Items {
		pos := it.Progress
		if pos < 0 { // finished
			pos = it.Video.Duration
		}
		item := hub.Item{
			Source:    hub.Bili,
			ID:        it.Video.BVID,
			Title:     it.Video.Title,
			Author:    it.Video.Owner.Name,
			Cover:     it.Video.Cover,
			Duration:  it.Video.Duration,
			Progress:  pos,
			WatchedAt: it.ViewAt,
			Ref:       it.Video.CID, // the part, as biliReportProgress records it
		}
		if it.Business == "pgc" {
			if it.SeasonID <= 0 {
				continue
			}
			item.ID, item.Ref, item.Author = biliSeasonID(it.SeasonID), it.EPID, ""
		}
		if item.ID == "" {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

// biliSeasonID is a Bangumi season's id on the timeline, one entry for the
// whole season as for a drama: "ss" and the number, as the player names it.
func biliSeasonID(season int64) string { return "ss" + strconv.FormatInt(season, 10) }

// biliSeasonOf reads a season back from biliSeasonID, 0 for a plain video.
func biliSeasonOf(id string) int64 {
	if !strings.HasPrefix(id, "ss") {
		return 0
	}
	n, _ := strconv.ParseInt(id[2:], 10, 64)
	return n
}

func (p biliHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	vs, _, err := p.b.svc.Search(ctx, q, 1)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(vs))
	for _, v := range vs {
		if v.BVID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:   hub.Bili,
			ID:       v.BVID,
			Title:    v.Title,
			Author:   v.Owner.Name,
			Cover:    v.Cover,
			Duration: v.Duration,
		})
	}
	return out, nil
}

// ytHubProvider serves MyYouTube: its search, and its library history when
// signed in. YouTube's feed carries no watch time, so its items stay undated
// and keep the feed's order after the timed ones.
type ytHubProvider struct {
	a *app
	y *ytApp
}

func (p ytHubProvider) Source() hub.Source { return hub.YouTube }

func (p ytHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if !p.y.signedIn {
		return nil, nil
	}
	page, err := p.y.svc.LibraryFeed(ctx, yt.BrowseHistory, "")
	if err != nil {
		return nil, err
	}
	return ytHubItems(page.Items), nil
}

func ytHubItems(vs []yt.Video) []hub.Item {
	out := make([]hub.Item, 0, len(vs))
	for _, v := range vs {
		if v.ID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:   hub.YouTube,
			ID:       v.ID,
			Title:    v.Title,
			Author:   v.Author,
			Cover:    v.Cover,
			Live:     v.IsLive,
			Duration: time.Duration(v.DurationSec) * time.Second,
		})
	}
	return out
}

func (p ytHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	page, err := p.y.svc.Search(ctx, q, "")
	if err != nil {
		return nil, err
	}
	return ytHubItems(page.Items), nil
}

// rrHubProvider serves MyRenren: its search, and its server watch history when
// signed in.
type rrHubProvider struct {
	a *app
	r *rrApp
}

func (p rrHubProvider) Source() hub.Source { return hub.Renren }

func (p rrHubProvider) Recent(ctx context.Context) ([]hub.Item, error) {
	if !p.r.signedIn {
		return nil, nil
	}
	page, err := p.r.svc.History(ctx, 1, 50)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, it := range page.Items {
		if it.DramaID == "" {
			continue
		}
		ref, _ := strconv.ParseInt(strings.TrimSpace(it.EpisodeSID), 10, 64)
		out = append(out, hub.Item{
			Source:    hub.Renren,
			ID:        it.DramaID,
			Episode:   it.EpisodeNo,
			Ref:       ref,
			Title:     it.Title,
			Cover:     it.CoverURL,
			Duration:  it.Duration,
			Progress:  it.Position,
			WatchedAt: it.UpdatedAt,
		})
	}
	return out, nil
}

func (p rrHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	page, err := p.r.svc.Search(ctx, q, "", 12)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, d := range page.Items {
		if d.ID == "" {
			continue
		}
		meta := strings.TrimSpace(strings.Join(rrNonEmpty(d.Area, d.Year, d.DramaTypeLabel()), " · "))
		out = append(out, hub.Item{
			Source: hub.Renren,
			ID:     d.ID,
			Title:  d.Title,
			Author: meta,
			Cover:  d.CoverURL,
		})
	}
	return out, nil
}

func rrNonEmpty(vals ...string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// fqHubProvider serves MyFanqie's built-in novel search. Reading history is
// recorded into hub.Log directly via fqRecordHubProgress when enabled, so
// Recent avoids extra work or network requests.
type fqHubProvider struct {
	svc *fq.Service
}

func (p fqHubProvider) Source() hub.Source { return hub.Fanqie }

func (p fqHubProvider) Recent(context.Context) ([]hub.Item, error) { return nil, nil }

func (p fqHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	if p.svc == nil {
		return nil, nil
	}
	res, err := p.svc.Search(ctx, q, 0, hubSearchPerSource)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	out := make([]hub.Item, 0, len(res.Items))
	for _, b := range res.Items {
		id := fqHubEncodeID(b.SourceID, b.BookID)
		if id == "" {
			continue
		}
		out = append(out, hub.Item{
			Source: hub.Fanqie,
			ID:     id,
			Title:  b.Title,
			Author: b.Author,
			Cover:  b.CoverURL,
		})
	}
	return out, nil
}

// liveHubProvider integrates MyLive (hub.Live) with cross-mode history and search:
// Recent returns watch log entries for hub.Live, while Search resolves direct live
// links/commands via livehub.ResolveInput and matches subscribed channels.
type liveHubProvider struct {
	a *app
	l *liveApp
}

func (p liveHubProvider) Source() hub.Source { return hub.Live }

func (p liveHubProvider) Recent(context.Context) ([]hub.Item, error) {
	if p.a == nil || p.a.hub == nil {
		return nil, nil
	}
	var out []hub.Item
	for _, it := range p.a.hub.Recent(0) {
		if it.Source == hub.Live {
			out = append(out, it)
		}
	}
	return out, nil
}

func (p liveHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	q = strings.TrimSpace(q)
	svc := p.l.service()
	if q == "" || p.l == nil || svc == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []hub.Item

	if resolved, err := svc.ResolveInput(ctx, q, ""); err == nil && resolved.OK && livepkg.IsLivePlatform(resolved.Platform) && resolved.RoomID != "" {
		id := liveEncodeHubID(resolved.Platform, resolved.RoomID)
		title := firstNonEmptyStr(resolved.SuggestedName, livePlatformLabel(resolved.Platform)+" "+resolved.RoomID)
		author := resolved.SuggestedName
		var cover string
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if st, serr := svc.CheckStatus(sctx, resolved.Platform, resolved.RoomID); serr == nil {
			title = firstNonEmptyStr(st.Title, st.Anchor, title)
			author = firstNonEmptyStr(st.Anchor, author)
			cover = st.Cover
		}
		cancel()
		seen[strings.ToLower(id)] = true
		out = append(out, hub.Item{
			Source: hub.Live,
			ID:     id,
			Title:  title,
			Author: firstNonEmptyStr(author, livePlatformLabel(resolved.Platform)),
			Cover:  cover,
			Live:   true,
		})
	}

	if p.l.follows != nil {
		ql := strings.ToLower(q)
		for _, ch := range p.l.follows.List() {
			if !livepkg.IsLivePlatform(ch.Platform) {
				continue
			}
			id := liveEncodeHubID(ch.Platform, ch.RoomID)
			if id == "" || seen[strings.ToLower(id)] {
				continue
			}
			st, _ := p.l.roomStatus(ch)
			match := strings.Contains(strings.ToLower(ch.Name), ql) ||
				strings.Contains(strings.ToLower(ch.RoomID), ql) ||
				strings.Contains(strings.ToLower(ch.Group), ql) ||
				strings.Contains(strings.ToLower(livePlatformLabel(ch.Platform)), ql) ||
				strings.Contains(strings.ToLower(st.Title), ql) ||
				strings.Contains(strings.ToLower(st.Anchor), ql)
			if !match {
				continue
			}
			seen[strings.ToLower(id)] = true
			out = append(out, hub.Item{
				Source: hub.Live,
				ID:     id,
				Title:  firstNonEmptyStr(st.Title, ch.Name),
				Author: ch.Name,
				Cover:  st.Cover,
				Live:   true,
			})
		}
	}
	return out, nil
}
