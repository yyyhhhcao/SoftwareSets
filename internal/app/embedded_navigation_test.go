package app

import (
	"net/url"
	"testing"

	"github.com/dop251/goja"
	"github.com/egoist/mygo"
)

type navigationTestPage struct {
	current  string
	loaded   []string
	open     func(mygo.WindowOpenRequest) *mygo.WindowOptions
	navigate func(*mygo.NavigateEvent)
}

func (p *navigationTestPage) URL() string            { return p.current }
func (p *navigationTestPage) LoadURL(u string) error { p.loaded = append(p.loaded, u); return nil }
func (p *navigationTestPage) SetWindowOpenHandler(f func(mygo.WindowOpenRequest) *mygo.WindowOptions) {
	p.open = f
}
func (p *navigationTestPage) OnWillNavigate(f func(*mygo.NavigateEvent)) func() {
	p.navigate = f
	return func() {}
}

func TestEmbeddedNavigationStaysInPlatform(t *testing.T) {
	p := &navigationTestPage{current: "https://www.xiaohongshu.com/explore"}
	keepNavigationInPage(p)
	for _, address := range []string{
		"https://www.xiaohongshu.com/user/profile/123",
		"https://creator.xiaohongshu.com/publish/publish",
		"https://tieba.baidu.com/p/123", "https://passport.baidu.com/",
		"blob:https://www.xiaohongshu.com/image-preview", "/user/profile/456",
	} {
		before := len(p.loaded)
		if opts := p.open(mygo.WindowOpenRequest{URL: address, UserInitiated: true}); opts != nil {
			t.Fatal("popup created a separate window")
		}
		if len(p.loaded) != before+1 || p.loaded[before] != embeddedWebURL(p.current, address) {
			t.Fatalf("link did not load in current platform: %s", address)
		}
		e := &mygo.NavigateEvent{URL: address}
		p.navigate(e)
		if e.DefaultPrevented() {
			t.Fatalf("web navigation blocked: %s", address)
		}
	}
	for _, address := range []string{"xhsdiscover://user/123", "baidutieba://post/123", "file:///etc/passwd", "javascript:alert(1)", "https://user:pass@example.com/"} {
		before := len(p.loaded)
		if p.open(mygo.WindowOpenRequest{URL: address}) != nil || len(p.loaded) != before {
			t.Fatal("non-web popup was opened")
		}
		e := &mygo.NavigateEvent{URL: address}
		p.navigate(e)
		if !e.DefaultPrevented() {
			t.Fatalf("external protocol not prevented: %s", address)
		}
	}
}

func TestEmbeddedLinkFormAndAsyncPopup(t *testing.T) {
	vm := goja.New()
	// Supply only the browser URL primitive; execute the actual preload/event handlers.
	vm.Set("URL", func(call goja.ConstructorCall) *goja.Object {
		base, err := url.Parse(call.Argument(1).String())
		if err != nil {
			panic(vm.NewTypeError("invalid base"))
		}
		u, err := url.Parse(call.Argument(0).String())
		if err != nil {
			panic(vm.NewTypeError("invalid URL"))
		}
		u = base.ResolveReference(u)
		obj := call.This
		obj.Set("href", u.String())
		obj.Set("protocol", u.Scheme+":")
		path := u.Path
		if u.Opaque != "" {
			path = u.Opaque
		}
		obj.Set("pathname", path)
		username, password := "", ""
		if u.User != nil {
			username = u.User.Username()
			password, _ = u.User.Password()
		}
		obj.Set("username", username)
		obj.Set("password", password)
		return obj
	})
	_, err := vm.RunString(`
var events = {}, visits = [], submitted;
var location = {protocol:'https:', href:'https://www.xiaohongshu.com/explore',
  assign:function(u){visits.push(u)}, replace:function(u){visits.push(u)}};
var document = {baseURI:location.href};
var window = {addEventListener:function(name,fn){events[name]=fn},focus:function(){}};
window.top = window;
function HTMLFormElement() {}
HTMLFormElement.prototype.submit = function(){submitted={target:this.target,method:this.method,body:this.body}};
` + embeddedNavigationScript + `
function assert(value, message) { if (!value) throw new Error(message); }
var popup = window.open('https://creator.xiaohongshu.com/publish/publish', '_blank');
assert(visits[0] === 'https://creator.xiaohongshu.com/publish/publish', 'creator page not internal');
popup.focus();
var waiting = window.open('', '_blank');
assert(visits.length === 1, 'blank popup unloaded active page');
waiting.location.href = '/user/profile/123';
assert(visits[1] === 'https://www.xiaohongshu.com/user/profile/123', 'delayed URL lost');
var next = window.open('about:blank'); next.location = 'https://tieba.baidu.com/p/123';
assert(visits[2] === 'https://tieba.baidu.com/p/123', 'location setter lost');
next.close(); next.location.replace('/ignored');
assert(visits.length === 3, 'closed handle navigated');
assert(window.open('baidutieba://post/123') === null && visits.length === 3, 'opened external app');
var form = new HTMLFormElement();
form.action='https://creator.xiaohongshu.com/publish'; form.target='_blank'; form.method='POST'; form.body='draft=keep-me';
form.submit();
assert(submitted.target === '_self' && submitted.method === 'POST' && submitted.body === 'draft=keep-me', 'POST was replaced by GET');
var button = {formTarget:'_blank'}; form.target='_blank';
events.submit({target:form,submitter:button});
assert(form.target === '_self' && button.formTarget === '_self', 'submitter opens new tab');
var link={href:'https://www.xiaohongshu.com/user/profile/456',target:'_blank',hasAttribute:function(){return false}};
events.click({target:{nodeType:1,closest:function(selector){return selector.indexOf('a[href]') === 0 ? link : null}}});
assert(link.target === '_self', 'profile link opens new tab');
link.target='_blank'; link.hasAttribute=function(){return true};
events.click({target:{nodeType:1,closest:function(){return link}}});
assert(link.target === '_blank', 'download link was rewritten');
`)
	if err != nil {
		t.Fatal(err)
	}
}
