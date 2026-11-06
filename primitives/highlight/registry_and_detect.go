package highlight

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// LanguageTokenizer tokenizes a valid UTF-8 source string into a contiguous slice of Tokens.
//
// Extension Contract & Trust Model:
//
// Custom LanguageTokenizer implementations are application-provided code executed in-process.
// While the extension code itself runs with the caller's process privileges, rawgo-code-highlighter
// treats the returned []Token stream as untrusted structural data: before rendering or returning
// results, Highlighter validates that every Token has a valid TokenKind, that byte spans are
// contiguous and non-overlapping from 0 to len(source), and that all values are strictly HTML-escaped
// during rendering.
type LanguageTokenizer interface {
	Tokenize(ctx context.Context, source string, limits Limits) ([]Token, error)
}

// LanguageTokenizerFunc adapts an ordinary function to the LanguageTokenizer interface.
type LanguageTokenizerFunc func(ctx context.Context, source string, limits Limits) ([]Token, error)

// Tokenize calls f(ctx, source, limits).
func (f LanguageTokenizerFunc) Tokenize(ctx context.Context, source string, limits Limits) ([]Token, error) {
	return f(ctx, source, limits)
}

// LanguageSpec describes a registered language, its aliases, filename hints, and tokenizer.
type LanguageSpec struct {
	// Name is the canonical lowercase language identifier (e.g., "go", "html", "javascript").
	Name string `json:"name"`
	// DisplayName is the human-readable badge label (e.g., "Go", "HTML", "JavaScript").
	DisplayName string `json:"display_name"`
	// Aliases lists alternative identifiers (e.g., []string{"golang"} for "go").
	Aliases []string `json:"aliases,omitempty"`
	// Extensions lists file extensions including leading dot (e.g., []string{".go"}).
	Extensions []string `json:"extensions,omitempty"`
	// Filenames lists exact basename matches (e.g., []string{"go.mod", ".bashrc"}).
	Filenames []string `json:"filenames,omitempty"`
	// Tokenizer performs lexical analysis for the language.
	Tokenizer LanguageTokenizer `json:"-"`
}

// DetectionMethod describes how a language was selected.
type DetectionMethod string

const (
	DetectMethodExplicit  DetectionMethod = "explicit"
	DetectMethodFilename  DetectionMethod = "filename"
	DetectMethodShebang   DetectionMethod = "shebang"
	DetectMethodHeuristic DetectionMethod = "heuristic"
	DetectMethodFallback  DetectionMethod = "fallback"
)

// DetectionConfidence quantifies certainty when selecting or inferring a language.
type DetectionConfidence string

const (
	ConfidenceNone   DetectionConfidence = "none"
	ConfidenceLow    DetectionConfidence = "low"
	ConfidenceMedium DetectionConfidence = "medium"
	ConfidenceHigh   DetectionConfidence = "high"
	ConfidenceExact  DetectionConfidence = "exact"
)

// DetectionResult reports how a language was chosen and whether heuristic uncertainty applies.
type DetectionResult struct {
	Language   string              `json:"language"`
	Method     DetectionMethod     `json:"method"`
	Confidence DetectionConfidence `json:"confidence"`
	Reason     string              `json:"reason"`
	Uncertain  bool                `json:"uncertain"`
}

// Registry stores language specifications and resolves aliases, filenames, and heuristic detection.
// A Registry is safe for concurrent use by multiple goroutines.
type Registry struct {
	mu        sync.RWMutex
	byName    map[string]LanguageSpec
	byAlias   map[string]string
	byExt     map[string]string
	byFile    map[string]string
	canonical []string
}

// NewRegistry creates an empty language registry.
// Use NewDefaultRegistry() for a registry pre-populated with RawGo's built-in languages.
func NewRegistry() *Registry {
	return &Registry{
		byName:  make(map[string]LanguageSpec),
		byAlias: make(map[string]string),
		byExt:   make(map[string]string),
		byFile:  make(map[string]string),
	}
}

// NewDefaultRegistry returns a new Registry populated with the built-in first-release languages:
// Go, HTML (including embedded JS/CSS and RawGo Blade), CSS, JavaScript, JSON/JSONC, Shell, SQL, and Plain Text.
func NewDefaultRegistry() *Registry {
	r := NewRegistry()
	for _, spec := range builtinLanguageSpecs() {
		_ = r.RegisterLanguage(spec)
	}
	return r
}

