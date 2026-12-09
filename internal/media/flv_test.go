package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The fixtures are 25 fps video, keyframes a second apart, with sound;
// avc_aac.flv, 8 s, has its keyframes indexed in its onMetaData:
//
//	ffmpeg -f lavfi -i testsrc2=size=128x72:rate=25 -f lavfi -i sine=frequency=440:sample_rate=44100 -t 8 -pix_fmt yuv420p \
//	  -c:v libx264 -profile:v main -bf 2 -g 25 -keyint_min 25 -sc_threshold 0 -b:v 20k -c:a aac -b:a 16k -ac 1 \
//	  -flvflags add_keyframe_index avc_aac.flv
//
// hevc_aac.flv, 4 s at 40k, takes libx265 (Enhanced RTMP's hvc1) and
// avc_mp3.flv, as long, libmp3lame; neither is indexed.

func readFLVFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "flv", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rewriteFLV gives b with each tag's data as edit returns it, the tag gone
// where edit returns nil.
func rewriteFLV(b []byte, edit func(kind byte, data []byte) []byte) []byte {
	hs := int(binary.BigEndian.Uint32(b[5:9]))
	out := append([]byte(nil), b[:hs+4]...)
	for p := hs + 4; p+11 <= len(b); {
		size := int(b[p+1])<<16 | int(b[p+2])<<8 | int(b[p+3])
		data := edit(b[p]&0x1f, b[p+11:p+11+size])
		if data != nil {
			h := append([]byte(nil), b[p:p+11]...)
			h[1], h[2], h[3] = byte(len(data)>>16), byte(len(data)>>8), byte(len(data))
			out = append(out, h...)
			out = append(out, data...)
			out = binary.BigEndian.AppendUint32(out, uint32(11+len(data)))
		}
		p += 11 + size + 4
	}
	return out
}

// legacyHEVC turns Enhanced RTMP's hvc1 tags into codec 12's, as Chinese
// CDNs send HEVC.
func legacyHEVC(kind byte, data []byte) []byte {
	if kind != flvTagVideo || data[0]&0x80 == 0 {
		return data
	}
	frameType, body := (data[0]>>4)&7, data[5:]
	switch data[0] & 0x0f {
	case 0:
		return append([]byte{frameType<<4 | 12, 0, 0, 0, 0}, body...)
	case 1:
		return append([]byte{frameType<<4 | 12, 1}, body...)
	case 3:
		return append([]byte{frameType<<4 | 12, 1, 0, 0, 0}, body...)
	}
	return nil
}

func noScript(kind byte, data []byte) []byte {
	if kind == flvTagScript {
		return nil
	}
	return data
}

// tsCounts counts the PES packets, one a frame, of a TS's video and audio,
// and tells the stream types its PMT declares.
func tsCounts(t *testing.T, ts []byte) (video, audio int, types []byte) {
	t.Helper()
	if len(ts) == 0 || len(ts)%tsPacketSize != 0 {
		t.Fatalf("TS of %d bytes", len(ts))
	}
	for p := 0; p < len(ts); p += tsPacketSize {
		pkt := ts[p : p+tsPacketSize]
		if pkt[0] != 0x47 {
			t.Fatalf("no sync byte at %d", p)
		}
		pid := uint16(pkt[1]&0x1f)<<8 | uint16(pkt[2])
		start := pkt[1]&0x40 != 0
		switch {
		case pid == tsPIDVideo && start:
			video++
		case pid == tsPIDAudio && start:
			audio++
		case pid == tsPIDPMT && start && types == nil:
			// pointer, table id, length(2), program(2), version, sections(2), PCR PID(2), info length(2)
			sec := pkt[5:]
			end := 3 + int(binary.BigEndian.Uint16(sec[1:3])&0x0fff) - 4
			for i := 12; i+5 <= end; i += 5 {
				types = append(types, sec[i])
			}
		}
	}
	return video, audio, types
}

var flvSegRe = regexp.MustCompile(`flv/\d+\.ts`)

func get(t *testing.T, u string) []byte {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", u, resp.StatusCode, b)
	}
	return b
}

