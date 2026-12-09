package dy

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Direct-message sending. The web IM SDK sends cmd 100 on
// imapi.douyin.com/v1/message/send, its body (field 8 -> 100) carrying the
// conversation and the message, as the reply's cmd 100 carries the server's
// message ID and its check. Sends go through the app's Douyin page when it
// is there, where the page's own security SDKs sign the request; without
// one they go straight with the session's cookies, as the reads do.

// MaxDMMessageChars is the longest text one direct message carries, as
// Douyin's own composer allows.
const MaxDMMessageChars = 2000

// imSend sends an IM envelope to /v1/message/send and returns the reply's
// raw body.
func (c *Client) imSend(req []byte) ([]byte, error) {
	if c.web != nil {
		return c.imSendViaWeb(req)
	}
	return c.imPost("/v1/message/send", req)
}

// imSendViaWeb posts req from the app's Douyin page, so the page's security
// SDKs (bdms, the ticket guard and x-tt-session-dtrait) sign it as they sign
// the web page's own sends. Sending the same body from Go with the session's
// cookies risks the login, which Douyin logs out on unsigned writes.
func (c *Client) imSendViaWeb(req []byte) ([]byte, error) {
	return c.imPostViaWeb("/v1/message/send", req)
}

func (c *Client) imPostViaWeb(path string, req []byte) ([]byte, error) {
	endpoint, _ := json.Marshal("https://imapi.douyin.com" + path)
	args, _ := json.Marshal(base64.StdEncoding.EncodeToString(req))
	js := `const b64 = ` + string(args) + `;
const bin = atob(b64);
const body = new Uint8Array(bin.length);
for (let i = 0; i < bin.length; i++) body[i] = bin.charCodeAt(i);
const r = await fetch(` + string(endpoint) + `, {
  method: "POST",
  credentials: "include",
  headers: { "Content-Type": "application/x-protobuf", "Accept": "application/x-protobuf" },
  body,
});
const buf = new Uint8Array(await r.arrayBuffer());
let s = "";
for (let i = 0; i < buf.length; i += 0x8000) s += String.fromCharCode.apply(null, buf.subarray(i, i + 0x8000));
return { http: r.status, b64: btoa(s) };`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := c.web.Eval(ctx, js)
	if err != nil {
		return nil, err
	}
	var r struct {
		HTTP int
		B64  string
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("dy: 私信页面返回的数据无法解析：%w", err)
	}
	if r.HTTP != 200 {
		return nil, fmt.Errorf("dy: 发送私信失败（HTTP %d）", r.HTTP)
	}
	out, err := base64.StdEncoding.DecodeString(r.B64)
	if err != nil {
		return nil, fmt.Errorf("dy: 私信回复无法解析：%w", err)
	}
	return out, nil
}

// clientMsgID is a new message's client-side ID, as the web page makes one:
// 32 lowercase hex digits.
func clientMsgID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprint(time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// ticket returns the conversation's ticket, reading a fresh one if it has
// none or the one it had has expired. A send needs it.
func (c *Client) ticket(ch *Chat) (string, error) {
	if ch.Ticket != "" {
		return ch.Ticket, nil
	}
	body := pb(nil).uint(1, 1).uint(2, uint64(ch.Type)).str(3, ch.ID)
	if ch.ShortID != 0 {
		body = body.uint(5, ch.ShortID)
	}
	b, err := c.imCall("/v1/conversation/get_ticket", 2005, body)
	if err != nil {
		return "", err
	}
	fs, err := fields(b)
	if err != nil {
		return "", err
	}
	for _, f := range fs {
		if f.n == 1 && len(f.raw) > 0 {
			ch.Ticket = string(f.raw)
			return ch.Ticket, nil
		}
	}
	return "", errors.New("dy: 抖音没有返回会话凭证")
}

// SendText sends text to the conversation as a direct message.
func (c *Client) SendText(ch *Chat, text string) (Message, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Message{}, errors.New("消息是空的")
	}
	if n := utf8.RuneCountInString(text); n > MaxDMMessageChars {
		return Message{}, fmt.Errorf("私信最多 %d 字，当前 %d 字", MaxDMMessageChars, n)
	}
	// The web page's own text message: a blue-text card (aweType 700), whose
	// richTextInfos carries the text it lays out.
	content, _ := json.Marshal(map[string]any{
		"text":                   text,
		"aweType":                700,
		"mention_users":          []string{},
		"richTextInfos":          []map[string]string{{"type": "text", "text": text}},
		"updateConversationTime": true,
	})
	m, err := c.sendDM(ch, string(content), 7)
	if err != nil {
		return Message{}, err
	}
	m.Text, m.Mine = text, true
	return m, nil
}

