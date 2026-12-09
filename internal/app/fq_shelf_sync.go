// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const fqShelfSyncCooldown = 60 * time.Second

// fqShelfSyncState tracks built-in Fanqie web cloud bookshelf sync status and
// optimistic write coordination inside fqApp.
type fqShelfSyncState struct {
	syncing          bool
	lastSyncAt       time.Time
	lastAttemptAt    time.Time
	err              string
	errExpired       bool
	warning          string
	syncGen          uint64
	writeGen         uint64
	inFlightWrite    int
	resyncAfterWrite bool
	bookWriteGen     map[string]uint64
	lastAuthKey      string
	now              func() time.Time
}

func fqShelfNow(f *fqApp) time.Time {
	if f != nil {
		if f.shelfSync.now != nil {
			return f.shelfSync.now()
		}
		if f.cfg.Now != nil {
			return f.cfg.Now()
		}
	}
	return time.Now()
}

func fqAuthSessionKey(st fq.AuthStatus) string {
	if !st.Authenticated || st.Expired {
		return ""
	}
	return fmt.Sprintf("%s|%d|%d", st.UserID, st.UpdatedAt.UnixNano(), st.VerifiedAt.UnixNano())
}

// fqSyncAuthTransition keeps shelfSync state aligned with web login/logout/relogin
// transitions without requiring edits inside fq_auth.go.
func (a *app) fqSyncAuthTransition(f *fqApp) {
	if f == nil || f.authUI.authBusy {
		return
	}
	st := &f.shelfSync
	auth := f.authStatus
	switch {
	case auth.Authenticated && !auth.Expired:
		key := fqAuthSessionKey(auth)
		if key != st.lastAuthKey {
			st.lastAuthKey = key
			st.lastSyncAt = time.Time{}
			st.lastAttemptAt = time.Time{}
			st.err = ""
			st.errExpired = false
			st.warning = ""
			st.syncing = false
			st.resyncAfterWrite = false
			st.syncGen++
		}
	case auth.Expired:
		// Preserve explicit session-expired error banner so the user sees why sync stopped,
		// while clearing lastAuthKey/lastSyncAt so re-login triggers a fresh sync immediately.
		st.lastAuthKey = ""
		st.lastSyncAt = time.Time{}
		st.resyncAfterWrite = false
	default:
		if st.lastAuthKey != "" || !st.lastSyncAt.IsZero() || !st.lastAttemptAt.IsZero() ||
			st.err != "" || st.errExpired || st.warning != "" || st.syncing || st.resyncAfterWrite {
			st.lastAuthKey = ""
			st.lastSyncAt = time.Time{}
			st.lastAttemptAt = time.Time{}
			st.err = ""
			st.errExpired = false
			st.warning = ""
			st.syncing = false
			st.resyncAfterWrite = false
			st.syncGen++
		}
	}
}

func (a *app) fqMaybeAutoSyncShelf(onTabEnter bool) {
	f := a.fq
	if f == nil || f.svc == nil || f.authUI.authBusy {
		return
	}
	a.fqSyncAuthTransition(f)
	if !f.authStatus.Authenticated || f.authStatus.Expired {
		return
	}
	st := &f.shelfSync
	if st.syncing || st.inFlightWrite > 0 {
		return
	}
	if st.err != "" && !onTabEnter {
		return
	}
	now := fqShelfNow(f)
	if !st.lastAttemptAt.IsZero() && now.Sub(st.lastAttemptAt) < fqShelfSyncCooldown {
		return
	}
	a.fqSyncCloudShelf(false)
}

func (a *app) fqSyncCloudShelf(manual bool) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	if manual {
		f.authStatus = f.svc.AuthStatus()
	}
	a.fqSyncAuthTransition(f)
	st := &f.shelfSync
	if st.syncing {
		return
	}
	if !f.authStatus.Authenticated || f.authStatus.Expired {
		if manual && f.authStatus.Expired {
			st.err = "登录态已过期，请重新登录"
			st.errExpired = true
		}
		return
	}

	st.syncGen++
	gen := st.syncGen
	writeGen := st.writeGen
	st.syncing = true
	st.err = ""
	st.errExpired = false
	st.warning = ""
	st.lastAttemptAt = fqShelfNow(f)
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		res, err := svc.SyncCloudShelf(ctx)
		a.post(func() {
			if a.fq != f || st.syncGen != gen {
				return
			}
			st.syncing = false
			f.reloadLocal()
			if err != nil {
				if errors.Is(err, fq.ErrSessionExpired) {
					st.err = "登录态已过期，请重新登录"
					st.errExpired = true
				} else {
					st.err = err.Error()
					st.errExpired = false
				}
				return
			}
			st.lastSyncAt = fqShelfNow(f)
			if len(res.Warnings) > 0 {
				st.warning = strings.Join(res.Warnings, "；")
			}
			if st.writeGen != writeGen {
				if st.inFlightWrite > 0 {
					st.resyncAfterWrite = true
				} else if f.authStatus.Authenticated && !f.authStatus.Expired {
					a.fqSyncCloudShelf(false)
				}
			}
		})
	}()
}

func (a *app) fqCanCloudShelfWrite(f *fqApp, srcID string) bool {
	return f != nil && f.svc != nil && srcID == fq.BuiltinSourceID &&
		!f.authUI.authBusy && f.authStatus.Authenticated && !f.authStatus.Expired
}

func (a *app) fqNextBookWriteGen(f *fqApp, bookID string) uint64 {
	st := &f.shelfSync
	st.writeGen++
	if st.bookWriteGen == nil {
		st.bookWriteGen = make(map[string]uint64)
	}
	st.bookWriteGen[bookID] = st.writeGen
	return st.writeGen
}

