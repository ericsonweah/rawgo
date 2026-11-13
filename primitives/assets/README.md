# `rawgo-assets` (`github.com/ericsonweah/rawgo/primitives/assets`)

`rawgo-assets` is a 100% zero-third-party-dependency, standalone Go asset subsystem covering safe source confinement, reproducible preparation and manifests, browser ES module and CSS reference preservation, W3C Subresource Integrity (SRI), RFC 9110 / RFC 9111 HTTP caching/conditional/range/encoding semantics, and zero-downtime release transitions with rollback.

---

## 1. Architectural Guarantees

- **Zero External or Sibling Primitive Dependencies**: Uses only the Go standard library (`go 1.27`). Does not import `rawgo-http`, `rawgo-storage`, `rawgo-view`, `rawgo-cache`, `rawgo-config`, `rawgo-logger`, `rawgo-console`, `rawgo-router`, or `github.com/ericsonweah/rawgo/mvc`.
- **No Frontend Build Tooling Required**: Requires no npm, Node.js, bundler, or external binary. Developers ship browser-ready ES modules, CSS, fonts, SVG, images, and media directly.
- **Explicit Lifecycle Ownership**: Importing `github.com/ericsonweah/rawgo/primitives/assets` never starts background goroutines, opens listeners, launches file watchers, or mutates global state.

---

## 2. Distinct Identifiers Contract

`rawgo-assets` strictly separates four identifiers that are never treated as interchangeable:

| Identifier | Example | Scope & Purpose |
|---|---|---|
| **Content Fingerprint** | `a1b2c3d4e5f60718` in `js/app.a1b2c3d4e5f60718.js` | Derived from the SHA-256 of the **finalized decoded asset bytes** (after dependency URL rewriting). Guarantees immutable URL-to-decoded-bytes mapping. |
| **HTTP Validator (`ETag`)** | `"sha256-a1b2c3d4e5f607189a0b1c2d"` (identity) vs `"sha256-9f8e7d6c5b4a3210fedcba98-gzip"` (gzip) | Representation-specific strong RFC 9110 entity tag over the **selected wire bytes**. Used for `If-Match`, `If-None-Match`, and `If-Range`. |
| **Subresource Integrity (`Integrity`)** | `sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=` | W3C SRI base64 digest over the **finalized decoded bytes** checked by browsers after decoding `Content-Encoding`. |
| **Release Identifier (`ReleaseID`)** | `rel-8f14e45fceea167a` | Aggregate SHA-256 digest over the sorted `Manifest` entries identifying a complete deployment snapshot. |

---

## 3. Standalone Quickstart

### A. Reproducible Asset Preparation (`Prepare`)

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/ericsonweah/rawgo/primitives/assets"
)

func main() {
	res, err := assets.Prepare(context.Background(), assets.PrepareConfig{
		SourceDir:        "./web/assets",
		OutputDir:        "./public/assets",
		URLPrefix:        "/assets",
		EnableGzip:       true,
		EnableDeflate:    true,
		SRIAlgorithm:     assets.SRISHA256,
		CollisionPolicy:  assets.CollisionReject,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Prepared release %s (%d source files -> %d artifacts)\n",
		res.Manifest.ReleaseID, res.TotalSource, res.TotalWritten)
}
```

### B. Disk-Backed Production Serving & `html/template` Resolution

```go
package main

import (
	"html/template"
	"log"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/assets"
)

func main() {
	manifest, err := assets.LoadManifest("./public/assets/manifest.json")
	if err != nil {
		log.Fatal(err)
	}
	diskSource, err := assets.NewDirSource("./public/assets")
	if err != nil {
		log.Fatal(err)
	}

	assetServer, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:           "/assets",
		Mode:                assets.ModeProduction,
		Sources:             []*assets.Source{diskSource},
		Manifest:            manifest,
		RequireManifest:     true,
		EnablePrecompressed: true,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer assetServer.Close()

	resolver, err := assets.NewResolver(assets.ResolverConfig{
		Mode:      assets.ModeProduction,
		URLPrefix: "/assets",
		Manifest:  manifest,
	})
	if err != nil {
		log.Fatal(err)
	}

	tmpl := template.Must(template.New("index").Funcs(resolver.FuncMap()).Parse(`<!doctype html>
<html>
<head>
  {{preloadTag "fonts/inter.woff2"}}
  {{styleTag "css/app.css"}}
</head>
<body>
  {{scriptTag "js/app.js" "defer"}}
</body>
</html>`))

	mux := http.NewServeMux()
	mux.Handle("/assets/", assetServer)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		_ = tmpl.Execute(w, nil)
	})
	log.Fatal(http.ListenAndServe(":8080", mux))
}
```

### C. Single-Binary Embedded Deployment (`embed.FS`)

```go
//go:embed dist
var distFS embed.FS

