// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDecodePUAAll362RunesAndAbsentSlots(t *testing.T) {
	wantAbsent := map[rune]bool{
		0xe3f6: true, 0xe3fe: true, 0xe3ff: true, 0xe419: true, 0xe45b: true,
		0xe4b6: true, 0xe4d4: true, 0xe4d8: true, 0xe51a: true, 0xe51f: true,
	}
	var mappedCount int
	var allMapped strings.Builder
	for r := puaTableStart; r <= puaTableEnd; r++ {
		if wantAbsent[r] {
			if dc027189e0ba4cdTable[r-puaTableStart] != 0 {
				t.Fatalf("expected absent slot 0x%04x to be 0, got %q", r, dc027189e0ba4cdTable[r-puaTableStart])
			}
			dec, unmapped := DecodePUA(string(r), DefaultFontID)
			if !unmapped || dec != string(r) {
				t.Fatalf("absent slot 0x%04x: got (%q, %v), want preserved + unmapped", r, dec, unmapped)
			}
			continue
		}
		mapped := dc027189e0ba4cdTable[r-puaTableStart]
		if mapped == 0 {
			t.Fatalf("unexpected absent slot at 0x%04x", r)
		}
		mappedCount++
		allMapped.WriteRune(r)
	}
	if mappedCount != 362 {
		t.Fatalf("mapped rune count = %d, want 362", mappedCount)
	}

	decoded, unmapped := DecodePUA(allMapped.String(), DefaultFontID)
	if unmapped {
		t.Fatalf("expected 0 unmapped across all 362 valid PUA runes")
	}
	if HasPUA(decoded) {
		t.Fatalf("decoded output still contains PUA runes")
	}
	if !strings.HasPrefix(decoded, "D在主特家军") || !strings.HasSuffix(decoded, "a海们任") {
		t.Fatalf("unexpected decoded endpoints: %q", decoded)
	}
}

func TestDecodePUAUnknownFontIDPreservesRaw(t *testing.T) {
	raw := "测试\uE3E8\uE3E9\uE3EA文本"
	got, unmapped := DecodePUA(raw, "deadbeef1234567")
	if !unmapped {
		t.Fatal("expected unmapped=true for unknown font ID")
	}
	if got != raw {
		t.Fatalf("raw PUA altered: got %q, want %q", got, raw)
	}

	plain := "普通中文没有任何PUA字符"
	gotPlain, unmappedPlain := DecodePUA(plain, "deadbeef1234567")
	if unmappedPlain || gotPlain != plain {
		t.Fatalf("plain text should return untouched with unmapped=false: got (%q, %v)", gotPlain, unmappedPlain)
	}
}

func TestExtractFontInfoPrefersWOFF(t *testing.T) {
	doc := `<html><head><style>
	@font-face {
		font-family: "fq";
		src: url("//lf6-awef.bytetos.com/obj/awesome-font/c/dc027189e0ba4cd.woff2") format("woff2"),
		     url("https://lf6-awef.bytetos.com/obj/awesome-font/c/dc027189e0ba4cd.woff") format("woff");
	}
	</style></head></html>`
	id, u := ExtractFontInfo(doc)
	if id != DefaultFontID {
		t.Fatalf("fontID = %q, want %q", id, DefaultFontID)
	}
	wantURL := "https://lf6-awef.bytetos.com/obj/awesome-font/c/dc027189e0ba4cd.woff"
	if u != wantURL {
		t.Fatalf("fontURL = %q, want %q", u, wantURL)
	}

	// Score all @font-face blocks: earlier non-awesome-font .woff must not shadow
	// later awesome-font .woff, and query parameters must be preserved.
	multi := `<style>
	@font-face {
		font-family: "other";
		src: url("https://cdn.example/fonts/11112222.woff?v=1") format("woff");
	}
	@font-face {
		font-family: "fq";
		src: url("//lf6-awef.bytetos.com/obj/awesome-font/c/dc027189e0ba4cd.woff?token=xyz&v=2") format("woff");
	}
	</style>`
	id2, u2 := ExtractFontInfo(multi)
	if id2 != DefaultFontID || u2 != "https://lf6-awef.bytetos.com/obj/awesome-font/c/dc027189e0ba4cd.woff?token=xyz&v=2" {
		t.Fatalf("multi block got (%q, %q)", id2, u2)
	}
}

