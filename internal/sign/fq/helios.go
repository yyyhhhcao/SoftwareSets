// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import "encoding/base64"

func diffuse(words []uint64) []uint64 {
	table := []uint64{words[0]}
	b0 := words[0]
	b8 := words[1]
	queue := append([]uint64{}, words[2:]...)
	for i := uint64(0); i < 34; i++ {
		x8 := (ror64(b8, 8) + b0) ^ i
		queue = append(queue, x8)
		x8 ^= ror64(b0, 61)
		table = append(table, x8)
		b0 = x8
		b8 = queue[0]
		queue = queue[1:]
	}
	return table
}

func heliosPad(khronos uint32) []byte {
	text := []byte(stringOf(khronos) + "-" + channelID + "-" + appID)
	fill := byte(16 - (len(text) % 16))
	size := ((len(text) + 1 + 15) / 16) * 16
	out := make([]byte, size)
	for i := range out {
		out[i] = fill
	}
	copy(out, text)
	return out
}

func stringOf(v uint32) string {
	// strconv.Itoa equivalent without importing strconv in the hot path files.
	if v == 0 {
		return "0"
	}
	var buf [10]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func assembleHelios(khronos, random uint32) string {
	r := random
	seed := concat(le32(r), []byte(appID))
	digest := md5Raw(seed)
	// The original reads the hex *ascii string* of the digest as u64le words.
	ascii := []byte(hexEncode(digest))
	var words [4]uint64
	for i := 0; i < 4; i++ {
		for j := 0; j < 8; j++ {
			words[i] |= uint64(ascii[i*8+j]) << uint(8*j)
		}
	}
	table := diffuse(words[:])
	padded := heliosPad(khronos)
	var output []byte
	for off := 0; off < len(padded); off += 16 {
		var a, b uint64
		for j := 0; j < 8; j++ {
			a |= uint64(padded[off+j]) << uint(8*j)
			b |= uint64(padded[off+8+j]) << uint(8*j)
		}
		for _, t := range table[:34] {
			b = t ^ (a + ror64(b, 8))
			a = b ^ ror64(a, 61)
		}
		ab := make([]byte, 16)
		for j := 0; j < 8; j++ {
			ab[j] = byte(a >> uint(8*j))
			ab[8+j] = byte(b >> uint(8*j))
		}
		output = append(output, ab...)
	}
	return base64.StdEncoding.EncodeToString(concat(le32(r), output))
}

func hexEncode(data []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(data)*2)
	for i, b := range data {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&15]
	}
	return string(out)
}
