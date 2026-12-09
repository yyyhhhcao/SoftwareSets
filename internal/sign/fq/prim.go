// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

// Package fq implements the request signing scheme of Fanqie Novel
// (com.dragon.read): X-Gorgon, X-Helios, X-Medusa and friends. It is a pure-Go
// port of the MIT-licensed openfanqie project (J3n5en/openfanqie, src/sign).
package fq

import (
	"crypto/md5"
	"encoding/binary"
)

func rol32(v uint32, n uint) uint32 {
	n &= 31
	return v<<n | v>>(32-n)
}

func ror32(v uint32, n uint) uint32 {
	n &= 31
	return v>>n | v<<(32-n)
}

func ror64(v uint64, n uint) uint64 {
	n &= 63
	if n == 0 {
		return v
	}
	return v>>n | v<<(64-n)
}

func bitReverse(v byte) byte {
	var result byte
	for i := 0; i < 8; i++ {
		result = (result << 1) | ((v >> i) & 1)
	}
	return result
}

// zigzag encodes an int64 protobuf-style.
func zigzag(v int64) uint64 {
	return (uint64(v) << 1) ^ uint64(v>>63)
}

func le32(v uint32) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return b[:]
}

func be32(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func md5Raw(data []byte) []byte {
	sum := md5.Sum(data)
	return sum[:]
}

// getIV folds bytes into the rolling iv as in the original obfuscated routine.
func getIV(iv uint32, data []byte) uint32 {
	value := iv
	for i, b := range data {
		if i&1 == 0 {
			value = (value >> 4) ^ value ^ (value << 6) ^ uint32(b)
			continue
		}
		inner := (value >> 7) ^ value ^ (uint32(b) | (value << 12))
		value = ^inner
	}
	return value
}

func sumMD5(data []byte) uint32 {
	check := uint32(0x20220420)
	for i := 0; i < 12; i++ {
		var temp uint32
		if i&1 == 0 {
			temp = (check >> 3) ^ check
			check = uint32(data[i]) ^ (check << 7)
		} else {
			temp = (check >> 5) ^ check
			check = ^(uint32(data[i]) | (check << 11))
		}
		check ^= temp
	}
	return (check | 4) ^ 0x01000000
}

func concat(parts ...[]byte) []byte {
	var n int
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
