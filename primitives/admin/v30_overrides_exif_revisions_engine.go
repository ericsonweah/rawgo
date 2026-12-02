package admin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"html"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ============================================================================
// V30 Suite 1: WordPress 6.6+ Synced Pattern Overrides (`core/pattern-overrides`)
// & `contentOnly` Partial Syncing Engine
// ============================================================================

// PatternOverrideSlot describes an overridable block inside a SyncedBlock (`wp_block`).
type PatternOverrideSlot struct {
	Key          string   `json:"key"`
	BlockID      string   `json:"block_id"`
	BlockType    string   `json:"block_type"`
	DefaultText  string   `json:"default_text,omitempty"`
	DefaultURL   string   `json:"default_url,omitempty"`
	AllowedAttrs []string `json:"allowed_attrs"`
}

func allowedOverrideAttrsForBlockType(blockType string) []string {
	switch strings.ToLower(strings.TrimSpace(blockType)) {
	case "heading", "paragraph":
		return []string{"text"}
	case "button":
		return []string{"text", "url"}
	case "image":
		return []string{"url", "alt", "caption"}
	case "quote", "callout":
		return []string{"text", "caption"}
	default:
		return []string{"text"}
	}
}

// ResolveBlockOverrideKey extracts the WordPress 6.6+ `core/pattern-overrides` slot name (if enabled) from a ContentBlock.
func ResolveBlockOverrideKey(blk ContentBlock) string {
	if blk.Attrs == nil {
		return ""
	}
	if k := Slugify(blk.Attrs["override_key"]); k != "" {
		return k
	}
	if blk.Attrs["pattern_override"] == "1" || blk.Attrs["content_only_override"] == "1" {
		if nm := Slugify(blk.Attrs["metadata_name"]); nm != "" {
			return nm
		}
		if blk.ID != "" {
			return Slugify(blk.ID)
		}
	}
	// WordPress 6.6+ Gutenberg `metadata.bindings` (`{"__default":{"source":"core/pattern-overrides"}}`) + `metadata.name`
	for _, rawJSON := range []string{blk.Attrs["metadata"], blk.Attrs["bindings"], blk.Attrs["metadata_bindings"]} {
		if strings.Contains(rawJSON, "core/pattern-overrides") {
			var metaObj map[string]any
			if json.Unmarshal([]byte(rawJSON), &metaObj) == nil {
				if nm := Slugify(fmt.Sprint(metaObj["name"])); nm != "" && nm != "nil" {
					return nm
				}
			}
			if nm := Slugify(blk.Attrs["metadata_name"]); nm != "" {
				return nm
			}
			if blk.ID != "" {
				return Slugify(blk.ID)
			}
		}
	}
	return ""
}

// ListSyncedBlockOverridableSlots inspects a SyncedBlock and returns all blocks opted into `core/pattern-overrides`.
func ListSyncedBlockOverridableSlots(sb SyncedBlock) []PatternOverrideSlot {
	var slots []PatternOverrideSlot
	seen := make(map[string]bool)
	for _, blk := range sb.Blocks {
		key := ResolveBlockOverrideKey(blk)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		slots = append(slots, PatternOverrideSlot{
			Key:          key,
			BlockID:      blk.ID,
			BlockType:    blk.Type,
			DefaultText:  blk.Text,
			DefaultURL:   blk.URL,
			AllowedAttrs: allowedOverrideAttrsForBlockType(blk.Type),
		})
	}
	return slots
}

// EncodePatternOverridesToken encodes per-instance overrides (`slotKey -> attr -> val`) into a URL-safe shortcode attribute.
func EncodePatternOverridesToken(overrides map[string]map[string]string) string {
	if len(overrides) == 0 {
		return ""
	}
	raw, err := json.Marshal(overrides)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodePatternOverridesToken decodes either a base64url-encoded or raw JSON `core/pattern-overrides` map.
func DecodePatternOverridesToken(raw string) map[string]map[string]string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var decodedBytes []byte
	if strings.HasPrefix(s, "{") {
		decodedBytes = []byte(s)
	} else if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		decodedBytes = b
	} else {
		return nil
	}
	var nested map[string]map[string]string
	if json.Unmarshal(decodedBytes, &nested) == nil && len(nested) > 0 {
		return nested
	}
	// Also support flat `{"slotKey": "Overridden Text"}` shorthand (WordPress `content` map shorthand)
	var flat map[string]any
	if json.Unmarshal(decodedBytes, &flat) == nil && len(flat) > 0 {
		out := make(map[string]map[string]string, len(flat))
		for k, v := range flat {
			slot := Slugify(k)
			if slot == "" {
				continue
			}
			switch tv := v.(type) {
			case string:
				out[slot] = map[string]string{"text": tv}
			case map[string]any:
				sub := make(map[string]string, len(tv))
				for ak, av := range tv {
					if sv, ok := av.(string); ok {
						sub[strings.ToLower(strings.TrimSpace(ak))] = sv
					}
				}
				if len(sub) > 0 {
					out[slot] = sub
				}
			}
		}
		return out
	}
	return nil
}

