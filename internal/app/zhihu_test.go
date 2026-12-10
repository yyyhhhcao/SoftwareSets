package app

import (
	"testing"

	"github.com/dop251/goja"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestZhihuMenuShortcutAndSession(t *testing.T) {
	a := withRoots(&app{fourPlatformsOnly: true, pages: []*page{stub("推荐", 1)}})
	tt := newTester(a)
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key6)
	tt.Frame()
	if a.mode != modeZhihu || a.zhihu == nil {
		t.Fatal("Zhihu shortcut failed")
	}
	if !tt.HasText("知乎") {
		t.Fatal("Zhihu view missing")
	}
	if !supportedPlatform(modeZhihu) || parseAppMode(modeZhihu.String()) != modeZhihu {
		t.Fatal("mode persistence failed")
	}
	if modeLogo(modeZhihu) != zhihuLogo || zhihuLogo == nil {
		t.Fatal("official icon missing")
	}
	if opts := zhihuPageOptions(); opts.Session != mygo.DefaultSession() || opts.Session.IsEphemeral() {
		t.Fatal("session must persist")
	}
	a.zhihuClose()
	if a.zhihu != nil {
		t.Fatal("view state not released")
	}
}

func TestZhihuTabletScopeAndInstallation(t *testing.T) {
	for _, host := range []string{"zhuanlan.zhihu.com", "www.zhihu.com.evil.example", "www.xiaohongshu.com"} {
		vm := goja.New()
		_ = vm.Set("host", host)
		if _, err := vm.RunString(`var window={};window.top=window;var location={hostname:host};` + zhihuTabletScript); err != nil {
			t.Fatal(err)
		}
	}
	vm := goja.New()
	_, err := vm.RunString(`var window={};window.top=window;var location={hostname:'www.zhihu.com'};
 var styles=[], attrs={}, ready;
 var document={documentElement:{setAttribute:function(k,v){attrs[k]=v}},
 head:{appendChild:function(s){styles.push(s)}},createElement:function(){return {}},
 getElementById:function(id){return styles.find(s=>s.id===id)},
 addEventListener:function(event,fn){ready=fn}};` + zhihuTabletScript + `
 ready(); if(styles.length!==1)throw Error('duplicate stylesheet');
 if(!('data-myenjoy-zhihu' in attrs))throw Error('missing scope');
 if(!styles[0].textContent.includes('@media (max-width: 600px)'))throw Error('missing compact layout');`)
	if err != nil {
		t.Fatal(err)
	}
}