// playFLV registers name, as served by serve, and returns its playlist once
// it is complete or has a segment matching more, and the frames and stream
// types of its segments.
func playFLV(t *testing.T, path string, serve http.HandlerFunc, vod bool, done func(playlist string) bool) (playlist string, video, audio int, types []byte) {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	pu, release, err := localProxy.register(context.Background(), srv.URL+path, nil, vod)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	if !strings.HasSuffix(pu, ".m3u8") {
		t.Fatalf("FLV served as %s", pu)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		playlist = string(get(t, pu))
		if done(playlist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("playlist never got there:\n%s", playlist)
		}
		time.Sleep(50 * time.Millisecond)
	}
	base := strings.TrimSuffix(pu, "stream.m3u8")
	for _, seg := range flvSegRe.FindAllString(playlist, -1) {
		v, a, ty := tsCounts(t, get(t, base+seg))
		video, audio = video+v, audio+a
		if types == nil {
			types = ty
		}
	}
	return playlist, video, audio, types
}

func ended(playlist string) bool { return strings.Contains(playlist, "#EXT-X-ENDLIST") }

// An FLV file whose server takes ranges plays as VOD HLS: laid out by its
// onMetaData's keyframes where it has them, else as it is read, every frame
// in a segment once.
func TestFLVFileServesEveryFrame(t *testing.T) {
	withHEVCToFMP4(t, false)
	indexed := readFLVFixture(t, "avc_aac.flv")
	for _, tc := range []struct {
		name         string
		file         []byte
		frames, segs int // segs: at least
		types        []byte
	}{
		{"indexed", indexed, 200, 2, []byte{tsStreamAVC, tsStreamAAC}},
		{"unindexed", rewriteFLV(indexed, noScript), 200, 2, []byte{tsStreamAVC, tsStreamAAC}},
		{"hevc", readFLVFixture(t, "hevc_aac.flv"), 100, 1, []byte{tsStreamHEVC, tsStreamAAC}},
		{"hevc codec 12", rewriteFLV(readFLVFixture(t, "hevc_aac.flv"), legacyHEVC), 100, 1, []byte{tsStreamHEVC, tsStreamAAC}},
		{"mp3", readFLVFixture(t, "avc_mp3.flv"), 100, 1, []byte{tsStreamAVC, tsStreamMP3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ranges atomic.Int32
			serve := func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "" {
					ranges.Add(1)
				}
				http.ServeContent(w, r, "v.flv", time.Time{}, bytes.NewReader(tc.file))
			}
			playlist, video, audio, types := playFLV(t, "/v.flv", serve, true, ended)
			if !strings.Contains(playlist, "#EXT-X-PLAYLIST-TYPE:VOD") {
				t.Fatalf("not VOD:\n%s", playlist)
			}
			var total float64
			infs := regexp.MustCompile(`#EXTINF:([\d.]+)`).FindAllStringSubmatch(playlist, -1)
			for _, m := range infs {
				d, _ := strconv.ParseFloat(m[1], 64)
				total += d
			}
			if want := float64(tc.frames) / 25; len(infs) < tc.segs || total < want-0.1 || total > want+0.2 {
				t.Fatalf("%d segments lasting %.2fs, want %d and %.2fs:\n%s", len(infs), total, tc.segs, want, playlist)
			}
			if video != tc.frames || audio == 0 || !bytes.Equal(types, tc.types) {
				t.Fatalf("%d video frames (want %d), %d audio PES, types % x (want % x)", video, tc.frames, audio, types, tc.types)
			}
			if ranges.Load() < 2 {
				t.Fatalf("segments not fetched by range: %d ranged requests", ranges.Load())
			}
		})
	}
}

func withHEVCToFMP4(t *testing.T, on bool) {
	was := enableHEVCToFMP4
	enableHEVCToFMP4 = on
	t.Cleanup(func() { enableHEVCToFMP4 = was })
}

