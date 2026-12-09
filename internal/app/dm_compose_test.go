package app

import (
	"errors"
	"testing"

	"douyin/internal/dy"
)

func TestSendDMPartsKeepsOnlyUnsentPart(t *testing.T) {
	ch := &dy.Chat{ID: "chat"}
	img := &draftImage{data: []byte("image"), fileName: "image.png", width: 12, height: 8}
	textCalls, imageCalls := 0, 0
	textSend := func(got *dy.Chat, text string) (dy.Message, error) {
		textCalls++
		if got != ch || text != "你好" {
			t.Fatalf("text send: chat=%p text=%q", got, text)
		}
		return dy.Message{Text: text, Mine: true}, nil
	}
	imageSend := func(got *dy.Chat, data []byte, name string, width, height int) (dy.Message, error) {
		imageCalls++
		if got != ch || string(data) != "image" || name != "image.png" || width != 12 || height != 8 {
			t.Fatalf("image send: chat=%p data=%q name=%q size=%dx%d", got, data, name, width, height)
		}
		if imageCalls == 1 {
			return dy.Message{}, errors.New("upload failed")
		}
		return dy.Message{Text: "[图片]", Mine: true}, nil
	}

	sent, remainingText, remainingImage, err := sendDMParts(ch, "你好", img, textSend, imageSend)
	if err == nil || len(sent) != 1 || sent[0].Text != "你好" || remainingText != "" || remainingImage != img {
		t.Fatalf("partial send: sent=%+v text=%q image=%p err=%v", sent, remainingText, remainingImage, err)
	}
	sent, remainingText, remainingImage, err = sendDMParts(ch, remainingText, remainingImage, textSend, imageSend)
	if err != nil || len(sent) != 1 || sent[0].Text != "[图片]" || remainingText != "" || remainingImage != nil || textCalls != 1 || imageCalls != 2 {
		t.Fatalf("retry: sent=%+v text=%q image=%p err=%v calls=%d/%d", sent, remainingText, remainingImage, err, textCalls, imageCalls)
	}
}

func TestRefreshDMsKeepsOpenChatAndDraft(t *testing.T) {
	d := &dms{open: 1, chats: []dy.Chat{{ID: "a"}, {ID: "b"}}}
	d.buf.Set("还没发送")
	d.image = &draftImage{fileName: "photo.png"}
	d.replaceChats([]dy.Chat{{ID: "b", Msgs: []dy.Message{{Text: "新消息"}}}, {ID: "a"}})
	if d.open != 0 || d.buf.String() != "还没发送" || d.image == nil || d.chats[0].Msgs[0].Text != "新消息" {
		t.Fatalf("refresh lost chat or draft: open=%d draft=%q image=%v chats=%+v", d.open, d.buf.String(), d.image, d.chats)
	}
	d.replaceChats([]dy.Chat{{ID: "a"}})
	if d.open != -1 || d.buf.String() != "" || d.image != nil {
		t.Fatalf("removed chat kept draft: open=%d draft=%q image=%v", d.open, d.buf.String(), d.image)
	}
}
