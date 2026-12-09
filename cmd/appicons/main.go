// Command appicons regenerates the application and tray PNGs from the same
// source that mygo uses for every macOS ICNS and Windows icon resource size.
// Run from the repository root: go run ./cmd/appicons
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"

	"golang.org/x/image/draw"
)

func main() {
	raw, err := os.ReadFile("resources/icon.png")
	if err != nil {
		log.Fatal(err)
	}
	source, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		log.Fatal(err)
	}
	if source.Bounds().Dx() != source.Bounds().Dy() {
		log.Fatal("resources/icon.png must be square")
	}
	for _, output := range []struct {
		path string
		size int
	}{
		{"internal/app/logo.png", 128},
		{"internal/app/tray.png", 32},
	} {
		img := image.NewNRGBA(image.Rect(0, 0, output.size, output.size))
		draw.CatmullRom.Scale(img, img.Bounds(), source, source.Bounds(), draw.Src, nil)
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, img); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(output.path, encoded.Bytes(), 0644); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%s: %dx%d\n", output.path, output.size, output.size)
	}
}
