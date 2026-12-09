package douyu

import (
	"bytes"
	"encoding/binary"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	sttHeaderSize        = 12
	sttClientMsgType     = 689
	maxMessagesPerPacket = 200
	maxDanmakuTextRunes  = 80
	superChatColor       = 0xfbbf24
)

var (
	sttChatSig       = []byte("chatmsg/")
	sttHeadChat      = []byte("type@=chatmsg/")
	sttSlashChat     = []byte("/type@=chatmsg/")
	sttHeadCommChat  = []byte("type@=comm_chatmsg/")
	sttSlashCommChat = []byte("/type@=comm_chatmsg/")

	sttHeadNN       = []byte("nn@=")
	sttSlashNN      = []byte("/nn@=")
	sttHeadTxt      = []byte("txt@=")
	sttSlashTxt     = []byte("/txt@=")
	sttHeadContent  = []byte("content@=")
	sttSlashContent = []byte("/content@=")
	sttHeadCol      = []byte("col@=")
	sttSlashCol     = []byte("/col@=")
	sttHeadCID      = []byte("cid@=")
	sttSlashCID     = []byte("/cid@=")
)

// EncodeSTT frames a Douyu STT command string into a 12-byte little-endian binary packet
// with trailing NUL byte (msgType=689 client-to-server).
func EncodeSTT(body string) []byte {
	pktLen := uint32(len(body) + 9)
	out := make([]byte, sttHeaderSize+len(body)+1)
	binary.LittleEndian.PutUint32(out[0:4], pktLen)
	binary.LittleEndian.PutUint32(out[4:8], pktLen)
	binary.LittleEndian.PutUint16(out[8:10], sttClientMsgType)
	out[10] = 0
	out[11] = 0
	copy(out[sttHeaderSize:], body)
	out[sttHeaderSize+len(body)] = 0
	return out
}

// DecodeSTTFrames decodes one or more concatenated Douyu STT binary frames,
// extracting up to 200 chatmsg and comm_chatmsg (SuperChat) items per packet.
func DecodeSTTFrames(buf []byte) []DanmakuMsg {
	return decodeSTTFramesAt(buf, time.Now())
}

func decodeSTTFramesAt(buf []byte, at time.Time) []DanmakuMsg {
	var out []DanmakuMsg
	off := 0
	for off+sttHeaderSize <= len(buf) && len(out) < maxMessagesPerPacket {
		pktLen := int(binary.LittleEndian.Uint32(buf[off : off+4]))
		if pktLen < 8 || pktLen > len(buf)-4-off {
			break
		}
		frameEnd := off + 4 + pktLen
		payloadEnd := frameEnd
		if payloadEnd > off+sttHeaderSize && buf[payloadEnd-1] == 0 {
			payloadEnd--
		}
		rawSlice := buf[off+sttHeaderSize : payloadEnd]
		off = frameEnd

		if !bytes.Contains(rawSlice, sttChatSig) {
			continue
		}
		if !utf8.Valid(rawSlice) {
			continue
		}

		isSC := hasSTTMarker(rawSlice, sttHeadCommChat, sttSlashCommChat)
		if !isSC && !hasSTTMarker(rawSlice, sttHeadChat, sttSlashChat) {
			continue
		}

		var rawTextBytes []byte
		if v, ok := extractSTTFieldBytes(rawSlice, sttHeadTxt, sttSlashTxt); ok {
			rawTextBytes = v
		} else if v, ok := extractSTTFieldBytes(rawSlice, sttHeadContent, sttSlashContent); ok {
			rawTextBytes = v
		}
		clean := normalizeDanmakuText(unescapeSTTBytes(rawTextBytes))
		if clean == "" {
			continue
		}

		var user string
		if nnBytes, ok := extractSTTFieldBytes(rawSlice, sttHeadNN, sttSlashNN); ok {
			user = strings.TrimSpace(unescapeSTTBytes(nnBytes))
		}

		var msgID string
		if cidBytes, ok := extractSTTFieldBytes(rawSlice, sttHeadCID, sttSlashCID); ok {
			msgID = strings.TrimSpace(unescapeSTTBytes(cidBytes))
		}

		var color uint32
		text := clean
		if isSC {
			color = superChatColor
			text = "[SC] " + clean
		} else if colBytes, ok := extractSTTFieldBytes(rawSlice, sttHeadCol, sttSlashCol); ok {
			color = mapDouyuColor(colBytes)
		}

		out = append(out, DanmakuMsg{
			ID:        msgID,
			User:      user,
			Text:      text,
			Color:     color,
			SuperChat: isSC,
			At:        at,
		})
	}
	return out
}

func hasSTTMarker(raw, headPat, slashPat []byte) bool {
	return bytes.HasPrefix(raw, headPat) || bytes.Contains(raw, slashPat)
}

func extractSTTFieldBytes(raw, headPat, slashPat []byte) ([]byte, bool) {
	if bytes.HasPrefix(raw, headPat) {
		rest := raw[len(headPat):]
		if end := bytes.IndexByte(rest, '/'); end >= 0 {
			return rest[:end], true
		}
		return rest, true
	}
	if idx := bytes.Index(raw, slashPat); idx >= 0 {
		rest := raw[idx+len(slashPat):]
		if end := bytes.IndexByte(rest, '/'); end >= 0 {
			return rest[:end], true
		}
		return rest, true
	}
	return nil, false
}

func unescapeSTTBytes(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if bytes.IndexByte(raw, '@') < 0 {
		return string(raw)
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '@' && i+1 < len(raw) {
			switch raw[i+1] {
			case 'S':
				b.WriteByte('/')
				i++
				continue
			case 'A':
				b.WriteByte('@')
				i++
				continue
			}
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

func mapDouyuColor(code []byte) uint32 {
	if len(code) != 1 {
		return 0
	}
	switch code[0] {
	case '1':
		return 0xff4d4f
	case '2':
		return 0x38bdf8
	case '3':
		return 0x4ade80
	case '4':
		return 0xfb923c
	case '5':
		return 0xc084fc
	case '6':
		return 0xf472b6
	default:
		return 0
	}
}

func normalizeDanmakuText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= maxDanmakuTextRunes && isCleanSingleSpaceASCIIOrUTF8(trimmed) {
		return trimmed
	}

	var out strings.Builder
	out.Grow(min(len(trimmed), 120))
	inWS := false
	runeCount := 0
	for _, ch := range trimmed {
		if unicode.IsSpace(ch) {
			if runeCount > 0 {
				inWS = true
			}
			continue
		}
		if inWS {
			if runeCount+1 >= maxDanmakuTextRunes {
				break
			}
			out.WriteByte(' ')
			runeCount++
			inWS = false
		}
		out.WriteRune(ch)
		runeCount++
		if runeCount >= maxDanmakuTextRunes {
			break
		}
	}
	return out.String()
}

func isCleanSingleSpaceASCIIOrUTF8(s string) bool {
	prevSpace := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return false
		}
		if b == ' ' {
			if prevSpace {
				return false
			}
			prevSpace = true
			continue
		}
		prevSpace = false
		// Non-ASCII whitespace (e.g. NBSP 0xC2 0xA0, ideographic space 0xE3 0x80 0x80) takes the rune slow path.
		if b == 0xc2 || b == 0xe2 || b == 0xe3 {
			return false
		}
	}
	return true
}
