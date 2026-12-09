package dy

import (
	"encoding/json"
	"testing"
	"time"
)

// A video's chapter_list (aweme 7660823718877317466, read 2026-12-07) becomes
// Video.Chapters in order, the untitled left out; null gives none.
func TestChaptersFromChapterList(t *testing.T) {
	var a aweme
	raw := `{"aweme_id":"1","chapter_list":[{"desc":"去家里","detail":"","timestamp":106153,"url":""},
		{"desc":"骑马","detail":"","timestamp":65448,"url":""},{"desc":" ","timestamp":120000}]}`
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	got := a.chapters()
	want := []Chapter{{65448 * time.Millisecond, "骑马"}, {106153 * time.Millisecond, "去家里"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("chapters = %v, want %v", got, want)
	}
	var none aweme
	if err := json.Unmarshal([]byte(`{"aweme_id":"2","chapter_list":null}`), &none); err != nil || none.chapters() != nil {
		t.Fatalf("null chapter_list: %v %v", none.chapters(), err)
	}
}

func TestChapterAt(t *testing.T) {
	v := Video{Chapters: []Chapter{{65 * time.Second, "骑马"}, {106 * time.Second, "去家里"}}}
	for _, c := range []struct {
		at   time.Duration
		want string
		ok   bool
	}{{10 * time.Second, "", false}, {65 * time.Second, "骑马", true}, {107 * time.Second, "去家里", true}, {100 * time.Second, "骑马", true}} {
		ch, ok := v.ChapterAt(c.at)
		if ok != c.ok || ch.Title != c.want {
			t.Errorf("ChapterAt(%v) = %q %v, want %q %v", c.at, ch.Title, ok, c.want, c.ok)
		}
	}
	if _, ok := (Video{}).ChapterAt(time.Minute); ok {
		t.Error("a video without chapters has none")
	}
}

// big_thumbs as read on 2026-12-07: 119 frames of 136×240, 5×5 a sheet, 5 sheets.
func TestThumbsAt(t *testing.T) {
	var a aweme
	raw := `{"aweme_id":"1","video":{"big_thumbs":[{"duration":356.6,"fext":"jpg","img_num":119,"img_url":"s0",
		"img_urls":["s0","s1","s2","s3","s4"],"img_x_len":5,"img_x_size":136,"img_y_len":5,"img_y_size":240,"interval":3.003}]}}`
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	th := a.thumbs()
	if th == nil {
		t.Fatal("no thumbs")
	}
	for _, c := range []struct {
		at   time.Duration
		url  string
		x, y int
	}{
		{0, "s0", 0, 0},
		{4 * time.Second, "s0", 136, 0},     // frame 1
		{16 * time.Second, "s0", 0, 240},    // frame 5: second row
		{76 * time.Second, "s1", 0, 0},      // frame 25: next sheet
		{time.Hour, "s4", 3 * 136, 3 * 240}, // past the end: the last, 118 = 4·25+18
		{-time.Second, "s0", 0, 0},
	} {
		url, x, y, w, h, ok := th.At(c.at)
		if !ok || url != c.url || x != c.x || y != c.y || w != 136 || h != 240 {
			t.Errorf("At(%v) = %s %d,%d %dx%d %v, want %s %d,%d", c.at, url, x, y, w, h, ok, c.url, c.x, c.y)
		}
	}
	var none aweme
	if json.Unmarshal([]byte(`{"aweme_id":"2","video":{"big_thumbs":null}}`), &none); none.thumbs() != nil {
		t.Error("null big_thumbs gives none")
	}
	for _, bad := range []string{
		`"img_num":9,"img_urls":["s0"],"img_x_len":3,"img_y_len":3,"img_x_size":136,"img_y_size":240,"interval":0`,
		`"img_num":9,"img_urls":["s0"],"img_x_len":0,"img_y_len":3,"img_x_size":136,"img_y_size":240,"interval":3`,
		`"img_num":9,"img_urls":["s0"],"img_x_len":3,"img_y_len":3,"img_x_size":-1,"img_y_size":240,"interval":3`,
		`"img_num":9,"img_urls":["s0"],"img_x_len":100,"img_y_len":3,"img_x_size":136,"img_y_size":240,"interval":3`,
		`"img_num":9,"img_urls":[],"img_x_len":3,"img_y_len":3,"img_x_size":136,"img_y_size":240,"interval":3`,
	} {
		var b aweme
		if err := json.Unmarshal([]byte(`{"aweme_id":"3","video":{"big_thumbs":[{`+bad+`}]}}`), &b); err != nil {
			t.Fatal(err)
		}
		if b.thumbs() != nil {
			t.Errorf("big_thumbs {%s} gives frames", bad)
		}
	}
	if _, _, _, _, _, ok := (*Thumbs)(nil).At(time.Second); ok {
		t.Error("nil Thumbs has no frame")
	}
}
