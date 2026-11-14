package view

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"strings"
)

// FrontendImportMapJSON returns the deterministic JSON body of a browser <script type="importmap">
// mapping the complete RawGo isomorphic frontend suite (@rawgo/*, @rawnode/*, and #* capability aliases)
// to basePath (default "/_frontend").
func FrontendImportMapJSON(basePath string) string {
	base := "/" + strings.Trim(basePath, "/")
	if base == "/" {
		base = "/_frontend"
	}
	entries := map[string]string{
		"@rawgo/frontend":                     base + "/index.js",
		"@rawgo/frontend/":                    base + "/",
		"@rawgo/reactive":                     base + "/reactive/index.js",
		"@rawgo/reactive/":                    base + "/reactive/",
		"@rawgo/reactive/isomorphic":          base + "/reactive/isomorphic/index.js",
		"@rawgo/reactive/reactivity":          base + "/reactive/libs/reactivity.js",
		"@rawgo/reactive/runtime":             base + "/reactive/runtime/index.js",
		"@rawgo/reactive/hydration":           base + "/reactive/hydration/index.js",
		"@rawgo/reactive/directives":          base + "/reactive/directives/directives.js",
		"@rawgo/reactive/live":                base + "/reactive/live/index.js",
		"@rawgo/reactive/router":              base + "/reactive/router/enterprise.js",
		"@rawgo/reactive/ssr":                 base + "/reactive/ssr/index.js",
		"@rawgo/reactive/data":                base + "/reactive/data/index.js",
		"@rawgo/reactive/components":          base + "/reactive/components/index.js",
		"@rawgo/reactive/component":           base + "/reactive/component/index.js",
		"@rawgo/reactive/mvc":                 base + "/reactive/core/mvc.js",
		"@rawgo/reactive/lifecycle":           base + "/reactive/lifecycle/index.js",
		"@rawgo/reactive/scheduler":           base + "/reactive/scheduler/index.js",
		"@rawgo/reactive/security":            base + "/reactive/security/index.js",
		"@rawgo/reactive/observability":       base + "/reactive/observability/index.js",
		"@rawgo/reactive/studio":              base + "/reactive/studio/index.js",
		"@rawgo/view":                         base + "/view/universal/index.js",
		"@rawgo/view/":                        base + "/view/",
		"@rawgo/view/universal":               base + "/view/universal/index.js",
		"@rawgo/view/studio":                  base + "/view/studio/index.js",
		"@rawgo/live":                         base + "/live/browser/index.js",
		"@rawgo/live/":                        base + "/live/",
		"@rawgo/live/browser":                 base + "/live/browser/index.js",
		"@rawgo/live/studio":                  base + "/live/studio/index.js",
		"@rawgo/events":                       base + "/events/browser/index.js",
		"@rawgo/events/":                      base + "/events/",
		"@rawgo/events/browser":               base + "/events/browser/index.js",
		"@rawgo/events/universal":             base + "/events/universal/index.js",
		"@rawgo/events/studio":                base + "/events/studio/index.js",
		"@rawgo/editor":                       base + "/editor/index.js",
		"@rawgo/editor/":                      base + "/editor/",
		"@rawgo/editor/studio":                base + "/editor/studio/index.js",
		"@rawgo/editor/enterprise":            base + "/editor/enterprise/index.js",
		"@rawgo/highlighter":                  base + "/highlighter/index.js",
		"@rawgo/highlighter/":                 base + "/highlighter/",
		"@rawgo/highlighter/studio":           base + "/highlighter/studio/index.js",
		"@rawgo/ws-client":                    base + "/ws-client/index.js",
		"@rawgo/ws-client/":                   base + "/ws-client/",
		"@rawgo/pwa":                          base + "/pwa/PwaClient.js",
		"@rawgo/push":                         base + "/push/index.js",
		"@rawgo/helpers":                      base + "/helpers/index.js",
		"@rawgo/components":                   base + "/components/index.js",
		"@rawgo/sdspa":                        base + "/sdspa/index.js",
		"@rawgo/auth":                         base + "/auth/index.js",
		"@rawgo/ai":                           base + "/ai/index.js",
		"@rawgo/i18n":                         base + "/i18n/index.js",
		"@rawgo/feature":                      base + "/feature/index.js",
		"@rawgo/nexos":                        base + "/nexos/index.js",
		"@rawgo/nexos/":                       base + "/nexos/",
		"@rawgo/frontend/nexos":               base + "/nexos/index.js",
		"nexosjs":                             base + "/nexos/index.js",
		"nexosjs/browser":                     base + "/nexos/BrowserRuntime.js",
		"nexosjs/http":                        base + "/nexos/HttpClient.js",
		"nexosjs/actions":                     base + "/nexos/ActionClient.js",
		"nexosjs/recovery":                    base + "/nexos/ClientRecovery.js",
		"@rawnode/reactive":                   base + "/reactive/index.js",
		"@rawnode/reactive/":                  base + "/reactive/",
		"@rawnode/reactive/reactivity":        base + "/reactive/libs/reactivity.js",
		"@rawnode/reactive/runtime":           base + "/reactive/runtime/index.js",
		"@rawnode/reactive/hydration":         base + "/reactive/hydration/index.js",
		"@rawnode/reactive/directives":        base + "/reactive/directives/directives.js",
		"@rawnode/reactive/live":              base + "/reactive/live/index.js",
		"@rawnode/reactive/mvc":               base + "/reactive/core/mvc.js",
		"@rawnode/reactive/ssr":               base + "/reactive/ssr/index.js",
		"@rawnode/view":                       base + "/view/universal/index.js",
		"@rawnode/live":                       base + "/live/browser/index.js",
		"@rawnode/events":                     base + "/events/browser/index.js",
		"@rawnode/editor":                     base + "/editor/index.js",
		"@rawnode/highlighter":                base + "/highlighter/index.js",
		"@rawnode/ws-client":                  base + "/ws-client/index.js",
		"#auth":                               base + "/auth/index.js",
		"#ai":                                 base + "/ai/index.js",
		"#i18n":                               base + "/i18n/index.js",
		"#feature":                            base + "/feature/index.js",
		"#nexos":                              base + "/nexos/index.js",
		"#nexos/":                             base + "/nexos/",
		"#ws":                                 base + "/ws-client/index.js",
		"#reactivity":                         base + "/reactive/libs/reactivity.js",
		"#directives":                         base + "/reactive/directives/directives.js",
		"#dom":                                base + "/reactive/libs/dom.js",
		"#mvc":                                base + "/reactive/core/mvc.js",
		"#resource":                           base + "/reactive/data/index.js",
		"#cache":                              base + "/reactive/libs/create-cache.js",
		"#create-cache":                       base + "/reactive/libs/create-cache.js",
		"#cache-observer":                     base + "/reactive/libs/cache-observer.js",
		"#offline-queue":                      base + "/reactive/libs/offline-queue.js",
		"#storage":                            base + "/reactive/libs/persistenceidb.js",
		"#persistenceidb":                     base + "/reactive/libs/persistenceidb.js",
		"#reactive-live-dom":                  base + "/reactive/live/rawnode-live-dom.js",
		"#reactive/reactivity":                base + "/reactive/libs/reactivity.js",
		"#reactive/lifecycle":                 base + "/reactive/lifecycle/index.js",
		"#reactive/mvc":                       base + "/reactive/core/mvc.js",
		"#reactive/data":                      base + "/reactive/data/index.js",
		"#reactive/data/":                     base + "/reactive/data/",
		"#reactive/security":                  base + "/reactive/security/index.js",
		"#reactive/scheduler":                 base + "/reactive/scheduler/index.js",
		"#reactive/hydration":                 base + "/reactive/hydration/index.js",
		"#reactive/observability":             base + "/reactive/observability/index.js",
		"#reactive/directives":                base + "/reactive/directives/directives.js",
		"#reactive/live":                      base + "/reactive/live/index.js",
		"#reactive/live/":                     base + "/reactive/live/",
		"#reactive/component":                 base + "/reactive/component/index.js",
		"#reactive/rendering":                 base + "/reactive/rendering/index.js",
		"#reactive/rendering/":                base + "/reactive/rendering/",
	}
	payload := map[string]any{"imports": entries}
	str, _ := canonicalStableJSON(payload)
	return str
}

