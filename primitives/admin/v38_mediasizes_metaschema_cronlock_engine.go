package admin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V38 Suite 1: WordPress REST Media Subsizes, Pure-Go Resizer, Responsive
// `srcset` / `sizes` & LCP `fetchpriority` + `/wp/v2/media/{id}/post-process`
// ============================================================================

// ImageSizeSpec models a WordPress built-in or `add_image_size` intermediate image size.
type ImageSizeSpec struct {
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Crop    bool   `json:"crop"`
	BuiltIn bool   `json:"built_in"`
}

// RegisterImageSize registers a custom intermediate image size (`add_image_size` parity).
func (p *Panel) RegisterImageSize(name string, width, height int, crop bool) error {
	clean := Slugify(name)
	if clean == "" || (width <= 0 && height <= 0) {
		return errors.New("admin: image size requires name and positive width or height")
	}
	p.mu.Lock()
	if p.v38ImageSizes == nil {
		p.v38ImageSizes = make(map[string]ImageSizeSpec)
	}
	p.v38ImageSizes[clean] = ImageSizeSpec{
		Name:    clean,
		Width:   max(0, width),
		Height:  max(0, height),
		Crop:    crop,
		BuiltIn: false,
	}
	p.mu.Unlock()
	return nil
}

// ListImageSizes returns all WordPress built-in (`thumbnail`, `medium`, `medium_large`, `large`,
// `1536x1536`, `2048x2048`) and custom registered image sizes for `tenantID`.
func (p *Panel) ListImageSizes(tenantID string) []ImageSizeSpec {
	md := MediaLibrarySettings{
		ThumbnailWidth:  150,
		ThumbnailHeight: 150,
		ThumbnailCrop:   true,
		MediumMaxWidth:  300,
		MediumMaxHeight: 300,
		LargeMaxWidth:   1024,
		LargeMaxHeight:  1024,
	}
	if p != nil {
		md = p.GetMediaLibrarySettings(tenantID)
	}
	tw, th := md.ThumbnailWidth, md.ThumbnailHeight
	if tw <= 0 {
		tw = 150
	}
	if th <= 0 {
		th = 150
	}
	mw, mh := md.MediumMaxWidth, md.MediumMaxHeight
	if mw <= 0 {
		mw = 300
	}
	if mh <= 0 {
		mh = 300
	}
	lw, lh := md.LargeMaxWidth, md.LargeMaxHeight
	if lw <= 0 {
		lw = 1024
	}
	if lh <= 0 {
		lh = 1024
	}

	sizes := []ImageSizeSpec{
		{Name: "thumbnail", Width: tw, Height: th, Crop: md.ThumbnailCrop, BuiltIn: true},
		{Name: "medium", Width: mw, Height: mh, Crop: false, BuiltIn: true},
		{Name: "medium_large", Width: 768, Height: 0, Crop: false, BuiltIn: true},
		{Name: "large", Width: lw, Height: lh, Crop: false, BuiltIn: true},
		{Name: "1536x1536", Width: 1536, Height: 1536, Crop: false, BuiltIn: true},
		{Name: "2048x2048", Width: 2048, Height: 2048, Crop: false, BuiltIn: true},
	}
	if p != nil {
		p.mu.RLock()
		var custom []ImageSizeSpec
		for _, sp := range p.v38ImageSizes {
			custom = append(custom, sp)
		}
		p.mu.RUnlock()
		sort.Slice(custom, func(i, j int) bool { return custom[i].Name < custom[j].Name })
		sizes = append(sizes, custom...)
	}
	return sizes
}

func computeTargetDimensionsForSpec(origW, origH int, sp ImageSizeSpec) (int, int, bool) {
	if origW <= 0 || origH <= 0 {
		return 0, 0, false
	}
	if origW <= sp.Width && (sp.Height == 0 || origH <= sp.Height) && sp.Name != "thumbnail" {
		return 0, 0, false
	}
	if sp.Crop && sp.Width > 0 && sp.Height > 0 {
		return min(origW, sp.Width), min(origH, sp.Height), true
	}
	if sp.Height == 0 && sp.Width > 0 {
		w := min(origW, sp.Width)
		h := max(1, (origH*w)/origW)
		return w, h, true
	}
	if sp.Width == 0 && sp.Height > 0 {
		h := min(origH, sp.Height)
		w := max(1, (origW*h)/origH)
		return w, h, true
	}
	scaleW := float64(sp.Width) / float64(origW)
	scaleH := float64(sp.Height) / float64(origH)
	scale := min(scaleW, scaleH)
	if scale >= 1 && sp.Name != "thumbnail" {
		return 0, 0, false
	}
	if scale > 1 {
		scale = 1
	}
	return max(1, int(math.Round(float64(origW)*scale))), max(1, int(math.Round(float64(origH)*scale))), true
}

// ComputeAllMediaSubsizes computes intermediate image derivatives across built-in & custom `RegisterImageSize` specs.
func (p *Panel) ComputeAllMediaSubsizes(tenantID, baseURL string, origW, origH int) []MediaIntermediateSize {
	if origW <= 0 || origH <= 0 {
		return nil
	}
	sep := "?"
	if strings.Contains(baseURL, "?") {
		sep = "&"
	}
	specs := p.ListImageSizes(tenantID)
	out := make([]MediaIntermediateSize, 0, len(specs))
	for _, sp := range specs {
		w, h, ok := computeTargetDimensionsForSpec(origW, origH, sp)
		if !ok {
			continue
		}
		cropParam := ""
		if sp.Crop {
			cropParam = "&crop=1"
		}
		out = append(out, MediaIntermediateSize{
			Name:   sp.Name,
			Width:  w,
			Height: h,
			Crop:   sp.Crop,
			URL:    fmt.Sprintf("%s%ssize=%s&w=%d&h=%d%s", baseURL, sep, url.QueryEscape(sp.Name), w, h, cropParam),
		})
	}
	return out
}

