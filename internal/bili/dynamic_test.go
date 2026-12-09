package bili

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

// 关注动态 (#280): 综合 holds videos, picture posts and forwards, 视频 the
// videos only, either of one followed UP; the side panel lists the UPs.
func TestDynamicFeedKindsUploaderAndUpList(t *testing.T) {
	t.Parallel()
	var (
		mu      sync.Mutex
		queries []url.Values
	)
	upList := `[{"mid":99,"uname":"影视飓风","face":"//i0.hdslb.com/a.jpg","has_update":true},{"mid":0,"uname":"坏数据"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/feed/all":
			mu.Lock()
			queries = append(queries, r.URL.Query())
			mu.Unlock()
			w.Write([]byte(`{"code":0,"data":{"has_more":true,"offset":"off_2","items":[
				{"id_str":"1","type":"DYNAMIC_TYPE_AV","modules":{"module_author":{"mid":99,"name":"影视飓风","pub_ts":1735000000},
					"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"aid":"500","bvid":"BV1dyn000001","title":"动态新片","cover":"//i0.hdslb.com/c.jpg","duration_text":"12:34","stat":{"play":"15.2万","danmaku":"1.2万"}}}}}},
				{"id_str":"2","type":"DYNAMIC_TYPE_DRAW","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":null,"major":{"type":"MAJOR_TYPE_OPUS","opus":{"title":"","summary":{"text":"新器材\n开箱"},"pics":[{"url":"http://i0.hdslb.com/p1.jpg"},{"url":"//i0.hdslb.com/p2.jpg"}]}}}}},
				{"id_str":"3","type":"DYNAMIC_TYPE_WORD","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":{"text":"只有文字"},"major":{"type":"MAJOR_TYPE_OPUS","opus":{"summary":{"text":"只有文字"},"pics":[]}}}}},
				{"id_str":"4","type":"DYNAMIC_TYPE_FORWARD","modules":{"module_author":{"mid":7,"name":"转发的人","pub_ts":1735000100},
					"module_dynamic":{"desc":{"text":"推荐"},"major":null}},
					"orig":{"id_str":"9","type":"DYNAMIC_TYPE_AV","modules":{"module_author":{"mid":99,"name":"影视飓风"},
						"module_dynamic":{"major":{"archive":{"aid":"600","bvid":"BV1orig00001","title":"被转发的片","duration_text":"01:00","stat":{"play":"10","danmaku":"0"}}}}}}},
				{"id_str":"6","type":"DYNAMIC_TYPE_DRAW","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":null,"topic":{"id":7,"name":"新器材"},"major":{"type":"MAJOR_TYPE_DRAW","draw":{"id":1,"items":[{"src":"http://i0.hdslb.com/d1.jpg","width":1080}]},"opus":null}}}},
				{"id_str":"5","type":"DYNAMIC_TYPE_LIVE_RCMD","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"major":{"type":"MAJOR_TYPE_LIVE_RCMD","live_rcmd":{"content":"{}"}}}}}
			]}}`))
		case "/x/polymer/web-dynamic/v1/portal":
			mu.Lock()
			list := upList
			mu.Unlock()
			w.Write([]byte(`{"code":0,"data":{"live_users":null,"up_list":` + list + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", DedeUserID: "77"})
	ctx := context.Background()

	all, err := c.DynamicVideos(ctx, DynamicQuery{All: true, MID: 99, Offset: "off_1"})
	if err != nil || len(all.Items) != 4 || all.NextOffset != "off_2" || !all.HasMore {
		t.Fatalf("综合: %+v, %v", all, err)
	}
	video, pics, fwd, draw := all.Items[0], all.Items[1], all.Items[2], all.Items[3]
	if draw.Link != "https://t.bilibili.com/6" || draw.Cover != "https://i0.hdslb.com/d1.jpg" || draw.Title != "#新器材#" {
		t.Fatalf("draw post, as the feed sends most picture posts: %+v", draw)
	}
	if video.BVID != "BV1dyn000001" || video.Link != "" || video.Stat.View != 152000 {
		t.Fatalf("video post: %+v", video)
	}
	if pics.BVID != "" || pics.Link != "https://t.bilibili.com/2" || pics.Title != "新器材 开箱" || pics.Cover != "https://i0.hdslb.com/p1.jpg" || pics.TName != "图文" {
		t.Fatalf("picture post: %+v", pics)
	}
	if fwd.BVID != "BV1orig00001" || fwd.Owner.MID != 7 || fwd.TName != "转发" || fwd.PubDate.Unix() != 1735000100 {
		t.Fatalf("forward: %+v", fwd)
	}

	videos, err := c.DynamicVideos(ctx, DynamicQuery{})
	if err != nil || len(videos.Items) != 2 || videos.Items[0].BVID != "BV1dyn000001" || videos.Items[1].BVID != "BV1orig00001" {
		t.Fatalf("视频: %+v, %v", videos.Items, err)
	}
	mu.Lock()
	q1, q2 := queries[0], queries[1]
	mu.Unlock()
	if q1.Get("type") != "all" || q1.Get("host_mid") != "99" || q1.Get("offset") != "off_1" {
		t.Fatalf("综合 of one UP asked %v", q1)
	}
	if q2.Get("type") != "video" || q2.Has("host_mid") || q2.Has("offset") {
		t.Fatalf("视频 of everyone asked %v", q2)
	}

	for _, list := range []string{upList, `{"has_more":false,"offset":"","items":` + upList + `}`} {
		mu.Lock()
		upList = list
		mu.Unlock()
		ups, err := c.DynamicUps(ctx)
		if err != nil || len(ups) != 1 || ups[0].MID != 99 || ups[0].Name != "影视飓风" || !ups[0].Updated || ups[0].Avatar != "https://i0.hdslb.com/a.jpg" {
			t.Fatalf("up_list %s: %+v, %v", list, ups, err)
		}
	}
}