// For AVPlayer, which plays HEVC in fMP4 and not in MPEG-TS, an HEVC FLV's
// segments (with AAC or MP3 audio) are fMP4 after an init segment.
func TestFLVHEVCAsFMP4(t *testing.T) {
	withHEVCToFMP4(t, true)
	hevcAAC := readFLVFixture(t, "hevc_aac.flv")
	hevcMP3 := mixFLVVideoAudio(hevcAAC, readFLVFixture(t, "avc_mp3.flv"))
	for _, tc := range []struct {
		name string
		file []byte
		oti  byte
	}{
		{"hevc_aac", hevcAAC, 0x40},
		{"hevc_mp3", hevcMP3, 0x6B},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.ServeContent(w, r, "v.flv", time.Time{}, bytes.NewReader(tc.file))
			}))
			defer srv.Close()
			pu, release, err := localProxy.register(context.Background(), srv.URL+"/v.flv", nil, true)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			var playlist string
			for deadline := time.Now().Add(10 * time.Second); !ended(playlist); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("never ended:\n%s", playlist)
				}
				playlist = string(get(t, pu))
			}
			base := strings.TrimSuffix(pu, "stream.m3u8")
			segs := regexp.MustCompile(`flv/\d+\.m4s`).FindAllString(playlist, -1)
			if !strings.Contains(playlist, `#EXT-X-MAP:URI="flv/init.mp4"`) || len(segs) == 0 {
				t.Fatalf("no fMP4:\n%s", playlist)
			}
			init := get(t, base+"flv/init.mp4")
			if !bytes.Equal(init[4:8], []byte("ftyp")) || !bytes.Contains(init, []byte("hvcC")) {
				t.Fatalf("init segment missing ftyp/hvcC: %x", init[:min(64, len(init))])
			}
			if tc.oti != 0x40 {
				if !bytes.Contains(init, []byte(".mp3")) {
					t.Fatalf("init segment missing .mp3 sample entry")
				}
			} else {
				if !bytes.Contains(init, []byte("mp4a")) {
					t.Fatalf("init segment missing mp4a box")
				}
				esdsIdx := bytes.Index(init, []byte("esds"))
				if esdsIdx < 0 || !bytes.Contains(init[esdsIdx:], []byte{0x04, 0x0D, tc.oti}) && !bytes.Contains(init[esdsIdx:], []byte{tc.oti, 0x15}) {
					t.Fatalf("esds missing objectTypeIndication 0x%02X", tc.oti)
				}
			}
			seg := get(t, base+segs[0])
			if !bytes.Contains(seg[:64], []byte("moof")) {
				t.Fatalf("segment begins % x", seg[:16])
			}
			runs := readFragment(t, seg)
			if len(runs[1].samples) == 0 || len(runs[2].samples) == 0 {
				t.Fatalf("expected both video (%d) and audio (%d) samples in %s", len(runs[1].samples), len(runs[2].samples), tc.name)
			}
		})
	}
}

// mixFLVVideoAudio combines video tags from vFile with audio tags from aFile,
// sorted by timestamp so tests can exercise HEVC+MP3 without extra binary fixtures.
func mixFLVVideoAudio(vFile, aFile []byte) []byte {
	head, vTags := flvTags(vFile)
	_, aTags := flvTags(aFile)
	var out []byte
	out = append(out, head...)
	var configs, frames []flvTag
	for _, tg := range vTags {
		kind := tg.raw[0] & 0x1f
		if kind != flvTagVideo {
			continue
		}
		if tg.config {
			configs = append(configs, tg)
		} else {
			frames = append(frames, tg)
		}
	}
	for _, tg := range aTags {
		kind := tg.raw[0] & 0x1f
		if kind != flvTagAudio {
			continue
		}
		if tg.config {
			configs = append(configs, tg)
		} else {
			frames = append(frames, tg)
		}
	}
	for _, tg := range configs {
		out = append(out, tg.raw...)
	}
	// Stable timestamp merge.
	vi, ai := 0, 0
	var vFrames, aFrames []flvTag
	for _, tg := range frames {
		if tg.raw[0]&0x1f == flvTagVideo {
			vFrames = append(vFrames, tg)
		} else {
			aFrames = append(aFrames, tg)
		}
	}
	for vi < len(vFrames) || ai < len(aFrames) {
		if ai >= len(aFrames) || (vi < len(vFrames) && vFrames[vi].ts <= aFrames[ai].ts) {
			out = append(out, vFrames[vi].raw...)
			vi++
		} else {
			out = append(out, aFrames[ai].raw...)
			ai++
		}
	}
	return out
}

