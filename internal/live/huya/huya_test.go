package huya

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"douyin/internal/live"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBuildAnticodeVectorsFromCryptoRS(t *testing.T) {
	rawBytes := []byte{0xfb, 0xef, 0xbe, '_', '$', '0'}
	fmPadded := base64.StdEncoding.EncodeToString(rawBytes)
	if !strings.Contains(fmPadded, "+") {
		t.Fatalf("expected '+' in base64 %q", fmPadded)
	}
	fmEscapedPlus := strings.ReplaceAll(fmPadded, "+", "%2B")
	rawSingle := fmt.Sprintf(
		"wsSecret=old&amp;fm=%s&ctype=huya_pc_exe&ctype=override_ignored&fs=bgct&t=102",
		fmEscapedPlus,
	)
	outSingle := BuildAnticode("teststream", rawSingle, "2000", "", 1_700_000_000_000, 12345)

	if !strings.Contains(outSingle, "ctype=huya_pc_exe") {
		t.Fatalf("duplicate ctype must keep first occurrence, got %q", outSingle)
	}
	if strings.Contains(outSingle, "wsSecret=old") {
		t.Fatalf("wsSecret should be recomputed from fm, got %q", outSingle)
	}
	if !strings.Contains(outSingle, "sv=2401090219") || !strings.Contains(outSingle, "codec=264") || !strings.Contains(outSingle, "ratio=2000") {
		t.Fatalf("missing expected params in %q", outSingle)
	}

	valsSingle, err := url.ParseQuery(outSingle)
	if err != nil {
		t.Fatalf("ParseQuery: %v", err)
	}
	uid := "1460000012345"
	seqid := "3160000012345"
	wsTime := fmt.Sprintf("%x", int64(1_700_000_000)+21600)
	ssSum := md5.Sum([]byte(seqid + "|huya_pc_exe|102"))
	ssHex := hex.EncodeToString(ssSum[:])
	wantSecretSum := md5.Sum([]byte("\uFFFD\uFFFD_" + uid + "_teststream_" + ssHex + "_" + wsTime))
	wantSecret := hex.EncodeToString(wantSecretSum[:])
	if valsSingle.Get("wsSecret") != wantSecret {
		t.Fatalf("wsSecret = %q, want %q", valsSingle.Get("wsSecret"), wantSecret)
	}

	rawDouble := fmt.Sprintf(
		"wsSecret=old&fm=%s&ctype=huya_pc_exe&fs=bgct&t=102",
		strings.ReplaceAll(fmPadded, "+", "%252B"),
	)
	outDouble := BuildAnticode("teststream", rawDouble, "2000", "264", 1_700_000_000_000, 12345)
	if outSingle != outDouble {
		t.Fatalf("double-escaped mismatch:\nsingle=%s\ndouble=%s", outSingle, outDouble)
	}

	padded := base64.StdEncoding.EncodeToString([]byte("DWq8BcJ3h6DJt6TY_$0_$1"))
	unpadded := strings.TrimRight(padded, "=")
	if padded == unpadded {
		t.Fatal("expected padded != unpadded")
	}
	outP := BuildAnticode("s1", "fm="+padded+"&ctype=huya_live&t=100", "0", "265", 1_700_000_000_000, 99)
	outU := BuildAnticode("s1", "fm="+unpadded+"&ctype=huya_live&t=100", "", "265", 1_700_000_000_000, 99)
	if outP != outU {
		t.Fatalf("unpadded base64 mismatch:\npadded  =%s\nunpadded=%s", outP, outU)
	}
	if strings.Contains(outP, "ratio=") || !strings.Contains(outP, "codec=265") {
		t.Fatalf("expected ratio omitted and codec=265 in %q", outP)
	}
}

