package dy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Direct-message images go to Douyin's own upload space, not an outside
// image host: the web page's IM uploader asks /aweme/v1/web/im/upload/config/v2
// for temporary VOD credentials, applies, posts the bytes and commits, and
// the message carries the committed object's URI, its secret key and MD5.
// Douyin encrypts the object with the key from the apply's AdvanceOption;
// the secret key in the commit is what the receiver decrypts it with.

const (
	imUploadConfigURL = "https://www.douyin.com/aweme/v1/web/im/upload/config/v2/?device_platform=webapp&aid=6383"
	imVODHost         = "vod.bytedanceapi.com"
	imVODRegion       = "cn-north-1"
	imVODService      = "vod"
	imVODVersion      = "2020-11-19"
	maxDMImageBytes   = 20 << 20
)

// imUploadAuth is a set of temporary VOD credentials for the DM upload space.
type imUploadAuth struct {
	AccessKey    string
	SecretKey    string
	SessionToken string
	SpaceName    string
}

// imUpload is an uploaded DM image: the object URI, its secret key and its
// plaintext MD5, all as the commit returned them.
type imUpload struct {
	URI, Skey, MD5 string
}

// uploadDMImage uploads data to Douyin's DM image space and returns its
// object and keys.
func (c *Client) uploadDMImage(data []byte, fileName string) (imUpload, error) {
	if len(data) > maxDMImageBytes {
		return imUpload{}, fmt.Errorf("图片超过 %d MB，抖音不支持上传", maxDMImageBytes>>20)
	}
	auth, err := c.imUploadAuth()
	if err != nil {
		return imUpload{}, err
	}
	httpClient := c.http
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 120 * time.Second}
	}
	now := c.now()
	addr, err := applyDMUpload(httpClient, auth, len(data), now)
	if err != nil {
		return imUpload{}, err
	}
	if err := putDMUpload(httpClient, addr, data, auth, fileName); err != nil {
		return imUpload{}, err
	}
	return commitDMUpload(httpClient, auth, addr, now)
}

