// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
)

const unreserved = "-_.!~*'()"

// encodeComponent percent-encodes like the app's signer: RFC 3986 unreserved
// characters plus the JS-specific extras in unreserved stay literal.
func encodeComponent(value string) string {
	var out strings.Builder
	for _, c := range []byte(value) {
		alpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if alpha || strings.IndexByte(unreserved, c) >= 0 {
			out.WriteByte(c)
		} else {
			fmt.Fprintf(&out, "%%%02X", c)
		}
	}
	return out.String()
}

func encodeQuery(pairs [][2]string) string {
	var parts []string
	for _, kv := range pairs {
		parts = append(parts, encodeComponent(kv[0])+"="+encodeComponent(kv[1]))
	}
	return strings.Join(parts, "&")
}

func drawEntropy(nowMillis int64) entropy {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic(err)
	}
	n := binary.LittleEndian.Uint64(buf[0:8])
	return entropy{
		EnvLaunch:     100 + int64(n%21),
		EnvPID:        10001 + int64(binary.LittleEndian.Uint16(buf[8:10])%2000),
		NowSecs:       nowMillis / 1000,
		MessageRandom: binary.LittleEndian.Uint32(buf[0:4]),
		Random:        binary.LittleEndian.Uint32(buf[4:8]),
		PackedRandom:  binary.LittleEndian.Uint32(buf[8:12]),
		GorgonRandom:  uint32(binary.LittleEndian.Uint16(buf[12:14])),
		HeliosRandom:  binary.LittleEndian.Uint32(buf[12:16]),
	}
}

func copyEntropy(ent *entropy, nowMillis int64) entropy {
	if ent == nil {
		return drawEntropy(nowMillis)
	}
	return *ent
}

// signedRequest is one signed query string plus the headers to send.
type signedRequest struct {
	Query   string
	Headers map[string]string
}

func signRequest(path string, pairs [][2]string, nowMillis int64, deviceID, versionName string, body []byte, ent *entropy) signedRequest {
	e := copyEntropy(ent, nowMillis)
	hasBody := body != nil
	bodyMD5 := make([]byte, 16)
	if hasBody {
		bodyMD5 = md5Raw(body)
	}
	base := nowMillis
	var query string
	var ticket int64
	var khronos uint32
	for offset := int64(0); offset < 32; offset++ {
		ticket = base + offset
		khronos = uint32(uint64(ticket) / 1000)
		withTicket := make([][2]string, len(pairs), len(pairs)+2)
		copy(withTicket, pairs)
		withTicket = append(withTicket, [2]string{"ts", fmt.Sprint(khronos)})
		withTicket = append(withTicket, [2]string{"_rticket", fmt.Sprint(ticket)})
		query = encodeQuery(withTicket)
		sum := sm3([]byte(query))
		if branchOf(sum, bodyMD5, le32(khronos)) != 1 {
			break
		}
	}
	if e.NowSecs == 0 {
		e.NowSecs = int64(khronos)
	}
	rawURL := "https://reading.snssdk.com" + path + "?" + query
	headers := map[string]string{
		"Accept":                    "application/json; charset=utf-8,application/x-protobuf",
		"x-xs-from-web":             "0",
		"x-ss-req-ticket":           fmt.Sprint(ticket),
		"x-tt-request-tag":          "t=0;n=0",
		"sdk-version":               "2",
		"passport-sdk-version":      "50561",
		"x-vc-bdturing-sdk-version": "3.7.2.cn",
		"x-khronos":                 fmt.Sprint(khronos),
		"x-ladon":                   base64.StdEncoding.EncodeToString(be32(khronos)),
		"x-argus":                   base64.StdEncoding.EncodeToString(le32(khronos)),
		"x-gorgon":                  xGorgon(query, body, hasBody, khronos, e.GorgonRandom),
		"x-helios":                  assembleHelios(khronos, e.HeliosRandom),
		"x-medusa":                  assembleMedusa(rawURL, body, hasBody, khronos, deviceID, versionName, e),
		"x-tt-dt":                   "",
	}
	if hasBody {
		headers["Content-Type"] = "application/json; charset=UTF-8"
		headers["x-ss-stub"] = strings.ToUpper(hexEncode(md5Raw(body)))
	}
	return signedRequest{Query: query, Headers: headers}
}

// SignGET signs a GET. The medusa x-medusa path is fixed to the search tab
// endpoint — this mirrors the app (and openfanqie), the server accepts it for
// every reading endpoint.
func SignGET(pairs [][2]string, nowMillis int64, deviceID, versionName string, ent *entropy) signedRequest {
	return signRequest("/reading/bookapi/search/tab/v", pairs, nowMillis, deviceID, versionName, nil, ent)
}

// SignPOST signs a POST JSON request body.
func SignPOST(path string, pairs [][2]string, nowMillis int64, deviceID, versionName string, body []byte, ent *entropy) signedRequest {
	return signRequest(path, pairs, nowMillis, deviceID, versionName, body, ent)
}

// SignedQuery exposes the query/headers pair for callers.
type SignedQuery = signedRequest
