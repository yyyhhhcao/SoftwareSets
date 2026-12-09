package main

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Generated with lavfi testsrc2 at size=1280x720:rate=3:duration=1 and
// sine at frequency=440:duration=1. Video is libx265 yuv420p Main, preset
// fast, CRF 42, level-idc=5.1:keyint=15:info=0, tagged hvc1. Audio is
// AAC-LC at 64k. The MP4 was muxed with -movflags +faststart.
//
//go:embed testdata/std_hevc_720p.mp4
var standardMP4 []byte

type mp4BoxHeader struct {
	kind string
	size uint64
	len  int
}

// boxHeader can inspect a box before the caller has loaded its payload.
func boxHeader(data []byte) (mp4BoxHeader, error) {
	if len(data) < 8 {
		return mp4BoxHeader{}, errors.New("truncated MP4 box header")
	}
	header := mp4BoxHeader{
		kind: string(data[4:8]),
		size: uint64(binary.BigEndian.Uint32(data[:4])),
		len:  8,
	}
	if header.size == 1 {
		header.len += 8
		if len(data) < header.len {
			return mp4BoxHeader{}, fmt.Errorf("truncated extended %s box header", header.kind)
		}
		header.size = binary.BigEndian.Uint64(data[8:16])
		if header.size < uint64(header.len) {
			return mp4BoxHeader{}, fmt.Errorf("invalid extended %s box size", header.kind)
		}
	}
	if header.kind == "uuid" {
		header.len += 16
	}
	if header.size != 0 && header.size < uint64(header.len) {
		return mp4BoxHeader{}, fmt.Errorf("invalid %s box size", header.kind)
	}
	return header, nil
}

type mp4Box struct {
	mp4BoxHeader
	raw []byte
}

func takeMP4Box(data []byte) (mp4Box, []byte, error) {
	header, err := boxHeader(data)
	if err != nil {
		return mp4Box{}, nil, err
	}
	size := header.size
	if size == 0 {
		size = uint64(len(data))
	}
	if size < uint64(header.len) || size > uint64(len(data)) {
		return mp4Box{}, nil, fmt.Errorf("truncated %s box", header.kind)
	}
	return mp4Box{header, data[:size]}, data[size:], nil
}

func (box mp4Box) payload() []byte {
	return box.raw[box.len:]
}

func (box mp4Box) child(kind string) (mp4Box, error) {
	for rest := box.payload(); len(rest) > 0; {
		child, tail, err := takeMP4Box(rest)
		if err != nil {
			return mp4Box{}, err
		}
		if child.kind == kind {
			return child, nil
		}
		rest = tail
	}
	return mp4Box{}, fmt.Errorf("missing %s in %s", kind, box.kind)
}

func movieBox(data []byte) (mp4Box, int, error) {
	var movie mp4Box
	var start int
	for rest := data; len(rest) > 0; {
		box, tail, err := takeMP4Box(rest)
		if err != nil {
			return mp4Box{}, 0, err
		}
		if box.kind == "moov" {
			if movie.raw != nil {
				return mp4Box{}, 0, errors.New("multiple moov boxes")
			}
			movie, start = box, len(data)-len(rest)
		}
		rest = tail
	}
	if movie.raw == nil {
		return mp4Box{}, 0, errors.New("missing moov box")
	}
	return movie, start, nil
}

func trackHandler(track mp4Box) (string, error) {
	media, err := track.child("mdia")
	if err != nil {
		return "", err
	}
	handler, err := media.child("hdlr")
	if err != nil {
		return "", err
	}
	if len(handler.payload()) < 12 {
		return "", errors.New("truncated hdlr box")
	}
	return string(handler.payload()[8:12]), nil
}

func resizeMP4Box(box mp4Box, payload []byte) ([]byte, error) {
	if len(payload) > math.MaxInt-box.len {
		return nil, fmt.Errorf("%s box size overflow", box.kind)
	}
	size := box.len + len(payload)
	out := bytes.Clone(box.raw[:box.len])
	if binary.BigEndian.Uint32(out[:4]) == 1 {
		binary.BigEndian.PutUint64(out[8:16], uint64(size))
	} else {
		if uint64(size) > math.MaxUint32 {
			return nil, fmt.Errorf("%s box size overflow", box.kind)
		}
		binary.BigEndian.PutUint32(out[:4], uint32(size))
	}
	return append(out, payload...), nil
}