func buildTestWOFF(t *testing.T, flavor uint32, tables map[string][]byte, compress bool) []byte {
	t.Helper()
	tags := make([]string, 0, len(tables))
	for k := range tables {
		if len(k) != 4 {
			t.Fatalf("invalid table tag %q", k)
		}
		tags = append(tags, k)
	}
	// Deliberately keep unsorted order in WOFF to verify UnpackWOFFToTTF sorts SFNT directory.
	slices.Sort(tags)
	slices.Reverse(tags)

	type entry struct {
		tag      uint32
		comp     []byte
		origLen  uint32
		checksum uint32
		offset   uint32
	}
	entries := make([]entry, 0, len(tags))
	sfntTotal := uint32(sfntHeaderSize + len(tags)*sfntDirEntrySize)
	for _, k := range tags {
		raw := tables[k]
		tag := binary.BigEndian.Uint32([]byte(k))
		var cs uint32
		if tag == tagHead && len(raw) >= 12 {
			cp := append([]byte(nil), raw...)
			binary.BigEndian.PutUint32(cp[8:12], 0)
			cs = sfntTableChecksum(cp)
		} else {
			cs = sfntTableChecksum(raw)
		}
		comp := raw
		if compress {
			var zbuf bytes.Buffer
			zw := zlib.NewWriter(&zbuf)
			if _, err := zw.Write(raw); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			if zbuf.Len() < len(raw) {
				comp = zbuf.Bytes()
			}
		}
		entries = append(entries, entry{
			tag:      tag,
			comp:     comp,
			origLen:  uint32(len(raw)),
			checksum: cs,
		})
		sfntTotal += (uint32(len(raw)) + 3) &^ 3
	}

	curOff := uint32(woffHeaderSize + len(entries)*woffDirEntrySize)
	for i := range entries {
		entries[i].offset = curOff
		curOff += (uint32(len(entries[i].comp)) + 3) &^ 3
	}

	out := make([]byte, curOff)
	binary.BigEndian.PutUint32(out[0:4], woffSignature)
	binary.BigEndian.PutUint32(out[4:8], flavor)
	binary.BigEndian.PutUint32(out[8:12], curOff)
	binary.BigEndian.PutUint16(out[12:14], uint16(len(entries)))
	binary.BigEndian.PutUint16(out[14:16], 0)
	binary.BigEndian.PutUint32(out[16:20], sfntTotal)
	binary.BigEndian.PutUint16(out[20:22], 1)

	for i, e := range entries {
		d := woffHeaderSize + i*woffDirEntrySize
		binary.BigEndian.PutUint32(out[d:d+4], e.tag)
		binary.BigEndian.PutUint32(out[d+4:d+8], e.offset)
		binary.BigEndian.PutUint32(out[d+8:d+12], uint32(len(e.comp)))
		binary.BigEndian.PutUint32(out[d+12:d+16], e.origLen)
		binary.BigEndian.PutUint32(out[d+16:d+20], e.checksum)
		copy(out[e.offset:], e.comp)
	}
	return out
}

