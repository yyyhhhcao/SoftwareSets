package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStandardMP4Edits(t *testing.T) {
	if len(standardMP4) >= 40_000 {
		t.Fatalf("fixture size = %d bytes", len(standardMP4))
	}
	original := bytes.Clone(standardMP4)
	originalTracks := testMP4Tracks(t, original)
	if len(originalTracks) != 2 || originalTracks["vide"].kind != "trak" || originalTracks["soun"].kind != "trak" {
		t.Fatalf("fixture track types = %v", originalTracks)
	}
	injected, err := injectStsdFreeBox(standardMP4)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(injected) - len(original); got != 160 {
		t.Fatalf("injected size difference = %d, want 160", got)
	}
	if !bytes.Equal(testMP4Media(t, injected), testMP4Media(t, original)) {
		t.Fatal("injection changed mdat")
	}
	injectedTracks := testMP4Tracks(t, injected)
	for _, tc := range []struct {
		handler, codec string
		header         int
	}{
		{"vide", "hvc1", 78},
		{"soun", "mp4a", 28},
	} {
		before := testMP4Entry(t, originalTracks[tc.handler])
		after := testMP4Entry(t, injectedTracks[tc.handler])
		if before.kind != tc.codec || after.kind != tc.codec {
			t.Fatalf("%s sample entry changed from %s to %s", tc.handler, before.kind, after.kind)
		}
		if !bytes.Equal(after.payload()[:len(before.payload())], before.payload()) {
			t.Fatalf("%s original sample entry payload changed", tc.codec)
		}
		children := after.payload()[tc.header:]
		var tail mp4Box
		for len(children) != 0 {
			tail, children, err = takeMP4Box(children)
			if err != nil {
				t.Fatal(err)
			}
		}
		if tail.kind != "free" || len(tail.raw) != 80 || !bytes.Equal(tail.payload(), make([]byte, 72)) {
			t.Fatalf("%s sample entry tail = %x, want an 80-byte free box with zero-filled payload", tc.codec, tail.raw)
		}
		testChunkShift(t, originalTracks[tc.handler], injectedTracks[tc.handler], 160)
	}
	restored, delta, err := stripMoovFreeBoxes(injected)
	if err != nil || delta != -160 || !bytes.Equal(restored, original) {
		t.Fatalf("strip round trip = %d byte delta, bytes equal=%t, err=%v", delta, bytes.Equal(restored, original), err)
	}
	videoOnly, delta, err := stripAudioTrack(original)
	if err != nil || delta != -int64(len(originalTracks["soun"].raw)) || int64(len(videoOnly)-len(original)) != delta {
		t.Fatalf("strip audio = %d byte delta, err=%v", delta, err)
	}
	videoTracks := testMP4Tracks(t, videoOnly)
	if len(videoTracks) != 1 || videoTracks["vide"].kind != "trak" {
		t.Fatal("video-only file has unexpected tracks")
	}
	testChunkShift(t, originalTracks["vide"], videoTracks["vide"], delta)
	if !bytes.Equal(testMP4Media(t, videoOnly), testMP4Media(t, original)) {
		t.Fatal("stripping audio changed mdat")
	}
	stillVideoOnly, delta, err := stripAudioTrack(videoOnly)
	if err != nil || delta != 0 || !bytes.Equal(stillVideoOnly, videoOnly) {
		t.Fatalf("repeat strip audio = %d byte delta, err=%v", delta, err)
	}
	movie, movieStart, err := movieBox(original)
	if err != nil {
		t.Fatal(err)
	}
	prefix := original[:movieStart+len(movie.raw)]
	patchedPrefix, err := injectStsdFreeBox(prefix)
	if err != nil || !bytes.Equal(patchedPrefix, injected[:len(prefix)+160]) {
		t.Fatalf("prefix-only injection differs from full-file injection, err=%v", err)
	}
	if !bytes.Equal(original, standardMP4) {
		t.Fatal("MP4 edit mutated its input")
	}
}

