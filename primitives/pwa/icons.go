package pwa

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// GeneratedAsset holds a deterministic in-memory browser asset with its Content-Type and ETag.
type GeneratedAsset struct {
	Name        string
	ContentType string
	Data        []byte
	ETag        string
}

func newGeneratedAsset(name, contentType string, data []byte) GeneratedAsset {
	sum := sha256.Sum256(data)
	return GeneratedAsset{
		Name:        name,
		ContentType: contentType,
		Data:        data,
		ETag:        `"` + hex.EncodeToString(sum[:12]) + `"`,
	}
}

// GenerateDefaultIconSVG creates a clean, accessible SVG application icon using the
// configured theme/background colors and a 1-2 character application monogram.
func GenerateDefaultIconSVG(appName, themeHex, bgHex string) []byte {
	monogram := extractMonogram(appName)
	theme := sanitizeHexColorOrDefault(themeHex, "#0f172a")
	accent := "#38bdf8"
	if strings.EqualFold(theme, "#38bdf8") {
		accent = "#0f172a"
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" role="img" aria-label="%s icon">
  <title>%s</title>
  <rect width="512" height="512" rx="96" fill="%s"/>
  <circle cx="256" cy="256" r="176" fill="none" stroke="%s" stroke-width="20" opacity="0.85"/>
  <text x="256" y="288" text-anchor="middle" font-family="system-ui, -apple-system, sans-serif" font-size="160" font-weight="800" fill="#ffffff">%s</text>
</svg>`, html.EscapeString(appName), html.EscapeString(appName), theme, accent, html.EscapeString(monogram))
	return []byte(svg)
}

// GenerateDefaultIconPNG renders a valid binary PNG icon of size `dim x dim` using
// Go's standard library image/png package. When maskable is true, the central emblem
// stays strictly inside the W3C 80% maskable safe-zone circle.
func GenerateDefaultIconPNG(dim int, themeHex, accentHex string, maskable bool) ([]byte, error) {
	if dim < 16 || dim > 1024 {
		dim = 192
	}
	bgRGBA := parseHexColor(themeHex, [4]uint8{15, 23, 42, 255})
	acRGBA := parseHexColor(accentHex, [4]uint8{56, 189, 248, 255})
	bgCol := color.RGBA{R: bgRGBA[0], G: bgRGBA[1], B: bgRGBA[2], A: 255}
	acCol := color.RGBA{R: acRGBA[0], G: acRGBA[1], B: acRGBA[2], A: 255}
	white := color.RGBA{R: 248, G: 250, B: 252, A: 255}

	img := image.NewRGBA(image.Rect(0, 0, dim, dim))
	center := float64(dim) / 2.0
	outerRadius := float64(dim) * 0.34
	innerRadius := float64(dim) * 0.27
	coreRadius := float64(dim) * 0.13
	cornerRadius := float64(dim) * 0.18
	if maskable {
		// Maskable icons must fill the entire square canvas without transparent corners
		// and keep key visual elements inside the inner 40% radius (80% diameter).
		cornerRadius = 0
		outerRadius = float64(dim) * 0.30
		innerRadius = float64(dim) * 0.24
		coreRadius = float64(dim) * 0.11
	}

	outerR2 := outerRadius * outerRadius
	innerR2 := innerRadius * innerRadius
	coreR2 := coreRadius * coreRadius

	for y := 0; y < dim; y++ {
		for x := 0; x < dim; x++ {
			if cornerRadius > 0 && !insideRoundedRect(float64(x)+0.5, float64(y)+0.5, float64(dim), cornerRadius) {
				img.SetRGBA(x, y, color.RGBA{0, 0, 0, 0})
				continue
			}
			dx := (float64(x) + 0.5) - center
			dy := (float64(y) + 0.5) - center
			d2 := dx*dx + dy*dy
			switch {
			case d2 <= coreR2:
				img.SetRGBA(x, y, white)
			case d2 >= innerR2 && d2 <= outerR2:
				img.SetRGBA(x, y, acCol)
			default:
				img.SetRGBA(x, y, bgCol)
			}
		}
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func insideRoundedRect(x, y, size, r float64) bool {
	if x >= r && x <= size-r {
		return true
	}
	if y >= r && y <= size-r {
		return true
	}
	var cx, cy float64
	if x < r {
		cx = r
	} else {
		cx = size - r
	}
	if y < r {
		cy = r
	} else {
		cy = size - r
	}
	dx := x - cx
	dy := y - cy
	return dx*dx+dy*dy <= r*r
}

func extractMonogram(name string) string {
	words := strings.Fields(strings.TrimSpace(name))
	if len(words) == 0 {
		return "RG"
	}
	if len(words) >= 2 {
		r1 := []rune(words[0])
		r2 := []rune(words[1])
		if len(r1) > 0 && len(r2) > 0 {
			return strings.ToUpper(string(r1[0]) + string(r2[0]))
		}
	}
	r := []rune(words[0])
	if len(r) >= 2 {
		return strings.ToUpper(string(r[:2]))
	}
	return strings.ToUpper(string(r[0]))
}

func sanitizeHexColorOrDefault(raw, def string) string {
	trimmed := strings.TrimSpace(raw)
	if hexColorRe.MatchString(trimmed) {
		return trimmed
	}
	return def
}
