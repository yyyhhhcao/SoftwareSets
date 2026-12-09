package app

import "slices"

func (a *app) refreshDMRead(d *dms) {
	if d == nil || a.dms != d || a.mode != modeDouyin || d.readBusy || d.open < 0 || d.open >= len(d.chats) || a.c == nil {
		return
	}
	ch := d.chats[d.open]
	if ch.Group {
		return
	}
	ch.Msgs = slices.Clone(ch.Msgs)
	var index uint64
	for _, m := range ch.Msgs {
		index = max(index, m.Index)
	}
	mark := index > 0 && (d.readChatID != ch.ID || d.readIndex < index)
	d.readBusy = true
	client := a.c
	go func() {
		var markErr error
		if mark {
			markErr = client.MarkChatRead(ch)
		}
		receipts, err := client.ChatReadReceipts(ch)
		a.post(func() {
			d.readBusy = false
			if a.dms != d || a.c != client || d.open < 0 || d.open >= len(d.chats) {
				return
			}
			if d.chats[d.open].ID != ch.ID {
				a.refreshDMRead(d)
				return
			}
			if mark && markErr == nil {
				d.readChatID = ch.ID
				d.readIndex = index
			}
			d.readMsg = ""
			if d.readChatID == ch.ID && d.readIndex > 0 {
				d.readMsg = "本会话已读状态已同步"
			}
			if err != nil || markErr != nil {
				d.readMsg = "已读状态暂不可用"
			}
			for i := range d.chats[d.open].Msgs {
				m := &d.chats[d.open].Msgs[i]
				m.Read = err == nil && receipts[m.ServerID]
			}
		})
	}()
}