func buildTestHuyaZlibPacket(cmd int64, nick, text string, color int64, compress bool) []byte {
	var userStruct []byte
	userStruct = TarsWriteStr(userStruct, 2, nick)
	userStruct = TarsWriteHead(userStruct, 11, 0)

	var fmtStruct []byte
	fmtStruct = TarsWriteInt(fmtStruct, 0, color)
	fmtStruct = TarsWriteHead(fmtStruct, 11, 0)

	var notice []byte
	notice = TarsWriteHead(notice, 10, 0)
	notice = append(notice, userStruct...)
	notice = TarsWriteStr(notice, 3, text)
	notice = TarsWriteHead(notice, 10, 6)
	notice = append(notice, fmtStruct...)

	payload := notice
	protoType := int64(0)
	if compress {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		_, _ = zw.Write(notice)
		_ = zw.Close()
		payload = zbuf.Bytes()
		protoType = 1
	}

	var push []byte
	push = TarsWriteInt(push, 1, 1400)
	push = TarsWriteBytes(push, 2, payload)
	push = TarsWriteInt(push, 4, protoType)

	var outer []byte
	outer = TarsWriteInt(outer, 0, cmd)
	outer = TarsWriteBytes(outer, 1, push)
	return outer
}

func TestTarsZlibCodecAndSafetyBounds(t *testing.T) {
	pkt := buildTestHuyaZlibPacket(7, "虎牙水友", "Go Tars 解码成功", 0x38bdf8, true)
	msgs := DecodeFrame(pkt)
	if len(msgs) != 1 {
		t.Fatalf("len(msgs) = %d, want 1", len(msgs))
	}
	if msgs[0].User != "虎牙水友" || msgs[0].Text != "Go Tars 解码成功" || msgs[0].Color != 0x38bdf8 {
		t.Fatalf("unexpected decoded msg: %+v", msgs[0])
	}

	pkt22 := buildTestHuyaZlibPacket(22, "  观众B  ", "  666   \n\t 777  ", 0xffffff, false)
	msgs22 := DecodeFrame(pkt22)
	if len(msgs22) != 1 || msgs22[0].User != "观众B" || msgs22[0].Text != "666 777" || msgs22[0].Color != 0 {
		t.Fatalf("unexpected cmd=22 msg: %+v", msgs22)
	}

	sysPkt := buildTestHuyaZlibPacket(7, "系统消息", "绿色直播间公告", 0xff0000, true)
	if got := DecodeFrame(sysPkt); len(got) != 0 {
		t.Fatalf("expected 系统消息 to be dropped, got %+v", got)
	}

	var badPush []byte
	badPush = TarsWriteInt(badPush, 1, 1400)
	badPush = TarsWriteBytes(badPush, 2, []byte{0x78, 0x9c, 0xff, 0xff})
	badPush = TarsWriteInt(badPush, 4, 1)
	var badOuter []byte
	badOuter = TarsWriteInt(badOuter, 0, 7)
	badOuter = TarsWriteBytes(badOuter, 1, badPush)
	if got := DecodeFrame(badOuter); len(got) != 0 {
		t.Fatalf("expected corrupted zlib packet to be dropped, got %+v", got)
	}

	var bombRaw bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&bombRaw, zlib.BestCompression)
	zeros := make([]byte, 64<<10)
	for written := 0; written < MaxDecompressedBytes+(128<<10); written += len(zeros) {
		_, _ = zw.Write(zeros)
	}
	_ = zw.Close()
	var bombPush []byte
	bombPush = TarsWriteInt(bombPush, 1, 1400)
	bombPush = TarsWriteBytes(bombPush, 2, bombRaw.Bytes())
	bombPush = TarsWriteInt(bombPush, 4, 1)
	var bombOuter []byte
	bombOuter = TarsWriteInt(bombOuter, 0, 7)
	bombOuter = TarsWriteBytes(bombOuter, 1, bombPush)
	if got := DecodeFrame(bombOuter); len(got) != 0 {
		t.Fatalf("expected >4MiB zlib bomb to be rejected, got %d msgs", len(got))
	}

	var deep []byte
	for i := 0; i < MaxTarsDepth+5; i++ {
		deep = TarsWriteHead(deep, 10, 0)
	}
	for i := 0; i < MaxTarsDepth+5; i++ {
		deep = TarsWriteHead(deep, 11, 0)
	}
	if got := DecodeFrame(deep); len(got) != 0 {
		t.Fatalf("expected deep struct to reject cleanly")
	}

	var hugeList []byte
	hugeList = TarsWriteHead(hugeList, 9, 5)
	hugeList = TarsWriteInt(hugeList, 0, MaxTarsCollectionLen+1)
	if got := DecodeFrame(hugeList); len(got) != 0 {
		t.Fatalf("expected oversized list to reject cleanly")
	}

	var hugeStr []byte
	hugeStr = TarsWriteHead(hugeStr, 7, 3)
	hugeStr = binary.BigEndian.AppendUint32(hugeStr, 0xffff_fffe)
	hugeStr = append(hugeStr, "abc"...)
	if got := DecodeFrame(hugeStr); len(got) != 0 {
		t.Fatalf("expected overflow str4 to reject cleanly")
	}
}

