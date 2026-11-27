package lsp

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// RouteSymbol represents an HTTP route extracted from Go source code.
type RouteSymbol struct {
	Name           string      `json:"name"`
	Method         string      `json:"method"`
	Path           string      `json:"path"`
	Handler        string      `json:"handler,omitempty"`
	URI            DocumentURI `json:"uri"`
	Range          Range       `json:"range"`
	SelectionRange Range       `json:"selectionRange"`
	Line           int         `json:"line"`   // 1-based line of SelectionRange.Start
	Column         int         `json:"column"` // 1-based UTF-16 column of SelectionRange.Start
}

// LiveActionSymbol represents an action branch (e.g. `case "increment":`) inside a Go Live component.
type LiveActionSymbol struct {
	Name           string      `json:"name"`
	Component      string      `json:"component"`
	StructName     string      `json:"structName"`
	URI            DocumentURI `json:"uri"`
	Range          Range       `json:"range"`
	SelectionRange Range       `json:"selectionRange"`
	Line           int         `json:"line"`   // 1-based line
	Column         int         `json:"column"` // 1-based UTF-16 column
}

// LiveComponentSymbol represents a Go Live component struct implementing Mount/Action/Render.
type LiveComponentSymbol struct {
	Name           string             `json:"name"`
	StructName     string             `json:"structName"`
	Aliases        []string           `json:"aliases,omitempty"`
	HasMount       bool               `json:"hasMount"`
	HasAction      bool               `json:"hasAction"`
	HasRender      bool               `json:"hasRender"`
	Actions        []LiveActionSymbol `json:"actions,omitempty"`
	URI            DocumentURI        `json:"uri"`
	Range          Range              `json:"range"`
	SelectionRange Range              `json:"selectionRange"`
	Line           int                `json:"line"`   // 1-based line
	Column         int                `json:"column"` // 1-based UTF-16 column
}

// OperationSymbol represents a reusable business operation registered via RegisterOperation(...).
type OperationSymbol struct {
	Name           string      `json:"name"`
	URI            DocumentURI `json:"uri"`
	Range          Range       `json:"range"`
	SelectionRange Range       `json:"selectionRange"`
	Line           int         `json:"line"`   // 1-based line
	Column         int         `json:"column"` // 1-based UTF-16 column
}

// ViewSymbol represents an indexed Blade / RawGo / HTML template file in the workspace.
type ViewSymbol struct {
	LogicalName string      `json:"logicalName"`
	DotName     string      `json:"dotName"`
	RelPath     string      `json:"relPath"`
	URI         DocumentURI `json:"uri"`
}

// TranslationEntry represents a localized message key in a specific locale catalog.
type TranslationEntry struct {
	Locale         string      `json:"locale"`
	Key            string      `json:"key"`
	Value          string      `json:"value"`
	URI            DocumentURI `json:"uri,omitempty"`
	Range          Range       `json:"range"`
	SelectionRange Range       `json:"selectionRange"`
}

// EnvKeySymbol represents a schema key declared in `.env.example` (or registered programmatically).
type EnvKeySymbol struct {
	Key            string      `json:"key"`
	DefaultValue   string      `json:"defaultValue,omitempty"`
	Required       bool        `json:"required"`
	Doc            string      `json:"doc,omitempty"`
	URI            DocumentURI `json:"uri"`
	Range          Range       `json:"range"`
	SelectionRange Range       `json:"selectionRange"`
	Line           int         `json:"line"`
}

// WorkspaceIndex maintains thread-safe, incrementally updatable full-stack symbol
// tables across Go source files, Blade/HTML templates, i18n JSON catalogs, and `.env.example` schemas.
type WorkspaceIndex struct {
	mu      sync.RWMutex
	rootDir string
	indexed bool

	// Raw per-file extracts keyed by canonical DocumentURI
	goFiles      map[DocumentURI]*goFileExtract
	viewFiles    map[DocumentURI]ViewSymbol
	viewTexts    map[DocumentURI]string
	i18nFiles    map[DocumentURI][]TranslationEntry
	manualI18n   map[string]map[string]string // locale -> key -> value
	envExFiles   map[DocumentURI][]EnvKeySymbol
	manualEnvKey map[string]EnvKeySymbol

	// Resolved lookup tables rebuilt whenever per-file state changes
	routes         []RouteSymbol
	routesByName   map[string]RouteSymbol
	components     []LiveComponentSymbol
	compByAlias    map[string]LiveComponentSymbol
	operations     []OperationSymbol
	opsByName      map[string]OperationSymbol
	viewsByAlias   map[string]ViewSymbol
	translations   map[string][]TranslationEntry // key -> sorted entries across locales
	envExampleKeys []EnvKeySymbol
	envExByKey     map[string]EnvKeySymbol
}

