package image

import (
	"strings"
	"testing"
)

func FuzzStripJPEGMetadataAndImageTag(f *testing.F) {
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x08, 'E', 'x', 'i', 'f', 0x00, 0x00, 0xFF, 0xD9}, "/hero.jpg", "Hero <script>")
	f.Add([]byte("not-a-jpeg"), "/img/card.png", `Card "quote" & more`)

	f.Fuzz(func(t *testing.T, rawJPEG []byte, src, alt string) {
		_ = ReadEXIFOrientation(rawJPEG)
		_, _ = StripJPEGMetadata(rawJPEG)

		for _, mode := range []PriorityMode{PriorityDefault, PriorityHighLCP, PriorityBelowFoldLazy, PriorityHiddenAboveFold} {
			tag, err := RenderImageTag(ImageTagOptions{
				Src:      src,
				Alt:      alt,
				Width:    640,
				Height:   360,
				Priority: mode,
			})
			if strings.TrimSpace(src) == "" {
				if err != ErrEmptyImageSrc {
					t.Fatalf("expected ErrEmptyImageSrc for blank src, got %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("RenderImageTag failed: %v", err)
			}
			if mode == PriorityHighLCP && strings.Contains(tag, `loading="lazy"`) {
				t.Fatalf("LCP image must never combine fetchpriority=high with loading=lazy: %s", tag)
			}
			if mode == PriorityBelowFoldLazy && strings.Contains(tag, `fetchpriority="low"`) {
				t.Fatalf("below-fold lazy image must never emit redundant fetchpriority=low: %s", tag)
			}
			if strings.Contains(tag, `fetchpriority="auto"`) || strings.Contains(tag, `loading="auto"`) {
				t.Fatalf("must never emit non-standard auto priority/loading attributes: %s", tag)
			}
		}
	})
}
