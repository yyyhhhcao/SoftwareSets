package app

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestVideoRotationControls(t *testing.T) {
	p := stub("推荐", 3)
	for i, s := range p.list {
		s.v.ID = string(rune('1' + i))
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	wantAngle := func(degrees int) {
		t.Helper()
		tt.Frame()
		if got := a.videoRotation.turns * 90; got != degrees {
			t.Fatalf("rotation = %d°, want %d°", got, degrees)
		}
	}
	wantAngle(0)
	if err := tt.Click("旋转画面"); err != nil {
		t.Fatal(err)
	}
	wantAngle(90)
	tt.Key(0, ui.KeyR)
	wantAngle(180)
	tt.KeyRepeat(0, ui.KeyR)
	wantAngle(180)
	tt.Key(0, ui.KeyR)
	wantAngle(270)
	tt.Key(0, ui.KeyR)
	wantAngle(0)
	tt.Key(0, ui.KeyR)
	tt.Key(ui.Shift, ui.KeyR)
	wantAngle(0)
	tt.Key(0, ui.KeyR)
	wantAngle(90)
	tt.Key(0, ui.KeyDown)
	wantAngle(0)
	if p.idx != 1 {
		t.Fatal("Down did not advance to the next video")
	}
	tt.Key(0, ui.KeyR)
	wantAngle(90)
	tt.Key(0, ui.KeyY)
	wantAngle(90)
	if !a.theater {
		t.Fatal("theater shortcut did not open theater")
	}
	if err := tt.RightClick("旋转画面"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("保持角度"); err != nil {
		t.Fatal(err)
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyDown)
	wantAngle(90)
	if p.idx != 2 {
		t.Fatal("Down did not advance with 保持角度 enabled")
	}
	a.settingsOpen = true
	tt.Frame()
	tt.Key(0, ui.KeyR)
	wantAngle(90)
}

func TestRotationKeepsCustomShortcuts(t *testing.T) {
	bindings := resolveKeys(map[string]string{"notInterested": "R", "fullscreen": "Shift+R"})
	if bindings[actNotInterested].name != "R" || bindings[actFullscreen].name != "Shift + R" ||
		len(bindings[actRotateVideo].combos) != 0 || len(bindings[actResetRotation].combos) != 0 {
		t.Fatalf("existing shortcuts conflict with rotation defaults: %v", bindings)
	}
}

type quadrantVideo struct{ frame *image.RGBA }

func (v quadrantVideo) Next() (ui.VideoFrame, error) { return ui.VideoFrame{Image: v.frame}, nil }
func (quadrantVideo) Rewind() error                  { return nil }

func TestVideoRotationPaintsClockwiseAndFits(t *testing.T) {
	colors := [4]color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}, {B: 255, A: 255}, {R: 255, G: 255, A: 255}}
	frame := image.NewRGBA(image.Rect(0, 0, 40, 80))
	for y := range 80 {
		for x := range 40 {
			frame.SetRGBA(x, y, colors[(y/40)*2+x/20])
		}
	}
	vp, err := ui.NewVideoPlayer(quadrantVideo{frame})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()
	turns := 0
	tt := ui.NewTester(func(c *ui.Context) {
		rotatedVideo(c, vp, turns, ui.Contain).Fill().Fit(ui.Contain)
	}, 320, 180)
	for _, order := range [][4]int{{0, 1, 2, 3}, {2, 0, 3, 1}, {3, 2, 1, 0}, {1, 3, 0, 2}} {
		tt.Frame()
		tt.Frame()
		img := tt.Image()
		for i, pt := range [4]image.Point{{130, 60}, {190, 60}, {130, 120}, {190, 120}} {
			if got := img.RGBAAt(pt.X, pt.Y); got != colors[order[i]] {
				t.Fatalf("%d° at %v = %v, want %v", turns*90, pt, got, colors[order[i]])
			}
		}
		left := img.RGBAAt(20, 70)
		if turns%2 == 1 && left != colors[order[0]] || turns%2 == 0 && left == colors[order[0]] {
			t.Fatalf("%d°: left edge has %v, quadrant has %v", turns*90, left, colors[order[0]])
		}
		turns++
	}
	turns = 1
	tt.SetSize(160, 280)
	tt.Frame()
	tt.Frame()
	if got := tt.Image().RGBAAt(25, 120); got != colors[2] {
		t.Fatalf("after resize: top-left quadrant = %v, want %v", got, colors[2])
	}
}