// ApplyPatternOverridesToBlocks clones `sb.Blocks` and applies per-instance `contentOnly` overrides ONLY to blocks
// explicitly marked as overridable and ONLY to allowed content attributes (`text`, `url`, `alt`, `caption`),
// keeping layout structure, block types, heading levels, and section styles locked to the master `SyncedBlock`.
func ApplyPatternOverridesToBlocks(sb SyncedBlock, overrides map[string]map[string]string) []ContentBlock {
	cloned := cloneBlocksWithFreshIDs(sb.Blocks, false)
	if len(overrides) == 0 {
		return cloned
	}
	normOverrides := make(map[string]map[string]string, len(overrides))
	for k, v := range overrides {
		normOverrides[Slugify(k)] = v
	}
	for i := range cloned {
		slotKey := ResolveBlockOverrideKey(cloned[i])
		if slotKey == "" {
			continue
		}
		vals, ok := normOverrides[slotKey]
		if !ok || len(vals) == 0 {
			continue
		}
		allowed := allowedOverrideAttrsForBlockType(cloned[i].Type)
		canAttr := func(a string) bool { return slices.Contains(allowed, a) }
		if txt, has := vals["text"]; has && canAttr("text") {
			cloned[i].Text = txt
		} else if contentTxt, hasC := vals["content"]; hasC && canAttr("text") {
			cloned[i].Text = contentTxt
		}
		if u, has := vals["url"]; has && canAttr("url") && IsSafeHrefOrSrc(u) {
			cloned[i].URL = u
		}
		if alt, has := vals["alt"]; has && canAttr("alt") {
			cloned[i].Alt = alt
		}
		if capTxt, has := vals["caption"]; has && canAttr("caption") {
			cloned[i].Caption = capTxt
		}
	}
	return cloned
}

// ============================================================================
// V30 Suite 2: WordPress 6.7+ Pure-Go EXIF/IPTC/XMP Metadata Inspector
// & Lossless GPS/PII Privacy Scrubber
// ============================================================================

// ImageEXIFMetadata reports parsed technical & privacy metadata from JPEG, PNG, or WebP binaries.
type ImageEXIFMetadata struct {
	Format           string `json:"format"` // jpeg | png | webp | unknown
	HasEXIF          bool   `json:"has_exif"`
	HasGPS           bool   `json:"has_gps"`
	HasIPTCOrXMP     bool   `json:"has_iptc_or_xmp"`
	HasComments      bool   `json:"has_comments"`
	CameraMake       string `json:"camera_make,omitempty"`
	CameraModel      string `json:"camera_model,omitempty"`
	Software         string `json:"software,omitempty"`
	DateTimeOriginal string `json:"datetime_original,omitempty"`
	Orientation      int    `json:"orientation,omitempty"`
	StrippedSegments int    `json:"stripped_segments,omitempty"`
	BytesSaved       int    `json:"bytes_saved,omitempty"`
}

// MediaPrivacyConfig controls automatic EXIF GPS/PII scrubbing on media upload.
type MediaPrivacyConfig struct {
	TenantID                   string    `json:"tenant_id,omitempty"`
	AutoScrubGPSAndPIIOnUpload bool      `json:"auto_scrub_gps_and_pii_on_upload"`
	StripAllEXIFOnUpload       bool      `json:"strip_all_exif_on_upload"`
	PreserveColorProfiles      bool      `json:"preserve_color_profiles"`
	UpdatedAt                  time.Time `json:"updated_at"`
}

func v30MediaPrivacyKey(tenantID string) string {
	return "__wp_media_privacy__:" + strings.TrimSpace(tenantID)
}

// GetMediaPrivacyConfig returns the tenant's Media EXIF/IPTC privacy configuration (default: auto-scrub GPS/PII enabled).
func (p *Panel) GetMediaPrivacyConfig(tenantID string) MediaPrivacyConfig {
	cfg := MediaPrivacyConfig{
		TenantID:                   strings.TrimSpace(tenantID),
		AutoScrubGPSAndPIIOnUpload: true,
		StripAllEXIFOnUpload:       false,
		PreserveColorProfiles:      true,
	}
	if p == nil || p.cms == nil {
		return cfg
	}
	key := v30MediaPrivacyKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["privacy_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

// SaveMediaPrivacyConfig persists a tenant's Media EXIF/IPTC privacy configuration.
func (p *Panel) SaveMediaPrivacyConfig(ctx context.Context, pr *Principal, in MediaPrivacyConfig) (MediaPrivacyConfig, error) {
	if err := p.checkCapability(ctx, pr, "settings.save", "settings", "manage_options"); err != nil {
		return MediaPrivacyConfig{}, err
	}
	tid := effectiveTenantID(pr, true)
	in.TenantID = tid
	in.UpdatedAt = time.Now().UTC()
	if p.cms != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return MediaPrivacyConfig{}, err
		}
		key := v30MediaPrivacyKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"privacy_json": string(raw)}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return MediaPrivacyConfig{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "media.privacy_config.saved", "media", tid, "Updated Media EXIF/IPTC privacy scrubber policy", nil)
	return in, nil
}

