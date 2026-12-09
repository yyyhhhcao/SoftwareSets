package dy

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// DMImage downloads and decrypts a normal private-message picture. The upload
// pipeline stores a cipher_v2 copy: 12-byte GCM nonce, ciphertext, 16-byte tag.
// Its 64-character hex secret key is carried in the message's resource_url.
func (c *Client) DMImage(rawURL, secretKey string) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".douyinpic.com") {
		return nil, errors.New("私信图片地址不属于抖音图片服务")
	}
	key, err := hex.DecodeString(secretKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("私信图片密钥无效")
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Referer", "https://www.douyin.com/")
	client := c.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("私信图片下载失败：HTTP %d", resp.StatusCode)
	}
	// io.LimitReader's extra byte lets us reject oversized ciphertext rather
	// than trying to decrypt an incomplete image.
	const maxCiphertext = maxDMImageBytes + 12 + 16
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCiphertext+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCiphertext || len(data) < 28 {
		return nil, errors.New("私信图片数据大小无效")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if err != nil {
		return nil, errors.New("私信图片解密失败")
	}
	if !strings.HasPrefix(http.DetectContentType(plain), "image/") {
		return nil, errors.New("私信图片格式无效")
	}
	return plain, nil
}
