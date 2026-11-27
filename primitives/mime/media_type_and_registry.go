package mime

import (
	"fmt"
	stdmime "mime"
	"sort"
	"strings"
	"sync"
)

// Category classifies a registered media type for policy and operational decisions.
type Category string

const (
	CategoryText        Category = "text"
	CategoryDocument    Category = "document"
	CategoryImage       Category = "image"
	CategoryAudio       Category = "audio"
	CategoryVideo       Category = "video"
	CategoryArchive     Category = "archive"
	CategoryFont        Category = "font"
	CategoryData        Category = "data"
	CategoryApplication Category = "application"
	CategoryMultipart   Category = "multipart"
	CategoryMessage     Category = "message"
)

// RegistrySnapshotVersion identifies the built-in IANA / RawGo media-type table snapshot.
const RegistrySnapshotVersion = "iana-2026-01-rawgo-v1"

// MediaType represents a parsed, normalized RFC 6838 / RFC 9110 media type.
// Type, Subtype, Facet, BaseSubtype,Suffix, and parameter keys are normalized to lowercase ASCII.
// Parameter values preserve their original case (except Charset() which normalizes to lowercase).
type MediaType struct {
	Type        string
	Subtype     string
	Facet       string
	BaseSubtype string
	Suffix      string
	Params      map[string]string
}

// Essence returns the normalized "type/subtype" string without parameters.
func (m MediaType) Essence() string {
	if m.Type == "" || m.Subtype == "" {
		return ""
	}
	return m.Type + "/" + m.Subtype
}

// IsZero reports whether m is empty.
func (m MediaType) IsZero() bool {
	return m.Type == "" && m.Subtype == ""
}

// IsText reports whether m has top-level type "text" or a known text-based structured suffix (json, xml, yaml, csv).
func (m MediaType) IsText() bool {
	if m.Type == "text" {
		return true
	}
	switch m.Suffix {
	case "json", "xml", "yaml", "csv":
		return true
	}
	switch m.Essence() {
	case "application/json", "application/xml", "application/javascript", "application/ecmascript", "application/rtf", "application/graphql", "application/sql":
		return true
	}
	return false
}

// IsMultipart reports whether m has top-level type "multipart".
func (m MediaType) IsMultipart() bool {
	return m.Type == "multipart"
}

// HasSuffix reports whether m has a structured syntax suffix (e.g. "+json" -> Suffix == "json").
func (m MediaType) HasSuffix() bool {
	return m.Suffix != ""
}

// IsStructured reports whether m has the given structured suffix (with or without leading '+')
// OR is the canonical base type for that suffix (e.g. "application/json" for "json", "application/xml" or "text/xml" for "xml").
func (m MediaType) IsStructured(suffix string) bool {
	s := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(suffix), "+"))
	if s == "" {
		return false
	}
	if m.Suffix == s {
		return true
	}
	switch s {
	case "json":
		return m.Essence() == "application/json"
	case "xml":
		return m.Essence() == "application/xml" || m.Essence() == "text/xml"
	case "zip":
		return m.Essence() == "application/zip"
	case "gzip":
		return m.Essence() == "application/gzip"
	case "cbor":
		return m.Essence() == "application/cbor"
	}
	return false
}

// Charset returns the lowercase trimmed "charset" parameter if present.
func (m MediaType) Charset() string {
	if len(m.Params) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.Params["charset"]))
}

// EqualEssence reports whether m and other have the exact same normalized type/subtype essence.
func (m MediaType) EqualEssence(other MediaType) bool {
	return m.Type != "" && m.Type == other.Type && m.Subtype == other.Subtype
}

// String formats m as a canonical MIME header value with deterministically sorted parameters.
func (m MediaType) String() string {
	s, err := FormatMediaType(m.Essence(), m.Params)
	if err != nil {
		return m.Essence()
	}
	return s
}

// AllowlistOptions controls how MatchesAllowlist evaluates aliases and structured suffixes.
// By default both are false so security allowlists are never silently broadened.
type AllowlistOptions struct {
	// AllowAliases permits a registered alias (e.g. "text/xml") to match its canonical type ("application/xml") when Registry is set.
	AllowAliases bool
	// AllowedSuffixes permits any media type whose structured suffix is in this list (e.g. []string{"json"}).
	AllowedSuffixes []string
	// Registry is used when AllowAliases is true (defaults to DefaultRegistry() if nil).
	Registry *Registry
}