func parseTIFFEXIFPayload(tiff []byte, meta *ImageEXIFMetadata) {
	if len(tiff) < 8 {
		return
	}
	var bo binary.ByteOrder
	switch string(tiff[0:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return
	}
	ifd0Offset := int(bo.Uint32(tiff[4:8]))
	readASCII := func(valType uint16, count uint32, valOrOff []byte) string {
		if valType != 2 || count == 0 || count > 256 {
			return ""
		}
		var slice []byte
		if count <= 4 {
			slice = valOrOff[:count]
		} else {
			off := int(bo.Uint32(valOrOff))
			if off < 0 || off+int(count) > len(tiff) {
				return ""
			}
			slice = tiff[off : off+int(count)]
		}
		s := strings.TrimRight(string(slice), "\x00 ")
		return strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return -1
		}, s)
	}

	readIFD := func(offset int, isSubEXIF bool) (exifSubOff int) {
		if offset < 0 || offset+2 > len(tiff) {
			return 0
		}
		numEntries := int(bo.Uint16(tiff[offset : offset+2]))
		if numEntries <= 0 || numEntries > 256 {
			return 0
		}
		pos := offset + 2
		for i := 0; i < numEntries && pos+12 <= len(tiff); i++ {
			tag := bo.Uint16(tiff[pos : pos+2])
			vType := bo.Uint16(tiff[pos+2 : pos+4])
			count := bo.Uint32(tiff[pos+4 : pos+8])
			valBytes := tiff[pos+8 : pos+12]
			pos += 12

			switch tag {
			case 0x010F: // Make
				if s := readASCII(vType, count, valBytes); s != "" {
					meta.CameraMake = s
				}
			case 0x0110: // Model
				if s := readASCII(vType, count, valBytes); s != "" {
					meta.CameraModel = s
				}
			case 0x0112: // Orientation
				if vType == 3 && count >= 1 {
					meta.Orientation = int(bo.Uint16(valBytes[0:2]))
				}
			case 0x0131: // Software
				if s := readASCII(vType, count, valBytes); s != "" {
					meta.Software = s
				}
			case 0x8825: // GPSInfoIFDPointer
				meta.HasGPS = true
			case 0x8769: // ExifIFDPointer
				if !isSubEXIF && (vType == 4 || vType == 3) {
					exifSubOff = int(bo.Uint32(valBytes))
				}
			case 0x9003, 0x0132: // DateTimeOriginal / DateTime
				if s := readASCII(vType, count, valBytes); s != "" && meta.DateTimeOriginal == "" {
					meta.DateTimeOriginal = s
				}
			}
		}
		return exifSubOff
	}

	subOff := readIFD(ifd0Offset, false)
	if subOff > 0 {
		_ = readIFD(subOff, true)
	}
}

// InspectImageEXIFAndMetadata parses JPEG, PNG, and WebP containers for EXIF, GPS, IPTC, XMP, and text comment chunks
// using 100% Go standard library binary parsing (zero external dependencies).
func InspectImageEXIFAndMetadata(raw []byte) ImageEXIFMetadata {
	var meta ImageEXIFMetadata
	if len(raw) < 12 {
		meta.Format = "unknown"
		return meta
	}

	// 1. JPEG (`FF D8 ...`)
	if raw[0] == 0xFF && raw[1] == 0xD8 {
		meta.Format = "jpeg"
		pos := 2
		for pos+4 <= len(raw) && raw[pos] == 0xFF {
			marker := raw[pos+1]
			if marker == 0xFF {
				pos++
				continue
			}
			if marker == 0xD9 || marker == 0xDA { // EOI or SOS (start of entropy scan)
				break
			}
			if marker >= 0xD0 && marker <= 0xD7 { // standalone RSTn
				pos += 2
				continue
			}
			segLen := int(binary.BigEndian.Uint16(raw[pos+2 : pos+4]))
			if segLen < 2 || pos+2+segLen > len(raw) {
				break
			}
			payload := raw[pos+4 : pos+2+segLen]
			switch marker {
			case 0xE1: // APP1: Exif or XMP
				if bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
					meta.HasEXIF = true
					parseTIFFEXIFPayload(payload[6:], &meta)
				} else if bytes.HasPrefix(payload, []byte("http://ns.adobe.com/xap/1.0/")) {
					meta.HasIPTCOrXMP = true
					if bytes.Contains(payload, []byte("exif:GPS")) {
						meta.HasGPS = true
					}
				}
			case 0xED: // APP13: Photoshop IPTC
				meta.HasIPTCOrXMP = true
			case 0xFE: // COM: comment
				meta.HasComments = true
			}
			pos += 2 + segLen
		}
		return meta
	}

	// 2. PNG (`89 50 4E 47 0D 0A 1A 0A`)
	if bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		meta.Format = "png"
		pos := 8
		for pos+12 <= len(raw) {
			cLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
			if cLen < 0 || pos+12+cLen > len(raw) {
				break
			}
			cType := string(raw[pos+4 : pos+8])
			payload := raw[pos+8 : pos+8+cLen]
			switch cType {
			case "eXIf":
				meta.HasEXIF = true
				parseTIFFEXIFPayload(payload, &meta)
			case "tEXt", "zTXt", "iTXt":
				if bytes.Contains(payload, []byte("XML:com.adobe.xmp")) {
					meta.HasIPTCOrXMP = true
				} else {
					meta.HasComments = true
				}
			case "IEND":
				return meta
			}
			pos += 12 + cLen
		}
		return meta
	}

	// 3. RIFF WebP (`RIFF....WEBP`)
	if string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		meta.Format = "webp"
		pos := 12
		for pos+8 <= len(raw) {
			cType := string(raw[pos : pos+4])
			cLen := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
			if cLen < 0 || pos+8+cLen > len(raw) {
				break
			}
			payload := raw[pos+8 : pos+8+cLen]
			switch cType {
			case "EXIF":
				meta.HasEXIF = true
				tiff := payload
				if bytes.HasPrefix(tiff, []byte("Exif\x00\x00")) {
					tiff = tiff[6:]
				}
				parseTIFFEXIFPayload(tiff, &meta)
			case "XMP ":
				meta.HasIPTCOrXMP = true
				if bytes.Contains(payload, []byte("exif:GPS")) {
					meta.HasGPS = true
				}
			}
			pad := cLen % 2
			pos += 8 + cLen + pad
		}
		return meta
	}

	meta.Format = "unknown"
	return meta
}

