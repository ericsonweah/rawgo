package editor

import (
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// TokenKind classifies a lexical token for syntax highlighting and lexical assistance.
type TokenKind string

const (
	TokenPlain       TokenKind = "plain"
	TokenKeyword     TokenKind = "keyword"
	TokenType        TokenKind = "type"
	TokenString      TokenKind = "string"
	TokenNumber      TokenKind = "number"
	TokenComment     TokenKind = "comment"
	TokenFunction    TokenKind = "function"
	TokenOperator    TokenKind = "operator"
	TokenPunctuation TokenKind = "punctuation"
	TokenTag         TokenKind = "tag"
	TokenAttribute   TokenKind = "attribute"
	TokenHeading     TokenKind = "heading"
)

// Token represents a single lexical token within a line or buffer.
type Token struct {
	Kind  TokenKind `json:"kind"`
	Text  string    `json:"text"`
	Start int       `json:"start"` // Rune offset
	End   int       `json:"end"`   // Exclusive rune offset
}

// DiagnosticSeverity indicates the severity of an editor diagnostic.
type DiagnosticSeverity string

const (
	SeverityError   DiagnosticSeverity = "error"
	SeverityWarning DiagnosticSeverity = "warning"
	SeverityInfo    DiagnosticSeverity = "info"
)

// Diagnostic represents a lexical, structural, or extension-provided diagnostic on a document.
type Diagnostic struct {
	Line     int                `json:"line"`   // 1-based line
	Column   int                `json:"column"` // 1-based column
	Message  string             `json:"message"`
	Severity DiagnosticSeverity `json:"severity"`
	Source   string             `json:"source"` // e.g. "lexical-brackets", "json-syntax", or custom provider name
}

// CompletionItem represents a lexical or extension-provided completion suggestion.
type CompletionItem struct {
	Label      string `json:"label"`
	Kind       string `json:"kind"` // "keyword", "type", "snippet", "symbol"
	InsertText string `json:"insertText"`
	Detail     string `json:"detail,omitempty"`
}

// LanguageSpec defines lexical rules and keyword tables for a language.
type LanguageSpec struct {
	ID                string            `json:"id"`
	Aliases           []string          `json:"aliases,omitempty"`
	Keywords          []string          `json:"keywords"`
	Types             []string          `json:"types,omitempty"`
	Builtins          []string          `json:"builtins,omitempty"`
	LineComment       string            `json:"lineComment,omitempty"`
	BlockCommentStart string            `json:"blockCommentStart,omitempty"`
	BlockCommentEnd   string            `json:"blockCommentEnd,omitempty"`
	Snippets          map[string]string `json:"snippets,omitempty"`
}

// DiagnosticProvider allows applications to attach semantic or domain-specific diagnostics.
type DiagnosticProvider func(language, content string) []Diagnostic

// CommandSpec defines a configurable editor command or keybinding metadata entry.
type CommandSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Keybinding  string `json:"keybinding,omitempty"` // e.g. "Mod-B", "Mod-Shift-F"
	Category    string `json:"category,omitempty"`
	Description string `json:"description,omitempty"`
}

