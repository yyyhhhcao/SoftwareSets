package live

import (
	"context"
	"crypto/tls"
	"strings"
	"sync"
	"time"
)

const (
	DesktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36 Edg/136.0.0.0"
	MobileUA  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
)

type Platform string

const (
	PlatformHuya   Platform = "huya"
	PlatformDouyu  Platform = "douyu"
	PlatformBili   Platform = "bilibili"
	PlatformDouyin Platform = "douyin"
	PlatformWeb    Platform = "web"
)

func IsLivePlatform(p Platform) bool {
	switch p {
	case PlatformHuya, PlatformDouyu, PlatformBili, PlatformDouyin:
		return true
	default:
		return false
	}
}

func IsValidPlatform(p Platform) bool {
	return IsLivePlatform(p) || p == PlatformWeb
}

func CanonicalURL(platform Platform, roomID string) string {
	cleanID := strings.TrimLeft(strings.TrimSpace(roomID), "/")
	switch platform {
	case PlatformHuya:
		if cleanID == "" {
			return "https://www.huya.com"
		}
		return "https://www.huya.com/" + cleanID
	case PlatformDouyu:
		if cleanID == "" {
			return "https://www.douyu.com"
		}
		return "https://www.douyu.com/" + cleanID
	case PlatformBili:
		if cleanID == "" {
			return "https://live.bilibili.com"
		}
		return "https://live.bilibili.com/" + cleanID
	case PlatformDouyin:
		if cleanID == "" || cleanID == "home" {
			return "https://live.douyin.com"
		}
		return "https://live.douyin.com/" + cleanID
	default:
		return cleanID
	}
}

type LiveState string

const (
	StateLive    LiveState = "live"
	StateReplay  LiveState = "replay"
	StateOffline LiveState = "offline"
	StateUnknown LiveState = "unknown"
)

type RoomStatus struct {
	Platform   Platform  `json:"platform"`
	RoomID     string    `json:"roomId"`
	RealRoomID string    `json:"realRoomId,omitempty"`
	Title      string    `json:"title,omitempty"`
	Anchor     string    `json:"anchor,omitempty"`
	Category   string    `json:"category,omitempty"`
	Cover      string    `json:"cover,omitempty"`
	Avatar     string    `json:"avatar,omitempty"`
	State      LiveState `json:"state"`
	CheckedAt  time.Time `json:"checkedAt"`
}

type Quality struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Bitrate int    `json:"bitrate,omitempty"`
	Active  bool   `json:"active"`
	Locked  bool   `json:"locked,omitempty"`
}

type Line struct {
	ID          string            `json:"id"`
	Label       string            `json:"label"`
	URL         string            `json:"url,omitempty"`
	FallbackURL string            `json:"fallbackUrl,omitempty"`
	Protocol    string            `json:"protocol,omitempty"`
	Codec       string            `json:"codec,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Active      bool              `json:"active"`
}

type StreamPlan struct {
	Platform       Platform          `json:"platform"`
	RoomID         string            `json:"roomId"`
	RealRoomID     string            `json:"realRoomId,omitempty"`
	Title          string            `json:"title,omitempty"`
	Anchor         string            `json:"anchor,omitempty"`
	Category       string            `json:"category,omitempty"`
	State          LiveState         `json:"state"`
	FlvURL         string            `json:"flvUrl,omitempty"`
	FlvFallbackURL string            `json:"flvFallbackUrl,omitempty"`
	HlsURL         string            `json:"hlsUrl,omitempty"`
	Referer        string            `json:"referer,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Qualities      []Quality         `json:"qualities,omitempty"`
	Lines          []Line            `json:"lines,omitempty"`
}

type StreamRequest struct {
	Platform     Platform `json:"platform"`
	RoomID       string   `json:"roomId"`
	QualityID    string   `json:"qualityId,omitempty"`
	LineID       string   `json:"lineId,omitempty"`
	AutoHighest  bool     `json:"autoHighest"`
	SupportsHEVC bool     `json:"supportsHevc"`
}

type DanmakuMsg struct {
	ID        string    `json:"id,omitempty"`
	Platform  Platform  `json:"platform"`
	User      string    `json:"user"`
	Text      string    `json:"text"`
	Color     uint32    `json:"color,omitempty"`
	Mode      uint8     `json:"mode,omitempty"`
	SuperChat bool      `json:"superChat,omitempty"`
	Price     int       `json:"price,omitempty"`
	At        time.Time `json:"at"`
}

type SearchRoom struct {
	Platform   Platform  `json:"platform"`
	RoomID     string    `json:"roomId"`
	Title      string    `json:"title"`
	Anchor     string    `json:"anchor"`
	Category   string    `json:"category,omitempty"`
	Cover      string    `json:"cover,omitempty"`
	Avatar     string    `json:"avatar,omitempty"`
	Online     int64     `json:"online,omitempty"`
	OnlineText string    `json:"onlineText,omitempty"`
	State      LiveState `json:"state"`
}

var legacyCipherSuites = sync.OnceValue(func() []uint16 {
	var ids []uint16
	for _, cs := range tls.CipherSuites() {
		ids = append(ids, cs.ID)
	}
	return append(ids,
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	)
})

// LegacyCipherSuites returns Go's default TLS cipher suites plus TLS 1.2 RSA-GCM
// suites required by legacy live CDN and danmaku edges (such as danmuproxy.douyu.com:8506).
func LegacyCipherSuites() []uint16 {
	return legacyCipherSuites()
}

type danmakuStatusKey struct{}

// DanmakuStatusFunc reports live danmaku transport transitions (online=true once
// the WebSocket or poller handshake succeeds; online=false when disconnecting or
// backing off before reconnect).
type DanmakuStatusFunc func(online bool, err error)

func WithDanmakuStatus(ctx context.Context, fn DanmakuStatusFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, danmakuStatusKey{}, fn)
}

func NotifyDanmakuStatus(ctx context.Context, online bool, err error) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(danmakuStatusKey{}).(DanmakuStatusFunc); ok && fn != nil {
		fn(online, err)
	}
}

type Provider interface {
	Platform() Platform
	CheckStatus(ctx context.Context, roomID string) (RoomStatus, error)
	ResolveStream(ctx context.Context, req StreamRequest) (StreamPlan, error)
	ConnectDanmaku(ctx context.Context, roomID string, onMsg func(DanmakuMsg)) error
}