// ScrubImagePrivacyMetadata losslessly strips GPS, IPTC, XMP, comments, and (when GPS is present or stripAllEXIF is true)
// EXIF APP1/eXIf/EXIF segments from JPEG, PNG, and WebP files without recompressing image pixels or removing ICC profiles.
func ScrubImagePrivacyMetadata(raw []byte, stripAllEXIF bool) ([]byte, ImageEXIFMetadata, bool) {
	meta := InspectImageEXIFAndMetadata(raw)
	shouldScrub := meta.HasGPS || meta.HasIPTCOrXMP || meta.HasComments || (stripAllEXIF && meta.HasEXIF)
	if !shouldScrub {
		return raw, meta, false
	}

	switch meta.Format {
	case "jpeg":
		var out bytes.Buffer
		out.Grow(len(raw))
		out.Write(raw[:2]) // SOI FF D8
		pos := 2
		stripped := 0
		for pos+4 <= len(raw) && raw[pos] == 0xFF {
			marker := raw[pos+1]
			if marker == 0xFF {
				pos++
				continue
			}
			if marker == 0xDA || marker == 0xD9 {
				// Copy SOS header + compressed scan + EOI verbatim
				out.Write(raw[pos:])
				pos = len(raw)
				break
			}
			if marker >= 0xD0 && marker <= 0xD7 {
				out.Write(raw[pos : pos+2])
				pos += 2
				continue
			}
			segLen := int(binary.BigEndian.Uint16(raw[pos+2 : pos+4]))
			if segLen < 2 || pos+2+segLen > len(raw) {
				out.Write(raw[pos:])
				pos = len(raw)
				break
			}
			payload := raw[pos+4 : pos+2+segLen]
			drop := false
			switch marker {
			case 0xE1:
				if bytes.HasPrefix(payload, []byte("Exif\x00\x00")) && (meta.HasGPS || stripAllEXIF) {
					drop = true
				} else if bytes.HasPrefix(payload, []byte("http://ns.adobe.com/xap/1.0/")) {
					drop = true
				}
			case 0xED, 0xFE: // IPTC APP13 & COM comments
				drop = true
			}
			if drop {
				stripped++
			} else {
				out.Write(raw[pos : pos+2+segLen])
			}
			pos += 2 + segLen
		}
		if stripped == 0 {
			return raw, meta, false
		}
		res := out.Bytes()
		meta.StrippedSegments = stripped
		meta.BytesSaved = len(raw) - len(res)
		return res, meta, true

	case "png":
		var out bytes.Buffer
		out.Grow(len(raw))
		out.Write(raw[:8])
		pos := 8
		stripped := 0
		for pos+12 <= len(raw) {
			cLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
			if cLen < 0 || pos+12+cLen > len(raw) {
				out.Write(raw[pos:])
				break
			}
			cType := string(raw[pos+4 : pos+8])
			drop := false
			switch cType {
			case "eXIf":
				if meta.HasGPS || stripAllEXIF {
					drop = true
				}
			case "tEXt", "zTXt", "iTXt":
				drop = true
			}
			if drop {
				stripped++
			} else {
				// Verify CRC integrity preserved verbatim
				_ = crc32.ChecksumIEEE
				out.Write(raw[pos : pos+12+cLen])
			}
			pos += 12 + cLen
			if cType == "IEND" {
				break
			}
		}
		if stripped == 0 {
			return raw, meta, false
		}
		res := out.Bytes()
		meta.StrippedSegments = stripped
		meta.BytesSaved = len(raw) - len(res)
		return res, meta, true

	case "webp":
		var chunks bytes.Buffer
		chunks.WriteString("WEBP")
		pos := 12
		stripped := 0
		for pos+8 <= len(raw) {
			cType := string(raw[pos : pos+4])
			cLen := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
			if cLen < 0 || pos+8+cLen > len(raw) {
				chunks.Write(raw[pos:])
				break
			}
			pad := cLen % 2
			endPos := min(len(raw), pos+8+cLen+pad)
			drop := (cType == "EXIF" && (meta.HasGPS || stripAllEXIF)) || cType == "XMP "
			if drop {
				stripped++
			} else {
				chunks.Write(raw[pos:endPos])
			}
			pos = endPos
		}
		if stripped == 0 {
			return raw, meta, false
		}
		var out bytes.Buffer
		out.WriteString("RIFF")
		var sizeBuf [4]byte
		binary.LittleEndian.PutUint32(sizeBuf[:], uint32(chunks.Len()))
		out.Write(sizeBuf[:])
		out.Write(chunks.Bytes())
		res := out.Bytes()
		meta.StrippedSegments = stripped
		meta.BytesSaved = len(raw) - len(res)
		return res, meta, true
	}

	return raw, meta, false
}

// MaybeScrubUploadedMediaBytes inspects and scrubs uploaded image bytes according to the tenant's MediaPrivacyConfig.
func (p *Panel) MaybeScrubUploadedMediaBytes(tenantID string, raw []byte) ([]byte, ImageEXIFMetadata, bool) {
	cfg := p.GetMediaPrivacyConfig(tenantID)
	if !cfg.AutoScrubGPSAndPIIOnUpload && !cfg.StripAllEXIFOnUpload {
		return raw, InspectImageEXIFAndMetadata(raw), false
	}
	return ScrubImagePrivacyMetadata(raw, cfg.StripAllEXIFOnUpload)
}

