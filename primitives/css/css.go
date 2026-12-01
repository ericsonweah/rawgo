package css

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"sync"
)

// Version is the semantic version of the standalone rawgo-css module.
const Version = "v0.1.0"

//go:embed stylesheets/*.css
var embeddedRawFS embed.FS

// LayerName identifies a named cascade layer in rawgo-css.
type LayerName string

const (
	LayerReset      LayerName = "reset"
	LayerTokens     LayerName = "tokens"
	LayerBase       LayerName = "base"
	LayerThemes     LayerName = "themes"
	LayerLayouts    LayerName = "layouts"
	LayerComponents LayerName = "components"
	LayerUtilities  LayerName = "utilities"
	LayerOverrides  LayerName = "overrides"
)

// OrderedLayers returns the canonical cascade layer order declared by rawgo-css.
func OrderedLayers() []LayerName {
	return []LayerName{
		LayerReset,
		LayerTokens,
		LayerBase,
		LayerThemes,
		LayerLayouts,
		LayerComponents,
		LayerUtilities,
	}
}

// Profile selects a predefined stylesheet assembly profile.
type Profile string

const (
	// ProfileFull includes all layers (reset, tokens, base, themes, layouts, components, utilities).
	ProfileFull Profile = "full"
	// ProfileScopedCoexistence includes all layers but restricts element resets and base
	// typography to .raw-scope and [data-raw-scope] containers for incremental adoption.
	ProfileScopedCoexistence Profile = "scoped-coexistence"
	// ProfileTokensOnly includes the layer order declaration, design tokens, and theme scopes
	// without element resets, layout classes, or component styles.
	ProfileTokensOnly Profile = "tokens-only"
	// ProfileCore includes layer order, tokens, reset/base, themes, and layouts without components.
	ProfileCore Profile = "core"
	// ProfileCustom assembles only the layers listed in BundleOptions.IncludeLayers
	// (automatically keeping the layer order header and tokens layer so variables resolve).
	ProfileCustom Profile = "custom"
)

var (
	defaultOnce         sync.Once
	defaultFullBundle   *Bundle
	defaultScopedBundle *Bundle
)

func initDefaultBundles() {
	defaultOnce.Do(func() {
		bFull, err := buildBundleInternal(BundleOptions{Profile: ProfileFull})
		if err != nil {
			panic("rawgo-css: failed to build embedded full bundle: " + err.Error())
		}
		defaultFullBundle = bFull

		bScoped, err := buildBundleInternal(BundleOptions{Profile: ProfileScopedCoexistence})
		if err != nil {
			panic("rawgo-css: failed to build embedded scoped bundle: " + err.Error())
		}
		defaultScopedBundle = bScoped
	})
}

// AssetsFS returns an fs.FS rooted at the embedded stylesheets/ directory.
// Consumers can open "rawgo.css", "rawgo-scoped.css", or individual layer files
// such as "02-tokens.css" and "06-components.css".
func AssetsFS() fs.FS {
	sub, err := fs.Sub(embeddedRawFS, "stylesheets")
	if err != nil {
		return embeddedRawFS
	}
	return sub
}

// ReadSheet reads a named stylesheet from the embedded stylesheets directory.
func ReadSheet(name string) (string, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(name), "/")
	clean = strings.TrimPrefix(clean, "stylesheets/")
	if clean == "" || strings.Contains(clean, "..") || strings.ContainsRune(clean, '\\') {
		return "", fmt.Errorf("rawgo-css: invalid stylesheet name %q", name)
	}
	data, err := fs.ReadFile(AssetsFS(), clean)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Stylesheet returns the complete default rawgo.css stylesheet as a string.
func Stylesheet() string {
	data, err := fs.ReadFile(AssetsFS(), "rawgo.css")
	if err != nil {
		initDefaultBundles()
		return defaultFullBundle.CSS
	}
	return string(data)
}

// StylesheetBytes returns a fresh copy of the complete default rawgo.css stylesheet bytes.
func StylesheetBytes() []byte {
	data, err := fs.ReadFile(AssetsFS(), "rawgo.css")
	if err != nil {
		initDefaultBundles()
		return append([]byte(nil), defaultFullBundle.Bytes...)
	}
	return append([]byte(nil), data...)
}

// ScopedStylesheet returns the coexistence-scoped rawgo-scoped.css stylesheet as a string.
func ScopedStylesheet() string {
	data, err := fs.ReadFile(AssetsFS(), "rawgo-scoped.css")
	if err != nil {
		initDefaultBundles()
		return defaultScopedBundle.CSS
	}
	return string(data)
}

// ScopedStylesheetBytes returns a fresh copy of the coexistence-scoped rawgo-scoped.css bytes.
func ScopedStylesheetBytes() []byte {
	data, err := fs.ReadFile(AssetsFS(), "rawgo-scoped.css")
	if err != nil {
		initDefaultBundles()
		return append([]byte(nil), defaultScopedBundle.Bytes...)
	}
	return append([]byte(nil), data...)
}