func normalizeIdentifier(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "language-")
	s = strings.TrimPrefix(s, "lang-")
	return s
}

// RegisterLanguage registers or updates a LanguageSpec in the registry.
func (r *Registry) RegisterLanguage(spec LanguageSpec) error {
	name := normalizeIdentifier(spec.Name)
	if name == "" || !isSafeIdentifier(name) {
		return fmt.Errorf("%w: invalid canonical language name %q", ErrInvalidExtension, spec.Name)
	}
	if spec.Tokenizer == nil {
		return fmt.Errorf("%w: nil Tokenizer for language %q", ErrInvalidExtension, name)
	}
	if strings.TrimSpace(spec.DisplayName) == "" {
		spec.DisplayName = strings.ToUpper(name[:1]) + name[1:]
	}
	spec.Name = name

	normAliases := make([]string, 0, len(spec.Aliases))
	for _, a := range spec.Aliases {
		na := normalizeIdentifier(a)
		if na == "" || !isSafeIdentifier(na) {
			return fmt.Errorf("%w: invalid alias %q for language %q", ErrInvalidExtension, a, name)
		}
		normAliases = append(normAliases, na)
	}
	spec.Aliases = normAliases

	normExts := make([]string, 0, len(spec.Extensions))
	for _, ext := range spec.Extensions {
		ne := strings.ToLower(strings.TrimSpace(ext))
		if ne == "" {
			continue
		}
		if !strings.HasPrefix(ne, ".") {
			ne = "." + ne
		}
		normExts = append(normExts, ne)
	}
	spec.Extensions = normExts

	normFiles := make([]string, 0, len(spec.Filenames))
	for _, fn := range spec.Filenames {
		nf := strings.ToLower(strings.TrimSpace(fn))
		if nf != "" {
			normFiles = append(normFiles, nf)
		}
	}
	spec.Filenames = normFiles

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.byName[name]; !exists {
		r.canonical = append(r.canonical, name)
		sort.Strings(r.canonical)
	}
	r.byName[name] = spec
	r.byAlias[name] = name
	for _, a := range spec.Aliases {
		r.byAlias[a] = name
	}
	for _, ext := range spec.Extensions {
		r.byExt[ext] = name
	}
	for _, fn := range spec.Filenames {
		r.byFile[fn] = name
	}
	return nil
}

func isSafeIdentifier(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '+' || c == '#') {
			return false
		}
	}
	return true
}

// Resolve looks up a LanguageSpec by canonical name or alias.
func (r *Registry) Resolve(nameOrAlias string) (LanguageSpec, bool) {
	key := normalizeIdentifier(nameOrAlias)
	if key == "" {
		return LanguageSpec{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	canon, ok := r.byAlias[key]
	if !ok {
		return LanguageSpec{}, false
	}
	spec, ok := r.byName[canon]
	return spec, ok
}

// DetectByFilename resolves a LanguageSpec from a filename or path using exact basename matches first,
// compound extensions (e.g. ".blade.html", ".tmpl.html") second, and file extension third.
func (r *Registry) DetectByFilename(filename string) (LanguageSpec, bool) {
	trimmed := strings.TrimSpace(filename)
	if trimmed == "" {
		return LanguageSpec{}, false
	}
	base := strings.ToLower(filepath.Base(trimmed))

	r.mu.RLock()
	defer r.mu.RUnlock()

	if canon, ok := r.byFile[base]; ok {
		if spec, exists := r.byName[canon]; exists {
			return spec, true
		}
	}
	// Check compound extensions such as .blade.html or .html.tmpl
	if strings.HasSuffix(base, ".blade.html") || strings.HasSuffix(base, ".rawgo.html") || strings.HasSuffix(base, ".tmpl.html") {
		if spec, exists := r.byName["html"]; exists {
			return spec, true
		}
	}
	ext := strings.ToLower(filepath.Ext(base))
	if ext != "" {
		if canon, ok := r.byExt[ext]; ok {
			if spec, exists := r.byName[canon]; exists {
				return spec, true
			}
		}
	}
	return LanguageSpec{}, false
}

// Languages returns all registered LanguageSpecs sorted by canonical name.
func (r *Registry) Languages() []LanguageSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]LanguageSpec, 0, len(r.canonical))
	for _, name := range r.canonical {
		out = append(out, r.byName[name])
	}
	return out
}

