package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// A caption's #话题 is Douyin's yellow and a shade lighter under the pointer;
// an @某人 keeps the caption's own white.
func TestCaptionLinkInk(t *testing.T) {
	caption := ui.RGBA(255, 255, 255, 0.88)
	tag := descLinkInk('#', caption, false)
	if tag.R != 0xf1 || tag.G != 0xc9 || tag.B != 0x41 || tag.A != 0xff {
		t.Fatalf("hashtag ink = %+v, want #f1c941", tag)
	}
	hover := descLinkInk('#', caption, true)
	if hover.R <= tag.R || hover.G <= tag.G || hover.B <= tag.B {
		t.Fatalf("hover ink %+v is not lighter than %+v", hover, tag)
	}
	if at := descLinkInk('@', caption, false); at != caption {
		t.Fatalf("mention ink = %+v, want the caption's %+v", at, caption)
	}
	if at := descLinkInk('@', caption, true); at.R != 255 || at.G != 255 || at.B != 255 || at.A != 255 {
		t.Fatalf("hovered mention ink = %+v, want white", at)
	}
}

// A caption's #话题 and @某人 are found whole, with the Chinese punctuation
// after them left out of the name.
func TestSplitDescLinks(t *testing.T) {
	text := "看 #风景#旅行@某人，还有 @甲　@乙#末。邮件 x@example.com 网站 https://example.com/#锚点"
	got := splitDescLinks(text)
	want := []string{"#风景", "#旅行", "@某人", "@甲", "@乙", "#末"}
	if len(got) != len(want) {
		t.Fatalf("links = %+v", got)
	}
	for i, w := range want {
		if text[got[i].start:got[i].end] != w {
			t.Fatalf("link %d = %+v, want %q", i, got[i], w)
		}
	}
	for _, text := range []string{"", "没有标签也没有提到谁", "# @"} {
		if links := splitDescLinks(text); len(links) != 0 {
			t.Fatalf("%q found links: %+v", text, links)
		}
	}
}

// An @某人 in a caption is a press that opens that author: the video's own
// author needs no lookup.
func TestCaptionMentionOpensAuthor(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	p := a.cur()
	p.list[0].v = dy.Video{ID: "v", Author: "甲", AuthorID: "u1", Desc: "看 @甲 与 #风景"}
	var opened []string
	a.openAuthorFn = func(_ *page, name, id string) { opened = append(opened, name+" "+id) }
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("@甲") || !tt.HasText("#风景") {
		t.Fatalf("caption links not drawn: %q", tt.Texts())
	}
	if err := tt.Click("@甲"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(opened) != 1 || opened[0] != "甲 u1" {
		t.Fatalf("mention presses = %q", opened)
	}
	if p.playing {
		t.Fatal("the feed played under the mention")
	}
}

// An @name Douyin names in the caption opens by the sec_uid it gave, not by
// searching the nickname, which two people may share.
func TestCaptionMentionOpensNamedUser(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	p := a.cur()
	p.list[0].v = dy.Video{ID: "v", Author: "乙 · 名", AuthorID: "u1", Desc: "看 @乙 · 名#中间@乙 · 名", Mentions: []dy.Mention{
		{Start: len("看 "), End: len("看 @乙 · 名"), SecUID: "s2"},
		{Start: len("看 @乙 · 名#中间"), End: len("看 @乙 · 名#中间@乙 · 名"), SecUID: "s3"},
	}}
	var opened []string
	a.openAuthorFn = func(_ *page, name, id string) { opened = append(opened, name+" "+id) }
	tt := ui.NewTester(func(c *ui.Context) {
		a.descText(c, p, p.list[0], p.list[0].v.Desc, 14, white, white, nil)
	}, 480, 100)
	if err := tt.Click("@乙 · 名"); err != nil {
		t.Fatal(err)
	}
	gap, ok := tt.Find("#中间")
	if !ok {
		t.Fatalf("missing text between mentions: %q", tt.Texts())
	}
	tt.ClickAt(gap.X+gap.W+8, gap.Y+gap.H/2)
	if len(opened) != 2 || opened[0] != "乙 · 名 s2" || opened[1] != "乙 · 名 s3" {
		t.Fatalf("mention presses = %q", opened)
	}
}

func TestSignatureMentionDropsLookupAfterBack(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("首页", 1), stub("作者", 1)}, posted: make(chan func(), 1)})
	p := a.cur()
	lookup := make(chan struct{})
	a.openAuthorFn = func(_ *page, name, id string) { t.Fatalf("opened stale mention %q %s", name, id) }
	a.searchMention(p, "乙", func(string) (dy.User, error) {
		<-lookup
		return dy.User{ID: "s2", Name: "乙"}, nil
	})
	a.back()
	close(lookup)
	select {
	case apply := <-a.posted:
		apply()
	case <-time.After(2 * time.Second):
		t.Fatal("mention lookup did not finish")
	}
	if len(a.pages) != 1 {
		t.Fatalf("returned to %d pages", len(a.pages))
	}
}
