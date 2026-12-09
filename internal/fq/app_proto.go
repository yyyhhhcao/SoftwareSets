// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// app_proto.go implements the anonymous device registration envelope and the
// chapter-content key exchange of Fanqie Novel (com.dragon.read), ported from
// openfanqie (MIT, J3n5en/openfanqie): src/protocol/{ttEncrypt,register}.js
// and src/crypt/book.js.

const (
	appAid          = "1967"
	appVersionName  = "6.1.7.32"
	appVersionCode  = "61732"
	appPackage      = "com.dragon.read"
	appName         = "novelapp"
	appDevicePlat   = "android"
	appAPIHost      = "api5-normal-sinfonlinea.fqnovel.com"
	appRegisterHost = "log5-applog-lq.fqnovel.com"
	appRegisterPath = "/service/2/device_register/"

	// registerContentKeyStatic wraps the key-exchange payload; from the app's
	// RegisterKeyHelper.
	registerContentKeyStatic = "ac25c67ddd8f38c1b37a2348828e222e"
)

// appDevice describes the phone the anonymous install pretends to be.
type appDevice struct {
	Brand      string
	Model      string
	OSVersion  string
	OSAPI      int
	Build      string
	Resolution string
	DPI        int
	Channel    string
}

func defaultAppDevice() appDevice {
	return appDevice{
		Brand:      "Xiaomi",
		Model:      "23127PN0CC",
		OSVersion:  "14",
		OSAPI:      34,
		Build:      "UKQ1.230804.001",
		Resolution: "1200*2670",
		DPI:        460,
		Channel:    "xiaomi_1967_64",
	}
}

func appUserAgent(d appDevice) string {
	return appPackage + "/" + appVersionCode +
		" (Linux; U; Android " + d.OSVersion + "; zh_CN; " + d.Model +
		"; Build/" + d.Build +
		"; Cronet/TTNetVersion:8d40f833 2026-03-03 QuicVersion:21ac1950 2025-11-18)"
}

// appProfile is one anonymous install. The local identity half is generated
// before registration; the server ids arrive afterwards.
type appProfile struct {
	CDID       string `json:"cdid"`
	OpenUDID   string `json:"openudid"`
	ClientUDID string `json:"clientudid"`
	OAID       string `json:"oaid"`
	ReqID      string `json:"req_id"`

	DeviceID  string `json:"device_id,omitempty"`
	InstallID string `json:"install_id,omitempty"`

	TTReq          string `json:"ttreq,omitempty"`
	StoreRegion    string `json:"store_region,omitempty"`
	StoreRegionSrc string `json:"store_region_src,omitempty"`

	CreatedAt time.Time `json:"created_at"`
}

func newUUID(randBytes []byte) string {
	b := append([]byte{}, randBytes[:16]...)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	var s [36]byte
	hex.Encode(s[0:8], b[0:4])
	s[8] = '-'
	hex.Encode(s[9:13], b[4:6])
	s[13] = '-'
	hex.Encode(s[14:18], b[6:8])
	s[18] = '-'
	hex.Encode(s[19:23], b[8:10])
	s[23] = '-'
	hex.Encode(s[24:36], b[10:16])
	return string(s[:])
}

// newAppProfile fills the identity with cryptographic randomness.
func newAppProfile(now time.Time) (*appProfile, error) {
	var raw [72]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	return &appProfile{
		CDID:       newUUID(raw[0:16]),
		OpenUDID:   hex.EncodeToString(raw[16:24]),
		ClientUDID: newUUID(raw[24:40]),
		OAID:       newUUID(raw[40:56]),
		ReqID:      newUUID(raw[56:72]),
		CreatedAt:  now.UTC(),
	}, nil
}

// --- tt-data envelope ---

var (
	ttEncryptConstant = mustHexFQ("4dd4c2e6b83162090e52b3c7a6733ba41cb2462b829ab58a196b39db57177524f49baf7f08e8d68d26a72e37c1a95a2f1f05a51892aef2949732b62a38aadd58")
	ttEncryptPrefix   = mustHexFQ("3176c9b6d71579d7e82179c9e7cbde787b54d541bad3b15f2e8fed92293fa25a")
)

