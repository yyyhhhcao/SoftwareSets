package app

import (
	"math"
	"runtime"
	"strings"
	"testing"

	"github.com/dop251/goja"
	"github.com/egoist/mygo"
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
	for _, host := range []string{"passport.xiaohongshu.com", "creator.xiaohongshu.com"} {
		vm := goja.New()
		// Creator and login retain their official layout, without accessing the DOM.
		_ = vm.Set("host", host)
		if _, err := vm.RunString(`var window = {}; window.top = window;
var location = {hostname: host};` + xhsTabletScript); err != nil {
			t.Fatal(err)
		}
	}
}

func TestXHSCreatorBrowserIdentity(t *testing.T) {
	opts := xhsPageOptions()
	if opts.UserAgent != "" {
		t.Fatal("must preserve the real engine UA")
	}
	if opts.Session != mygo.DefaultSession() {
		t.Fatal("must preserve existing login session")
	}
	if runtime.GOOS != "darwin" {
		if opts.UserAgentSuffix != "" {
			t.Fatal("must not append Safari on Windows/Linux")
		}
		return
	}
	// The official creator page recognizes Safari through Version/x.y + Safari.
	// A bare WKWebView UA lacks these tokens and fails that branch.
	vm := goja.New()
	_ = vm.Set("suffix", opts.UserAgentSuffix)
	value, err := vm.RunString(`const base = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)';
 function recognized(ua) { return ua.includes('Safari') && /Version\/(\d+)\.(\d+)/.test(ua); }
 !recognized(base) && recognized(base + ' ' + suffix);`)
	if err != nil || !value.ToBoolean() {
		t.Fatalf("Safari identity not recognized: %v", err)
	}
	if !strings.Contains(opts.PreloadScript, embeddedNavigationScript) {
		t.Fatal("in-app navigation lost")
	}
}