// A live FLV with MP3 audio plays as short fMP4 fragments, and reconnects on
// stream drop with a discontinuity.
func TestFLVLiveReconnects(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	file := readFLVFixture(t, "avc_mp3.flv")
	w := watchLive(t, file, func(w *liveWatch) bool {
		for _, pl := range w.playlists {
			if strings.Contains(pl, "#EXT-X-DISCONTINUITY\n") {
				return true
			}
		}
		return false
	}, flvConn{0, 2500, 1000}, flvConn{1500, 4000, 1000})
	run, audio := w.video(t)
	if len(run.dts) == 0 || len(audio) == 0 {
		t.Fatalf("expected video (%d) and audio (%d) samples on MP3 live FLV", len(run.dts), len(audio))
	}
}

// What plays nowhere natively goes to an external player.
func TestFLVUnsupportedCodecNeedsExternalPlayer(t *testing.T) {
	t.Parallel()
	vp6 := rewriteFLV(readFLVFixture(t, "avc_aac.flv"), func(kind byte, data []byte) []byte {
		if kind == flvTagVideo {
			return append([]byte{data[0]&0xf0 | 4}, data[1:]...)
		}
		return data
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "v.flv", time.Time{}, bytes.NewReader(vp6))
	}))
	defer srv.Close()
	_, _, err := localProxy.register(context.Background(), srv.URL+"/v.flv", nil, true)
	if !errors.Is(err, ErrNeedsExternalPlayer) || !strings.Contains(err.Error(), "VP6") {
		t.Fatalf("VP6 FLV: %v", err)
	}
}

// annexBJoin prefixes NALUs with alternating 4-byte and 3-byte Annex-B start codes.
func annexBJoin(nals ...[]byte) []byte {
	var out []byte
	for i, nal := range nals {
		if i%2 == 0 {
			out = append(out, 0, 0, 0, 1)
		} else {
			out = append(out, 0, 0, 1)
		}
		out = append(out, nal...)
	}
	return out
}

// huyaAnnexBHEVC turns an Enhanced RTMP hvc1 FLV fixture into Huya's codec-12
// Annex-B HEVC FLV format (Annex-B VPS/SPS/PPS in packet 0 and Annex-B coded
// slices in packet 1).
func huyaAnnexBHEVC(kind byte, data []byte) []byte {
	raw := legacyHEVC(kind, data)
	if kind != flvTagVideo || len(raw) < 5 || raw[0]&0x0f != 12 {
		return raw
	}
	switch raw[1] {
	case 0:
		var m InitTrackMeta
		if err := parseHVCC(raw[5:], &m); err != nil || len(m.VPS) == 0 || len(m.SPS) == 0 || len(m.PPS) == 0 {
			return raw
		}
		return append(append([]byte(nil), raw[:5]...), annexBJoin(m.VPS[0], m.SPS[0], m.PPS[0])...)
	case 1:
		var nals [][]byte
		nalLen := 4
		for p := 5; p+nalLen <= len(raw); {
			l := int(binary.BigEndian.Uint32(raw[p : p+4]))
			p += 4
			if l <= 0 || p+l > len(raw) {
				break
			}
			nals = append(nals, raw[p:p+l])
			p += l
		}
		return append(append([]byte(nil), raw[:5]...), annexBJoin(nals...)...)
	}
	return raw
}

// fastLiveFLV serves an FLV live with a short pace transition after 9 video
// tags so startFrags catches the live edge in ~260ms during -short unit tests.
func fastLiveFLV(t *testing.T, file []byte) *httptest.Server {
	t.Helper()
	stop := make(chan struct{})
	head, tags := flvTags(file)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/x-flv")
		_, _ = w.Write(head)
		videos := 0
		paced := false
		for _, tag := range tags {
			if !paced && !tag.config && tag.raw[0]&0x1f == flvTagVideo {
				videos++
				if videos == 10 {
					w.(http.Flusher).Flush()
					time.Sleep(270 * time.Millisecond)
					paced = true
				}
			}
			if _, err := w.Write(tag.raw); err != nil {
				return
			}
		}
		w.(http.Flusher).Flush()
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })
	return srv
}

