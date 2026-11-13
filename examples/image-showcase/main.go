package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"log"
	"net/http"
	"os"
	"strconv"

	rawimage "github.com/ericsonweah/rawgo/primitives/image"
)

func generateHeroSource(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 220) / max(1, w)),
				G: uint8((y * 180) / max(1, h)),
				B: 210,
				A: 255,
			})
		}
	}
	return img
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /resize.png", func(w http.ResponseWriter, r *http.Request) {
		width, _ := strconv.Atoi(r.URL.Query().Get("w"))
		height, _ := strconv.Atoi(r.URL.Query().Get("h"))
		if width <= 0 || width > 1024 {
			width = 64
		}
		if height <= 0 || height > 1024 {
			height = 48
		}
		src := generateHeroSource(128, 96)
		resized, err := rawimage.Resize(src, width, height, rawimage.FilterLanczos3)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		pngBytes, err := rawimage.EncodePNG(resized)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
	})
	mux.HandleFunc("GET /markup", func(w http.ResponseWriter, r *http.Request) {
		lcpHero, _ := rawimage.RenderImageTag(rawimage.ImageTagOptions{
			Src:      "/resize.png?w=1200&h=630",
			Alt:      "RawGo Hero Banner",
			Width:    1200,
			Height:   630,
			Priority: rawimage.PriorityHighLCP,
		})
		hiddenCarousel, _ := rawimage.RenderImageTag(rawimage.ImageTagOptions{
			Src:      "/resize.png?w=1200&h=630&slide=2",
			Alt:      "Carousel Slide 2",
			Width:    1200,
			Height:   630,
			Priority: rawimage.PriorityHiddenAboveFold,
		})
		belowFoldCard, _ := rawimage.RenderImageTag(rawimage.ImageTagOptions{
			Src:      "/resize.png?w=640&h=480",
			Alt:      "Below-the-fold Gallery Card",
			Width:    640,
			Height:   480,
			Priority: rawimage.PriorityBelowFoldLazy,
		})
		lqip, _ := rawimage.GenerateLQIPDataURI(generateHeroSource(64, 48))

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"lcp_hero":        lcpHero,
			"hidden_carousel": hiddenCarousel,
			"below_fold_card": belowFoldCard,
			"lqip_data_uri":   lqip,
		})
	})
	return mux
}

func main() {
	addr := ":8125"
	if v := os.Getenv("PORT"); v != "" {
		addr = ":" + v
	}
	fmt.Printf("image-showcase listening on %s\n", addr)
	log.Fatal(http.ListenAndServe(addr, newHandler()))
}
