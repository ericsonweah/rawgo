package image

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"strings"
	"testing"
)

func createSampleGradientImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / max(1, w-1)),
				G: uint8((y * 255) / max(1, h-1)),
				B: 160,
				A: 255,
			})
		}
	}
	return img
}

func injectEXIFOrientation(jpegBytes []byte, orientation uint16) []byte {
	// Construct a minimal APP1 Exif segment with little-endian TIFF header and 1 IFD entry (tag 0x0112)
	var app1 bytes.Buffer
	app1.WriteString("Exif\x00\x00")
	// Little-endian TIFF header: "II", 0x002A, offset 8
	app1.Write([]byte{'I', 'I', 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00})
	// 1 IFD entry
	_ = binary.Write(&app1, binary.LittleEndian, uint16(1))
	// Tag 0x0112 (Orientation), Type 3 (SHORT), Count 1, Value
	_ = binary.Write(&app1, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&app1, binary.LittleEndian, uint16(3))
	_ = binary.Write(&app1, binary.LittleEndian, uint32(1))
	_ = binary.Write(&app1, binary.LittleEndian, orientation)
	_ = binary.Write(&app1, binary.LittleEndian, uint16(0))
	// Next IFD offset = 0
	_ = binary.Write(&app1, binary.LittleEndian, uint32(0))

	payload := app1.Bytes()
	segLen := uint16(len(payload) + 2)

	var out bytes.Buffer
	out.Write(jpegBytes[:2]) // SOI 0xFF 0xD8
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(payload)
	out.Write(jpegBytes[2:])
	return out.Bytes()
}

func TestImagePipelineDecodeResizeCropAndEncoders(t *testing.T) {
	proc := NewProcessor(ProcessorOptions{
		MaxDimension:       512,
		MaxPixels:          512 * 512,
		DefaultJPEGQuality: 85,
	})

	src := createSampleGradientImage(120, 80)
	pngBytes, err := EncodePNG(src)
	if err != nil {
		t.Fatalf("EncodePNG failed: %v", err)
	}

	decoded, format, err := proc.DecodeBytes(pngBytes)
	if err != nil || format != "png" {
		t.Fatalf("DecodeBytes failed: format=%q err=%v", format, err)
	}

	for _, filter := range []ResampleFilter{FilterNearest, FilterBilinear, FilterLanczos3} {
		resized, err := Resize(decoded, 60, 40, filter)
		if err != nil {
			t.Fatalf("Resize(%s) failed: %v", filter, err)
		}
		if resized.Bounds().Dx() != 60 || resized.Bounds().Dy() != 40 {
			t.Fatalf("unexpected dimensions for %s: %v", filter, resized.Bounds())
		}
	}

	fitted, err := Fit(decoded, 50, 50, FilterLanczos3)
	if err != nil {
		t.Fatalf("Fit failed: %v", err)
	}
	if fitted.Bounds().Dx() != 50 || fitted.Bounds().Dy() != 33 {
		t.Fatalf("expected 50x33 proportional fit, got %dx%d", fitted.Bounds().Dx(), fitted.Bounds().Dy())
	}

	cropped, err := CropCenter(decoded, 40, 40)
	if err != nil || cropped.Bounds().Dx() != 40 || cropped.Bounds().Dy() != 40 {
		t.Fatalf("CropCenter failed: %v", err)
	}

	gray := Grayscale(cropped)
	c := gray.NRGBAAt(10, 10)
	if c.R != c.G || c.G != c.B {
		t.Fatalf("expected equal RGB channels in grayscale image, got %+v", c)
	}

	adj := AdjustBrightnessContrast(cropped, 15, 20)
	if adj.Bounds().Dx() != 40 {
		t.Fatalf("unexpected adjusted image bounds")
	}

	lqip, err := GenerateLQIPDataURI(src)
	if err != nil || !strings.HasPrefix(lqip, "data:image/png;base64,") {
		t.Fatalf("GenerateLQIPDataURI failed: %q %v", lqip, err)
	}

	gifBytes, err := EncodeGIF(cropped, 64)
	if err != nil || len(gifBytes) < 16 {
		t.Fatalf("EncodeGIF failed: %v", err)
	}
}