// FrontendImportMap returns a <script type="importmap"> tag for the unified RawGo frontend suite.
func FrontendImportMap(basePath string) template.HTML {
	return template.HTML(`<script type="importmap">` + FrontendImportMapJSON(basePath) + `</script>`)
}

// FrontendImportMapCSPHash returns the "'sha256-...'" CSP source expression authorizing
// the deterministic <script type="importmap"> emitted by FrontendImportMap(basePath).
func FrontendImportMapCSPHash(basePath string) string {
	sum := sha256.Sum256([]byte(FrontendImportMapJSON(basePath)))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// UniversalViewHydrationConfig configures hydration strategy and options for UniversalViewRuntime.
type UniversalViewHydrationConfig struct {
	Enabled    *bool    `json:"enabled,omitempty"`
	Strategy   string   `json:"strategy,omitempty"` // load | idle | visible | interaction | media | manual | never
	TimeoutMs  int      `json:"timeoutMs,omitempty"`
	RootMargin string   `json:"rootMargin,omitempty"`
	Media      string   `json:"media,omitempty"`
	Events     []string `json:"events,omitempty"`
	Mismatch   string   `json:"mismatch,omitempty"`
}

// UniversalViewPublicStateMeta describes the integrity and size of the companion state script.
type UniversalViewPublicStateMeta struct {
	ID     string `json:"id"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// UniversalViewArtifactRef references an ES module artifact for DOM bindings.
type UniversalViewArtifactRef struct {
	Module string `json:"module"`
	SHA256 string `json:"sha256,omitempty"`
}

// UniversalViewArtifacts groups compiled or declarative artifacts for a Universal View.
type UniversalViewArtifacts struct {
	DOM *UniversalViewArtifactRef `json:"dom,omitempty"`
}

// UniversalIslandDeclaration authorizes and configures an interactive island within a Universal View.
type UniversalIslandDeclaration struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name"`
	Selector string         `json:"selector,omitempty"`
	Module   string         `json:"module,omitempty"`
	Strategy string         `json:"strategy,omitempty"`
	Props    map[string]any `json:"props,omitempty"`
}

// UniversalCompanionDeclaration configures a companion module mounted alongside a Universal View.
type UniversalCompanionDeclaration struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name,omitempty"`
	Selector string         `json:"selector,omitempty"`
	Module   string         `json:"module"`
	Props    map[string]any `json:"props,omitempty"`
}

