package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	qrcode "github.com/skip2/go-qrcode"

	"douyin/internal/bili"
)

const biliQRPollInterval = 2 * time.Second

// biliCheckAuth validates any persisted Bilibili session on entry to MyBili
// and triggers RSA-OAEP cookie rotation in the background if needed.
func (a *app) biliCheckAuth() {
	b := a.bili
	if b == nil || b.svc == nil || b.authChecked {
		return
	}
	b.authChecked = true
	b.signedIn = b.svc.LoggedIn()
	b.account = b.svc.CurrentAccount()

	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		acc, ok, err := svc.NavAccount(ctx)
		cancel()
		if err != nil {
			return
		}
		a.post(func() {
			if a.bili != b {
				return
			}
			b.signedIn = ok
			b.account = acc
		})
		if ok {
			rctx, rcancel := context.WithTimeout(context.Background(), 25*time.Second)
			refreshed, rerr := svc.CheckAndRefreshCookie(rctx)
			rcancel()
			if rerr == nil && refreshed {
				nctx, ncancel := context.WithTimeout(context.Background(), biliRequestTimeout)
				acc2, ok2, nerr := svc.NavAccount(nctx)
				ncancel()
				if nerr == nil {
					a.post(func() {
						if a.bili != b {
							return
						}
						b.signedIn = ok2
						b.account = acc2
					})
				}
			}
		}
	}()
}

// biliOpenLogin opens the Bilibili Web QR login modal and generates a fresh QR code.
func (a *app) biliOpenLogin() {
	b := a.ensureBili()
	if b == nil || b.svc == nil {
		return
	}
	b.accountOpen = false
	b.loginOpen = true
	a.biliStartQR()
}

func (a *app) biliCloseLogin() {
	b := a.bili
	if b == nil {
		return
	}
	b.loginOpen = false
	b.qrGen++
	if b.qrCancel != nil {
		b.qrCancel()
		b.qrCancel = nil
	}
	b.qrLoading = false
}

func (a *app) biliStartQR() {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	if b.qrCancel != nil {
		b.qrCancel()
		b.qrCancel = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.qrCancel = cancel
	b.qrGen++
	gen := b.qrGen
	b.qrLoading = true
	b.qrErr = ""
	b.qrKey = ""
	b.qrURL = ""
	b.qrBmp = nil
	b.qrStatus = bili.QRWaiting
	b.qrMsg = "正在生成登录二维码…"
	svc := b.svc

	go func() {
		gctx, gcancel := context.WithTimeout(ctx, biliRequestTimeout)
		qr, err := svc.QRGenerate(gctx)
		gcancel()
		var bmp *ui.Bitmap
		if err == nil {
			if pngBytes, perr := qrcode.Encode(qr.URL, qrcode.Medium, 256); perr == nil {
				if decoded, derr := ui.DecodeBitmap(pngBytes); derr == nil {
					bmp = decoded
				}
			}
		}
		a.post(func() {
			if a.bili != b || b.qrGen != gen || (!b.loginOpen && !a.liveBiliQRActive()) {
				return
			}
			b.qrLoading = false
			if err != nil {
				b.qrErr = err.Error()
				b.qrMsg = ""
				return
			}
			b.qrKey = qr.Key
			b.qrURL = qr.URL
			b.qrBmp = bmp
			b.qrStatus = bili.QRWaiting
			b.qrMsg = "请使用哔哩哔哩 App 扫码登录"
		})
		if err != nil {
			return
		}

		// Poll passport.bilibili.com until confirmed, expired, or cancelled.
		pollInterval := b.qrPollInterval
		if pollInterval <= 0 {
			pollInterval = biliQRPollInterval
		}
		tk := time.NewTicker(pollInterval)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			pctx, pcancel := context.WithTimeout(ctx, 12*time.Second)
			res, perr := svc.QRPoll(pctx, qr.Key)
			pcancel()
			if ctx.Err() != nil {
				return
			}
			if perr != nil {
				continue
			}
			done := res.Status == bili.QRExpired || res.Status == bili.QRSuccess
			a.post(func() {
				if a.bili != b || b.qrGen != gen || (!b.loginOpen && !a.liveBiliQRActive()) {
					return
				}
				b.qrStatus = res.Status
				b.qrMsg = res.Message
				if res.Status == bili.QRSuccess {
					a.biliOnLoginSuccess(res.Account)
				}
			})
			if done {
				return
			}
		}
	}()
}

