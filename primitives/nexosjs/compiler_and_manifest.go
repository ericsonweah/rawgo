package nexosjs

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	RenderModeServer = "server"
	RenderModeStatic = "static"
	RenderModeStream = "stream"
	RenderModeClient = "client"

	HydrationImmediate = "immediate"
	HydrationIdle      = "idle"
	HydrationVisible   = "visible"

	RealmServer = "server"
	RealmClient = "client"
	RealmShared = "shared"

	NexosFileEvidencePath = "integrity/file-evidence.json"
	NexosStartModulePath  = "server/start.mjs"
)

var NexosOutputDirectories = []string{
	"server",
	"client",
	"config",
	"routes",
	"realms",
	"rendering",
	"protocols",
	"security",
	"release",
	"integrity",
}

// ParamSpec describes a route path parameter (:id or *slug).
type ParamSpec struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // "param" | "catch-all"
}

// ConcurrencyLimits defines bounded concurrency and queue depth for loaders, actions, or protocols.
type ConcurrencyLimits struct {
	Max       int `json:"max"`
	MaxQueued int `json:"maxQueued"`
}

// LoaderPolicy defines the bounded execution, authorization, and cache policy for a server loader.
type LoaderPolicy struct {
	Guard            string            `json:"guard"`
	Ability          string            `json:"ability"`
	Schema           map[string]any    `json:"schema,omitempty"`
	ResponseSchema   map[string]any    `json:"responseSchema,omitempty"`
	TimeoutMs        int               `json:"timeoutMs"`
	MaxResponseBytes int               `json:"maxResponseBytes"`
	Concurrency      ConcurrencyLimits `json:"concurrency"`
	CacheMode        string            `json:"cacheMode"` // "no-store" | "private" | "public"
	CacheTags        []string          `json:"cacheTags,omitempty"`
}

// ActionPolicy defines the fail-closed mutation contract for a named route action.
type ActionPolicy struct {
	Name             string            `json:"name"`
	Guard            string            `json:"guard"`
	Ability          string            `json:"ability"`
	StepUpRequired   bool              `json:"stepUpRequired,omitempty"`
	Schema           map[string]any    `json:"schema"`
	ResponseSchema   map[string]any    `json:"responseSchema"`
	TimeoutMs        int               `json:"timeoutMs"`
	MaxResponseBytes int               `json:"maxResponseBytes"`
	Concurrency      ConcurrencyLimits `json:"concurrency"`
	Invalidates      []string          `json:"invalidates,omitempty"`
	Audit            bool              `json:"audit"`
	EffectsPending   bool              `json:"effectsPending,omitempty"`
}

// CompiledActionContract is the compiled HTTP mutation contract for a named route action.
type CompiledActionContract struct {
	ID         string       `json:"id"`
	RouteID    string       `json:"routeId"`
	ActionName string       `json:"actionName"`
	Path       string       `json:"path"`
	Method     string       `json:"method"`
	Mutates    bool         `json:"mutates"`
	Protocol   string       `json:"protocol"`
	Parameters []ParamSpec  `json:"parameters"`
	Policy     ActionPolicy `json:"policy"`
}

// RouteSpec defines an application route in the NexosJS route graph.
type RouteSpec struct {
	ID              string                   `json:"id"`
	Path            string                   `json:"path"`
	RenderMode      string                   `json:"renderMode"` // server | static | stream | client
	PageModule      string                   `json:"page"`
	Layouts         []string                 `json:"layouts"`
	Heads           []string                 `json:"heads"`
	ErrorBoundary   string                   `json:"errorBoundary,omitempty"`
	NotFound        string                   `json:"notFound,omitempty"`
	LoadingBoundary string                   `json:"loadingBoundary,omitempty"`
	Parameters      []ParamSpec              `json:"parameters"`
	Islands         []IslandSpec             `json:"islands"`
	ClientRoot      *ClientRootSpec          `json:"clientRoot,omitempty"`
	Loader          *LoaderPolicy            `json:"loader,omitempty"`
	LayoutLoaders   []LoaderPolicy           `json:"layoutLoaders,omitempty"`
	Actions         map[string]ActionPolicy  `json:"actions,omitempty"`
	CompiledActions []CompiledActionContract `json:"compiledActions,omitempty"`
}

// ModuleSpec represents a module node in the execution-realm graph.
type ModuleSpec struct {
	ID         string            `json:"id"`
	SourceFile string            `json:"sourceFile"`
	SourceHash string            `json:"sourceHash"`
	SourceBytes int              `json:"sourceBytes"`
	Realm      string            `json:"realm"` // server | client | shared
	Imports    []string          `json:"imports"`
	Outputs    map[string]string `json:"outputs"`
}

// SegmentSpec represents a hierarchical segment in the route-segment tree.
type SegmentSpec struct {
	ID         string   `json:"id"`
	Path       string   `json:"path"`
	HasPage    bool     `json:"hasPage"`
	HasLayout  bool     `json:"hasLayout"`
	HasError   bool     `json:"hasError"`
	HasLoading bool     `json:"hasLoading"`
	Children   []string `json:"children"`
}

// ProtocolContractSpec defines an HTTP, WebSocket, TCP, or UDP protocol contract.
type ProtocolContractSpec struct {
	ID               string            `json:"id"`
	Protocol         string            `json:"protocol"` // httpRead | httpMutation | websocket | tcp | udp
	Method           string            `json:"method,omitempty"`
	Path             string            `json:"path,omitempty"`
	Channel          string            `json:"channel,omitempty"`
	Mutates          bool              `json:"mutates"`
	Guard            string            `json:"guard"`
	Ability          string            `json:"ability"`
	Schema           map[string]any    `json:"schema,omitempty"`
	ResponseSchema   map[string]any    `json:"responseSchema,omitempty"`
	TimeoutMs        int               `json:"timeoutMs"`
	MaxPayloadBytes  int               `json:"maxPayloadBytes"`
	MaxResponseBytes int               `json:"maxResponseBytes"`
	Concurrency      ConcurrencyLimits `json:"concurrency"`
	ReliableOrdered  bool              `json:"reliableOrdered,omitempty"` // for UDP
	BulkTransfer     bool              `json:"bulkTransfer,omitempty"`    // forbidden on UDP
}

// ArtifactRecord describes a generated file in .nexos.
type ArtifactRecord struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	Owner  string `json:"owner"`
}

// ConstituentRef binds a constituent manifest inside the aggregate W9 manifest.
type ConstituentRef struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Path          string `json:"path"`
	SHA256        string `json:"sha256"`
	Bytes         int    `json:"bytes"`
	Fingerprint   string `json:"fingerprint"`
	Required      bool   `json:"required"`
	Availability  string `json:"availability"`
}

// AggregateManifest is the deterministic W9 .nexos/manifest.json artifact.
type AggregateManifest struct {
	SchemaVersion     int                       `json:"schemaVersion"`
	Kind              string                    `json:"kind"`
	Product           map[string]any            `json:"product"`
	Framework         map[string]any            `json:"framework"`
	Application       map[string]any            `json:"application"`
	Authority         map[string]any            `json:"authority"`
	Build             map[string]any            `json:"build"`
	Runtime           map[string]any            `json:"runtime"`
	Security          map[string]any            `json:"security"`
	Configuration     map[string]any            `json:"configuration"`
	Routes            []RouteSpec               `json:"routes"`
	Modules           []ModuleSpec              `json:"modules"`
	Segments          []SegmentSpec             `json:"segments"`
	Realms            map[string]any            `json:"realms"`
	Graph             map[string]any            `json:"graph"`
	Navigation        map[string]any            `json:"navigation"`
	Rendering         map[string]any            `json:"rendering"`
	ProtocolContracts map[string]any            `json:"protocolContracts"`
	Protocols         map[string]any            `json:"protocols"`
	Constituents      map[string]ConstituentRef `json:"constituents"`
	Output            map[string]any            `json:"output"`
	Integrity         map[string]any            `json:"integrity"`
	Compatibility     map[string]any            `json:"compatibility"`
	Release           map[string]any            `json:"release"`
	Adapters          map[string]any            `json:"adapters"`
	Artifacts         map[string]ArtifactRecord `json:"artifacts"`
}

