// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

// sm3 is GB/T 32905-2016, same digest as internal/sign's copy but local to the
// fanqie signing routines so this package stays self-contained.
func sm3(msg []byte) []byte {
	state := [8]uint32{0x7380166F, 0x4914B2B9, 0x172442D7, 0xDA8A0600, 0xA96F30BC, 0x163138AA, 0xE38DEE4D, 0xB0FB0E4E}
	padded := append(append([]byte{}, msg...), 0x80)
	for len(padded)%64 != 56 {
		padded = append(padded, 0)
	}
	for i, n := 0, uint64(len(msg))*8; i < 8; i++ {
		padded = append(padded, byte(n>>uint(8*(7-i))))
	}

	p0 := func(x uint32) uint32 { return x ^ rol32(x, 9) ^ rol32(x, 17) }
	p1 := func(x uint32) uint32 { return x ^ rol32(x, 15) ^ rol32(x, 23) }
	for off := 0; off < len(padded); off += 64 {
		var w [68]uint32
		var wp [64]uint32
		block := padded[off : off+64]
		for i := 0; i < 16; i++ {
			w[i] = uint32(block[4*i])<<24 | uint32(block[4*i+1])<<16 | uint32(block[4*i+2])<<8 | uint32(block[4*i+3])
		}
		for j := 16; j < 68; j++ {
			w[j] = p1(w[j-16]^w[j-9]^rol32(w[j-3], 15)) ^ rol32(w[j-13], 7) ^ w[j-6]
		}
		for j := 0; j < 64; j++ {
			wp[j] = w[j] ^ w[j+4]
		}
		a, b, c, d := state[0], state[1], state[2], state[3]
		e, f, g, h := state[4], state[5], state[6], state[7]
		for j := 0; j < 64; j++ {
			tj := uint32(0x79CC4519)
			if j >= 16 {
				tj = 0x7A879D8A
			}
			ss1 := rol32(rol32(a, 12)+e+rol32(tj, uint(j)), 7)
			ss2 := ss1 ^ rol32(a, 12)
			var ff, gg uint32
			if j < 16 {
				ff, gg = a^b^c, e^f^g
			} else {
				ff, gg = a&b|a&c|b&c, e&f|^e&g
			}
			tt1 := ff + d + ss2 + wp[j]
			tt2 := gg + h + ss1 + w[j]
			d, c, b, a = c, rol32(b, 9), a, tt1
			h, g, f = g, rol32(f, 19), e
			e = p0(tt2)
		}
		for i, v := range [8]uint32{a, b, c, d, e, f, g, h} {
			state[i] ^= v
		}
	}
	out := make([]byte, 32)
	for i, v := range state {
		out[4*i] = byte(v >> 24)
		out[4*i+1] = byte(v >> 16)
		out[4*i+2] = byte(v >> 8)
		out[4*i+3] = byte(v)
	}
	return out
}
