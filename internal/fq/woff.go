// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"sort"
)

const (
	woffSignature       uint32 = 0x774F4646 // "wOFF"
	woffHeaderSize             = 44
	woffDirEntrySize           = 20
	sfntHeaderSize             = 12
	sfntDirEntrySize           = 16
	maxWOFFTables              = 256
	maxUnpackedTTFBytes uint64 = 8 << 20 // 8 MiB decompression bomb guard
	sfntChecksumMagic   uint32 = 0xB1B0AFBA
	sfntFlavorTrueType  uint32 = 0x00010000
	sfntFlavorMacTrue   uint32 = 0x74727565 // "true"
	sfntFlavorOTTO      uint32 = 0x4F54544F // "OTTO"
	tagHead             uint32 = 0x68656164 // "head"
	tagCFF              uint32 = 0x43464620 // "CFF "
	tagCFF2             uint32 = 0x43464632 // "CFF2"
	tagGlyf             uint32 = 0x676C7966 // "glyf"
)

type woffTableEntry struct {
	tag          uint32
	offset       uint32
	compLength   uint32
	origLength   uint32
	origChecksum uint32
	data         []byte
}

// UnpackWOFFToTTF converts a WOFF 1.0 container into a raw SFNT (TTF/OTF) font
// using only Go stdlib zlib + binary encoding, validating bounds, table
// checksums, and decompressed size limits against decompression bombs.
func UnpackWOFFToTTF(woff []byte) ([]byte, error) {
	if len(woff) < woffHeaderSize {
		return nil, fmt.Errorf("%w: truncated header", ErrInvalidWOFF)
	}
	sig := binary.BigEndian.Uint32(woff[0:4])
	if sig != woffSignature {
		return nil, fmt.Errorf("%w: bad signature 0x%08x", ErrInvalidWOFF, sig)
	}
	flavor := binary.BigEndian.Uint32(woff[4:8])
	length := binary.BigEndian.Uint32(woff[8:12])
	numTables := binary.BigEndian.Uint16(woff[12:14])
	reserved := binary.BigEndian.Uint16(woff[14:16])
	totalSfntSize := binary.BigEndian.Uint32(woff[16:20])

	if reserved != 0 {
		return nil, fmt.Errorf("%w: non-zero reserved field", ErrInvalidWOFF)
	}
	if uint64(length) > uint64(len(woff)) || length < woffHeaderSize {
		return nil, fmt.Errorf("%w: length mismatch", ErrInvalidWOFF)
	}
	if numTables == 0 || numTables > maxWOFFTables {
		return nil, fmt.Errorf("%w: invalid table count %d", ErrInvalidWOFF, numTables)
	}
	if uint64(totalSfntSize) > maxUnpackedTTFBytes {
		return nil, ErrDecompressionLimit
	}

	dirEnd := uint64(woffHeaderSize) + uint64(numTables)*woffDirEntrySize
	if dirEnd > uint64(length) {
		return nil, fmt.Errorf("%w: truncated table directory", ErrInvalidWOFF)
	}

	tables := make([]woffTableEntry, numTables)
	outSize := uint64(sfntHeaderSize) + uint64(numTables)*sfntDirEntrySize
	var hasCFF, hasGlyf bool
	for i := 0; i < int(numTables); i++ {
		off := woffHeaderSize + i*woffDirEntrySize
		e := woffTableEntry{
			tag:          binary.BigEndian.Uint32(woff[off : off+4]),
			offset:       binary.BigEndian.Uint32(woff[off+4 : off+8]),
			compLength:   binary.BigEndian.Uint32(woff[off+8 : off+12]),
			origLength:   binary.BigEndian.Uint32(woff[off+12 : off+16]),
			origChecksum: binary.BigEndian.Uint32(woff[off+16 : off+20]),
		}
		if e.compLength > e.origLength {
			return nil, fmt.Errorf("%w: table compLength > origLength", ErrInvalidWOFF)
		}
		if uint64(e.origLength) > maxUnpackedTTFBytes {
			return nil, ErrDecompressionLimit
		}
		start := uint64(e.offset)
		end := start + uint64(e.compLength)
		if end > uint64(length) {
			return nil, fmt.Errorf("%w: table data out of bounds", ErrInvalidWOFF)
		}
		padded := (uint64(e.origLength) + 3) &^ 3
		outSize += padded
		if outSize > maxUnpackedTTFBytes {
			return nil, ErrDecompressionLimit
		}

		src := woff[start:end]
		if e.compLength < e.origLength {
			zr, err := zlib.NewReader(bytes.NewReader(src))
			if err != nil {
				return nil, fmt.Errorf("%w: zlib open: %v", ErrInvalidWOFF, err)
			}
			raw, readErr := io.ReadAll(io.LimitReader(zr, int64(e.origLength)+1))
			closeErr := zr.Close()
			if readErr != nil {
				return nil, fmt.Errorf("%w: zlib read: %v", ErrInvalidWOFF, readErr)
			}
			if uint64(len(raw)) > uint64(e.origLength) {
				return nil, ErrDecompressionLimit
			}
			if uint32(len(raw)) != e.origLength {
				return nil, fmt.Errorf("%w: decompressed length %d != %d", ErrInvalidWOFF, len(raw), e.origLength)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("%w: zlib close: %v", ErrInvalidWOFF, closeErr)
			}
			e.data = raw
		} else {
			e.data = append([]byte(nil), src...)
		}

		if err := verifyTableChecksum(e); err != nil {
			return nil, err
		}
		if e.tag == tagCFF || e.tag == tagCFF2 {
			hasCFF = true
		} else if e.tag == tagGlyf {
			hasGlyf = true
		}
		tables[i] = e
	}

	// OpenType CFF/CFF2 fonts use 6-byte maxp v0.5 and must declare flavor "OTTO".
	// Some subsetted WOFF containers (including Fanqie's awesome-font) mis-tag CFF
	// outlines with TrueType flavor 0x00010000, causing strict parsers like
	// golang.org/x/image/font/sfnt to reject the 6-byte maxp table.
	if hasCFF && !hasGlyf && (flavor == sfntFlavorTrueType || flavor == sfntFlavorMacTrue) {
		flavor = sfntFlavorOTTO
	}

	sort.Slice(tables, func(i, j int) bool {
		return tables[i].tag < tables[j].tag
	})

	out := make([]byte, outSize)
	maxPow2, entrySelector := sfntSearchParams(numTables)
	searchRange := maxPow2 * 16
	rangeShift := numTables*16 - searchRange

	binary.BigEndian.PutUint32(out[0:4], flavor)
	binary.BigEndian.PutUint16(out[4:6], numTables)
	binary.BigEndian.PutUint16(out[6:8], searchRange)
	binary.BigEndian.PutUint16(out[8:10], entrySelector)
	binary.BigEndian.PutUint16(out[10:12], rangeShift)

	dataOffset := uint32(sfntHeaderSize + int(numTables)*sfntDirEntrySize)
	headOffset := -1
	for i, t := range tables {
		dirOff := sfntHeaderSize + i*sfntDirEntrySize
		binary.BigEndian.PutUint32(out[dirOff:dirOff+4], t.tag)
		binary.BigEndian.PutUint32(out[dirOff+4:dirOff+8], t.origChecksum)
		binary.BigEndian.PutUint32(out[dirOff+8:dirOff+12], dataOffset)
		binary.BigEndian.PutUint32(out[dirOff+12:dirOff+16], t.origLength)

		copy(out[dataOffset:], t.data)
		if t.tag == tagHead && len(t.data) >= 12 {
			headOffset = int(dataOffset)
			binary.BigEndian.PutUint32(out[headOffset+8:headOffset+12], 0)
		}
		dataOffset += (t.origLength + 3) &^ 3
	}

	if headOffset >= 0 {
		adj := sfntChecksumMagic - sfntTableChecksum(out)
		binary.BigEndian.PutUint32(out[headOffset+8:headOffset+12], adj)
	}
	return out, nil
}