// DetectLanguage performs bounded, transparent content-based language detection on up to maxBytes of source.
// When content is ambiguous, it reports Uncertain: true or falls back to "text".
func (r *Registry) DetectLanguage(source string, maxBytes int) DetectionResult {
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDetectBytes
	}
	sample := source
	if len(sample) > maxBytes {
		sample = sample[:maxBytes]
	}
	trimmed := strings.TrimSpace(sample)
	if trimmed == "" {
		return DetectionResult{
			Language:   "text",
			Method:     DetectMethodFallback,
			Confidence: ConfidenceNone,
			Reason:     "empty input",
			Uncertain:  true,
		}
	}

	// 1. Check shebang on first line.
	firstLine := sample
	if nl := strings.IndexByte(sample, '\n'); nl >= 0 {
		firstLine = sample[:nl]
	}
	if strings.HasPrefix(firstLine, "#!") {
		lowerFirst := strings.ToLower(firstLine)
		switch {
		case strings.Contains(lowerFirst, "sh") || strings.Contains(lowerFirst, "bash") || strings.Contains(lowerFirst, "zsh"):
			return DetectionResult{
				Language:   "sh",
				Method:     DetectMethodShebang,
				Confidence: ConfidenceHigh,
				Reason:     "shebang line indicates shell interpreter",
				Uncertain:  false,
			}
		case strings.Contains(lowerFirst, "node") || strings.Contains(lowerFirst, "deno") || strings.Contains(lowerFirst, "bun"):
			return DetectionResult{
				Language:   "javascript",
				Method:     DetectMethodShebang,
				Confidence: ConfidenceHigh,
				Reason:     "shebang line indicates JavaScript runtime",
				Uncertain:  false,
			}
		}
	}

	// 2. Check strong structural signatures.
	lowerTrimmed := strings.ToLower(trimmed)
	if strings.HasPrefix(lowerTrimmed, "<!doctype html") || strings.HasPrefix(lowerTrimmed, "<html") {
		return DetectionResult{
			Language:   "html",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceHigh,
			Reason:     "HTML document root signature",
			Uncertain:  false,
		}
	}

	// Go package / import / func signature
	if hasLinePrefix(trimmed, "package ") || (strings.Contains(trimmed, "func ") && strings.Contains(trimmed, ":=")) {
		return DetectionResult{
			Language:   "go",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceHigh,
			Reason:     "Go package declaration or func/short-var syntax",
			Uncertain:  false,
		}
	}

	// JSON object or array signature
	if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") && strings.Contains(trimmed, `":`)) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") && strings.Contains(trimmed, `":`)) {
		if !strings.Contains(trimmed, "function") && !strings.Contains(trimmed, "const ") && !strings.Contains(trimmed, "let ") {
			return DetectionResult{
				Language:   "json",
				Method:     DetectMethodHeuristic,
				Confidence: ConfidenceMedium,
				Reason:     "JSON object/array delimiter and quoted key signature",
				Uncertain:  true,
			}
		}
	}

	// SQL statement signature
	if hasSQLSignature(lowerTrimmed) {
		return DetectionResult{
			Language:   "sql",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceMedium,
			Reason:     "SQL statement keyword signature",
			Uncertain:  true,
		}
	}

	// HTML fragment signature
	if strings.HasPrefix(trimmed, "<") && strings.Contains(trimmed, ">") &&
		(strings.Contains(lowerTrimmed, "</") || strings.Contains(lowerTrimmed, "/>") || strings.Contains(lowerTrimmed, "@if(")) {
		return DetectionResult{
			Language:   "html",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceMedium,
			Reason:     "HTML tag markup signature",
			Uncertain:  true,
		}
	}

	// CSS stylesheet signature
	if (strings.HasPrefix(lowerTrimmed, ":root") || strings.HasPrefix(lowerTrimmed, "@media") ||
		strings.HasPrefix(lowerTrimmed, "@supports") || strings.HasPrefix(lowerTrimmed, "@layer")) ||
		(strings.Contains(trimmed, "{") && strings.Contains(trimmed, "}") &&
			(strings.Contains(lowerTrimmed, "color:") || strings.Contains(lowerTrimmed, "display:") ||
				strings.Contains(lowerTrimmed, "background:") || strings.Contains(lowerTrimmed, "--"))) {
		return DetectionResult{
			Language:   "css",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceMedium,
			Reason:     "CSS rule/at-rule and property declaration signature",
			Uncertain:  true,
		}
	}

	// JavaScript signature
	if strings.Contains(trimmed, "const ") || strings.Contains(trimmed, "let ") ||
		strings.Contains(trimmed, "export ") || strings.Contains(trimmed, "function ") ||
		strings.Contains(trimmed, "=>") || strings.Contains(trimmed, "document.") ||
		strings.Contains(trimmed, "console.log") {
		return DetectionResult{
			Language:   "javascript",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceMedium,
			Reason:     "JavaScript lexical keyword/API signature",
			Uncertain:  true,
		}
	}

	// Shell command signature
	if hasLinePrefix(trimmed, "export ") || hasLinePrefix(trimmed, "set -e") ||
		hasLinePrefix(trimmed, "go test ") || hasLinePrefix(trimmed, "go build ") ||
		hasLinePrefix(trimmed, "curl ") || strings.Contains(trimmed, " && ") {
		return DetectionResult{
			Language:   "sh",
			Method:     DetectMethodHeuristic,
			Confidence: ConfidenceLow,
			Reason:     "shell command pipeline signature",
			Uncertain:  true,
		}
	}

	return DetectionResult{
		Language:   "text",
		Method:     DetectMethodFallback,
		Confidence: ConfidenceNone,
		Reason:     "no confident language signature matched; using plain text fallback",
		Uncertain:  true,
	}
}

