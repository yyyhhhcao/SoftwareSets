package app

import (
	"context"
	"strings"

	"douyin/internal/dy"
	"douyin/internal/media"
)

var videoHeaders = map[string]string{
	"Referer":    "https://www.douyin.com/",
	"User-Agent": "Mozilla/5.0",
}

var liveHeaders = map[string]string{
	"Referer":    "https://live.douyin.com/",
	"User-Agent": "Mozilla/5.0",
}

type nextVideo struct {
	slot  *slot
	url   string
	asset *media.WarmVideo
}

func (n *nextVideo) close() {
	if n.asset != nil {
		n.asset.Close()
	}
	*n = nextVideo{}
}

func (a *app) preloadNextVideo(p *page) {
	if a.paused || !p.plays() || !a.hasAutoNext(p) {
		a.preload.close()
		return
	}
	current, next := p.list[p.idx], p.list[p.idx+a.autoStep(p)]
	if current.v.Live != nil || !current.opened() || current.vp != nil && current.vp.Err() != nil || next.v.Live != nil || next.opened() {
		a.preload.close()
		return
	}
	if ps := next.photos(); len(ps) > 0 { // a 图文 post has no stream: its first picture
		a.preload.close()
		a.photo(ps[0])
		return
	}
	if a.win == nil { // no player to warm a stream for
		a.preload.close()
		return
	}
	url := videoQuality(next.v, a.quality).URL
	if a.preload.slot == next && a.preload.url == url {
		return
	}
	a.preload.close()
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		a.preload = nextVideo{slot: next, url: url, asset: media.PreloadStream(context.Background(), url, a.vodOptions(next.v))}
	}
}

// vodOptions is videoOptions with the loudness v was measured at and 音量均衡.
func (a *app) vodOptions(v dy.Video) media.StreamOptions {
	opts := a.videoOptions(v)
	opts.SplitMP4Audio = a.mode == modeDouyin && v.Live == nil && !v.IsAlbum()
	opts.Loudness, opts.LoudnessNorm = v.Loudness, loudnessNormNow.Load()
	return opts
}