func isRawSFNT(data []byte) bool {
	if len(data) < sfntHeaderSize {
		return false
	}
	sig := binary.BigEndian.Uint32(data[0:4])
	return sig == sfntFlavorTrueType || sig == sfntFlavorOTTO || sig == sfntFlavorMacTrue // TTF, OTTO, true
}

func verifyTableChecksum(e woffTableEntry) error {
	if e.tag == tagHead && len(e.data) >= 12 {
		sum := sfntTableChecksum(e.data)
		adj := binary.BigEndian.Uint32(e.data[8:12])
		if sum-adj != e.origChecksum && sum != e.origChecksum {
			return fmt.Errorf("%w: head table checksum mismatch", ErrInvalidWOFF)
		}
		return nil
	}
	if sfntTableChecksum(e.data) != e.origChecksum {
		return fmt.Errorf("%w: table 0x%08x checksum mismatch", ErrInvalidWOFF, e.tag)
	}
	return nil
}

func sfntTableChecksum(data []byte) uint32 {
	var sum uint32
	n := len(data)
	i := 0
	for ; i+4 <= n; i += 4 {
		sum += binary.BigEndian.Uint32(data[i : i+4])
	}
	if i < n {
		var tail [4]byte
		copy(tail[:], data[i:])
		sum += binary.BigEndian.Uint32(tail[:])
	}
	return sum
}

func sfntSearchParams(numTables uint16) (maxPow2, entrySelector uint16) {
	maxPow2 = 1
	for maxPow2*2 <= numTables {
		maxPow2 *= 2
		entrySelector++
	}
	return maxPow2, entrySelector
}
