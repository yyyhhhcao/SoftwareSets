package dy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Read receipts use ordinary conversation indexes, never send acknowledgement
// or timestamps. The per-message privacy policy must also permit disclosure.
// Protocol reference: https://github.com/zhinjs/douyin-im/tree/master/src/services/im
func (c *Client) ChatReadReceipts(ch Chat) (map[uint64]bool, error) {
	if ch.Group || ch.PeerUID == 0 || c.web == nil {
		return nil, errors.New("read receipts unavailable")
	}
	body := pb(nil).uint(1, ch.ShortID).uint(2, uint64(ch.Type)).str(3, ch.ID)
	raw, err := c.imCall("/v3/conversation/get_read_index", 2000, body)
	if err != nil {
		return nil, err
	}
	index, known, err := peerReadIndex(raw, ch.PeerUID)
	if err != nil || !known || index > math.MaxInt64 {
		return nil, errors.New("read cursor unavailable")
	}
	raw, err = c.imCall("/v3/conversation/get_min_index", 2001, body)
	if err != nil {
		return nil, err
	}
	minimum, known, err := peerReadIndex(raw, ch.PeerUID)
	if err != nil || !known {
		return nil, errors.New("minimum cursor unavailable")
	}
	// The protocol uses signed int64 cursors; negative minimums encode an
	// absolute lower bound. Reject the unrepresentable INT64_MIN sentinel.
	if minimum == 1<<63 {
		return nil, errors.New("invalid minimum cursor")
	}
	if minimum > math.MaxInt64 {
		minimum = uint64(-int64(minimum))
	}
	type query struct {
		ID           uint64 `json:"msg_id"`
		Conversation string `json:"conv_id"`
		Short        uint64 `json:"conv_short_id"`
		Created      int64  `json:"create_time"`
		Type         int    `json:"conv_type"`
	}
	queries := []query{}
	for _, m := range ch.Msgs {
		if m.Mine && !m.Tip && m.ServerID != 0 && m.Index > 0 && m.Index >= minimum && m.Index <= index {
			queries = append(queries, query{m.ServerID, ch.ID, ch.ShortID, m.Time.UnixMilli(), ch.Type})
		}
	}
	out := map[uint64]bool{}
	for start := 0; start < len(queries); start += 50 {
		payload, _ := json.Marshal(map[string]any{"source": "msg_tab", "is_retry": false, "msg_ids": queries[start:min(start+50, len(queries))]})
		encoded, _ := json.Marshal(string(payload))
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		response, e := c.web.Eval(ctx, `const r=await fetch("https://www.douyin.com/aweme/v1/im_communication/msg_read_switch/?aid=6383&device_platform=webapp",{method:"POST",credentials:"include",headers:{"Content-Type":"application/json;charset=utf-8","bgint_json_parser":"2"},body:`+string(encoded)+`}); if(!r.ok) throw new Error("read privacy HTTP "+r.status); return await r.text();`)
		cancel()
		if e != nil {
			return nil, e
		}
		var text string
		if e = json.Unmarshal(response, &text); e != nil {
			return nil, e
		}
		allowed, e := allowedReadMessages([]byte(text), ch.PeerUID)
		if e != nil {
			return nil, e
		}
		for _, q := range queries[start:min(start+50, len(queries))] {
			if allowed[q.ID] {
				out[q.ID] = true
			}
		}
	}
	return out, nil
}

func peerReadIndex(raw []byte, peer uint64) (uint64, bool, error) {
	fs, err := fields(raw)
	if err != nil {
		return 0, false, err
	}
	for _, f := range fs {
		if f.n != 1 {
			continue
		}
		parts, e := fields(f.raw)
		if e != nil {
			return 0, false, e
		}
		var uid, index uint64
		known := false
		for _, p := range parts {
			if p.n == 1 {
				uid = p.v
			}
			if p.n == 3 {
				index = p.v
				known = true
			}
		}
		if uid == peer {
			return index, known, nil
		}
	}
	return 0, false, nil
}
func allowedReadMessages(raw []byte, peer uint64) (map[uint64]bool, error) {
	var r struct {
		Status   int  `json:"status_code"`
		Switch   *int `json:"current_user_switch"`
		Messages []struct {
			ID      uint64 `json:"msg_id"`
			Error   *int   `json:"err_code"`
			On, Off []uint64
		} `json:"msg_ids_resp"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	out := map[uint64]bool{}
	if r.Status != 0 || r.Switch == nil || *r.Switch == -1 {
		return out, errors.New("read status hidden or unavailable")
	}
	for _, m := range r.Messages {
		if m.Error != nil && *m.Error == 0 && !slices.Contains(m.Off, peer) && (len(m.On) == 0 || slices.Contains(m.On, peer)) {
			out[m.ID] = true
		}
	}
	return out, nil
}

// MarkChatRead acknowledges only messages actually opened in this app.
func (c *Client) MarkChatRead(ch Chat) error {
	if c.web == nil {
		return errors.New("read acknowledgement requires signed page")
	}
	var latest Message
	for _, m := range ch.Msgs {
		if !m.Tip && m.Index <= math.MaxInt64 && m.Index > latest.Index {
			latest = m
		}
	}
	if latest.Index == 0 {
		return nil
	}
	body := pb(nil).str(1, ch.ID).uint(2, ch.ShortID).uint(3, uint64(ch.Type)).uint(4, latest.Index).uint(7, latest.IndexV2).str(9, ch.Ticket).uint(10, latest.ServerID)
	raw, err := c.imPostViaWeb("/v1/conversation/mark_read", c.imEnvelope(604, body))
	if err != nil {
		return err
	}
	err = readAcknowledgement(raw)
	if err != nil {
		return fmt.Errorf("mark read: %w", err)
	}
	return nil
}

// Command 604 has no response body. Only an explicit successful envelope
// acknowledges a read; HTTP 200 alone does not.
func readAcknowledgement(raw []byte) error {
	fs, err := fields(raw)
	if err != nil {
		return err
	}
	var status uint64
	var message string
	known := false
	for _, f := range fs {
		switch f.n {
		case 3:
			status, known = f.v, true
		case 4:
			message = string(f.raw)
		}
	}
	if !known || status != 0 {
		return fmt.Errorf("read acknowledgement unavailable: status %d %s", status, message)
	}
	return nil
}