func TestUnpackWOFFToTTFRoundTrip(t *testing.T) {
	headData := make([]byte, 54)
	binary.BigEndian.PutUint32(headData[0:4], 0x00010000)
	binary.BigEndian.PutUint32(headData[12:16], 0x5F0F3CF5) // magicNumber
	// Highly compressible repeated payloads so zlib actually compresses < origLen.
	cmapData := bytes.Repeat([]byte{0x00, 0x04, 0xE3, 0xE8}, 32)
	nameData := bytes.Repeat([]byte("FanqieTestFont"), 10)

	woff := buildTestWOFF(t, 0x00010000, map[string][]byte{
		"head": headData,
		"cmap": cmapData,
		"name": nameData,
	}, true)

	ttf, err := UnpackWOFFToTTF(woff)
	if err != nil {
		t.Fatalf("UnpackWOFFToTTF failed: %v", err)
	}
	if binary.BigEndian.Uint32(ttf[0:4]) != 0x00010000 {
		t.Fatalf("unexpected flavor: 0x%08x", binary.BigEndian.Uint32(ttf[0:4]))
	}
	numTables := binary.BigEndian.Uint16(ttf[4:6])
	if numTables != 3 {
		t.Fatalf("numTables = %d, want 3", numTables)
	}
	// Verify SFNT search params for 3 tables: maxPow2=2, searchRange=32, entrySelector=1, rangeShift=16.
	if sr := binary.BigEndian.Uint16(ttf[6:8]); sr != 32 {
		t.Fatalf("searchRange = %d, want 32", sr)
	}
	if es := binary.BigEndian.Uint16(ttf[8:10]); es != 1 {
		t.Fatalf("entrySelector = %d, want 1", es)
	}
	if rs := binary.BigEndian.Uint16(ttf[10:12]); rs != 16 {
		t.Fatalf("rangeShift = %d, want 16", rs)
	}
	// Check sorted directory order: cmap, head, name.
	gotTags := make([]string, 3)
	for i := 0; i < 3; i++ {
		off := sfntHeaderSize + i*sfntDirEntrySize
		gotTags[i] = string(ttf[off : off+4])
		tOff := binary.BigEndian.Uint32(ttf[off+8 : off+12])
		tLen := binary.BigEndian.Uint32(ttf[off+12 : off+16])
		gotBytes := ttf[tOff : tOff+tLen]
		switch gotTags[i] {
		case "cmap":
			if !bytes.Equal(gotBytes, cmapData) {
				t.Fatal("cmap payload mismatch")
			}
		case "name":
			if !bytes.Equal(gotBytes, nameData) {
				t.Fatal("name payload mismatch")
			}
		case "head":
			if len(gotBytes) != len(headData) {
				t.Fatalf("head len = %d, want %d", len(gotBytes), len(headData))
			}
		}
	}
	if !slices.Equal(gotTags, []string{"cmap", "head", "name"}) {
		t.Fatalf("tags not sorted: %v", gotTags)
	}
	// Whole-font OpenType checksum must equal 0xB1B0AFBA.
	if total := sfntTableChecksum(ttf); total != sfntChecksumMagic {
		t.Fatalf("whole font checksum = 0x%08x, want 0x%08x", total, sfntChecksumMagic)
	}
}

func TestUnpackWOFFDecompressionBombGuard(t *testing.T) {
	// Case 1: Declared origLength exceeds maxUnpackedTTFBytes.
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write(bytes.Repeat([]byte("A"), 1024))
	_ = zw.Close()
	comp := zbuf.Bytes()

	header := make([]byte, woffHeaderSize+woffDirEntrySize+len(comp))
	binary.BigEndian.PutUint32(header[0:4], woffSignature)
	binary.BigEndian.PutUint32(header[4:8], 0x00010000)
	binary.BigEndian.PutUint32(header[8:12], uint32(len(header)))
	binary.BigEndian.PutUint16(header[12:14], 1)
	binary.BigEndian.PutUint32(header[16:20], 1024)
	d := woffHeaderSize
	copy(header[d:d+4], "glyf")
	binary.BigEndian.PutUint32(header[d+4:d+8], woffHeaderSize+woffDirEntrySize)
	binary.BigEndian.PutUint32(header[d+8:d+12], uint32(len(comp)))
	binary.BigEndian.PutUint32(header[d+12:d+16], uint32(maxUnpackedTTFBytes+64))
	copy(header[woffHeaderSize+woffDirEntrySize:], comp)

	if _, err := UnpackWOFFToTTF(header); !errors.Is(err, ErrDecompressionLimit) {
		t.Fatalf("expected ErrDecompressionLimit for huge origLength, got %v", err)
	}

	// Case 2: Declared origLength lies smaller than actual zlib stream output.
	binary.BigEndian.PutUint32(header[d+12:d+16], uint32(len(comp)+10))
	if _, err := UnpackWOFFToTTF(header); !errors.Is(err, ErrDecompressionLimit) {
		t.Fatalf("expected ErrDecompressionLimit for lying origLength, got %v", err)
	}

	// Case 3: 32-bit sign-bit length overflow must return ErrInvalidWOFF without panicking.
	overflow := make([]byte, woffHeaderSize+woffDirEntrySize)
	binary.BigEndian.PutUint32(overflow[0:4], woffSignature)
	binary.BigEndian.PutUint32(overflow[4:8], sfntFlavorTrueType)
	binary.BigEndian.PutUint32(overflow[8:12], 0x80000000)
	binary.BigEndian.PutUint16(overflow[12:14], 1)
	if _, err := UnpackWOFFToTTF(overflow); !errors.Is(err, ErrInvalidWOFF) {
		t.Fatalf("expected ErrInvalidWOFF for 0x80000000 length, got %v", err)
	}

	// Case 4: Table offset + compLength uint32 wraparound must return ErrInvalidWOFF.
	binary.BigEndian.PutUint32(overflow[8:12], uint32(len(overflow)))
	copy(overflow[d:d+4], "name")
	binary.BigEndian.PutUint32(overflow[d+4:d+8], 0xFFFFFFF0)
	binary.BigEndian.PutUint32(overflow[d+8:d+12], 0x20)
	binary.BigEndian.PutUint32(overflow[d+12:d+16], 0x20)
	if _, err := UnpackWOFFToTTF(overflow); !errors.Is(err, ErrInvalidWOFF) {
		t.Fatalf("expected ErrInvalidWOFF for wrapped offset+compLength, got %v", err)
	}
}