// UniversalViewIntegrity holds the SHA-256 hex digest of the canonical descriptor without integrity.
type UniversalViewIntegrity struct {
	Descriptor string `json:"descriptor"`
}

// UniversalViewDescriptor matches the exact schema verified by frontend/view/universal/runtime/UniversalViewRuntime.js.
type UniversalViewDescriptor struct {
	ID           string                          `json:"id"`
	View         string                          `json:"view"`
	RootSelector string                          `json:"rootSelector,omitempty"`
	BuildID      string                          `json:"buildId,omitempty"`
	Hydration    *UniversalViewHydrationConfig   `json:"hydration,omitempty"`
	PublicState  *UniversalViewPublicStateMeta   `json:"publicState,omitempty"`
	Capabilities []string                        `json:"capabilities,omitempty"`
	Artifacts    *UniversalViewArtifacts         `json:"artifacts,omitempty"`
	Islands      []UniversalIslandDeclaration    `json:"islands,omitempty"`
	Companions   []UniversalCompanionDeclaration `json:"companions,omitempty"`
	Integrity    *UniversalViewIntegrity         `json:"integrity,omitempty"`
}

// UniversalViewBundle contains the verified state and descriptor JSON payloads and their SHA-256 digests.
type UniversalViewBundle struct {
	ID               string
	Descriptor       UniversalViewDescriptor
	StateJSON        string
	StateSHA256      string
	StateBytes       int
	DescriptorJSON   string
	DescriptorSHA256 string
}

// canonicalStableJSON produces the exact byte-for-byte JSON string as JavaScript's
// stableStringify(JSON.parse(text)) in frontend/view/universal/support/safe.js.
func canonicalStableJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func escapeScriptJSON(canonical string) string {
	escaped := strings.ReplaceAll(canonical, "<", `\u003c`)
	escaped = strings.ReplaceAll(escaped, "\u2028", `\u2028`)
	escaped = strings.ReplaceAll(escaped, "\u2029", `\u2029`)
	return escaped
}

