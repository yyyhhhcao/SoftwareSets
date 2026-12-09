package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestCollectFolderHover(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 2)
	p.list[0].v.ID, p.list[1].v.ID = "71", "72"
	a := withRoots(&app{pages: []*page{p}, c: &dy.Client{}, paused: true})
	tt := newTester(a)
	tt.Frame()
	star, ok := tt.Find("收藏")
	if !ok {
		t.Fatal("播放页没有收藏按钮")
	}
	tt.Move(star.X+star.W/2, star.Y+star.H/2)
	tt.Advance(550 * time.Millisecond)
	if tt.HasText("选择收藏夹") {
		t.Fatal("悬停 550 毫秒就弹出了收藏夹")
	}
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("选择收藏夹") {
		t.Fatal("悬停 650 毫秒后没有弹出收藏夹")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(1100 * time.Millisecond)
	if tt.HasText("选择收藏夹") {
		t.Fatal("按 Esc 关闭后，鼠标没移开就再次弹出了收藏夹")
	}
	tt.Move(500, 300)
	tt.Move(star.X+star.W/2, star.Y+star.H/2)
	tt.Advance(650 * time.Millisecond)
	if !tt.HasText("选择收藏夹") {
		t.Fatal("再次悬停没有弹出收藏夹")
	}
	a.step(1)
	tt.Frame()
	if tt.HasText("选择收藏夹") || p.idx != 1 {
		t.Fatal("切换作品后，上一条作品的收藏夹仍然打开")
	}
}

func TestCollectIntoFolder(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping slow playback/wall-clock test in short mode")
	}
	for _, tc := range []struct {
		name, moveReply, wantToast string
		alreadySaved               bool
	}{
		{"album", `{"status_code":0}`, "已收藏到 2 个收藏夹", false},
		{"saved", `{"status_code":0}`, "已收藏到 2 个收藏夹", true},
		{"move failed", `{"status_code":7}`, "已加入 1 个收藏夹，未能加入「稍后 & 再看」", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := stub("推荐", 1)
			s := p.list[0]
			s.v = dy.Video{ID: "71", AwemeType: 68, Saved: tc.alreadySaved, Collects: 5}
			client := &dy.Client{}
			web := &collectFolderWeb{moveReply: tc.moveReply}
			client.SetWeb(web)
			a := withRoots(&app{pages: []*page{p}, c: client, signedIn: true, paused: true, posted: make(chan func(), 8)})
			tt := newTester(a)
			tt.Frame()
			star, ok := tt.Find(onOff(tc.alreadySaved, "取消收藏", "收藏"))
			if !ok {
				t.Fatal("播放页没有收藏按钮")
			}
			tt.Move(star.X+star.W/2, star.Y+star.H/2)
			tt.Advance(1100 * time.Millisecond)
			waitFor(t, a, tt, func() bool { return tt.HasText("稍后 & 再看") })
			row, ok := tt.Find("稍后 & 再看")
			if !ok || row.X+row.W >= star.X {
				t.Fatalf("收藏夹不在收藏按钮左侧：%+v，按钮 %+v", row, star)
			}
			tt.Move(row.X+row.W/2, row.Y+row.H/2)
			tt.Advance(400 * time.Millisecond)
			for _, label := range []string{"稍后 & 再看", "旅行", "旅行", "旅行"} {
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			tt.Move(500, 300)
			tt.Advance(400 * time.Millisecond)
			if !tt.HasText("选择收藏夹") || s.saving || !slices.Equal(web.requests, []string{"list:0", "list:20"}) {
				t.Fatal("勾选过程中不应关闭菜单或发出收藏请求")
			}
			if err := tt.Click("保存"); err != nil {
				t.Fatal(err)
			}
			select {
			case f := <-a.posted:
				f()
				tt.Frame()
			case <-time.After(5 * time.Second):
				t.Fatal("收藏操作没有结束")
			}
			want := []string{"list:0", "list:20"}
			if !tc.alreadySaved {
				want = append(want, "save:action=1&aweme_id=71&aweme_type=68")
			}
			want = append(want, "move:71/2/1/旅行/true/1,9223372036854775900/",
				"move:71/2/9223372036854775900/稍后 & 再看/true/1,9223372036854775900/")
			if tc.name == "move failed" {
				want = append(want, want[len(want)-1], want[len(want)-1])
			}
			if !slices.Equal(web.requests, want) {
				t.Fatalf("requests = %q, want %q", web.requests, want)
			}
			if !s.v.Saved || s.v.Collects != onOff(tc.alreadySaved, 5, 6) || !tt.HasText(tc.wantToast) || slices.Contains(tt.Texts(), "选择收藏夹") != (tc.name == "move failed") {
				t.Fatalf("saved=%v count=%d screen=%q", s.v.Saved, s.v.Collects, tt.Texts())
			}
		})
	}
}

