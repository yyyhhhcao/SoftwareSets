package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/companion"
	"douyin/internal/dy"
	"douyin/internal/hub"
	"douyin/internal/yt"
)

// 客厅伴侣服务: the desktop serves paired MyDouyin TVs on the LAN (package
// companion): its config and sign-ins, the watch history, its YouTube
// signer, its Douyin and TikTok pages, and its TVBox engine. Off by default.
type companionSvc struct {
	on      bool // the setting
	srv     *companion.Server
	err     string
	code    string
	codeExp time.Time
	fw      companionFirewall
}

// companionFirewall is whether Windows Firewall lets TVs reach the
// service (#336): unknown until checked, and where the check failed.
type companionFirewall int

const (
	fwUnknown companionFirewall = iota
	fwAllowed
	fwBlocked
	fwAsking // the UAC prompt to allow it is up
)

// setCompanion turns the service on or off, now and in the settings. byUser
// is a turn of the switch: one Windows Firewall blocks then asks to allow
// it, with Windows' UAC prompt, where a start with the app only checks.
func (a *app) setCompanion(on, byUser bool) {
	a.comp.on = on
	if !on {
		a.stopCompanion()
		return
	}
	if a.comp.srv != nil {
		return
	}
	dir := ""
	if a.settingsFile != "" {
		dir = filepath.Dir(a.settingsFile)
	}
	name, _ := os.Hostname()
	srv := companion.NewServer(companion.ServerConfig{StateDir: dir, Name: name}, a.companionHandlers())
	if err := srv.Start(); err != nil {
		a.comp.err = "客厅伴侣服务没能启动：" + err.Error()
		return
	}
	a.comp.srv, a.comp.err = srv, ""
	a.checkCompanionFirewall(byUser)
}

// checkCompanionFirewall learns whether Windows Firewall lets TVs reach the
// service and, with allow, has it let them, which asks for administrator
// rights.
func (a *app) checkCompanionFirewall(allow bool) {
	if allow {
		a.comp.fw = fwAsking
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		ok, err := companion.FirewallAllowed(ctx)
		var allowErr error
		if err == nil && !ok && allow {
			if allowErr = companion.AllowFirewall(ctx); allowErr == nil {
				ok, err = companion.FirewallAllowed(ctx)
			}
		}
		a.post(func() {
			switch {
			case err != nil:
				log.Printf("companion: firewall: %v", err)
				a.comp.fw = fwUnknown
			case ok:
				a.comp.fw = fwAllowed
			default:
				a.comp.fw = fwBlocked
			}
			if allowErr != nil {
				log.Printf("companion: allow through the firewall: %v", allowErr)
				a.toast = "没有放行 Windows 防火墙：" + allowErr.Error()
			}
		})
	}()
}

func (a *app) stopCompanion() {
	if a.comp.srv != nil {
		a.comp.srv.Close()
		a.comp.srv = nil
	}
	a.comp.code = ""
}

func (a *app) companionHandlers() companion.Handlers {
	return companion.Handlers{
		Export:    companionExport,
		History:   a.hub,
		YTPrepare: a.companionYT,
		WebEval:   a.companionWebEval,
		EngineURL: a.companionEngine,
	}
}

// companionFiles are what an export takes, by part: paths under
// os.UserConfigDir(). Douyin's guard keys stay: they bind its writes to
// this machine, and the TV's go through this machine's page.
var companionFiles = map[string][]string{
	companion.PartConfig: {
		"Douyin/settings.json",
		"Douyin/live-follows.json",
		"Douyin/tvbox/tvbox-state.json",
		"Douyin/tvbox/tvbox-favorites.json",
		"Douyin/tvbox/tvbox-history.json",
	},
	companion.PartSessions: {
		"Douyin/bilibili-session.json",
		"Douyin/bilibili-device.json",
		"Douyin/youtube-session.json",
		"Douyin/renren-session.json",
		"Douyin/hongguo-session.json",
		"Douyin/hongguo-device.json",
		"Douyin/huya-cookies.json",
		"Douyin/douyu-cookies.json",
		"Douyin/cookies.json",
		"TikTok/cookies.json",
	},
}

func companionExport(_ context.Context, parts []string) (companion.Export, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return companion.Export{}, err
	}
	var out companion.Export
	for _, part := range parts {
		for _, rel := range companionFiles[part] {
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil {
				continue // not signed in there, or never set up
			}
			out.Files = append(out.Files, companion.File{Path: rel, Data: b})
		}
	}
	return out, nil
}

// companionYT signs a TV's YouTube stream with this machine's signer.
func (a *app) companionYT(ctx context.Context, req companion.YTPrepareRequest) (companion.YTPrepareResult, error) {
	var svc yt.Service
	a.call(func() {
		if y := a.ensureYT(); y != nil {
			svc = y.svc
		}
	})
	if svc == nil {
		return companion.YTPrepareResult{}, errors.New("电脑上的 YouTube 没有就绪")
	}
	switch {
	case req.ServerABRURL != "":
		u, tok, err := a.ytWeb.PrepareSABR(ctx, svc, &yt.WatchSession{VideoID: req.VideoID, ServerABRURL: req.ServerABRURL, PlayerJSURL: req.PlayerJSURL})
		return companion.YTPrepareResult{SolvedURL: u, PoToken: tok}, err
	case req.OrigN != "":
		n, err := a.ytWeb.SolveN(ctx, svc, req.PlayerJSURL, req.OrigN)
		return companion.YTPrepareResult{SolvedN: n}, err
	case req.VideoID != "":
		tok, err := a.ytWeb.MintPoToken(ctx, svc, req.VideoID)
		return companion.YTPrepareResult{PoToken: tok}, err
	}
	return companion.YTPrepareResult{}, errors.New("缺少要签名的视频")
}

