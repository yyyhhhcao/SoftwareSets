package app

import (
	"context"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"testing"
	"time"
)

func TestDMWatcherOnlyNotifiesNewIncomingMessages(t *testing.T) {
	now := time.Unix(1000, 0)
	w := dmWatcher{since: now}
	chats := []dy.Chat{{ID: "friend", Msgs: []dy.Message{{Text: "history", Time: now.Add(-time.Minute)}}}}
	if n := w.incoming(chats); n != 0 {
		t.Fatal("history notified", n)
	}
	chats[0].Msgs = append(chats[0].Msgs, dy.Message{Text: "new", Time: now.Add(time.Second)}, dy.Message{Mine: true, Time: now.Add(2 * time.Second)}, dy.Message{Tip: true, Time: now.Add(3 * time.Second)})
	if n := w.incoming(chats); n != 1 {
		t.Fatal("incoming count", n)
	}
	if n := w.incoming(chats); n != 0 {
		t.Fatal("duplicate notification", n)
	}
	chats = append(chats, dy.Chat{ID: "new friend", Msgs: []dy.Message{{Time: now.Add(4 * time.Second)}}})
	if n := w.incoming(chats); n != 1 {
		t.Fatal("new conversation", n)
	}
}

func TestFourPlatformHongguoStartsDiscoverAndRemembersLayout(t *testing.T) {
	svc := &stubHGService{discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) { return hg.Page[hg.Series]{}, nil }}
	a, tt := newHGTestApp(t, svc)
	a.fourPlatformsOnly = true
	a.switchMode(modeHongguo)
	tt.Frame()
	if a.hg.root != hgRootDiscover {
		t.Fatal("not discover", a.hg.root)
	}
	for _, label := range []string{"标准视图", "紧凑视图", "大卡视图"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if err := tt.Click("紧凑视图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	flushTestSettings(t, a)
	restored := &app{}
	restored.loadSettings(a.settingsFile)
	if restored.hgGridDensity != "compact" {
		t.Fatal("layout not restored", restored.hgGridDensity)
	}
}

func TestXHSZoomDensities(t *testing.T) {
	if !(xhsZoom("") > xhsZoom("medium") && xhsZoom("medium") > xhsZoom("compact")) {
		t.Fatal("density should reduce page zoom")
	}
}