func hasLinePrefix(s, prefix string) bool {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func hasSQLSignature(lower string) bool {
	prefixes := []string{
		"select ", "insert into ", "update ", "delete from ",
		"create table ", "alter table ", "drop table ", "with ", "begin;",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) || strings.Contains(lower, "\n"+p) {
			return true
		}
	}
	return false
}

func builtinLanguageSpecs() []LanguageSpec {
	return []LanguageSpec{
		{
			Name:        "go",
			DisplayName: "Go",
			Aliases:     []string{"golang"},
			Extensions:  []string{".go"},
			Filenames:   []string{"go.mod", "go.sum", "go.work"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeGo),
		},
		{
			Name:        "html",
			DisplayName: "HTML",
			Aliases:     []string{"htm", "xhtml", "blade", "rawgo-blade", "tmpl"},
			Extensions:  []string{".html", ".htm", ".tmpl", ".blade"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeHTML),
		},
		{
			Name:        "css",
			DisplayName: "CSS",
			Aliases:     []string{"stylesheet", "styles"},
			Extensions:  []string{".css"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeCSS),
		},
		{
			Name:        "javascript",
			DisplayName: "JavaScript",
			Aliases:     []string{"js", "mjs", "cjs", "esm", "ecmascript"},
			Extensions:  []string{".js", ".mjs", ".cjs"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeJavaScript),
		},
		{
			Name:        "json",
			DisplayName: "JSON",
			Aliases:     []string{"jsonc", "webmanifest"},
			Extensions:  []string{".json", ".jsonc", ".webmanifest"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeJSON),
		},
		{
			Name:        "sh",
			DisplayName: "Shell",
			Aliases:     []string{"bash", "zsh", "shell", "console", "terminal"},
			Extensions:  []string{".sh", ".bash", ".zsh"},
			Filenames:   []string{".bashrc", ".zshrc", ".profile", "dockerfile", "makefile"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeShell),
		},
		{
			Name:        "sql",
			DisplayName: "SQL",
			Aliases:     []string{"postgres", "postgresql", "mysql", "sqlite", "sqlite3"},
			Extensions:  []string{".sql"},
			Tokenizer:   LanguageTokenizerFunc(tokenizeSQL),
		},
		{
			Name:        "text",
			DisplayName: "Plain Text",
			Aliases:     []string{"plaintext", "txt", "raw", "none", "plain"},
			Extensions:  []string{".txt", ".text"},
			Tokenizer:   LanguageTokenizerFunc(tokenizePlainText),
		},
	}
}

// Highlighter coordinates language resolution, tokenization, validation, and HTML rendering.
// A Highlighter is safe for concurrent use by multiple goroutines.
type Highlighter struct {
	registry *Registry
	limits   Limits
}

