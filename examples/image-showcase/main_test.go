package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	rawimage "github.com/ericsonweah/rawgo/primitives/image"
)

func TestImageShowcaseEndpoints(t *testing.T) {
	h := newHandler()

	req := httptest.NewRequest(http.MethodGet, "/resize.png?w=48&h=32", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	proc := rawimage.NewProcessor(rawimage.ProcessorOptions{})
	img, fmtName, err := proc.DecodeBytes(rec.Body.Bytes())
	if err != nil || fmtName != "png" || img.Bounds().Dx() != 48 || img.Bounds().Dy() != 32 {
		t.Fatalf("unexpected decoded PNG: fmt=%q bounds=%v err=%v", fmtName, img.Bounds(), err)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/markup", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	body := rec2.Body.String()
	if rec2.Code != http.StatusOK ||
		!strings.Contains(body, `fetchpriority=\"high\"`) ||
		!strings.Contains(body, `fetchpriority=\"low\"`) ||
		!strings.Contains(body, `data:image/png;base64,`) {
		t.Fatalf("unexpected /markup response: %d %s", rec2.Code, body)
	}
}