// companionWebEval runs a TV's script on this machine's Douyin or TikTok
// page, signed in as here.
func (a *app) companionWebEval(ctx context.Context, req companion.WebEvalRequest) (companion.WebEvalResult, error) {
	var w dy.Web = &a.web
	if req.Platform == "tiktok" {
		w = &a.ttWeb
	}
	var out companion.WebEvalResult
	switch req.Op {
	case companion.OpEval:
		v, err := w.Eval(ctx, req.JS)
		if err != nil {
			return out, err
		}
		if len(v) == 0 || !json.Valid(v) {
			v = []byte("null")
		}
		out.Value = v
	case companion.OpLoad:
		if err := w.Load(ctx, req.URL, false); err != nil {
			return out, err
		}
		out.Value = []byte("true")
	case companion.OpCookies:
		cs, err := w.Cookies()
		if err != nil {
			return out, err
		}
		for _, k := range cs {
			out.Cookies = append(out.Cookies, companion.WebCookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path})
		}
		out.Value = []byte("null")
	default:
		return out, fmt.Errorf("未知操作 %q", req.Op)
	}
	return out, nil
}

// companionEngine starts this machine's TVBox T3 engine for a TV.
func (a *app) companionEngine(ctx context.Context) (string, error) {
	var t *tvApp
	a.call(func() { t = a.ensureTV() })
	cs := t.companion()
	if cs == nil {
		return "", errors.New("电脑上没有安卓源引擎")
	}
	st, err := cs.StartCompanion(ctx)
	if err != nil {
		return "", err
	}
	if st.BaseURL == "" {
		return "", errors.New("电脑上的安卓源引擎没有运行")
	}
	return st.BaseURL, nil
}

// tvSendToLivingRoom sends what MyTV plays to the TV, at the point it is at, as
// the player records it on the hub's timeline.
func (a *app) tvSendToLivingRoom(tp *tvPlayer, send func(companion.Handoff) int) {
	if send == nil {
		a.toast = "先在设置里打开「客厅伴侣服务」"
		return
	}
	pos := tp.currentPos()
	it := hub.Item{
		Source:    hub.TVBox,
		ID:        tvHubEncodeID(tp.site.Key, tp.vod.ID),
		Episode:   tp.epIdx + 1,
		Title:     tp.title(),
		Author:    tp.site.Name,
		Cover:     tp.vod.CoverURL,
		Duration:  tp.duration(),
		Progress:  pos,
		WatchedAt: time.Now(),
	}
	h := companion.Handoff{Item: it, PositionSec: int(pos.Seconds()), Episode: max(0, tp.epIdx)}
	if send(h) == 0 {
		a.toast = "没有在线的客厅电视"
		return
	}
	a.toast = "已发送到客厅电视，从 " + fmtClock(pos) + " 继续"
}

func fmtClock(d time.Duration) string {
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// companionRows are the settings' rows of 客厅伴侣服务.
func (a *app) companionRows(c *ui.Context, row func(label, note string, control func())) {
	row("客厅伴侣服务", "让同一局域网的 MyDouyin 电视版同步这台电脑的订阅、登录和观看记录，并代算 YouTube、抖音、TikTok 签名", func() {
		on := a.comp.on
		if ui.Switch(c.Key("companion"), &on).Label(tl("客厅伴侣服务开关")).Changed() {
			a.setCompanion(on, true)
		}
	})
	if a.comp.err != "" {
		row(a.comp.err, "", nil)
	}
	srv := a.comp.srv
	if srv == nil {
		return
	}
	switch a.comp.fw {
	case fwAsking:
		row("正在请求放行 Windows 防火墙", "在弹出的「用户账户控制」窗口里点「是」", nil)
	case fwBlocked:
		row("Windows 防火墙没有放行客厅伴侣", "电视会找不到这台电脑；点「放行」，再在弹出的窗口里点「是」", func() {
			if ui.Button(c.Key("companion-firewall"), tl("放行")).Clicked() {
				a.checkCompanionFirewall(true)
			}
		})
	}
	note := "在电视侧边栏的「桌面伴侣」里输入，5 分钟内有效"
	code := a.comp.code
	if code == "" || time.Now().After(a.comp.codeExp) {
		code, note = "——", "点「生成」得到配对码"
	}
	row("配对码 "+code, note, func() {
		if ui.Button(c.Key("companion-code"), tl("生成")).Clicked() {
			a.comp.code, a.comp.codeExp = srv.NewCode()
		}
	})
	devs := srv.Devices()
	label := fmt.Sprintf("已配对 %d 台电视，在线 %d 台", len(devs), srv.Online())
	row(label, fmt.Sprintf("端口 %d", srv.Port()), nil)
	for _, d := range devs {
		row(d.Name, "配对于 "+d.PairedAt.Format("2006-01-02 15:04"), func() {
			if ui.Button(c.Key("companion-forget:"+d.ID), tl("解除配对")).Clicked() {
				if err := srv.Forget(d.ID); err != nil {
					a.toast = "解除配对失败：" + err.Error()
				} else {
					a.toast = "已解除「" + d.Name + "」的配对"
				}
			}
		})
	}
}