func newEmbeddedAssetHandler() (http.Handler, *assets.Resolver, error) {
	src, err := assets.NewFSSource(distFS, assets.FSSourceOptions{
		Name:   "embedded-dist",
		Subdir: "dist",
	})
	if err != nil {
		return nil, nil, err
	}
	manifest, err := assets.LoadManifestFS(src.FS(), "manifest.json")
	if err != nil {
		return nil, nil, err
	}
	srv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:           "/assets",
		Mode:                assets.ModeProduction,
		Sources:             []*assets.Source{src},
		Manifest:            manifest,
		RequireManifest:     true,
		EnablePrecompressed: true,
	})
	if err != nil {
		return nil, nil, err
	}
	res, err := assets.NewResolver(assets.ResolverConfig{
		Mode:      assets.ModeProduction,
		URLPrefix: "/assets",
		Manifest:  manifest,
	})
	return srv, res, err
}
```

---

## 4. Browser Reference Graph Rules

During `Prepare`, `rawgo-assets` uses dedicated lexical state machines (never naive regular expressions) to analyze and rewrite relative references in topological dependency order (leaves first):

1. **JavaScript / ES Modules (`.js`, `.mjs`)**:
   - Rewrites static `import "..."`, `import ... from "..."`, `export * from "..."`, `export { ... } from "..."`, and literal dynamic `import("...")` / `` import(`...`) ``.
   - Ignores line comments (`//`), block comments (`/* ... */`), ordinary string literals, template expressions (`${...}`), and regular expression literals (`/pattern/flags`).
   - Preserves bare specifiers (`@rawgo/reactive`, `#reactive/live`) for `<script type="importmap">`, external URLs (`https://`, `data:`, `blob:`), and `?query#fragment` suffixes.
   - Non-literal dynamic imports (`import(expr)`) are governed by `DynamicImportPolicy` (`DynamicImportLeaveIntact` records a structured `ReferenceWarning`; `DynamicImportReject` aborts `Prepare` with `ErrUnsupportedDynamicImport`).
2. **CSS Stylesheets (`.css`)**:
   - Rewrites `@import "..."`, `@import url(...)`, and `url(...)` (single-quoted, double-quoted, and unquoted).
   - Ignores `/* ... */` comments and string property values (such as `content: "url(...)"`).
   - Preserves external URLs, `data:` URIs, SVG fragment-only references (`url(#clip)`), and `?query#fragment` suffixes (such as `url('../fonts/inter.woff2?v=4#font')`).