// Reader returns an io.Reader over the complete default rawgo.css stylesheet.
func Reader() io.Reader {
	return strings.NewReader(Stylesheet())
}

// WriteTo writes the complete default rawgo.css stylesheet to w, satisfying io.WriterTo.
func WriteTo(w io.Writer) (int64, error) {
	if w == nil {
		return 0, errors.New("rawgo-css: nil io.Writer")
	}
	n, err := io.WriteString(w, Stylesheet())
	return int64(n), err
}

// DefaultBundle returns the precomputed full rawgo.css Bundle with SHA-256 ETag and Gzip bytes.
func DefaultBundle() *Bundle {
	initDefaultBundles()
	return defaultFullBundle.Clone()
}

// DefaultScopedBundle returns the precomputed scoped-coexistence Bundle.
func DefaultScopedBundle() *Bundle {
	initDefaultBundles()
	return defaultScopedBundle.Clone()
}

// BundleOptions configures selective CSS layer assembly, theme overrides, and minification.
type BundleOptions struct {
	// Profile selects a preset assembly profile (defaults to ProfileFull).
	Profile Profile
	// IncludeLayers specifies which layers to include when Profile is ProfileCustom.
	IncludeLayers []LayerName
	// ScopedReset forces the reset/base layers to use 03-reset-scoped.css (.raw-scope only).
	ScopedReset bool
	// Theme optionally appends validated custom property overrides into @layer themes.
	Theme *ThemeConfig
	// AppendCustomCSS optionally appends validated application CSS after the built-in layers.
	AppendCustomCSS string
	// Minify compacts the assembled CSS using rawgo-css's deterministic lexical minifier.
	Minify bool
}

// Bundle holds an assembled CSS payload along with integrity, caching, and compression metadata.
type Bundle struct {
	Profile             Profile     `json:"profile"`
	CSS                 string      `json:"-"`
	Bytes               []byte      `json:"-"`
	GzipBytes           []byte      `json:"-"`
	SHA256Hex           string      `json:"sha256_hex"`
	ETag                string      `json:"etag"`
	FingerprintFilename string      `json:"fingerprint_filename"`
	UncompressedSize    int         `json:"uncompressed_size"`
	MinifiedSize        int         `json:"minified_size"`
	GzipSize            int         `json:"gzip_size"`
	LayersIncluded      []LayerName `json:"layers_included"`
}

// Clone returns a deep copy of the Bundle so callers cannot mutate shared byte slices.
func (b *Bundle) Clone() *Bundle {
	if b == nil {
		return nil
	}
	cp := *b
	cp.Bytes = append([]byte(nil), b.Bytes...)
	cp.GzipBytes = append([]byte(nil), b.GzipBytes...)
	cp.LayersIncluded = append([]LayerName(nil), b.LayersIncluded...)
	return &cp
}

// Reader returns an io.Reader for the assembled CSS.
func (b *Bundle) Reader() io.Reader {
	if b == nil {
		return strings.NewReader("")
	}
	return bytes.NewReader(b.Bytes)
}

// WriteTo writes the assembled CSS bytes to w.
func (b *Bundle) WriteTo(w io.Writer) (int64, error) {
	if w == nil {
		return 0, errors.New("rawgo-css: nil io.Writer")
	}
	if b == nil {
		return 0, nil
	}
	n, err := w.Write(b.Bytes)
	return int64(n), err
}

// BuildBundle assembles a CSS Bundle according to opts, preserving @layer order
// and design token dependencies.
func BuildBundle(opts BundleOptions) (*Bundle, error) {
	return buildBundleInternal(opts)
}

