package app

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func TestCommentAndNoticeLinkHover(t *testing.T) {
	original := pal
	t.Cleanup(func() { pal = original })
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			p := paletteFor(theme == "dark", modeDouyin)
			a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
			cm := dy.Comment{ID: "cm", Author: "Commenter", AuthorID: "author", Text: "Read SearchWord and @Mention"}
			cm.Links = []dy.CommentLink{
				{Start: len("Read "), End: len("Read SearchWord"), Kind: dy.CommentSearch},
				{Start: len("Read SearchWord and "), End: len(cm.Text), Kind: dy.CommentMention},
			}
			bc := bili.Comment{Content: "Visit https://bilibili.com"}
			n := &notes{done: true, items: []dy.Notice{{User: dy.User{Name: "Notifier", ID: "sender"}, VideoID: "video"}}}
			tt := ui.NewTester(func(c *ui.Context) {
				pal = p
				ui.Column(c).Padding(20).Gap(8).Background(p.raised).Children(func() {
					a.commentText(c, &sheet{}, cm, 18, false, "")
					a.biliCommenterName(c, "vip", "VIP Commenter", 1, true, 17)
					a.biliCommentRuns(c, nil, bc, 18, 2)
					a.notePanel(c, n)
				})
			}, 520, 480)
			for _, label := range []string{"Commenter", "SearchWord", "@Mention", "VIP Commenter", "https://bilibili.com", "Notifier", "查看视频"} {
				t.Run(label, func(t *testing.T) { checkHoverPixels(t, tt, label, p.raised) })
			}

			a.group.open = true
			a.group.data = &groupDetails{group: dy.CommentGroup{Name: "测试群"}}
			a.group.data.group.Owner.Name = "Owner"
			a.group.data.group.Owner.SecUID = "owner"
			group := ui.NewTester(func(c *ui.Context) {
				pal = p
				a.commentGroupDialog(c)
			}, 520, 480)
			t.Run("群主", func(t *testing.T) {
				checkHoverPixels(t, group, "群主 · Owner", p.raised)
				var opened string
				a.openAuthorFn = func(_ *page, _, id string) { opened = id }
				if err := group.Click("群主 · Owner"); err != nil {
					t.Fatal(err)
				}
				if opened != "owner" || a.group.open {
					t.Fatalf("owner press: profile = %q, dialog open = %v", opened, a.group.open)
				}
			})
		})
	}
}

// Compare the real text pixels before and after moving the pointer. A solid
// underline paints a new horizontal run, whereas changing ink keeps the shape.
func checkHoverPixels(t *testing.T, tt *ui.Tester, label string, surface ui.Color) {
	t.Helper()
	tt.SetScale(1)
	tt.Move(2, 2)
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing %q: %q", label, tt.Texts())
	}
	box := image.Rect(int(r.X), int(r.Y), int(r.X+r.W+1), int(r.Y+r.H+2))
	before := image.NewRGBA(box)
	draw.Draw(before, box, tt.Image(), box.Min, draw.Src)
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	after := tt.Image()
	bg := color.RGBA{R: surface.R, G: surface.G, B: surface.B, A: surface.A}
	contrast := func(px color.RGBA) int {
		r, g, b := int(px.R)-int(bg.R), int(px.G)-int(bg.G), int(px.B)-int(bg.B)
		return r*r + g*g + b*b
	}
	var rest, hover, longest int
	for y := box.Min.Y; y < box.Max.Y; y++ {
		run := 0
		for x := box.Min.X; x < box.Max.X; x++ {
			prev, next := contrast(before.RGBAAt(x, y)), contrast(after.RGBAAt(x, y))
			rest += prev
			hover += next
			if prev == 0 && next > 0 {
				run++
				longest = max(longest, run)
			} else {
				run = 0
			}
		}
	}
	if hover <= rest || longest > 4 {
		t.Fatalf("%q hover pixels: resting ink %d, hover ink %d, new horizontal run %d", label, rest, hover, longest)
	}
}
