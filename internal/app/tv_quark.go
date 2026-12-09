package app

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/tvbox"
)

type tvPanProvider struct {
	id       string
	name     string
	loginURL string
	domain   string
	required []string // cookie names that prove login succeeded; empty for local config center
}

var tvPanProviders = []tvPanProvider{
	{id: "quark", name: "夸克网盘", loginURL: "https://pan.quark.cn/", domain: "quark.cn", required: []string{"__pus", "__puus"}},
	{id: "baidu", name: "百度网盘", loginURL: "https://pan.baidu.com/", domain: "baidu.com", required: []string{"BDUSS"}},
	{id: "uc", name: "UC网盘", loginURL: "https://drive.uc.cn/", domain: "uc.cn", required: []string{"__pus", "__puus"}},
	{id: "pan115", name: "115网盘", loginURL: "https://115.com/", domain: "115.com", required: []string{"UID", "CID", "SEID"}},
	{id: "config", name: "全部网盘配置", loginURL: "http://127.0.0.1:9978/proxy?do=pan&action=config"},
}

func tvPanProviderByID(id string) tvPanProvider {
	for _, p := range tvPanProviders {
		if p.id == id {
			return p
		}
	}
	return tvPanProviders[len(tvPanProviders)-1] // default to full config center, never wrong netdisk
}

// tvDetectPanProvider maps a site error message to the exact netdisk provider.
// Providers that authenticate via SMS/password or custom forms (移动/迅雷/123/天翼/光鸭)
// map to "config" (the companion's local web config center inside the WebView).
func tvDetectPanProvider(msg string) string {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "移动") || strings.Contains(lower, "pan139") ||
		strings.Contains(msg, "迅雷") || strings.Contains(lower, "thunder") ||
		strings.Contains(msg, "123") || strings.Contains(lower, "pan123") ||
		strings.Contains(msg, "天翼") || strings.Contains(lower, "pan189") ||
		strings.Contains(msg, "光鸭") || strings.Contains(lower, "guangya"):
		return "config"
	case strings.Contains(msg, "夸克") || strings.Contains(msg, "夸父") || strings.Contains(lower, "quark"):
		return "quark"
	case strings.Contains(msg, "百度") || strings.Contains(msg, "嘟嘟") || strings.Contains(lower, "baidu"):
		return "baidu"
	case strings.Contains(msg, "优汐") || strings.Contains(lower, "uc"):
		return "uc"
	case strings.Contains(lower, "115"):
		return "pan115"
	}
	return ""
}