// NewWorkspaceIndex constructs an empty WorkspaceIndex without performing any filesystem I/O.
func NewWorkspaceIndex() *WorkspaceIndex {
	idx := &WorkspaceIndex{
		goFiles:      make(map[DocumentURI]*goFileExtract),
		viewFiles:    make(map[DocumentURI]ViewSymbol),
		viewTexts:    make(map[DocumentURI]string),
		i18nFiles:    make(map[DocumentURI][]TranslationEntry),
		manualI18n:   make(map[string]map[string]string),
		envExFiles:   make(map[DocumentURI][]EnvKeySymbol),
		manualEnvKey: make(map[string]EnvKeySymbol),
	}
	idx.rebuildLocked()
	return idx
}

// RootDir returns the workspace root directory last passed to IndexWorkspace, or "".
func (idx *WorkspaceIndex) RootDir() string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.rootDir
}

// IsIndexed reports whether IndexWorkspace has been run or symbols have been indexed.
func (idx *WorkspaceIndex) IsIndexed() bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.indexed || len(idx.goFiles) > 0 || len(idx.viewFiles) > 0 ||
		len(idx.i18nFiles) > 0 || len(idx.manualI18n) > 0 || len(idx.envExFiles) > 0
}

// IndexWorkspace walks rootDir and indexes Go sources, Blade/HTML templates,
// i18n JSON catalogs, and `.env.example` configuration schemas.
func (idx *WorkspaceIndex) IndexWorkspace(rootDir string) error {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return err
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("lsp: workspace root %q is not a directory", absRoot)
	}

	goMap := make(map[DocumentURI]*goFileExtract)
	viewMap := make(map[DocumentURI]ViewSymbol)
	viewTextMap := make(map[DocumentURI]string)
	i18nMap := make(map[DocumentURI][]TranslationEntry)
	envExMap := make(map[DocumentURI][]EnvKeySymbol)

	walkErr := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != absRoot && shouldSkipDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}

		uri := PathToURI(path)
		switch {
		case strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"):
			data, err := os.ReadFile(path)
			if err == nil {
				if ext := parseGoFileSymbols(uri, path, string(data)); ext != nil {
					goMap[uri] = ext
				}
			}
		case isTemplateFilename(name):
			viewMap[uri] = buildViewSymbol(absRoot, path, uri)
			if data, err := os.ReadFile(path); err == nil {
				viewTextMap[uri] = string(data)
			}
		case name == ".env.example" || name == ".env.sample" || name == ".env.template":
			data, err := os.ReadFile(path)
			if err == nil {
				envExMap[uri] = parseEnvExampleSymbols(uri, string(data))
			}
		case isI18nCatalogPath(absRoot, path):
			data, err := os.ReadFile(path)
			if err == nil {
				if entries := parseI18nCatalogFile(absRoot, path, uri, string(data)); len(entries) > 0 {
					i18nMap[uri] = entries
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		return walkErr
	}

	idx.mu.Lock()
	idx.rootDir = absRoot
	idx.indexed = true
	idx.goFiles = goMap
	idx.viewFiles = viewMap
	idx.viewTexts = viewTextMap
	idx.i18nFiles = i18nMap
	idx.envExFiles = envExMap
	idx.rebuildLocked()
	idx.mu.Unlock()
	return nil
}

// IndexFile incrementally indexes or re-indexes a single file URI from in-memory text.
func (idx *WorkspaceIndex) IndexFile(uri DocumentURI, text string) error {
	fsPath, err := URIToPath(uri)
	if err != nil {
		fsPath = uri
	}
	base := filepath.Base(fsPath)

	idx.mu.Lock()
	defer idx.mu.Unlock()

	root := idx.rootDir
	if root == "" && filepath.IsAbs(fsPath) {
		root = filepath.Dir(fsPath)
	}

	switch {
	case strings.HasSuffix(base, ".go") && !strings.HasSuffix(base, "_test.go"):
		if ext := parseGoFileSymbols(uri, fsPath, text); ext != nil {
			idx.goFiles[uri] = ext
			idx.rebuildLocked()
		}
	case isTemplateFilename(base):
		idx.viewFiles[uri] = buildViewSymbol(root, fsPath, uri)
		idx.viewTexts[uri] = text
		idx.rebuildLocked()
	case base == ".env.example" || base == ".env.sample" || base == ".env.template":
		idx.envExFiles[uri] = parseEnvExampleSymbols(uri, text)
		idx.rebuildLocked()
	case strings.HasSuffix(strings.ToLower(base), ".json") && isI18nCatalogPath(root, fsPath):
		idx.i18nFiles[uri] = parseI18nCatalogFile(root, fsPath, uri, text)
		idx.rebuildLocked()
	}
	return nil
}

// ReloadFileFromDisk refreshes uri from disk (used when an open buffer closes via didClose),
// removing its index entry if the underlying file no longer exists on disk.
func (idx *WorkspaceIndex) ReloadFileFromDisk(uri DocumentURI) {
	fsPath, err := URIToPath(uri)
	if err != nil {
		return
	}
	data, readErr := os.ReadFile(fsPath)
	if readErr != nil {
		idx.mu.Lock()
		delete(idx.goFiles, uri)
		delete(idx.viewFiles, uri)
		delete(idx.viewTexts, uri)
		delete(idx.i18nFiles, uri)
		delete(idx.envExFiles, uri)
		idx.rebuildLocked()
		idx.mu.Unlock()
		return
	}
	_ = idx.IndexFile(uri, string(data))
}

// RegisterTranslations registers in-memory i18n translations for a locale so standalone
// applications can provide catalog intelligence even without JSON files on disk.
func (idx *WorkspaceIndex) RegisterTranslations(locale string, messages map[string]string) {
	cleanLocale := strings.TrimSpace(locale)
	if cleanLocale == "" {
		cleanLocale = "en"
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.manualI18n[cleanLocale] == nil {
		idx.manualI18n[cleanLocale] = make(map[string]string, len(messages))
	}
	for k, v := range messages {
		idx.manualI18n[cleanLocale][k] = v
	}
	idx.rebuildLocked()
}

// RegisterEnvSchemaKeys registers required/optional environment variable definitions programmatically.
func (idx *WorkspaceIndex) RegisterEnvSchemaKeys(keys ...EnvKeySymbol) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, k := range keys {
		if strings.TrimSpace(k.Key) != "" {
			idx.manualEnvKey[k.Key] = k
		}
	}
	idx.rebuildLocked()
}

// Routes returns all indexed HTTP routes sorted deterministically.
func (idx *WorkspaceIndex) Routes() []RouteSymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return append([]RouteSymbol(nil), idx.routes...)
}

