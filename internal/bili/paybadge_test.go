package bili

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// #317: a 充电专属 or paid video carries bilibili.com's label from every
// list that says so, and its page says whether a preview plays.
func TestPayBadge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"b_3": "b3", "b_4": "b4"}})
		case "/x/web-interface/nav":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": -101, "data": map[string]any{"wbi_img": map[string]any{
				"img_url": "https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png",
				"sub_url": "https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png",
			}}})
		case "/x/web-interface/wbi/view": // as BV1qDWg6HE9j answers a guest
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"aid": 1, "bvid": "BV1qDWg6HE9j", "cid": 10, "title": "充电视频", "duration": 804,
				"is_upower_exclusive": true, "is_upower_preview": true, "is_upower_play": false,
				"rights": map[string]any{"ugc_pay": 0, "arc_pay": 0},
			}})
		case "/x/web-interface/popular":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"no_more": true, "list": []map[string]any{
				{"bvid": "BV1free", "title": "免费", "rights": map[string]any{"arc_pay": 0}},
				{"bvid": "BV1paid", "title": "付费", "rights": map[string]any{"arc_pay": 1}},
				{"bvid": "BV1elec", "title": "充电", "is_upower_exclusive": 1}, // a flag sent as a number
			}}})
		case "/x/space/wbi/arc/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"list": map[string]any{"vlist": []map[string]any{
					{"bvid": "BV1qDWg6HE9j", "title": "充电视频", "is_charging_arc": true, "elec_arc_badge": "充电专属"},
					{"bvid": "BV1free", "title": "免费", "is_charging_arc": false, "elec_arc_badge": ""},
				}},
				"page": map[string]any{"pn": 1, "ps": 20, "count": 2},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL, WebURL: srv.URL})
	ctx := context.Background()

	d, err := c.VideoDetail(ctx, "BV1qDWg6HE9j")
	if err != nil || d.PayBadge != "充电专属" || !d.UpowerPreview || d.UpowerPlay {
		t.Fatalf("detail: badge=%q preview=%v play=%v err=%v", d.PayBadge, d.UpowerPreview, d.UpowerPlay, err)
	}

	pop, _, err := c.Popular(ctx, 1)
	if err != nil || len(pop) != 3 {
		t.Fatalf("popular: %+v err=%v", pop, err)
	}
	for i, want := range []string{"", "付费", "充电专属"} {
		if pop[i].PayBadge != want {
			t.Fatalf("popular[%d] (%s) badge = %q, want %q", i, pop[i].BVID, pop[i].PayBadge, want)
		}
	}

	sv, _, _, err := c.SpaceVideos(ctx, 80900494, 1, "pubdate", "UP")
	if err != nil || len(sv) != 2 || sv[0].PayBadge != "充电专属" || sv[1].PayBadge != "" {
		t.Fatalf("space: %+v err=%v", sv, err)
	}
}