// tvNeedsPanRelogin reports whether the error indicates the currently logged-in
// netdisk account is out of quota or its session expired, so the user needs a
// fresh login (clearing existing cookies first) rather than reusing the same one.
func tvNeedsPanRelogin(msg string) bool {
	lower := strings.ToLower(msg)
	for _, kw := range []string{"空间不足", "容量不足", "容量已满", "空间已满", "已失效", "过期", "expired", "重新登录"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (t *tvApp) quarkAuth() tvbox.QuarkAuthService {
	if t == nil || t.svc == nil {
		return nil
	}
	q, _ := t.svc.(tvbox.QuarkAuthService)
	return q
}

func formatMygoCookies(list []mygo.Cookie) string {
	seen := map[string]string{}
	var order []string
	for _, ck := range list {
		if ck.Name == "" || ck.Value == "" {
			continue
		}
		if _, ok := seen[ck.Name]; !ok {
			order = append(order, ck.Name)
		}
		seen[ck.Name] = ck.Value
	}
	parts := make([]string, 0, len(order))
	for _, name := range order {
		parts = append(parts, name+"="+seen[name])
	}
	return strings.Join(parts, "; ")
}

func hasAllCookies(list []mygo.Cookie, req []string) bool {
	if len(req) == 0 {
		return len(list) > 0
	}
	have := make(map[string]bool, len(list))
	for _, ck := range list {
		if ck.Value != "" {
			have[ck.Name] = true
		}
	}
	for _, name := range req {
		if !have[name] {
			return false
		}
	}
	return true
}

// tvResetAndOpenPanLogin wipes existing WebView + companion cookies for
// providerID so the user can switch to a fresh account (e.g. after quota full).
func (a *app) tvResetAndOpenPanLogin(providerID string) {
	t := a.ensureTV()
	p := tvPanProviderByID(providerID)
	if p.domain == "" {
		a.tvOpenPanLogin(p.id)
		return
	}
	qa := t.quarkAuth()
	if t.store != nil {
		if st, err := t.store.SetPanCookie(p.id, ""); err == nil {
			t.state = st
		}
	}
	a.toast = "正在清理旧的 " + p.name + " 登录态…"
	go func() {
		if cs, err := siteCookies(p.domain); err == nil {
			for _, ck := range cs {
				_ = mygo.Cookies.Delete(ck)
			}
		}
		if qa != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = qa.ClearCompanionPanCookie(ctx, p.id)
			cancel()
		}
		a.post(func() {
			if a.tv != t {
				return
			}
			a.tvOpenPanLogin(p.id)
			a.toast = "已清除旧登录态，请登录新的 " + p.name + " 账号"
		})
	}()
}

// tvOpenPanLogin opens an embedded WebView for the given netdisk provider
// (quark / baidu / uc / pan115 / config). For cookie-based providers it polls
// the WebView cookie store and automatically pushes new cookies to T3 port 9978.
func (a *app) tvOpenPanLogin(providerID string) {
	t := a.ensureTV()
	if a.win == nil {
		a.toast = "当前窗口不支持内置网页登录"
		return
	}
	if t.quarkAuth() == nil {
		a.toast = "当前客户端不支持自动写入网盘 Cookie"
		return
	}
	p := tvPanProviderByID(providerID)
	t.panProvider = p.id
	t.panLoginOpen = true
	t.panSaving = false
	t.panErr = ""

	if t.panWV == nil {
		wv, err := a.win.NewWebView(mygo.WebViewOptions{
			URL:  p.loginURL,
			Page: mygo.PageOptions{UserAgentSuffix: safariUA},
		})
		if err != nil {
			t.panLoginOpen = false
			a.toast = "打开内置登录页失败：" + err.Error()
			return
		}
		t.panWV = wv
	} else {
		_ = t.panWV.Page().LoadURL(p.loginURL)
	}

	if t.panCancel != nil {
		t.panCancel()
	}
	t.panGen++
	if p.domain == "" {
		// Local companion web config center saves settings directly via its own UI.
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.panCancel = cancel
	gen := t.panGen

	initial, _ := siteCookies(p.domain)
	initialHeader := formatMygoCookies(initial)

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			cs, err := siteCookies(p.domain)
			if err != nil || !hasAllCookies(cs, p.required) {
				continue
			}
			hdr := formatMygoCookies(cs)
			if hdr == "" || hdr == initialHeader {
				continue
			}
			a.post(func() {
				if a.tv != t || t.panGen != gen || !t.panLoginOpen {
					return
				}
				a.tvPushPanCookie(p, hdr)
			})
			return
		}
	}()
}

func (a *app) tvClosePanLogin() {
	t := a.tv
	if t == nil {
		return
	}
	t.panLoginOpen = false
	t.panSaving = false
	t.panGen++
	if t.panCancel != nil {
		t.panCancel()
		t.panCancel = nil
	}
}

func (a *app) tvSyncCurrentPanCookies() {
	t := a.tv
	if t == nil || t.panSaving {
		return
	}
	p := tvPanProviderByID(t.panProvider)
	if p.domain == "" {
		a.tvClosePanLogin()
		if t.player != nil && t.player.errMsg != "" {
			a.tvRetry(t.player)
		}
		return
	}
	cs, err := siteCookies(p.domain)
	if err != nil {
		t.panErr = "读取 Cookie 失败：" + err.Error()
		return
	}
	if !hasAllCookies(cs, p.required) {
		t.panErr = "尚未检测到 " + p.name + " 登录态，请先在下方网页完成登录"
		return
	}
	a.tvPushPanCookie(p, formatMygoCookies(cs))
}