// MatchesAllowlist checks whether m is permitted by allowed (a list of essence strings or "type/*" patterns).
// Aliases and structured suffixes (+json, +xml) NEVER match unless explicitly enabled in opts.
func (m MediaType) MatchesAllowlist(allowed []string, opts AllowlistOptions) bool {
	if m.IsZero() {
		return false
	}
	essence := m.Essence()
	canonEssence := essence
	reg := opts.Registry
	if opts.AllowAliases {
		if reg == nil {
			reg = DefaultRegistry()
		}
		if c, ok := reg.ResolveAlias(essence); ok {
			canonEssence = c
		}
	}

	for _, rawPattern := range allowed {
		pat := strings.ToLower(strings.TrimSpace(rawPattern))
		if semi := strings.IndexByte(pat, ';'); semi >= 0 {
			pat = strings.TrimSpace(pat[:semi])
		}
		if pat == "" {
			continue
		}
		if pat == "*/*" {
			return true
		}
		if strings.HasSuffix(pat, "/*") {
			wantType := strings.TrimSuffix(pat, "/*")
			if m.Type == wantType {
				return true
			}
			continue
		}
		if pat == essence {
			return true
		}
		if opts.AllowAliases {
			patCanon := pat
			if c, ok := reg.ResolveAlias(pat); ok {
				patCanon = c
			}
			if patCanon == canonEssence {
				return true
			}
		}
	}

	if m.Suffix != "" && len(opts.AllowedSuffixes) > 0 {
		for _, suf := range opts.AllowedSuffixes {
			clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(suf), "+"))
			if clean != "" && m.Suffix == clean {
				return true
			}
		}
	}
	return false
}

// ParseMediaType parses a Content-Type or media-type string per RFC 6838 and RFC 9110.
// It normalizes type, subtype, and parameter names to lowercase ASCII while preserving
// parameter value case, and rejects duplicate parameters, malformed tokens, and control characters.
func ParseMediaType(raw string) (MediaType, error) {
	if err := checkNoControlChars(raw, "ParseMediaType", "Content-Type"); err != nil {
		return MediaType{}, err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return MediaType{}, newError(CodeInvalidMediaType, ErrInvalidMediaType, "ParseMediaType", "Content-Type", "empty media type")
	}

	semi := strings.IndexByte(trimmed, ';')
	typePart := trimmed
	paramPart := ""
	if semi >= 0 {
		typePart = strings.TrimSpace(trimmed[:semi])
		paramPart = strings.TrimSpace(trimmed[semi+1:])
	}

	slash := strings.IndexByte(typePart, '/')
	if slash <= 0 || slash == len(typePart)-1 || strings.IndexByte(typePart[slash+1:], '/') >= 0 {
		return MediaType{}, newError(CodeInvalidMediaType, ErrInvalidMediaType, "ParseMediaType", "Content-Type",
			fmt.Sprintf("invalid type/subtype syntax %q", typePart))
	}

	topType := toLowerASCII(typePart[:slash])
	subType := toLowerASCII(typePart[slash+1:])
	if !isValidRFC6838Token(topType) || !isValidRFC6838Token(subType) {
		return MediaType{}, newError(CodeInvalidMediaType, ErrInvalidMediaType, "ParseMediaType", "Content-Type",
			fmt.Sprintf("invalid RFC 6838 token in %q", typePart))
	}
	if strings.Count(subType, "+") > 1 || strings.HasPrefix(subType, "+") || strings.HasSuffix(subType, "+") {
		return MediaType{}, newError(CodeInvalidMediaType, ErrInvalidMediaType, "ParseMediaType", "Content-Type",
			fmt.Sprintf("invalid structured syntax suffix in %q", typePart))
	}

	facet, baseSub, suffix := splitSubtypeFacetAndSuffix(subType)

	var params map[string]string
	if paramPart != "" {
		var err error
		params, err = parseMIMEParameters(paramPart, "ParseMediaType", "Content-Type")
		if err != nil {
			return MediaType{}, err
		}
	}

	return MediaType{
		Type:        topType,
		Subtype:     subType,
		Facet:       facet,
		BaseSubtype: baseSub,
		Suffix:      suffix,
		Params:      params,
	}, nil
}

func toLowerASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := make([]byte, len(s))
			for j := 0; j < len(s); j++ {
				c := s[j]
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				b[j] = c
			}
			return string(b)
		}
	}
	return s
}

func parseCanonicalEssenceFast(essence string) MediaType {
	slash := strings.IndexByte(essence, '/')
	if slash <= 0 {
		return MediaType{}
	}
	topType := essence[:slash]
	subType := essence[slash+1:]
	facet, baseSub, suffix := splitSubtypeFacetAndSuffix(subType)
	return MediaType{
		Type:        topType,
		Subtype:     subType,
		Facet:       facet,
		BaseSubtype: baseSub,
		Suffix:      suffix,
	}
}