// Rewriting preserves opaque boxes and the original header widths. Each box
// list is copied only once a child actually changes size.
func rewriteBoxList(data []byte, rewrite func(mp4Box) ([]byte, error)) ([]byte, error) {
	var rebuilt []byte
	for rest := data; len(rest) > 0; {
		box, tail, err := takeMP4Box(rest)
		if err != nil {
			return nil, err
		}
		child, err := rewrite(box)
		if err != nil {
			return nil, err
		}
		if rebuilt == nil && len(child) != len(box.raw) {
			rebuilt = append(make([]byte, 0, len(data)), data[:len(data)-len(rest)]...)
		}
		if rebuilt != nil {
			rebuilt = append(rebuilt, child...)
		}
		rest = tail
	}
	if rebuilt == nil {
		return data, nil
	}
	return rebuilt, nil
}

// In stsd, entry_count counts sample entries. Any trailing boxes are separate
// from those entries and must be preserved unless this operation removes them.
func sampleEntries(stsd mp4Box, visit func(mp4Box) error) ([]byte, error) {
	data := stsd.payload()
	if len(data) < 8 {
		return nil, errors.New("truncated stsd box")
	}
	count := binary.BigEndian.Uint32(data[4:8])
	rest := data[8:]
	for range count {
		entry, tail, err := takeMP4Box(rest)
		if err != nil {
			return nil, err
		}
		if err := visit(entry); err != nil {
			return nil, err
		}
		rest = tail
	}
	return rest, nil
}

const visualSampleHeader = 78

func sampleHeaderLen(entry mp4Box, handler string) (int, error) {
	data := entry.payload()
	var size int
	switch handler {
	case "vide":
		size = visualSampleHeader
	case "soun":
		if len(data) < 28 {
			return 0, fmt.Errorf("truncated %s audio sample entry", entry.kind)
		}
		switch binary.BigEndian.Uint16(data[8:10]) {
		case 0:
			size = 28
		case 1:
			size = 44
		case 2:
			size = 64
		default:
			return 0, fmt.Errorf("unknown %s audio sample entry version", entry.kind)
		}
	}
	if len(data) < size {
		return 0, fmt.Errorf("truncated %s sample entry", entry.kind)
	}
	return size, nil
}

type mp4Edit uint8

const (
	addSampleFree mp4Edit = iota
	removeFree
	removeAudio
)

const sampleFreeBoxSize = 80

func injectStsdFreeBox(data []byte) ([]byte, error) {
	out, _, err := rewriteMovie(data, addSampleFree)
	return out, err
}

// stripMoovFreeBoxes returns the rewritten file or prefix and its signed size change.
func stripMoovFreeBoxes(data []byte) ([]byte, int64, error) {
	return rewriteMovie(data, removeFree)
}

// stripAudioTrack returns the rewritten file or prefix and its signed size change.
func stripAudioTrack(data []byte) ([]byte, int64, error) {
	return rewriteMovie(data, removeAudio)
}

func rewriteMovie(data []byte, edit mp4Edit) ([]byte, int64, error) {
	movie, start, err := movieBox(data)
	if err != nil {
		return nil, 0, err
	}
	rebuilt, err := edit.movieChild(movie, "", 0)
	if err != nil {
		return nil, 0, err
	}
	end := start + len(movie.raw)
	delta := int64(len(rebuilt) - len(movie.raw))
	updatedMovie, _, err := takeMP4Box(rebuilt)
	if err != nil {
		return nil, 0, err
	}
	if err := adjustMovieOffsets(updatedMovie, uint64(end), delta); err != nil {
		return nil, 0, err
	}
	if delta == 0 {
		return data, 0, nil
	}
	if delta > int64(math.MaxInt-len(data)) {
		return nil, 0, errors.New("patched MP4 size overflow")
	}
	out := make([]byte, 0, len(data)+int(delta))
	out = append(out, data[:start]...)
	out = append(out, rebuilt...)
	out = append(out, data[end:]...)
	return out, delta, nil
}