func (a *app) biliOnLoginSuccess(acc bili.Account) {
	b := a.bili
	if b == nil {
		return
	}
	b.signedIn = true
	b.account = acc
	a.biliCloseLogin()
	a.liveReloadPlatformCells("bilibili")
	name := strings.TrimSpace(acc.Name)
	if name == "" {
		name = "B 站账号"
	}
	a.toast = "已登录 B 站：" + name

	// Immediately upgrade active player stream (720P -> 1080P+ DASH), subtitles,
	// video relations, and comments, or refresh the homepage recommendation feed.
	if bp := b.player; bp != nil {
		cid := bp.currentCID()
		if cid > 0 {
			pos := bp.currentPos()
			bp.releasePlayer()
			a.biliLoadStream(bp, cid, pos)
			bp.infoLoaded = false
			bp.infoLoading = false
			a.biliLoadPlayerInfo(bp, cid)
		}
		bp.relLoaded = false
		a.biliLoadRelations(bp)
		if bp.comments != nil && bp.comments.aid > 0 {
			a.biliLoadComments(bp.comments, true)
		}
	} else if top := b.top(); top != nil && top.kind == biliPageSpace && top.space != nil {
		a.biliLoadSpaceProfile(top.space, top)
		a.biliLoadSpaceVideos(top.space, true)
	} else if len(b.stack) == 0 {
		switch b.root {
		case biliRootHome:
			if b.partitionID == 0 {
				a.biliRefreshHome(0)
			}
		case biliRootDynamic:
			a.biliLoadDynamic(true)
		case biliRootMine:
			if b.mine != nil {
				b.mine.resetAll()
			}
			a.biliEnsureMineLoaded()
		}
	}
}

func (a *app) biliLogout() {
	b := a.bili
	if b == nil || b.svc == nil || b.logoutBusy {
		return
	}
	b.logoutBusy = true
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		_ = svc.Logout(ctx)
		cancel()
		a.post(func() {
			if a.bili != b {
				return
			}
			b.logoutBusy = false
			b.signedIn = false
			b.account = bili.Account{}
			b.accountOpen = false
			if b.dynamic != nil {
				b.dynamic.reset()
			}
			if b.mine != nil {
				b.mine.resetAll()
			}
			if b.player != nil {
				b.player.rel = bili.VideoRelation{}
				b.player.relLoaded = false
				b.player.following = false
			}
			a.toast = "已退出 B 站账号"
		})
	}()
}

func (a *app) biliModalOpen() bool {
	if a.mode != modeBili || a.bili == nil {
		return false
	}
	if a.bili.loginOpen || a.bili.accountOpen {
		return true
	}
	if a.bili.player != nil && a.bili.player.favOpen {
		return true
	}
	return false
}

