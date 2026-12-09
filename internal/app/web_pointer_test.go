package app

import (
	"testing"

	"github.com/dop251/goja"
)

// pointerDocument runs pointerSeenJS in a document of its own, as WebKit
// preloads it, with a DOM of what the scripts touch, and returns it.
func pointerDocument(t *testing.T) *goja.Runtime {
	t.Helper()
	vm := goja.New()
	if _, err := vm.RunString(`
var window = globalThis, innerWidth = 800, innerHeight = 600;
var listeners = [], given = [];
function addEventListener(type, fn) { listeners.push({ type, fn }); }
function MouseEvent(type, init) { Object.assign(this, init, { type, isTrusted: false }); }
function setTimeout(fn) { fn(); }
var document = { dispatchEvent(e) { given.push(e); listeners.forEach(l => l.type === e.type && l.fn(e)); return true; } };
function realMove() { listeners.forEach(l => l.type === "mousemove" && l.fn({ type: "mousemove", isTrusted: true })); }
`); err != nil {
		t.Fatal(err)
	}
	if _, err := vm.RunString(pointerSeenJS); err != nil {
		t.Fatal(err)
	}
	return vm
}

// warm runs pointerWarmJS as page runs it, a script that may await, and
// returns how many moves the document was given in all.
func warm(t *testing.T, vm *goja.Runtime) int64 {
	t.Helper()
	if _, err := vm.RunString("(async () => {\n" + pointerWarmJS + "\n})()"); err != nil {
		t.Fatal(err)
	}
	return vm.Get("given").ToObject(vm).Get("length").ToInteger()
}

// A document that saw no move of the pointer gets one, once, which lets
// Douyin's SDK send its requests (#363).
func TestPointerWarmGivesOneMovePerDocument(t *testing.T) {
	if pointerWarmJS == "" {
		t.Skip("macOS only")
	}
	vm := pointerDocument(t)
	if n := warm(t, vm); n != 1 {
		t.Fatalf("%d moves given to a document that saw none, want 1", n)
	}
	if v := vm.Get("given").ToObject(vm).Get("0").ToObject(vm); v.Get("type").String() != "mousemove" || v.Get("clientX").ToInteger() != 400 || v.Get("clientY").ToInteger() != 300 {
		t.Errorf("given %v at (%v, %v), want a mousemove at the middle", v.Get("type"), v.Get("clientX"), v.Get("clientY"))
	}
	if n := warm(t, vm); n != 1 {
		t.Errorf("%d moves given after the page was asked again, want still 1", n)
	}
	if n := warm(t, pointerDocument(t)); n != 1 {
		t.Errorf("%d moves given to the next document, want 1", n)
	}
}

// A document the real pointer moved over gets no move of ours: a captcha
// there sees the user's alone.
func TestPointerWarmLeavesRealMovesAlone(t *testing.T) {
	if pointerWarmJS == "" {
		t.Skip("macOS only")
	}
	vm := pointerDocument(t)
	if _, err := vm.RunString("realMove()"); err != nil {
		t.Fatal(err)
	}
	if n := warm(t, vm); n != 0 {
		t.Errorf("%d moves given to a document the pointer moved over, want 0", n)
	}
}