func buildBundleInternal(opts BundleOptions) (*Bundle, error) {
	profile := opts.Profile
	if profile == "" {
		profile = ProfileFull
	}

	scopedReset := opts.ScopedReset || profile == ProfileScopedCoexistence
	wantLayer := make(map[LayerName]bool, 7)

	switch profile {
	case ProfileFull, ProfileScopedCoexistence:
		for _, l := range OrderedLayers() {
			wantLayer[l] = true
		}
	case ProfileTokensOnly:
		wantLayer[LayerTokens] = true
		wantLayer[LayerThemes] = true
	case ProfileCore:
		wantLayer[LayerReset] = true
		wantLayer[LayerTokens] = true
		wantLayer[LayerBase] = true
		wantLayer[LayerThemes] = true
		wantLayer[LayerLayouts] = true
	case ProfileCustom:
		if len(opts.IncludeLayers) == 0 {
			return nil, errors.New("rawgo-css: ProfileCustom requires at least one layer in IncludeLayers")
		}
		for _, l := range opts.IncludeLayers {
			switch l {
			case LayerReset, LayerTokens, LayerBase, LayerThemes, LayerLayouts, LayerComponents, LayerUtilities, LayerOverrides:
				wantLayer[l] = true
			default:
				return nil, fmt.Errorf("rawgo-css: unknown layer %q", l)
			}
		}
		// Ensure tokens layer is always present when any dependent layer is requested.
		wantLayer[LayerTokens] = true
	default:
		return nil, fmt.Errorf("rawgo-css: unsupported profile %q", profile)
	}

	var sb strings.Builder
	// 1. Always declare @layer order first so cascade precedence is identical across profiles.
	layerHeader, err := ReadSheet("01-layers.css")
	if err != nil {
		return nil, err
	}
	sb.WriteString(layerHeader)

	var included []LayerName

	// 2. Tokens layer
	if wantLayer[LayerTokens] {
		s, err := ReadSheet("02-tokens.css")
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		included = append(included, LayerTokens)
	}

	// 3. Reset & Base layers
	if wantLayer[LayerReset] || wantLayer[LayerBase] {
		sheetName := "03-reset-and-base.css"
		if scopedReset {
			sheetName = "03-reset-scoped.css"
		}
		s, err := ReadSheet(sheetName)
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		if wantLayer[LayerReset] {
			included = append(included, LayerReset)
		}
		if wantLayer[LayerBase] {
			included = append(included, LayerBase)
		}
	}

	// 4. Themes layer
	if wantLayer[LayerThemes] {
		s, err := ReadSheet("04-themes.css")
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		included = append(included, LayerThemes)
	}

	// 5. Layouts layer
	if wantLayer[LayerLayouts] {
		s, err := ReadSheet("05-layouts.css")
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		included = append(included, LayerLayouts)
	}

	// 6. Components layer
	if wantLayer[LayerComponents] {
		s, err := ReadSheet("06-components.css")
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		included = append(included, LayerComponents)
	}

	// 7. Utilities & Print layer
	if wantLayer[LayerUtilities] {
		s, err := ReadSheet("07-utilities-and-print.css")
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		included = append(included, LayerUtilities)
	}

	// 8. Optional validated theme overrides
	if opts.Theme != nil {
		if opts.Theme.Layer == LayerOverrides || wantLayer[LayerOverrides] {
			sb.WriteString("\n@layer overrides;\n")
			if !wantLayer[LayerOverrides] {
				included = append(included, LayerOverrides)
			}
		}
		themeCSS, err := BuildThemeCSS(*opts.Theme)
		if err != nil {
			return nil, err
		}
		sb.WriteByte('\n')
		sb.WriteString(themeCSS)
	} else if wantLayer[LayerOverrides] {
		sb.WriteString("\n@layer overrides;\n")
		included = append(included, LayerOverrides)
	}

	// 9. Optional validated custom CSS
	if strings.TrimSpace(opts.AppendCustomCSS) != "" {
		if err := ValidateCSS(opts.AppendCustomCSS); err != nil {
			return nil, fmt.Errorf("rawgo-css: invalid AppendCustomCSS: %w", err)
		}
		sb.WriteByte('\n')
		sb.WriteString(opts.AppendCustomCSS)
		if !strings.HasSuffix(opts.AppendCustomCSS, "\n") {
			sb.WriteByte('\n')
		}
	}

	rawCSS := sb.String()
	uncompressedSize := len(rawCSS)

	minifiedCSS, err := Minify(rawCSS)
	if err != nil {
		return nil, err
	}
	minifiedSize := len(minifiedCSS)

	finalCSS := rawCSS
	if opts.Minify {
		finalCSS = minifiedCSS
	}
	finalBytes := []byte(finalCSS)

	art, err := buildArtifactsStdlib(finalBytes)
	if err != nil {
		return nil, err
	}

	return &Bundle{
		Profile:             profile,
		CSS:                 finalCSS,
		Bytes:               finalBytes,
		GzipBytes:           art.gzBytes,
		SHA256Hex:           art.shaHex,
		ETag:                art.etag,
		FingerprintFilename: art.fingerprint,
		UncompressedSize:    uncompressedSize,
		MinifiedSize:        minifiedSize,
		GzipSize:            len(art.gzBytes),
		LayersIncluded:      included,
	}, nil
}

func buildArtifactsStdlib(finalBytes []byte) (bundleArtifacts, error) {
	sum := sha256.Sum256(finalBytes)
	hexDigest := hex.EncodeToString(sum[:])
	shortHash := hexDigest[:12]

	var gzBuf bytes.Buffer
	gzWriter, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		return bundleArtifacts{}, err
	}
	if _, err := gzWriter.Write(finalBytes); err != nil {
		_ = gzWriter.Close()
		return bundleArtifacts{}, err
	}
	if err := gzWriter.Close(); err != nil {
		return bundleArtifacts{}, err
	}
	return bundleArtifacts{
		shaHex:      hexDigest,
		etag:        `"` + "sha256-" + shortHash + `"`,
		fingerprint: "rawgo." + shortHash + ".css",
		gzBytes:     gzBuf.Bytes(),
	}, nil
}
