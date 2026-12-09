package app

import (
	"testing"

	"github.com/dop251/goja"
)

func TestTiebaTabletPreloadScope(t *testing.T) {
	for _, address := range []string{
		"https://tieba.baidu.com/", "https://tieba.baidu.com/f?kw=test",
	} {
		if customWebPreload(address) == "" {
			t.Fatalf("missing tablet layout for %s", address)
		}
	}
	for _, address := range []string{
		"", "https://example.com/", "https://passport.baidu.com/",
		"https://tieba.baidu.com.example.com/", "javascript:alert(1)",
	} {
		if customWebPreload(address) != "" {
			t.Fatalf("Tieba styling leaked to %s", address)
		}
	}
	vm := goja.New()
	if _, err := vm.RunString(`var window = {}; window.top = window;
var location = {hostname: 'passport.baidu.com'};` + tiebaTabletScript); err != nil {
		t.Fatalf("login origin touched the DOM: %v", err)
	}
}

func TestTiebaTabletNavigationAndIdempotence(t *testing.T) {
	vm := goja.New()
	_, err := vm.RunString(`
var window = {addEventListener: function() {}}; window.top = window;
var location = {hostname: 'tieba.baidu.com', pathname: '/f'};
var attrs = {}, styles = {}, added = 0, onMutation;
var document = {
  readyState: 'complete', body: {},
  documentElement: {
    setAttribute: function(k, v) { attrs[k] = v; },
    removeAttribute: function(k) { delete attrs[k]; }
  },
  getElementById: function(id) { return styles[id] || null; },
  createElement: function() { return {}; },
  head: {appendChild: function(node) { styles[node.id] = node; added++; }},
  querySelector: function(selector) { return selector === '#thread_list' ? {} : null; },
  querySelectorAll: function() { return []; },
};
function MutationObserver(callback) { onMutation = callback; this.observe = function() {}; }
function requestAnimationFrame(callback) { callback(); }
` + tiebaTabletScript)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := vm.RunString(`attrs['data-myenjoy-tieba']`); v.String() != "forum" {
		t.Fatal("forum layout was not enabled")
	}
	if _, err := vm.RunString(tiebaTabletScript); err != nil {
		t.Fatal(err)
	}
	if vm.Get("added").ToInteger() != 1 {
		t.Fatal("repeated injection added duplicate styles")
	}
	// Changing to an account/login route must remove all scoped presentation.
	_, err = vm.RunString(`location.pathname = '/i/i/my_tie'; onMutation();`)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := vm.RunString(`attrs['data-myenjoy-tieba']`); !goja.IsUndefined(v) {
		t.Fatal("tablet layout persisted on an unsupported account page")
	}
}
