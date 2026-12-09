package app

import (
	"context"
	"fmt"
	"time"

	"douyin/internal/hg"
	"douyin/internal/media"

	"github.com/egoist/mygo/ui"
)

// hevcStoreURL opens the free "HEVC Video Extensions from Device Manufacturer"
// listing as the Store's compact install dialog.
const hevcStoreURL = "ms-windows-store://pdp/?ProductId=9N4WGH0Z6VHQ&mode=mini"

type hevcFixState int

const (
	hevcFixIdle hevcFixState = iota
	hevcFixInstalling
	hevcFixInstalled // the extension is present, so a decode failure now has another cause
	hevcFixFailed    // the Store page was opened for a manual install
)

type hevcFix struct {
	state   hevcFixState
	percent int
}

// installHEVC installs Microsoft's free HEVC Video Extension, replacing the
// one there when Windows refused it, and calls onInstalled, the player's
// retry, once it is in place.
func (a *app) installHEVC(replace bool, onInstalled func()) {
	if a.hevc.state == hevcFixInstalling {
		return
	}
	a.hevc = hevcFix{state: hevcFixInstalling}
	install := a.installHEVCExt
	if install == nil {
		install = media.InstallHEVC
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
		defer cancel()
		_, err := install(ctx, replace, func(pct int) {
			a.post(func() {
				if a.hevc.state == hevcFixInstalling {
					a.hevc.percent = pct
				}
			})
		})
		a.post(func() {
			switch {
			case err == nil:
				a.hevc = hevcFix{state: hevcFixInstalled}
				if onInstalled != nil {
					onInstalled()
				}
			default:
				a.hevc = hevcFix{state: hevcFixFailed}
				_ = openExternalBrowser(hevcStoreURL)
			}
		})
	}()
}

// hevcFixMessage words a missing-decoder error, msg before an install, for
// where the install stands; code is Media Foundation's HRESULT, 0 if unknown.
func (a *app) hevcFixMessage(msg string, code uint32) string {
	switch a.hevc.state {
	case hevcFixInstalling:
		return fmt.Sprintf("正在从微软服务器下载并安装免费的 HEVC 视频扩展… %d%%", a.hevc.percent)
	case hevcFixInstalled:
		reason := ""
		if code != 0 {
			reason = fmt.Sprintf("（错误码 %#x）", code)
		}
		return "HEVC 视频扩展已经装好，但 Windows 还是解不了这集" + reason + "。重启后仍报错，请在「设置 → 更新」点「诊断信息」的「复制」，贴到 GitHub issue"
	case hevcFixFailed:
		return "自动安装没成功（多半是连不上微软的下载服务器），已打开微软商店。可以在商店点「获取」，或检查网络后再点「一键安装」"
	}
	return msg
}

// hevcFixButtons offers the install, a replacing one for an extension Windows
// refused, and the Store where it failed; onInstalled plays again once it is
// in.
func (a *app) hevcFixButtons(c *ui.Context, key string, info hg.ErrorInfo, onInstalled func()) {
	switch {
	case a.hevc.state == hevcFixInstalling:
		ui.Button(c.Key("hevc:"+key), tl("安装中…")).Disabled(true)
	case info.CodecUnlicensed:
		// An unlicensed extension fails the same way after any install,
		// so the offer stays: the replace removes it first.
		if ui.Button(c.Key("hevc:"+key), tl("一键修复")).Clicked() {
			a.installHEVC(true, onInstalled)
		}
	case a.hevc.state == hevcFixIdle, a.hevc.state == hevcFixFailed:
		if ui.Button(c.Key("hevc:"+key), tl("一键安装")).Clicked() {
			a.installHEVC(false, onInstalled)
		}
	}
	if a.hevc.state == hevcFixFailed && ui.Button(c.Key("store:"+key), tl("打开微软商店")).Clicked() {
		_ = openExternalBrowser(hevcStoreURL)
	}
}