func intPtr(v int) *int { return &v }

func makeTestCDN(name, cdnType string) huyaStreamInfo {
	fm := "fm=" + url.QueryEscape(base64.StdEncoding.EncodeToString([]byte("test_$0_$1_$2_$3")))
	return huyaStreamInfo{
		CdnType:      cdnType,
		StreamName:   name,
		FlvURL:       "http://stream.example.test/live",
		FlvURLSuffix: "flv",
		FlvAntiCode:  fm,
		HlsURL:       "http://stream.example.test/live",
		HlsURLSuffix: "m3u8",
		HlsAntiCode:  fm,
	}
}

func defaultMobileRates() []huyaBitRate {
	return []huyaBitRate{
		{BitRate: 8000, DisplayName: "蓝光8M"},
		{BitRate: 4000, DisplayName: "蓝光4M"},
		{BitRate: 2000, DisplayName: "超清"},
	}
}

func defaultDesktopRates() []huyaBitRate {
	out := []huyaBitRate{
		{BitRate: 0, DisplayName: "蓝光30M", CodecType: intPtr(0), HEVCBitRate: intPtr(0)},
		{BitRate: 20000, DisplayName: "蓝光20M", CodecType: intPtr(0), HEVCBitRate: intPtr(-1)},
	}
	return append(out, defaultMobileRates()...)
}

func buildMobileResponseJSON(rates []huyaBitRate, liveStatus string) string {
	payload := map[string]any{
		"data": map[string]any{
			"liveStatus":  liveStatus,
			"profileInfo": map[string]any{"nick": "DANK1NG", "uid": 998877},
			"liveData":    map[string]any{"introduction": "test room", "gameFullName": "CS2", "uid": "998877"},
			"stream": map[string]any{
				"baseSteamInfoList": []huyaStreamInfo{makeTestCDN("mobile-imgplus", "AL")},
				"flv":               map[string]any{"rateArray": rates},
			},
		},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

func buildDesktopPageHTML(rates []huyaBitRate, cdns []huyaStreamInfo) string {
	streamObj := map[string]any{
		"data": []map[string]any{
			{
				"gameLiveInfo":       map[string]any{"introduction": `title with } and "quotes"`},
				"gameStreamInfoList": cdns,
			},
		},
		"vMultiStreamInfo": rates,
	}
	b, _ := json.MarshalIndent(streamObj, "", "  ")
	return fmt.Sprintf(`<script>var hyPlayerConfig = { html5: 1, stream: %s }; throw new Error('page scripts must not run');</script>`, string(b))
}

type mockHuyaEnv struct {
	provider     *Provider
	desktopCalls []*http.Request
}

func newMockHuyaProvider(
	t *testing.T,
	mobileJSON string,
	desktopHTML string,
	desktopStatus int,
	desktopErr error,
	cookie string,
) *mockHuyaEnv {
	t.Helper()
	if mobileJSON == "" {
		mobileJSON = buildMobileResponseJSON(defaultMobileRates(), "ON")
	}
	if desktopStatus == 0 {
		desktopStatus = http.StatusOK
	}
	env := &mockHuyaEnv{}
	var mu sync.Mutex

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.HasPrefix(u, "https://mp.huya.com/cache.php?"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(mobileJSON)),
				}, nil
			case strings.HasPrefix(u, "https://www.huya.com/"):
				mu.Lock()
				env.desktopCalls = append(env.desktopCalls, req.Clone(req.Context()))
				mu.Unlock()
				if desktopErr != nil {
					return nil, desktopErr
				}
				return &http.Response{
					StatusCode: desktopStatus,
					Header:     http.Header{"Content-Type": {"text/html"}},
					Body:       io.NopCloser(strings.NewReader(desktopHTML)),
				}, nil
			case strings.HasPrefix(u, "https://m.huya.com/"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/html"}},
					Body:       io.NopCloser(strings.NewReader(`<script>window.HNF_GLOBAL_INIT = {"lProfileRoom": 10188}</script>`)),
				}, nil
			default:
				t.Fatalf("unexpected request url: %s", u)
				return nil, nil
			}
		}),
	}
	env.provider = NewProvider(client, func() string { return cookie })
	env.provider.nowFunc = func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	env.provider.randFunc = func() uint32 { return 12345 }
	return env
}

