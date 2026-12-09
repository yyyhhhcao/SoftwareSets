package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

type rotationTarget struct {
	item any
	part int
}

type videoRotation struct {
	target rotationTarget
	player videoPlayer
	turns  int
	keep   bool
}

func (r *videoRotation) show(target rotationTarget, player videoPlayer) {
	if target != r.target && !r.keep {
		r.turns = 0
	}
	r.target, r.player = target, player
}

func (r *videoRotation) rotate(reset bool) {
	if r.player == nil {
		return
	}
	if reset {
		r.turns = 0
		return
	}
	r.turns = (r.turns + 1) % 4
}

func (r *videoRotation) angle(p videoPlayer) int {
	if p != nil && p == r.player {
		return r.turns
	}
	return 0
}

func (a *app) rotationVideo() (rotationTarget, videoPlayer) {
	switch {
	case a.hgPlaying() && a.hg.player != nil:
		p := a.hg.player
		return rotationTarget{p, p.epIdx}, p.pl.vp
	case a.biliPlaying() && a.bili.player != nil:
		p := a.bili.player
		vp := p.pl.vp
		if a.pipOn { // 小窗 plays it: no button over 小窗播放中 (#297)
			vp = nil
		}
		if p.pgc != nil {
			return rotationTarget{p, p.pgcEpIdx}, vp
		}
		return rotationTarget{p, p.partIdx}, vp
	case a.biliLivePlaying() && a.bili.live != nil:
		p := a.bili.live
		if a.pipOn {
			return rotationTarget{p, 0}, nil
		}
		return rotationTarget{p, 0}, p.pl.vp
	case a.ytPlaying() && a.yt.player != nil:
		p := a.yt.player
		return rotationTarget{p, 0}, p.pl.vp
	case a.rrPlaying() && a.rr.player != nil:
		p := a.rr.player
		return rotationTarget{p, p.epIdx}, p.pl.vp
	case (a.tvPlaying() || a.tvLivePlaying()) && a.tv.player != nil:
		p := a.tv.player
		return rotationTarget{p, p.epIdx}, p.pl.vp
	}
	if s := a.shownVideo(); s != nil && !s.v.IsAlbum() {
		if a.listen || a.pipOn {
			return rotationTarget{s, 0}, nil
		}
		return rotationTarget{s, 0}, s.vp
	}
	return rotationTarget{}, nil
}

func rotatedVideoSize[T int | float32](w, h T, turns int) (T, T) {
	if turns%2 != 0 {
		return h, w
	}
	return w, h
}

func rotatedVideo(c *ui.Context, player videoPlayer, turns int, fit ui.Fit) ui.Element {
	if turns == 0 {
		return video(c, player)
	}
	if turns == 2 {
		return video(c, player).Rotate(180)
	}
	stage := ui.Box(c.Key("rotated-video")).Clip()
	last := stage.LayoutBounds()
	stage.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W != last.W || r.H != last.H {
			p.After(0)
		}
	})
	stage.Children(func() {
		w, h := rotatedVideoSize(last.W, last.H, turns)
		video(c, player).Absolute().Left((last.W-w)/2).Top((last.H-h)/2).Size(w, h).Fit(fit).Rotate(float32(turns * 90))
	})
	return stage
}

const (
	rotationVODBottom  float32 = 64
	rotationLiveBottom float32 = 50
	rotationButtonSize float32 = 32
)

func (a *app) rotationButtonRight() float32 {
	return onOff(a.isShortVideo(), float32(60), 12)
}

func (a *app) overVideoRotation(x, y float32, stage ui.Rect, bottom float32) bool {
	dx, dy := stage.W-x-a.rotationButtonRight(), stage.H-y-bottom
	return a.videoRotation.player != nil && dx >= 0 && dx <= rotationButtonSize && dy >= 0 && dy <= rotationButtonSize
}

var iconRotateVideo = strokeIcon(`<rect x="4" y="8" width="12" height="12" rx="2"/><path d="M10 4h5a5 5 0 0 1 5 5v3m-3-3 3 3 3-3"/>`)

func (a *app) rotateVideoButton(c *ui.Context, bottom float32) {
	r := &a.videoRotation
	if r.player == nil {
		return
	}
	tip := fmt.Sprintf("旋转画面 · %d°（右键设置保持角度）", r.turns*90)
	b := iconButton(c.Key("rotate-video"), iconRotateVideo, rotationButtonSize-16, onOff(r.turns != 0, vid.accent, white), "旋转画面").
		Absolute().Right(a.rotationButtonRight()).Bottom(bottom).Tooltip(tl(tip))
	b.Background(ui.RGBA(0, 0, 0, onOff(b.Hovered(), float32(0.68), 0.44)))
	if b.Clicked() {
		r.rotate(false)
	}
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item(tl("保持角度")).Checked(r.keep).Chosen() {
			r.keep = !r.keep
		}
	})
}