func mustHexFQ(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func sha512Of(data []byte) []byte {
	sum := sha512.Sum512(data)
	return sum[:]
}

func ttEncrypt(input []byte) []byte {
	prefixHash := sha512Of(ttEncryptPrefix)
	keyIV := sha512Of(append(append([]byte{}, prefixHash...), ttEncryptConstant...))
	digest := sha512Of(input)
	plain := append(append([]byte{}, digest...), input...)
	padding := 16 - len(plain)%16
	for i := 0; i < padding; i++ {
		plain = append(plain, byte(padding))
	}
	block, err := aes.NewCipher(keyIV[:16])
	if err != nil {
		panic(err)
	}
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, keyIV[16:32]).CryptBlocks(out, plain)
	return append(append([]byte{0x74, 0x63, 0x05, 0x10, 0x00, 0x00}, ttEncryptPrefix...), out...)
}

// --- registration body ---

type bootstrapOAID struct {
	ReqID           string `json:"req_id"`
	HwIDVersionCode string `json:"hw_id_version_code"`
	TakeMs          string `json:"take_ms"`
	IsTrackLimited  string `json:"is_track_limited"`
	QueryTimes      string `json:"query_times"`
	ID              string `json:"id"`
	Time            string `json:"time"`
}

// registerHeader order mirrors the app's ss_app_log envelope; encoding/json
// emits struct fields in declaration order, which is what HEADER_ORDER wants.
type registerHeader struct {
	DisplayName         string        `json:"display_name"`
	UpdateVersionCode   int           `json:"update_version_code"`
	ManifestVersionCode int           `json:"manifest_version_code"`
	AppVersionMinor     string        `json:"app_version_minor"`
	Aid                 int           `json:"aid"`
	Channel             string        `json:"channel"`
	Package             string        `json:"package"`
	AppVersion          string        `json:"app_version"`
	VersionCode         int           `json:"version_code"`
	OS                  string        `json:"os"`
	OSVersion           string        `json:"os_version"`
	OSAPI               int           `json:"os_api"`
	DeviceModel         string        `json:"device_model"`
	DeviceBrand         string        `json:"device_brand"`
	DeviceManufacturer  string        `json:"device_manufacturer"`
	CPUABI              string        `json:"cpu_abi"`
	Language            string        `json:"language"`
	Timezone            int           `json:"timezone"`
	Access              string        `json:"access"`
	Region              string        `json:"region"`
	TzName              string        `json:"tz_name"`
	TzOffset            int           `json:"tz_offset"`
	CDID                string        `json:"cdid"`
	OpenUDID            string        `json:"openudid"`
	ClientUDID          string        `json:"clientudid"`
	IPv6List            []string      `json:"ipv6_list"`
	SimSerialNumber     []string      `json:"sim_serial_number"`
	OAID                bootstrapOAID `json:"oaid"`
	OAIDMaySupport      bool          `json:"oaid_may_support"`
	ReqID               string        `json:"req_id"`
	DevicePlatform      string        `json:"device_platform"`
	GuestMode           int           `json:"guest_mode"`
	IsSystemApp         int           `json:"is_system_app"`
	SDKFlavor           string        `json:"sdk_flavor"`
	DeviceID            string        `json:"device_id"`
	InstallID           string        `json:"install_id"`
}

func buildRegisterPlaintext(p *appProfile, d appDevice, nowMillis int64) ([]byte, error) {
	aid, verCode := 1967, 61732
	header := registerHeader{
		DisplayName:         "番茄免费小说",
		UpdateVersionCode:   verCode,
		ManifestVersionCode: verCode,
		AppVersionMinor:     appVersionName,
		Aid:                 aid,
		Channel:             d.Channel,
		Package:             appPackage,
		AppVersion:          appVersionName,
		VersionCode:         verCode,
		OS:                  "Android",
		OSVersion:           d.OSVersion,
		OSAPI:               d.OSAPI,
		DeviceModel:         d.Model,
		DeviceBrand:         d.Brand,
		DeviceManufacturer:  d.Brand,
		CPUABI:              "arm64-v8a",
		Language:            "zh",
		Timezone:            8,
		Access:              "wifi",
		Region:              "CN",
		TzName:              "Asia/Shanghai",
		TzOffset:            28800,
		CDID:                p.CDID,
		OpenUDID:            p.OpenUDID,
		ClientUDID:          p.ClientUDID,
		IPv6List:            []string{},
		SimSerialNumber:     []string{},
		OAID: bootstrapOAID{
			ReqID:           p.OAID,
			HwIDVersionCode: "0",
			TakeMs:          "6",
			IsTrackLimited:  "false",
			QueryTimes:      "1",
			ID:              p.OAID,
			Time:            fmt.Sprint(nowMillis - 200),
		},
		OAIDMaySupport: true,
		ReqID:          p.ReqID,
		DevicePlatform: appDevicePlat,
		GuestMode:      0,
		IsSystemApp:    0,
		SDKFlavor:      "china",
		DeviceID:       "0",
		InstallID:      "0",
	}
	hb, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	return []byte(`{"magic_tag":"ss_app_log","header":` + string(hb) + `,"_gen_time":` + fmt.Sprint(nowMillis) + `}`), nil
}