func activeQuality(qs []live.Quality) live.Quality {
	for _, q := range qs {
		if q.Active {
			return q
		}
	}
	return live.Quality{}
}

func activeLine(ls []live.Line) live.Line {
	for _, l := range ls {
		if l.Active {
			return l
		}
	}
	return live.Line{}
}

func TestHuyaStreamDesktopConfigAndLoginCookie(t *testing.T) {
	desktop := buildDesktopPageHTML(defaultDesktopRates(), []huyaStreamInfo{makeTestCDN("test-stream-imgplus", "AL")})
	env := newMockHuyaProvider(t, "", desktop, 200, nil, "yyuid=12345; udb_biztoken=abc")

	plan, err := env.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	if plan.State != live.StateLive || plan.Anchor != "DANK1NG" || plan.Category != "CS2" {
		t.Fatalf("unexpected plan metadata: %+v", plan)
	}

	wantRates := defaultDesktopRates()
	if len(plan.Qualities) != len(wantRates) {
		t.Fatalf("len(Qualities) = %d, want %d", len(plan.Qualities), len(wantRates))
	}
	for i, r := range wantRates {
		if plan.Qualities[i].ID != fmt.Sprintf("%d", r.BitRate) || plan.Qualities[i].Label != r.DisplayName {
			t.Fatalf("quality[%d] = %+v, want id=%d label=%s", i, plan.Qualities[i], r.BitRate, r.DisplayName)
		}
	}
	if activeQuality(plan.Qualities).Label != "蓝光30M" {
		t.Fatalf("active quality = %+v", activeQuality(plan.Qualities))
	}

	if len(env.desktopCalls) != 1 || env.desktopCalls[0].URL.String() != "https://www.huya.com/10188" {
		t.Fatalf("unexpected desktop calls: %v", env.desktopCalls)
	}
	if !strings.Contains(env.desktopCalls[0].Header.Get("User-Agent"), "Windows NT") {
		t.Fatalf("expected desktop UA, got %q", env.desktopCalls[0].Header.Get("User-Agent"))
	}
	if env.desktopCalls[0].Header.Get("Cookie") != "yyuid=12345; udb_biztoken=abc" {
		t.Fatalf("expected cookie forwarded, got %q", env.desktopCalls[0].Header.Get("Cookie"))
	}

	flvU, _ := url.Parse(plan.FlvURL)
	hlsU, _ := url.Parse(plan.HlsURL)
	if flvU.Scheme != "https" || flvU.Path != "/live/test-stream.flv" {
		t.Fatalf("flvURL = %q", plan.FlvURL)
	}
	if hlsU.Scheme != "https" || hlsU.Path != "/live/test-stream.m3u8" {
		t.Fatalf("hlsURL = %q", plan.HlsURL)
	}
	if flvU.Query().Has("ratio") {
		t.Fatalf("origin quality 0 must omit ratio, got %q", plan.FlvURL)
	}
}