// SendImage uploads an image to Douyin's own image host and sends it to the
// conversation as an image message, which the receiver can open at full size.
func (c *Client) SendImage(ch *Chat, data []byte, fileName string, width, height int) (Message, error) {
	if len(data) == 0 {
		return Message{}, errors.New("图片是空的")
	}
	if fileName == "" {
		fileName = "image.jpg"
	}
	up, err := c.uploadDMImage(data, fileName)
	if err != nil {
		return Message{}, err
	}
	gif := strings.HasSuffix(strings.ToLower(fileName), ".gif")
	aweType := 2702
	if gif {
		aweType = 2703
	}
	content, _ := json.Marshal(map[string]any{
		"aweType": aweType,
		"resource_url": map[string]any{
			"oid":       up.URI,
			"skey":      up.Skey,
			"md5":       up.MD5,
			"data_size": len(data),
		},
		"md5":          up.MD5,
		"from_gallery": 1,
		"check_pics":   []string{},
	})
	m, err := c.sendDM(ch, string(content), 27)
	if err != nil {
		return Message{}, err
	}
	m.Text, m.Mine = "[图片]", true
	return m, nil
}

// sendDM sends one message body of type msgType and returns what the reply
// says of it. A send whose ticket Douyin no longer accepts (check 2) is
// retried once with a fresh ticket.
func (c *Client) sendDM(ch *Chat, content string, msgType int) (Message, error) {
	if ch == nil || ch.ID == "" {
		return Message{}, errors.New("没有选中的会话")
	}
	cid := clientMsgID()
	for attempt := range 2 {
		ticket, err := c.ticket(ch)
		if err != nil {
			return Message{}, err
		}
		now := c.now().UnixMilli()
		body := pb(nil).str(1, ch.ID).uint(2, uint64(ch.Type))
		if ch.ShortID != 0 {
			body = body.uint(3, ch.ShortID)
		}
		body = body.str(4, content)
		for _, kv := range [][2]string{
			{"s:client_message_id", cid},
			{"s:stime", fmt.Sprint(now)},
			{"s:mentioned_users", ""},
			{"a:enter_method", "click_message"},
			{"a:im_client_send_msg_time", fmt.Sprint(now)},
		} {
			body = body.bytes(5, pb(nil).str(1, kv[0]).str(2, kv[1]))
		}
		body = body.uint(6, uint64(msgType)).str(7, ticket).str(8, cid)
		reply, err := c.imSend(c.imEnvelope(100, body))
		if err != nil {
			return Message{}, err
		}
		rb, err := imReply("/v1/message/send", reply, 100)
		if err != nil {
			return Message{}, err
		}
		fs, _ := fields(rb)
		var status, check uint64
		var checkMsg string
		var serverID string
		for _, f := range fs {
			switch f.n {
			case 1:
				serverID = fmt.Sprint(f.v)
			case 3:
				status = f.v
			case 5:
				check = f.v
			case 6:
				checkMsg = string(f.raw)
			}
		}
		if check == 2 && attempt == 0 { // the ticket expired: renew it and go again
			ch.Ticket = ""
			continue
		}
		if status != 0 {
			if checkMsg != "" {
				return Message{}, fmt.Errorf("%s（%d）", checkMsg, check)
			}
			return Message{}, fmt.Errorf("发送失败（状态 %d）", status)
		}
		id, _ := strconv.ParseUint(serverID, 10, 64)
		return Message{Time: c.now(), ServerID: id}, nil
	}
	return Message{}, errors.New("发送失败：凭证已过期")
}