func TestStripFreeInMoov(t *testing.T) {
	outside := fixtureBox("free", []byte{0x12})
	inside := fixtureBox("free", []byte{0x34, 0x56})
	movie := fixtureBox("moov", fixtureBox("udta", inside))
	got, delta, err := stripMoovFreeBoxes(bytes.Join([][]byte{outside, movie, outside}, nil))
	want := bytes.Join([][]byte{outside, fixtureBox("moov", fixtureBox("udta", nil)), outside}, nil)
	if err != nil || delta != -int64(len(inside)) || !bytes.Equal(got, want) {
		t.Fatalf("strip free = %x, delta=%d, err=%v, want %x", got, delta, err, want)
	}
}

func TestChunkOffsetsBeforeAndAfterMoov(t *testing.T) {
	for _, kind := range []string{"stco", "co64"} {
		t.Run(kind, func(t *testing.T) {
			maxOffset := uint64(math.MaxUint32)
			if kind == "co64" {
				maxOffset = math.MaxUint64
			}
			build := func(offsets []uint64) []byte {
				entry := fixtureBox("hvc1", make([]byte, 78))
				stsd := fixtureBox("stsd", append([]byte{0, 0, 0, 0, 0, 0, 0, 1}, entry...))
				table := make([]byte, 8)
				binary.BigEndian.PutUint32(table[4:], uint32(len(offsets)))
				for _, offset := range offsets {
					if kind == "co64" {
						table = binary.BigEndian.AppendUint64(table, offset)
					} else {
						table = binary.BigEndian.AppendUint32(table, uint32(offset))
					}
				}
				stbl := fixtureBox("stbl", append(stsd, fixtureBox(kind, table)...))
				hdlr := fixtureBox("hdlr", append(make([]byte, 8), "vide"...))
				track := fixtureBox("trak", fixtureBox("mdia", append(hdlr, fixtureBox("minf", stbl)...)))
				return fixtureBox("moov", track)
			}
			end := uint64(len(build([]uint64{0, 0, 0})))
			input := build([]uint64{end - 1, end, maxOffset - 80})
			got, err := injectStsdFreeBox(input)
			if err != nil {
				t.Fatal(err)
			}
			offsets := testChunkOffsets(t, testMP4Tracks(t, got)["vide"])
			if len(offsets) != 3 || offsets[0] != end-1 || offsets[1] != end+80 || offsets[2] != maxOffset {
				t.Fatalf("patched offsets = %v, moov originally ended at %d", offsets, end)
			}
			restored, _, err := stripMoovFreeBoxes(got)
			if err != nil || !bytes.Equal(restored, input) {
				t.Fatalf("offset round trip failed, err=%v", err)
			}
			overflow := build([]uint64{maxOffset})
			original := bytes.Clone(overflow)
			if _, err := injectStsdFreeBox(overflow); err == nil || !bytes.Equal(overflow, original) {
				t.Fatalf("overflow error = %v, input changed=%t", err, !bytes.Equal(overflow, original))
			}
			index := bytes.Index(overflow, []byte(kind))
			binary.BigEndian.PutUint32(overflow[index+8:], 2)
			if _, _, err := stripMoovFreeBoxes(overflow); err == nil {
				t.Fatal("malformed chunk table accepted")
			}
		})
	}
}

func TestExtractHEVCInfo(t *testing.T) {
	for _, kind := range []string{"hvc1", "encv"} {
		t.Run(kind, func(t *testing.T) {
			input := bytes.Clone(standardMP4)
			entry := testMP4Entry(t, testMP4Tracks(t, input)["vide"])
			copy(entry.raw[4:8], kind)
			config, _, err := takeMP4Box(entry.payload()[78:])
			if err != nil || config.kind != "hvcC" {
				t.Fatalf("fixture hvcC = %s, err=%v", config.kind, err)
			}
			info, err := extractHEVCInfo(input)
			if err != nil {
				t.Fatal(err)
			}
			if info.Width != 1280 || info.Height != 720 || info.FourCC != kind || info.Level != 153 || !bytes.Equal(info.HVCC, config.payload()) {
				t.Fatalf("unexpected HEVC info %dx%d/%s/L%d", info.Width, info.Height, info.FourCC, info.Level)
			}
			startCode := []byte{0, 0, 0, 1}
			nals := bytes.Split(info.AnnexB, startCode)
			if len(nals) != 4 || len(nals[0]) != 0 {
				t.Fatalf("Annex B = %x, want start-coded VPS, SPS and PPS", info.AnnexB)
			}
			for i, nal := range nals[1:] {
				if len(nal) < 2 || (nal[0]>>1)&0x3f != uint8(32+i) {
					t.Fatalf("Annex B NAL %d = %x", i, nal)
				}
			}
			config.payload()[22]++
			if _, err := extractHEVCInfo(input); err == nil {
				t.Fatal("truncated hvcC accepted")
			}
		})
	}
}