// FormatMediaType formats an essence ("type/subtype") and parameters into a canonical MIME header value.
// It rejects CR/LF/NUL injection and invalid parameter names.
func FormatMediaType(essence string, params map[string]string) (string, error) {
	if err := checkNoControlChars(essence, "FormatMediaType", "Content-Type"); err != nil {
		return "", err
	}
	mt, err := ParseMediaType(essence)
	if err != nil {
		return "", err
	}
	if len(params) == 0 && len(mt.Params) == 0 {
		return mt.Essence(), nil
	}

	merged := make(map[string]string, len(mt.Params)+len(params))
	keys := make([]string, 0, len(mt.Params)+len(params))
	for k, v := range mt.Params {
		merged[k] = v
		keys = append(keys, k)
	}
	for k, v := range params {
		if err := checkNoControlChars(k, "FormatMediaType", "Content-Type"); err != nil {
			return "", err
		}
		if err := checkNoControlChars(v, "FormatMediaType", "Content-Type"); err != nil {
			return "", err
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if !isValidHTTPParameterToken(lk) {
			return "", newError(CodeInvalidParameter, ErrInvalidParameter, "FormatMediaType", "Content-Type",
				fmt.Sprintf("invalid parameter name %q", k))
		}
		if _, exists := merged[lk]; !exists {
			keys = append(keys, lk)
		}
		merged[lk] = v
	}
	sort.Strings(keys)

	var b strings.Builder
	b.Grow(len(mt.Essence()) + len(keys)*16)
	b.WriteString(mt.Essence())
	for _, k := range keys {
		v := merged[k]
		b.WriteString("; ")
		b.WriteString(k)
		b.WriteByte('=')
		if isValidHTTPParameterToken(v) {
			b.WriteString(v)
		} else {
			writeQuotedMIMEValue(&b, v)
		}
	}
	return b.String(), nil
}

func splitSubtypeFacetAndSuffix(subType string) (facet, baseSub, suffix string) {
	work := subType
	if plus := strings.LastIndexByte(work, '+'); plus > 0 && plus < len(work)-1 {
		suffix = work[plus+1:]
		work = work[:plus]
	}
	if dot := strings.IndexByte(work, '.'); dot > 0 && dot < len(work)-1 {
		prefix := work[:dot]
		switch prefix {
		case "vnd", "prs", "x":
			facet = prefix
			baseSub = work[dot+1:]
			return facet, baseSub, suffix
		}
	}
	if strings.HasPrefix(work, "x-") && len(work) > 2 {
		facet = "x"
		baseSub = work[2:]
		return facet, baseSub, suffix
	}
	return "", work, suffix
}

func isValidRFC6838Token(s string) bool {
	if len(s) == 0 || len(s) > 127 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
				return false
			}
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '&', '-', '^', '_', '.', '+':
			continue
		default:
			return false
		}
	}
	return true
}

func isValidHTTPParameterToken(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func checkNoControlChars(s, op, hdr string) error {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\r' || c == '\n' || c == 0 {
			return newError(CodeHeaderInjection, ErrHeaderInjection, op, hdr, "input contains CR, LF, or NUL byte")
		}
		if (c < 0x20 && c != '\t') || c == 0x7f {
			return newError(CodeHeaderInjection, ErrHeaderInjection, op, hdr, fmt.Sprintf("input contains control character 0x%02x", c))
		}
	}
	return nil
}

func writeQuotedMIMEValue(b *strings.Builder, v string) {
	b.WriteByte('"')
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == '"' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
}

// parseMIMEParameters parses semicolon-separated parameter key=value pairs while preserving value case.
func parseMIMEParameters(raw, op, hdr string) (map[string]string, error) {
	out := make(map[string]string)
	s := strings.TrimSpace(raw)
	for len(s) > 0 {
		for len(s) > 0 && (s[0] == ';' || s[0] == ' ' || s[0] == '\t') {
			s = s[1:]
		}
		if len(s) == 0 {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq <= 0 {
			return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, fmt.Sprintf("missing '=' in parameter %q", s))
		}
		rawKey := strings.TrimSpace(s[:eq])
		key := strings.ToLower(rawKey)
		if !isValidHTTPParameterToken(key) {
			return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, fmt.Sprintf("invalid parameter name %q", rawKey))
		}
		if _, exists := out[key]; exists {
			return nil, newError(CodeDuplicateParameter, ErrDuplicateParameter, op, hdr, fmt.Sprintf("duplicate parameter %q", key))
		}

		s = strings.TrimLeft(s[eq+1:], " \t")
		if len(s) == 0 {
			return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, fmt.Sprintf("empty value for parameter %q", key))
		}

		var val string
		if s[0] == '"' {
			var vb strings.Builder
			closed := false
			i := 1
			for i < len(s) {
				c := s[i]
				if c == '\\' {
					if i+1 >= len(s) {
						return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, "dangling backslash in quoted parameter")
					}
					vb.WriteByte(s[i+1])
					i += 2
					continue
				}
				if c == '"' {
					closed = true
					i++
					break
				}
				vb.WriteByte(c)
				i++
			}
			if !closed {
				return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, fmt.Sprintf("unterminated quoted string for parameter %q", key))
			}
			val = vb.String()
			s = strings.TrimLeft(s[i:], " \t")
			if len(s) > 0 && s[0] != ';' {
				return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, fmt.Sprintf("unexpected trailing characters after quoted parameter %q", key))
			}
		} else {
			semi := strings.IndexByte(s, ';')
			var tokenVal string
			if semi < 0 {
				tokenVal = strings.TrimRight(s, " \t")
				s = ""
			} else {
				tokenVal = strings.TrimRight(s[:semi], " \t")
				s = s[semi+1:]
			}
			if tokenVal == "" || strings.ContainsAny(tokenVal, ` "(),/:<=>?@[\]{}`) {
				return nil, newError(CodeInvalidParameter, ErrInvalidParameter, op, hdr, fmt.Sprintf("invalid unquoted parameter value %q for %q", tokenVal, key))
			}
			val = tokenVal
		}
		out[key] = val
	}
	return out, nil
}