// LookupRoute looks up a named HTTP route by exact route name.
func (idx *WorkspaceIndex) LookupRoute(name string) (RouteSymbol, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	r, ok := idx.routesByName[name]
	return r, ok
}

// MatchRoutePath reports whether concretePath (e.g. "/orders/42") matches any indexed
// Go HTTP route pattern (e.g. "/orders/{id}").
func (idx *WorkspaceIndex) MatchRoutePath(concretePath string) (RouteSymbol, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	clean := concretePath
	if q := strings.IndexByte(clean, '?'); q >= 0 {
		clean = clean[:q]
	}
	if h := strings.IndexByte(clean, '#'); h >= 0 {
		clean = clean[:h]
	}
	for _, rt := range idx.routes {
		if routePatternMatches(rt.Path, clean) {
			return rt, true
		}
	}
	return RouteSymbol{}, false
}

// LiveComponents returns all indexed Go Live component symbols sorted deterministically.
func (idx *WorkspaceIndex) LiveComponents() []LiveComponentSymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]LiveComponentSymbol, len(idx.components))
	for i, c := range idx.components {
		c.Aliases = append([]string(nil), c.Aliases...)
		c.Actions = append([]LiveActionSymbol(nil), c.Actions...)
		out[i] = c
	}
	return out
}