func TestHuyaStreamManual20MAndCDNSelection(t *testing.T) {
	desktop := buildDesktopPageHTML(defaultDesktopRates(), []huyaStreamInfo{
		makeTestCDN("test-stream-imgplus", "AL"),
		makeTestCDN("backup-imgplus", "TX"),
	})
	env := newMockHuyaProvider(t, "", desktop, 200, nil, "")

	plan, err := env.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		QualityID:   "20000",
		LineID:      "TX",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	if activeQuality(plan.Qualities).ID != "20000" {
		t.Fatalf("active quality = %+v", activeQuality(plan.Qualities))
	}
	if activeLine(plan.Lines).ID != "TX" || activeLine(plan.Lines).Label != "腾讯主线" {
		t.Fatalf("active line = %+v", activeLine(plan.Lines))
	}
	for _, rawU := range []string{plan.FlvURL, plan.HlsURL} {
		u, err := url.Parse(rawU)
		if err != nil {
			t.Fatalf("parse url %q: %v", rawU, err)
		}
		if !strings.Contains(u.Path, "backup-imgplus.") {
			t.Fatalf("expected backup-imgplus in %q", u.Path)
		}
		if u.Query().Get("ratio") != "20000" || u.Query().Get("codec") != "264" {
			t.Fatalf("unexpected query in %q", rawU)
		}
	}
}

func TestHuyaStreamHEVCAndFallbackRules(t *testing.T) {
	desktop := buildDesktopPageHTML(defaultDesktopRates(), []huyaStreamInfo{makeTestCDN("test-stream-imgplus", "AL")})
	env := newMockHuyaProvider(t, "", desktop, 200, nil, "")

	plan, err := env.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:     live.PlatformHuya,
		RoomID:       "10188",
		AutoHighest:  true,
		SupportsHEVC: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	flvU, _ := url.Parse(plan.FlvURL)
	fbU, _ := url.Parse(plan.FlvFallbackURL)
	hlsU, _ := url.Parse(plan.HlsURL)
	if flvU.Path != "/live/test-stream-imgplus.flv" || flvU.Query().Get("codec") != "265" || flvU.Query().Has("ratio") {
		t.Fatalf("unexpected HEVC FlvURL: %q", plan.FlvURL)
	}
	if fbU.Path != "/live/test-stream.flv" || fbU.Query().Get("codec") != "264" {
		t.Fatalf("unexpected FlvFallbackURL: %q", plan.FlvFallbackURL)
	}
	if hlsU.Query().Get("codec") != "264" {
		t.Fatalf("expected HlsURL codec=264, got %q", plan.HlsURL)
	}

	ratesWith6M := append(defaultDesktopRates(), huyaBitRate{
		BitRate:     6000,
		HEVCBitRate: intPtr(4000),
		DisplayName: "蓝光6M",
	})
	env6M := newMockHuyaProvider(t, "", buildDesktopPageHTML(ratesWith6M, []huyaStreamInfo{
		makeTestCDN("test-stream-imgplus", "AL"),
		makeTestCDN("backup-imgplus", "TX"),
	}), 200, nil, "")
	plan6M, err := env6M.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:     live.PlatformHuya,
		RoomID:       "10188",
		QualityID:    "6000",
		LineID:       "TX",
		AutoHighest:  true,
		SupportsHEVC: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream 6M: %v", err)
	}
	u6Flv, _ := url.Parse(plan6M.FlvURL)
	u6Fb, _ := url.Parse(plan6M.FlvFallbackURL)
	if u6Flv.Path != "/live/backup-imgplus.flv" || u6Flv.Query().Get("ratio") != "4000" || u6Flv.Query().Get("codec") != "265" {
		t.Fatalf("unexpected 6M HEVC FlvURL: %q", plan6M.FlvURL)
	}
	if u6Fb.Query().Get("ratio") != "6000" || u6Fb.Query().Get("codec") != "264" {
		t.Fatalf("unexpected 6M fallback URL: %q", plan6M.FlvFallbackURL)
	}

	for _, qid := range []string{"20000", "8000"} {
		res, err := env.provider.ResolveStream(context.Background(), live.StreamRequest{
			Platform:     live.PlatformHuya,
			RoomID:       "10188",
			QualityID:    qid,
			AutoHighest:  true,
			SupportsHEVC: true,
		})
		if err != nil {
			t.Fatalf("ResolveStream(%s): %v", qid, err)
		}
		u, _ := url.Parse(res.FlvURL)
		if u.Query().Get("codec") != "264" || u.Query().Get("ratio") != qid || res.FlvFallbackURL != "" {
			t.Fatalf("qid %s should stay H.264 without fallback: flv=%q fb=%q", qid, res.FlvURL, res.FlvFallbackURL)
		}
	}

	envMobileOnly := newMockHuyaProvider(t, "", "", 200, nil, "")
	resMobile, err := envMobileOnly.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:     live.PlatformHuya,
		RoomID:       "10188",
		AutoHighest:  true,
		SupportsHEVC: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream mobile fallback: %v", err)
	}
	uMob, _ := url.Parse(resMobile.FlvURL)
	if uMob.Query().Get("codec") != "264" || resMobile.FlvFallbackURL != "" {
		t.Fatalf("mobile fallback guessed HEVC: flv=%q fb=%q", resMobile.FlvURL, resMobile.FlvFallbackURL)
	}
}

