package dy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReadReceiptsRequirePeerCursorAndPrivacy(t *testing.T) {
	const id uint64 = 9007199254740993
	for _, tc := range []struct {
		name, policy string
		want         bool
	}{
		{"allowed", `{"current_user_switch":0,"msg_ids_resp":[{"msg_id":9007199254740993,"err_code":0,"on":[42]}]}`, true},
		{"disabled", `{"current_user_switch":-1,"msg_ids_resp":[{"msg_id":9007199254740993,"err_code":0}]}`, false},
		{"hidden", `{"current_user_switch":0,"msg_ids_resp":[{"msg_id":9007199254740993,"err_code":0,"off":[42]}]}`, false},
		{"missing policy", `{"current_user_switch":0}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.policy)
			web := &fakeWeb{replies: []string{string(raw)}}
			c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
				cmd, index := 2000, uint64(12)
				if strings.HasSuffix(r.URL.Path, "get_min_index") {
					cmd, index = 2001, 10
				}
				imTestRequest(t, r, cmd)
				reply := imTestReply(cmd, pb(nil).bytes(1, pb(nil).uint(1, 42).uint(3, index)))
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(reply))}, nil
			})}}
			c.login.Store(&login{cookie: "sessionid=test"})
			c.SetWeb(web)
			ch := Chat{ID: "chat", ShortID: 1, Type: 1, PeerUID: 42, Msgs: []Message{
				{Mine: true, ServerID: id, Index: 11, Time: time.Unix(100, 0)},
				{Mine: true, ServerID: 2, Index: 9},  // before peer's retained history
				{Mine: true, ServerID: 3, Index: 13}, // after peer's read cursor
				{Mine: false, ServerID: 4, Index: 11},
			}}
			got, _ := c.ChatReadReceipts(ch)
			if got[id] != tc.want || got[2] || got[3] || got[4] {
				t.Fatalf("receipts=%v", got)
			}
			if len(web.scripts) != 1 || !strings.Contains(web.scripts[0], "9007199254740993") {
				t.Fatal("lost exact message ID")
			}
		})
	}
}

func TestPeerReadIndexDoesNotUseOtherPeersOrV2(t *testing.T) {
	raw := pb(nil).bytes(1, pb(nil).uint(1, 1).uint(3, 100)).bytes(1, pb(nil).uint(1, 42).uint(4, 200))
	if _, known, err := peerReadIndex(raw, 42); err != nil || known {
		t.Fatalf("v2 mistaken for ordinary index: %v %v", known, err)
	}
	if _, known, err := peerReadIndex(raw, 99); err != nil || known {
		t.Fatalf("missing peer: %v %v", known, err)
	}
}

func TestMarkChatReadUsesLatestMessageAndSignedPage(t *testing.T) {
	web := &fakeWeb{replies: []string{`{"http":200,"b64":"` + base64.StdEncoding.EncodeToString(pb(nil).uint(3, 0).str(4, "OK")) + `"}`}}
	c := &Client{}
	c.SetWeb(web)
	err := c.MarkChatRead(Chat{ID: "chat", ShortID: 8, Type: 1, Ticket: "ticket", Msgs: []Message{
		{ServerID: 101, Index: 5, IndexV2: 50}, {ServerID: 102, Index: 6, IndexV2: 60}, {Tip: true, ServerID: 103, Index: 7},
	}})
	if err != nil {
		t.Fatal(err)
	}
	script := web.scripts[0]
	if !strings.Contains(script, "/v1/conversation/mark_read") {
		t.Fatal("wrong endpoint")
	}
	raw, _, _ := strings.Cut(strings.TrimPrefix(script, "const b64 = "), ";")
	var encoded string
	if err = json.Unmarshal([]byte(raw), &encoded); err != nil {
		t.Fatal(err)
	}
	envelope, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest("POST", "https://example.test", bytes.NewReader(envelope))
	fs, err := fields(imTestRequest(t, request, 604))
	if err != nil {
		t.Fatal(err)
	}
	nums := map[int]uint64{}
	texts := map[int]string{}
	for _, f := range fs {
		nums[f.n] = f.v
		texts[f.n] = string(f.raw)
	}
	if nums[2] != 8 || nums[3] != 1 || nums[4] != 6 || nums[7] != 60 || nums[10] != 102 || texts[1] != "chat" || texts[9] != "ticket" {
		t.Fatalf("bad read acknowledgement: %v %v", nums, texts)
	}
}

func TestReadAcknowledgementRejectsMissingOrFailedStatus(t *testing.T) {
	for _, raw := range [][]byte{nil, pb(nil).str(4, "OK"), pb(nil).uint(3, 1), pb(nil).uint(3, 1).bytes(6, pb(nil).bytes(604, nil))} {
		if readAcknowledgement(raw) == nil {
			t.Fatal("accepted absent or failed acknowledgement")
		}
	}
}