func (a *app) fqFinishCloudWrite(f *fqApp) {
	if f.shelfSync.inFlightWrite > 0 {
		f.shelfSync.inFlightWrite--
	}
}

func (a *app) fqOnLocalShelfAdded(f *fqApp, srcID, bookID string) {
	if !a.fqCanCloudShelfWrite(f, srcID) {
		return
	}
	st := &f.shelfSync
	myGen := a.fqNextBookWriteGen(f, bookID)
	st.inFlightWrite++
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		err := svc.AddCloudShelf(ctx, bookID)
		a.post(func() {
			if a.fq != f {
				return
			}
			a.fqFinishCloudWrite(f)
			if err == nil {
				f.authStatus = svc.AuthStatus()
				st.lastSyncAt = fqShelfNow(f)
				if st.resyncAfterWrite && st.inFlightWrite == 0 && !st.syncing && f.authStatus.Authenticated && !f.authStatus.Expired {
					st.resyncAfterWrite = false
					a.fqSyncCloudShelf(false)
				}
				return
			}
			if st.bookWriteGen[bookID] == myGen {
				_ = svc.RemoveFromShelf(fq.BuiltinSourceID, bookID)
				f.reloadLocal()
			} else {
				f.authStatus = svc.AuthStatus()
			}
			if errors.Is(err, fq.ErrSessionExpired) {
				st.resyncAfterWrite = false
				st.err = "登录态已过期，请重新登录"
				st.errExpired = true
				a.toast = "同步加入书架失败：登录态已过期，请重新登录"
				return
			}
			a.toast = fmt.Sprintf("同步加入书架失败：%s", err.Error())
		})
	}()
}

func (a *app) fqOnLocalShelfRemoved(f *fqApp, srcID string, prev fq.ShelfItem, hadPrev bool) {
	if !hadPrev || !prev.InShelf || !a.fqCanCloudShelfWrite(f, srcID) {
		return
	}
	st := &f.shelfSync
	bookID := prev.BookID
	myGen := a.fqNextBookWriteGen(f, bookID)
	st.inFlightWrite++
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		err := svc.RemoveCloudShelf(ctx, bookID)
		a.post(func() {
			if a.fq != f {
				return
			}
			a.fqFinishCloudWrite(f)
			if err == nil {
				f.authStatus = svc.AuthStatus()
				st.lastSyncAt = fqShelfNow(f)
				if st.resyncAfterWrite && st.inFlightWrite == 0 && !st.syncing && f.authStatus.Authenticated && !f.authStatus.Expired {
					st.resyncAfterWrite = false
					a.fqSyncCloudShelf(false)
				}
				return
			}
			if st.bookWriteGen[bookID] == myGen {
				prev.InShelf = true
				_, _ = svc.AddToShelf(prev)
				f.reloadLocal()
			} else {
				f.authStatus = svc.AuthStatus()
			}
			if errors.Is(err, fq.ErrSessionExpired) {
				st.resyncAfterWrite = false
				st.err = "登录态已过期，请重新登录"
				st.errExpired = true
				a.toast = "同步移出书架失败：登录态已过期，请重新登录"
				return
			}
			a.toast = fmt.Sprintf("同步移出书架失败：%s", err.Error())
		})
	}()
}

func (a *app) fqShelfSyncHeaderControls(c *ui.Context, f *fqApp) {
	if f == nil || !f.authStatus.Authenticated || f.authStatus.Expired {
		return
	}
	st := &f.shelfSync
	if !st.lastSyncAt.IsZero() {
		ui.Text(c, tl(fmt.Sprintf("上次同步：%s", st.lastSyncAt.Local().Format("15:04")))).
			FontSize(11.5).TextColor(pal.muted).SingleLine()
	}
	label := onOff(st.syncing, "同步中…", "同步")
	btn := fqActionPill(c, "fq-shelf-sync", iconRefresh, label, st.syncing).Tooltip(tl("同步番茄网页云书架"))
	if st.syncing {
		btn.Opacity(0.75)
	}
	if btn.Clicked() && !st.syncing {
		a.fqSyncCloudShelf(true)
	}
}

func (a *app) fqShelfSyncBanner(c *ui.Context, f *fqApp, inset float32) {
	if f == nil {
		return
	}
	st := &f.shelfSync
	if st.err != "" {
		msg := tl(fmt.Sprintf("云书架同步失败：%s", st.err))
		if st.errExpired {
			msg = tl("云书架同步失败：登录态已过期，请重新登录")
		}
		ui.Row(c.Key("fq-shelf-sync-err")).Padding(0, inset+barGutter, 10, inset).Gap(8).AlignItems(ui.Center).Children(func() {
			var onRetry func()
			if !st.syncing {
				onRetry = func() { a.fqSyncCloudShelf(true) }
			}
			a.fqErrorBanner(c, "shelf-sync", msg, onRetry)
			if st.errExpired {
				if ui.Button(c.Key("fq-shelf-sync-login"), tl("重新登录")).Clicked() {
					a.fqOpenAuthDialog()
				}
			}
		})
		return
	}
	if st.warning != "" {
		ui.Row(c.Key("fq-shelf-sync-warn")).Padding(0, inset+barGutter, 10, inset).Gap(8).AlignItems(ui.Center).Children(func() {
			var onRetry func()
			if !st.syncing {
				onRetry = func() { a.fqSyncCloudShelf(true) }
			}
			a.fqErrorBanner(c, "shelf-sync-warn", tl(fmt.Sprintf("云书架部分元数据加载失败：%s", st.warning)), onRetry)
		})
	}
}