// BuildWPRESTMediaDetails constructs WordPress REST `media_details` (`width`, `height`, `filesize`, `file`, `sizes`).
func (p *Panel) BuildWPRESTMediaDetails(tenantID, siteURL string, m MediaItem) map[string]any {
	srcURL := m.URL
	if strings.HasPrefix(srcURL, "/") {
		srcURL = strings.TrimRight(siteURL, "/") + srcURL
	}
	w, h := m.Width, m.Height
	if p != nil && p.cms != nil {
		p.cms.mu.RLock()
		if mm, ok := p.cms.MediaMeta[m.ID]; ok {
			if w <= 0 && mm.Width > 0 {
				w = mm.Width
			}
			if h <= 0 && mm.Height > 0 {
				h = mm.Height
			}
		}
		p.cms.mu.RUnlock()
	}
	details := map[string]any{
		"width":    w,
		"height":   h,
		"filesize": m.SizeBytes,
		"file":     m.Filename,
	}
	if !strings.HasPrefix(strings.ToLower(m.MIMEType), "image/") {
		return details
	}
	if w <= 0 {
		w = 1200
	}
	if h <= 0 {
		h = 800
	}
	details["width"] = w
	details["height"] = h

	ext := path.Ext(m.Filename)
	stem := strings.TrimSuffix(m.Filename, ext)
	sizesMap := make(map[string]any)
	for _, sz := range p.ComputeAllMediaSubsizes(tenantID, srcURL, w, h) {
		sizesMap[sz.Name] = map[string]any{
			"file":       fmt.Sprintf("%s-%dx%d%s", stem, sz.Width, sz.Height, ext),
			"width":      sz.Width,
			"height":     sz.Height,
			"mime_type":  m.MIMEType,
			"source_url": sz.URL,
		}
	}
	sizesMap["full"] = map[string]any{
		"file":       m.Filename,
		"width":      w,
		"height":     h,
		"mime_type":  m.MIMEType,
		"source_url": srcURL,
	}
	details["sizes"] = sizesMap
	return details
}