func makeFLVTag(kind byte, ts int64, body []byte) []byte {
	out := make([]byte, 11+len(body)+4)
	out[0] = kind
	out[1], out[2], out[3] = byte(len(body)>>16), byte(len(body)>>8), byte(len(body))
	out[4], out[5], out[6], out[7] = byte(ts>>16), byte(ts>>8), byte(ts), byte(ts>>24)
	copy(out[11:], body)
	binary.BigEndian.PutUint32(out[11+len(body):], uint32(11+len(body)))
	return out
}

func TestFLVHuyaAnnexBHEVC(t *testing.T) {
	withHEVCToFMP4(t, true)
	rawFixture := readFLVFixture(t, "hevc_aac.flv")
	stdHEVC := rewriteFLV(rawFixture, legacyHEVC)
	huyaHEVC := rewriteFLV(rawFixture, huyaAnnexBHEVC)

	// 1. Frame-for-frame parity with standard length-prefixed codec-12 HEVC.
	readAllFrames := func(b []byte) []flvFrame {
		t.Helper()
		d, err := openFLVReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		var out []flvFrame
		for {
			f, err := d.next()
			if errors.Is(err, io.EOF) {
				return out
			}
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, f)
		}
	}
	wantFrames := readAllFrames(stdHEVC)
	gotFrames := readAllFrames(huyaHEVC)
	if len(gotFrames) != len(wantFrames) {
		t.Fatalf("Annex-B frame count %d, want %d", len(gotFrames), len(wantFrames))
	}
	for i := range wantFrames {
		w, g := wantFrames[i], gotFrames[i]
		if g.video != w.video || g.key != w.key || g.dts != w.dts || g.pts != w.pts || !bytes.Equal(g.data, w.data) {
			t.Fatalf("frame %d mismatch: got (video=%v key=%v dts=%d pts=%d len=%d), want (video=%v key=%v dts=%d pts=%d len=%d)",
				i, g.video, g.key, g.dts, g.pts, len(g.data), w.video, w.key, w.dts, w.pts, len(w.data))
		}
	}

	// 2. Live HTTP-FLV -> fMP4 HLS playlist + init0.mp4 + .m4s fragments.
	srv := fastLiveFLV(t, huyaHEVC)
	pu, release, err := localProxy.register(context.Background(), srv.URL+"/huya-imgplus.flv", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	playlist := string(get(t, pu))
	if !strings.Contains(playlist, `#EXT-X-MAP:URI="flv/init0.mp4"`) {
		t.Fatalf("live Annex-B HEVC playlist missing init0.mp4:\n%s", playlist)
	}
	frags := regexp.MustCompile(`flv/\d+\.m4s`).FindAllString(playlist, -1)
	if len(frags) == 0 {
		t.Fatalf("live Annex-B HEVC playlist has no .m4s segments:\n%s", playlist)
	}
	base := strings.TrimSuffix(pu, "stream.m3u8")
	initMP4 := get(t, base+"flv/init0.mp4")
	for _, box := range []string{"ftyp", "hvc1", "hvcC", "mp4a", "esds"} {
		if !bytes.Contains(initMP4, []byte(box)) {
			t.Fatalf("init0.mp4 missing %s box", box)
		}
	}
	hvc1At := bytes.Index(initMP4, []byte("hvc1")) + 4 + 24
	if w, h := binary.BigEndian.Uint16(initMP4[hvc1At:]), binary.BigEndian.Uint16(initMP4[hvc1At+2:]); w != 128 || h != 72 {
		t.Fatalf("init0.mp4 dimensions %dx%d, want 128x72", w, h)
	}
	fragBytes := get(t, base+frags[0])
	if !bytes.Contains(fragBytes[:64], []byte("moof")) {
		t.Fatalf("fragment missing moof header: %x", fragBytes[:min(32, len(fragBytes))])
	}
	runs := readFragment(t, fragBytes)
	if len(runs[1].samples) == 0 || len(runs[2].samples) == 0 {
		t.Fatalf("expected video (%d) and audio (%d) samples in Annex-B live fragment", len(runs[1].samples), len(runs[2].samples))
	}

	// 3. VOD ranged HTTP-FLV -> fMP4 init.mp4 + .m4s segments.
	vodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "huya.flv", time.Time{}, bytes.NewReader(huyaHEVC))
	}))
	defer vodSrv.Close()
	vpu, vrelease, err := localProxy.register(context.Background(), vodSrv.URL+"/huya.flv", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer vrelease()
	var vodPlaylist string
	for deadline := time.Now().Add(10 * time.Second); !ended(vodPlaylist); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("VOD Annex-B HEVC playlist never ended:\n%s", vodPlaylist)
		}
		vodPlaylist = string(get(t, vpu))
	}
	vodBase := strings.TrimSuffix(vpu, "stream.m3u8")
	vodSegs := regexp.MustCompile(`flv/\d+\.m4s`).FindAllString(vodPlaylist, -1)
	if !strings.Contains(vodPlaylist, `#EXT-X-MAP:URI="flv/init.mp4"`) || len(vodSegs) == 0 {
		t.Fatalf("VOD Annex-B HEVC missing fMP4 segments:\n%s", vodPlaylist)
	}
	if vodInit := get(t, vodBase+"flv/init.mp4"); !bytes.Contains(vodInit, []byte("hvcC")) {
		t.Fatal("VOD init.mp4 missing hvcC")
	}
	vodRuns := readFragment(t, get(t, vodBase+vodSegs[0]))
	if len(vodRuns[1].samples) == 0 {
		t.Fatal("VOD Annex-B HEVC segment has no video samples")
	}
}