3. **Cycles & Missing Targets**:
   - Strongly Connected Components (Tarjan's algorithm) detect cyclic ES module or CSS graphs. Under `CycleDeterministicHash` (default), cyclic groups receive a deterministic structural fingerprint and rewrite each other's relative URLs coherently; under `CycleReject`, `Prepare` fails with `ErrReferenceCycle`.
   - Under `MissingReferenceReject` (default), any missing relative target aborts `Prepare` before publishing output (`ErrMissingReferencedAsset`).

---

## 5. HTTP Caching, Conditional Requests, Ranges & Content Negotiation

| Scenario | `Cache-Control` Policy | Notes |
|---|---|---|
| **Fingerprinted Asset URL** (`/assets/js/app.<fp>.js`) | `public, max-age=31536000, immutable` | Emitted only when the request targets the content-fingerprinted path in `Manifest`. |
| **Logical / Mutable Asset URL** (`/assets/js/app.js`) | `public, max-age=300, must-revalidate` | Used when `AllowLogicalURLs: true` or serving non-manifest static files in production. |
| **Development Mode** (`ModeDevelopment`) | `no-cache, max-age=0, must-revalidate` | Forces validator check on every load without background watchers. |
| **Authorization Header / `ProtectedAssets`** | `private, no-cache, must-revalidate` | Prevents shared proxies/CDNs from caching authorization-sensitive responses. |
| **Error Responses (`403`, `404`, `405`, `406`, `412`, `416`)** | `no-store` | Never caches error states or returns HTML fallback pages for missing assets. |
| **HTML Documents / `manifest.json`** | `no-cache` or short `max-age` (configured on HTML handler) | HTML must revalidate so release switches and rollbacks take effect immediately while fingerprinted assets remain immutable. |

- **RFC 9110 Conditional Request Precedence**:
  1. `If-Match` (strong comparison; weak `W/` tags never match -> `412 Precondition Failed`).
  2. `If-Unmodified-Since` (evaluated only when `If-Match` is absent -> `412 Precondition Failed`).
  3. `If-None-Match` (weak comparison across comma-separated lists and `*` -> `304 Not Modified` on `GET`/`HEAD`; when present and false, `If-Modified-Since` is ignored).
  4. `If-Modified-Since` (evaluated only when `If-None-Match` is absent -> `304 Not Modified`).
- **RFC 9110 Byte Ranges & `If-Range`**:
  - Supports single ranges (`206 Partial Content` with `Content-Range`) and bounded multi-part ranges (`multipart/byteranges` up to `MaxRangeParts = 8`).
  - Rejects unsatisfiable, syntactically malformed, or overlapping amplification ranges (`totalRequested > size`) with `416 Range Not Satisfiable` and `Content-Range: bytes */<size>`.
  - `If-Range` requires strong ETag comparison or exact `Last-Modified` match; on mismatch, serves the full `200 OK` representation.

---

## 6. Deployment, Retention, Rollback & Troubleshooting

### Safe Publication Order & Multi-Replica / CDN Guidance
1. `Prepare` stages all fingerprinted files and `.gz`/`.zz` sidecars into a temporary `.staging-*` directory, `Sync()`s them, moves the fingerprinted files into `OutputDir` **first**, writes `manifests/manifest-<releaseID>.json`, and atomically renames `manifest.json` **last**.
2. Because fingerprinted filenames include their content digest, publishing a new release into a shared `OutputDir` (or uploading to object storage / CDN before rolling application pods) never overwrites prior fingerprinted files.
3. During a rolling deployment, older application replicas or browsers with cached HTML continue fetching prior fingerprinted assets (`app.<v1>.js`) while newer replicas serve `app.<v2>.js`.
4. Call `PruneReleases(ctx, PruneOptions{OutputDir: dir, KeepReleases: 3, RetentionWindow: 24 * time.Hour})` after the rollout window to clean up unreferenced historical artifacts safely.
5. To revert a release:
   - In-process: `srv.Rollback()` atomically restores the previous `*ReleaseSnapshot`.
   - On-disk: `RollbackReleaseOnDisk(outputDir, targetReleaseID)` verifies that all fingerprinted files and sidecars for the target release exist and match their SHA-256 digests (`VerifyRelease`) before switching `manifest.json`.

### Compatibility & Migration from `view.AssetManager`
- Existing applications using `view.AssetManager` continue to work unchanged.
- In RawGo MVC (`github.com/ericsonweah/rawgo/mvc`), `app.Assets` (`*view.AssetManager`) is preserved for backward compatibility while `app.AssetServer` (`*assets.Server`) and `app.AssetResolver` (`*assets.Resolver`) provide the full `rawgo-assets` pipeline, template helpers (`assetUrl`, `assetSRI`, `assetScriptTag`, `assetStyleTag`, `assetPreloadTag`), and CLI commands (`assets:prepare`, `assets:verify`, `assets:prune`, `assets:rollback`).