func TestUnpackWOFFNormalizesMistaggedCFFFlavor(t *testing.T) {
	headData := make([]byte, 54)
	binary.BigEndian.PutUint32(headData[0:4], 0x00010000)
	binary.BigEndian.PutUint32(headData[12:16], 0x5F0F3CF5)
	maxpV05 := []byte{0x00, 0x00, 0x50, 0x00, 0x00, 0x02}
	cffData := bytes.Repeat([]byte{0x01, 0x00, 0x04, 0x01}, 8)

	woff := buildTestWOFF(t, sfntFlavorTrueType, map[string][]byte{
		"head": headData,
		"maxp": maxpV05,
		"CFF ": cffData,
	}, true)
	ttf, err := UnpackWOFFToTTF(woff)
	if err != nil {
		t.Fatalf("UnpackWOFFToTTF(CFF) failed: %v", err)
	}
	if got := binary.BigEndian.Uint32(ttf[0:4]); got != sfntFlavorOTTO {
		t.Fatalf("flavor = 0x%08x, want OTTO (0x%08x)", got, sfntFlavorOTTO)
	}
	if total := sfntTableChecksum(ttf); total != sfntChecksumMagic {
		t.Fatalf("whole font checksum = 0x%08x, want 0x%08x", total, sfntChecksumMagic)
	}

	// TrueType font with glyf keeps 0x00010000.
	ttWoff := buildTestWOFF(t, sfntFlavorTrueType, map[string][]byte{
		"head": headData,
		"glyf": make([]byte, 16),
	}, false)
	ttOut, err := UnpackWOFFToTTF(ttWoff)
	if err != nil {
		t.Fatalf("UnpackWOFFToTTF(glyf) failed: %v", err)
	}
	if got := binary.BigEndian.Uint32(ttOut[0:4]); got != sfntFlavorTrueType {
		t.Fatalf("TrueType flavor = 0x%08x, want 0x%08x", got, sfntFlavorTrueType)
	}
}

