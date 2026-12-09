package app

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"slices"
	"testing"

	"github.com/egoist/mygo/transfer"
)

// copyGIF is a GIF of two 8x8 frames, red then blue.
func copyGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}}
	frames := make([]*image.Paletted, 2)
	for i := range frames {
		frames[i] = image.NewPaletted(image.Rect(0, 0, 8, 8), pal)
		if i == 1 {
			for j := range frames[i].Pix {
				frames[i].Pix[j] = 1
			}
		}
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: frames, Delay: []int{0, 0}, Config: image.Config{ColorModel: pal, Width: 8, Height: 8}}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// copyWebP is an animated WebP of two 4x4 frames, red then blue.
const copyWebP = "524946468400000057454250565038580a00000002000000030000030000" +
	"414e494d06000000ffffffff0000414e4d46280000000000000000000300" +
	"00030000fa0000025650384c0f0000002f03c000000710e58ffe0722a2ff" +
	"0100414e4d4628000000000000000000030000030000fa0000005650384c" +
	"0f0000002f03c000000710d1fefe0722a2ff0100"

// A picture the clipboard cannot take as it is decodes to a PNG of its
// picture: a GIF, an animated WebP's first frame and a JPEG among them.
func TestPicturePNGMakesAClipboardPNG(t *testing.T) {
	t.Parallel()
	var jpg bytes.Buffer
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			src.SetRGBA(x, y, color.RGBA{G: 200, A: 255})
		}
	}
	if err := jpeg.Encode(&jpg, src, nil); err != nil {
		t.Fatal(err)
	}
	webp, err := hex.DecodeString(copyWebP)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		data []byte
		w, h int
	}{
		"gif":  {copyGIF(t), 8, 8},
		"jpeg": {jpg.Bytes(), 8, 8},
		"webp": {webp, 4, 4},
	} {
		pngData, err := picturePNG(tc.data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		img, err := png.Decode(bytes.NewReader(pngData))
		if err != nil {
			t.Fatalf("%s: not a PNG: %v", name, err)
		}
		if b := img.Bounds(); b.Dx() != tc.w || b.Dy() != tc.h {
			t.Fatalf("%s: %v, want %dx%d", name, b, tc.w, tc.h)
		}
	}
	pngData, err := picturePNG(copyGIF(t))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := img.At(0, 0).RGBA()
	if r <= b {
		t.Fatalf("r=%d b=%d, want the red first frame", r, b)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	same, err := picturePNG(pngBuf.Bytes())
	if err != nil || !bytes.Equal(same, pngBuf.Bytes()) {
		t.Fatalf("a PNG was not kept as it is: %v", err)
	}
}

// The clipboard carries the picture's own file, so an animation keeps its
// frames, and a PNG of its picture.
func TestPictureDataOffersTheFileAndThePicture(t *testing.T) {
	t.Parallel()
	data := copyGIF(t)
	a := &app{}
	d := a.pictureData("https://x.test/copy-data.gif", data)
	if n := len(d.Items()); n != 1 {
		t.Fatalf("%d clipboard items, want the file and the PNG in one", n)
	}
	files, err := d.Files()
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v: %v", files, err)
	}
	t.Cleanup(func() { os.Remove(files[0]) })
	got, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("copied file: %v", err)
	}
	if !slices.Contains(d.Formats(), transfer.PNG) {
		t.Fatalf("formats %v, want the picture as PNG", d.Formats())
	}
	pngData, err := d.Read(transfer.PNG)
	if err != nil || !bytes.HasPrefix(pngData, []byte("\x89PNG")) {
		t.Fatalf("PNG: %v", err)
	}
	if empty := a.pictureData("https://x.test/copy-nothing.gif", nil); len(empty.Formats()) != 0 {
		t.Fatalf("no data offered %v", empty.Formats())
	}
}