func TestNewCollectFolder(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	p.list[0].v.ID = "71"
	client := &dy.Client{}
	web := &collectFolderWeb{moveReply: `{"status_code":0}`}
	client.SetWeb(web)
	a := withRoots(&app{pages: []*page{p}, c: client, signedIn: true, paused: true, posted: make(chan func(), 8)})
	tt := newTester(a)
	tt.Frame()
	star, ok := tt.Find("收藏")
	if !ok {
		t.Fatal("播放页没有收藏按钮")
	}
	tt.Move(star.X+star.W/2, star.Y+star.H/2)
	tt.Advance(1100 * time.Millisecond)
	waitFor(t, a, tt, func() bool { return tt.HasText("旅行") })
	for _, label := range []string{"新建", "收藏夹名称"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	tt.Type("海边")
	for _, label := range []string{"公开收藏夹开关", "确认新建"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, a, tt, func() bool { return slices.Contains(tt.Texts(), "海边") })
	if p.list[0].v.Saved || !slices.Equal(web.requests, []string{"list:0", "list:20", "new:1/海边/1/"}) {
		t.Fatalf("新建完成前后不应触发收藏：%q", web.requests)
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return tt.HasText("已收藏到「海边」") })
	if !slices.Contains(web.requests, "move:71/2/3/海边/true/3/") {
		t.Fatalf("新建的收藏夹应自动勾选：%q", web.requests)
	}
}

// #260: a folder put Douyin holds for identity verification brings the
// verification up and stops there: the folders after it wait for it to pass.
func TestCollectHeldForPassportOpensVerification(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	p.list[0].v.ID = "71"
	client := &dy.Client{}
	web := &collectFolderWeb{moveReply: `{"status_code":0}`, held: "move:71/2/1/"}
	client.SetWeb(web)
	a := withRoots(&app{pages: []*page{p}, c: client, signedIn: true, paused: true, posted: make(chan func(), 8)})
	a.web.a = a
	tt := newTester(a)
	tt.Frame()
	star, ok := tt.Find("收藏")
	if !ok {
		t.Fatal("播放页没有收藏按钮")
	}
	tt.Move(star.X+star.W/2, star.Y+star.H/2)
	tt.Advance(1100 * time.Millisecond)
	waitFor(t, a, tt, func() bool { return tt.HasText("稍后 & 再看") })
	for _, label := range []string{"旅行", "稍后 & 再看", "保存"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	// No window in tests: the verification page cannot open, which shows it was asked for.
	waitFor(t, a, tt, func() bool { return tt.HasText("验证页打不开：窗口还没打开") })
	want := []string{"list:0", "list:20", "save:action=1&aweme_id=71&aweme_type=0", "move:71/2/1/旅行/true/1,9223372036854775900/"}
	if !slices.Equal(web.requests, want) || !p.list[0].v.Saved {
		t.Fatalf("requests = %q, want %q; saved=%v", web.requests, want, p.list[0].v.Saved)
	}
}

type collectFolderWeb struct {
	moveReply string
	held      string // a request starting so is held for identity verification
	requests  []string
}

func (*collectFolderWeb) Load(context.Context, string, bool) error { return nil }
func (*collectFolderWeb) Cookies() ([]dy.Cookie, error)            { return nil, nil }

func (w *collectFolderWeb) Eval(_ context.Context, js string) ([]byte, error) {
	var address, body, response string
	if args, ok := strings.CutPrefix(js, "const url = "); ok {
		if err := json.NewDecoder(strings.NewReader(args)).Decode(&address); err != nil {
			return nil, err
		}
	} else if args, ok := strings.CutPrefix(js, "const [u, type, body] = "); ok {
		var write [3]string
		if err := json.NewDecoder(strings.NewReader(args)).Decode(&write); err != nil {
			return nil, err
		}
		address, body = write[0], write[2]
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	switch u.Path {
	case "/aweme/v1/web/collects/list/":
		cursor := q.Get("cursor")
		w.requests = append(w.requests, "list:"+cursor)
		if cursor == "0" {
			response = `{"status_code":0,"collects_list":[{"collects_id_str":"1","collects_name":"旅行"}],"cursor":20,"has_more":1}`
		} else {
			response = `{"status_code":0,"collects_list":[{"collects_id_str":"9223372036854775900","collects_name":"稍后 & 再看"}],"has_more":false}`
		}
	case "/aweme/v1/web/aweme/collect/":
		w.requests = append(w.requests, "save:"+body)
		response = `{"status_code":0}`
	case "/aweme/v1/web/collects/maintain/":
		w.requests = append(w.requests, "new:"+strings.Join([]string{q.Get("action"), q.Get("collects_name"), q.Get("secret"), body}, "/"))
		response = `{"status_code":0,"collects_info":{"collects_id_str":"3","collects_name":"海边"}}`
	case "/aweme/v1/web/collects/video/move/":
		w.requests = append(w.requests, "move:"+strings.Join([]string{q.Get("item_ids"), q.Get("item_type"), q.Get("to_collects_id"), q.Get("collects_name"), q.Get("update_collects_sort"), strings.Join(q["move_collects_list"], ","), body}, "/"))
		response = w.moveReply
		if q.Get("to_collects_id") == "1" {
			response = `{"status_code":0}`
		}
	default:
		return nil, fmt.Errorf("unexpected request: %q", address)
	}
	if w.held != "" && strings.HasPrefix(w.requests[len(w.requests)-1], w.held) {
		return []byte(`{"http":200,"code":null,"text":"","passport":"{\"account_flow\":\"verify\"}"}`), nil
	}
	var status struct {
		Code int `json:"status_code"`
	}
	if err := json.Unmarshal([]byte(response), &status); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"http": 200, "code": status.Code, "text": response})
}