func TestDecompressionBombGuardAndEXIFStrip(t *testing.T) {
	smallLimitProc := NewProcessor(ProcessorOptions{
		MaxDimension: 64,
		MaxPixels:    64 * 64,
	})
	oversized := createSampleGradientImage(100, 100)
	pngBytes, _ := EncodePNG(oversized)
	if _, _, err := smallLimitProc.DecodeBytes(pngBytes); err != ErrImageTooLarge {
		t.Fatalf("expected ErrImageTooLarge, got %v", err)
	}

	jpegBytes, err := EncodeJPEG(createSampleGradientImage(48, 32), 85)
	if err != nil {
		t.Fatalf("EncodeJPEG failed: %v", err)
	}
	withExif := injectEXIFOrientation(jpegBytes, 6)
	if got := ReadEXIFOrientation(withExif); got != 6 {
		t.Fatalf("expected EXIF orientation 6, got %d", got)
	}

	stripped, err := StripJPEGMetadata(withExif)
	if err != nil {
		t.Fatalf("StripJPEGMetadata failed: %v", err)
	}
	if got := ReadEXIFOrientation(stripped); got != 1 {
		t.Fatalf("expected EXIF orientation reset to 1 after stripping APP1, got %d", got)
	}
	// Verify stripped JPEG still decodes cleanly
	proc := NewProcessor(ProcessorOptions{})
	if _, fmtName, err := proc.DecodeBytes(stripped); err != nil || fmtName != "jpeg" {
		t.Fatalf("stripped JPEG failed to decode: fmt=%q err=%v", fmtName, err)
	}
}

func TestRenderImageTagAndPicturePriorityRules(t *testing.T) {
	// 1. LCP Hero image: fetchpriority="high", NO loading="lazy"
	lcpTag, err := RenderImageTag(ImageTagOptions{
		Src:      "/assets/hero.jpg",
		Alt:      "Hero banner",
		Width:    1600,
		Height:   900,
		Priority: PriorityHighLCP,
	})
	if err != nil {
		t.Fatalf("RenderImageTag failed: %v", err)
	}
	if !strings.Contains(lcpTag, `fetchpriority="high"`) || strings.Contains(lcpTag, `loading="lazy"`) {
		t.Fatalf("LCP tag violated optimize-image-priority rules: %s", lcpTag)
	}

	// 2. Below-the-fold lazy image: loading="lazy", NO fetchpriority="low"
	lazyTag, err := RenderImageTag(ImageTagOptions{
		Src:      "/assets/card.jpg",
		Alt:      "Product card",
		Width:    640,
		Height:   480,
		Priority: PriorityBelowFoldLazy,
	})
	if err != nil {
		t.Fatalf("RenderImageTag failed: %v", err)
	}
	if !strings.Contains(lazyTag, `loading="lazy"`) || strings.Contains(lazyTag, `fetchpriority=`) {
		t.Fatalf("below-fold lazy tag must not include fetchpriority: %s", lazyTag)
	}

	// 3. Hidden above-the-fold carousel image: loading="lazy" AND fetchpriority="low"
	carouselTag, err := RenderImageTag(ImageTagOptions{
		Src:      "/assets/slide-2.jpg",
		Alt:      "Carousel slide 2",
		Width:    1200,
		Height:   600,
		Priority: PriorityHiddenAboveFold,
	})
	if err != nil {
		t.Fatalf("RenderImageTag failed: %v", err)
	}
	if !strings.Contains(carouselTag, `loading="lazy"`) || !strings.Contains(carouselTag, `fetchpriority="low"`) {
		t.Fatalf("hidden above-fold tag expected both loading=lazy and fetchpriority=low: %s", carouselTag)
	}

	// 4. Default priority: omits fetchpriority altogether (never fetchpriority="auto")
	defaultPic, err := RenderResponsivePicture(
		[]PictureSource{
			{Srcset: "/assets/photo.avif 1x, /assets/photo@2x.avif 2x", Type: "image/avif"},
		},
		ImageTagOptions{
			Src:      "/assets/photo.jpg",
			Alt:      "Standard photo",
			Width:    800,
			Height:   600,
			Priority: PriorityDefault,
		},
	)
	if err != nil {
		t.Fatalf("RenderResponsivePicture failed: %v", err)
	}
	if strings.Contains(defaultPic, `fetchpriority=`) || !strings.HasPrefix(defaultPic, "<picture><source ") {
		t.Fatalf("unexpected default picture output: %s", defaultPic)
	}
}