func TestEditedMP4FFmpegDecode(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	injected, err := injectStsdFreeBox(standardMP4)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := stripMoovFreeBoxes(injected)
	if err != nil {
		t.Fatal(err)
	}
	videoOnly, _, err := stripAudioTrack(injected)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, audioMap string
		data           []byte
	}{
		{"original", "0:a:0", standardMP4},
		{"injected", "0:a:0", injected},
		{"restored", "0:a:0", restored},
		{"video-only", "0:a:0?", videoOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), tc.name+".mp4")
			if err := os.WriteFile(file, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-xerror", "-i", file,
				"-map", "0:v:0", "-map", tc.audioMap, "-f", "null", "-").CombinedOutput()
			if err != nil || len(out) != 0 {
				t.Fatalf("ffmpeg decode = %v\n%s", err, out)
			}
		})
	}
}

func fixtureBox(kind string, payload []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
	out = append(out, kind...)
	return append(out, payload...)
}

func testMP4Media(t *testing.T, data []byte) []byte {
	t.Helper()
	for len(data) != 0 {
		box, rest, err := takeMP4Box(data)
		if err != nil {
			t.Fatal(err)
		}
		if box.kind == "mdat" {
			return box.raw
		}
		data = rest
	}
	t.Fatal("missing mdat")
	return nil
}

func testMP4Tracks(t *testing.T, data []byte) map[string]mp4Box {
	t.Helper()
	movie, _, err := movieBox(data)
	if err != nil {
		t.Fatal(err)
	}
	tracks := make(map[string]mp4Box)
	for rest := movie.payload(); len(rest) > 0; {
		box, tail, err := takeMP4Box(rest)
		if err != nil {
			t.Fatal(err)
		}
		rest = tail
		if box.kind == "trak" {
			handler, err := trackHandler(box)
			if err != nil {
				t.Fatal(err)
			}
			tracks[handler] = box
		}
	}
	return tracks
}

func testMP4Entry(t *testing.T, track mp4Box) mp4Box {
	t.Helper()
	stsd, err := testSampleTable(t, track).child("stsd")
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(stsd.payload()[4:8]) != 1 {
		t.Fatal("expected one sample entry")
	}
	entry, tail, err := takeMP4Box(stsd.payload()[8:])
	if err != nil || len(tail) != 0 {
		t.Fatalf("invalid sample entry or trailing stsd bytes: tail=%x, err=%v", tail, err)
	}
	return entry
}

func testSampleTable(t *testing.T, track mp4Box) mp4Box {
	t.Helper()
	for _, kind := range []string{"mdia", "minf", "stbl"} {
		child, err := track.child(kind)
		if err != nil {
			t.Fatal(err)
		}
		track = child
	}
	return track
}

func testChunkOffsets(t *testing.T, track mp4Box) []uint64 {
	t.Helper()
	stbl := testSampleTable(t, track)
	var offsets []uint64
	for rest := stbl.payload(); len(rest) > 0; {
		child, tail, err := takeMP4Box(rest)
		if err != nil {
			t.Fatal(err)
		}
		rest = tail
		data := child.payload()
		switch child.kind {
		case "stco":
			for table := data[8:]; len(table) > 0; table = table[4:] {
				offsets = append(offsets, uint64(binary.BigEndian.Uint32(table)))
			}
		case "co64":
			for table := data[8:]; len(table) > 0; table = table[8:] {
				offsets = append(offsets, binary.BigEndian.Uint64(table))
			}
		}
	}
	return offsets
}

func testChunkShift(t *testing.T, before, after mp4Box, shift int64) {
	t.Helper()
	old, now := testChunkOffsets(t, before), testChunkOffsets(t, after)
	if len(old) == 0 || len(old) != len(now) {
		t.Fatalf("chunk table lengths %d and %d", len(old), len(now))
	}
	for i := range old {
		if int64(now[i])-int64(old[i]) != shift {
			t.Fatalf("chunk %d offset %d -> %d, want shift %d", i, old[i], now[i], shift)
		}
	}
}