func TestFLVHuyaAnnexBMidStreamSwitchAndMalformed(t *testing.T) {
	t.Parallel()
	// Real 64x64 libx265 VPS, SPS, PPS and IDR slice from upstream huya-hevc.test.cjs.
	vps := mustHex(t, "40010c01ffff01600000030090000003000003001e959809")
	sps := mustHex(t, "42010101600000030090000003000003001ea020810596566924caf0168080000003008000000f04")
	pps := mustHex(t, "4401c172b42240")
	idr := mustHex(t, "2801af0860f929e3ffecb5958ba0")
	flvHeader := mustHex(t, "464c5601050000000900000000")

	// Build an SPS/VPS variant advertising Level 6.2 (186) to verify lowerHEVCLevel lowers to 5.1 (153).
	highVPS := bytes.Clone(vps)
	highSPS := bytes.Clone(sps)
	highVPS[rbspByte(highVPS, 2+4+11)] = 186
	highSPS[rbspByte(highSPS, 2+1+11)] = 186

	spsInfo, err := parseHEVCSPS(sps)
	if err != nil {
		t.Fatal(err)
	}
	isoHVCC := buildHVCCRecord(vps, sps, pps, spsInfo)
	lenPrefixedIDR := append(binary.BigEndian.AppendUint32(nil, uint32(len(idr))), idr...)

	var stream bytes.Buffer
	stream.Write(flvHeader)
	// Phase 1: Annex-B sequence header (Level 6.2 -> lowered to 5.1) + Annex-B frame + malformed empty frames.
	stream.Write(makeFLVTag(flvTagVideo, 0, append([]byte{0x1c, 0, 0, 0, 0}, annexBJoin(highVPS, highSPS, pps)...)))
	stream.Write(makeFLVTag(flvTagVideo, 40, append([]byte{0x1c, 1, 0, 0, 20}, annexBJoin(idr)...)))
	stream.Write(makeFLVTag(flvTagVideo, 60, []byte{0x2c, 1, 0, 0, 0, 0, 0, 0, 1}))       // empty start code only -> skipped cleanly
	stream.Write(makeFLVTag(flvTagVideo, 70, []byte{0x2c, 1, 0, 0, 0, 0xde, 0xad, 0xbe})) // non-Annex-B garbage -> skipped cleanly
	// Phase 2: Mid-stream switch to ISO hvcC + length-prefixed frame.
	stream.Write(makeFLVTag(flvTagVideo, 80, append([]byte{0x1c, 0, 0, 0, 0}, isoHVCC...)))
	stream.Write(makeFLVTag(flvTagVideo, 120, append([]byte{0x1c, 1, 0, 0, 0}, lenPrefixedIDR...)))
	// Phase 3: Mid-stream switch back to Annex-B + Annex-B frame.
	stream.Write(makeFLVTag(flvTagVideo, 160, append([]byte{0x1c, 0, 0, 0, 0}, annexBJoin(vps, sps, pps)...)))
	stream.Write(makeFLVTag(flvTagVideo, 200, append([]byte{0x1c, 1, 0, 0, 0}, annexBJoin(idr)...)))

	d, err := openFLVReader(&stream)
	if err != nil {
		t.Fatal(err)
	}
	f1, err := d.next()
	if err != nil {
		t.Fatal(err)
	}
	vMeta, _ := d.tracks()
	if gotLvl := vMeta.SPS[0][rbspByte(vMeta.SPS[0], 2+1+11)]; gotLvl != hevcLevel51 {
		t.Fatalf("SPS general_level_idc = %d, want lowered %d", gotLvl, hevcLevel51)
	}
	f2, err := d.next()
	if err != nil {
		t.Fatal(err)
	}
	f3, err := d.next()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
	for i, f := range []flvFrame{f1, f2, f3} {
		if !f.video || !f.key || !bytes.Equal(f.data, lenPrefixedIDR) {
			t.Fatalf("phase %d frame mismatch: key=%v data=%x want=%x", i+1, f.key, f.data, lenPrefixedIDR)
		}
	}
	if f1.dts != 40 || f1.pts != 60 || f2.dts != 120 || f3.dts != 200 {
		t.Fatalf("unexpected timestamps: (%d,%d), %d, %d", f1.dts, f1.pts, f2.dts, f3.dts)
	}

	// Missing SPS/PPS in Annex-B packet 0 must return an error rather than panicking or silently succeeding.
	var missing bytes.Buffer
	missing.Write(flvHeader)
	missing.Write(makeFLVTag(flvTagVideo, 0, append([]byte{0x1c, 0, 0, 0, 0}, annexBJoin(vps)...)))
	md, err := openFLVReader(&missing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := md.next(); err == nil || !strings.Contains(err.Error(), "missing HEVC parameter sets") {
		t.Fatalf("missing parameter sets error = %v", err)
	}
}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	out := make([]byte, len(s)/2)
	for i := range out {
		v, err := strconv.ParseUint(s[i*2:i*2+2], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = byte(v)
	}
	return out
}

func benchmarkFLVRemuxHEVC(b *testing.B, transform func(kind byte, data []byte) []byte) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "flv", "hevc_aac.flv"))
	if err != nil {
		b.Fatal(err)
	}
	fixture := rewriteFLV(raw, transform)
	b.SetBytes(int64(len(fixture)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		d, err := openFLVReader(bytes.NewReader(fixture))
		if err != nil {
			b.Fatal(err)
		}
		p := &flvPlan{frag: true, keySeq: -1, startSeq: -1, grew: make(chan struct{})}
		cut := newFragCutter(p)
		frames := 0
		for {
			f, err := d.next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
			if _, err := cut.add(f, d); err != nil {
				b.Fatal(err)
			}
			frames++
		}
		cut.broke()
		if frames == 0 || len(p.inits) == 0 || len(p.segs) == 0 {
			b.Fatalf("remux produced frames=%d inits=%d segs=%d", frames, len(p.inits), len(p.segs))
		}
	}
}

func BenchmarkFLVRemuxHEVCAnnexB(b *testing.B) {
	benchmarkFLVRemuxHEVC(b, huyaAnnexBHEVC)
}

func BenchmarkFLVRemuxHEVCHVCC(b *testing.B) {
	benchmarkFLVRemuxHEVC(b, legacyHEVC)
}