func TestSanitizeChapterHTML(t *testing.T) {
	raw := `
	<style>.hidden{display:none}</style>
	<script>alert("<div>xss</div>")</script>
	<iframe src="https://evil.example/x"></iframe>
	<div class="chapter-header reader-pad">
		<p>　　第一段 &amp; &lt;安全&gt; <a href="javascript:alert(1)">保留文本</a>。</p>
	</div>
	<div class="ad-banner"><p>广告文本未闭合标签</div>
	<p data-ad-slot="123">推广内容</p>
	<p>   &nbsp;  </p>
	<div>第二段<br/>第三段 <a href="https://evil.example/out">外链文字</a></div>
	`
	got := SanitizeChapterHTML(raw)
	want := []string{
		"第一段 & <安全> 保留文本。",
		"第二段",
		"第三段 外链文字",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("SanitizeChapterHTML:\ngot:  %#v\nwant: %#v", got, want)
	}
	for _, p := range got {
		if strings.Contains(p, "javascript:") || strings.Contains(p, "evil.example") || strings.Contains(p, "alert") || strings.Contains(p, "广告") || strings.Contains(p, "推广") {
			t.Fatalf("unsafe content leaked into paragraph: %q", p)
		}
	}

	// StripHTMLText tag stack, self-closing <br/>, and repeated ASCII spaces.
	if s := StripHTMLText("<form><p>hidden</form>Visible Title"); s != "Visible Title" {
		t.Fatalf("StripHTMLText(unclosed inside form) = %q, want %q", s, "Visible Title")
	}
	if s := StripHTMLText("line1<br/>line2"); s != "line1 line2" {
		t.Fatalf("StripHTMLText(br/) = %q, want %q", s, "line1 line2")
	}
	if s := cleanParagraph("foo    bar   baz"); s != "foo bar baz" {
		t.Fatalf("cleanParagraph(spaces) = %q, want %q", s, "foo bar baz")
	}
}

func BenchmarkDecodePUA(b *testing.B) {
	// Realistic ~4000-rune chapter body mixing mapped PUA and normal CJK runes.
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("这一天，\uE3E9\uE3EC\uE3EE的街道十分安静，")
		for r := puaTableStart; r < puaTableStart+80; r++ {
			if dc027189e0ba4cdTable[r-puaTableStart] != 0 {
				sb.WriteRune(r)
			}
		}
		sb.WriteByte('\n')
	}
	sample := sb.String()
	b.SetBytes(int64(len(sample)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, unmapped := DecodePUA(sample, DefaultFontID)
		if unmapped || len(out) == 0 {
			b.Fatal("unexpected decode failure")
		}
	}
}

func BenchmarkSanitizeChapter(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(`<script>var x = 1;</script><style>p{color:#000}</style>`)
	for i := 0; i < 120; i++ {
		if i%20 == 0 {
			sb.WriteString(`<div class="reader-ad">扫码推广广告</div>`)
		}
		sb.WriteString(`<p>　　他站在城墙之上，望着远方翻涌的云海 &amp; 听见<a href="https://example.com/x">风声</a>呼啸而过。</p>`)
	}
	sample := sb.String()
	b.SetBytes(int64(len(sample)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		paras := SanitizeChapterHTML(sample)
		if len(paras) != 120 {
			b.Fatalf("got %d paragraphs, want 120", len(paras))
		}
	}
}

func BenchmarkParseDirectory1500(b *testing.B) {
	type ch struct {
		ItemID            string `json:"itemId"`
		Title             string `json:"title"`
		NeedPay           int    `json:"needPay"`
		IsChapterLock     bool   `json:"isChapterLock"`
		IsPaidPublication bool   `json:"isPaidPublication"`
		IsPaidStory       bool   `json:"isPaidStory"`
		VolumeName        string `json:"volume_name"`
		RealChapterOrder  int    `json:"realChapterOrder"`
		FirstPassTime     string `json:"firstPassTime"`
	}
	allIDs := make([]string, 1500)
	vols := make([][]ch, 10)
	volNames := make([]string, 10)
	for v := 0; v < 10; v++ {
		volNames[v] = fmt.Sprintf("第%d卷", v+1)
		vols[v] = make([]ch, 150)
		for j := 0; j < 150; j++ {
			idx := v*150 + j + 1
			id := fmt.Sprintf("7300000000000%04d", idx)
			allIDs[idx-1] = id
			vols[v][j] = ch{
				ItemID:           id,
				Title:            fmt.Sprintf("第%d章 风起云涌", idx),
				IsChapterLock:    idx > 50,
				VolumeName:       volNames[v],
				RealChapterOrder: idx,
				FirstPassTime:    "1700000000",
			}
		}
	}
	payload, err := json.Marshal(map[string]any{
		"code": 0,
		"data": map[string]any{
			"allItemIds":            allIDs,
			"volumeNameList":        volNames,
			"chapterListWithVolume": vols,
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dir, err := ParseDirectoryJSON("7100000000000001", payload, now)
		if err != nil || len(dir.Chapters) != 1500 {
			b.Fatalf("parse failed: %v", err)
		}
	}
}