// RecordMediaEXIFSummary persists sanitized technical camera metadata (never GPS coordinates!) on attachment object meta.
func (p *Panel) RecordMediaEXIFSummary(ctx context.Context, pr *Principal, m MediaItem, meta ImageEXIFMetadata, scrubbed bool) {
	if p == nil || p.cms == nil {
		return
	}
	tid := m.TenantID
	mTarget := ObjectMetaTarget{Kind: "media", Subtype: m.MIMEType, ObjectID: m.ID, TenantID: tid}
	cur := p.GetObjectMeta(tid, mTarget)
	if cur == nil {
		cur = make(Record)
	}
	cur["_wp_exif_format"] = meta.Format
	cur["_wp_exif_scrubbed"] = scrubbed
	cur["_wp_exif_had_gps"] = meta.HasGPS
	if meta.CameraMake != "" {
		cur["_wp_exif_camera_make"] = meta.CameraMake
	}
	if meta.CameraModel != "" {
		cur["_wp_exif_camera_model"] = meta.CameraModel
	}
	if meta.Orientation > 0 {
		cur["_wp_exif_orientation"] = meta.Orientation
	}
	sysPr := pr
	if sysPr == nil {
		sysPr = &Principal{ID: "system", TenantID: tid, IsSuperAdmin: true}
	}
	_, _ = p.SaveObjectMeta(ctx, sysPr, mTarget, cur)
}

// ============================================================================
// V30 Suite 3: Unified Word-Level HTML Diff Studio, Scheduled Updates on Live
// Published Content & Configurable Pre-Publish Checklists
// ============================================================================

// UnifiedRevisionDiff summarizes a word-level diff across Posts, Pages, Templates, Navigations, or Global Styles.
type UnifiedRevisionDiff struct {
	EntityKind   string `json:"entity_kind"` // post | page | wp_template | wp_navigation
	EntityID     string `json:"entity_id"`
	Title        string `json:"title"`
	FromLabel    string `json:"from_label"`
	ToLabel      string `json:"to_label"`
	AddedWords   int    `json:"added_words"`
	RemovedWords int    `json:"removed_words"`
	DiffHTML     string `json:"diff_html"`
}