// LookupLiveComponent resolves a Live component by canonical name, struct name, or kebab-case alias.
func (idx *WorkspaceIndex) LookupLiveComponent(name string) (LiveComponentSymbol, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	c, ok := idx.compByAlias[strings.TrimSpace(name)]
	if !ok {
		c, ok = idx.compByAlias[strings.ToLower(strings.TrimSpace(name))]
	}
	if !ok {
		return LiveComponentSymbol{}, false
	}
	c.Aliases = append([]string(nil), c.Aliases...)
	c.Actions = append([]LiveActionSymbol(nil), c.Actions...)
	return c, true
}

// LookupLiveAction resolves an action within componentName (or across any Live component when componentName == "").
func (idx *WorkspaceIndex) LookupLiveAction(componentName, actionName string) (LiveActionSymbol, bool) {
	if strings.TrimSpace(componentName) != "" {
		comp, ok := idx.LookupLiveComponent(componentName)
		if !ok {
			return LiveActionSymbol{}, false
		}
		for _, act := range comp.Actions {
			if act.Name == actionName {
				return act, true
			}
		}
		return LiveActionSymbol{}, false
	}
	matches := idx.FindLiveActionsByName(actionName)
	if len(matches) == 0 {
		return LiveActionSymbol{}, false
	}
	return matches[0], true
}

// FindLiveActionsByName returns all LiveActionSymbols across all Live components matching actionName.
func (idx *WorkspaceIndex) FindLiveActionsByName(actionName string) []LiveActionSymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var out []LiveActionSymbol
	for _, comp := range idx.components {
		for _, act := range comp.Actions {
			if act.Name == actionName {
				out = append(out, act)
			}
		}
	}
	return out
}

// Operations returns all indexed RegisterOperation symbols.
func (idx *WorkspaceIndex) Operations() []OperationSymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return append([]OperationSymbol(nil), idx.operations...)
}

// LookupOperation looks up a reusable operation by name.
func (idx *WorkspaceIndex) LookupOperation(name string) (OperationSymbol, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	op, ok := idx.opsByName[name]
	return op, ok
}

// Views returns all indexed template ViewSymbols sorted by logical name.
func (idx *WorkspaceIndex) Views() []ViewSymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]ViewSymbol, 0, len(idx.viewFiles))
	for _, v := range idx.viewFiles {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LogicalName < out[j].LogicalName
	})
	return out
}

// ResolveView resolves a logical Blade/RawGo view reference (e.g. "partials.header",
// "partials/header", or "layouts.app") to its indexed ViewSymbol.
func (idx *WorkspaceIndex) ResolveView(logicalName string) (ViewSymbol, bool) {
	norm := normalizeLogicalViewRef(logicalName)
	if norm == "" {
		return ViewSymbol{}, false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if v, ok := idx.viewsByAlias[norm]; ok {
		return v, true
	}
	if !strings.HasPrefix(norm, "partials/") {
		if v, ok := idx.viewsByAlias["partials/"+norm]; ok {
			return v, true
		}
	}
	if !strings.HasPrefix(norm, "layouts/") {
		if v, ok := idx.viewsByAlias["layouts/"+norm]; ok {
			return v, true
		}
	}
	if !strings.HasPrefix(norm, "components/") {
		if v, ok := idx.viewsByAlias["components/"+strings.TrimPrefix(norm, "x-")]; ok {
			return v, true
		}
	}
	return ViewSymbol{}, false
}

// HasTranslations reports whether any i18n catalog entries have been indexed or registered.
func (idx *WorkspaceIndex) HasTranslations() bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.translations) > 0
}

// TranslationKeys returns all indexed i18n message keys sorted alphabetically.
func (idx *WorkspaceIndex) TranslationKeys() []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	keys := make([]string, 0, len(idx.translations))
	for k := range idx.translations {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// LookupTranslation returns all localized entries for key across indexed locales.
func (idx *WorkspaceIndex) LookupTranslation(key string) ([]TranslationEntry, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	entries, ok := idx.translations[key]
	if !ok || len(entries) == 0 {
		return nil, false
	}
	return append([]TranslationEntry(nil), entries...), true
}

// EnvExampleKeys returns all schema keys parsed from `.env.example` (and manual registrations).
func (idx *WorkspaceIndex) EnvExampleKeys() []EnvKeySymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return append([]EnvKeySymbol(nil), idx.envExampleKeys...)
}

