package app

import (
	"github.com/egoist/mygo"
	"testing"
)

func TestCreatorSharesOnlySelectedAccountSession(t *testing.T) {
	session := new(mygo.Session)
	opts := creatorPageOptions(session)
	if opts.Session != session {
		t.Fatal("creator must use the selected account's session")
	}
	if creatorPageOptions(nil).Session != nil {
		t.Fatal("default account must keep default session")
	}
	if opts.PreloadScript != embeddedNavigationScript {
		t.Fatal("creator links must remain inside the app")
	}
}

func TestCreatorEntryGuardsAndReturn(t *testing.T) {
	a := &app{mode: modeBili, paused: true}
	a.openDouyinCreator()
	if a.dyCreator.open {
		t.Fatal("entry available outside Douyin")
	}
	a.mode, a.acctBusy = modeDouyin, true
	a.openDouyinCreator()
	if a.dyCreator.open {
		t.Fatal("entry allowed during account change")
	}
	a.acctBusy = false
	a.openDouyinCreator()
	if !a.dyCreator.open {
		t.Fatal("entry failed")
	}
	a.escape()
	if a.dyCreator.open {
		t.Fatal("Escape should return to browsing")
	}
	a.openDouyinCreator()
	a.resetAccount()
	if a.dyCreator.open || a.dyCreator.view != nil {
		t.Fatal("old account creator survived account reset")
	}
}

func TestCreatorToolbarAndReturnUI(t *testing.T) {
	a := withRoots(&app{mode: modeDouyin, paused: true, pages: []*page{stub("推荐", 1)}})
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("投稿"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.dyCreator.open || !tt.HasText("抖音投稿 · 官方创作者中心") {
		t.Fatal("creator page not shown")
	}
	if err := tt.Click("返回浏览"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dyCreator.open {
		t.Fatal("return failed")
	}
}
