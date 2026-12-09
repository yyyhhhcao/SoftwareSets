package app

import (
	"testing"
	"testing/fstest"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestWebPlatformConfigValidation(t *testing.T) {
	for _, raw := range []string{
		`{"url":"javascript:alert(1)"}`, `{"url":"file:///tmp/test.html"}`,
		`{"url":"https://"}`, `{"url":"https://user:pass@example.test"}`,
		`{"icon":"../logo.png"}`, `{"icon":"https://example.test/icon.png"}`,
		`{"url":"","urll":"typo"}`, `{} {}`,
	} {
		if _, err := parseWebPlatformConfig([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid config %s", raw)
		}
	}
	cfg, err := parseWebPlatformConfig([]byte(`{"name":" Demo ","url":" https://example.test/path?q=1 ","icon":"site.png"}`))
	if err != nil || cfg.Name != "Demo" || cfg.URL != "https://example.test/path?q=1" || cfg.Icon != "site.png" {
		t.Fatalf("config=%+v error=%v", cfg, err)
	}
	cfg, err = parseWebPlatformConfig([]byte(`{"url":""}`))
	if err != nil || cfg.URL != "" || cfg.Name != "网页平台" {
		t.Fatalf("blank template: %+v %v", cfg, err)
	}
}

func TestWebPlatformEmbeddedIconAndErrors(t *testing.T) {
	files := fstest.MapFS{
		"webplatform/config.json": {Data: []byte(`{"name":"Demo","icon":"site.png"}`)},
		"webplatform/site.png":    {Data: logoPNG},
	}
	def := loadWebPlatform(files)
	if def.err != nil || def.logo == nil || def.config.Name != "Demo" {
		t.Fatalf("definition=%+v", def)
	}
	delete(files, "webplatform/site.png")
	if got := loadWebPlatform(files); got.err == nil || got.logo == nil {
		t.Fatal("missing icon should show a diagnostic and retain fallback icon")
	}
	files["webplatform/site.png"] = &fstest.MapFile{Data: []byte("not a PNG")}
	if got := loadWebPlatform(files); got.err == nil {
		t.Fatal("corrupt icon accepted")
	}
	if mygo.DefaultSession().IsEphemeral() {
		t.Fatal("template must use persistent website data")
	}
}

func TestWebPlatformBlankTemplateAndShortcut(t *testing.T) {
	if customPlatform.err != nil {
		t.Fatal(customPlatform.err)
	}
	if customPlatform.config.URL != "" {
		t.Skip("template has been configured")
	}
	a := withRoots(&app{fourPlatformsOnly: true, pages: []*page{stub("推荐", 1)}})
	tt := newTester(a)
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key5)
	tt.Frame()
	if a.mode != modeCustomWeb || a.customWeb == nil || a.customWeb.view != nil {
		t.Fatal("blank template should open without creating a network page")
	}
	if !tt.HasText("网页平台配置") || !tt.HasText("internal/app/webplatform/config.json") {
		t.Fatalf("missing setup instructions: %v", tt.Texts())
	}
	if parseAppMode(modeCustomWeb.String()) != modeCustomWeb || !supportedPlatform(modeCustomWeb) {
		t.Fatal("template cannot be restored from settings")
	}
	a.customWebClose()
	if a.customWeb != nil {
		t.Fatal("page not released")
	}
}
