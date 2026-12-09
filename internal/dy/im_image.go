package dy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// Douyin omits signed URLs from some sent image messages. Resolve their OIDs
// with the same image conversion endpoint used by its web client.
type dmImageCache struct {
	URL   string
	Until time.Time
}

func (c *Client) resolveDMImages(chats []Chat) {
	var pending []string
	seen := map[string]bool{}
	c.imImageMu.Lock()
	defer c.imImageMu.Unlock()
	for i := range chats {
		for j := range chats[i].Msgs {
			im := chats[i].Msgs[j].Image
			if im == nil || im.Full != "" || im.OID == "" {
				continue
			}
			if cached, ok := c.imImageURLs[im.OID]; ok && time.Now().Before(cached.Until) {
				im.Full, im.Thumb = cached.URL, cached.URL
				continue
			}
			if !seen[im.OID] {
				seen[im.OID] = true
				pending = append(pending, im.OID)
			}
		}
	}
	for len(pending) > 0 {
		n := min(40, len(pending))
		batch := pending[:n]
		pending = pending[n:]
		c.buildDMImageURLs(batch)
	}
	for i := range chats {
		for j := range chats[i].Msgs {
			im := chats[i].Msgs[j].Image
			if im != nil && im.Full == "" {
				if cached, ok := c.imImageURLs[im.OID]; ok && time.Now().Before(cached.Until) {
					im.Full, im.Thumb = cached.URL, cached.URL
				}
			}
		}
	}
}

// Caller holds imImageMu. A failed conversion is cached briefly to keep inbox
// refreshes from repeatedly requesting an unavailable image.
func (c *Client) buildDMImageURLs(oids []string) {
	params := make([]map[string]string, 0, len(oids))
	for _, oid := range oids {
		params = append(params, map[string]string{"uri": oid, "format": "tplv-x-get:large.image", "tpl": "%s://%v/%v~%v"})
	}
	body, _ := json.Marshal(map[string]any{"convert_params": params})
	query := url.Values{"device_platform": {"webapp"}, "aid": {"6383"}, "channel": {"channel_pc_web"}, "pc_client_type": {"1"}, "update_version_code": {"170400"}, "version_code": {"170400"}, "version_name": {"17.4.0"}, "cookie_enabled": {"true"}, "platform": {"PC"}}
	req, err := http.NewRequest(http.MethodPost, "https://www.douyin.com/aweme/v1/web/privacy/batch_build_image/?"+query.Encode(), bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Origin", "https://www.douyin.com")
	req.Header.Set("Referer", "https://www.douyin.com/")
	req.Header.Set("x-secsdk-csrf-token", "DOWNGRADE")
	req.Header.Set("Cookie", c.requestCookies().cookie)
	resp, err := c.http.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var result struct {
		Data struct {
			PackResults []struct {
				URLList []string `json:"UrlList"`
			} `json:"pack_results"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&result) != nil {
		return
	}
	if c.imImageURLs == nil {
		c.imImageURLs = make(map[string]dmImageCache)
	}
	for i, oid := range oids {
		var raw string
		if i < len(result.Data.PackResults) {
			raw = dmImageURL(result.Data.PackResults[i].URLList)
		}
		until := time.Now().Add(time.Minute)
		if raw != "" {
			until = time.Now().Add(15 * time.Minute)
		}
		c.imImageURLs[oid] = dmImageCache{URL: raw, Until: until}
	}
}
