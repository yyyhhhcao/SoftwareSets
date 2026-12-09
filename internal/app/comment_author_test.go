package app

import (
	"testing"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// The video's author gets a 作者 tag beside their name, whether they wrote
// the comment or are whom a reply answers; anyone else, or a comment that
// carries no IDs, gets none (#364).
func TestCommentAuthorTag(t *testing.T) {
	video := dy.Video{ID: "v", Author: "UP", AuthorID: "sec-up", AuthorHandle: "up_handle"}
	cases := []struct {
		name  string
		v     dy.Video
		cm    dy.Comment
		after []string // the names a 作者 tag follows, in order
	}{
		{"comment by the author", video,
			dy.Comment{ID: "1", Author: "UP主", AuthorID: "sec-up"}, []string{"UP主"}},
		{"reply by the author", video,
			dy.Comment{ID: "2", Author: "UP主", AuthorID: "sec-up", ReplyTo: "路人", ReplyToID: "sec-x"}, []string{"UP主"}},
		{"reply to the author", video,
			dy.Comment{ID: "3", Author: "路人", AuthorID: "sec-x", ReplyTo: "UP主", ReplyToID: "sec-up"}, []string{"UP主"}},
		{"author answers themself", video,
			dy.Comment{ID: "4", Author: "UP主", AuthorID: "sec-up", ReplyTo: "UP主2", ReplyToID: "sec-up"}, []string{"UP主", "UP主2"}},
		{"TikTok author by handle", dy.Video{AuthorID: "sec-up", AuthorHandle: "up_handle"},
			dy.Comment{ID: "5", Author: "UP主", AuthorID: "up_handle", AuthorHandle: "up_handle"}, []string{"UP主"}},
		{"author with a long name", video,
			dy.Comment{ID: "10", Author: "一个名字特别特别特别长的作者昵称一直写下去写到放不下", AuthorID: "sec-up"},
			[]string{"一个名字特别特别特别长的作者昵称一直写下去写到放不下"}},
		{"passer-by", video,
			dy.Comment{ID: "6", Author: "路人", AuthorID: "sec-x", ReplyTo: "路人2", ReplyToID: "sec-y"}, nil},
		{"TikTok reply to the author without an ID", video,
			dy.Comment{ID: "7", Author: "路人", AuthorID: "sec-x", ReplyTo: "UP主"}, nil},
		{"no IDs on either side", dy.Video{Author: "UP"},
			dy.Comment{ID: "8", Author: "路人", AuthorID: "sec-x", ReplyTo: "路人2"}, nil},
		{"comment without IDs", dy.Video{Author: "UP"},
			dy.Comment{ID: "9", Author: "UP主"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
			sh := &sheet{v: tc.v}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Padding(20).Children(func() {
					a.commentText(c, sh, tc.cm, cmText, true, "")
				})
			}, 260, 200)
			var got []string
			texts := tt.Texts()
			for i, s := range texts {
				if s == "作者" && i > 0 {
					got = append(got, texts[i-1])
				}
			}
			if len(got) != len(tc.after) {
				t.Fatalf("作者 tags follow %q, want %q (texts %q)", got, tc.after, texts)
			}
			if r, ok := tt.Find("作者"); ok && (r.W < 16 || r.X+r.W > 260-20) {
				t.Fatalf("作者 tag at %+v, squeezed or off the row", r)
			}
			for i := range got {
				if got[i] != tc.after[i] {
					t.Fatalf("作者 tags follow %q, want %q (texts %q)", got, tc.after, texts)
				}
			}
		})
	}
}