// NewHighlighter creates a Highlighter with the provided Registry (or NewDefaultRegistry() if nil)
// and DefaultLimits().
func NewHighlighter(registry *Registry) *Highlighter {
	if registry == nil {
		registry = NewDefaultRegistry()
	}
	return &Highlighter{
		registry: registry,
		limits:   DefaultLimits(),
	}
}

// WithLimits returns a shallow copy of h configured with the given default Limits.
func (h *Highlighter) WithLimits(limits Limits) *Highlighter {
	cp := *h
	cp.limits = limits.withDefaults()
	return &cp
}

// Registry returns the underlying language Registry.
func (h *Highlighter) Registry() *Registry {
	return h.registry
}

// RegisterLanguage registers a custom language specification on the Highlighter's registry.
func (h *Highlighter) RegisterLanguage(spec LanguageSpec) error {
	return h.registry.RegisterLanguage(spec)
}

// ResolveOptionsLanguage determines the LanguageSpec and DetectionResult for the given Options and source.
func (h *Highlighter) ResolveOptionsLanguage(source string, opts Options, limits Limits) (LanguageSpec, DetectionResult, bool, error) {
	req := strings.TrimSpace(opts.Language)
	if req != "" {
		if spec, ok := h.registry.Resolve(req); ok {
			return spec, DetectionResult{
				Language:   spec.Name,
				Method:     DetectMethodExplicit,
				Confidence: ConfidenceExact,
				Reason:     "explicit language matched registered specification",
				Uncertain:  false,
			}, false, nil
		}
		if opts.StrictLanguage {
			return LanguageSpec{}, DetectionResult{}, false, fmt.Errorf("%w: %q", ErrUnknownLanguage, req)
		}
		textSpec, _ := h.registry.Resolve("text")
		return textSpec, DetectionResult{
			Language:   "text",
			Method:     DetectMethodFallback,
			Confidence: ConfidenceNone,
			Reason:     fmt.Sprintf("unknown language %q; fell back to plain text", req),
			Uncertain:  true,
		}, true, nil
	}

	if strings.TrimSpace(opts.Filename) != "" {
		if spec, ok := h.registry.DetectByFilename(opts.Filename); ok {
			return spec, DetectionResult{
				Language:   spec.Name,
				Method:     DetectMethodFilename,
				Confidence: ConfidenceHigh,
				Reason:     "resolved from filename hint",
				Uncertain:  false,
			}, false, nil
		}
	}

	if opts.AllowContentDetection {
		det := h.registry.DetectLanguage(source, limits.MaxDetectBytes)
		if spec, ok := h.registry.Resolve(det.Language); ok {
			return spec, det, det.Method == DetectMethodFallback, nil
		}
	}

	textSpec, _ := h.registry.Resolve("text")
	return textSpec, DetectionResult{
		Language:   "text",
		Method:     DetectMethodFallback,
		Confidence: ConfidenceNone,
		Reason:     "no explicit language or filename match; using plain text fallback",
		Uncertain:  true,
	}, true, nil
}

// Tokenize performs lexical analysis on source using the configured Options and returns a validated TokenizeResult.
func (h *Highlighter) Tokenize(ctx context.Context, source string, opts Options) (*TokenizeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	limits := h.limits
	if opts.Limits != (Limits{}) {
		limits = opts.Limits.withDefaults()
	}

	normSource, replaced, err := prepareSource(source, opts.InvalidUTF8Policy, limits)
	if err != nil {
		return nil, err
	}

	spec, det, fallbackUsed, err := h.ResolveOptionsLanguage(normSource, opts, limits)
	if err != nil {
		return nil, err
	}

	if len(normSource) == 0 {
		return &TokenizeResult{
			Language:            spec.Name,
			RequestedLanguage:   opts.Language,
			Detection:           det,
			NormalizedSource:    "",
			InvalidUTF8Replaced: replaced,
			FallbackUsed:        fallbackUsed,
			LineCount:           1,
			Tokens:              nil,
		}, nil
	}

	rawTokens, err := spec.Tokenizer.Tokenize(ctx, normSource, limits)
	if err != nil {
		return nil, err
	}

	tokens, lineCount, err := populateTokenCoordinates(normSource, rawTokens, spec.Name, limits)
	if err != nil {
		return nil, err
	}

	return &TokenizeResult{
		Language:            spec.Name,
		RequestedLanguage:   opts.Language,
		Detection:           det,
		NormalizedSource:    normSource,
		InvalidUTF8Replaced: replaced,
		FallbackUsed:        fallbackUsed,
		LineCount:           lineCount,
		Tokens:              tokens,
	}, nil
}

