package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// dmComposer is the reply box under an open chat: text, an image picked from
// the disk or pasted, and a send button, in the place the read-only note
// used to take. A message goes to Douyin through the same signed page the
// rest of the writes use (dy.SendText, dy.SendImage).
func (a *app) dmComposer(c *ui.Context, d *dms, i int) {
	if i < 0 || i >= len(d.chats) {
		return
	}
	text := strings.TrimSpace(d.buf.String())
	charCount := utf8.RuneCountInString(text)
	canSend := !d.sending && (text != "" || d.image != nil) && charCount <= dy.MaxDMMessageChars

	ui.Box(c).Height(1).Background(pal.hover)
	col := ui.Column(c.Key("dm-compose")).Padding(6, 12, 10, 12).Gap(6)
	if col.FileDragOver() {
		col.Border(1.5, pal.accent)
	}
	if files := col.DroppedFiles(); len(files) > 0 && !d.sending {
		a.attachDMImagePath(d, files[0])
	}
	col.Children(func() {
		if img := d.image; img != nil {
			ui.Row(c.Key("dm-image-preview")).Gap(8).Padding(6, 8).Radius(8).Background(pal.hover).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(44, 44).Radius(6).Clip().Background(pal.bg).Center().Children(func() {
					if img.preview != nil {
						ui.Image(c, img.preview).Size(44, 44).Fit(ui.Cover)
					}
				})
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(img.fileName)).FontSize(12).TextColor(pal.text).SingleLine()
					ui.Text(c, fmt.Sprintf("%d × %d · %.1f KB", img.width, img.height, float64(len(img.data))/1024)).FontSize(11).TextColor(pal.faint).SingleLine()
				})
				if !d.sending && iconButton(c.Key("dm-remove-image"), iconClose, 14, pal.muted, "移除待发图片").Clicked() {
					d.image = nil
					d.err = ""
				}
			})
		}

		ui.Row(c.Key("dm-compose-row")).Gap(4).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBufferBase(c.Key("dm-input"), &d.buf).Bind(&d.input).
				Grow(1).Shrink(1).MinWidth(0).Height(30).
				FontSize(13).TextColor(pal.text).Placeholder(tl("发消息…")).PlaceholderColor(pal.faint).
				Label(tl("私信内容")).Disabled(d.sending).
				OnPaste(func(pasted string) bool {
					if pasted != "" || d.sending {
						return false
					}
					raw := readClipboardImage()
					if len(raw) == 0 {
						return false
					}
					a.attachDMImageBytes(d, raw, "clipboard.png", true)
					return true
				})
			if d.wantFocus {
				in.Focus()
				d.wantFocus = false
			}
			if in.Submitted() && !in.Composing() && canSend {
				a.sendDM(d, i)
			}

			imgBtn := ui.ButtonBase(c.Key("dm-image-btn")).Size(28, 28).Radius(7).Center().FocusRing(false).
				Label(tl("发送图片")).Disabled(d.sending || d.picking)
			imgColor := onOff(d.image != nil, pal.accent, onOff(imgBtn.Hovered(), pal.text, pal.muted))
			if d.image != nil || imgBtn.Hovered() {
				imgBtn.Background(pal.bg.Alpha(0.5))
			}
			imgBtn.Children(func() { ui.Icon(c, iconImage).Size(17, 17).TextColor(imgColor) })
			if imgBtn.Clicked() {
				a.pickDMImage(d)
			}

			sendBtn := ui.ButtonBase(c.Key("dm-send")).Height(28).PaddingX(11).Radius(7).Center().FocusRing(false).
				Label(tl("发送私信")).Disabled(!canSend)
			sendBtn.Background(onOff(canSend, pal.accent, pal.bg.Alpha(0.5)))
			sendBtn.Children(func() {
				label := "发送"
				if d.sending {
					label = "发送中…"
				}
				ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(onOff(canSend, white, pal.faint))
			})
			if sendBtn.Clicked() {
				a.sendDM(d, i)
			}
		})

		if d.readMsg != "" {
			ui.Text(c, tl(d.readMsg)).FontSize(11).TextColor(pal.faint)
		}
		switch {
		case charCount > dy.MaxDMMessageChars:
			ui.Text(c, tl(fmt.Sprintf("私信最多 %d 字，当前 %d 字", dy.MaxDMMessageChars, charCount))).FontSize(11).TextColor(commentLinkColor)
		case d.err != "":
			ui.Text(c, tl(d.err)).FontSize(11).TextColor(commentLinkColor).MaxLines(2)
		}
	})
}