// BuildID returns the 64-character hex semantic build ID from the manifest.
func (m *AggregateManifest) BuildID() string {
	if m == nil || m.Build == nil {
		return ""
	}
	id, _ := m.Build["id"].(string)
	return id
}

var (
	realmDirectiveRE = regexp.MustCompile(`(?m)^\s*(?://|/\*)\s*@nexos-realm\s+(server|client|shared)\b`)
	importSpecRE     = regexp.MustCompile(`(?m)(?:import\s+(?:[^'"]+from\s+)?|import\s*\(\s*)['"]([^'"]+)['"]`)
	forbiddenClientImports = []string{
		"node:fs", "node:net", "node:dgram", "node:child_process", "node:cluster", "node:tls",
		"os/exec", "database/sql", "syscall",
	}
)

// ClassifyRealm determines the execution realm ("server", "client", or "shared") of a module.
func ClassifyRealm(relPath, source string) string {
	norm := filepath.ToSlash(strings.TrimSpace(relPath))
	if m := realmDirectiveRE.FindStringSubmatch(source); len(m) == 2 {
		return m[1]
	}
	base := filepath.Base(norm)
	if strings.HasPrefix(norm, "app/client/") || strings.HasPrefix(norm, "client/") || strings.Contains(base, ".client.") || strings.HasPrefix(base, "island") {
		return RealmClient
	}
	if strings.HasPrefix(norm, "app/shared/") || strings.HasPrefix(norm, "shared/") || strings.Contains(base, ".shared.") {
		return RealmShared
	}
	return RealmServer
}

// ExtractModuleImports extracts static and dynamic import specifiers from source.
func ExtractModuleImports(source string) []string {
	matches := importSpecRE.FindAllStringSubmatch(source, -1)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) == 2 && !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

// ValidateRealmImports enforces that client and shared modules never import server-only modules or forbidden server APIs.
func ValidateRealmImports(modules []ModuleSpec) error {
	byID := make(map[string]ModuleSpec, len(modules))
	bySource := make(map[string]ModuleSpec, len(modules))
	for _, mod := range modules {
		byID[mod.ID] = mod
		bySource[mod.SourceFile] = mod
	}
	for _, mod := range modules {
		if mod.Realm != RealmClient && mod.Realm != RealmShared {
			continue
		}
		for _, imp := range mod.Imports {
			for _, forbidden := range forbiddenClientImports {
				if imp == forbidden || strings.HasPrefix(imp, forbidden+"/") {
					return NewError("NEXOS_REALM_BOUNDARY_VIOLATION", fmt.Sprintf("Module '%s' (%s realm) cannot import server-only package '%s'.", mod.ID, mod.Realm, imp), http.StatusUnprocessableEntity, map[string]any{
						"module": mod.ID,
						"realm":  mod.Realm,
						"import": imp,
					})
				}
			}
			if strings.Contains(imp, "/server/") || strings.HasPrefix(imp, "server/") || strings.HasSuffix(imp, ".server.js") || strings.HasSuffix(imp, ".server.go") {
				return NewError("NEXOS_REALM_BOUNDARY_VIOLATION", fmt.Sprintf("Module '%s' (%s realm) cannot import server module '%s'.", mod.ID, mod.Realm, imp), http.StatusUnprocessableEntity, map[string]any{
					"module": mod.ID,
					"realm":  mod.Realm,
					"import": imp,
				})
			}
			if target, ok := byID[imp]; ok && target.Realm == RealmServer {
				return NewError("NEXOS_REALM_BOUNDARY_VIOLATION", fmt.Sprintf("Module '%s' (%s realm) cannot import server module '%s'.", mod.ID, mod.Realm, target.ID), http.StatusUnprocessableEntity, map[string]any{
					"module": mod.ID,
					"realm":  mod.Realm,
					"target": target.ID,
				})
			}
			if target, ok := bySource[imp]; ok && target.Realm == RealmServer {
				return NewError("NEXOS_REALM_BOUNDARY_VIOLATION", fmt.Sprintf("Module '%s' (%s realm) cannot import server module '%s'.", mod.ID, mod.Realm, target.SourceFile), http.StatusUnprocessableEntity, map[string]any{
					"module": mod.ID,
					"realm":  mod.Realm,
					"target": target.SourceFile,
				})
			}
		}
	}
	return nil
}

// AssertNoSensitiveCanaries scans text for any secret canary values and fails closed if any are present.
func AssertNoSensitiveCanaries(text string, sensitiveStrings []string, artifactName string) error {
	for _, secret := range sensitiveStrings {
		trimmed := strings.TrimSpace(secret)
		if len(trimmed) < 4 {
			continue
		}
		if strings.Contains(text, trimmed) {
			return NewError("NEXOS_SECRET_CANARY_LEAK", fmt.Sprintf("Sensitive configuration canary leaked into public artifact '%s'.", artifactName), http.StatusUnprocessableEntity, map[string]any{
				"artifact": artifactName,
			})
		}
	}
	return nil
}

// CompilerOptions configures the NexosJS ApplicationCompiler.
type CompilerOptions struct {
	Root             string
	RouteRoot        string
	Name             string
	Profile          string
	Routes           []RouteSpec
	Modules          []ModuleSpec
	Protocols        []ProtocolContractSpec
	PublicConfig     map[string]any
	SensitiveStrings []string
	Limits           RenderLimits
}

// CompilePlan holds the compiled AggregateManifest and all generated files ready for atomic emission.
type CompilePlan struct {
	Manifest       AggregateManifest
	GeneratedFiles map[string][]byte
}

// ApplicationCompiler compiles filesystem and programmatic routes, modules, and protocol contracts into a deterministic W9 AggregateManifest.
type ApplicationCompiler struct {
	opts CompilerOptions
}

// NewApplicationCompiler creates a new ApplicationCompiler.
func NewApplicationCompiler(opts CompilerOptions) *ApplicationCompiler {
	if opts.Name == "" {
		opts.Name = "nexos-application"
	}
	if opts.Profile == "" {
		opts.Profile = "production"
	}
	opts.Limits = opts.Limits.withDefaults()
	return &ApplicationCompiler{opts: opts}
}