func TestHuyaStreamDeduplicationFallbackModesAndOffline(t *testing.T) {
	rates := append([]huyaBitRate{
		{BitRate: 14100, DisplayName: "2K HDR", CodecType: intPtr(1)},
	}, defaultDesktopRates()...)
	rates = append(rates, defaultDesktopRates()[1])
	env := newMockHuyaProvider(t, "", buildDesktopPageHTML(rates, []huyaStreamInfo{makeTestCDN("test-stream-imgplus", "AL")}), 200, nil, "")

	plan, err := env.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	if len(plan.Qualities) != len(defaultDesktopRates()) || plan.Qualities[0].Label != "蓝光30M" {
		t.Fatalf("unexpected filtered qualities: %+v", plan.Qualities)
	}

	planObs, _ := env.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		QualityID:   "30000",
		AutoHighest: true,
	})
	if activeQuality(planObs.Qualities).ID != "0" {
		t.Fatalf("expected fallback to 0, got %+v", activeQuality(planObs.Qualities))
	}

	planSecond, _ := env.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		AutoHighest: false,
	})
	if activeQuality(planSecond.Qualities).ID != "20000" {
		t.Fatalf("expected second tier 20000, got %+v", activeQuality(planSecond.Qualities))
	}

	failureCases := []struct {
		name   string
		html   string
		status int
		err    error
	}{
		{name: "network failure", err: io.ErrUnexpectedEOF},
		{name: "HTTP 503", status: http.StatusServiceUnavailable},
		{name: "missing config", html: "<html>unavailable</html>"},
		{name: "malformed JSON", html: "var hyPlayerConfig = { stream: { invalid } };"},
		{name: "empty rates", html: buildDesktopPageHTML([]huyaBitRate{}, []huyaStreamInfo{makeTestCDN("x", "AL")})},
		{name: "empty CDNs", html: buildDesktopPageHTML(defaultDesktopRates(), []huyaStreamInfo{})},
	}
	for _, fc := range failureCases {
		t.Run(fc.name, func(t *testing.T) {
			fenv := newMockHuyaProvider(t, "", fc.html, fc.status, fc.err, "")
			res, err := fenv.provider.ResolveStream(context.Background(), live.StreamRequest{
				Platform:    live.PlatformHuya,
				RoomID:      "10188",
				AutoHighest: true,
			})
			if err != nil {
				t.Fatalf("ResolveStream error: %v", err)
			}
			u, _ := url.Parse(res.FlvURL)
			if res.Qualities[0].Label != "原画" || len(res.Qualities) != len(defaultMobileRates())+1 || u.Path != "/live/mobile.flv" {
				t.Fatalf("unexpected fallback result: qualities=%+v path=%q", res.Qualities, u.Path)
			}
		})
	}

	lowBitrateMobile := buildMobileResponseJSON([]huyaBitRate{{BitRate: 2000, DisplayName: "超清"}}, "ON")
	envLow := newMockHuyaProvider(t, lowBitrateMobile, "", 200, nil, "")
	resLow, err := envLow.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream low bitrate: %v", err)
	}
	uLow, _ := url.Parse(resLow.FlvURL)
	if uLow.Path != "/live/mobile-imgplus.flv" {
		t.Fatalf("expected /live/mobile-imgplus.flv, got %q", uLow.Path)
	}

	offMobile := buildMobileResponseJSON(nil, "OFF")
	envOff := newMockHuyaProvider(t, offMobile, desktopPageShouldNotRun(), 200, nil, "")
	resOff, err := envOff.provider.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformHuya,
		RoomID:      "10188",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream offline: %v", err)
	}
	if resOff.State != live.StateOffline || len(resOff.Qualities) != 0 || len(envOff.desktopCalls) != 0 {
		t.Fatalf("unexpected offline result: state=%q qualities=%d desktopCalls=%d", resOff.State, len(resOff.Qualities), len(envOff.desktopCalls))
	}
}

