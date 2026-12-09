// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	stdhtml "html"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

var skipSubtreeTags = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"iframe":   true,
	"object":   true,
	"embed":    true,
	"svg":      true,
	"form":     true,
	"input":    true,
	"button":   true,
	"textarea": true,
	"select":   true,
	"template": true,
	"head":     true,
	"meta":     true,
	"link":     true,
	"canvas":   true,
	"audio":    true,
	"video":    true,
}

var voidHTMLTags = map[string]bool{
	"area":   true,
	"base":   true,
	"br":     true,
	"col":    true,
	"embed":  true,
	"hr":     true,
	"img":    true,
	"input":  true,
	"link":   true,
	"meta":   true,
	"param":  true,
	"source": true,
	"track":  true,
	"wbr":    true,
}

var blockBreakTags = map[string]bool{
	"p":          true,
	"div":        true,
	"br":         true,
	"li":         true,
	"ul":         true,
	"ol":         true,
	"h1":         true,
	"h2":         true,
	"h3":         true,
	"h4":         true,
	"h5":         true,
	"h6":         true,
	"blockquote": true,
	"section":    true,
	"article":    true,
	"header":     true,
	"footer":     true,
	"hr":         true,
	"tr":         true,
	"pre":        true,
}

var adTokenSet = map[string]bool{
	"ad":            true,
	"ads":           true,
	"advert":        true,
	"advertisement": true,
	"adbox":         true,
	"adslot":        true,
	"adwrap":        true,
	"adwrapper":     true,
	"adbanner":      true,
	"sponsor":       true,
	"sponsored":     true,
	"promo":         true,
}

// SanitizeChapterHTML strips scripts, styles, dangerous embeds, anchor hrefs,
// and clearly marked ad blocks, returning trimmed non-empty plain-text paragraphs.
func SanitizeChapterHTML(raw string) []string {
	if raw == "" {
		return nil
	}
	if !strings.ContainsRune(raw, '<') {
		return splitPlainParagraphs(stdhtml.UnescapeString(raw))
	}

	z := html.NewTokenizer(strings.NewReader(raw))
	var (
		out       []string
		cur       strings.Builder
		skipStack []string
		inPara    int
	)
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		if s := cleanParagraph(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}

	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			flush()
			return out

		case html.StartTagToken:
			nameBytes, hasAttr := z.TagName()
			name := strings.ToLower(string(nameBytes))
			isVoid := voidHTMLTags[name]

			if len(skipStack) > 0 {
				if !isVoid {
					skipStack = append(skipStack, name)
				}
				continue
			}

			if skipSubtreeTags[name] || (hasAttr && isAdElement(z)) {
				if !isVoid {
					skipStack = append(skipStack, name)
				}
				if blockBreakTags[name] {
					flush()
				}
				continue
			}

			if blockBreakTags[name] {
				flush()
				if name == "p" {
					inPara++
				}
			}

		case html.SelfClosingTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if len(skipStack) == 0 && blockBreakTags[name] {
				flush()
			}

		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if len(skipStack) > 0 {
				if !voidHTMLTags[name] {
					for i := len(skipStack) - 1; i >= 0; i-- {
						if skipStack[i] == name {
							skipStack = skipStack[:i]
							break
						}
					}
				}
				continue
			}
			if blockBreakTags[name] {
				flush()
				if name == "p" && inPara > 0 {
					inPara--
				}
			}

		case html.TextToken:
			if len(skipStack) > 0 {
				continue
			}
			text := string(z.Text())
			if inPara == 0 && strings.ContainsRune(text, '\n') {
				lines := strings.Split(text, "\n")
				for i, line := range lines {
					cur.WriteString(line)
					if i < len(lines)-1 {
						flush()
					}
				}
				continue
			}
			cur.WriteString(text)
		}
	}
}

// StripHTMLText removes all HTML tags (including script/style contents),
// decodes HTML entities, and collapses whitespace into a single trimmed line.
func StripHTMLText(raw string) string {
	if raw == "" {
		return ""
	}
	if !strings.ContainsRune(raw, '<') {
		return cleanInlineText(stdhtml.UnescapeString(raw))
	}
	z := html.NewTokenizer(strings.NewReader(raw))
	var (
		b         strings.Builder
		skipStack []string
	)
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return cleanInlineText(b.String())
		case html.StartTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if len(skipStack) > 0 {
				if !voidHTMLTags[name] {
					skipStack = append(skipStack, name)
				}
				continue
			}
			if skipSubtreeTags[name] {
				if !voidHTMLTags[name] {
					skipStack = append(skipStack, name)
				}
				continue
			}
			if blockBreakTags[name] && b.Len() > 0 {
				b.WriteByte(' ')
			}
		case html.SelfClosingTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if len(skipStack) == 0 && blockBreakTags[name] && b.Len() > 0 {
				b.WriteByte(' ')
			}
		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			name := strings.ToLower(string(nameBytes))
			if len(skipStack) > 0 {
				if !voidHTMLTags[name] {
					for i := len(skipStack) - 1; i >= 0; i-- {
						if skipStack[i] == name {
							skipStack = skipStack[:i]
							break
						}
					}
				}
				continue
			}
			if blockBreakTags[name] && b.Len() > 0 {
				b.WriteByte(' ')
			}
		case html.TextToken:
			if len(skipStack) == 0 {
				b.Write(z.Text())
			}
		}
	}
}

func isAdElement(z *html.Tokenizer) bool {
	for {
		kBytes, vBytes, more := z.TagAttr()
		key := strings.ToLower(string(kBytes))
		val := strings.ToLower(string(vBytes))
		switch key {
		case "data-ad", "data-ad-id", "data-ad-slot", "data-advert":
			return true
		case "class", "id":
			if hasAdToken(val) {
				return true
			}
		}
		if !more {
			return false
		}
	}
}

func hasAdToken(attr string) bool {
	if attr == "" {
		return false
	}
	if strings.Contains(attr, "download-app") || strings.Contains(attr, "app-guide") || strings.Contains(attr, "fanqie-ad") || strings.Contains(attr, "reader-ad") || strings.Contains(attr, "byte-ad") {
		return true
	}
	fields := strings.FieldsFunc(attr, func(r rune) bool {
		return unicode.IsSpace(r) || r == '-' || r == '_' || r == ':'
	})
	for _, f := range fields {
		if adTokenSet[f] {
			return true
		}
	}
	return false
}

func splitPlainParagraphs(s string) []string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if p := cleanParagraph(line); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cleanParagraph(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !strings.ContainsAny(s, "\r\n\t\u00a0\u200b\ufeff") && !strings.Contains(s, "  ") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t', '\u00a0':
			if b.Len() > 0 {
				pendingSpace = true
			}
		case '\u200b', '\ufeff':
			continue
		default:
			if r == ' ' {
				if b.Len() > 0 {
					pendingSpace = true
				}
				continue
			}
			if pendingSpace {
				b.WriteByte(' ')
				pendingSpace = false
			}
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func cleanInlineText(s string) string {
	return cleanParagraph(s)
}
