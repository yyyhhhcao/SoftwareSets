package app

import (
	"math"
	"strings"
	"testing"

	"github.com/dop251/goja"
)

func TestXHSTabletMasonry(t *testing.T) {
	vm := goja.New()
	// Expose the production placement function before any DOM integration runs.
	script := strings.Replace(xhsTabletScript, "const css =", "globalThis.placeCards = masonry; return; const css =", 1)
	_, err := vm.RunString(`var window = {}; window.top = window;
var location = {hostname: 'www.xiaohongshu.com'};
var document = {getElementById: function() { return null; }};` + script)
	if err != nil {
		t.Fatal(err)
	}
	place, ok := goja.AssertFunction(vm.Get("placeCards"))
	if !ok {
		t.Fatal("tablet script did not initialize")
	}
	for _, width := range []float64{320, 700, 800, 1100, 1200} {
		heights := []float64{280, 180, 360, 210, 400, 300, 240, 190, 350}
		value, err := place(goja.Undefined(), vm.ToValue(width), vm.ToValue(heights))
		if err != nil {
			t.Fatal(err)
		}
		var layout struct {
			CardWidth float64 `json:"cardWidth"`
			Height    float64 `json:"height"`
			Positions []struct {
				X float64 `json:"x"`
				Y float64 `json:"y"`
			} `json:"positions"`
		}
		// Goja uses field names unless a mapper is configured.
		vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
		if err := vm.ExportTo(value, &layout); err != nil {
			t.Fatal(err)
		}
		if len(layout.Positions) != len(heights) || layout.CardWidth <= 0 {
			t.Fatalf("invalid layout at width %v: %+v", width, layout)
		}
		bottom := float64(0)
		for i, p := range layout.Positions {
			if p.X < 0 || p.Y < 0 || p.X+layout.CardWidth > width+.01 {
				t.Fatalf("card %d outside viewport at width %v: %+v", i, width, p)
			}
			bottom = math.Max(bottom, p.Y+heights[i])
			for j := 0; j < i; j++ {
				q := layout.Positions[j]
				if math.Abs(p.X-q.X) < layout.CardWidth-.01 && p.Y < q.Y+heights[j] && q.Y < p.Y+heights[i] {
					t.Fatalf("cards %d and %d overlap at width %v", i, j, width)
				}
			}
		}
		if math.Abs(bottom-layout.Height) > .01 {
			t.Fatalf("feed height clips cards at width %v", width)
		}
	}
}

func TestXHSTabletDoesNotTouchOtherOrigins(t *testing.T) {
	vm := goja.New()
	// No document exists here: the script must exit before touching another site.
	if _, err := vm.RunString(`var window = {}; window.top = window;
var location = {hostname: 'passport.xiaohongshu.com'};` + xhsTabletScript); err != nil {
		t.Fatal(err)
	}
}
