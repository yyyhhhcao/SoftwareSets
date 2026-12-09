// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"net/url"
	"regexp"
	"strings"
)

const (
	puaTableStart rune = 0xE3E8
	puaTableEnd   rune = 0xE55B
	puaTableLen        = int(puaTableEnd - puaTableStart + 1) // 372 slots (362 mapped + 10 absent)
	bmpPUAStart   rune = 0xE000
	bmpPUAEnd     rune = 0xF8FF
)

// Factual 362-rune PUA mapping for dc027189e0ba4cd (0xE3E8..0xE55B).
// '?' marks the 10 absent cmap format-4 slots:
// 0xe3f6, 0xe3fe, 0xe3ff, 0xe419, 0xe45b, 0xe4b6, 0xe4d4, 0xe4d8, 0xe51a, 0xe51f.
const dc027189e0ba4cdRaw = "" +
	"D在主特家军然表场4要只v和?6别还g现儿岁??此象月3出战工相o男直失世F都平文什VO将真T那当?" +
	"会立些u是十张学气大爱两命全后东性通被1它乐接而感车山公了常以何可话先pi叫轻M士w着变尔快" +
	"l个说少色里安花远7难师放t报认面道S?克地度I好机U民写把万同水新没书电吃像斯5为y白几日教" +
	"看但第加候作上拉住有法r事应位利你声身国问马女他Y比父xAHNsX边美对所金活回意到z从j知又内" +
	"因点Q三定8Rb正或夫向德听更?得告并本q过记L让打f人就者去原满体做经K走如孩cG给使物?最笑部?" +
	"员等受k行一条果动光门头见往自解成处天能于名其发总母的死手入路进心来h时力多开已许d至由很" +
	"界n小与Z想代么分生口再妈望次西风种带J?实情才这?E我神格长觉间年眼无不亲关结0友信下却重己" +
	"老2音字m呢明之前高PB目太e9起稜她也W用方子英每理便四数期中C外样a海们任"

var dc027189e0ba4cdTable [puaTableLen]rune

func init() {
	runes := []rune(dc027189e0ba4cdRaw)
	if len(runes) != puaTableLen {
		panic("fq: dc027189e0ba4cd PUA table length mismatch")
	}
	for i, r := range runes {
		if r != '?' {
			dc027189e0ba4cdTable[i] = r
		}
	}
}

var (
	fontFaceBlockRe = regexp.MustCompile(`(?is)@font-face\s*\{[^}]*\}`)
	fontURLRe       = regexp.MustCompile(`(?i)((?:https?:)?//[A-Za-z0-9._:/-]+?/([A-Fa-f0-9]{8,32})\.(woff2?|ttf)(?:\?[^'"\)\s\\]*)?)`)

	trustedFontHostSuffixes = []string{
		"bytetos.com",
		"byteimg.com",
		"fqnovel.com",
		"snssdk.com",
	}
)

func isTrustedFontHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	for _, domain := range trustedFontHostSuffixes {
		if h == domain || strings.HasSuffix(h, "."+domain) {
			return true
		}
	}
	return false
}

// HasPUA reports whether s contains any Unicode BMP Private Use Area rune.
func HasPUA(s string) bool {
	for _, r := range s {
		if r >= bmpPUAStart && r <= bmpPUAEnd {
			return true
		}
	}
	return false
}

// DecodePUA decodes Fanqie PUA runes strictly when fontID equals DefaultFontID.
// When fontID differs or an unknown/absent PUA rune is encountered, those runes
// are preserved untouched and unmapped is returned as true.
func DecodePUA(s, fontID string) (string, bool) {
	if !HasPUA(s) {
		return s, false
	}
	if strings.ToLower(strings.TrimSpace(fontID)) != DefaultFontID {
		return s, true
	}

	var b strings.Builder
	b.Grow(len(s))
	unmapped := false
	for _, r := range s {
		if r >= puaTableStart && r <= puaTableEnd {
			if mapped := dc027189e0ba4cdTable[r-puaTableStart]; mapped != 0 {
				b.WriteRune(mapped)
				continue
			}
			unmapped = true
			b.WriteRune(r)
			continue
		}
		if r >= bmpPUAStart && r <= bmpPUAEnd {
			unmapped = true
		}
		b.WriteRune(r)
	}
	return b.String(), unmapped
}

// ExtractFontInfo extracts the active font ID and URL from SSR HTML/CSS,
// scoring all @font-face blocks and preferring trusted ByteDance awesome-font
// .woff URLs over .ttf/.woff2 and non-awesome-font entries.
func ExtractFontInfo(doc string) (fontID, fontURL string) {
	if blocks := fontFaceBlockRe.FindAllString(doc, -1); len(blocks) > 0 {
		bestScore := -1
		for _, block := range blocks {
			if id, u, score := pickBestFontURLScored(block); id != "" && score > bestScore {
				bestScore = score
				fontID, fontURL = id, u
			}
		}
		if fontID != "" {
			return fontID, fontURL
		}
	}
	id, u, _ := pickBestFontURLScored(doc)
	return id, u
}

func pickBestFontURLScored(s string) (fontID, fontURL string, bestScore int) {
	matches := fontURLRe.FindAllStringSubmatch(s, -1)
	bestScore = -1
	for _, m := range matches {
		if len(m) < 4 {
			continue
		}
		rawURL := normalizeFontURL(m[1])
		id := strings.ToLower(m[2])
		ext := strings.ToLower(m[3])

		score := 0
		if u, err := url.Parse(rawURL); err == nil && isTrustedFontHost(u.Hostname()) {
			score += 20
		}
		if strings.Contains(strings.ToLower(rawURL), "awesome-font") {
			score += 10
		}
		switch ext {
		case "woff":
			score += 3
		case "ttf":
			score += 2
		case "woff2":
			score += 1
		}
		if score > bestScore {
			bestScore = score
			fontID = id
			fontURL = rawURL
		}
	}
	return fontID, fontURL, bestScore
}

func normalizeFontURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	return raw
}