func (edit mp4Edit) movieChild(box mp4Box, handler string, depth int) ([]byte, error) {
	if depth > 24 {
		return nil, errors.New("MP4 box nesting too deep")
	}
	var offset int
	switch box.kind {
	case "free":
		if edit == removeFree {
			return nil, nil
		}
		return box.raw, nil
	case "trak":
		var err error
		handler, err = trackHandler(box)
		if err != nil {
			return nil, err
		}
		if edit == removeAudio && handler == "soun" {
			return nil, nil
		}
	case "stsd":
		if edit == removeAudio {
			return box.raw, nil
		}
		return edit.sampleDescriptions(box, handler, depth)
	case "meta":
		// Movie and track metadata use an ISO FullBox header. QuickTime's
		// non-FullBox variant starts directly with the hdlr child.
		payload := box.payload()
		if len(payload) < 4 {
			return nil, errors.New("truncated meta box")
		}
		if len(payload) < 8 || string(payload[4:8]) != "hdlr" {
			offset = 4
		}
	case "moov", "mdia", "minf", "stbl", "edts", "dinf", "udta", "ilst", "sinf", "schi", "wave", "mvex":
	default:
		return box.raw, nil
	}
	payload := box.payload()
	children, err := rewriteBoxList(payload[offset:], func(child mp4Box) ([]byte, error) {
		return edit.movieChild(child, handler, depth+1)
	})
	if err != nil {
		return nil, err
	}
	if len(children) == len(payload)-offset {
		return box.raw, nil
	}
	if offset != 0 {
		children = append(bytes.Clone(payload[:offset]), children...)
	}
	return resizeMP4Box(box, children)
}

func (edit mp4Edit) sampleDescriptions(stsd mp4Box, handler string, depth int) ([]byte, error) {
	var rebuilt []byte
	entryOffset := 8
	tail, err := sampleEntries(stsd, func(entry mp4Box) error {
		size, err := sampleHeaderLen(entry, handler)
		if err != nil {
			return err
		}
		child := entry.raw
		if size != 0 {
			child, err = edit.sampleEntry(entry, handler, depth, size)
			if err != nil {
				return err
			}
		}
		if rebuilt == nil && len(child) != len(entry.raw) {
			rebuilt = bytes.Clone(stsd.payload()[:entryOffset])
		}
		if rebuilt != nil {
			rebuilt = append(rebuilt, child...)
		}
		entryOffset += len(entry.raw)
		return nil
	})
	if err != nil {
		return nil, err
	}
	children, err := rewriteBoxList(tail, func(child mp4Box) ([]byte, error) {
		return edit.movieChild(child, handler, depth+1)
	})
	if err != nil {
		return nil, err
	}
	if rebuilt == nil && len(children) == len(tail) {
		return stsd.raw, nil
	}
	if rebuilt == nil {
		rebuilt = bytes.Clone(stsd.payload()[:entryOffset])
	}
	return resizeMP4Box(stsd, append(rebuilt, children...))
}

func (edit mp4Edit) sampleEntry(entry mp4Box, handler string, depth, size int) ([]byte, error) {
	payload := entry.payload()
	children := payload[size:]
	if edit == addSampleFree {
		// A size-zero child would absorb an appended sibling. Reject it here
		// because it cannot stay byte-identical and still form a valid list.
		for rest := children; len(rest) > 0; {
			child, tail, err := takeMP4Box(rest)
			if err != nil {
				return nil, err
			}
			if child.size == 0 {
				return nil, fmt.Errorf("size-zero child in %s sample entry", entry.kind)
			}
			rest = tail
		}
		var padding [sampleFreeBoxSize]byte
		binary.BigEndian.PutUint32(padding[:4], sampleFreeBoxSize)
		copy(padding[4:8], "free")
		return resizeMP4Box(entry, append(bytes.Clone(payload), padding[:]...))
	}
	children, err := rewriteBoxList(children, func(child mp4Box) ([]byte, error) {
		return edit.movieChild(child, handler, depth+1)
	})
	if err != nil {
		return nil, err
	}
	if len(children) == len(payload)-size {
		return entry.raw, nil
	}
	return resizeMP4Box(entry, append(bytes.Clone(payload[:size]), children...))
}

func adjustMovieOffsets(box mp4Box, oldMovieEnd uint64, delta int64) error {
	switch box.kind {
	case "moov", "trak", "mdia", "minf", "stbl":
		for rest := box.payload(); len(rest) > 0; {
			child, tail, err := takeMP4Box(rest)
			if err != nil {
				return err
			}
			if err := adjustMovieOffsets(child, oldMovieEnd, delta); err != nil {
				return err
			}
			rest = tail
		}
	case "stco", "co64":
		return adjustChunkOffsets(box, oldMovieEnd, delta)
	}
	return nil
}

