package app

import (
	"context"
	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"time"
)

// Message polling lives with the window, including while another platform is open.
type dmWatcher struct {
	busy    bool
	account string
	ready   bool
	since   time.Time
	latest  map[string]time.Time
}

func (w *dmWatcher) incoming(chats []dy.Chat) int {
	count := 0
	if w.latest == nil {
		w.latest = make(map[string]time.Time)
	}
	for _, ch := range chats {
		previous, known := w.latest[ch.ID]
		if !known {
			previous = w.since
		}
		newest := previous
		for _, m := range ch.Msgs {
			if m.Mine || m.Tip {
				continue
			}
			if w.ready && m.Time.After(previous) {
				count++
			}
			if m.Time.After(newest) {
				newest = m.Time
			}
		}
		w.latest[ch.ID] = newest
	}
	w.ready = true
	return count
}

func (a *app) watchDMs() func() {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		timer := time.NewTicker(10 * time.Second)
		defer timer.Stop()
		a.post(a.pollDMs)
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				a.post(a.pollDMs)
			}
		}
	}()
	return cancel
}

func (a *app) pollDMs() {
	if a.c == nil || !a.signedIn || a.isTikTok() {
		if !a.signedIn {
			a.dmWatch = dmWatcher{}
			a.dmUnread = 0
		}
		return
	}
	if a.dmWatch.busy || (a.dms != nil && (a.dms.sending || a.dms.loading)) {
		return
	}
	account := a.me.ID
	if a.dmWatch.account != account {
		a.dmWatch = dmWatcher{account: account, since: time.Now().Truncate(time.Second)}
		a.dmUnread = 0
	}
	a.dmWatch.busy = true
	client := a.c
	inbox := a.dms
	var revision uint64
	if inbox != nil {
		revision = inbox.revision
	}
	go func() {
		chats, err := client.Chats()
		a.post(func() {
			if a.c != client || a.me.ID != account || !a.signedIn {
				a.dmWatch.busy = false
				return
			}
			a.dmWatch.busy = false
			if err != nil {
				return
			}
			count := a.dmWatch.incoming(chats)
			if a.mode == modeDouyin && a.dms != nil && a.dms == inbox && a.dms.revision == revision && !a.dms.sending && !a.dms.loading {
				a.dms.replaceChats(chats)
				a.refreshDMRead(a.dms)
			}
			if count == 0 {
				return
			}
			a.dmUnread += count
			a.toast = "抖音：收到新私信"
			if a.win != nil && mygo.NotificationsSupported() {
				go func() {
					_ = mygo.NewNotification(mygo.NotificationOptions{ID: "myenjoy-dm", Title: tl("抖音新私信"), Body: tl("收到新的私信，点击打开私信列表")}).Show()
				}()
			}
		})
	}()
}

func (a *app) openDMNotice(id string) bool {
	if id != "myenjoy-dm" {
		return false
	}
	a.switchMode(modeDouyin)
	a.openDMs()
	return true
}
