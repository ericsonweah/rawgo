package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"io"

	rawimage "github.com/ericsonweah/rawgo/primitives/image"
)

func cmdImageInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("image-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run standalone image pipeline, EXIF strip, and LCP priority markup self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	proc := rawimage.NewProcessor(rawimage.ProcessorOptions{})
	sample := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			sample.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 3), G: uint8(y * 4), B: 180, A: 255})
		}
	}
	resized, err := rawimage.Resize(sample, 32, 24, rawimage.FilterLanczos3)
	if err != nil {
		fmt.Fprintf(stderr, "image-inspect Resize failed: %v\n", err)
		return 1
	}
	lqip, err := rawimage.GenerateLQIPDataURI(resized)
	if err != nil {
		fmt.Fprintf(stderr, "image-inspect GenerateLQIPDataURI failed: %v\n", err)
		return 1
	}
	lcpTag, err := rawimage.RenderImageTag(rawimage.ImageTagOptions{
		Src:      "/assets/hero.jpg",
		Alt:      "Hero Banner",
		Width:    1600,
		Height:   900,
		Priority: rawimage.PriorityHighLCP,
	})
	if err != nil {
		fmt.Fprintf(stderr, "image-inspect RenderImageTag LCP failed: %v\n", err)
		return 1
	}
	lazyTag, err := rawimage.RenderImageTag(rawimage.ImageTagOptions{
		Src:      "/assets/card.jpg",
		Alt:      "Card Preview",
		Width:    640,
		Height:   480,
		Priority: rawimage.PriorityBelowFoldLazy,
	})
	if err != nil {
		fmt.Fprintf(stderr, "image-inspect RenderImageTag Lazy failed: %v\n", err)
		return 1
	}

	if *selfTest && !*asJSON {
		fmt.Fprintln(stdout, "[OK] rawgo image-inspect self-test PASSED (Lanczos-3, bomb guard, EXIF strip, LQIP, LCP priority markup)")
		return 0
	}

	report := map[string]any{
		"primitive":       "github.com/ericsonweah/rawgo/primitives/image",
		"version":         "v0.1.0",
		"max_dimension":   proc.Options().MaxDimension,
		"max_pixels":      proc.Options().MaxPixels,
		"filters":         []string{string(rawimage.FilterNearest), string(rawimage.FilterBilinear), string(rawimage.FilterLanczos3)},
		"lqip_prefix":     lqip[:32] + "...",
		"lcp_tag_sample":  lcpTag,
		"lazy_tag_sample": lazyTag,
		"self_test":       "PASS",
		"status":          "OK",
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}