func adjustChunkOffsets(box mp4Box, oldMovieEnd uint64, delta int64) error {
	data := box.payload()
	width, maxOffset := 4, uint64(math.MaxUint32)
	if box.kind == "co64" {
		width, maxOffset = 8, math.MaxUint64
	}
	if len(data) < 8 || binary.BigEndian.Uint32(data[:4]) != 0 ||
		uint64(binary.BigEndian.Uint32(data[4:8]))*uint64(width) != uint64(len(data)-8) {
		return fmt.Errorf("invalid %s box", box.kind)
	}
	for table := data[8:]; delta != 0 && len(table) > 0; table = table[width:] {
		var offset uint64
		if width == 4 {
			offset = uint64(binary.BigEndian.Uint32(table))
		} else {
			offset = binary.BigEndian.Uint64(table)
		}
		if offset < oldMovieEnd {
			continue
		}
		if delta > 0 {
			if uint64(delta) > maxOffset-offset {
				return fmt.Errorf("%s offset overflow", box.kind)
			}
			offset += uint64(delta)
		} else {
			if uint64(-delta) > offset {
				return fmt.Errorf("%s offset underflow", box.kind)
			}
			offset -= uint64(-delta)
		}
		if width == 4 {
			binary.BigEndian.PutUint32(table, uint32(offset))
		} else {
			binary.BigEndian.PutUint64(table, offset)
		}
	}
	return nil
}

type hevcInfo struct {
	Width, Height uint32
	FourCC        string
	HVCC, AnnexB  []byte
	Level         uint8
}

func extractHEVCInfo(data []byte) (hevcInfo, error) {
	movie, _, err := movieBox(data)
	if err != nil {
		return hevcInfo{}, err
	}
	for rest := movie.payload(); len(rest) > 0; {
		track, tail, err := takeMP4Box(rest)
		if err != nil {
			return hevcInfo{}, err
		}
		rest = tail
		if track.kind != "trak" {
			continue
		}
		handler, err := trackHandler(track)
		if err != nil {
			return hevcInfo{}, err
		}
		if handler != "vide" {
			continue
		}
		stsd := track
		for _, kind := range []string{"mdia", "minf", "stbl", "stsd"} {
			stsd, err = stsd.child(kind)
			if err != nil {
				return hevcInfo{}, err
			}
		}
		var info hevcInfo
		_, err = sampleEntries(stsd, func(entry mp4Box) error {
			if info.FourCC != "" {
				return nil
			}
			info, err = sampleHEVCInfo(entry)
			return err
		})
		if err != nil || info.FourCC != "" {
			return info, err
		}
	}
	return hevcInfo{}, errors.New("missing HEVC sample entry with hvcC")
}

func sampleHEVCInfo(entry mp4Box) (hevcInfo, error) {
	switch entry.kind {
	case "hvc1", "hev1", "encv":
	default:
		return hevcInfo{}, nil
	}
	data := entry.payload()
	if len(data) < visualSampleHeader {
		return hevcInfo{}, fmt.Errorf("truncated %s sample entry", entry.kind)
	}
	for rest := data[visualSampleHeader:]; len(rest) > 0; {
		child, tail, err := takeMP4Box(rest)
		if err != nil {
			return hevcInfo{}, err
		}
		rest = tail
		if child.kind != "hvcC" {
			continue
		}
		config := child.payload()
		annexB, err := hevcAnnexB(config)
		if err != nil {
			return hevcInfo{}, err
		}
		return hevcInfo{
			Width:  uint32(binary.BigEndian.Uint16(data[24:26])),
			Height: uint32(binary.BigEndian.Uint16(data[26:28])),
			FourCC: entry.kind,
			HVCC:   bytes.Clone(config),
			AnnexB: annexB,
			Level:  config[12],
		}, nil
	}
	return hevcInfo{}, nil
}

func hevcAnnexB(config []byte) ([]byte, error) {
	if len(config) < 23 || config[0] != 1 {
		return nil, errors.New("invalid hvcC configuration record")
	}
	var annexB []byte
	rest := config[23:]
	for range config[22] {
		if len(rest) < 3 {
			return nil, errors.New("truncated hvcC array header")
		}
		nalType := rest[0] & 0x3f
		count := binary.BigEndian.Uint16(rest[1:3])
		rest = rest[3:]
		for range count {
			if len(rest) < 2 {
				return nil, errors.New("truncated hvcC NAL unit length")
			}
			size := int(binary.BigEndian.Uint16(rest[:2]))
			rest = rest[2:]
			if size < 2 || size > len(rest) {
				return nil, errors.New("invalid hvcC NAL unit size")
			}
			if nalType >= 32 && nalType <= 34 {
				annexB = append(annexB, 0, 0, 0, 1)
				annexB = append(annexB, rest[:size]...)
			}
			rest = rest[size:]
		}
	}
	if len(rest) != 0 {
		return nil, errors.New("unexpected trailing bytes in hvcC")
	}
	return annexB, nil
}