// ============================================================================
// Deterministic Instance-Scoped Media-Type Registry
// ============================================================================

// MetadataEntry describes a media type in a Registry.
type MetadataEntry struct {
	// Essence is the canonical lowercase "type/subtype".
	Essence string
	// Extensions lists associated file extensions with leading dots (primary extension first, e.g. ".json").
	Extensions []string
	// CompoundExtensions lists multi-dot extensions that map to this type (e.g. ".tar.gz", ".d.ts").
	CompoundExtensions []string
	// Aliases lists non-canonical or legacy MIME essences that resolve to Essence (e.g. "text/xml", "application/x-javascript").
	Aliases []string
	// DefaultCharset is the standard default charset when applicable (e.g. "utf-8").
	DefaultCharset string
	// Compressible indicates whether HTTP gzip/deflate compression is beneficial.
	Compressible bool
	// Category classifies the media type.
	Category Category
	// ActiveContentRisk indicates that serving this media type inline in a browser can execute script or active content (e.g. text/html, image/svg+xml, application/javascript, application/wasm).
	ActiveContentRisk bool
	// Source identifies where this registration originated ("iana-builtin-2026.1", "custom-override", "system-os").
	Source string
}

// RegistryOptions configures a Registry instance.
type RegistryOptions struct {
	// OmitBuiltin starts with an empty registry instead of loading the built-in IANA snapshot.
	OmitBuiltin bool
	// FallbackToOS enables consulting Go's host OS mime.TypeByExtension / mime.ExtensionsByType ONLY when a type/extension is absent from custom and built-in entries (default false for cross-machine determinism).
	FallbackToOS bool
}

// RegistrySnapshotInfo summarizes the state and provenance of a Registry.
type RegistrySnapshotInfo struct {
	Version            string
	TotalEntries       int
	CustomOverrides    int
	ExtensionMappings  int
	CompoundExtensions int
	AliasMappings      int
	FallbackToOS       bool
}

// Registry is an instance-scoped, concurrency-safe media-type and file-extension registry.
// Precedence order:
//  1. Explicit overrides registered via Register(...) ("custom-override")
//  2. Built-in IANA snapshot ("iana-builtin-2026.1")
//  3. Optional OS MIME database fallback (only when RegistryOptions.FallbackToOS == true)
type Registry struct {
	mu           sync.RWMutex
	byEssence    map[string]MetadataEntry
	aliasToCanon map[string]string
	byExt        map[string]string // ".ext" -> canonical essence
	byCompound   map[string]string // ".tar.gz" -> canonical essence
	compoundList []string          // sorted longest-first for deterministic matching
	customCount  int
	fallbackToOS bool
}

var (
	defaultRegOnce sync.Once
	defaultRegInst *Registry
)

// DefaultRegistry returns a concurrency-safe Registry initialized with the built-in IANA snapshot.
// Callers that wish to register custom overrides without affecting other components should call
// DefaultRegistry().Clone() or NewRegistry().
func DefaultRegistry() *Registry {
	defaultRegOnce.Do(func() {
		defaultRegInst = NewRegistry()
	})
	return defaultRegInst
}

// NewRegistry creates an isolated Registry instance.
func NewRegistry(opts ...RegistryOptions) *Registry {
	var o RegistryOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	r := &Registry{
		byEssence:    make(map[string]MetadataEntry, 128),
		aliasToCanon: make(map[string]string, 64),
		byExt:        make(map[string]string, 192),
		byCompound:   make(map[string]string, 16),
		fallbackToOS: o.FallbackToOS,
	}
	if !o.OmitBuiltin {
		for _, entry := range builtinIANAEntries {
			_ = r.registerLocked(entry, false)
		}
	}
	return r
}

// Clone returns an isolated deep copy of r.
func (r *Registry) Clone() *Registry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	cp := &Registry{
		byEssence:    make(map[string]MetadataEntry, len(r.byEssence)),
		aliasToCanon: make(map[string]string, len(r.aliasToCanon)),
		byExt:        make(map[string]string, len(r.byExt)),
		byCompound:   make(map[string]string, len(r.byCompound)),
		compoundList: append([]string(nil), r.compoundList...),
		customCount:  r.customCount,
		fallbackToOS: r.fallbackToOS,
	}
	for k, v := range r.byEssence {
		vCopy := v
		vCopy.Extensions = append([]string(nil), v.Extensions...)
		vCopy.CompoundExtensions = append([]string(nil), v.CompoundExtensions...)
		vCopy.Aliases = append([]string(nil), v.Aliases...)
		cp.byEssence[k] = vCopy
	}
	for k, v := range r.aliasToCanon {
		cp.aliasToCanon[k] = v
	}
	for k, v := range r.byExt {
		cp.byExt[k] = v
	}
	for k, v := range r.byCompound {
		cp.byCompound[k] = v
	}
	return cp
}