func buildRegisterBody(p *appProfile, d appDevice, nowMillis int64) ([]byte, error) {
	plain, err := buildRegisterPlaintext(p, d, nowMillis)
	if err != nil {
		return nil, err
	}
	var gz bytes.Buffer
	w, err := gzip.NewWriterLevel(&gz, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	w.Header.ModTime = time.UnixMilli(nowMillis).UTC()
	w.Header.OS = 255
	if _, err := w.Write(plain); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return ttEncrypt(gz.Bytes()), nil
}

// --- chapter content key ---

func aesCBCCrypt(encrypt bool, key, iv, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("fq: aes cbc input not a multiple of block size")
	}
	out := make([]byte, len(data))
	if encrypt {
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
	} else {
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	}
	return out, nil
}

func pkcs7Pad(data []byte) []byte {
	padding := aes.BlockSize - len(data)%aes.BlockSize
	out := append([]byte{}, data...)
	for i := 0; i < padding; i++ {
		out = append(out, byte(padding))
	}
	return out
}

func pkcs7Unpad(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("fq: invalid pkcs7 length")
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(data) {
		return nil, fmt.Errorf("fq: invalid pkcs7 padding")
	}
	for i := len(data) - pad; i < len(data); i++ {
		if data[i] != byte(pad) {
			return nil, fmt.Errorf("fq: invalid pkcs7 padding")
		}
	}
	return data[:len(data)-pad], nil
}

func le64v(v int64) []byte {
	var b [8]byte
	for i := 0; i < 8; i++ {
		b[i] = byte(uint64(v) >> uint(8*i))
	}
	return b[:]
}

func parseID64(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.ParseInt(s, 10, 64)
}

// buildRegisterKeyContentBase64 builds the POST content field:
// base64( iv(16 ascii) || AES-128-CBC( LE64(deviceId) || LE64(userId) ) ).
func buildRegisterKeyContentBase64(deviceID, userID string, iv [16]byte) (string, error) {
	key := mustHexFQ(registerContentKeyStatic)
	did, err := parseID64(deviceID)
	if err != nil {
		return "", err
	}
	uid, err := parseID64(userID)
	if err != nil {
		return "", err
	}
	// 16-byte plaintext, no padding: matches the app's request builder.
	plain := append(le64v(did), le64v(uid)...)
	ct, err := aesCBCCrypt(true, key, iv[:], plain)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(iv[:], ct...)), nil
}

// decryptRegisteredKey decodes the response key: base64( iv || AES-CBC(key bytes) ).
func decryptRegisteredKey(keyB64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil {
		return nil, err
	}
	if len(raw) <= 16 {
		return nil, fmt.Errorf("fq: registerkey key too short")
	}
	key := mustHexFQ(registerContentKeyStatic)
	ct, err := aesCBCCrypt(false, key, raw[:16], raw[16:])
	if err != nil {
		return nil, err
	}
	return pkcs7Unpad(ct)
}

// contentKeyBytes mirrors hexToKey: the registered key text is uppercase hex;
// anything that does not decode to 16/32 bytes falls back to ascii padding.
func contentKeyBytes(keyHexUpper string) ([]byte, error) {
	if raw, err := hex.DecodeString(keyHexUpper); err == nil && (len(raw) == 16 || len(raw) == 32) {
		return raw, nil
	}
	t := strings.ToUpper(keyHexUpper)
	for len(t) < 16 {
		t += "0"
	}
	if len(t) > 16 {
		t = t[:16]
	}
	return []byte(t), nil
}

// decryptChapterContent decodes base64( iv || AES-CBC(gzip-or-plain markup) ).
func decryptChapterContent(contentB64 string, contentKey []byte, compressStatus int) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(contentB64)
	if err != nil {
		return nil, err
	}
	if len(raw) <= 16 {
		return nil, fmt.Errorf("fq: chapter content too short")
	}
	ct, err := aesCBCCrypt(false, contentKey, raw[:16], raw[16:])
	if err != nil {
		return nil, err
	}
	plain, err := pkcs7Unpad(ct)
	if err != nil {
		return nil, err
	}
	if compressStatus == 1 {
		zr, err := gzip.NewReader(bytes.NewReader(plain))
		if err == nil {
			decomp, rerr := io.ReadAll(zr)
			_ = zr.Close()
			if rerr == nil {
				plain = decomp
			}
		}
	}
	return plain, nil
}
