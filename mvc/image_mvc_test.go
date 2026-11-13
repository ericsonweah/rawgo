package mvc

import (
	"context"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	rawimage "github.com/ericsonweah/rawgo/primitives/image"
)

func TestMVCImageIntegrationAndViewHelpers(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.ImageProcessor == nil {
		t.Fatalf("expected app.ImageProcessor to be initialized")
	}

	// Verify image processing pipeline through app.ImageProcessor
	img := image.NewNRGBA(image.Rect(0, 0, 80, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 80; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	pngBytes, err := rawimage.EncodePNG(img)
	if err != nil {
		t.Fatalf("EncodePNG failed: %v", err)
	}
	decoded, fmtName, err := app.ImageProcessor.DecodeBytes(pngBytes)
	if err != nil || fmtName != "png" {
		t.Fatalf("DecodeBytes failed: %v", err)
	}
	resized, err := rawimage.Resize(decoded, 40, 30, rawimage.FilterLanczos3)
	if err != nil || resized.Bounds().Dx() != 40 || resized.Bounds().Dy() != 30 {
		t.Fatalf("Resize failed: %v", err)
	}

	// Verify View template helpers for LCP, below-fold lazy, and hidden-above-fold images
	err = app.Views.RegisterPage("gallery", `<div class="hero">{{ image_lcp "/hero.jpg" "Hero Banner" 1600 900 }}</div><div class="carousel-hidden">{{ image_hidden_above_fold "/slide2.jpg" "Slide 2" 1200 600 }}</div><div class="grid">{{ image_lazy "/card.jpg" "Grid Card" 640 480 }}</div>`)
	if err != nil {
		t.Fatalf("Views.RegisterPage failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/gallery", nil)
	rec := httptest.NewRecorder()
	if err := app.Views.Render(rec, req, http.StatusOK, "gallery", nil); err != nil {
		t.Fatalf("Views.Render failed: %v", err)
	}
	rendered := rec.Body.String()

	if !strings.Contains(rendered, `<img src="/hero.jpg" alt="Hero Banner" width="1600" height="900" fetchpriority="high" decoding="async">`) {
		t.Fatalf("missing LCP hero image markup in %s", rendered)
	}
	if !strings.Contains(rendered, `<img src="/slide2.jpg" alt="Slide 2" width="1200" height="600" loading="lazy" fetchpriority="low" decoding="async">`) {
		t.Fatalf("missing hidden-above-fold carousel image markup in %s", rendered)
	}
	if !strings.Contains(rendered, `<img src="/card.jpg" alt="Grid Card" width="640" height="480" loading="lazy" decoding="async">`) {
		t.Fatalf("missing below-fold lazy image markup in %s", rendered)
	}
}