// Register adds or overrides a media-type entry in r.
// Explicit registrations take highest precedence over built-in entries and optional OS fallback.
func (r *Registry) Register(entry MetadataEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registerLocked(entry, true)
}

func (r *Registry) registerLocked(entry MetadataEntry, isCustom bool) error {
	mt, err := ParseMediaType(entry.Essence)
	if err != nil {
		return err
	}
	canon := mt.Essence()
	entry.Essence = canon
	if isCustom {
		entry.Source = "custom-override"
		r.customCount++
	} else if entry.Source == "" {
		entry.Source = "iana-builtin-2026.1"
	}

	normExts := make([]string, 0, len(entry.Extensions))
	for _, ext := range entry.Extensions {
		e := normalizeExt(ext)
		if e == "" {
			continue
		}
		normExts = append(normExts, e)
		if isCustom || r.byExt[e] == "" {
			r.byExt[e] = canon
		}
	}
	entry.Extensions = normExts

	normComp := make([]string, 0, len(entry.CompoundExtensions))
	compoundChanged := false
	for _, cext := range entry.CompoundExtensions {
		ce := normalizeExt(cext)
		if ce == "" {
			continue
		}
		normComp = append(normComp, ce)
		if _, exists := r.byCompound[ce]; !exists {
			r.compoundList = append(r.compoundList, ce)
			compoundChanged = true
		}
		if isCustom || r.byCompound[ce] == "" {
			r.byCompound[ce] = canon
		}
	}
	entry.CompoundExtensions = normComp
	if compoundChanged {
		sort.Slice(r.compoundList, func(i, j int) bool {
			if len(r.compoundList[i]) != len(r.compoundList[j]) {
				return len(r.compoundList[i]) > len(r.compoundList[j])
			}
			return r.compoundList[i] < r.compoundList[j]
		})
	}

	normAliases := make([]string, 0, len(entry.Aliases))
	for _, al := range entry.Aliases {
		amt, aerr := ParseMediaType(al)
		if aerr != nil {
			continue
		}
		ae := amt.Essence()
		if ae != canon {
			normAliases = append(normAliases, ae)
			r.aliasToCanon[ae] = canon
		}
	}
	entry.Aliases = normAliases
	r.byEssence[canon] = entry
	return nil
}

func (r *Registry) resolveAliasFast(ess string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if canon, ok := r.aliasToCanon[ess]; ok {
		return canon, true
	}
	return ess, false
}

func (r *Registry) isActiveContentFast(ess string) (bool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if entry, ok := r.byEssence[ess]; ok {
		return entry.ActiveContentRisk, true
	}
	if canon, ok := r.aliasToCanon[ess]; ok {
		if entry, ok2 := r.byEssence[canon]; ok2 {
			return entry.ActiveContentRisk, true
		}
	}
	return false, false
}