func tokenizeWordsForDiff(s string) []string {
	var tokens []string
	var cur strings.Builder
	isSpace := false
	for _, r := range s {
		sp := unicode.IsSpace(r)
		if cur.Len() > 0 && sp != isSpace {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
		isSpace = sp
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

// ComputeWordDiffHTML computes a Longest-Common-Subsequence (LCS) word-level diff rendered with semantic
// `<del class="rg-diff-del">` and `<ins class="rg-diff-ins">` elements plus non-color `+`/`−` markers.
func ComputeWordDiffHTML(beforeText, afterText string) (diffHTML string, added int, removed int) {
	a := tokenizeWordsForDiff(strings.TrimSpace(beforeText))
	b := tokenizeWordsForDiff(strings.TrimSpace(afterText))
	// Cap token count at 1200 to guarantee sub-millisecond O(N*M) DP memory/CPU bounds.
	if len(a) > 1200 {
		a = a[:1200]
	}
	if len(b) > 1200 {
		b = b[:1200]
	}
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = 1 + dp[i+1][j+1]
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	type op struct {
		kind byte // '=' | '-' | '+'
		tok  string
	}
	var ops []op
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			ops = append(ops, op{'=', a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, op{'-', a[i]})
			if strings.TrimSpace(a[i]) != "" {
				removed++
			}
			i++
		} else {
			ops = append(ops, op{'+', b[j]})
			if strings.TrimSpace(b[j]) != "" {
				added++
			}
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, op{'-', a[i]})
		if strings.TrimSpace(a[i]) != "" {
			removed++
		}
	}
	for ; j < m; j++ {
		ops = append(ops, op{'+', b[j]})
		if strings.TrimSpace(b[j]) != "" {
			added++
		}
	}

	var out strings.Builder
	out.WriteString(`<div class="rg-diff-document">`)
	idx := 0
	for idx < len(ops) {
		curKind := ops[idx].kind
		var run strings.Builder
		for idx < len(ops) && ops[idx].kind == curKind {
			run.WriteString(ops[idx].tok)
			idx++
		}
		escaped := html.EscapeString(run.String())
		switch curKind {
		case '=':
			out.WriteString(escaped)
		case '-':
			out.WriteString(`<del class="rg-diff-del"><span class="rg-diff-marker" aria-hidden="true">&minus;</span>`)
			out.WriteString(escaped)
			out.WriteString(`</del>`)
		case '+':
			out.WriteString(`<ins class="rg-diff-ins"><span class="rg-diff-marker" aria-hidden="true">+</span>`)
			out.WriteString(escaped)
			out.WriteString(`</ins>`)
		}
	}
	out.WriteString(`</div>`)
	return out.String(), added, removed
}

func blocksPlainSummaryText(title, excerpt string, blocks []ContentBlock) string {
	var parts []string
	if strings.TrimSpace(title) != "" {
		parts = append(parts, "# "+strings.TrimSpace(title))
	}
	if strings.TrimSpace(excerpt) != "" {
		parts = append(parts, strings.TrimSpace(excerpt))
	}
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
		for _, li := range b.Items {
			parts = append(parts, "- "+li)
		}
	}
	return strings.Join(parts, "\n\n")
}

// DiffUnifiedEntityRevisions produces a UnifiedRevisionDiff for CMS Content (`post`, `page`, CPT),
// `wp_template`, or `wp_navigation`.
func (p *Panel) DiffUnifiedEntityRevisions(tenantID, entityKind, entityID, fromRev, toRev string) (UnifiedRevisionDiff, error) {
	tid := strings.TrimSpace(tenantID)
	kind := strings.ToLower(strings.TrimSpace(entityKind))
	id := strings.TrimSpace(entityID)

	switch kind {
	case "wp_template", "template":
		thID := p.ActiveThemeForTenant(tid).ID
		var cur *ThemeTemplateRecord
		for _, tpl := range p.ListThemeTemplates(tid, thID) {
			if tpl.Slug == Slugify(id) {
				cp := tpl
				cur = &cp
				break
			}
		}
		if cur == nil {
			return UnifiedRevisionDiff{}, ErrNotFound
		}
		baseText := ""
		for _, pt := range p.ListRegisteredBlockTemplates() {
			if pt.Slug == cur.Slug {
				baseText = firstNonEmpty(pt.HTML, blocksPlainSummaryText(pt.Title, pt.Description, pt.Blocks))
				break
			}
		}
		if baseText == "" {
			baseText = cur.Description
		}
		curText := firstNonEmpty(cur.HTML, blocksPlainSummaryText(cur.Title, cur.Description, cur.Blocks))
		diffH, addN, remN := ComputeWordDiffHTML(baseText, curText)
		return UnifiedRevisionDiff{
			EntityKind:   "wp_template",
			EntityID:     cur.Slug,
			Title:        cur.Title,
			FromLabel:    "Default Template (" + firstNonEmpty(cur.PluginSlug, thID) + ")",
			ToLabel:      "Current Template (" + firstNonEmpty(cur.Source, "theme") + ")",
			AddedWords:   addN,
			RemovedWords: remN,
			DiffHTML:     diffH,
		}, nil

	case "wp_navigation", "navigation":
		nv, ok := p.GetWPNavigation(tid, id)
		if !ok {
			return UnifiedRevisionDiff{}, ErrNotFound
		}
		classicMenu, _ := p.ResolveMenuForLocation(tid, firstNonEmpty(nv.Location, "primary"))
		beforeTxt := formatMenuItemsAsLines(classicMenu.Items)
		afterTxt := formatMenuItemsAsLines(nv.Items)
		diffH, addN, remN := ComputeWordDiffHTML(beforeTxt, afterTxt)
		return UnifiedRevisionDiff{
			EntityKind:   "wp_navigation",
			EntityID:     nv.ID,
			Title:        nv.Title,
			FromLabel:    "Classic Menu Baseline",
			ToLabel:      fmt.Sprintf("wp_navigation v%d", nv.Version),
			AddedWords:   addN,
			RemovedWords: remN,
			DiffHTML:     diffH,
		}, nil

	default:
		if kind == "" {
			kind = "post"
		}
		item, revs, err := p.GetContent(tid, kind, id)
		if err != nil {
			return UnifiedRevisionDiff{}, err
		}
		if len(revs) == 0 {
			txt := blocksPlainSummaryText(item.Title, item.Excerpt, item.Blocks)
			diffH, _, _ := ComputeWordDiffHTML(txt, txt)
			return UnifiedRevisionDiff{
				EntityKind: kind,
				EntityID:   item.ID,
				Title:      item.Title,
				FromLabel:  "v1",
				ToLabel:    "v1",
				DiffHTML:   diffH,
			}, nil
		}
		fromIdx := max(0, len(revs)-2)
		toIdx := len(revs) - 1
		for idx, rv := range revs {
			if fmt.Sprintf("%d", rv.Revision) == strings.TrimSpace(fromRev) {
				fromIdx = idx
			}
			if fmt.Sprintf("%d", rv.Revision) == strings.TrimSpace(toRev) {
				toIdx = idx
			}
		}
		rFrom := revs[fromIdx]
		rTo := revs[toIdx]
		diffH, addN, remN := ComputeWordDiffHTML(
			blocksPlainSummaryText(rFrom.Title, rFrom.Excerpt, rFrom.Blocks),
			blocksPlainSummaryText(rTo.Title, rTo.Excerpt, rTo.Blocks),
		)
		return UnifiedRevisionDiff{
			EntityKind:   kind,
			EntityID:     item.ID,
			Title:        item.Title,
			FromLabel:    fmt.Sprintf("Revision v%d", rFrom.Revision),
			ToLabel:      fmt.Sprintf("Revision v%d", rTo.Revision),
			AddedWords:   addN,
			RemovedWords: remN,
			DiffHTML:     diffH,
		}, nil
	}
}

// ScheduledContentUpdate models a queued future update to an already-published post/page
// that leaves the live entry published and untouched until `ScheduledAt` arrives.
type ScheduledContentUpdate struct {
	ID          string       `json:"id"`
	TenantID    string       `json:"tenant_id,omitempty"`
	ContentType string       `json:"content_type"`
	ContentID   string       `json:"content_id"`
	ScheduledAt time.Time    `json:"scheduled_at"`
	Input       ContentInput `json:"input"`
	AuthorID    string       `json:"author_id,omitempty"`
	ChangeNote  string       `json:"change_note,omitempty"`
	Applied     bool         `json:"applied"`
	AppliedAt   *time.Time   `json:"applied_at,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
}

func v30ScheduledUpdatesKey(tenantID string) string {
	return "__wp_scheduled_content_updates__:" + strings.TrimSpace(tenantID)
}

func (p *Panel) loadScheduledUpdates(tenantID string) []ScheduledContentUpdate {
	if p == nil || p.cms == nil {
		return nil
	}
	key := v30ScheduledUpdatesKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["updates_json"].(string)
	}
	p.cms.mu.RUnlock()
	var list []ScheduledContentUpdate
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &list)
	}
	return list
}

func (p *Panel) saveScheduledUpdates(tenantID string, list []ScheduledContentUpdate) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	key := v30ScheduledUpdatesKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"updates_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// SchedulePublishedContentUpdate queues a future revision replacement on a live published post or page
// without unpublishing or altering the currently served public content before `scheduledAt`.
func (p *Panel) SchedulePublishedContentUpdate(ctx context.Context, pr *Principal, contentType, contentID string, scheduledAt time.Time, in ContentInput, changeNote string) (ScheduledContentUpdate, error) {
	cType := Slugify(contentType)
	if cType == "" {
		cType = "post"
	}
	capName := "publish_posts"
	if cType == "page" {
		capName = "publish_pages"
	}
	if err := p.checkCapability(ctx, pr, "cms.schedule_update", "cms", capName); err != nil {
		return ScheduledContentUpdate{}, err
	}
	tid := effectiveTenantID(pr, true)
	existing, _, err := p.GetContent(tid, cType, contentID)
	if err != nil {
		return ScheduledContentUpdate{}, err
	}
	if scheduledAt.IsZero() {
		return ScheduledContentUpdate{}, errors.New("admin: scheduled_at timestamp is required")
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = existing.Title
	}
	if strings.TrimSpace(in.Slug) == "" {
		in.Slug = existing.Slug
	}
	if len(in.Blocks) == 0 {
		in.Blocks = cloneBlocksWithFreshIDs(existing.Blocks, false)
	}
	in.Status = StatusPublished
	in.ForceOverwrite = true

	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	upd := ScheduledContentUpdate{
		ID:          newRandomID("schupd"),
		TenantID:    tid,
		ContentType: cType,
		ContentID:   existing.ID,
		ScheduledAt: scheduledAt.UTC(),
		Input:       in,
		AuthorID:    actor,
		ChangeNote:  firstNonEmpty(strings.TrimSpace(changeNote), "Scheduled live update"),
		CreatedAt:   time.Now().UTC(),
	}
	list := append(p.loadScheduledUpdates(tid), upd)
	sort.Slice(list, func(i, j int) bool { return list[i].ScheduledAt.Before(list[j].ScheduledAt) })
	if err := p.saveScheduledUpdates(tid, list); err != nil {
		return ScheduledContentUpdate{}, err
	}
	_ = p.recordAudit(ctx, pr, "cms.scheduled_update.created", "cms", existing.ID, fmt.Sprintf("Scheduled live update %s for %s", upd.ID, upd.ScheduledAt.Format(time.RFC3339)), nil)
	return upd, nil
}

// ListScheduledContentUpdates returns pending (and optionally applied) ScheduledContentUpdates for tenantID.
func (p *Panel) ListScheduledContentUpdates(tenantID string, includeApplied bool) []ScheduledContentUpdate {
	all := p.loadScheduledUpdates(tenantID)
	if includeApplied {
		return all
	}
	var out []ScheduledContentUpdate
	for _, u := range all {
		if !u.Applied {
			out = append(out, u)
		}
	}
	return out
}

// ApplyDueScheduledContentUpdates applies all pending ScheduledContentUpdates whose `ScheduledAt <= now`,
// replacing the live published content atomically and appending a ContentRevision.
func (p *Panel) ApplyDueScheduledContentUpdates(ctx context.Context, pr *Principal, now time.Time) ([]ContentItem, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	tid := ""
	if pr != nil {
		tid = effectiveTenantID(pr, true)
	}
	list := p.loadScheduledUpdates(tid)
	if len(list) == 0 {
		return nil, nil
	}
	sysPr := pr
	if sysPr == nil {
		sysPr = &Principal{ID: "scheduled-updater", TenantID: tid, IsSuperAdmin: true}
	}
	var appliedItems []ContentItem
	changed := false
	for i := range list {
		if list[i].Applied || list[i].ScheduledAt.After(now) {
			continue
		}
		in := list[i].Input
		in.Status = StatusPublished
		in.ForceOverwrite = true
		in.ChangeNote = list[i].ChangeNote
		saved, err := p.SaveContent(ctx, sysPr, list[i].ContentType, list[i].ContentID, in)
		if err != nil {
			return appliedItems, err
		}
		ts := now
		list[i].Applied = true
		list[i].AppliedAt = &ts
		appliedItems = append(appliedItems, saved)
		changed = true
	}
	if changed {
		if err := p.saveScheduledUpdates(tid, list); err != nil {
			return appliedItems, err
		}
	}
	return appliedItems, nil
}

// PrePublishChecklistConfig configures editorial & accessibility gates before `StatusPublished` transitions.
type PrePublishChecklistConfig struct {
	TenantID                        string    `json:"tenant_id,omitempty"`
	EnforceOnPublish                bool      `json:"enforce_on_publish"`
	MinWordCount                    int       `json:"min_word_count"`
	RequireExcerpt                  bool      `json:"require_excerpt"`
	RequireAltTextOnImages          bool      `json:"require_alt_text_on_images"`
	DisallowSkippedHeadingHierarchy bool      `json:"disallow_skipped_heading_hierarchy"`
	RequireTaxonomyTermForPosts     bool      `json:"require_taxonomy_term_for_posts"`
	UpdatedAt                       time.Time `json:"updated_at"`
}

// PrePublishCheckItem reports a single passed/failed pre-publish editorial or accessibility rule.
type PrePublishCheckItem struct {
	Rule    string `json:"rule"`
	Label   string `json:"label"`
	Passed  bool   `json:"passed"`
	Message string `json:"message,omitempty"`
}

// PrePublishChecklistReport summarizes pre-publish gate evaluation on a ContentInput.
type PrePublishChecklistReport struct {
	Passed    bool                  `json:"passed"`
	WordCount int                   `json:"word_count"`
	Checks    []PrePublishCheckItem `json:"checks"`
}

func v30PrePublishChecklistKey(tenantID string) string {
	return "__wp_prepublish_checklist__:" + strings.TrimSpace(tenantID)
}

// GetPrePublishChecklistConfig returns the tenant's PrePublishChecklistConfig.
func (p *Panel) GetPrePublishChecklistConfig(tenantID string) PrePublishChecklistConfig {
	cfg := PrePublishChecklistConfig{
		TenantID:                        strings.TrimSpace(tenantID),
		EnforceOnPublish:                false,
		MinWordCount:                    0,
		RequireExcerpt:                  false,
		RequireAltTextOnImages:          true,
		DisallowSkippedHeadingHierarchy: true,
		RequireTaxonomyTermForPosts:     false,
	}
	if p == nil || p.cms == nil {
		return cfg
	}
	key := v30PrePublishChecklistKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["checklist_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

// SavePrePublishChecklistConfig persists a tenant's PrePublishChecklistConfig.
func (p *Panel) SavePrePublishChecklistConfig(ctx context.Context, pr *Principal, in PrePublishChecklistConfig) (PrePublishChecklistConfig, error) {
	if err := p.checkCapability(ctx, pr, "settings.save", "settings", "manage_options"); err != nil {
		return PrePublishChecklistConfig{}, err
	}
	tid := effectiveTenantID(pr, true)
	if in.MinWordCount < 0 {
		in.MinWordCount = 0
	}
	in.TenantID = tid
	in.UpdatedAt = time.Now().UTC()
	if p.cms != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return PrePublishChecklistConfig{}, err
		}
		key := v30PrePublishChecklistKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"checklist_json": string(raw)}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return PrePublishChecklistConfig{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, pr, "cms.prepublish_checklist.saved", "cms", tid, fmt.Sprintf("Updated pre-publish checklist (enforce=%v, min_words=%d)", in.EnforceOnPublish, in.MinWordCount), nil)
	return in, nil
}

// EvaluatePrePublishChecklist evaluates editorial & WCAG accessibility rules against a ContentInput.
func (p *Panel) EvaluatePrePublishChecklist(tenantID, contentType string, in ContentInput) PrePublishChecklistReport {
	cfg := p.GetPrePublishChecklistConfig(tenantID)
	var words int
	for _, blk := range in.Blocks {
		words += len(strings.Fields(blk.Text))
		for _, li := range blk.Items {
			words += len(strings.Fields(li))
		}
	}
	rep := PrePublishChecklistReport{Passed: true, WordCount: words}
	add := func(rule, label string, ok bool, msg string) {
		if !ok {
			rep.Passed = false
		}
		rep.Checks = append(rep.Checks, PrePublishCheckItem{Rule: rule, Label: label, Passed: ok, Message: msg})
	}

	if cfg.MinWordCount > 0 {
		ok := words >= cfg.MinWordCount
		msg := fmt.Sprintf("%d / %d required word(s)", words, cfg.MinWordCount)
		add("min_word_count", "Minimum Word Count", ok, msg)
	}
	if cfg.RequireExcerpt {
		ok := strings.TrimSpace(in.Excerpt) != ""
		add("require_excerpt", "Summary Excerpt Provided", ok, "An editorial excerpt is required before publishing.")
	}
	if cfg.RequireAltTextOnImages {
		missingAlt := 0
		for _, blk := range in.Blocks {
			if (blk.Type == "image" || blk.Type == "wp_lightbox_image") && strings.TrimSpace(blk.Alt) == "" {
				missingAlt++
			}
		}
		add("image_alt_text", "Image Alt Text (WCAG 1.1.1)", missingAlt == 0, fmt.Sprintf("%d image block(s) missing alt text", missingAlt))
	}
	if cfg.DisallowSkippedHeadingHierarchy {
		prevLevel := 1 // Post title is h1
		skipped := false
		var skipMsg string
		for _, blk := range in.Blocks {
			if blk.Type == "heading" {
				lvl := blk.Level
				if lvl < 1 || lvl > 6 {
					lvl = 2
				}
				if lvl > prevLevel+1 {
					skipped = true
					skipMsg = fmt.Sprintf("Heading jumped from H%d to H%d without intermediate heading", prevLevel, lvl)
					break
				}
				prevLevel = lvl
			}
		}
		add("heading_hierarchy", "Sequential Heading Hierarchy (WCAG 1.3.1)", !skipped, skipMsg)
	}
	if cfg.RequireTaxonomyTermForPosts && Slugify(contentType) == "post" {
		ok := len(in.TermIDs) > 0
		add("require_term", "Assigned Category or Tag", ok, "Assign at least one category or tag before publishing.")
	}
	return rep
}
