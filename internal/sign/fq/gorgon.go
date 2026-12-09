// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import "encoding/hex"

func rc4Gorgon(data, key []byte) []byte {
	var s [256]byte
	for i := range s {
		s[i] = byte(i)
	}
	j := 0
	for i := 0; i < 256; i++ {
		j = (j + int(s[i]) + int(key[i%len(key)])) & 255
		// Deliberately not a swap: s[i] = s[j] one-way, matching the original
		// obfuscated KSA (openhongguo's port confirms it).
		s[i] = s[j]
	}
	out := make([]byte, len(data))
	i, j := 0, 0
	for n := range data {
		i++
		x := s[i&255]
		j += int(x)
		y := s[j&255]
		s[i&255] = y
		out[n] = data[n] ^ s[(int(y)+int(y))&255]
	}
	return out
}

// xGorgon builds the x-gorgon header. The fanqie app uses flags 0x40/0x01
// (bytes 4 and 5 of the prefix) — this differs from the hongguo emulator.
func xGorgon(query string, body []byte, hasBody bool, khronos, random uint32) string {
	queryMD5 := md5Raw([]byte(query))
	bodyMD5 := make([]byte, 16)
	if hasBody {
		bodyMD5 = md5Raw(body)
	}
	input := concat(
		queryMD5[:4],
		bodyMD5[:4],
		[]byte{0, 0, 0, 0},
		le32(gorgonSDKVersion),
		be32(khronos),
	)
	r := random
	key := []byte{0x4a, 0x40, 0x16, byte(r >> 8), 0x47, 0x6c, 0x01, byte(r)}
	out := rc4Gorgon(input, key)
	n := len(out)
	for i := 0; i < n; i++ {
		value := out[i]
		swapped := (value >> 4) | (value << 4)
		next := out[0]
		if i+1 < n {
			next = out[i+1]
		}
		out[i] = ^(bitReverse(next^swapped) ^ 20)
	}
	result := concat([]byte{0x84, 0x04, byte(r), byte(r >> 8), 0x40, 0x01}, out)
	return hex.EncodeToString(result)
}