func (r *Registry) lookupExtensionEssenceFast(filenameOrExt string) (string, string, bool) {
	clean := strings.TrimSpace(filenameOrExt)
	if slash := strings.LastIndexAny(clean, `/\`); slash >= 0 {
		clean = clean[slash+1:]
	}
	lower := toLowerASCII(clean)
	if lower == "" {
		return "", "", false
	}
	if strings.IndexByte(lower, '.') < 0 {
		lower = "." + lower
	}

	r.mu.RLock()
	for _, comp := range r.compoundList {
		if lower == comp || (len(lower) > len(comp) && strings.HasSuffix(lower, comp)) {
			if canon, ok := r.byCompound[comp]; ok {
				r.mu.RUnlock()
				return canon, comp, true
			}
		}
	}
	lastDot := strings.LastIndexByte(lower, '.')
	if lastDot < 0 {
		r.mu.RUnlock()
		return "", "", false
	}
	ext := lower[lastDot:]
	if canon, ok := r.byExt[ext]; ok {
		r.mu.RUnlock()
		return canon, ext, true
	}
	r.mu.RUnlock()
	return "", "", false
}

// ResolveAlias returns the canonical media-type essence for rawOrEssence and reports whether it was an alias.
func (r *Registry) ResolveAlias(rawOrEssence string) (string, bool) {
	mt, err := ParseMediaType(rawOrEssence)
	if err != nil {
		return "", false
	}
	ess := mt.Essence()
	r.mu.RLock()
	defer r.mu.RUnlock()
	if canon, ok := r.aliasToCanon[ess]; ok {
		return canon, true
	}
	if _, ok := r.byEssence[ess]; ok {
		return ess, false
	}
	return ess, false
}

// LookupMediaType looks up metadata for a media-type string or alias.
func (r *Registry) LookupMediaType(rawOrEssence string) (MetadataEntry, bool) {
	mt, err := ParseMediaType(rawOrEssence)
	if err != nil {
		return MetadataEntry{}, false
	}
	ess := mt.Essence()

	r.mu.RLock()
	if entry, ok := r.byEssence[ess]; ok {
		r.mu.RUnlock()
		return cloneEntry(entry), true
	}
	if canon, ok := r.aliasToCanon[ess]; ok {
		if entry, ok2 := r.byEssence[canon]; ok2 {
			r.mu.RUnlock()
			return cloneEntry(entry), true
		}
	}
	fallback := r.fallbackToOS
	r.mu.RUnlock()

	if fallback {
		if exts, err := stdmime.ExtensionsByType(ess); err == nil && len(exts) > 0 {
			return MetadataEntry{
				Essence:    ess,
				Extensions: exts,
				Category:   Category(mt.Type),
				Source:     "system-os",
			}, true
		}
	}
	return MetadataEntry{}, false
}

// LookupExtension resolves a filename or extension (e.g. "archive.tar.gz", ".tar.gz", "report.PDF", ".pdf")
// to its MetadataEntry and returns the matched extension (e.g. ".tar.gz" or ".pdf").
// Multi-dot compound extensions registered in r are evaluated longest-first before single-dot extensions.
func (r *Registry) LookupExtension(filenameOrExt string) (MetadataEntry, string, bool) {
	clean := strings.TrimSpace(filenameOrExt)
	if slash := strings.LastIndexAny(clean, `/\`); slash >= 0 {
		clean = clean[slash+1:]
	}
	lower := strings.ToLower(clean)
	if lower == "" {
		return MetadataEntry{}, "", false
	}
	if !strings.Contains(lower, ".") {
		lower = "." + lower
	}

	r.mu.RLock()
	// 1. Check compound multi-dot extensions longest-first (e.g. ".tar.gz", ".d.ts", ".min.js")
	for _, comp := range r.compoundList {
		if lower == comp || (len(lower) > len(comp) && strings.HasSuffix(lower, comp)) {
			if canon, ok := r.byCompound[comp]; ok {
				if entry, ok2 := r.byEssence[canon]; ok2 {
					r.mu.RUnlock()
					return cloneEntry(entry), comp, true
				}
			}
		}
	}

	// 2. Check final single-dot extension
	lastDot := strings.LastIndexByte(lower, '.')
	if lastDot < 0 {
		r.mu.RUnlock()
		return MetadataEntry{}, "", false
	}
	ext := lower[lastDot:]
	if canon, ok := r.byExt[ext]; ok {
		if entry, ok2 := r.byEssence[canon]; ok2 {
			r.mu.RUnlock()
			return cloneEntry(entry), ext, true
		}
	}
	fallback := r.fallbackToOS
	r.mu.RUnlock()

	// 3. Optional OS fallback only when explicitly enabled
	if fallback {
		if osType := stdmime.TypeByExtension(ext); osType != "" {
			if mt, err := ParseMediaType(osType); err == nil {
				return MetadataEntry{
					Essence:        mt.Essence(),
					Extensions:     []string{ext},
					DefaultCharset: mt.Charset(),
					Category:       Category(mt.Type),
					Source:         "system-os",
				}, ext, true
			}
		}
	}
	return MetadataEntry{}, "", false
}

// ExtensionsForType returns a copy of all extensions (including compound extensions) registered for rawOrEssence.
func (r *Registry) ExtensionsForType(rawOrEssence string) []string {
	entry, ok := r.LookupMediaType(rawOrEssence)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(entry.Extensions)+len(entry.CompoundExtensions))
	out = append(out, entry.Extensions...)
	out = append(out, entry.CompoundExtensions...)
	return out
}

// SnapshotInfo returns metadata about the Registry's coverage and provenance.
func (r *Registry) SnapshotInfo() RegistrySnapshotInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return RegistrySnapshotInfo{
		Version:            RegistrySnapshotVersion,
		TotalEntries:       len(r.byEssence),
		CustomOverrides:    r.customCount,
		ExtensionMappings:  len(r.byExt),
		CompoundExtensions: len(r.byCompound),
		AliasMappings:      len(r.aliasToCanon),
		FallbackToOS:       r.fallbackToOS,
	}
}

func cloneEntry(e MetadataEntry) MetadataEntry {
	e.Extensions = append([]string(nil), e.Extensions...)
	e.CompoundExtensions = append([]string(nil), e.CompoundExtensions...)
	e.Aliases = append([]string(nil), e.Aliases...)
	return e
}

func normalizeExt(ext string) string {
	e := strings.ToLower(strings.TrimSpace(ext))
	if e == "" || e == "." {
		return ""
	}
	if !strings.HasPrefix(e, ".") {
		e = "." + e
	}
	return e
}

// Built-in deterministic IANA media-type snapshot (zero host OS reliance).
var builtinIANAEntries = []MetadataEntry{
	// Text & Web
	{Essence: "text/plain", Extensions: []string{".txt", ".text", ".log", ".conf", ".ini"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText},
	{Essence: "text/html", Extensions: []string{".html", ".htm", ".shtml"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText, ActiveContentRisk: true},
	{Essence: "text/css", Extensions: []string{".css"}, CompoundExtensions: []string{".min.css"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText},
	{Essence: "text/javascript", Extensions: []string{".js", ".mjs", ".cjs"}, CompoundExtensions: []string{".min.js"}, Aliases: []string{"application/javascript", "application/x-javascript", "text/ecmascript", "application/ecmascript"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText, ActiveContentRisk: true},
	{Essence: "text/csv", Extensions: []string{".csv"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "text/tab-separated-values", Extensions: []string{".tsv"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "text/markdown", Extensions: []string{".md", ".markdown"}, Aliases: []string{"text/x-markdown"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText},
	{Essence: "text/calendar", Extensions: []string{".ics", ".ifb"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "text/vcard", Extensions: []string{".vcf", ".vcard"}, Aliases: []string{"text/x-vcard"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "text/event-stream", Extensions: []string{".sse"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText},
	{Essence: "text/vtt", Extensions: []string{".vtt"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText},
	{Essence: "application/typescript", Extensions: []string{".ts", ".mts", ".cts"}, CompoundExtensions: []string{".d.ts"}, Aliases: []string{"text/typescript", "application/x-typescript"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryText},

	// Structured Data & API Formats
	{Essence: "application/json", Extensions: []string{".json"}, CompoundExtensions: []string{".js.map", ".css.map"}, Aliases: []string{"text/json"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/ld+json", Extensions: []string{".jsonld"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/problem+json", Extensions: []string{".problem.json"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/manifest+json", Extensions: []string{".webmanifest"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/geo+json", Extensions: []string{".geojson"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/x-ndjson", Extensions: []string{".ndjson", ".jsonl"}, Aliases: []string{"application/jsonl", "application/json-seq"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/xml", Extensions: []string{".xml", ".xsl", ".xsd", ".rng"}, Aliases: []string{"text/xml"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData, ActiveContentRisk: true},
	{Essence: "application/xhtml+xml", Extensions: []string{".xhtml", ".xht"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryDocument, ActiveContentRisk: true},
	{Essence: "application/atom+xml", Extensions: []string{".atom"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/rss+xml", Extensions: []string{".rss"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/yaml", Extensions: []string{".yaml", ".yml"}, Aliases: []string{"text/yaml", "text/x-yaml", "application/x-yaml"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/toml", Extensions: []string{".toml"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/cbor", Extensions: []string{".cbor"}, Compressible: false, Category: CategoryData},
	{Essence: "application/protobuf", Extensions: []string{".pb", ".proto"}, Aliases: []string{"application/x-protobuf", "application/vnd.google.protobuf"}, Compressible: false, Category: CategoryData},
	{Essence: "application/graphql", Extensions: []string{".graphql", ".gql"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/sql", Extensions: []string{".sql"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},
	{Essence: "application/wasm", Extensions: []string{".wasm"}, Compressible: true, Category: CategoryApplication, ActiveContentRisk: true},
	{Essence: "application/octet-stream", Extensions: []string{".bin", ".dat", ".so", ".dll", ".exe", ".dmg", ".iso"}, Compressible: false, Category: CategoryApplication},
	{Essence: "application/x-www-form-urlencoded", DefaultCharset: "utf-8", Compressible: true, Category: CategoryData},

	// Documents & Office Containers
	{Essence: "application/pdf", Extensions: []string{".pdf"}, Aliases: []string{"application/x-pdf"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/rtf", Extensions: []string{".rtf"}, Aliases: []string{"text/rtf"}, Compressible: true, Category: CategoryDocument},
	{Essence: "application/epub+zip", Extensions: []string{".epub"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", Extensions: []string{".docx"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Extensions: []string{".xlsx"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.openxmlformats-officedocument.presentationml.presentation", Extensions: []string{".pptx"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.oasis.opendocument.text", Extensions: []string{".odt"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.oasis.opendocument.spreadsheet", Extensions: []string{".ods"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.oasis.opendocument.presentation", Extensions: []string{".odp"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/msword", Extensions: []string{".doc"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.ms-excel", Extensions: []string{".xls"}, Compressible: false, Category: CategoryDocument},
	{Essence: "application/vnd.ms-powerpoint", Extensions: []string{".ppt"}, Compressible: false, Category: CategoryDocument},

	// Images
	{Essence: "image/png", Extensions: []string{".png"}, Aliases: []string{"image/x-png"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/jpeg", Extensions: []string{".jpg", ".jpeg", ".jpe", ".jfif"}, Aliases: []string{"image/pjpeg"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/gif", Extensions: []string{".gif"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/webp", Extensions: []string{".webp"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/avif", Extensions: []string{".avif"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/heic", Extensions: []string{".heic"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/heif", Extensions: []string{".heif"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/svg+xml", Extensions: []string{".svg"}, CompoundExtensions: []string{".svgz"}, DefaultCharset: "utf-8", Compressible: true, Category: CategoryImage, ActiveContentRisk: true},
	{Essence: "image/bmp", Extensions: []string{".bmp", ".dib"}, Aliases: []string{"image/x-bmp", "image/x-ms-bmp"}, Compressible: true, Category: CategoryImage},
	{Essence: "image/vnd.microsoft.icon", Extensions: []string{".ico"}, Aliases: []string{"image/x-icon"}, Compressible: true, Category: CategoryImage},
	{Essence: "image/tiff", Extensions: []string{".tif", ".tiff"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/apng", Extensions: []string{".apng"}, Compressible: false, Category: CategoryImage},
	{Essence: "image/jxl", Extensions: []string{".jxl"}, Compressible: false, Category: CategoryImage},

	// Audio
	{Essence: "audio/mpeg", Extensions: []string{".mp3", ".mpga", ".mp2", ".m2a"}, Aliases: []string{"audio/mp3"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/ogg", Extensions: []string{".ogg", ".oga", ".opus", ".spx"}, Aliases: []string{"application/ogg"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/wav", Extensions: []string{".wav"}, Aliases: []string{"audio/x-wav", "audio/wave"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/flac", Extensions: []string{".flac"}, Aliases: []string{"audio/x-flac"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/aac", Extensions: []string{".aac"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/mp4", Extensions: []string{".m4a", ".mp4a"}, Aliases: []string{"audio/x-m4a"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/webm", Extensions: []string{".weba"}, Compressible: false, Category: CategoryAudio},
	{Essence: "audio/midi", Extensions: []string{".mid", ".midi", ".kar"}, Aliases: []string{"audio/x-midi"}, Compressible: true, Category: CategoryAudio},

	// Video
	{Essence: "video/mp4", Extensions: []string{".mp4", ".m4v", ".mp4v"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/webm", Extensions: []string{".webm"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/ogg", Extensions: []string{".ogv"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/x-matroska", Extensions: []string{".mkv", ".mk3d", ".mks"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/quicktime", Extensions: []string{".mov", ".qt"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/x-msvideo", Extensions: []string{".avi"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/mpeg", Extensions: []string{".mpeg", ".mpg", ".mpe"}, Compressible: false, Category: CategoryVideo},
	{Essence: "video/mp2t", Extensions: []string{".m2ts", ".mts"}, Compressible: false, Category: CategoryVideo},

	// Fonts
	{Essence: "font/woff2", Extensions: []string{".woff2"}, Aliases: []string{"application/font-woff2"}, Compressible: false, Category: CategoryFont},
	{Essence: "font/woff", Extensions: []string{".woff"}, Aliases: []string{"application/font-woff"}, Compressible: false, Category: CategoryFont},
	{Essence: "font/ttf", Extensions: []string{".ttf"}, Aliases: []string{"application/x-font-ttf", "application/x-font-truetype"}, Compressible: true, Category: CategoryFont},
	{Essence: "font/otf", Extensions: []string{".otf"}, Aliases: []string{"application/x-font-opentype"}, Compressible: true, Category: CategoryFont},
	{Essence: "application/vnd.ms-fontobject", Extensions: []string{".eot"}, Compressible: true, Category: CategoryFont},

	// Archives, Compression & Databases
	{Essence: "application/zip", Extensions: []string{".zip"}, Aliases: []string{"application/x-zip-compressed"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/java-archive", Extensions: []string{".jar", ".war", ".ear"}, Compressible: false, Category: CategoryArchive, ActiveContentRisk: true},
	{Essence: "application/gzip", Extensions: []string{".gz", ".tgz"}, CompoundExtensions: []string{".tar.gz"}, Aliases: []string{"application/x-gzip", "application/x-tgz"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/x-bzip2", Extensions: []string{".bz2", ".tbz2"}, CompoundExtensions: []string{".tar.bz2"}, Aliases: []string{"application/bzip2"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/x-xz", Extensions: []string{".xz", ".txz"}, CompoundExtensions: []string{".tar.xz"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/zstd", Extensions: []string{".zst", ".tzst"}, CompoundExtensions: []string{".tar.zst"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/x-tar", Extensions: []string{".tar"}, Aliases: []string{"application/tar"}, Compressible: true, Category: CategoryArchive},
	{Essence: "application/x-7z-compressed", Extensions: []string{".7z"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/vnd.rar", Extensions: []string{".rar"}, Aliases: []string{"application/x-rar-compressed"}, Compressible: false, Category: CategoryArchive},
	{Essence: "application/vnd.sqlite3", Extensions: []string{".sqlite", ".sqlite3", ".db"}, Aliases: []string{"application/x-sqlite3"}, Compressible: true, Category: CategoryData},

	// Multipart & Message
	{Essence: "multipart/form-data", Category: CategoryMultipart},
	{Essence: "multipart/mixed", Category: CategoryMultipart},
	{Essence: "multipart/alternative", Category: CategoryMultipart},
	{Essence: "multipart/related", Category: CategoryMultipart},
	{Essence: "multipart/digest", Category: CategoryMultipart},
	{Essence: "multipart/report", Category: CategoryMultipart},
	{Essence: "message/rfc822", Extensions: []string{".eml", ".mime"}, Category: CategoryMessage},
	{Essence: "message/delivery-status", Category: CategoryMessage},
	{Essence: "message/feedback-report", Category: CategoryMessage},
}
