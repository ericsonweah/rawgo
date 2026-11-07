package image

import (
	"errors"
	"fmt"
	"html"
	"strings"
)

// PriorityMode defines how an image's fetch priority and lazy loading attributes are emitted,
// following modern Core Web Vitals (LCP) best practices (`optimize-image-priority`).
type PriorityMode string

const (
	// PriorityDefault omits fetchpriority so the browser uses its native default heuristics.
	PriorityDefault PriorityMode = ""
	// PriorityHighLCP marks the primary above-the-fold Largest Contentful Paint image:
	// emits fetchpriority="high" and never combines it with loading="lazy".
	PriorityHighLCP PriorityMode = "lcp"
	// PriorityBelowFoldLazy marks standard below-the-fold images:
	// emits loading="lazy" and decoding="async", and omits fetchpriority="low".
	PriorityBelowFoldLazy PriorityMode = "below-fold"
	// PriorityHiddenAboveFold marks above-the-fold images that are initially hidden
	// (such as off-screen carousel slides or collapsed mega-menu previews):
	// emits fetchpriority="low" and loading="lazy".
	PriorityHiddenAboveFold PriorityMode = "hidden-above-fold"
)

var (
	// ErrEmptyImageSrc is returned when Src is missing in ImageTagOptions.
	ErrEmptyImageSrc = errors.New("image: src attribute is required")
)

// ImageTagOptions configures responsive HTML `<img>` markup generation.
type ImageTagOptions struct {
	Src      string       `json:"src"`
	Alt      string       `json:"alt"`
	Width    int          `json:"width"`
	Height   int          `json:"height"`
	Srcset   string       `json:"srcset"`
	Sizes    string       `json:"sizes"`
	Class    string       `json:"class"`
	Priority PriorityMode `json:"priority"`
}

// PictureSource describes a `<source>` element inside a `<picture>` block.
type PictureSource struct {
	Srcset string `json:"srcset"`
	Type   string `json:"type"`
	Media  string `json:"media"`
	Sizes  string `json:"sizes"`
}

// RenderImageTag generates a modern, Core Web Vitals-compliant `<img>` tag.
//
// Rules enforced (`optimize-image-priority`):
//   - PriorityHighLCP emits `fetchpriority="high"` and never emits `loading="lazy"`.
//   - PriorityBelowFoldLazy emits `loading="lazy"` and never emits `fetchpriority="low"`.
//   - PriorityHiddenAboveFold emits `fetchpriority="low"` and `loading="lazy"`.
//   - PriorityDefault omits `fetchpriority` (never emits `fetchpriority="auto"`, `importance`, or `loading="auto"`).
func RenderImageTag(opts ImageTagOptions) (string, error) {
	src := strings.TrimSpace(opts.Src)
	if src == "" {
		return "", ErrEmptyImageSrc
	}

	var b strings.Builder
	b.WriteString(`<img src="`)
	b.WriteString(html.EscapeString(src))
	b.WriteString(`" alt="`)
	b.WriteString(html.EscapeString(opts.Alt))
	b.WriteByte('"')

	if opts.Width > 0 {
		fmt.Fprintf(&b, ` width="%d"`, opts.Width)
	}
	if opts.Height > 0 {
		fmt.Fprintf(&b, ` height="%d"`, opts.Height)
	}
	if s := strings.TrimSpace(opts.Srcset); s != "" {
		b.WriteString(` srcset="`)
		b.WriteString(html.EscapeString(s))
		b.WriteByte('"')
	}
	if s := strings.TrimSpace(opts.Sizes); s != "" {
		b.WriteString(` sizes="`)
		b.WriteString(html.EscapeString(s))
		b.WriteByte('"')
	}
	if s := strings.TrimSpace(opts.Class); s != "" {
		b.WriteString(` class="`)
		b.WriteString(html.EscapeString(s))
		b.WriteByte('"')
	}

	switch opts.Priority {
	case PriorityHighLCP:
		// Critical LCP hero image: boost fetch priority and never combine with loading="lazy"
		b.WriteString(` fetchpriority="high" decoding="async"`)
	case PriorityBelowFoldLazy:
		// Standard below-the-fold image: use loading="lazy" without redundant fetchpriority="low"
		b.WriteString(` loading="lazy" decoding="async"`)
	case PriorityHiddenAboveFold:
		// Initially hidden above-the-fold image (e.g., inactive carousel slide):
		// deprioritize with fetchpriority="low" and lazy load
		b.WriteString(` loading="lazy" fetchpriority="low" decoding="async"`)
	default:
		// Default priority: omit fetchpriority attribute entirely
		b.WriteString(` decoding="async"`)
	}

	b.WriteByte('>')
	return b.String(), nil
}

// RenderResponsivePicture wraps one or more `<source>` elements and a fallback `<img>` inside `<picture>`.
func RenderResponsivePicture(sources []PictureSource, img ImageTagOptions) (string, error) {
	imgTag, err := RenderImageTag(img)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("<picture>")
	for _, src := range sources {
		srcset := strings.TrimSpace(src.Srcset)
		if srcset == "" {
			continue
		}
		b.WriteString(`<source srcset="`)
		b.WriteString(html.EscapeString(srcset))
		b.WriteByte('"')
		if t := strings.TrimSpace(src.Type); t != "" {
			b.WriteString(` type="`)
			b.WriteString(html.EscapeString(t))
			b.WriteByte('"')
		}
		if m := strings.TrimSpace(src.Media); m != "" {
			b.WriteString(` media="`)
			b.WriteString(html.EscapeString(m))
			b.WriteByte('"')
		}
		if sz := strings.TrimSpace(src.Sizes); sz != "" {
			b.WriteString(` sizes="`)
			b.WriteString(html.EscapeString(sz))
			b.WriteByte('"')
		}
		b.WriteByte('>')
	}
	b.WriteString(imgTag)
	b.WriteString("</picture>")
	return b.String(), nil
}