// imUploadAuth asks Douyin for the DM upload space's credentials. The reply
// holds several spaces sharing one key pair; the public image one is the
// one DM images go to (public_file_config commits without a secret key,
// which leaves the receiver unable to open the file).
func (c *Client) imUploadAuth() (imUploadAuth, error) {
	req, err := http.NewRequest("GET", imUploadConfigURL, nil)
	if err != nil {
		return imUploadAuth{}, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Referer", "https://www.douyin.com/")
	req.Header.Set("Cookie", c.requestCookies().cookie)
	httpClient := c.http
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return imUploadAuth{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return imUploadAuth{}, err
	}
	if resp.StatusCode != 200 {
		return imUploadAuth{}, fmt.Errorf("获取私信上传凭证失败（HTTP %d）", resp.StatusCode)
	}
	var root any
	if err := json.Unmarshal(b, &root); err != nil {
		return imUploadAuth{}, fmt.Errorf("私信上传凭证无法解析：%w", err)
	}
	cfg, ok := findJSONKey(root, "public_image_config").(map[string]any)
	if !ok {
		return imUploadAuth{}, errors.New("抖音没有返回私信图片上传空间")
	}
	auth := imUploadAuth{
		AccessKey:    jsonString(cfg, "access_key_id"),
		SecretKey:    jsonString(cfg, "secret_access_key"),
		SessionToken: jsonString(cfg, "session_token"),
		SpaceName:    jsonString(cfg, "space_name"),
	}
	if auth.SpaceName == "" {
		auth.SpaceName = "zhenzhen"
	}
	if auth.AccessKey == "" || auth.SecretKey == "" || auth.SessionToken == "" {
		return imUploadAuth{}, errors.New("抖音返回的私信上传凭证不完整")
	}
	return auth, nil
}

// findJSONKey walks v for the first object under key.
func findJSONKey(v any, key string) any {
	switch x := v.(type) {
	case map[string]any:
		if got, ok := x[key]; ok {
			return got
		}
		for _, child := range x {
			if got := findJSONKey(child, key); got != nil {
				return got
			}
		}
	case []any:
		for _, child := range x {
			if got := findJSONKey(child, key); got != nil {
				return got
			}
		}
	}
	return nil
}

func jsonString(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// dmUploadAddr is where a DM image's bytes go before the commit.
type dmUploadAddr struct {
	Host, StoreURI, Auth, SessionKey, EncryptionKey string
}

// applyDMUpload asks for a place to upload the image and the key Douyin
// encrypts it with.
func applyDMUpload(httpClient *http.Client, auth imUploadAuth, size int, now time.Time) (dmUploadAddr, error) {
	params := map[string]string{
		"Action":       "ApplyUploadInner",
		"Version":      imVODVersion,
		"SpaceName":    auth.SpaceName,
		"FileType":     "image",
		"IsInner":      "1",
		"NeedFallback": "true",
		"FileSize":     fmt.Sprint(size),
		"OpenGcmEnc":   "true",
	}
	body, err := doVOD(httpClient, http.MethodGet, params, nil, auth, now)
	if err != nil {
		return dmUploadAddr{}, fmt.Errorf("申请私信图片上传失败：%w", err)
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return dmUploadAddr{}, fmt.Errorf("申请私信图片上传返回的数据无法解析：%w", err)
	}
	var addr dmUploadAddr
	var src map[string]any
	if r, ok := findJSONKey(root, "Result").(map[string]any); ok {
		if ua, ok := r["UploadAddress"].(map[string]any); ok {
			src = ua
		}
		if src == nil {
			if inner, ok := r["InnerUploadAddress"].(map[string]any); ok {
				if nodes, ok := inner["UploadNodes"].([]any); ok && len(nodes) > 0 {
					src, _ = nodes[0].(map[string]any)
				}
				if src == nil {
					addr.SessionKey = jsonString(inner, "SessionKey")
				}
			}
		}
	}
	if src == nil {
		return dmUploadAddr{}, errors.New("抖音没有返回私信图片上传地址")
	}
	if hosts, ok := src["UploadHosts"].([]any); ok && len(hosts) > 0 {
		addr.Host, _ = hosts[0].(string)
	}
	if addr.Host == "" {
		addr.Host = jsonString(src, "UploadHost")
	}
	if infos, ok := src["StoreInfos"].([]any); ok && len(infos) > 0 {
		if si, ok := infos[0].(map[string]any); ok {
			addr.StoreURI = jsonString(si, "StoreUri")
			addr.Auth = jsonString(si, "Auth")
		}
	}
	if addr.SessionKey == "" {
		addr.SessionKey = jsonString(src, "SessionKey")
	}
	if adv, ok := findJSONKey(root, "AdvanceOption").(map[string]any); ok {
		addr.EncryptionKey = jsonString(adv, "EncryptionKey")
	}
	if addr.Host == "" || addr.StoreURI == "" || addr.Auth == "" {
		return dmUploadAddr{}, errors.New("抖音返回的私信图片上传地址不完整")
	}
	return addr, nil
}

// putDMUpload posts the image's bytes to the store; the CRC32 is lowercase
// hex, as the store rejects uppercase.
func putDMUpload(httpClient *http.Client, addr dmUploadAddr, data []byte, auth imUploadAuth, fileName string) error {
	u := "https://" + addr.Host + "/upload/v1/" + addr.StoreURI
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", addr.Auth)
	req.Header.Set("Content-CRC32", fmt.Sprintf("%08x", crc32.ChecksumIEEE(data)))
	req.Header.Set("Content-Type", "application/octet-stream")
	if addr.EncryptionKey != "" {
		req.Header.Set("X-Upload-Server-Gcm-Encryption-Mode", "aes-256-gcm")
		req.Header.Set("X-Upload-Server-Gcm-Encryption-Key", addr.EncryptionKey)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("上传私信图片失败（HTTP %d）", resp.StatusCode)
	}
	var r struct {
		Code    int
		Message string
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Code != 2000 {
		if r.Message != "" {
			return fmt.Errorf("上传私信图片失败（%d：%s）", r.Code, r.Message)
		}
		return errors.New("上传私信图片失败")
	}
	return nil
}

// commitDMUpload completes the upload and reads the object's URI, secret key
// and MD5, which the message carries.
func commitDMUpload(httpClient *http.Client, auth imUploadAuth, addr dmUploadAddr, now time.Time) (imUpload, error) {
	params := map[string]string{
		"Action":    "CommitUploadInner",
		"Version":   imVODVersion,
		"SpaceName": auth.SpaceName,
	}
	if addr.EncryptionKey != "" {
		// The commit only returns the object's Encryption (and so its secret
		// key) when the apply's key is passed in the query.
		params["EncryptionMode"] = "3"
		params["EncryptionKey"] = addr.EncryptionKey
	}
	payload, _ := json.Marshal(map[string]any{
		"SessionKey": addr.SessionKey,
		"Functions": []any{map[string]any{
			"Name": "Encryption",
			"Input": map[string]any{
				"Config":       map[string]any{"copies": "cipher_v2"},
				"PolicyParams": map[string]any{"policy-set": "check,thumb,medium,large"},
			},
		}},
	})
	body, err := doVOD(httpClient, http.MethodPost, params, payload, auth, now)
	if err != nil {
		return imUpload{}, fmt.Errorf("提交私信图片上传失败：%w", err)
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return imUpload{}, fmt.Errorf("提交私信图片上传返回的数据无法解析：%w", err)
	}
	enc, ok := findJSONKey(root, "Encryption").(map[string]any)
	if !ok {
		return imUpload{}, errors.New("抖音没有返回私信图片的加密信息")
	}
	up := imUpload{
		URI:  jsonString(enc, "Uri"),
		Skey: jsonString(enc, "SecretKey"),
		MD5:  jsonString(enc, "SourceMd5"),
	}
	if up.URI == "" || up.Skey == "" {
		return imUpload{}, errors.New("抖音返回的私信图片信息不完整")
	}
	return up, nil
}

// doVOD makes one signed VOD request and returns its body.
func doVOD(httpClient *http.Client, method string, params map[string]string, body []byte, auth imUploadAuth, now time.Time) ([]byte, error) {
	req, err := signedVOD(method, params, body, auth, now)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return b, nil
}

// signedVOD signs a VOD request with AWS4-HMAC-SHA256, over host,
// x-amz-date and x-amz-security-token, as the web page's uploader does.
func signedVOD(method string, params map[string]string, body []byte, auth imUploadAuth, now time.Time) (*http.Request, error) {
	amzDate := now.UTC().Format("20060102T150405Z")
	payloadHash := sha256Hex(body)
	headers := map[string]string{
		"host":                 imVODHost,
		"x-amz-date":           amzDate,
		"x-amz-security-token": auth.SessionToken,
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(strings.TrimSpace(headers[k]))
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(names, ";")
	canonReq := strings.Join([]string{
		method,
		"/",
		aws4CanonicalQuery(params),
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	day := amzDate[:8]
	scope := strings.Join([]string{day, imVODRegion, imVODService, "aws4_request"}, "/")
	toSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, sha256Hex([]byte(canonReq))}, "\n")
	kDate := hmacSHA256([]byte("AWS4"+auth.SecretKey), day)
	kRegion := hmacSHA256(kDate, imVODRegion)
	kService := hmacSHA256(kRegion, imVODService)
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := fmt.Sprintf("%x", hmacSHA256(kSigning, toSign))
	authorization := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", auth.AccessKey, scope, signedHeaders, sig)

	rawURL := "https://" + imVODHost + "/?" + aws4CanonicalQuery(params)
	req, err := http.NewRequest(method, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = imVODHost
	req.Header.Set("Authorization", authorization)
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-security-token", auth.SessionToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// escapeQuery is kept for tests that build a VOD URL by hand.
func escapeQuery(params map[string]string) string {
	u := url.Values{}
	for k, v := range params {
		u.Set(k, v)
	}
	return u.Encode()
}