// BuildUniversalViewBundle constructs a UniversalViewBundle with verified SHA-256 state and descriptor digests.
func BuildUniversalViewBundle(desc UniversalViewDescriptor, publicState map[string]any) (*UniversalViewBundle, error) {
	desc.ID = strings.TrimSpace(desc.ID)
	desc.View = strings.TrimSpace(desc.View)
	if desc.ID == "" || desc.View == "" {
		return nil, errors.New("view: UniversalViewDescriptor requires non-empty ID and View")
	}
	if desc.Hydration == nil {
		enabled := true
		desc.Hydration = &UniversalViewHydrationConfig{
			Enabled:  &enabled,
			Strategy: "load",
		}
	} else if desc.Hydration.Strategy == "" {
		desc.Hydration.Strategy = "load"
	}
	if len(desc.Capabilities) == 0 {
		desc.Capabilities = []string{"reactivity", "directives"}
	}

	filteredState, _ := FilterBrowserHydrationState(publicState, nil)
	cleanState := make(map[string]any, len(filteredState))
	for k, v := range filteredState {
		if k == "__proto__" || k == "constructor" || k == "prototype" {
			continue
		}
		cleanState[k] = PreparePortableHydrationValue(v)
	}
	for i := range desc.Islands {
		if desc.Islands[i].Props != nil {
			fp, _ := FilterBrowserHydrationState(desc.Islands[i].Props, nil)
			desc.Islands[i].Props = fp
		}
	}
	for i := range desc.Companions {
		if desc.Companions[i].Props != nil {
			fp, _ := FilterBrowserHydrationState(desc.Companions[i].Props, nil)
			desc.Companions[i].Props = fp
		}
	}

	canonicalState, err := canonicalStableJSON(cleanState)
	if err != nil {
		return nil, fmt.Errorf("view: failed to serialize universal public state: %w", err)
	}
	if len(canonicalState) > MaxReactiveStateBytes {
		return nil, errors.New("view: universal public state exceeds maximum allowed byte budget")
	}
	stateSum := sha256.Sum256([]byte(canonicalState))
	stateHex := hex.EncodeToString(stateSum[:])

	stateID := desc.ID
	if desc.PublicState != nil && strings.TrimSpace(desc.PublicState.ID) != "" {
		stateID = strings.TrimSpace(desc.PublicState.ID)
	}
	desc.PublicState = &UniversalViewPublicStateMeta{
		ID:     stateID,
		Bytes:  len(canonicalState),
		SHA256: stateHex,
	}

	// Compute SHA-256 of canonical descriptor WITHOUT integrity field
	desc.Integrity = nil
	canonicalNoIntegrity, err := canonicalStableJSON(desc)
	if err != nil {
		return nil, fmt.Errorf("view: failed to serialize universal descriptor: %w", err)
	}
	descSum := sha256.Sum256([]byte(canonicalNoIntegrity))
	descHex := hex.EncodeToString(descSum[:])
	desc.Integrity = &UniversalViewIntegrity{
		Descriptor: descHex,
	}

	canonicalDesc, err := canonicalStableJSON(desc)
	if err != nil {
		return nil, fmt.Errorf("view: failed to serialize signed universal descriptor: %w", err)
	}

	return &UniversalViewBundle{
		ID:               desc.ID,
		Descriptor:       desc,
		StateJSON:        escapeScriptJSON(canonicalState),
		StateSHA256:      stateHex,
		StateBytes:       len(canonicalState),
		DescriptorJSON:   escapeScriptJSON(canonicalDesc),
		DescriptorSHA256: descHex,
	}, nil
}

// RenderUniversalViewScripts renders the companion state <script> and descriptor <script> tags
// with dual `data-rn-*` and `data-rawgo-*` attributes for UniversalViewRuntime.
func RenderUniversalViewScripts(desc UniversalViewDescriptor, publicState map[string]any) (template.HTML, error) {
	bundle, err := BuildUniversalViewBundle(desc, publicState)
	if err != nil {
		return "", err
	}
	idAttr := html.EscapeString(bundle.ID)
	stateIDAttr := html.EscapeString(bundle.Descriptor.PublicState.ID)
	stateHashAttr := html.EscapeString(bundle.StateSHA256)

	var sb strings.Builder
	sb.WriteString(`<script type="application/json" data-rn-universal-state="`)
	sb.WriteString(stateIDAttr)
	sb.WriteString(`" data-rawgo-universal-state="`)
	sb.WriteString(stateIDAttr)
	sb.WriteString(`" data-rn-state-sha256="`)
	sb.WriteString(stateHashAttr)
	sb.WriteString(`" data-rawgo-state-sha256="`)
	sb.WriteString(stateHashAttr)
	sb.WriteString(`">`)
	sb.WriteString(bundle.StateJSON)
	sb.WriteString(`</script>`)
	sb.WriteString("\n")
	sb.WriteString(`<script type="application/json" data-rn-universal-view="`)
	sb.WriteString(idAttr)
	sb.WriteString(`" data-rawgo-universal-view="`)
	sb.WriteString(idAttr)
	sb.WriteString(`">`)
	sb.WriteString(bundle.DescriptorJSON)
	sb.WriteString(`</script>`)
	return template.HTML(sb.String()), nil
}

// UniversalMarkerText emits an SSR text hydration marker range <!--rv:t:id-->escaped<!--/rv:t:id-->
// scanned by HydrationMarkerScanner.js.
func UniversalMarkerText(id int, text string) template.HTML {
	return template.HTML(fmt.Sprintf("<!--rv:t:%d-->%s<!--/rv:t:%d-->", id, html.EscapeString(text), id))
}

// UniversalMarkerHTML emits an SSR HTML hydration marker range <!--rv:h:id-->raw<!--/rv:h:id-->
// scanned by HydrationMarkerScanner.js.
func UniversalMarkerHTML(id int, content template.HTML) template.HTML {
	return template.HTML(fmt.Sprintf("<!--rv:h:%d-->%s<!--/rv:h:%d-->", id, string(content), id))
}