// sendDM sends the open draft to chat i as a direct message: the text first,
// then the image, each as Douyin's own message, so the receiver sees them
// as the app's. A failed part alone stays in the draft for retry.
func (a *app) sendDM(d *dms, i int) {
	if d.sending || i < 0 || i >= len(d.chats) {
		return
	}
	if a.c == nil {
		d.err = "还没有登录抖音"
		return
	}
	text := strings.TrimSpace(d.buf.String())
	img := d.image
	if text == "" && img == nil {
		return
	}
	if utf8.RuneCountInString(text) > dy.MaxDMMessageChars {
		d.err = fmt.Sprintf("私信最多 %d 字", dy.MaxDMMessageChars)
		return
	}
	d.revision++
	d.sending = true
	d.err = ""
	d.buf.Set("")
	d.image = nil
	go func() {
		ch := &d.chats[i]
		sent, unsentText, unsentImage, err := sendDMParts(ch, text, img, a.c.SendText, a.c.SendImage)
		a.post(func() {
			d.sending = false
			ch.Msgs = append(ch.Msgs, sent...)
			if err != nil {
				d.err = "发送失败：" + err.Error()
				a.toast = d.err
				if unsentText != "" {
					d.buf.Set(unsentText)
				}
				d.image = unsentImage
				return
			}
			d.err = ""
			d.wantFocus = true
			a.toast = "私信已发送"
		})
	}()
}

// sendDMParts reports which part of a combined draft still needs sending.
// Douyin treats the text and image as separate messages, so a successful
// first part must never be retried after the second part fails.
func sendDMParts(ch *dy.Chat, text string, img *draftImage,
	sendText func(*dy.Chat, string) (dy.Message, error),
	sendImage func(*dy.Chat, []byte, string, int, int) (dy.Message, error),
) (sent []dy.Message, unsentText string, unsentImage *draftImage, err error) {
	unsentText, unsentImage = text, img
	if text != "" {
		var m dy.Message
		m, err = sendText(ch, text)
		if err != nil {
			return
		}
		sent = append(sent, m)
		unsentText = ""
	}
	if img != nil {
		var m dy.Message
		m, err = sendImage(ch, img.data, img.fileName, img.width, img.height)
		if err != nil {
			return
		}
		sent = append(sent, m)
		unsentImage = nil
	}
	return
}

// pickDMImage asks for an image file and holds it for the next send, as the
// comment box does.
func (a *app) pickDMImage(d *dms) {
	if d.picking || d.sending {
		return
	}
	d.picking = true
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win,
			Title:  tl("选择私信图片"),
			Filters: []mygo.FileFilter{{
				Name:       "图片",
				Extensions: []string{"png", "jpg", "jpeg", "webp", "gif"},
				MIMETypes:  []string{"image/*"},
			}},
		})
		if err != nil || len(paths) == 0 {
			a.post(func() { d.picking = false })
			return
		}
		raw, rerr := os.ReadFile(paths[0])
		name := filepath.Base(paths[0])
		var prepared *draftImage
		if rerr == nil {
			prepared, rerr = prepareCommentImage(raw, name, false)
		}
		a.post(func() {
			d.picking = false
			if rerr != nil {
				d.err = rerr.Error()
				return
			}
			d.image = prepared
			d.err = ""
			d.wantFocus = true
		})
	}()
}

// attachDMImagePath reads path into the draft, for a file dropped on the
// chat.
func (a *app) attachDMImagePath(d *dms, path string) {
	if d == nil || path == "" || d.sending {
		return
	}
	go func() {
		raw, err := os.ReadFile(path)
		var prepared *draftImage
		if err == nil {
			prepared, err = prepareCommentImage(raw, filepath.Base(path), false)
		}
		a.post(func() {
			if err != nil {
				d.err = err.Error()
				return
			}
			d.image = prepared
			d.err = ""
			d.wantFocus = true
		})
	}()
}

// attachDMImageBytes prepares raw bytes for the draft, from a paste or a
// drop.
func (a *app) attachDMImageBytes(d *dms, raw []byte, name string, pasted bool) {
	if d == nil || len(raw) == 0 || d.sending {
		return
	}
	prepared, err := prepareCommentImage(raw, name, pasted)
	if err != nil {
		d.err = err.Error()
		return
	}
	d.image = prepared
	d.err = ""
	d.wantFocus = true
}