// tokenEmitter is an internal helper for building contiguous, non-overlapping token streams
// while respecting context cancellation and Limits.MaxTokens.
type tokenEmitter struct {
	ctx      context.Context
	source   string
	lang     string
	limits   Limits
	tokens   []Token
	lastByte int
}

func newTokenEmitter(ctx context.Context, source, lang string, limits Limits) *tokenEmitter {
	limits = limits.withDefaults()
	capHint := len(source)/6 + 8
	if capHint > 4096 {
		capHint = 4096
	}
	return &tokenEmitter{
		ctx:    ctx,
		source: source,
		lang:   lang,
		limits: limits,
		tokens: make([]Token, 0, capHint),
	}
}

func (e *tokenEmitter) emit(kind TokenKind, start, end int) error {
	return e.emitWithLang(kind, start, end, e.lang)
}

func (e *tokenEmitter) emitWithLang(kind TokenKind, start, end int, lang string) error {
	if start >= end {
		return nil
	}
	if (len(e.tokens) & 63) == 0 {
		if err := e.ctx.Err(); err != nil {
			return err
		}
	}
	if start > e.lastByte {
		// Fill any gap as plain text/whitespace so contiguous coverage is guaranteed.
		if err := e.appendMerged(TokenText, e.lastByte, start, e.lang); err != nil {
			return err
		}
	}
	return e.appendMerged(kind, start, end, lang)
}

func (e *tokenEmitter) appendMerged(kind TokenKind, start, end int, lang string) error {
	if n := len(e.tokens); n > 0 {
		prev := &e.tokens[n-1]
		if prev.Kind == kind && prev.Language == lang && prev.EndByte == start &&
			(kind == TokenWhitespace || kind == TokenText || kind == TokenComment) {
			prev.EndByte = end
			prev.Value = e.source[prev.StartByte:end]
			e.lastByte = end
			return nil
		}
	}
	if len(e.tokens)+1 > e.limits.MaxTokens {
		return fmt.Errorf("%w: exceeded %d tokens", ErrTokenLimitExceeded, e.limits.MaxTokens)
	}
	e.tokens = append(e.tokens, Token{
		Kind:      kind,
		Value:     e.source[start:end],
		Language:  lang,
		StartByte: start,
		EndByte:   end,
	})
	e.lastByte = end
	return nil
}

func (e *tokenEmitter) finish() ([]Token, error) {
	if e.lastByte < len(e.source) {
		if err := e.appendMerged(TokenText, e.lastByte, len(e.source), e.lang); err != nil {
			return nil, err
		}
	}
	return e.tokens, nil
}

func tokenizePlainText(ctx context.Context, source string, limits Limits) ([]Token, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(source) == 0 {
		return nil, nil
	}
	return []Token{
		{
			Kind:      TokenText,
			Value:     source,
			Language:  "text",
			StartByte: 0,
			EndByte:   len(source),
		},
	}, nil
}

var (
	defaultHighlighterOnce sync.Once
	defaultHighlighterInst *Highlighter
)

func defaultHighlighter() *Highlighter {
	defaultHighlighterOnce.Do(func() {
		defaultHighlighterInst = NewHighlighter(NewDefaultRegistry())
	})
	return defaultHighlighterInst
}

// Tokenize tokenizes source using the default built-in Highlighter.
func Tokenize(ctx context.Context, source string, opts Options) (*TokenizeResult, error) {
	return defaultHighlighter().Tokenize(ctx, source, opts)
}

// DetectLanguage performs bounded content-based detection using the default built-in Registry.
func DetectLanguage(source string) DetectionResult {
	return defaultHighlighter().Registry().DetectLanguage(source, DefaultLimits().MaxDetectBytes)
}

// DetectByFilename resolves a language specification from a filename using the default built-in Registry.
func DetectByFilename(filename string) (LanguageSpec, bool) {
	return defaultHighlighter().Registry().DetectByFilename(filename)
}

// SupportedLanguages returns the list of built-in LanguageSpecs sorted by canonical name.
func SupportedLanguages() []LanguageSpec {
	return defaultHighlighter().Registry().Languages()
}