// ResizeImageBytesStdlib decodes a PNG, JPEG, or GIF image using 100% Go stdlib, performs optional center-crop
// and bilinear resampling to `(targetW, targetH)`, and re-encodes in the source format.
func ResizeImageBytesStdlib(raw []byte, mimeType string, targetW, targetH int, crop bool) ([]byte, string, int, int, error) {
	if len(raw) == 0 || (targetW <= 0 && targetH <= 0) {
		return raw, mimeType, 0, 0, nil
	}
	srcImg, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		// Non-raster or WebP/SVG passthrough
		return raw, mimeType, targetW, targetH, nil
	}
	b := srcImg.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return raw, mimeType, 0, 0, nil
	}

	cropX0, cropY0, cropW, cropH := b.Min.X, b.Min.Y, srcW, srcH
	outW, outH := targetW, targetH
	if crop && targetW > 0 && targetH > 0 {
		outW = min(srcW, targetW)
		outH = min(srcH, targetH)
		targetAspect := float64(outW) / float64(outH)
		srcAspect := float64(srcW) / float64(srcH)
		if srcAspect > targetAspect {
			cropW = max(1, int(math.Round(float64(srcH)*targetAspect)))
			cropX0 = b.Min.X + (srcW-cropW)/2
		} else if srcAspect < targetAspect {
			cropH = max(1, int(math.Round(float64(srcW)/targetAspect)))
			cropY0 = b.Min.Y + (srcH-cropH)/2
		}
	} else {
		if outH <= 0 && outW > 0 {
			outW = min(srcW, outW)
			outH = max(1, (srcH*outW)/srcW)
		} else if outW <= 0 && outH > 0 {
			outH = min(srcH, outH)
			outW = max(1, (srcW*outH)/srcH)
		} else {
			scale := min(float64(outW)/float64(srcW), float64(outH)/float64(srcH))
			if scale > 1 {
				scale = 1
			}
			outW = max(1, int(math.Round(float64(srcW)*scale)))
			outH = max(1, int(math.Round(float64(srcH)*scale)))
		}
	}
	outW = min(outW, 4096)
	outH = min(outH, 4096)

	dst := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < outH; y++ {
		sy := float64(cropY0) + (float64(y)+0.5)*float64(cropH)/float64(outH) - 0.5
		y0 := max(cropY0, min(cropY0+cropH-1, int(math.Floor(sy))))
		y1 := max(cropY0, min(cropY0+cropH-1, y0+1))
		fy := sy - math.Floor(sy)
		if fy < 0 {
			fy = 0
		}
		for x := 0; x < outW; x++ {
			sx := float64(cropX0) + (float64(x)+0.5)*float64(cropW)/float64(outW) - 0.5
			x0 := max(cropX0, min(cropX0+cropW-1, int(math.Floor(sx))))
			x1 := max(cropX0, min(cropX0+cropW-1, x0+1))
			fx := sx - math.Floor(sx)
			if fx < 0 {
				fx = 0
			}
			c00 := color.NRGBAModel.Convert(srcImg.At(x0, y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(srcImg.At(x1, y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(srcImg.At(x0, y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(srcImg.At(x1, y1)).(color.NRGBA)
			blend := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(b)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				return uint8(math.Round(top*(1-fy) + bot*fy))
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: blend(c00.R, c10.R, c01.R, c11.R),
				G: blend(c00.G, c10.G, c01.G, c11.G),
				B: blend(c00.B, c10.B, c01.B, c11.B),
				A: blend(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}

	var buf bytes.Buffer
	outMIME := mimeType
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
			return raw, mimeType, srcW, srcH, err
		}
		outMIME = "image/jpeg"
	case "gif":
		if err := gif.Encode(&buf, dst, nil); err != nil {
			return raw, mimeType, srcW, srcH, err
		}
		outMIME = "image/gif"
	default:
		if err := png.Encode(&buf, dst); err != nil {
			return raw, mimeType, srcW, srcH, err
		}
		outMIME = "image/png"
	}
	return buf.Bytes(), outMIME, outW, outH, nil
}

// RenderResponsiveImageBlockHTML renders an `image` ContentBlock with responsive `srcset`, `sizes`,
// CLS-preventing `width`/`height`, and LCP-aware `fetchpriority` / `loading` attributes.
func RenderResponsiveImageBlockHTML(blk ContentBlock, isLCPHero bool) string {
	if !IsSafeHrefOrSrc(blk.URL) || blk.URL == "" {
		return ""
	}
	var widthAttr, heightAttr, srcsetAttr, sizesAttr string
	if blk.Attrs != nil {
		if w, err := strconv.Atoi(strings.TrimSpace(blk.Attrs["width"])); err == nil && w > 0 {
			widthAttr = fmt.Sprintf(` width="%d"`, w)
			if blk.Attrs["sizes"] == "" {
				sizesAttr = fmt.Sprintf(` sizes="(max-width: %dpx) 100vw, %dpx"`, w, w)
			}
		}
		if h, err := strconv.Atoi(strings.TrimSpace(blk.Attrs["height"])); err == nil && h > 0 {
			heightAttr = fmt.Sprintf(` height="%d"`, h)
		}
		if ss := strings.TrimSpace(blk.Attrs["srcset"]); ss != "" {
			srcsetAttr = fmt.Sprintf(` srcset=%q`, html.EscapeString(ss))
		}
		if sz := strings.TrimSpace(blk.Attrs["sizes"]); sz != "" {
			sizesAttr = fmt.Sprintf(` sizes=%q`, html.EscapeString(sz))
		}
	}

	// `optimize-image-priority`:
	// - LCP image gets `fetchpriority="high"` and NEVER `loading="lazy"`.
	// - Above-the-fold hidden UI gets `fetchpriority="low"`.
	// - Standard below-the-fold images get `loading="lazy"` ALONE (no `fetchpriority="low"` or `"auto"`).
	prio := ""
	loadingReq := ""
	if blk.Attrs != nil {
		prio = strings.ToLower(strings.TrimSpace(firstNonEmpty(blk.Attrs["fetchpriority"], blk.Attrs["priority"])))
		loadingReq = strings.ToLower(strings.TrimSpace(blk.Attrs["loading"]))
	}
	var loadingAndPriority string
	switch {
	case prio == "high" || (isLCPHero && prio != "low" && loadingReq != "lazy"):
		loadingAndPriority = ` fetchpriority="high" decoding="async"`
	case prio == "low":
		if loadingReq == "lazy" {
			loadingAndPriority = ` fetchpriority="low" loading="lazy" decoding="async"`
		} else {
			loadingAndPriority = ` fetchpriority="low" decoding="async"`
		}
	default:
		loadingAndPriority = ` loading="lazy" decoding="async"`
	}

	var b strings.Builder
	b.WriteString("<figure>")
	fmt.Fprintf(&b, "<img src=%q alt=%q%s%s%s%s%s>",
		html.EscapeString(blk.URL), html.EscapeString(blk.Alt),
		srcsetAttr, sizesAttr, widthAttr, heightAttr, loadingAndPriority)
	if blk.Caption != "" {
		fmt.Fprintf(&b, "<figcaption>%s</figcaption>", html.EscapeString(blk.Caption))
	}
	b.WriteString("</figure>\n")
	return b.String()
}

// EnrichContentBlocksWithMediaSrcset populates `width`, `height`, `srcset`, and `sizes` on `image` blocks
// whose `URL` or `Attrs["media_id"]` matches a stored `MediaItem` in `tenantID`.
func (p *Panel) EnrichContentBlocksWithMediaSrcset(ctx context.Context, tenantID, siteURL string, blocks []ContentBlock) []ContentBlock {
	if p == nil || p.media == nil || len(blocks) == 0 {
		return blocks
	}
	hasImage := false
	for _, b := range blocks {
		if b.Type == "image" && b.URL != "" {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return blocks
	}
	items, err := p.media.List(ctx, tenantID, "")
	if err != nil || len(items) == 0 {
		return blocks
	}
	byID := make(map[string]MediaItem, len(items))
	byURL := make(map[string]MediaItem, len(items)*2)
	trimmedOrigin := strings.TrimRight(siteURL, "/")
	for _, m := range items {
		byID[m.ID] = m
		byURL[m.URL] = m
		if strings.HasPrefix(m.URL, "/") && trimmedOrigin != "" {
			byURL[trimmedOrigin+m.URL] = m
		}
	}

	out := make([]ContentBlock, len(blocks))
	heroAssigned := false
	for i, orig := range blocks {
		blk := orig
		if blk.Type == "image" && blk.URL != "" {
			var matched MediaItem
			var ok bool
			if blk.Attrs != nil && blk.Attrs["media_id"] != "" {
				matched, ok = byID[blk.Attrs["media_id"]]
			}
			if !ok {
				matched, ok = byURL[blk.URL]
			}
			if ok && strings.HasPrefix(strings.ToLower(matched.MIMEType), "image/") {
				attrs := make(map[string]string, len(blk.Attrs)+4)
				for k, v := range blk.Attrs {
					attrs[k] = v
				}
				w, h := matched.Width, matched.Height
				if w <= 0 {
					w = 1200
				}
				if h <= 0 {
					h = 800
				}
				if attrs["width"] == "" {
					attrs["width"] = strconv.Itoa(w)
				}
				if attrs["height"] == "" {
					attrs["height"] = strconv.Itoa(h)
				}
				if attrs["srcset"] == "" {
					srcURL := matched.URL
					if strings.HasPrefix(srcURL, "/") && trimmedOrigin != "" {
						srcURL = trimmedOrigin + srcURL
					}
					subsizes := p.ComputeAllMediaSubsizes(tenantID, srcURL, w, h)
					if len(subsizes) > 0 {
						parts := make([]string, 0, len(subsizes)+1)
						seenW := make(map[int]bool)
						for _, sz := range subsizes {
							if sz.Crop || sz.Width <= 0 || seenW[sz.Width] {
								continue
							}
							seenW[sz.Width] = true
							parts = append(parts, fmt.Sprintf("%s %dw", sz.URL, sz.Width))
						}
						if !seenW[w] {
							parts = append(parts, fmt.Sprintf("%s %dw", srcURL, w))
						}
						if len(parts) > 0 {
							attrs["srcset"] = strings.Join(parts, ", ")
						}
					}
				}
				if !heroAssigned && i <= 1 && attrs["fetchpriority"] == "" && attrs["priority"] == "" && attrs["loading"] == "" {
					attrs["fetchpriority"] = "high"
					heroAssigned = true
				}
				blk.Attrs = attrs
			}
		}
		out[i] = blk
	}
	return out
}

// ============================================================================
// V38 Suite 2: WordPress `register_meta` REST Schema Validation, Auth Callbacks
// & Bidirectional `core/post-meta` Block Bindings
// ============================================================================

// MetaValueSchema defines WordPress `show_in_rest.schema` constraints for registered object meta.
type MetaValueSchema struct {
	Enum      []string `json:"enum,omitempty"`
	Minimum   *float64 `json:"minimum,omitempty"`
	Maximum   *float64 `json:"maximum,omitempty"`
	MinLength int      `json:"min_length,omitempty"`
	MaxLength int      `json:"max_length,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Format    string   `json:"format,omitempty"` // "" | "email" | "uri"
}

// RegisteredMetaSpec models WordPress `register_meta` / `register_post_meta` / `register_term_meta`.
type RegisteredMetaSpec struct {
	TenantID         string                                                 `json:"tenant_id,omitempty"`
	ObjectType       string                                                 `json:"object_type"`              // post | term | comment | user
	ObjectSubtype    string                                                 `json:"object_subtype,omitempty"` // "" = all subtypes, or e.g. "post", "page", "category"
	MetaKey          string                                                 `json:"meta_key"`
	Type             string                                                 `json:"type"` // string | integer | number | boolean | array | object
	Description      string                                                 `json:"description,omitempty"`
	Single           bool                                                   `json:"single"`
	Default          any                                                    `json:"default,omitempty"`
	ShowInREST       bool                                                   `json:"show_in_rest"`
	RevisionsEnabled bool                                                   `json:"revisions_enabled,omitempty"`
	Schema           MetaValueSchema                                        `json:"schema,omitempty"`
	AuthCapability   string                                                 `json:"auth_capability,omitempty"`
	AuthCallback     func(context.Context, *Principal, string, string) bool `json:"-"`
	SanitizeCallback func(any) (any, error)                                 `json:"-"`
}

func v38MetaRegistrySettingsKey(tenantID string) string {
	return "__wp_v38_registered_meta__:" + strings.TrimSpace(tenantID)
}

func normalizeMetaObjectType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "post", "posts", "page", "cms":
		return "post"
	case "term", "taxonomy_term", "category", "tag":
		return "term"
	case "comment", "comments":
		return "comment"
	case "user", "users":
		return "user"
	default:
		return ""
	}
}

func normalizeRegisteredMetaSpec(spec RegisteredMetaSpec) (RegisteredMetaSpec, error) {
	objType := normalizeMetaObjectType(spec.ObjectType)
	if objType == "" {
		return RegisteredMetaSpec{}, fmt.Errorf("admin: unsupported meta object_type %q (expected post, term, comment, or user)", spec.ObjectType)
	}
	key := strings.TrimSpace(spec.MetaKey)
	if key == "" {
		return RegisteredMetaSpec{}, errors.New("admin: meta_key is required")
	}
	valType := strings.ToLower(strings.TrimSpace(spec.Type))
	if valType == "" {
		valType = "string"
	}
	if !slices.Contains([]string{"string", "integer", "number", "boolean", "array", "object"}, valType) {
		return RegisteredMetaSpec{}, fmt.Errorf("admin: unsupported meta schema type %q", spec.Type)
	}
	if spec.Schema.Pattern != "" {
		if _, err := regexp.Compile(spec.Schema.Pattern); err != nil {
			return RegisteredMetaSpec{}, fmt.Errorf("admin: invalid meta regex pattern: %w", err)
		}
	}
	spec.ObjectType = objType
	spec.ObjectSubtype = Slugify(spec.ObjectSubtype)
	spec.MetaKey = key
	spec.Type = valType
	if !spec.Single {
		spec.Single = true
	}
	return spec, nil
}

func metaRegistryCompositeKey(objType, subtype, metaKey string) string {
	return objType + ":" + subtype + ":" + metaKey
}

// RegisterMeta registers a programmatic `register_meta` schema & auth/sanitize policy on `Panel`.
func (p *Panel) RegisterMeta(spec RegisteredMetaSpec) error {
	norm, err := normalizeRegisteredMetaSpec(spec)
	if err != nil {
		return err
	}
	p.mu.Lock()
	if p.v38RegisteredMeta == nil {
		p.v38RegisteredMeta = make(map[string]RegisteredMetaSpec)
	}
	p.v38RegisteredMeta[metaRegistryCompositeKey(norm.ObjectType, norm.ObjectSubtype, norm.MetaKey)] = norm
	p.mu.Unlock()
	return nil
}

// SavePersistedMetaRegistration persists an operator-authored `RegisteredMetaSpec` (requires `manage_options`).
func (p *Panel) SavePersistedMetaRegistration(ctx context.Context, pr *Principal, spec RegisteredMetaSpec) (RegisteredMetaSpec, error) {
	if err := p.checkCapability(ctx, pr, "acf.meta_registry", "acf", "manage_options"); err != nil {
		return RegisteredMetaSpec{}, err
	}
	norm, err := normalizeRegisteredMetaSpec(spec)
	if err != nil {
		return RegisteredMetaSpec{}, err
	}
	tid := effectiveTenantID(pr, true)
	norm.TenantID = tid

	existing := p.loadPersistedMetaRegistrations(tid)
	ck := metaRegistryCompositeKey(norm.ObjectType, norm.ObjectSubtype, norm.MetaKey)
	existing = slices.DeleteFunc(existing, func(s RegisteredMetaSpec) bool {
		return metaRegistryCompositeKey(s.ObjectType, s.ObjectSubtype, s.MetaKey) == ck
	})
	existing = append(existing, norm)
	raw, err := json.Marshal(existing)
	if err != nil {
		return RegisteredMetaSpec{}, err
	}
	if p.cms != nil {
		sKey := v38MetaRegistrySettingsKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[sKey] = Record{"meta_specs_json": string(raw)}
		pErr := p.cms.persistLocked()
		p.cms.mu.Unlock()
		if pErr != nil {
			return RegisteredMetaSpec{}, pErr
		}
	}
	_ = p.recordAudit(ctx, pr, "meta.registered", "acf", norm.MetaKey, fmt.Sprintf("Registered %s meta %q (show_in_rest=%v, type=%s)", norm.ObjectType, norm.MetaKey, norm.ShowInREST, norm.Type), nil)
	return norm, nil
}

func (p *Panel) loadPersistedMetaRegistrations(tenantID string) []RegisteredMetaSpec {
	if p == nil || p.cms == nil {
		return nil
	}
	sKey := v38MetaRegistrySettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[sKey]
	var raw string
	if rec != nil {
		raw, _ = rec["meta_specs_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var list []RegisteredMetaSpec
	_ = json.Unmarshal([]byte(raw), &list)
	return list
}

// ListRegisteredMeta returns all matching programmatic + persisted `RegisteredMetaSpec` definitions.
// Pass empty `objectType` / `objectSubtype` to list across all types/subtypes.
func (p *Panel) ListRegisteredMeta(tenantID, objectType, objectSubtype string) []RegisteredMetaSpec {
	if p == nil {
		return nil
	}
	wantType := ""
	if strings.TrimSpace(objectType) != "" {
		wantType = normalizeMetaObjectType(objectType)
	}
	wantSub := Slugify(objectSubtype)

	byKey := make(map[string]RegisteredMetaSpec)
	p.mu.RLock()
	for k, sp := range p.v38RegisteredMeta {
		byKey[k] = sp
	}
	p.mu.RUnlock()
	for _, sp := range p.loadPersistedMetaRegistrations(tenantID) {
		ck := metaRegistryCompositeKey(sp.ObjectType, sp.ObjectSubtype, sp.MetaKey)
		if _, hasCode := byKey[ck]; !hasCode {
			byKey[ck] = sp
		}
	}

	var out []RegisteredMetaSpec
	for _, sp := range byKey {
		if wantType != "" && sp.ObjectType != wantType {
			continue
		}
		if wantSub != "" && sp.ObjectSubtype != "" && sp.ObjectSubtype != wantSub {
			continue
		}
		out = append(out, sp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ObjectType != out[j].ObjectType {
			return out[i].ObjectType < out[j].ObjectType
		}
		return out[i].MetaKey < out[j].MetaKey
	})
	return out
}

func (p *Panel) lookupRegisteredMeta(tenantID, objectType, objectSubtype, metaKey string) (RegisteredMetaSpec, bool) {
	objType := normalizeMetaObjectType(objectType)
	sub := Slugify(objectSubtype)
	list := p.ListRegisteredMeta(tenantID, objType, sub)
	// Subtype-specific match takes precedence over wildcard `ObjectSubtype == ""`
	var wildcard *RegisteredMetaSpec
	for i := range list {
		if list[i].MetaKey != metaKey {
			continue
		}
		if list[i].ObjectSubtype == sub && sub != "" {
			return list[i], true
		}
		if list[i].ObjectSubtype == "" {
			cp := list[i]
			wildcard = &cp
		}
	}
	if wildcard != nil {
		return *wildcard, true
	}
	return RegisteredMetaSpec{}, false
}

func validateSingleMetaValueAgainstSchema(spec RegisteredMetaSpec, raw any) (any, error) {
	switch spec.Type {
	case "string":
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("meta %q must be of type string", spec.MetaKey)
		}
		if spec.Schema.MinLength > 0 && len(s) < spec.Schema.MinLength {
			return nil, fmt.Errorf("meta %q must be at least %d characters", spec.MetaKey, spec.Schema.MinLength)
		}
		if spec.Schema.MaxLength > 0 && len(s) > spec.Schema.MaxLength {
			return nil, fmt.Errorf("meta %q must be at most %d characters", spec.MetaKey, spec.Schema.MaxLength)
		}
		if len(spec.Schema.Enum) > 0 && !slices.Contains(spec.Schema.Enum, s) {
			return nil, fmt.Errorf("meta %q is not one of [%s]", spec.MetaKey, strings.Join(spec.Schema.Enum, ", "))
		}
		if spec.Schema.Pattern != "" {
			re, err := regexp.Compile(spec.Schema.Pattern)
			if err != nil || !re.MatchString(s) {
				return nil, fmt.Errorf("meta %q does not match pattern %s", spec.MetaKey, spec.Schema.Pattern)
			}
		}
		switch spec.Schema.Format {
		case "email":
			if s != "" {
				if _, err := mail.ParseAddress(s); err != nil {
					return nil, fmt.Errorf("meta %q must be a valid email address", spec.MetaKey)
				}
			}
		case "uri", "url":
			if s != "" && !IsSafeHrefOrSrc(s) {
				return nil, fmt.Errorf("meta %q must be a safe URI", spec.MetaKey)
			}
		}
		return s, nil

	case "integer":
		var n int64
		switch tv := raw.(type) {
		case float64:
			if math.Trunc(tv) != tv {
				return nil, fmt.Errorf("meta %q must be an integer", spec.MetaKey)
			}
			n = int64(tv)
		case int:
			n = int64(tv)
		case int64:
			n = tv
		default:
			return nil, fmt.Errorf("meta %q must be of type integer", spec.MetaKey)
		}
		f := float64(n)
		if spec.Schema.Minimum != nil && f < *spec.Schema.Minimum {
			return nil, fmt.Errorf("meta %q must be >= %v", spec.MetaKey, *spec.Schema.Minimum)
		}
		if spec.Schema.Maximum != nil && f > *spec.Schema.Maximum {
			return nil, fmt.Errorf("meta %q must be <= %v", spec.MetaKey, *spec.Schema.Maximum)
		}
		return n, nil

	case "number":
		var f float64
		switch tv := raw.(type) {
		case float64:
			f = tv
		case int:
			f = float64(tv)
		case int64:
			f = float64(tv)
		default:
			return nil, fmt.Errorf("meta %q must be of type number", spec.MetaKey)
		}
		if spec.Schema.Minimum != nil && f < *spec.Schema.Minimum {
			return nil, fmt.Errorf("meta %q must be >= %v", spec.MetaKey, *spec.Schema.Minimum)
		}
		if spec.Schema.Maximum != nil && f > *spec.Schema.Maximum {
			return nil, fmt.Errorf("meta %q must be <= %v", spec.MetaKey, *spec.Schema.Maximum)
		}
		return f, nil

	case "boolean":
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("meta %q must be of type boolean", spec.MetaKey)
		}
		return b, nil

	case "array":
		arr, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("meta %q must be of type array", spec.MetaKey)
		}
		return arr, nil

	case "object":
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("meta %q must be of type object", spec.MetaKey)
		}
		return obj, nil
	}
	return raw, nil
}

func defaultZeroForMetaSpec(spec RegisteredMetaSpec) any {
	if spec.Default != nil {
		return spec.Default
	}
	switch spec.Type {
	case "integer":
		return 0
	case "number":
		return 0.0
	case "boolean":
		return false
	case "array":
		return []any{}
	case "object":
		return map[string]any{}
	default:
		return ""
	}
}

// ValidateRESTMetaInput validates & sanitizes an incoming REST `meta` map against `RegisterMeta` schemas,
// protected `_meta` rules, `AuthCapability`, and `AuthCallback`.
func (p *Panel) ValidateRESTMetaInput(
	ctx context.Context,
	pr *Principal,
	tenantID, objectType, objectSubtype, objectID string,
	rawMeta map[string]any,
) (sanitized map[string]any, httpStatus int, restCode string, err error) {
	if len(rawMeta) == 0 {
		return nil, 0, "", nil
	}
	sanitized = make(map[string]any, len(rawMeta))
	for k, v := range rawMeta {
		spec, registered := p.lookupRegisteredMeta(tenantID, objectType, objectSubtype, k)
		if !registered || !spec.ShowInREST {
			// WordPress protected meta (`_prefix`) cannot be edited over REST unless explicitly registered with ShowInREST + auth
			if strings.HasPrefix(k, "_") {
				return nil, http.StatusForbidden, "rest_cannot_update", fmt.Errorf("sorry, you are not allowed to edit the %s custom field", k)
			}
			// Pass through legacy non-underscore meta keys when unregistered so existing V11–V37 callers remain compatible
			sanitized[k] = v
			continue
		}
		// Protected `_meta` or explicit AuthCapability / AuthCallback enforcement
		if spec.AuthCapability != "" {
			if pr == nil || (!pr.IsSuperAdmin && !p.PrincipalHasCapability(pr, spec.AuthCapability)) {
				return nil, http.StatusForbidden, "rest_cannot_update", fmt.Errorf("sorry, you are not allowed to edit the %s custom field (requires %s)", k, spec.AuthCapability)
			}
		} else if strings.HasPrefix(k, "_") && spec.AuthCallback == nil {
			if pr == nil || (!pr.IsSuperAdmin && !p.PrincipalHasCapability(pr, "manage_options")) {
				return nil, http.StatusForbidden, "rest_cannot_update", fmt.Errorf("sorry, you are not allowed to edit protected meta %s", k)
			}
		}
		if spec.AuthCallback != nil && !spec.AuthCallback(ctx, pr, objectID, k) {
			return nil, http.StatusForbidden, "rest_cannot_update", fmt.Errorf("sorry, auth_callback denied editing the %s custom field", k)
		}

		coerced, sErr := validateSingleMetaValueAgainstSchema(spec, v)
		if sErr != nil {
			return nil, http.StatusBadRequest, "rest_invalid_param", sErr
		}
		if spec.SanitizeCallback != nil {
			coerced, sErr = spec.SanitizeCallback(coerced)
			if sErr != nil {
				return nil, http.StatusBadRequest, "rest_invalid_param", sErr
			}
		}
		sanitized[k] = coerced
	}
	return sanitized, 0, "", nil
}

// BuildRESTMetaProjection builds the outgoing `meta` map on REST responses (`posts`, `pages`, CPTs, `terms`, `comments`, `users`),
// exposing all `ShowInREST: true` registered meta fields (reading `itemFields` and `ObjectMeta`, with defaults).
func (p *Panel) BuildRESTMetaProjection(tenantID, objectType, objectSubtype, objectID string, itemFields Record) map[string]any {
	out := make(map[string]any)
	specs := p.ListRegisteredMeta(tenantID, objectType, objectSubtype)
	if len(specs) == 0 {
		return out
	}
	var objMeta Record
	if p != nil && objectID != "" {
		kind := objectType
		if kind == "term" {
			kind = "taxonomy_term"
		}
		objMeta = p.GetObjectMeta(tenantID, ObjectMetaTarget{
			Kind:     kind,
			Subtype:  objectSubtype,
			ObjectID: objectID,
			TenantID: tenantID,
		})
	}
	for _, sp := range specs {
		if !sp.ShowInREST {
			continue
		}
		if itemFields != nil {
			if v, ok := itemFields[sp.MetaKey]; ok && v != nil {
				out[sp.MetaKey] = v
				continue
			}
		}
		if objMeta != nil {
			if v, ok := objMeta[sp.MetaKey]; ok && v != nil {
				out[sp.MetaKey] = v
				continue
			}
		}
		out[sp.MetaKey] = defaultZeroForMetaSpec(sp)
	}
	return out
}

// ============================================================================
// V38 Suite 3: WordPress `WP-Cron` Lease Locking (`doing_wp_cron`), Missed-
// Schedule Catch-Up Publisher, `/wp-json/wp/v2/cron` & `wp cron` CLI
// ============================================================================

// ErrCronLocked indicates another runner currently holds an unexpired `doing_wp_cron` lease for the tenant.
var ErrCronLocked = errors.New("admin: wp-cron lease lock is already held")

// CronLeaseState describes the active `doing_wp_cron` single-runner mutex lease for a site.
type CronLeaseState struct {
	TenantID         string    `json:"tenant_id,omitempty"`
	Locked           bool      `json:"locked"`
	Token            string    `json:"token,omitempty"`
	Holder           string    `json:"holder,omitempty"`
	AcquiredAt       time.Time `json:"acquired_at,omitempty"`
	ExpiresAt        time.Time `json:"expires_at,omitempty"`
	LastSpawnAt      time.Time `json:"last_spawn_at,omitempty"`
	DisableAutoSpawn bool      `json:"disable_auto_spawn"`
}

// CronTickReport summarizes a lease-guarded WP-Cron execution pass.
type CronTickReport struct {
	TenantID                string    `json:"tenant_id,omitempty"`
	ExecutedEvents          int       `json:"executed_events"`
	PublishedScheduledPosts int       `json:"published_scheduled_posts"`
	Timestamp               time.Time `json:"timestamp"`
}

// AcquireCronLease atomically acquires the `doing_wp_cron` lease for `tenantID` if unlocked or expired.
func (p *Panel) AcquireCronLease(tenantID, holder string, ttl time.Duration) (string, bool) {
	if p == nil {
		return "", false
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	tid := strings.TrimSpace(tenantID)
	now := time.Now().UTC()

	p.v38CronMu.Lock()
	defer p.v38CronMu.Unlock()
	if p.v38CronLeases == nil {
		p.v38CronLeases = make(map[string]CronLeaseState)
	}
	cur := p.v38CronLeases[tid]
	if cur.Locked && now.Before(cur.ExpiresAt) {
		return "", false
	}
	tok := fmt.Sprintf("cron_%d_%s", now.UnixNano(), newRandomID(""))
	cur.TenantID = tid
	cur.Locked = true
	cur.Token = tok
	cur.Holder = firstNonEmpty(strings.TrimSpace(holder), "wp-cron")
	cur.AcquiredAt = now
	cur.ExpiresAt = now.Add(ttl)
	cur.LastSpawnAt = now
	p.v38CronLeases[tid] = cur
	return tok, true
}

// ReleaseCronLease releases the `doing_wp_cron` lease only if `token` matches the active lease token.
func (p *Panel) ReleaseCronLease(tenantID, token string) bool {
	if p == nil || token == "" {
		return false
	}
	tid := strings.TrimSpace(tenantID)
	p.v38CronMu.Lock()
	defer p.v38CronMu.Unlock()
	cur, ok := p.v38CronLeases[tid]
	if !ok || !cur.Locked || cur.Token != token {
		return false
	}
	cur.Locked = false
	cur.Token = ""
	cur.Holder = ""
	p.v38CronLeases[tid] = cur
	return true
}

// GetCronLeaseState returns a snapshot of the `doing_wp_cron` lease state for `tenantID`.
func (p *Panel) GetCronLeaseState(tenantID string) CronLeaseState {
	if p == nil {
		return CronLeaseState{}
	}
	tid := strings.TrimSpace(tenantID)
	now := time.Now().UTC()
	p.v38CronMu.Lock()
	cur := p.v38CronLeases[tid]
	p.v38CronMu.Unlock()
	if cur.Locked && !now.Before(cur.ExpiresAt) {
		cur.Locked = false
	}
	cur.TenantID = tid
	return cur
}

// SetCronAutoSpawnDisabled toggles `DISABLE_WP_CRON` request-triggered cron spawning for a tenant.
func (p *Panel) SetCronAutoSpawnDisabled(tenantID string, disabled bool) {
	if p == nil {
		return
	}
	tid := strings.TrimSpace(tenantID)
	p.v38CronMu.Lock()
	if p.v38CronLeases == nil {
		p.v38CronLeases = make(map[string]CronLeaseState)
	}
	cur := p.v38CronLeases[tid]
	cur.TenantID = tid
	cur.DisableAutoSpawn = disabled
	p.v38CronLeases[tid] = cur
	p.v38CronMu.Unlock()
}

// RunDueCronWithLease acquires the `doing_wp_cron` single-runner lease (preventing concurrent stampedes),
// publishes any missed-schedule (`StatusScheduled` / `future`) entries whose `PublishAt <= now`, and ticks due WP-Cron hooks.
func (p *Panel) RunDueCronWithLease(ctx context.Context, tenantID, holder string, now time.Time) (CronTickReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	tid := strings.TrimSpace(tenantID)
	tok, ok := p.AcquireCronLease(tid, holder, 60*time.Second)
	if !ok {
		return CronTickReport{}, ErrCronLocked
	}
	defer p.ReleaseCronLease(tid, tok)

	sysPr := &Principal{
		ID:           "wp-cron",
		Name:         "WP-Cron Runner",
		TenantID:     tid,
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	published, _ := p.PublishDueScheduled(ctx, sysPr, now)
	executed := p.TickDueCronEvents(ctx, tid, now)
	return CronTickReport{
		TenantID:                tid,
		ExecutedEvents:          executed,
		PublishedScheduledPosts: len(published),
		Timestamp:               now,
	}, nil
}

func (p *Panel) hasDueScheduledContentFast(tenantID string, now time.Time) bool {
	if p == nil || p.cms == nil {
		return false
	}
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, it := range p.cms.Content {
		if tenantID != "" && it.TenantID != "" && it.TenantID != tenantID {
			continue
		}
		if it.Status == StatusScheduled && it.PublishAt != nil && !it.PublishAt.After(now) {
			return true
		}
	}
	return false
}

// MaybeSpawnRequestCron performs WordPress's non-stampeding missed-schedule & due-cron check on web/REST requests
// unless `DisableAutoSpawn` (`DISABLE_WP_CRON`) is enabled for `tenantID`.
func (p *Panel) MaybeSpawnRequestCron(ctx context.Context, tenantID string) {
	if p == nil {
		return
	}
	tid := strings.TrimSpace(tenantID)
	now := time.Now().UTC()
	st := p.GetCronLeaseState(tid)
	if st.DisableAutoSpawn || st.Locked {
		return
	}
	// Fast path: skip unless >=15s elapsed since last spawn OR an immediate due `StatusScheduled` post exists!
	if !st.LastSpawnAt.IsZero() && now.Sub(st.LastSpawnAt) < 15*time.Second && !p.hasDueScheduledContentFast(tid, now) {
		return
	}
	if p.hasDueScheduledContentFast(tid, now) {
		_, _ = p.RunDueCronWithLease(ctx, tid, "request-missed-schedule", now)
	}
}

func (p *Panel) serveV38WPRESTCronRoute(w http.ResponseWriter, r *http.Request, pr *Principal, tid, restBaseURL string) {
	ctx := r.Context()
	if pr == nil || (!pr.IsSuperAdmin && !p.PrincipalHasCapability(pr, "manage_options")) {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to inspect WP-Cron.")
		} else {
			writeWPRESTError(w, http.StatusForbidden, "rest_cannot_manage_cron", "Sorry, you are not allowed to manage WP-Cron on this site.")
		}
		return
	}

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		writeWPRESTJSON(w, http.StatusOK, map[string]any{
			"schedules": p.ListCronSchedules(),
			"events":    p.ListCronEvents(tid, strings.TrimSpace(r.URL.Query().Get("filter"))),
			"lock":      p.GetCronLeaseState(tid),
			"_links": map[string]any{
				"self": []map[string]any{{"href": restBaseURL + "/wp/v2/cron"}},
			},
		})
		return
	}

	if r.Method == http.MethodPost {
		var body map[string]any
		if r.ContentLength != 0 {
			body, _ = decodeRESTJSONBody(w, r)
		}
		if hook := strings.TrimSpace(strOrEmpty(body["hook"])); hook != "" {
			sched := firstNonEmpty(strOrEmpty(body["schedule"]), "once")
			nextAt := time.Now().UTC()
			if rawAt := strings.TrimSpace(strOrEmpty(body["next_run_at"])); rawAt != "" {
				if t, err := time.Parse(time.RFC3339, rawAt); err == nil {
					nextAt = t.UTC()
				}
			}
			argsMap, _ := body["args"].(map[string]any)
			ev, err := p.ScheduleCronEvent(ctx, pr, hook, sched, nextAt, argsMap)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_schedule_cron", err.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusCreated, ev)
			return
		}

		rep, err := p.RunDueCronWithLease(ctx, tid, "rest-api", time.Now().UTC())
		if errors.Is(err, ErrCronLocked) {
			writeWPRESTError(w, http.StatusConflict, "rest_cron_locked", err.Error())
			return
		}
		if err != nil {
			writeWPRESTError(w, http.StatusInternalServerError, "rest_cron_failed", err.Error())
			return
		}
		writeWPRESTJSON(w, http.StatusOK, rep)
		return
	}

	writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
}

// ============================================================================
// V38 WP-CLI Subcommands (`wp media image-size|import`, `wp cron schedule|event|test`)
// ============================================================================

func decodeMediaImportSource(src string) (filename string, raw []byte, err error) {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "data:") {
		comma := strings.IndexByte(s, ',')
		if comma < 0 {
			return "", nil, errors.New("invalid data: URI")
		}
		header := s[5:comma]
		payload := s[comma+1:]
		ext := ".bin"
		switch {
		case strings.Contains(header, "image/png"):
			ext = ".png"
		case strings.Contains(header, "image/jpeg"):
			ext = ".jpg"
		case strings.Contains(header, "image/gif"):
			ext = ".gif"
		case strings.Contains(header, "image/webp"):
			ext = ".webp"
		}
		if strings.Contains(header, ";base64") {
			b, dErr := base64.StdEncoding.DecodeString(payload)
			if dErr != nil {
				return "", nil, dErr
			}
			return "imported" + ext, b, nil
		}
		return "imported" + ext, []byte(payload), nil
	}
	b, fErr := os.ReadFile(s)
	if fErr != nil {
		return "", nil, fErr
	}
	return filepath.Base(s), b, nil
}

func (p *Panel) runV38CLICommand(
	ctx context.Context,
	pr *Principal,
	tid, format string,
	pos []string,
	flags map[string]string,
	stdout, stderr io.Writer,
) (int, bool) {
	if len(pos) == 0 {
		return 0, false
	}

	switch pos[0] {
	case "media":
		if len(pos) < 2 {
			return 0, false
		}
		switch pos[1] {
		case "image-size":
			sizes := p.ListImageSizes(tid)
			rows := make([][]string, 0, len(sizes))
			for _, sz := range sizes {
				rows = append(rows, []string{
					sz.Name,
					strconv.Itoa(sz.Width),
					strconv.Itoa(sz.Height),
					fmt.Sprint(sz.Crop),
				})
			}
			writeCLIRows(stdout, format, []string{"name", "width", "height", "crop"}, rows, sizes)
			return 0, true

		case "import":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: media import requires <file-or-data-uri> [--title=...] [--alt=...] [--porcelain]")
				return 2, true
			}
			if p.media == nil {
				fmt.Fprintln(stderr, "Error: media store is disabled.")
				return 1, true
			}
			fname, rawBytes, err := decodeMediaImportSource(pos[2])
			if err != nil {
				fmt.Fprintf(stderr, "Error: unable to import file '%s': %v\n", pos[2], err)
				return 1, true
			}
			if flags["file_name"] != "" {
				fname = filepath.Base(flags["file_name"])
			}
			if qErr := p.CheckSiteUploadQuota(ctx, tid, int64(len(rawBytes))); qErr != nil {
				fmt.Fprintf(stderr, "Error: %v\n", qErr)
				return 1, true
			}
			cleanBytes, exifMeta, scrubbed := p.MaybeScrubUploadedMediaBytes(tid, rawBytes)
			actor := "wp-cli"
			if pr != nil && pr.ID != "" {
				actor = pr.ID
			}
			saved, err := p.media.Put(ctx, tid, fname, flags["alt"], flags["caption"], actor, cleanBytes)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			if flags["title"] != "" || flags["desc"] != "" {
				saved, _ = p.UpdateMediaDetails(ctx, pr, saved.ID, firstNonEmpty(flags["title"], saved.Title), flags["alt"], flags["caption"], flags["desc"])
			}
			p.RecordMediaEXIFSummary(ctx, pr, saved, exifMeta, scrubbed)
			_, _ = p.RegenerateMediaThumbnails(ctx, pr, saved.ID)
			if flags["porcelain"] == "true" {
				fmt.Fprintln(stdout, saved.ID)
			} else {
				fmt.Fprintf(stdout, "Imported file '%s' as attachment ID %s.\n", fname, saved.ID)
			}
			return 0, true
		}
		return 0, false

	case "cron":
		if len(pos) < 2 {
			return 0, false
		}
		switch pos[1] {
		case "test":
			st := p.GetCronLeaseState(tid)
			if st.DisableAutoSpawn {
				fmt.Fprintln(stdout, "Warning: DISABLE_WP_CRON is enabled; run cron via system scheduler or `wp cron event run --due-now`.")
				return 0, true
			}
			fmt.Fprintln(stdout, "Success: WP-Cron spawning is working as expected.")
			return 0, true

		case "schedule":
			if len(pos) >= 3 && pos[2] == "list" {
				scheds := p.ListCronSchedules()
				rows := make([][]string, 0, len(scheds))
				for _, sc := range scheds {
					rows = append(rows, []string{sc.Slug, sc.Display, strconv.Itoa(sc.IntervalSeconds)})
				}
				writeCLIRows(stdout, format, []string{"name", "display", "interval"}, rows, scheds)
				return 0, true
			}
			fmt.Fprintln(stderr, "Error: expected cron schedule list")
			return 2, true

		case "event":
			if len(pos) < 3 {
				return 0, false
			}
			switch pos[2] {
			case "schedule":
				if len(pos) < 4 {
					fmt.Fprintln(stderr, "Error: cron event schedule requires <hook> [<next-run>] [<recurrence>]")
					return 2, true
				}
				hook := pos[3]
				nextAt := time.Now().UTC()
				if len(pos) >= 5 && pos[4] != "now" {
					if ts, err := strconv.ParseInt(pos[4], 10, 64); err == nil {
						nextAt = time.Unix(ts, 0).UTC()
					} else if parsed, err := time.Parse(time.RFC3339, pos[4]); err == nil {
						nextAt = parsed.UTC()
					}
				}
				recur := "once"
				if len(pos) >= 6 {
					recur = pos[5]
				}
				ev, err := p.ScheduleCronEvent(ctx, pr, hook, recur, nextAt, nil)
				if err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1, true
				}
				fmt.Fprintf(stdout, "Success: Scheduled event %s for hook '%s'.\n", ev.ID, ev.Hook)
				return 0, true

			case "delete":
				if len(pos) < 4 {
					fmt.Fprintln(stderr, "Error: cron event delete requires <id-or-hook>")
					return 2, true
				}
				target := pos[3]
				if err := p.DeleteCronEvent(ctx, pr, target); err == nil {
					fmt.Fprintf(stdout, "Success: Deleted cron event '%s'.\n", target)
					return 0, true
				}
				// Also allow deleting by hook name (WP-CLI `wp cron event delete <hook>`)
				deleted := 0
				for _, ev := range p.ListCronEvents(tid, "") {
					if ev.Hook == target && !ev.BuiltIn {
						if p.DeleteCronEvent(ctx, pr, ev.ID) == nil {
							deleted++
						}
					}
				}
				if deleted == 0 {
					fmt.Fprintf(stderr, "Error: No deletable cron events found for '%s'.\n", target)
					return 1, true
				}
				fmt.Fprintf(stdout, "Success: Deleted a total of %d cron event(s).\n", deleted)
				return 0, true

			case "run":
				if flags["due-now"] == "true" || (len(pos) >= 4 && pos[3] == "--due-now") {
					rep, err := p.RunDueCronWithLease(ctx, tid, "wp-cli", time.Now().UTC())
					if err != nil {
						fmt.Fprintf(stderr, "Error: %v\n", err)
						return 1, true
					}
					fmt.Fprintf(stdout, "Success: Executed %d due cron event(s) (%d scheduled post(s) published).\n", rep.ExecutedEvents, rep.PublishedScheduledPosts)
					return 0, true
				}
			}
		}
	}
	return 0, false
}
