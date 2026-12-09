package app

import (
	"image"
	"os"
	"testing"
)

// #230: an animated WebP's frames draw over what the ones before left: the
// fixture's second frame, a green square in the middle, keeps the red
// around it, lossless or lossy; a still picture has no frames to play.
func TestWebPFramesDrawOverTheLast(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"comment-anim.webp", "comment-anim-lossy.webp"} {
		data, err := os.ReadFile("../../testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		d, _ := motionDecoder(data)
		if d == nil {
			t.Fatalf("%s: no frames to play", f)
		}
		want := []struct{ corner, middle [3]bool }{ // which of red, green, blue is up
			{[3]bool{true, false, false}, [3]bool{true, false, false}},
			{[3]bool{true, false, false}, [3]bool{false, true, false}},
			{[3]bool{false, false, true}, [3]bool{false, false, true}},
		}
		up := func(img image.Image, x, y int) [3]bool {
			r, g, b, _ := img.At(x, y).RGBA()
			return [3]bool{r > 0xb000, g > 0xb000, b > 0xb000}
		}
		for i, w := range want {
			fr, err := d.Next()
			if err != nil {
				t.Fatalf("%s frame %d: %v", f, i, err)
			}
			if c, m := up(fr.Image, 1, 1), up(fr.Image, 16, 16); c != w.corner || m != w.middle {
				t.Errorf("%s frame %d: corner %v middle %v, want %v %v", f, i, c, m, w.corner, w.middle)
			}
		}
	}
	animated, _ := os.ReadFile("../../testdata/comment-anim.webp")
	if d, _ := motionDecoder(webPPreview(animated)); d != nil {
		t.Error("a still WebP plays")
	}
}