// biliLoginDialog renders the Bilibili Web QR scan login modal.
func (a *app) biliLoginDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil || !b.loginOpen {
		return
	}
	dlg := ui.DialogBase(c.Key("bili-login"), &b.loginOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.56))
		panel.Width(356).Padding(22, 24).Gap(14).Radius(18).
			AlignItems(ui.Center).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -12, pal.cardShadow).Label(tl("扫码登录 bilibili"))
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Children(func() {
				if biliLogo != nil {
					ui.Image(c, biliLogo).Size(22, 22).Radius(6).Fit(ui.Cover)
				}
				ui.Text(c, tl("扫码登录 bilibili")).FontSize(15.5).FontWeight(700).TextColor(pal.strong)
			})
			if iconButton(c.Key("bili-login-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				a.biliCloseLogin()
			}
		})

		ui.Text(c, tl("登录后解锁 1080P+/4K DASH 高清画质、AI 字幕、云端进度及完整互动")).
			FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)

		// Crisp QR code box with pure white quiet zone for instant mobile scanning.
		ui.Box(c.Key("bili-qr-frame")).Size(216, 216).Padding(12).Radius(14).
			Background(white).Border(1, pal.hairline).Center().Children(func() {
			switch {
			case b.qrLoading:
				ui.Text(c, tl("正在生成二维码…")).FontSize(12.5).TextColor(ui.Hex("#555a66"))
			case b.qrErr != "":
				ui.Column(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(b.qrErr)).FontSize(12).TextColor(biliAccent).TextAlign(ui.Center).MaxLines(3)
					if ui.Button(c.Key("bili-qr-retry"), tl("重新获取")).Clicked() {
						a.biliStartQR()
					}
				})
			case b.qrBmp != nil:
				ui.Image(c, b.qrBmp).Size(192, 192).Fit(ui.Contain)
				if b.qrStatus == bili.QRExpired {
					ui.Column(c.Key("bili-qr-expired")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
						Background(ui.RGBA(0, 0, 0, 0.74)).Center().Gap(10).Children(func() {
						ui.Text(c, tl("二维码已过期")).FontSize(13).FontWeight(600).TextColor(white)
						if ui.Button(c.Key("bili-qr-refresh"), tl("点击刷新")).Clicked() {
							a.biliStartQR()
						}
					})
				}
			default:
				ui.Text(c, tl("二维码准备中…")).FontSize(12.5).TextColor(ui.Hex("#555a66"))
			}
		})

		if b.qrMsg != "" {
			col := pal.muted
			weight := 500
			switch b.qrStatus {
			case bili.QRScanned:
				col = pal.accent
				weight = 600
			case bili.QRExpired:
				col = ui.Hex("#ff9f43")
			}
			ui.Text(c, tl(b.qrMsg)).FontSize(13).FontWeight(weight).TextColor(col).TextAlign(ui.Center)
		}

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("bili-qr-reload"), tl("刷新二维码")).Disabled(b.qrLoading).Clicked() {
				a.biliStartQR()
			}
			if ui.Button(c.Key("bili-qr-cancel"), tl("取消")).Clicked() {
				a.biliCloseLogin()
			}
		})
	})
	if dlg.Dismissed() {
		a.biliCloseLogin()
	}
}

// biliAccountDialog shows the signed-in Bilibili user profile and logout action.
func (a *app) biliAccountDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil || !b.accountOpen {
		return
	}
	acc := b.account
	ui.DialogBase(c.Key("bili-acc"), &b.accountOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(320).Padding(20, 22).Gap(14).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("B 站账号"))
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			a.biliAvatar(c, b, acc.Avatar, acc.Name, 48)
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(biliFirstNonEmpty(acc.Name, "B 站用户"))).FontSize(15.5).FontWeight(700).TextColor(pal.strong).SingleLine()
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if acc.Level > 0 {
						ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.hover).Children(func() {
							ui.Text(c, fmt.Sprintf("LV%d", acc.Level)).FontSize(10.5).FontWeight(700).TextColor(pal.text)
						})
					}
					if acc.IsVIP() {
						vipLabel := biliFirstNonEmpty(acc.VIPLabel, "大会员")
						ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.16)).Children(func() {
							ui.Text(c, tl(vipLabel)).FontSize(10.5).FontWeight(600).TextColor(pal.accent)
						})
					}
				})
			})
			if iconButton(c.Key("bili-acc-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				b.accountOpen = false
			}
		})

		ui.Box(c).Height(1).Background(pal.hairline)

		ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("UID %d", acc.MID)).FontSize(12).TextColor(pal.faint)
			ui.Spacer(c)
			ui.Text(c, tl(fmt.Sprintf("硬币 %.1f", acc.Coins))).FontSize(12.5).FontWeight(600).TextColor(pal.text)
		})

		ui.Row(c).Gap(10).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("bili-acc-logout"), tl(onOff(b.logoutBusy, "退出中…", "退出登录"))).Disabled(b.logoutBusy).Clicked() {
				a.biliLogout()
			}
		})
	})
}