// ThemeSpec defines a custom CSS variable theme for the editor.
type ThemeSpec struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`
	Dark      bool              `json:"dark"`
	Variables map[string]string `json:"variables"`
}

// ToolbarItemSpec defines a toolbar control for Markdown or Rich-Text authoring.
type ToolbarItemSpec struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Command string `json:"command"`
	Icon    string `json:"icon,omitempty"`
	Modes   []Mode `json:"modes,omitempty"`
	Group   string `json:"group,omitempty"`
}

// ExtensionRegistry stores built-in and application-registered language definitions,
// diagnostic providers, commands, themes, and toolbar items.
type ExtensionRegistry struct {
	mu          sync.RWMutex
	languages   map[string]LanguageSpec
	aliases     map[string]string
	diagnostics map[string]DiagnosticProvider
	commands    map[string]CommandSpec
	themes      map[string]ThemeSpec
	toolbar     []ToolbarItemSpec
}

// NewExtensionRegistry creates an ExtensionRegistry pre-populated with RawGo's built-in
// languages, commands, themes, and toolbar items.
func NewExtensionRegistry() *ExtensionRegistry {
	r := &ExtensionRegistry{
		languages:   make(map[string]LanguageSpec),
		aliases:     make(map[string]string),
		diagnostics: make(map[string]DiagnosticProvider),
		commands:    make(map[string]CommandSpec),
		themes:      make(map[string]ThemeSpec),
	}
	for _, spec := range builtinLanguages() {
		r.RegisterLanguage(spec)
	}
	for _, cmd := range builtinCommands() {
		r.RegisterCommand(cmd)
	}
	for _, th := range builtinThemes() {
		r.RegisterTheme(th)
	}
	r.toolbar = builtinToolbarItems()
	return r
}

var defaultRegistry = NewExtensionRegistry()

// DefaultRegistry returns the package-level default ExtensionRegistry.
func DefaultRegistry() *ExtensionRegistry {
	return defaultRegistry
}

// RegisterLanguage adds or replaces a LanguageSpec in the registry.
func (r *ExtensionRegistry) RegisterLanguage(spec LanguageSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := strings.ToLower(strings.TrimSpace(spec.ID))
	if id == "" {
		return
	}
	spec.ID = id
	r.languages[id] = spec
	r.aliases[id] = id
	for _, alias := range spec.Aliases {
		a := strings.ToLower(strings.TrimSpace(alias))
		if a != "" {
			r.aliases[a] = id
		}
	}
}

// LookupLanguage resolves a language ID or alias (e.g. "golang" -> "go", "ts" -> "javascript").
func (r *ExtensionRegistry) LookupLanguage(lang string) (LanguageSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := strings.ToLower(strings.TrimSpace(lang))
	if canon, ok := r.aliases[key]; ok {
		spec, exists := r.languages[canon]
		return spec, exists
	}
	return LanguageSpec{}, false
}

// SupportedLanguages returns the sorted list of canonical language IDs.
func (r *ExtensionRegistry) SupportedLanguages() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.languages))
	for id := range r.languages {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// RegisterDiagnosticProvider registers a named custom diagnostic provider.
// It returns an unregister function for deterministic extension cleanup.
func (r *ExtensionRegistry) RegisterDiagnosticProvider(name string, provider DiagnosticProvider) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.diagnostics[name] = provider
	return func() {
		r.mu.Lock()
		delete(r.diagnostics, name)
		r.mu.Unlock()
	}
}

// RegisterCommand registers a configurable command specification.
func (r *ExtensionRegistry) RegisterCommand(cmd CommandSpec) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands[cmd.ID] = cmd
	return func() {
		r.mu.Lock()
		delete(r.commands, cmd.ID)
		r.mu.Unlock()
	}
}

// Commands returns all registered command specifications sorted by ID.
func (r *ExtensionRegistry) Commands() []CommandSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]CommandSpec, 0, len(r.commands))
	for _, c := range r.commands {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RegisterTheme registers a custom editor theme.
func (r *ExtensionRegistry) RegisterTheme(theme ThemeSpec) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.themes[theme.ID] = theme
	return func() {
		r.mu.Lock()
		delete(r.themes, theme.ID)
		r.mu.Unlock()
	}
}

// Themes returns all registered themes sorted by ID.
func (r *ExtensionRegistry) Themes() []ThemeSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ThemeSpec, 0, len(r.themes))
	for _, t := range r.themes {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RegisterToolbarItem appends a custom toolbar item specification.
func (r *ExtensionRegistry) RegisterToolbarItem(item ToolbarItemSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.toolbar = append(r.toolbar, item)
}

// ToolbarItems returns a copy of the registered toolbar items.
func (r *ExtensionRegistry) ToolbarItems() []ToolbarItemSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]ToolbarItemSpec(nil), r.toolbar...)
}

func builtinLanguages() []LanguageSpec {
	return []LanguageSpec{
		{
			ID:      "go",
			Aliases: []string{"golang"},
			Keywords: []string{
				"break", "case", "chan", "const", "continue", "default", "defer", "else",
				"fallthrough", "for", "func", "go", "goto", "if", "import", "interface",
				"map", "package", "range", "return", "select", "struct", "switch", "type", "var",
			},
			Types: []string{
				"any", "bool", "byte", "comparable", "complex64", "complex128", "error",
				"float32", "float64", "int", "int8", "int16", "int32", "int64", "rune",
				"string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
			},
			Builtins: []string{
				"append", "cap", "clear", "close", "complex", "copy", "delete", "imag",
				"len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover",
				"true", "false", "nil", "iota",
			},
			LineComment:       "//",
			BlockCommentStart: "/*",
			BlockCommentEnd:   "*/",
			Snippets: map[string]string{
				"iferr": "if err != nil {\n\treturn err\n}",
				"func":  "func name() {\n\t\n}",
			},
		},
		{
			ID:      "javascript",
			Aliases: []string{"js", "mjs", "cjs", "typescript", "ts", "jsx", "tsx"},
			Keywords: []string{
				"async", "await", "break", "case", "catch", "class", "const", "continue",
				"debugger", "default", "delete", "do", "else", "export", "extends", "finally",
				"for", "from", "function", "if", "import", "in", "instanceof", "interface",
				"let", "new", "of", "return", "static", "super", "switch", "this", "throw",
				"try", "type", "typeof", "var", "void", "while", "with", "yield",
			},
			Types: []string{
				"Array", "Boolean", "Date", "Error", "Map", "Number", "Object", "Promise",
				"RegExp", "Set", "String", "Symbol", "Uint8Array", "WeakMap", "WeakSet",
				"any", "boolean", "never", "number", "string", "unknown",
			},
			Builtins: []string{
				"console", "document", "fetch", "globalThis", "JSON", "Math", "null",
				" true", "false", "undefined", "window",
			},
			LineComment:       "//",
			BlockCommentStart: "/*",
			BlockCommentEnd:   "*/",
		},
		{
			ID:                "html",
			Aliases:           []string{"htm", "xml", "svg"},
			Keywords:          []string{"doctype", "html", "head", "body", "script", "style", "main", "section", "article", "nav", "header", "footer", "form", "input", "textarea", "button", "dialog", "table"},
			BlockCommentStart: "<!--",
			BlockCommentEnd:   "-->",
		},
		{
			ID:      "css",
			Aliases: []string{"scss", "less"},
			Keywords: []string{
				"@media", "@supports", "@keyframes", "@layer", "@container", "@import",
				"color", "background", "background-color", "border", "display", "flex", "grid",
				"padding", "margin", "font-family", "font-size", "color-scheme", "outline",
			},
			Types:             []string{"light-dark", "var", "calc", "min", "max", "clamp", "oklch", "rgb", "hsl"},
			BlockCommentStart: "/*",
			BlockCommentEnd:   "*/",
		},
		{
			ID:       "json",
			Aliases:  []string{"jsonc"},
			Keywords: []string{"true", "false", "null"},
		},
		{
			ID:       "markdown",
			Aliases:  []string{"md", "gfm"},
			Keywords: []string{"TODO", "NOTE", "TIP", "IMPORTANT", "WARNING", "CAUTION"},
		},
		{
			ID:      "sql",
			Aliases: []string{"postgres", "postgresql", "sqlite", "mysql"},
			Keywords: []string{
				"SELECT", "FROM", "WHERE", "INSERT", "INTO", "VALUES", "UPDATE", "SET",
				"DELETE", "CREATE", "TABLE", "INDEX", "ALTER", "DROP", "JOIN", "INNER",
				"LEFT", "RIGHT", "FULL", "ON", "GROUP", "BY", "ORDER", "ASC", "DESC",
				"LIMIT", "OFFSET", "HAVING", "AS", "AND", "OR", "NOT", "NULL", "PRIMARY",
				"KEY", "FOREIGN", "REFERENCES", "UNIQUE", "DEFAULT", "BEGIN", "COMMIT", "ROLLBACK",
			},
			Types:             []string{"INT", "INTEGER", "BIGINT", "TEXT", "VARCHAR", "BOOLEAN", "TIMESTAMP", "JSONB", "UUID", "NUMERIC"},
			LineComment:       "--",
			BlockCommentStart: "/*",
			BlockCommentEnd:   "*/",
		},
		{
			ID:      "shell",
			Aliases: []string{"sh", "bash", "zsh"},
			Keywords: []string{
				"if", "then", "else", "elif", "fi", "for", "in", "do", "done", "case", "esac",
				"while", "until", "function", "return", "exit", "export", "local", "readonly", "set",
			},
			Builtins:    []string{"echo", "printf", "cd", "pwd", "test", "true", "false", "go", "git"},
			LineComment: "#",
		},
	}
}

func builtinCommands() []CommandSpec {
	return []CommandSpec{
		{ID: "editor.undo", Title: "Undo", Keybinding: "Mod-Z", Category: "History"},
		{ID: "editor.redo", Title: "Redo", Keybinding: "Mod-Shift-Z", Category: "History"},
		{ID: "editor.find", Title: "Find & Replace", Keybinding: "Mod-F", Category: "Navigation"},
		{ID: "editor.gotoLine", Title: "Go to Line", Keybinding: "Mod-G", Category: "Navigation"},
		{ID: "editor.indent", Title: "Indent Selection", Keybinding: "Tab", Category: "Editing"},
		{ID: "editor.outdent", Title: "Outdent Selection", Keybinding: "Shift-Tab", Category: "Editing"},
		{ID: "editor.toggleWrap", Title: "Toggle Word Wrap", Keybinding: "Alt-Z", Category: "View"},
		{ID: "editor.toggleComment", Title: "Toggle Line Comment", Keybinding: "Mod-/", Category: "Editing"},
		{ID: "editor.save", Title: "Save Document", Keybinding: "Mod-S", Category: "Document"},
		{ID: "markdown.bold", Title: "Toggle Bold", Keybinding: "Mod-B", Category: "Format"},
		{ID: "markdown.italic", Title: "Toggle Italic", Keybinding: "Mod-I", Category: "Format"},
		{ID: "markdown.code", Title: "Toggle Inline Code", Keybinding: "Mod-E", Category: "Format"},
		{ID: "markdown.link", Title: "Insert Link", Keybinding: "Mod-K", Category: "Format"},
		{ID: "markdown.preview", Title: "Toggle Safe Preview", Keybinding: "Mod-Shift-P", Category: "View"},
	}
}

func builtinThemes() []ThemeSpec {
	return []ThemeSpec{
		{
			ID:    "rawgo-auto",
			Label: "RawGo Adaptive (Light/Dark)",
			Dark:  false,
			Variables: map[string]string{
				"--rge-bg":           "light-dark(#ffffff, #0f172a)",
				"--rge-surface":      "light-dark(#f8fafc, #1e293b)",
				"--rge-fg":           "light-dark(#0f172a, #f8fafc)",
				"--rge-muted":        "light-dark(#475569, #cbd5e1)",
				"--rge-border":       "light-dark(#94a3b8, #475569)",
				"--rge-accent":       "light-dark(#1d4ed8, #60a5fa)",
				"--rge-tok-keyword":  "light-dark(#6d28d9, #c4b5fd)",
				"--rge-tok-type":     "light-dark(#0369a1, #7dd3fc)",
				"--rge-tok-string":   "light-dark(#047857, #6ee7b7)",
				"--rge-tok-number":   "light-dark(#b45309, #fcd34d)",
				"--rge-tok-comment":  "light-dark(#475569, #94a3b8)",
				"--rge-tok-function": "light-dark(#1d4ed8, #93c5fd)",
				"--rge-tok-operator": "light-dark(#be123c, #fda4af)",
			},
		},
		{
			ID:    "rawgo-midnight",
			Label: "RawGo Midnight",
			Dark:  true,
			Variables: map[string]string{
				"--rge-bg":           "#0b1120",
				"--rge-surface":      "#111827",
				"--rge-fg":           "#e2e8f0",
				"--rge-muted":        "#94a3b8",
				"--rge-border":       "#334155",
				"--rge-accent":       "#38bdf8",
				"--rge-tok-keyword":  "#c084fc",
				"--rge-tok-type":     "#7dd3fc",
				"--rge-tok-string":   "#4ade80",
				"--rge-tok-number":   "#fcd34d",
				"--rge-tok-comment":  "#94a3b8",
				"--rge-tok-function": "#93c5fd",
				"--rge-tok-operator": "#fda4af",
			},
		},
	}
}

func builtinToolbarItems() []ToolbarItemSpec {
	return []ToolbarItemSpec{
		{ID: "undo", Label: "Undo", Command: "editor.undo", Group: "history", Modes: []Mode{ModeCode, ModePlainText, ModeMarkdown, ModeRichText}},
		{ID: "redo", Label: "Redo", Command: "editor.redo", Group: "history", Modes: []Mode{ModeCode, ModePlainText, ModeMarkdown, ModeRichText}},
		{ID: "bold", Label: "Bold", Command: "markdown.bold", Group: "format", Modes: []Mode{ModeMarkdown, ModeRichText}},
		{ID: "italic", Label: "Italic", Command: "markdown.italic", Group: "format", Modes: []Mode{ModeMarkdown, ModeRichText}},
		{ID: "code", Label: "Inline Code", Command: "markdown.code", Group: "format", Modes: []Mode{ModeMarkdown, ModeRichText}},
		{ID: "link", Label: "Link", Command: "markdown.link", Group: "format", Modes: []Mode{ModeMarkdown, ModeRichText}},
		{ID: "find", Label: "Find", Command: "editor.find", Group: "tools", Modes: []Mode{ModeCode, ModePlainText, ModeMarkdown, ModeRichText}},
		{ID: "preview", Label: "Preview", Command: "markdown.preview", Group: "view", Modes: []Mode{ModeMarkdown, ModeRichText}},
	}
}

// TokenizeCode performs lexical tokenization of code for the specified language.
// This is a deterministic, linear-time lexical scanner designed for syntax highlighting
// and lexical assistance without external parser dependencies.
func TokenizeCode(language, code string) []Token {
	return TokenizeCodeWithRegistry(defaultRegistry, language, code)
}

// TokenizeCodeWithRegistry tokenizes code using the language definitions in reg.
func TokenizeCodeWithRegistry(reg *ExtensionRegistry, language, code string) []Token {
	code = NormalizeNewlines(code)
	runes := []rune(code)
	if len(runes) == 0 {
		return nil
	}
	spec, hasSpec := reg.LookupLanguage(language)
	kwSet := make(map[string]struct{}, len(spec.Keywords))
	typeSet := make(map[string]struct{}, len(spec.Types))
	builtinSet := make(map[string]struct{}, len(spec.Builtins))
	caseInsensitive := spec.ID == "sql"
	for _, kw := range spec.Keywords {
		if caseInsensitive {
			kw = strings.ToUpper(strings.TrimSpace(kw))
		} else {
			kw = strings.TrimSpace(kw)
		}
		kwSet[kw] = struct{}{}
	}
	for _, tp := range spec.Types {
		if caseInsensitive {
			tp = strings.ToUpper(strings.TrimSpace(tp))
		} else {
			tp = strings.TrimSpace(tp)
		}
		typeSet[tp] = struct{}{}
	}
	for _, bi := range spec.Builtins {
		builtinSet[strings.TrimSpace(bi)] = struct{}{}
	}

	lineComment := []rune(spec.LineComment)
	blockStart := []rune(spec.BlockCommentStart)
	blockEnd := []rune(spec.BlockCommentEnd)

	var tokens []Token
	i := 0
	n := len(runes)

	matchAt := func(pos int, seq []rune) bool {
		if len(seq) == 0 || pos+len(seq) > n {
			return false
		}
		for k := range seq {
			if runes[pos+k] != seq[k] {
				return false
			}
		}
		return true
	}

	for i < n {
		// Markdown heading at start of line
		if hasSpec && spec.ID == "markdown" && (i == 0 || runes[i-1] == '\n') && runes[i] == '#' {
			start := i
			for i < n && runes[i] != '\n' {
				i++
			}
			tokens = append(tokens, Token{Kind: TokenHeading, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// Line comment
		if len(lineComment) > 0 && matchAt(i, lineComment) {
			start := i
			for i < n && runes[i] != '\n' {
				i++
			}
			tokens = append(tokens, Token{Kind: TokenComment, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// Block comment
		if len(blockStart) > 0 && matchAt(i, blockStart) {
			start := i
			i += len(blockStart)
			for i < n && !matchAt(i, blockEnd) {
				i++
			}
			if matchAt(i, blockEnd) {
				i += len(blockEnd)
			}
			tokens = append(tokens, Token{Kind: TokenComment, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// HTML tag mode
		if hasSpec && spec.ID == "html" && runes[i] == '<' {
			start := i
			i++
			for i < n && runes[i] != '>' {
				i++
			}
			if i < n && runes[i] == '>' {
				i++
			}
			tokens = append(tokens, Token{Kind: TokenTag, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// String literal (", ', or `)
		ch := runes[i]
		if ch == '"' || ch == '\'' || ch == '`' {
			start := i
			quote := ch
			i++
			for i < n {
				c := runes[i]
				if c == '\\' && quote != '`' {
					i += 2
					continue
				}
				i++
				if c == quote {
					break
				}
				if c == '\n' && quote != '`' {
					break
				}
			}
			tokens = append(tokens, Token{Kind: TokenString, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// Numbers
		if unicode.IsDigit(ch) {
			start := i
			i++
			for i < n && (unicode.IsDigit(runes[i]) || runes[i] == '.' || runes[i] == '_' || runes[i] == 'x' || runes[i] == 'X' || (runes[i] >= 'a' && runes[i] <= 'f') || (runes[i] >= 'A' && runes[i] <= 'F')) {
				i++
			}
			tokens = append(tokens, Token{Kind: TokenNumber, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// Identifiers / Keywords / Types / Functions
		if unicode.IsLetter(ch) || ch == '_' || ch == '@' || ch == '$' {
			start := i
			i++
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_' || runes[i] == '-') {
				i++
			}
			word := string(runes[start:i])
			lookup := word
			if caseInsensitive {
				lookup = strings.ToUpper(word)
			}
			kind := TokenPlain
			if _, ok := kwSet[lookup]; ok {
				kind = TokenKeyword
			} else if _, ok := typeSet[lookup]; ok {
				kind = TokenType
			} else if _, ok := builtinSet[word]; ok {
				kind = TokenFunction
			} else if i < n && runes[i] == '(' {
				kind = TokenFunction
			}
			tokens = append(tokens, Token{Kind: kind, Text: word, Start: start, End: i})
			continue
		}

		// Punctuation & Operators
		if strings.ContainsRune("{}[]().,;:", ch) {
			tokens = append(tokens, Token{Kind: TokenPunctuation, Text: string(ch), Start: i, End: i + 1})
			i++
			continue
		}
		if strings.ContainsRune("+-*/%=!<>&|^~?", ch) {
			start := i
			for i < n && strings.ContainsRune("+-*/%=!<>&|^~?", runes[i]) {
				i++
			}
			tokens = append(tokens, Token{Kind: TokenOperator, Text: string(runes[start:i]), Start: start, End: i})
			continue
		}

		// Plain text / whitespace coalescing
		start := i
		i++
		for i < n {
			c := runes[i]
			if unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("\"'`{}[]().,;:+-*/%=!<>&|^~?@#$_", c) {
				break
			}
			i++
		}
		tokens = append(tokens, Token{Kind: TokenPlain, Text: string(runes[start:i]), Start: start, End: i})
	}
	return tokens
}

// HighlightCode renders syntax-highlighted HTML with `<span class="rge-tok-<kind>">` elements.
// All source text is strictly HTML-escaped.
func HighlightCode(language, code string) string {
	tokens := TokenizeCode(language, code)
	if len(tokens) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(code) * 2)
	for _, tok := range tokens {
		escaped := html.EscapeString(tok.Text)
		if tok.Kind == TokenPlain {
			sb.WriteString(escaped)
		} else {
			sb.WriteString(`<span class="rge-tok-`)
			sb.WriteString(string(tok.Kind))
			sb.WriteString(`">`)
			sb.WriteString(escaped)
			sb.WriteString(`</span>`)
		}
	}
	return sb.String()
}

// LexicalCompletions returns keyword, type, builtin, and snippet completions matching prefix for language.
func LexicalCompletions(language, prefix string) []CompletionItem {
	spec, ok := defaultRegistry.LookupLanguage(language)
	if !ok {
		return nil
	}
	lowerPrefix := strings.ToLower(strings.TrimSpace(prefix))
	var items []CompletionItem
	add := func(list []string, kind string) {
		for _, item := range list {
			w := strings.TrimSpace(item)
			if lowerPrefix == "" || strings.HasPrefix(strings.ToLower(w), lowerPrefix) {
				items = append(items, CompletionItem{
					Label:      w,
					Kind:       kind,
					InsertText: w,
					Detail:     spec.ID + " " + kind,
				})
			}
		}
	}
	add(spec.Keywords, "keyword")
	add(spec.Types, "type")
	add(spec.Builtins, "builtin")
	for trig, body := range spec.Snippets {
		if lowerPrefix == "" || strings.HasPrefix(strings.ToLower(trig), lowerPrefix) {
			items = append(items, CompletionItem{
				Label:      trig,
				Kind:       "snippet",
				InsertText: body,
				Detail:     spec.ID + " snippet",
			})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

// AnalyzeDiagnostics runs built-in lexical/structural diagnostics (bracket matching,
// JSON syntax verification, and any registered custom DiagnosticProviders).
func AnalyzeDiagnostics(language, content string) []Diagnostic {
	return AnalyzeDiagnosticsWithRegistry(defaultRegistry, language, content)
}

// AnalyzeDiagnosticsWithRegistry runs lexical/structural and registered diagnostics using reg.
func AnalyzeDiagnosticsWithRegistry(reg *ExtensionRegistry, language, content string) []Diagnostic {
	content = NormalizeNewlines(content)
	var diags []Diagnostic
	spec, hasSpec := reg.LookupLanguage(language)

	// 1. JSON structural validation
	if hasSpec && spec.ID == "json" && strings.TrimSpace(content) != "" {
		var v any
		if err := json.Unmarshal([]byte(content), &v); err != nil {
			line, col := 1, 1
			var synErr *json.SyntaxError
			if ok := AsJSONSyntaxError(err, &synErr); ok {
				line, col = byteOffsetToLineCol(content, int(synErr.Offset))
			}
			diags = append(diags, Diagnostic{
				Line:     line,
				Column:   col,
				Message:  fmt.Sprintf("JSON syntax error: %v", err),
				Severity: SeverityError,
				Source:   "json-syntax",
			})
		}
	}

	// 2. Lexical delimiter balance check for code languages
	if !hasSpec || (spec.ID != "markdown" && spec.ID != "html") {
		tokens := TokenizeCodeWithRegistry(reg, language, content)
		type openBr struct {
			ch   rune
			line int
			col  int
		}
		var stack []openBr
		buf, _ := NewTextBuffer(BufferConfig{InitialContent: content, MaxBytes: max(len(content)+1024, 4*1024*1024)})
		for _, tok := range tokens {
			if tok.Kind != TokenPunctuation {
				continue
			}
			for _, r := range tok.Text {
				pos := Position{Line: 1, Column: 1}
				if buf != nil {
					pos = buf.PositionAtRune(tok.Start)
				}
				switch r {
				case '(', '[', '{':
					stack = append(stack, openBr{ch: r, line: pos.Line, col: pos.Column})
				case ')', ']', '}':
					want := '('
					if r == ']' {
						want = '['
					} else if r == '}' {
						want = '{'
					}
					if len(stack) == 0 || stack[len(stack)-1].ch != want {
						diags = append(diags, Diagnostic{
							Line:     pos.Line,
							Column:   pos.Column,
							Message:  fmt.Sprintf("unmatched closing delimiter %q", string(r)),
							Severity: SeverityWarning,
							Source:   "lexical-brackets",
						})
					} else {
						stack = stack[:len(stack)-1]
					}
				}
			}
		}
		for _, unclosed := range stack {
			diags = append(diags, Diagnostic{
				Line:     unclosed.line,
				Column:   unclosed.col,
				Message:  fmt.Sprintf("unclosed delimiter %q", string(unclosed.ch)),
				Severity: SeverityWarning,
				Source:   "lexical-brackets",
			})
		}
	}

	// 3. Custom application-registered diagnostic providers
	reg.mu.RLock()
	providers := make(map[string]DiagnosticProvider, len(reg.diagnostics))
	for k, v := range reg.diagnostics {
		providers[k] = v
	}
	reg.mu.RUnlock()
	for name, fn := range providers {
		for _, d := range fn(language, content) {
			if d.Source == "" {
				d.Source = name
			}
			diags = append(diags, d)
		}
	}
	return diags
}

// AsJSONSyntaxError extracts a *json.SyntaxError if present.
func AsJSONSyntaxError(err error, target **json.SyntaxError) bool {
	if se, ok := err.(*json.SyntaxError); ok {
		*target = se
		return true
	}
	return false
}

func byteOffsetToLineCol(s string, byteOffset int) (line, col int) {
	line, col = 1, 1
	if byteOffset > len(s) {
		byteOffset = len(s)
	}
	for i, r := range s {
		if i >= byteOffset {
			break
		}
		if r == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}