// LookupEnvExampleKey looks up a key from `.env.example`.
func (idx *WorkspaceIndex) LookupEnvExampleKey(key string) (EnvKeySymbol, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	sym, ok := idx.envExByKey[key]
	return sym, ok
}

func (idx *WorkspaceIndex) rebuildLocked() {
	// 1. Routes & Operations & Live Components from Go files
	var allRoutes []RouteSymbol
	routesByName := make(map[string]RouteSymbol)
	var allOps []OperationSymbol
	opsByName := make(map[string]OperationSymbol)

	goURIs := make([]string, 0, len(idx.goFiles))
	for u := range idx.goFiles {
		goURIs = append(goURIs, u)
	}
	sort.Strings(goURIs)

	type pkgKey struct {
		dir string
		pkg string
	}
	pkgGroups := make(map[pkgKey][]*goFileExtract)
	var pkgOrder []pkgKey

	for _, u := range goURIs {
		ext := idx.goFiles[u]
		if ext == nil {
			continue
		}
		for _, rt := range ext.routes {
			allRoutes = append(allRoutes, rt)
			if rt.Name != "" {
				if _, exists := routesByName[rt.Name]; !exists {
					routesByName[rt.Name] = rt
				}
			}
		}
		for _, op := range ext.operations {
			allOps = append(allOps, op)
			if op.Name != "" {
				if _, exists := opsByName[op.Name]; !exists {
					opsByName[op.Name] = op
				}
			}
		}
		pk := pkgKey{dir: ext.dir, pkg: ext.pkgName}
		if _, seen := pkgGroups[pk]; !seen {
			pkgOrder = append(pkgOrder, pk)
		}
		pkgGroups[pk] = append(pkgGroups[pk], ext)
	}

	var allComponents []LiveComponentSymbol
	compByAlias := make(map[string]LiveComponentSymbol)
	for _, pk := range pkgOrder {
		comps := resolvePackageLiveComponents(pkgGroups[pk])
		for _, comp := range comps {
			allComponents = append(allComponents, comp)
			for _, alias := range comp.Aliases {
				if _, exists := compByAlias[alias]; !exists {
					compByAlias[alias] = comp
				}
				lower := strings.ToLower(alias)
				if _, exists := compByAlias[lower]; !exists {
					compByAlias[lower] = comp
				}
			}
		}
	}

	// 2. Views
	viewsByAlias := make(map[string]ViewSymbol)
	viewURIs := make([]string, 0, len(idx.viewFiles))
	for u := range idx.viewFiles {
		viewURIs = append(viewURIs, u)
	}
	sort.Strings(viewURIs)
	for _, u := range viewURIs {
		v := idx.viewFiles[u]
		for _, alias := range viewAliases(v) {
			if _, exists := viewsByAlias[alias]; !exists {
				viewsByAlias[alias] = v
			}
		}
	}

	// 3. Translations
	translations := make(map[string][]TranslationEntry)
	i18nURIs := make([]string, 0, len(idx.i18nFiles))
	for u := range idx.i18nFiles {
		i18nURIs = append(i18nURIs, u)
	}
	sort.Strings(i18nURIs)
	for _, u := range i18nURIs {
		for _, entry := range idx.i18nFiles[u] {
			translations[entry.Key] = append(translations[entry.Key], entry)
		}
	}
	manualLocales := make([]string, 0, len(idx.manualI18n))
	for loc := range idx.manualI18n {
		manualLocales = append(manualLocales, loc)
	}
	sort.Strings(manualLocales)
	for _, loc := range manualLocales {
		bundle := idx.manualI18n[loc]
		keys := make([]string, 0, len(bundle))
		for k := range bundle {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			translations[k] = append(translations[k], TranslationEntry{
				Locale: loc,
				Key:    k,
				Value:  bundle[k],
			})
		}
	}
	for k := range translations {
		entries := translations[k]
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Locale != entries[j].Locale {
				// Sort "en" first when available for friendly hover summaries
				if entries[i].Locale == "en" {
					return true
				}
				if entries[j].Locale == "en" {
					return false
				}
				return entries[i].Locale < entries[j].Locale
			}
			return entries[i].URI < entries[j].URI
		})
		translations[k] = entries
	}

	// 4. .env.example keys
	var envExKeys []EnvKeySymbol
	envExByKey := make(map[string]EnvKeySymbol)
	envURIs := make([]string, 0, len(idx.envExFiles))
	for u := range idx.envExFiles {
		envURIs = append(envURIs, u)
	}
	sort.Strings(envURIs)
	for _, u := range envURIs {
		for _, sym := range idx.envExFiles[u] {
			if _, exists := envExByKey[sym.Key]; !exists {
				envExByKey[sym.Key] = sym
				envExKeys = append(envExKeys, sym)
			}
		}
	}
	manualKeys := make([]string, 0, len(idx.manualEnvKey))
	for k := range idx.manualEnvKey {
		manualKeys = append(manualKeys, k)
	}
	sort.Strings(manualKeys)
	for _, k := range manualKeys {
		sym := idx.manualEnvKey[k]
		if _, exists := envExByKey[sym.Key]; !exists {
			envExByKey[sym.Key] = sym
			envExKeys = append(envExKeys, sym)
		}
	}

	idx.routes = allRoutes
	idx.routesByName = routesByName
	idx.components = allComponents
	idx.compByAlias = compByAlias
	idx.operations = allOps
	idx.opsByName = opsByName
	idx.viewsByAlias = viewsByAlias
	idx.translations = translations
	idx.envExampleKeys = envExKeys
	idx.envExByKey = envExByKey
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", "vendor", ".idea", ".vscode", "dist", "build":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func isTemplateFilename(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".blade.html") ||
		strings.HasSuffix(lower, ".rawgo.html") ||
		strings.HasSuffix(lower, ".blade.tmpl") ||
		strings.HasSuffix(lower, ".raw.html") ||
		strings.HasSuffix(lower, ".tmpl") ||
		strings.HasSuffix(lower, ".html")
}

