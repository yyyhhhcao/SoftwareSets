package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"io"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/webp"
)

// A comment's moving picture, a GIF's or an animated WebP's, plays in a
// player (#230), its frames decoded as it plays; past these it stays still:
// its encoded size, and its frames' size, which the player keeps a picture
// of, and the decoder another.
const (
	motionMaxBytes  = 8 << 20
	motionMaxPixels = 1024 * 1024
)

// motionDecoder returns a decoder of data's frames if it is a GIF or a WebP
// of more than one frame, within the limits above, and the bytes it holds
// as it plays; nil for a still picture.
func motionDecoder(data []byte) (ui.VideoDecoder, int) {
	if len(data) > motionMaxBytes {
		return nil, 0
	}
	switch {
	case gifMoves(data):
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width*cfg.Height > motionMaxPixels {
			return nil, 0
		}
		d, err := ui.NewGIFDecoder(data)
		if err != nil {
			return nil, 0
		}
		// Its frames a byte a pixel, compressed in data maybe five times
		// over, and its picture, four bytes a pixel.
		return d, 5*len(data) + 4*cfg.Width*cfg.Height
	default:
		d, err := newWebPAnim(data)
		if err != nil {
			return nil, 0
		}
		return d, len(data) + 4*d.pic.Rect.Dx()*d.pic.Rect.Dy()
	}
}

// gifMoves reports whether data is a GIF of two frames or more, by walking
// its blocks to the second image without decoding one.
func gifMoves(data []byte) bool {
	if len(data) < 13 || string(data[:4]) != "GIF8" {
		return false
	}
	at := 13
	if data[10]&0x80 != 0 { // the global color table
		at += 3 << (data[10]&7 + 1)
	}
	subBlocks := func() bool { // skips data sub-blocks, to past their terminator
		for at < len(data) {
			n := int(data[at])
			at += 1 + n
			if n == 0 {
				return true
			}
		}
		return false
	}
	frames := 0
	for at < len(data) {
		switch data[at] {
		case 0x21: // an extension: its label, then its sub-blocks
			at += 2
			if !subBlocks() {
				return false
			}
		case 0x2c: // an image: its descriptor, its color table, its LZW data
			if frames++; frames > 1 {
				return true
			}
			if at+10 > len(data) {
				return false
			}
			flags := data[at+9]
			at += 10
			if flags&0x80 != 0 {
				at += 3 << (flags&7 + 1)
			}
			at++ // LZW's least code size
			if !subBlocks() {
				return false
			}
		default: // the trailer, or what is not a GIF's
			return false
		}
	}
	return false
}

// webPAnim decodes an animated WebP's frames, each drawn over what the ones
// before it left as their flags say, into one picture, as browsers show it.
type webPAnim struct {
	data   []byte // the WebP, whose first 30 bytes its frames' stills take
	frames []webPFrame
	next   int
	pic    *image.RGBA
	still  []byte // the frame being decoded, as a still WebP; kept for the next
}

// webPFrame is an ANMF chunk: where its picture goes on the canvas, for how
// long, how it draws, how it goes, and its picture's chunks in data.
type webPFrame struct {
	at              image.Rectangle
	delay           time.Duration
	blend, clearBGs bool
	image           []byte
}

const webPHeader = 30 // RIFF, WEBP and the VP8X chunk

// newWebPAnim reads the frames of data, an animated WebP of two frames or
// more within motionMaxPixels.
func newWebPAnim(data []byte) (*webPAnim, error) {
	if len(data) < webPHeader || string(data[:4]) != "RIFF" || string(data[8:16]) != "WEBPVP8X" ||
		binary.LittleEndian.Uint32(data[16:20]) != 10 || data[20]&0x02 == 0 {
		return nil, errors.New("not an animated WebP")
	}
	u24 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }
	w, h := u24(data[24:27])+1, u24(data[27:30])+1
	if w*h > motionMaxPixels {
		return nil, errors.New("animated WebP too large")
	}
	d := &webPAnim{data: data, pic: image.NewRGBA(image.Rect(0, 0, w, h))}
	for chunks := data[webPHeader:]; len(chunks) >= 8; {
		size := uint64(binary.LittleEndian.Uint32(chunks[4:8]))
		if size+size%2 > uint64(len(chunks)-8) {
			break
		}
		if string(chunks[:4]) == "ANMF" && size >= 16+8 {
			f := chunks[8 : 8+size]
			x, y := 2*u24(f[0:3]), 2*u24(f[3:6])
			delay := time.Duration(u24(f[12:15])) * time.Millisecond
			if delay <= 10*time.Millisecond { // as browsers show it
				delay = 100 * time.Millisecond
			}
			d.frames = append(d.frames, webPFrame{
				at:       image.Rect(x, y, x+u24(f[6:9])+1, y+u24(f[9:12])+1),
				delay:    delay,
				blend:    f[15]&0x02 == 0,
				clearBGs: f[15]&0x01 != 0,
				image:    f[16:],
			})
		}
		chunks = chunks[8+size+size%2:]
	}
	if len(d.frames) < 2 {
		return nil, errors.New("animated WebP of one frame")
	}
	return d, nil
}

// webPStill is a frame of an animated WebP, the ANMF chunk's picture and
// its size, as a still WebP; header is the animated one's first 30 bytes.
func webPStill(buf, header []byte, size [6]byte, image []byte) []byte {
	still := append(buf[:0], header[:webPHeader]...)
	still[20] = 0
	if len(image) >= 4 && string(image[:4]) == "ALPH" {
		still[20] = 0x10
	}
	copy(still[24:30], size[:])
	still = append(still, image...)
	binary.LittleEndian.PutUint32(still[4:8], uint32(len(still)-8))
	return still
}

func (d *webPAnim) Next() (ui.VideoFrame, error) {
	if d.next >= len(d.frames) {
		return ui.VideoFrame{}, io.EOF
	}
	if d.next > 0 {
		if prev := d.frames[d.next-1]; prev.clearBGs {
			draw.Draw(d.pic, prev.at, image.Transparent, image.Point{}, draw.Src)
		}
	}
	f := d.frames[d.next]
	var size [6]byte
	w, h := f.at.Dx()-1, f.at.Dy()-1
	size = [6]byte{byte(w), byte(w >> 8), byte(w >> 16), byte(h), byte(h >> 8), byte(h >> 16)}
	d.still = webPStill(d.still, d.data, size, f.image)
	img, err := webp.Decode(bytes.NewReader(d.still))
	if err != nil {
		return ui.VideoFrame{}, err
	}
	op := draw.Src
	if f.blend {
		op = draw.Over
	}
	draw.Draw(d.pic, f.at, img, img.Bounds().Min, op)
	d.next++
	return ui.VideoFrame{Image: d.pic, Duration: f.delay}, nil
}

func (d *webPAnim) Rewind() error {
	d.next = 0
	clear(d.pic.Pix)
	return nil
}