func desktopPageShouldNotRun() string {
	return buildDesktopPageHTML(defaultDesktopRates(), []huyaStreamInfo{makeTestCDN("test-stream-imgplus", "AL")})
}

func TestVanitySlugCachingAndCheckStatus(t *testing.T) {
	var vanityHits atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://m.huya.com/dank1ng":
				vanityHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`<html>"lp": 10188</html>`)),
				}, nil
			case "https://mp.huya.com/cache.php?m=Live&do=profileRoom&roomid=10188":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(buildMobileResponseJSON(defaultMobileRates(), "REPLAY"))),
				}, nil
			default:
				t.Fatalf("unexpected url: %s", req.URL.String())
				return nil, nil
			}
		}),
	}
	p := NewProvider(client, nil)

	st1, err := p.CheckStatus(context.Background(), "dank1ng")
	if err != nil {
		t.Fatalf("CheckStatus 1: %v", err)
	}
	st2, err := p.CheckStatus(context.Background(), "dank1ng")
	if err != nil {
		t.Fatalf("CheckStatus 2: %v", err)
	}
	if vanityHits.Load() != 1 {
		t.Fatalf("expected vanity slug lookup cached (1 hit), got %d", vanityHits.Load())
	}
	if st1.RealRoomID != "10188" || st1.State != live.StateReplay || st2.Anchor != "DANK1NG" {
		t.Fatalf("unexpected RoomStatus: %+v", st1)
	}

	wantLabels := map[string]string{
		"AL":     "阿里主线",
		"TX":     "腾讯主线",
		"HW":     "华为线路",
		"HS":     "火山主线",
		"WS":     "网宿线路",
		"AL13":   "阿里备线",
		"TX15":   "腾讯备线",
		"HS24":   "火山备线",
		"HY":     "虎牙自建",
		"CUSTOM": "CUSTOM",
	}
	for k, want := range wantLabels {
		if got := CdnLabel(k); got != want {
			t.Fatalf("CdnLabel(%q) = %q, want %q", k, got, want)
		}
	}
}

