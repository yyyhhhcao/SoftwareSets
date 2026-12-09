// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"encoding/binary"
	"math"
)

func varint(v uint64) []byte {
	var out []byte
	for v > 127 {
		out = append(out, byte(v&127)|128)
		v >>= 7
	}
	return append(out, byte(v))
}

func protoKey(tag int, wire int) []byte {
	return varint(uint64(tag)<<3 | uint64(wire))
}

func protoBytes(tag int, body []byte) []byte {
	if len(body) == 0 {
		return nil
	}
	return concat(protoKey(tag, 2), varint(uint64(len(body))), body)
}

func protoString(tag int, s string) []byte {
	return protoBytes(tag, []byte(s))
}

func protoSInt(tag int, value int64) []byte {
	return concat(protoKey(tag, 0), varint(zigzag(value)))
}

func protoFloat(tag int, value float32) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], math.Float32bits(value))
	return concat(protoKey(tag, 5), b[:])
}
