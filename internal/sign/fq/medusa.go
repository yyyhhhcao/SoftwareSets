// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"encoding/base64"
	"strings"
)

func xmxor(data, key []byte) []byte {
	n := len(data)
	encoded := make([]byte, n)
	for i := 0; i < n; i++ {
		at := (i * 4) & 28
		d0 := key[at]
		d1 := key[at+1]
		d2 := ((data[i] << 4) | (data[i] >> 4)) + d0
		d2 = (^d2) ^ d1
		d2 = (d2 << 3) | (d2 >> 5)
		d2 = d2 + d1
		d2 ^= d0
		encoded[n-i-1] = ^d2
	}
	last := encoded[n-1] ^ encoded[n-2]
	first := encoded[0]
	encoded[0] = (^last) + first
	encoded[1] = (encoded[0] ^ encoded[n-1] ^ 254) + encoded[1]
	shifted := (encoded[1] << 3) | (encoded[1] >> 5)
	fix2 := (last - first) ^ (shifted ^ 2)
	encoded[2] += fix2
	for i := 0; i < n-4; i++ {
		sh := (encoded[i+2] << 3) | (encoded[i+2] >> 5)
		temp := sh ^ encoded[i+1] ^ byte(i+3)
		encoded[i+3] = (^temp) + encoded[i+3]
	}
	encoded[n-1] ^= encoded[n-2]
	var sum uint32
	for i := 1; i < n; i++ {
		sum += uint32(encoded[i])
	}
	encoded[0] = (encoded[0] ^ encoded[1]) + byte(sum)
	return encoded
}

func keyHash(signKey []byte, random uint32) (hash []byte, seed []byte) {
	h := sm3(concat(signKey, le32(random), signKey))
	d1 := (random >> 16) & 255
	d2 := (d1 << 11) | (random >> 24)
	d2 ^= d1 >> 5
	d2 ^= d1
	d2 = ^d2
	return h, le32(d2)
}

func deviceProto(deviceID string) []byte {
	return concat(
		protoSInt(1, 1),
		protoSInt(2, 2),
		protoString(3, appID),
		protoString(4, deviceID),
		protoString(5, "Ai6svO3PyrwDOUSmO6ZcResxu"),
		protoString(6, "!noperm!"),
		protoSInt(7, -888888),
		protoSInt(8, -888888),
		protoSInt(9, 3),
		protoSInt(10, -888888),
		protoString(11, "!notset!"),
		protoString(12, "Asia/Shanghai,8"),
		protoString(13, "zh_CN"),
		protoSInt(14, 4),
		protoFloat(16, 255.24993896484375),
		protoFloat(17, 35.58599090576172),
		protoFloat(18, 3.467449188232422),
		protoFloat(19, 3.467449188232422),
		protoFloat(20, 255.1754913330078),
		protoFloat(21, 42.17544174194336),
		protoString(22, "16"),
		protoSInt(23, 41),
		protoSInt(24, 36),
		protoSInt(25, 1728388016635),
		protoSInt(26, 1728388016635),
		protoSInt(27, 1728388016635),
		protoSInt(28, 1728388016637),
		protoSInt(29, -1),
		protoString(30, "25053RT47C"),
		protoString(31, "Redmi"),
		protoString(32, "25053RT47C"),
		protoString(33, "25053RT47C"),
		protoString(34, "Xiaomi"),
		protoString(35, "Redmi"),
		protoString(36, "Redmi"),
		protoSInt(38, 31),
	)
}

// entropy carries the randomness baked into x-medusa; zero values draw fresh
// randomness in drawEntropy.
type entropy struct {
	EnvLaunch     int64
	EnvPID        int64
	NowSecs       int64
	MessageRandom uint32
	Random        uint32
	PackedRandom  uint32
	GorgonRandom  uint32
	HeliosRandom  uint32
}

func assembleMedusa(rawURL string, body []byte, hasBody bool, khronos uint32, deviceID, versionName string, ent entropy) string {
	bodyMD5 := make([]byte, 16)
	if hasBody {
		bodyMD5 = md5Raw(body)
	}
	var queryRaw string
	if q := strings.IndexByte(rawURL, '?'); q >= 0 {
		queryRaw = rawURL[q+1:]
	}
	querySM3 := sm3([]byte(queryRaw))
	ts := le32(khronos)
	queryBodyTS := hashF13(querySM3, bodyMD5, ts, khronos)
	check := (uint32(querySM3[0]&63) << 14) | 0x18000001 | (uint32(queryBodyTS[0]&63) << 8)

	nested := concat(
		protoSInt(1, 111),
		protoSInt(2, 10),
		protoSInt(3, 694367),
		protoSInt(5, 586952199),
	)
	nested13 := concat(
		protoSInt(1, ent.NowSecs),
		protoSInt(2, -2),
		protoSInt(4, 200),
	)
	env := concat(
		protoSInt(1, ent.EnvLaunch),
		protoSInt(2, 146331399),
		protoSInt(3, 146331396),
		protoSInt(5, 7),
		protoString(6, "v04.06.04.03-bugfix"),
		protoSInt(7, ent.EnvPID),
		protoBytes(12, deviceProto(deviceID)),
		protoBytes(13, nested13),
		protoString(14, versionName),
	)
	queryHash := sm3(concat([]byte(queryRaw), bodyMD5, []byte("none")))
	fixed1 := mustHex("f7e85ffad7d7dc3bd62ac87057cf6118")
	fixed2 := mustHex("4001000000000000")
	message := concat(
		protoBytes(1, fixed1),
		protoSInt(2, 3),
		protoSInt(3, int64(ent.MessageRandom)),
		protoString(4, appID),
		protoString(5, deviceID),
		protoString(6, channelID),
		protoString(7, versionName),
		protoString(8, "v04.06.04-ml-android"),
		protoSInt(9, 67503104),
		protoBytes(10, fixed2),
		protoSInt(12, int64(khronos)),
		protoBytes(13, queryBodyTS),
		protoBytes(14, querySM3[:6]),
		protoBytes(15, nested),
		protoString(16, "AXYQOS6n2m60x1fVZHIrH3iol"),
		protoSInt(17, int64(khronos)),
		protoBytes(19, queryHash),
		protoString(20, "none"),
		protoSInt(21, 312),
		protoBytes(23, env),
		protoString(24, `{"cmr":16777216,"cmr2":16777216,"un_h":1879194040,"vpn":0,"kd":0,"fkd":3672518972,"pd":-1872573247,"dyn":"","do":0,"tk":true}`),
	)
	hash, seed := keyHash(medusaSignKey(), ent.Random)
	transformed := concat(fixed2, xmxor(message, hash))
	for i, j := 0, len(transformed)-1; i < j; i, j = i+1, j-1 {
		transformed[i], transformed[j] = transformed[j], transformed[i]
	}
	for i := range transformed {
		transformed[i] ^= seed[(^i)&3]
	}
	packed := concat(
		[]byte{0x35},
		le32(ent.PackedRandom),
		le32(check),
		transformed,
		[]byte{byte(ent.Random >> 16), byte(ent.Random >> 24)},
	)
	encrypted := encryptMedusa(packed, khronos)
	version := mustHex("03000000f7e85ffad7d7dc3bd62ac87057cf6118")
	prefix := make([]byte, 20)
	for i := 0; i < 5; i++ {
		v := le32at(version, i*4) ^ khronos
		copy(prefix[i*4:], le32(v))
	}
	out := concat(
		prefix,
		[]byte{byte(ent.Random), byte(ent.Random >> 8), 0, 1},
		encrypted,
	)
	return base64.StdEncoding.EncodeToString(out)
}