func TestConnectDanmakuJoinHeartbeatAndReconnect(t *testing.T) {
	var connCount atomic.Int32
	joinCh := make(chan []byte, 4)
	hbCh := make(chan []byte, 4)

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()

		attempt := connCount.Add(1)
		_, joinBytes, err := c.Read(r.Context())
		if err != nil {
			return
		}
		select {
		case joinCh <- joinBytes:
		default:
		}

		if attempt == 1 {
			_ = c.Write(r.Context(), websocket.MessageBinary,
				buildTestHuyaZlibPacket(7, "水友1", "第一条弹幕", 0xff4d4f, true))
			_, hbBytes, err := c.Read(r.Context())
			if err == nil {
				select {
				case hbCh <- hbBytes:
				default:
				}
			}
			_ = c.Close(websocket.StatusGoingAway, "simulate drop")
			return
		}

		_ = c.Write(r.Context(), websocket.MessageBinary,
			buildTestHuyaZlibPacket(7, "系统消息", "被过滤", 0, true))
		_ = c.Write(r.Context(), websocket.MessageBinary,
			buildTestHuyaZlibPacket(22, "水友2", "重连后弹幕", 0x4ade80, true))
		<-r.Context().Done()
	}))
	defer wsSrv.Close()

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.HasPrefix(req.URL.String(), "https://mp.huya.com/cache.php?") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(buildMobileResponseJSON(defaultMobileRates(), "ON"))),
				}, nil
			}
			return http.DefaultTransport.RoundTrip(req)
		}),
	}

	p := NewProvider(httpClient, nil)
	p.wsURL = "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	p.heartbeatInterval = 15 * time.Millisecond
	p.backoffBase = 10 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	gotCh := make(chan live.DanmakuMsg, 4)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- p.ConnectDanmaku(ctx, "10188", func(m live.DanmakuMsg) {
			gotCh <- m
		})
	}()

	var m1, m2 live.DanmakuMsg
	select {
	case m1 = <-gotCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for first danmaku")
	}
	select {
	case m2 = <-gotCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for reconnected danmaku")
	}

	joinBytes := <-joinCh
	var joinFields tarsFields
	tarsReadFields(joinBytes, &joinFields)
	if cmd, _ := joinFields.getInt(0); cmd != 16 {
		t.Fatalf("join cmd = %d, want 16", cmd)
	}
	groupReq, _ := joinFields.getBytes(1)
	if !bytes.Contains(groupReq, []byte("live:998877")) || !bytes.Contains(groupReq, []byte("chat:998877")) {
		t.Fatalf("join payload missing live/chat topics: %x", groupReq)
	}

	hbBytes := <-hbCh
	var hbFields tarsFields
	tarsReadFields(hbBytes, &hbFields)
	if cmd, _ := hbFields.getInt(0); cmd != 1 {
		t.Fatalf("heartbeat cmd = %d, want 1", cmd)
	}

	if m1.User != "水友1" || m1.Text != "第一条弹幕" || m1.Color != 0xff4d4f {
		t.Fatalf("unexpected m1: %+v", m1)
	}
	if m2.User != "水友2" || m2.Text != "重连后弹幕" || m2.Color != 0x4ade80 {
		t.Fatalf("unexpected m2: %+v", m2)
	}

	cancel()
	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("ConnectDanmaku did not exit promptly after ctx cancel")
	}
}

var (
	benchAnticodeSink string
	benchDanmakuSink  []live.DanmakuMsg
)

func BenchmarkBuildAnticode(b *testing.B) {
	fm := url.QueryEscape(base64.StdEncoding.EncodeToString([]byte("DWq8BcJ3h6DJt6TY_$0_$1_$2_$3")))
	rawAnti := "wsSecret=deadbeef&wsTime=65432100&fm=" + fm + "&ctype=huya_pc_exe&fs=bgct&t=102"
	b.ReportAllocs()
	b.ResetTimer()
	var last string
	for i := 0; i < b.N; i++ {
		last = BuildAnticode("10188-teststream-imgplus", rawAnti, "20000", "265", 1_700_000_000_000+int64(i), uint32(i))
	}
	if len(last) == 0 {
		b.Fatal("empty anticode")
	}
	benchAnticodeSink = last
}

func BenchmarkDecodeHuyaTars(b *testing.B) {
	pkt := buildTestHuyaZlibPacket(7, "虎牙水友", "Rust Tars 对比 Go Tars 解码吞吐测试 666666", 0x38bdf8, true)
	b.SetBytes(int64(len(pkt)))
	b.ReportAllocs()
	b.ResetTimer()
	var msgs []live.DanmakuMsg
	for i := 0; i < b.N; i++ {
		msgs = DecodeFrameInto(pkt, msgs[:0])
		if len(msgs) != 1 {
			b.Fatalf("decoded %d msgs, want 1", len(msgs))
		}
	}
	benchDanmakuSink = msgs
}