func (a *app) tvPushPanCookie(p tvPanProvider, cookie string) {
	t := a.tv
	if t == nil || t.panSaving {
		return
	}
	qa := t.quarkAuth()
	if qa == nil {
		return
	}
	t.panSaving = true
	t.panErr = ""
	if t.store != nil {
		if st, err := t.store.SetPanCookie(p.id, cookie); err == nil {
			t.state = st
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := qa.PushCompanionPanCookie(ctx, p.id, cookie)
		a.post(func() {
			if a.tv != t {
				return
			}
			t.panSaving = false
			if err != nil {
				t.panErr = err.Error()
				return
			}
			a.tvClosePanLogin()
			a.toast = p.name + " Cookie 已统一同步到所有 T3 源，正在重试播放"
			if t.player != nil && t.player.errMsg != "" {
				a.tvRetry(t.player)
			}
		})
	}()
}

// tvSyncSavedPanCookies replays all unified netdisk cookies persisted in
// tvbox-state.json into the running T3 companion whenever a subscription loads,
// so switching between 王二小 / 饭太硬 / other JARs shares the same logins.
func (a *app) tvSyncSavedPanCookies() {
	t := a.tv
	if t == nil || len(t.state.PanCookies) == 0 {
		return
	}
	qa := t.quarkAuth()
	if qa == nil {
		return
	}
	cookies := make(map[string]string, len(t.state.PanCookies))
	for k, v := range t.state.PanCookies {
		if v != "" {
			cookies[k] = v
		}
	}
	if len(cookies) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		for prov, ck := range cookies {
			_ = qa.PushCompanionPanCookie(ctx, prov, ck)
		}
	}()
}

func (a *app) tvPanLoginOverlay(c *ui.Context, t *tvApp) {
	if t == nil || !t.panLoginOpen || t.panWV == nil {
		return
	}
	cur := tvPanProviderByID(t.panProvider)
	ui.Column(c.Key("tv-pan-web-overlay")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		Background(pal.popover).ZIndex(85).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c.Key("tv-pan-web-bar")).Height(48).PaddingX(16).Gap(8).AlignItems(ui.Center).
			Background(pal.raised).Shrink(0).Children(func() {
			for _, p := range tvPanProviders {
				active := p.id == t.panProvider
				if a.rrPill(c, "tv-pan-prov:"+p.id, p.name, active) && !active {
					a.tvOpenPanLogin(p.id)
				}
			}
			ui.Box(c).Grow(1)
			if t.panErr != "" {
				ui.Text(c, tl(t.panErr)).FontSize(12).TextColor(pal.accent).SingleLine()
			} else if cur.domain == "" {
				ui.Text(c, tl("支持移动/迅雷/123/天翼及网盘排序")).FontSize(12).TextColor(pal.muted).SingleLine()
			} else {
				ui.Text(c, tl("登录成功后自动写入 Cookie")).FontSize(12).TextColor(pal.muted).SingleLine()
			}
			if cur.domain != "" {
				if a.rrPill(c, "tv-pan-relogin", "切换账号", false) && !t.panSaving {
					a.tvResetAndOpenPanLogin(cur.id)
				}
				syncLabel := "同步 Cookie"
				if t.panSaving {
					syncLabel = "写入中…"
				}
				if tvPrimaryButton(c, "tv-pan-sync", syncLabel, 30) && !t.panSaving {
					a.tvSyncCurrentPanCookies()
				}
			} else {
				if tvPrimaryButton(c, "tv-pan-done", "完成并重试", 30) {
					a.tvSyncCurrentPanCookies()
				}
			}
			if a.rrPill(c, "tv-pan-close", "关闭", false) {
				a.tvClosePanLogin()
			}
		})
		ui.WebView(c.Key("tv-pan-webview"), t.panWV).Grow(1)
	})
}