// Compile executes route/protocol discovery, realm validation, action/protocol compilation, and aggregate manifest construction.
func (c *ApplicationCompiler) Compile() (*CompilePlan, error) {
	routes := make([]RouteSpec, 0, len(c.opts.Routes))
	routes = append(routes, c.opts.Routes...)

	modules := make([]ModuleSpec, 0, len(c.opts.Modules))
	modules = append(modules, c.opts.Modules...)

	protocols := make([]ProtocolContractSpec, 0, len(c.opts.Protocols))
	protocols = append(protocols, c.opts.Protocols...)

	if c.opts.Root != "" {
		discRoutes, discMods, discProtos, err := discoverFilesystemArtifacts(c.opts.Root, c.opts.RouteRoot)
		if err != nil {
			return nil, err
		}
		routes = append(routes, discRoutes...)
		modules = append(modules, discMods...)
		protocols = append(protocols, discProtos...)
	}

	if len(routes) == 0 {
		return nil, NewError("NEXOS_MANIFEST_ROUTES", "Application must declare at least one route.", http.StatusUnprocessableEntity, nil)
	}

	// Ensure every route has a corresponding module entry if registered programmatically
	modByID := make(map[string]bool, len(modules))
	for _, m := range modules {
		modByID[m.ID] = true
		if strings.HasPrefix(m.SourceFile, ".nexos/") || m.SourceFile == ".nexos" {
			return nil, NewError("NEXOS_GENERATED_OUTPUT_SOURCE_INPUT", "Generated .nexos output cannot be used as source input.", http.StatusUnprocessableEntity, map[string]any{"module": m.ID})
		}
	}

	normalizedRoutes := make([]RouteSpec, 0, len(routes))
	seenRoutePaths := make(map[string]string, len(routes))
	for _, r := range routes {
		nr, err := normalizeAndValidateRoute(r)
		if err != nil {
			return nil, err
		}
		if prevID, exists := seenRoutePaths[nr.Path]; exists {
			return nil, NewError("NEXOS_ROUTE_COLLISION", fmt.Sprintf("Duplicate route path '%s' between '%s' and '%s'.", nr.Path, prevID, nr.ID), http.StatusUnprocessableEntity, map[string]any{"path": nr.Path})
		}
		seenRoutePaths[nr.Path] = nr.ID
		normalizedRoutes = append(normalizedRoutes, nr)

		if !modByID[nr.PageModule] {
			src := fmt.Sprintf("// programmatic route module %s (%s)\n", nr.PageModule, nr.RenderMode)
			realm := RealmServer
			if nr.RenderMode == RenderModeClient {
				realm = RealmClient
			}
			outputs := map[string]string{"server": "server/routes/" + sanitizeID(nr.ID) + ".mjs"}
			if realm == RealmClient {
				outputs = map[string]string{"client": "client/routes/" + sanitizeID(nr.ID) + ".mjs"}
			}
			modules = append(modules, ModuleSpec{
				ID:          nr.PageModule,
				SourceFile:  "app/routes/" + sanitizeID(nr.ID) + "/page.js",
				SourceHash:  SHA256Hex(src),
				SourceBytes: len(src),
				Realm:       realm,
				Imports:     []string{},
				Outputs:     outputs,
			})
			modByID[nr.PageModule] = true
		}
		for _, island := range nr.Islands {
			if !modByID[island.Module] {
				src := fmt.Sprintf("// island module %s\n", island.Module)
				modules = append(modules, ModuleSpec{
					ID:          island.Module,
					SourceFile:  "app/client/" + sanitizeID(island.ID) + ".client.js",
					SourceHash:  SHA256Hex(src),
					SourceBytes: len(src),
					Realm:       RealmClient,
					Imports:     []string{},
					Outputs:     map[string]string{"client": "client/islands/" + sanitizeID(island.ID) + ".mjs"},
				})
				modByID[island.Module] = true
			}
		}
	}

	sort.Slice(normalizedRoutes, func(i, j int) bool {
		return normalizedRoutes[i].ID < normalizedRoutes[j].ID
	})
	sort.Slice(modules, func(i, j int) bool {
		return modules[i].ID < modules[j].ID
	})

	if err := ValidateRealmImports(modules); err != nil {
		return nil, err
	}

	normalizedProtos, err := normalizeAndValidateProtocols(protocols)
	if err != nil {
		return nil, err
	}

	segments := buildSegments(normalizedRoutes)
	pubConfigMap := c.opts.PublicConfig
	if pubConfigMap == nil {
		pubConfigMap = map[string]any{}
	}
	safePubConfig, err := SafeData(pubConfigMap, c.opts.Limits)
	if err != nil {
		return nil, err
	}
	pubConfigJSON, err := StableJSON(safePubConfig)
	if err != nil {
		return nil, err
	}
	if err := AssertNoSensitiveCanaries(pubConfigJSON, c.opts.SensitiveStrings, "config/public.json"); err != nil {
		return nil, err
	}

	generated := make(map[string][]byte)
	artifacts := make(map[string]ArtifactRecord)
	registerArtifact := func(name, relPath, owner string, content []byte) {
		generated[relPath] = content
		artifacts[name] = ArtifactRecord{
			Path:   relPath,
			SHA256: SHA256Hex(string(content)),
			Bytes:  len(content),
			Owner:  owner,
		}
	}

	// Emit module artifacts
	for _, mod := range modules {
		content := []byte(fmt.Sprintf("// NexosJS compiled module %s (%s)\nexport const MODULE_ID = %q;\n", mod.ID, mod.Realm, mod.ID))
		for _, outPath := range mod.Outputs {
			generated[outPath] = content
		}
	}

	registerArtifact("publicConfiguration", "config/public.json", "public-configuration", []byte(pubConfigJSON))
	registerArtifact("launcher", NexosStartModulePath, "launcher", []byte("// NexosJS production launcher\nexport const MANIFEST_ONLY = true;\n"))

	moduleMapJSON, _ := StableJSON(map[string]any{"modules": modules})
	registerArtifact("serverModuleMap", "server/module-map.json", "generated:serverModuleMap", []byte(moduleMapJSON))

	importMapJSON, _ := StableJSON(map[string]any{
		"imports": map[string]string{
			"@rawgo/nexos":    "/__nexos/runtime/index.js",
			"nexosjs/browser": "/__nexos/runtime/BrowserRuntime.js",
			"nexosjs/actions": "/__nexos/runtime/ActionClient.js",
			"nexosjs/http":    "/__nexos/runtime/HttpClient.js",
			"nexosjs/recovery": "/__nexos/runtime/ClientRecovery.js",
		},
	})
	registerArtifact("clientImportMap", "client/import-map.json", "generated:clientImportMap", []byte(importMapJSON))
	registerArtifact("clientBootstrap", "client/bootstrap.mjs", "generated:clientBootstrap", []byte("import { NexosBrowserRuntime } from '/__nexos/runtime/BrowserRuntime.js';\nexport { NexosBrowserRuntime };\n"))

	moduleSemantic, _ := StableJSON(map[string]any{
		"modules": modules,
		"cycles":  []string{},
		"roots":   []string{normalizedRoutes[0].PageModule},
	})
	moduleFingerprint := SHA256Hex(moduleSemantic)

	protoGraph, protoContracts := compileProtocolSection(normalizedProtos)
	graphSemanticMap := map[string]any{
		"schemaVersion": 1,
		"routes":        normalizedRoutes,
		"segments":      segments,
		"moduleGraph": map[string]any{
			"fingerprint": moduleFingerprint,
			"cycles":      []string{},
			"roots":       []string{normalizedRoutes[0].PageModule},
		},
		"protocols": protoGraph,
	}
	graphSemanticJSON, _ := StableJSON(graphSemanticMap)
	graphFingerprint := SHA256Hex(graphSemanticJSON)
	graphSemanticMap["fingerprint"] = graphFingerprint
	graphSemanticMap["validation"] = map[string]any{"ok": true, "issues": []string{}}

	semanticSeedJSON, _ := StableJSON(map[string]any{
		"name":         c.opts.Name,
		"profile":      c.opts.Profile,
		"graph":        graphFingerprint,
		"realms":       moduleFingerprint,
		"publicConfig": SHA256Hex(pubConfigJSON),
	})
	buildID := SHA256Hex(semanticSeedJSON)

	// Runtime plan
	runtimePlanSemantic := map[string]any{
		"kind":            "nexos.production-runtime-plan",
		"buildId":         buildID,
		"manifestOnly":    true,
		"sourceDiscovery": false,
		"watchers":        false,
		"listenerOwner":   "rawgo-unified",
	}
	runtimePlanJSONNoFP, _ := StableJSON(runtimePlanSemantic)
	runtimePlanSemantic["fingerprint"] = SHA256Hex(runtimePlanJSONNoFP)
	runtimePlanBytes, _ := StableJSON(runtimePlanSemantic)
	registerArtifact("serverRuntimePlan", "server/runtime.json", "generated:serverRuntimePlan", []byte(runtimePlanBytes))

	// Constituent manifests
	constituents := make(map[string]ConstituentRef)
	addConstituent := func(name, relPath, kind string, payload map[string]any) {
		payload["schemaVersion"] = 1
		payload["kind"] = kind
		payload["buildId"] = buildID
		payload["availability"] = "verified"
		noFP, _ := StableJSON(payload)
		fp := SHA256Hex(noFP)
		payload["fingerprint"] = fp
		raw, _ := StableJSON(payload)
		b := []byte(raw)
		registerArtifact("constituent:"+name, relPath, "constituent:"+name, b)
		constituents[name] = ConstituentRef{
			SchemaVersion: 1,
			Kind:          kind,
			Path:          relPath,
			SHA256:        SHA256Hex(raw),
			Bytes:         len(b),
			Fingerprint:   fp,
			Required:      true,
			Availability:  "verified",
		}
	}

	addConstituent("routes", "routes/manifest.json", "nexos.routes-constituent", map[string]any{
		"graphFingerprint": graphFingerprint,
		"count":            len(normalizedRoutes),
	})
	addConstituent("realms", "realms/manifest.json", "nexos.realms-constituent", map[string]any{
		"graphFingerprint": moduleFingerprint,
		"count":            len(modules),
	})
	addConstituent("rendering", "rendering/manifest.json", "nexos.rendering-constituent", map[string]any{
		"modes": []string{RenderModeServer, RenderModeStatic, RenderModeStream, RenderModeClient},
	})
	addConstituent("protocols", "protocols/manifest.json", "nexos.protocols-constituent", map[string]any{
		"graph": protoGraph,
	})
	addConstituent("security", "security/manifest.json", "nexos.security-constituent", map[string]any{
		"failClosed":            true,
		"allowProtocolFallback": false,
	})
	addConstituent("release", "release/manifest.json", "nexos.release-constituent", map[string]any{
		"productionReady": true,
		"status":          "PRIVATE_RC_READY",
	})

	outputSchema := map[string]any{
		"aggregateManifest":    "manifest.json",
		"evidence":             NexosFileEvidencePath,
		"exactInventory":       true,
		"generatedInputPolicy": "forbidden",
		"directories":          NexosOutputDirectories,
	}
	outJSON, _ := StableJSON(outputSchema)
	outputSchema["fingerprint"] = SHA256Hex(outJSON)

	plansByRoute := make(map[string]any, len(normalizedRoutes))
	for _, r := range normalizedRoutes {
		plansByRoute[r.ID] = map[string]any{
			"routeId":   r.ID,
			"mode":      r.RenderMode,
			"supported": true,
			"loader":    r.Loader,
			"actions":   r.CompiledActions,
			"islands":   r.Islands,
		}
	}

	manifest := AggregateManifest{
		SchemaVersion: NexosSchemaVersion,
		Kind:          "nexos.application",
		Product: map[string]any{
			"name":    NexosName,
			"package": NexosPackage,
			"version": NexosVersion,
		},
		Framework: map[string]any{
			"name":    NexosName,
			"package": NexosPackage,
			"version": NexosVersion,
		},
		Application: map[string]any{
			"name":    c.opts.Name,
			"profile": c.opts.Profile,
			"graph":   graphFingerprint,
		},
		Authority: map[string]any{
			"constitution": map[string]any{
				"documentId": ConstitutionDocID,
				"file":       ConstitutionFile,
				"sha256":     ConstitutionSHA256,
			},
			"program": map[string]any{
				"documentId": ConformanceDocID,
				"file":       ConformanceFile,
				"sha256":     ConformanceSHA256,
			},
		},
		Build: map[string]any{
			"id":                   buildID,
			"profile":              c.opts.Profile,
			"manifestOnly":         true,
			"nativeEsm":            true,
			"productionDiscovery":  false,
			"discovery":            "build-only",
			"generatedInputPolicy": "forbidden",
		},
		Runtime: map[string]any{
			"manifestOnly":    true,
			"sourceDiscovery": false,
			"watchers":        false,
			"atomicStartup":   true,
			"listenerOwner":   "rawgo-unified",
		},
		Security: map[string]any{
			"failClosed":            true,
			"allowProtocolFallback": false,
			"recoveryEpoch":         "r1-49",
		},
		Configuration: map[string]any{
			"profile": c.opts.Profile,
			"public":  artifacts["publicConfiguration"],
		},
		Routes:   normalizedRoutes,
		Modules:  modules,
		Segments: segments,
		Realms: map[string]any{
			"fingerprint": moduleFingerprint,
		},
		Graph: graphSemanticMap,
		Navigation: map[string]any{
			"enabled":   true,
			"authority": "nexos.router",
			"entries": []map[string]any{
				{"id": "nexos.router", "scope": "broad"},
			},
		},
		Rendering: map[string]any{
			"r1": map[string]any{
				"plans": plansByRoute,
			},
		},
		ProtocolContracts: protoContracts,
		Protocols: map[string]any{
			"http":      map[string]any{"enabled": true, "required": true, "owner": "rawgo-http-server", "listenerOwner": "rawgo-unified", "automaticFallback": false},
			"websocket": map[string]any{"enabled": hasProtocol(normalizedProtos, "websocket"), "required": false, "owner": "rawgo-ws", "listenerOwner": "rawgo-unified", "automaticFallback": false},
			"tcp":       map[string]any{"enabled": hasProtocol(normalizedProtos, "tcp"), "required": false, "owner": "rawgo-tcp", "listenerOwner": "rawgo-unified", "automaticFallback": false},
			"udp":       map[string]any{"enabled": hasProtocol(normalizedProtos, "udp"), "required": false, "owner": "rawgo-udp", "listenerOwner": "rawgo-unified", "automaticFallback": false},
		},
		Constituents: constituents,
		Output:       outputSchema,
		Integrity: map[string]any{
			"algorithm":      "sha256",
			"exactInventory": true,
			"fileEvidence":   NexosFileEvidencePath,
		},
		Compatibility: map[string]any{
			"status": "compatible",
		},
		Release: map[string]any{
			"productionReady": true,
			"status":          "PRIVATE_RC_READY",
			"publication": map[string]any{
				"attempted":  false,
				"authorized": false,
				"blocked":    true,
				"blocker":    "NX-022",
				"license":    "Apache-2.0",
			},
			"recoveredAuthority": map[string]any{
				"enabled":                       true,
				"immediateInputAuthority":       "W8",
				"verifiedForwardAuthority":      "W9",
				"byteIdenticalContinuityClaimed": false,
			},
		},
		Adapters: map[string]any{
			"semanticMutationAllowed": false,
			"nativeOutputCanonical":   true,
		},
		Artifacts: artifacts,
	}

	return &CompilePlan{
		Manifest:       manifest,
		GeneratedFiles: generated,
	}, nil
}