func normalizeLogicalViewRef(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" || strings.Contains(clean, "..") || strings.ContainsRune(clean, '\\') {
		return ""
	}
	for _, ext := range []string{".blade.html", ".rawgo.html", ".blade.tmpl", ".raw.html", ".tmpl", ".html"} {
		if strings.HasSuffix(strings.ToLower(clean), ext) {
			clean = clean[:len(clean)-len(ext)]
			break
		}
	}
	clean = strings.TrimPrefix(clean, "/")
	clean = strings.ReplaceAll(clean, ".", "/")
	return clean
}

func buildViewSymbol(rootDir, fullPath string, uri DocumentURI) ViewSymbol {
	rel := filepath.Base(fullPath)
	if rootDir != "" {
		if r, err := filepath.Rel(rootDir, fullPath); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
	}
	logical := rel
	for _, prefix := range []string{"resources/views/", "app/views/", "views/", "templates/"} {
		if strings.HasPrefix(logical, prefix) {
			logical = strings.TrimPrefix(logical, prefix)
			break
		}
	}
	logical = normalizeLogicalViewRef(logical)
	return ViewSymbol{
		LogicalName: logical,
		DotName:     strings.ReplaceAll(logical, "/", "."),
		RelPath:     rel,
		URI:         uri,
	}
}

func viewAliases(v ViewSymbol) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		norm := normalizeLogicalViewRef(s)
		if norm != "" && !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}
	add(v.LogicalName)
	add(v.RelPath)
	for _, prefix := range []string{"resources/views/", "app/views/", "views/", "templates/"} {
		if strings.HasPrefix(v.RelPath, prefix) {
			add(strings.TrimPrefix(v.RelPath, prefix))
		}
	}
	return out
}

func routePatternMatches(pattern, concretePath string) bool {
	pat := strings.Trim(pattern, "/")
	con := strings.Trim(concretePath, "/")
	if pat == "" && con == "" {
		return true
	}
	patSegs := strings.Split(pat, "/")
	conSegs := strings.Split(con, "/")
	for i := 0; i < len(patSegs); i++ {
		ps := patSegs[i]
		if strings.HasPrefix(ps, "*") || (strings.HasPrefix(ps, "{") && strings.HasSuffix(ps, "...}")) {
			return true
		}
		if i >= len(conSegs) {
			return false
		}
		cs := conSegs[i]
		if (strings.HasPrefix(ps, "{") && strings.HasSuffix(ps, "}")) || strings.HasPrefix(ps, ":") {
			if cs == "" {
				return false
			}
			continue
		}
		if ps != cs {
			return false
		}
	}
	return len(patSegs) == len(conSegs)
}