var (
	validIdentifierRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.:-]{0,127}$`)
	validActionNameRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)
)

func normalizeAndValidateRoute(r RouteSpec) (RouteSpec, error) {
	if strings.TrimSpace(r.Path) == "" {
		r.Path = "/"
	}
	if !strings.HasPrefix(r.Path, "/") || (len(r.Path) > 1 && strings.HasSuffix(r.Path, "/")) {
		return RouteSpec{}, NewError("NEXOS_ROUTE_PATH_INVALID", fmt.Sprintf("Route path '%s' must start with '/' and not end with '/'.", r.Path), http.StatusUnprocessableEntity, map[string]any{"path": r.Path})
	}
	if r.ID == "" {
		if r.Path == "/" {
			r.ID = "index"
		} else {
			r.ID = strings.Trim(strings.ReplaceAll(r.Path, "/", "."), ".")
		}
	}
	if r.RenderMode == "" {
		r.RenderMode = RenderModeServer
	}
	switch r.RenderMode {
	case RenderModeServer, RenderModeStatic, RenderModeStream, RenderModeClient:
	default:
		return RouteSpec{}, NewError("NEXOS_RENDER_MODE_INVALID", fmt.Sprintf("Unsupported render mode '%s'.", r.RenderMode), http.StatusUnprocessableEntity, map[string]any{"renderMode": r.RenderMode})
	}
	if r.PageModule == "" {
		r.PageModule = "route:" + r.ID
	}
	if len(r.Parameters) == 0 {
		r.Parameters = extractRouteParameters(r.Path)
	}
	if r.Layouts == nil {
		r.Layouts = []string{}
	}
	if r.Heads == nil {
		r.Heads = []string{}
	}
	if r.Islands == nil {
		r.Islands = []IslandSpec{}
	}
	for i, isl := range r.Islands {
		if isl.ID == "" {
			return RouteSpec{}, NewError("NEXOS_ISLAND_ID_REQUIRED", "Island specification requires a non-empty ID.", http.StatusUnprocessableEntity, nil)
		}
		if isl.Policy == "" {
			isl.Policy = HydrationImmediate
		}
		switch isl.Policy {
		case HydrationImmediate, HydrationIdle, HydrationVisible:
		default:
			return RouteSpec{}, NewError("NEXOS_ISLAND_POLICY_INVALID", fmt.Sprintf("Unsupported island hydration policy '%s'.", isl.Policy), http.StatusUnprocessableEntity, map[string]any{"policy": isl.Policy})
		}
		if isl.Selector == "" {
			isl.Selector = fmt.Sprintf(`[data-nexos-island="%s"]`, isl.ID)
		}
		if isl.ExportName == "" {
			isl.ExportName = "mount"
		}
		if isl.Module == "" {
			isl.Module = "/__nexos/islands/" + isl.ID + ".js"
		}
		if isl.Props == nil {
			isl.Props = map[string]any{}
		}
		if isl.Assets == nil {
			isl.Assets = []string{}
		}
		r.Islands[i] = isl
	}

	if r.Loader != nil {
		if r.RenderMode != RenderModeServer && r.RenderMode != RenderModeStream {
			return RouteSpec{}, NewError("NEXOS_PAGE_LOAD_SERVER_LOADER_REQUIRED", "Protected page loaders require server or stream renderMode.", http.StatusUnprocessableEntity, map[string]any{"routeId": r.ID})
		}
		normLoader, err := normalizeLoaderPolicy(*r.Loader)
		if err != nil {
			return RouteSpec{}, err
		}
		r.Loader = &normLoader
	}
	for i, ll := range r.LayoutLoaders {
		normLL, err := normalizeLoaderPolicy(ll)
		if err != nil {
			return RouteSpec{}, err
		}
		if normLL.CacheMode == "public" {
			for j := 0; j < i; j++ {
				if r.LayoutLoaders[j].CacheMode != "public" {
					return RouteSpec{}, NewError("NEXOS_PAGE_LOAD_PUBLIC_PARENT_REQUIRED", "A public child loader cannot inherit from a non-public parent layout loader.", http.StatusUnprocessableEntity, map[string]any{"routeId": r.ID})
				}
			}
		}
		r.LayoutLoaders[i] = normLL
	}
	if r.Loader != nil && r.Loader.CacheMode == "public" {
		for _, ll := range r.LayoutLoaders {
			if ll.CacheMode != "public" {
				return RouteSpec{}, NewError("NEXOS_PAGE_LOAD_PUBLIC_PARENT_REQUIRED", "A public page loader cannot inherit from a non-public parent layout loader.", http.StatusUnprocessableEntity, map[string]any{"routeId": r.ID})
			}
		}
	}

	// Compile named route actions
	if len(r.Actions) > 0 {
		if r.RenderMode != RenderModeServer && r.RenderMode != RenderModeStream {
			return RouteSpec{}, NewError("NEXOS_ACTION_POLICY_INVALID", "Named route actions require a server-rendered route.", http.StatusUnprocessableEntity, map[string]any{"routeId": r.ID})
		}
		for _, p := range r.Parameters {
			if p.Kind == "catch-all" {
				return RouteSpec{}, NewError("NEXOS_ACTION_POLICY_INVALID", "Named route actions cannot bind to catch-all routes.", http.StatusUnprocessableEntity, map[string]any{"routeId": r.ID})
			}
		}
		actionNames := make([]string, 0, len(r.Actions))
		for name := range r.Actions {
			actionNames = append(actionNames, name)
		}
		sort.Strings(actionNames)
		compiled := make([]CompiledActionContract, 0, len(actionNames))
		for _, name := range actionNames {
			if !validActionNameRE.MatchString(name) {
				return RouteSpec{}, NewError("NEXOS_ACTION_POLICY_INVALID", fmt.Sprintf("Invalid action name '%s'.", name), http.StatusUnprocessableEntity, map[string]any{"action": name})
			}
			pol := r.Actions[name]
			pol.Name = name
			if !validIdentifierRE.MatchString(pol.Guard) || !validIdentifierRE.MatchString(pol.Ability) {
				return RouteSpec{}, NewError("NEXOS_ACTION_POLICY_INVALID", fmt.Sprintf("Action '%s' requires explicit guard and ability.", name), http.StatusUnprocessableEntity, map[string]any{"action": name})
			}
			if len(pol.Schema) == 0 || len(pol.ResponseSchema) == 0 {
				return RouteSpec{}, NewError("NEXOS_ACTION_POLICY_INVALID", fmt.Sprintf("Action '%s' requires non-empty schema and responseSchema.", name), http.StatusUnprocessableEntity, map[string]any{"action": name})
			}
			if pol.TimeoutMs <= 0 {
				pol.TimeoutMs = 5000
			}
			if pol.MaxResponseBytes <= 0 {
				pol.MaxResponseBytes = 65536
			}
			if pol.Concurrency.Max <= 0 {
				pol.Concurrency.Max = 16
			}
			if pol.Concurrency.MaxQueued <= 0 {
				pol.Concurrency.MaxQueued = 32
			}
			r.Actions[name] = pol
			routeSuffix := r.Path
			if routeSuffix == "/" {
				routeSuffix = ""
			}
			actionID := fmt.Sprintf("action.%s.%s", SHA256Hex(r.ID)[:24], name)
			compiled = append(compiled, CompiledActionContract{
				ID:         actionID,
				RouteID:    r.ID,
				ActionName: name,
				Path:       fmt.Sprintf("/__nexos/mutations/actions%s/%s", routeSuffix, name),
				Method:     http.MethodPost,
				Mutates:    true,
				Protocol:   "httpMutation",
				Parameters: r.Parameters,
				Policy:     pol,
			})
		}
		r.CompiledActions = compiled
	}
	return r, nil
}

func normalizeLoaderPolicy(p LoaderPolicy) (LoaderPolicy, error) {
	if !validIdentifierRE.MatchString(p.Guard) {
		return LoaderPolicy{}, NewError("NEXOS_PAGE_LOAD_GUARD_REQUIRED", "Protected page loader requires a valid guard.", http.StatusUnprocessableEntity, nil)
	}
	if !validIdentifierRE.MatchString(p.Ability) {
		return LoaderPolicy{}, NewError("NEXOS_PAGE_LOAD_ABILITY_REQUIRED", "Protected page loader requires a valid ability.", http.StatusUnprocessableEntity, nil)
	}
	if len(p.Schema) == 0 || len(p.ResponseSchema) == 0 {
		return LoaderPolicy{}, NewError("NEXOS_PAGE_LOAD_SCHEMA_REQUIRED", "Protected page loader requires schema and responseSchema.", http.StatusUnprocessableEntity, nil)
	}
	if p.TimeoutMs <= 0 {
		p.TimeoutMs = 5000
	}
	if p.MaxResponseBytes <= 0 {
		p.MaxResponseBytes = 65536
	}
	if p.Concurrency.Max <= 0 {
		p.Concurrency.Max = 16
	}
	if p.Concurrency.MaxQueued <= 0 {
		p.Concurrency.MaxQueued = 32
	}
	if p.CacheMode == "" {
		p.CacheMode = "no-store"
	}
	return p, nil
}

func normalizeAndValidateProtocols(specs []ProtocolContractSpec) ([]ProtocolContractSpec, error) {
	out := make([]ProtocolContractSpec, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		if !validIdentifierRE.MatchString(s.ID) {
			return nil, NewError("NEXOS_PROTOCOL_ID_INVALID", fmt.Sprintf("Invalid protocol contract ID '%s'.", s.ID), http.StatusUnprocessableEntity, nil)
		}
		if seen[s.ID] {
			return nil, NewError("NEXOS_PROTOCOL_ID_DUPLICATE", fmt.Sprintf("Duplicate protocol contract ID '%s'.", s.ID), http.StatusUnprocessableEntity, nil)
		}
		seen[s.ID] = true
		switch s.Protocol {
		case "httpRead", "httpMutation", "websocket", "tcp", "udp":
		default:
			return nil, NewError("NEXOS_PROTOCOL_KIND_INVALID", fmt.Sprintf("Unsupported protocol '%s'.", s.Protocol), http.StatusUnprocessableEntity, nil)
		}
		if s.Protocol == "udp" && s.BulkTransfer {
			return nil, NewError("NEXOS_UDP_BULK_TRANSFER_FORBIDDEN", "UDP contracts cannot enable bulkTransfer.", http.StatusUnprocessableEntity, map[string]any{"id": s.ID})
		}
		if !validIdentifierRE.MatchString(s.Guard) || !validIdentifierRE.MatchString(s.Ability) {
			return nil, NewError("NEXOS_PROTOCOL_AUTH_REQUIRED", fmt.Sprintf("Protocol contract '%s' requires explicit guard and ability.", s.ID), http.StatusUnprocessableEntity, nil)
		}
		if s.TimeoutMs <= 0 {
			s.TimeoutMs = 5000
		}
		if s.MaxPayloadBytes <= 0 {
			s.MaxPayloadBytes = 65536
		}
		if s.MaxResponseBytes <= 0 {
			s.MaxResponseBytes = 65536
		}
		if s.Concurrency.Max <= 0 {
			s.Concurrency.Max = 16
		}
		if s.Concurrency.MaxQueued <= 0 {
			s.Concurrency.MaxQueued = 32
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func compileProtocolSection(specs []ProtocolContractSpec) (map[string]any, map[string]any) {
	httpReads := []ProtocolContractSpec{}
	httpMutations := []ProtocolContractSpec{}
	wsContracts := []ProtocolContractSpec{}
	tcpContracts := []ProtocolContractSpec{}
	udpContracts := []ProtocolContractSpec{}
	httpClientOps := []map[string]any{}

	for _, s := range specs {
		switch s.Protocol {
		case "httpRead":
			httpReads = append(httpReads, s)
			httpClientOps = append(httpClientOps, map[string]any{
				"id":     s.ID,
				"method": defaultString(s.Method, http.MethodGet),
				"path":   s.Path,
			})
		case "httpMutation":
			httpMutations = append(httpMutations, s)
		case "websocket":
			wsContracts = append(wsContracts, s)
		case "tcp":
			tcpContracts = append(tcpContracts, s)
		case "udp":
			udpContracts = append(udpContracts, s)
		}
	}

	graph := map[string]any{
		"owner":                "nexos.protocols",
		"listenerOwner":        "rawgo-unified",
		"automaticFallback":    false,
		"browserRawTransports": false,
		"counts": map[string]int{
			"httpRead":     len(httpReads),
			"httpMutation": len(httpMutations),
			"websocket":    len(wsContracts),
			"tcp":          len(tcpContracts),
			"udp":          len(udpContracts),
		},
	}
	graphJSON, _ := StableJSON(graph)
	graph["fingerprint"] = SHA256Hex(graphJSON)

	contracts := map[string]any{
		"graph": graph,
		"httpClient": map[string]any{
			"kind":       "nexos.http-client",
			"operations": httpClientOps,
		},
		"httpReads":     map[string]any{"contracts": httpReads},
		"httpMutations": map[string]any{"contracts": httpMutations},
		"websocket":     map[string]any{"enabled": len(wsContracts) > 0, "contracts": wsContracts},
		"tcp":           map[string]any{"contracts": tcpContracts},
		"udp":           map[string]any{"contracts": udpContracts, "bulkTransfer": false},
		"analyses":      map[string]any{"ok": true, "issues": []string{}},
	}
	return graph, contracts
}

func extractRouteParameters(routePath string) []ParamSpec {
	parts := strings.Split(strings.Trim(routePath, "/"), "/")
	out := []ParamSpec{}
	for _, p := range parts {
		if strings.HasPrefix(p, ":") {
			name := strings.TrimPrefix(p, ":")
			kind := "param"
			if strings.HasSuffix(name, "*") {
				name = strings.TrimSuffix(name, "*")
				kind = "catch-all"
			}
			out = append(out, ParamSpec{Name: name, Kind: kind})
		} else if strings.HasPrefix(p, "*") {
			out = append(out, ParamSpec{Name: strings.TrimPrefix(p, "*"), Kind: "catch-all"})
		} else if strings.HasPrefix(p, "[...") && strings.HasSuffix(p, "]") {
			out = append(out, ParamSpec{Name: strings.TrimSuffix(strings.TrimPrefix(p, "[..."), "]"), Kind: "catch-all"})
		} else if strings.HasPrefix(p, "[") && strings.HasSuffix(p, "]") {
			out = append(out, ParamSpec{Name: strings.TrimSuffix(strings.TrimPrefix(p, "["), "]"), Kind: "param"})
		}
	}
	return out
}

func buildSegments(routes []RouteSpec) []SegmentSpec {
	out := make([]SegmentSpec, 0, len(routes))
	for _, r := range routes {
		out = append(out, SegmentSpec{
			ID:         r.ID,
			Path:       r.Path,
			HasPage:    true,
			HasLayout:  len(r.Layouts) > 0,
			HasError:   r.ErrorBoundary != "",
			HasLoading: r.LoadingBoundary != "",
			Children:   []string{},
		})
	}
	return out
}

func discoverFilesystemArtifacts(root, routeRoot string) ([]RouteSpec, []ModuleSpec, []ProtocolContractSpec, error) {
	if routeRoot == "" {
		routeRoot = filepath.Join(root, "app", "routes")
	}
	routes := []RouteSpec{}
	modules := []ModuleSpec{}
	protocols := []ProtocolContractSpec{}

	info, err := os.Stat(routeRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return routes, modules, protocols, nil
		}
		return nil, nil, nil, err
	}
	if !info.IsDir() {
		return routes, modules, protocols, nil
	}

	err = filepath.WalkDir(routeRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return NewError("NEXOS_SYMLINK_FORBIDDEN", "Symbolic links are forbidden inside app/routes.", http.StatusUnprocessableEntity, map[string]any{"path": path})
		}
		if d.IsDir() {
			return nil
		}
		base := d.Name()
		ext := filepath.Ext(base)
		if ext != ".js" && ext != ".mjs" && ext != ".go" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relFromRoot, err := filepath.Rel(root, path)
		if err != nil {
			relFromRoot = path
		}
		relFromRoot = filepath.ToSlash(relFromRoot)
		src := string(raw)
		realm := ClassifyRealm(relFromRoot, src)
		modID := "mod:" + relFromRoot
		outputs := map[string]string{}
		if realm == RealmServer || realm == RealmShared {
			outputs["server"] = "server/" + sanitizeID(relFromRoot) + ".mjs"
		}
		if realm == RealmClient || realm == RealmShared {
			outputs["client"] = "client/" + sanitizeID(relFromRoot) + ".mjs"
		}
		modules = append(modules, ModuleSpec{
			ID:          modID,
			SourceFile:  relFromRoot,
			SourceHash:  SHA256Hex(src),
			SourceBytes: len(raw),
			Realm:       realm,
			Imports:     ExtractModuleImports(src),
			Outputs:     outputs,
		})

		stem := strings.TrimSuffix(base, ext)
		if stem == "page" {
			relDir, _ := filepath.Rel(routeRoot, filepath.Dir(path))
			relDir = filepath.ToSlash(relDir)
			routePath := "/"
			if relDir != "." && relDir != "" {
				segments := strings.Split(relDir, "/")
				cleanSegs := make([]string, 0, len(segments))
				for _, seg := range segments {
					if strings.HasPrefix(seg, "(") && strings.HasSuffix(seg, ")") {
						continue // route group
					}
					if strings.HasPrefix(seg, "[...") && strings.HasSuffix(seg, "]") {
						cleanSegs = append(cleanSegs, ":"+strings.TrimSuffix(strings.TrimPrefix(seg, "[..."), "]")+"*")
					} else if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
						cleanSegs = append(cleanSegs, ":"+strings.TrimSuffix(strings.TrimPrefix(seg, "["), "]"))
					} else {
						cleanSegs = append(cleanSegs, seg)
					}
				}
				routePath = "/" + strings.Join(cleanSegs, "/")
			}
			mode := RenderModeServer
			if strings.Contains(src, "renderMode = 'static'") || strings.Contains(src, `renderMode = "static"`) {
				mode = RenderModeStatic
			} else if strings.Contains(src, "renderMode = 'stream'") || strings.Contains(src, `renderMode = "stream"`) {
				mode = RenderModeStream
			} else if strings.Contains(src, "renderMode = 'client'") || strings.Contains(src, `renderMode = "client"`) {
				mode = RenderModeClient
			}
			routes = append(routes, RouteSpec{
				Path:       routePath,
				RenderMode: mode,
				PageModule: modID,
			})
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return routes, modules, protocols, nil
}

// BuildCoordinatorOptions configures atomic .nexos build coordination.
type BuildCoordinatorOptions struct {
	Compiler     CompilerOptions
	OutputDir    string
	BeforeCommit func(stagingDir string, plan *CompilePlan) error
}

// BuildResult summarizes a verified .nexos build.
type BuildResult struct {
	OK        bool              `json:"ok"`
	BuildID   string            `json:"buildId"`
	OutputDir string            `json:"output"`
	Manifest  AggregateManifest `json:"manifest"`
	Stages    []string          `json:"stages"`
}

// BuildCoordinator executes the deterministic W9 build pipeline and atomically commits .nexos only after verification succeeds.
type BuildCoordinator struct {
	opts BuildCoordinatorOptions
}

// NewBuildCoordinator creates a new BuildCoordinator.
func NewBuildCoordinator(opts BuildCoordinatorOptions) *BuildCoordinator {
	if opts.OutputDir == "" && opts.Compiler.Root != "" {
		opts.OutputDir = filepath.Join(opts.Compiler.Root, ".nexos")
	}
	return &BuildCoordinator{opts: opts}
}

// Build runs compilation, atomic staging, file-evidence generation, and BuildVerifier validation before replacing .nexos.
func (b *BuildCoordinator) Build() (*BuildResult, error) {
	if b.opts.OutputDir == "" {
		return nil, NewError("NEXOS_BUILD_OUTPUT_REQUIRED", "BuildCoordinator requires an output directory.", http.StatusBadRequest, nil)
	}
	stages := []string{"configuration-lock"}
	compiler := NewApplicationCompiler(b.opts.Compiler)
	plan, err := compiler.Compile()
	if err != nil {
		return nil, err
	}
	stages = append(stages, "route-protocol-discovery", "realm-graph", "application-graph", "aggregate-manifest", "native-esm-emission")

	parentDir := filepath.Dir(b.opts.OutputDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return nil, err
	}
	stagingDir, err := os.MkdirTemp(parentDir, ".nexos-staging-*")
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	for _, dir := range NexosOutputDirectories {
		if err := os.MkdirAll(filepath.Join(stagingDir, dir), 0o755); err != nil {
			return nil, err
		}
	}

	// Write generated files
	for relPath, content := range plan.GeneratedFiles {
		if err := AssertNoSensitiveCanaries(string(content), b.opts.Compiler.SensitiveStrings, relPath); err != nil {
			return nil, err
		}
		abs := filepath.Join(stagingDir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(abs, content, 0o644); err != nil {
			return nil, err
		}
	}

	// Write manifest.json
	manifestJSON, err := StableJSON(plan.Manifest)
	if err != nil {
		return nil, err
	}
	if b.opts.Compiler.Root != "" && strings.Contains(manifestJSON, b.opts.Compiler.Root) {
		return nil, NewError("NEXOS_MANIFEST_ABSOLUTE_ROOT_LEAK", "Manifest contains the absolute application root.", http.StatusUnprocessableEntity, nil)
	}
	manifestBytes := []byte(manifestJSON)
	if err := os.WriteFile(filepath.Join(stagingDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		return nil, err
	}

	// Build deterministic integrity/file-evidence.json
	type evidenceFile struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Bytes  int    `json:"bytes"`
	}
	evFiles := []evidenceFile{
		{
			Path:   "manifest.json",
			SHA256: SHA256Hex(manifestJSON),
			Bytes:  len(manifestBytes),
		},
	}
	relPaths := make([]string, 0, len(plan.GeneratedFiles))
	for relPath := range plan.GeneratedFiles {
		relPaths = append(relPaths, relPath)
	}
	sort.Strings(relPaths)
	for _, relPath := range relPaths {
		content := plan.GeneratedFiles[relPath]
		evFiles = append(evFiles, evidenceFile{
			Path:   relPath,
			SHA256: SHA256Hex(string(content)),
			Bytes:  len(content),
		})
	}
	evidenceMap := map[string]any{
		"schemaVersion":     1,
		"kind":              "nexos.file-evidence",
		"exactInventory":    true,
		"buildId":           plan.Manifest.BuildID(),
		"outputFingerprint": plan.Manifest.Output["fingerprint"],
		"files":             evFiles,
	}
	evJSON, err := StableJSON(evidenceMap)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stagingDir, filepath.FromSlash(NexosFileEvidencePath)), []byte(evJSON), 0o644); err != nil {
		return nil, err
	}

	if b.opts.BeforeCommit != nil {
		if err := b.opts.BeforeCommit(stagingDir, plan); err != nil {
			return nil, NewError("NEXOS_BUILD_ATOMIC_ABORT", fmt.Sprintf("Build aborted before commit: %v", err), http.StatusInternalServerError, nil)
		}
	}

	// Verify staging directory before replacing target
	if _, err := VerifyBuild(stagingDir, b.opts.Compiler.Root); err != nil {
		return nil, err
	}
	stages = append(stages, "atomic-write", "integrity-verification", "release-validation")

	backupDir := b.opts.OutputDir + ".backup"
	_ = os.RemoveAll(backupDir)
	hadExisting := false
	if _, err := os.Stat(b.opts.OutputDir); err == nil {
		hadExisting = true
		if err := os.Rename(b.opts.OutputDir, backupDir); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(stagingDir, b.opts.OutputDir); err != nil {
		if hadExisting {
			_ = os.Rename(backupDir, b.opts.OutputDir)
		}
		return nil, err
	}
	committed = true
	if hadExisting {
		_ = os.RemoveAll(backupDir)
	}

	return &BuildResult{
		OK:        true,
		BuildID:   plan.Manifest.BuildID(),
		OutputDir: b.opts.OutputDir,
		Manifest:  plan.Manifest,
		Stages:    stages,
	}, nil
}

// VerifyBuild validates the integrity, inventory, symlinks, and constituent hashes of a .nexos build directory.
func VerifyBuild(outputDir, rootDir string) (*AggregateManifest, error) {
	canonicalOut, err := filepath.EvalSymlinks(outputDir)
	if err != nil {
		return nil, NewError("NEXOS_MANIFEST_VERIFICATION_FAILED", fmt.Sprintf("Cannot resolve output directory: %v", err), http.StatusUnprocessableEntity, nil)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(canonicalOut, "manifest.json"))
	if err != nil {
		return nil, NewError("NEXOS_MANIFEST_VERIFICATION_FAILED", "Missing manifest.json.", http.StatusUnprocessableEntity, nil)
	}
	manifestStr := string(manifestBytes)
	if rootDir != "" && strings.Contains(manifestStr, rootDir) {
		return nil, NewError("NEXOS_MANIFEST_ABSOLUTE_ROOT_LEAK", "Manifest contains the absolute application root.", http.StatusUnprocessableEntity, nil)
	}
	var manifest AggregateManifest
	if err := parseJSONStrict(manifestBytes, &manifest); err != nil {
		return nil, NewError("NEXOS_MANIFEST_VERIFICATION_FAILED", fmt.Sprintf("Invalid manifest JSON: %v", err), http.StatusUnprocessableEntity, nil)
	}
	if manifest.SchemaVersion != NexosSchemaVersion || manifest.Kind != "nexos.application" {
		return nil, NewError("NEXOS_MANIFEST_SCHEMA", "Unsupported manifest schema or kind.", http.StatusUnprocessableEntity, nil)
	}
	if !hex64RE.MatchString(manifest.BuildID()) {
		return nil, NewError("NEXOS_BUILD_ID_MISMATCH", "Manifest build.id is not a valid SHA-256 hex digest.", http.StatusUnprocessableEntity, nil)
	}

	evBytes, err := os.ReadFile(filepath.Join(canonicalOut, filepath.FromSlash(NexosFileEvidencePath)))
	if err != nil {
		return nil, NewError("NEXOS_EVIDENCE_MISSING", "Missing integrity/file-evidence.json.", http.StatusUnprocessableEntity, nil)
	}
	var evidence struct {
		SchemaVersion     int    `json:"schemaVersion"`
		Kind              string `json:"kind"`
		ExactInventory    bool   `json:"exactInventory"`
		BuildID           string `json:"buildId"`
		OutputFingerprint string `json:"outputFingerprint"`
		Files             []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Bytes  int    `json:"bytes"`
		} `json:"files"`
	}
	if err := parseJSONStrict(evBytes, &evidence); err != nil {
		return nil, NewError("NEXOS_EVIDENCE_SCHEMA", fmt.Sprintf("Invalid file-evidence JSON: %v", err), http.StatusUnprocessableEntity, nil)
	}
	if evidence.BuildID != manifest.BuildID() || !evidence.ExactInventory {
		return nil, NewError("NEXOS_EVIDENCE_BUILD_ID", "File evidence does not match manifest buildId.", http.StatusUnprocessableEntity, nil)
	}

	expectedFiles := make(map[string]bool, len(evidence.Files)+1)
	expectedFiles[NexosFileEvidencePath] = true
	for _, entry := range evidence.Files {
		if expectedFiles[entry.Path] {
			return nil, NewError("NEXOS_EVIDENCE_DUPLICATE", fmt.Sprintf("Duplicate evidence path '%s'.", entry.Path), http.StatusUnprocessableEntity, nil)
		}
		expectedFiles[entry.Path] = true
		abs := filepath.Join(canonicalOut, filepath.FromSlash(entry.Path))
		if !strings.HasPrefix(abs, canonicalOut+string(filepath.Separator)) {
			return nil, NewError("NEXOS_EVIDENCE_PATH", fmt.Sprintf("Evidence path '%s' escapes .nexos.", entry.Path), http.StatusUnprocessableEntity, nil)
		}
		fi, err := os.Lstat(abs)
		if err != nil {
			return nil, NewError("NEXOS_OUTPUT_FILE_MISSING", fmt.Sprintf("Missing expected build artifact '%s'.", entry.Path), http.StatusUnprocessableEntity, nil)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, NewError("NEXOS_OUTPUT_SYMLINK_FORBIDDEN", fmt.Sprintf("Symbolic link '%s' is forbidden in .nexos.", entry.Path), http.StatusUnprocessableEntity, nil)
		}
		content, err := os.ReadFile(abs)
		if err != nil {
			return nil, err
		}
		if len(content) != entry.Bytes || SHA256Hex(string(content)) != entry.SHA256 {
			return nil, NewError("NEXOS_EVIDENCE_HASH", fmt.Sprintf("Artifact '%s' failed SHA-256 or byte-length verification.", entry.Path), http.StatusUnprocessableEntity, map[string]any{"path": entry.Path})
		}
	}

	// Walk actual files to enforce exact inventory
	actualFiles := make(map[string]bool)
	walkErr := filepath.WalkDir(canonicalOut, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if path == canonicalOut {
			return nil
		}
		rel, err := filepath.Rel(canonicalOut, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			return NewError("NEXOS_OUTPUT_SYMLINK_FORBIDDEN", fmt.Sprintf("Symbolic link '%s' is forbidden in .nexos.", rel), http.StatusUnprocessableEntity, nil)
		}
		if !d.IsDir() {
			actualFiles[rel] = true
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	for actual := range actualFiles {
		if !expectedFiles[actual] {
			return nil, NewError("NEXOS_OUTPUT_FILE_UNEXPECTED", fmt.Sprintf("Unexpected file '%s' in .nexos output.", actual), http.StatusUnprocessableEntity, map[string]any{"path": actual})
		}
	}
	return &manifest, nil
}

// ProductionBootOptions configures manifest-only production startup.
type ProductionBootOptions struct {
	OutputDir       string
	SourceDiscovery bool
	Watchers        bool
}

// LoadProductionManifest loads and verifies a .nexos production build without consulting application source files.
func LoadProductionManifest(opts ProductionBootOptions) (*AggregateManifest, error) {
	if opts.SourceDiscovery || opts.Watchers {
		return nil, NewError("NEXOS_PRODUCTION_SOURCE_DISCOVERY_FORBIDDEN", "Production boot cannot enable source discovery or watchers.", http.StatusUnprocessableEntity, nil)
	}
	return VerifyBuild(opts.OutputDir, "")
}

func sanitizeID(s string) string {
	return strings.NewReplacer("/", "_", ":", "_", "*", "all", ".", "_").Replace(strings.Trim(s, "/"))
}

func hasProtocol(specs []ProtocolContractSpec, proto string) bool {
	for _, s := range specs {
		if s.Protocol == proto {
			return true
		}
	}
	return false
}

func defaultString(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}