func isI18nCatalogPath(rootDir, fullPath string) bool {
	lowerBase := strings.ToLower(filepath.Base(fullPath))
	if !strings.HasSuffix(lowerBase, ".json") {
		return false
	}
	switch lowerBase {
	case "package.json", "package-lock.json", "tsconfig.json", "jsconfig.json", "composer.json":
		return false
	}
	if strings.HasSuffix(lowerBase, ".i18n.json") ||
		strings.HasPrefix(lowerBase, "messages.") ||
		strings.HasPrefix(lowerBase, "translations.") {
		return true
	}
	rel := fullPath
	if rootDir != "" {
		if r, err := filepath.Rel(rootDir, fullPath); err == nil {
			rel = r
		}
	}
	parts := strings.Split(filepath.ToSlash(strings.ToLower(filepath.Dir(rel))), "/")
	for _, p := range parts {
		switch p {
		case "locales", "locale", "lang", "langs", "i18n", "translations":
			return true
		}
	}
	return false
}

func parseI18nCatalogFile(rootDir, fullPath string, uri DocumentURI, text string) []TranslationEntry {
	var raw map[string]any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil
	}
	locale := inferLocaleFromPath(rootDir, fullPath)
	flat := make(map[string]string)
	flattenJSONMessages("", raw, flat)
	if len(flat) == 0 {
		return nil
	}

	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	entries := make([]TranslationEntry, 0, len(keys))
	for _, k := range keys {
		rng := findJSONKeyRange(text, k)
		entries = append(entries, TranslationEntry{
			Locale:         locale,
			Key:            k,
			Value:          flat[k],
			URI:            uri,
			Range:          rng,
			SelectionRange: rng,
		})
	}
	return entries
}

func inferLocaleFromPath(rootDir, fullPath string) string {
	base := filepath.Base(fullPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	stem = strings.TrimSuffix(stem, ".i18n")
	for _, pref := range []string{"messages.", "translations."} {
		if strings.HasPrefix(strings.ToLower(stem), pref) {
			stem = stem[len(pref):]
		}
	}
	// Handle lang/en/messages.json where parent dir is the locale
	if strings.EqualFold(stem, "messages") || strings.EqualFold(stem, "common") || strings.EqualFold(stem, "index") {
		parent := filepath.Base(filepath.Dir(fullPath))
		if parent != "" && parent != "." && parent != filepath.Base(rootDir) {
			switch strings.ToLower(parent) {
			case "locales", "locale", "lang", "langs", "i18n", "translations":
			default:
				return parent
			}
		}
	}
	if stem == "" {
		return "en"
	}
	return stem
}

func flattenJSONMessages(prefix string, obj map[string]any, out map[string]string) {
	for k, v := range obj {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		switch val := v.(type) {
		case string:
			out[fullKey] = val
		case map[string]any:
			flattenJSONMessages(fullKey, val, out)
		}
	}
}

func findJSONKeyRange(text, dottedKey string) Range {
	// First look for exact quoted flat key: `"orders.title"`
	quotedFull := `"` + dottedKey + `"`
	if idx := strings.Index(text, quotedFull); idx >= 0 {
		return ByteOffsetsToRange(text, idx, idx+len(quotedFull))
	}
	// For nested keys (`"orders": { "title": ... }`), search leaf segment after parent segments.
	parts := strings.Split(dottedKey, ".")
	searchFrom := 0
	lastIdx := -1
	lastLen := 0
	for _, part := range parts {
		q := `"` + part + `"`
		rel := strings.Index(text[searchFrom:], q)
		if rel < 0 {
			break
		}
		abs := searchFrom + rel
		lastIdx = abs
		lastLen = len(q)
		searchFrom = abs + len(q)
	}
	if lastIdx >= 0 {
		return ByteOffsetsToRange(text, lastIdx, lastIdx+lastLen)
	}
	return Range{}
}
