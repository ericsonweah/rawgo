package css_test

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ericsonweah/rawgo/primitives/css"
)

func TestFiveLayerThemeCascadeDraftPreviewRevisionRollbackAndDeterministicExport(t *testing.T) {
	reg := css.NewThemeRegistry(css.ProfileFull)

	// Layer 2: Parent Theme via fs.FS
	parentFS := fstest.MapFS{
		"theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "editorial-parent",
    "title": "Editorial Parent",
    "tokens": {
      "shared": { "--raw-radius-md": "0.375rem", "--raw-container-md": "720px" },
      "light":  { "--raw-primary": "#1d4ed8", "--raw-bg": "#f8fafc", "--raw-surface": "#ffffff", "--raw-text": "#0f172a" },
      "dark":   { "--raw-primary": "#60a5fa", "--raw-bg": "#0b0f19", "--raw-surface": "#111827", "--raw-text": "#f8fafc" }
    }
  }
}`)},
		"style.css": &fstest.MapFile{Data: []byte(`/* Theme Name: Editorial Parent */
.parent-card { border-radius: var(--raw-radius-md); }`)},
		"parts/header.html": &fstest.MapFile{Data: []byte(`<header>Parent Header</header>`)},
		"parts/footer.html": &fstest.MapFile{Data: []byte(`<footer>Parent Footer</footer>`)},
	}
	parentPkg, err := css.LoadThemeFS(parentFS)
	if err != nil {
		t.Fatalf("LoadThemeFS(parent): %v", err)
	}
	if err := reg.RegisterTheme(parentPkg); err != nil {
		t.Fatalf("RegisterTheme(parent): %v", err)
	}

	// Layer 3: Child Theme inheriting from editorial-parent
	childFS := fstest.MapFS{
		"style.css": &fstest.MapFile{Data: []byte(`/*
Theme Name: Agency Child
Template: editorial-parent
Version: 1.2.0
*/
.child-hero { padding-block: 2rem; }`)},
		"theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "id": "agency-child",
    "parent": "editorial-parent",
    "tokens": {
      "light": { "--raw-primary": "#0f766e" }
    }
  }
}`)},
		"parts/header.html": &fstest.MapFile{Data: []byte(`<header>Child Header</header>`)},
	}
	childPkg, err := css.LoadThemeFS(childFS)
	if err != nil {
		t.Fatalf("LoadThemeFS(child): %v", err)
	}
	if err := reg.RegisterTheme(childPkg); err != nil {
		t.Fatalf("RegisterTheme(child): %v", err)
	}
	if err := reg.SetActiveTheme("tenant-alpha", "agency-child"); err != nil {
		t.Fatalf("SetActiveTheme: %v", err)
	}

	// Layer 4: Application/MVC Programmatic Overrides
	if err := reg.SetAppOverrides(css.ThemeCustomizations{
		SharedTokens:  map[string]string{"--raw-radius-md": "0.75rem"},
		AdditionalCSS: ".mvc-shell { max-inline-size: var(--raw-container-md); }",
	}); err != nil {
		t.Fatalf("SetAppOverrides: %v", err)
	}

	snapBase, err := reg.ResolveSnapshot("tenant-alpha", "", false)
	if err != nil {
		t.Fatalf("ResolveSnapshot(base): %v", err)
	}
	if snapBase.ParentThemeID != "editorial-parent" || len(snapBase.InheritanceChain) != 2 {
		t.Fatalf("unexpected inheritance chain: parent=%q chain=%v", snapBase.ParentThemeID, snapBase.InheritanceChain)
	}
	if snapBase.ResolvedManifest.RawGo.Tokens.Light["--raw-primary"] != "#0f766e" {
		t.Fatalf("expected child --raw-primary override #0f766e, got %q", snapBase.ResolvedManifest.RawGo.Tokens.Light["--raw-primary"])
	}
	if snapBase.ResolvedManifest.RawGo.Tokens.Shared["--raw-container-md"] != "720px" {
		t.Fatalf("expected inherited parent --raw-container-md 720px, got %q", snapBase.ResolvedManifest.RawGo.Tokens.Shared["--raw-container-md"])
	}
	if snapBase.ResolvedManifest.RawGo.Tokens.Shared["--raw-radius-md"] != "0.75rem" {
		t.Fatalf("expected Layer 4 app override --raw-radius-md 0.75rem, got %q", snapBase.ResolvedManifest.RawGo.Tokens.Shared["--raw-radius-md"])
	}
	if snapBase.ResolvedParts["header.html"] != "<header>Child Header</header>" || snapBase.ResolvedParts["footer.html"] != "<footer>Parent Footer</footer>" {
		t.Fatalf("unexpected template part inheritance: %+v", snapBase.ResolvedParts)
	}
	if !snapBase.ContrastPasses {
		t.Fatalf("expected WCAG AA contrast pass on base theme, got %+v", snapBase.ContrastAudit)
	}

	// Layer 5A: Safe Draft Preview (publish=false) must NOT affect live published visitors!
	if _, err := reg.SaveCustomizations("tenant-alpha", "agency-child", css.ThemeCustomizations{
		LightTokens:   map[string]string{"--raw-primary": "#7c3aed"},
		AdditionalCSS: ".draft-ribbon { border-block-end: 2px solid var(--raw-primary); }",
	}, false, "alice@agency.example", "Draft purple brand"); err != nil {
		t.Fatalf("SaveCustomizations(draft): %v", err)
	}

	snapLiveDuringDraft, _ := reg.ResolveSnapshot("tenant-alpha", "", false)
	snapDraftPreview, _ := reg.ResolveSnapshot("tenant-alpha", "", true)
	if strings.Contains(snapLiveDuringDraft.Bundle.CSS, "#7c3aed") || strings.Contains(snapLiveDuringDraft.Bundle.CSS, ".draft-ribbon") {
		t.Fatal("draft customization leaked into live published snapshot")
	}
	if !strings.Contains(snapDraftPreview.Bundle.CSS, "#7c3aed") || !strings.Contains(snapDraftPreview.Bundle.CSS, ".draft-ribbon") {
		t.Fatal("draft preview snapshot missing draft customizations")
	}

	// Layer 5B: Publish v1 -> Publish v2 -> Rollback to v1 -> Reset to defaults
	rev1, err := reg.SaveCustomizations("tenant-alpha", "agency-child", css.ThemeCustomizations{
		LightTokens:   map[string]string{"--raw-primary": "#4338ca"},
		AdditionalCSS: ".pub-v1 { font-weight: 600; }",
	}, true, "alice@agency.example", "Publish indigo v1")
	if err != nil {
		t.Fatalf("Publish v1: %v", err)
	}
	_, err = reg.SaveCustomizations("tenant-alpha", "agency-child", css.ThemeCustomizations{
		LightTokens:   map[string]string{"--raw-primary": "#9a3412"},
		AdditionalCSS: ".pub-v2 { font-weight: 700; }",
	}, true, "alice@agency.example", "Publish rust v2")
	if err != nil {
		t.Fatalf("Publish v2: %v", err)
	}

	snapV2, _ := reg.ResolveSnapshot("tenant-alpha", "", false)
	if !strings.Contains(snapV2.Bundle.CSS, "#9a3412") {
		t.Fatal("expected v2 primary color in live snapshot")
	}

	// Rollback to rev1
	if _, err := reg.RollbackRevision("tenant-alpha", "agency-child", rev1.RevisionID, "alice@agency.example"); err != nil {
		t.Fatalf("RollbackRevision: %v", err)
	}
	snapRolledBack, _ := reg.ResolveSnapshot("tenant-alpha", "", false)
	if !strings.Contains(snapRolledBack.Bundle.CSS, "#4338ca") || strings.Contains(snapRolledBack.Bundle.CSS, "#9a3412") {
		t.Fatal("expected rollback to restore rev1 (#4338ca) and remove rev2 (#9a3412)")
	}

	// Deterministic Export (.zip byte-for-byte reproducibility + round-trip LoadThemeZip)
	exportedPkg, err := reg.ExportResolvedPackage("tenant-alpha", "agency-child")
	if err != nil {
		t.Fatalf("ExportResolvedPackage: %v", err)
	}
	zip1, err := exportedPkg.ExportZip()
	if err != nil {
		t.Fatalf("ExportZip 1: %v", err)
	}
	zip2, err := exportedPkg.ExportZip()
	if err != nil {
		t.Fatalf("ExportZip 2: %v", err)
	}
	if !bytes.Equal(zip1, zip2) {
		t.Fatal("expected ExportZip to be byte-for-byte deterministic")
	}
	reloadedPkg, err := css.LoadThemeZip(zip1)
	if err != nil {
		t.Fatalf("LoadThemeZip round-trip: %v", err)
	}
	if reloadedPkg.Manifest.RawGo.Tokens.Light["--raw-primary"] != "#4338ca" {
		t.Fatalf("reloaded zip lost exported token: %+v", reloadedPkg.Manifest.RawGo.Tokens.Light)
	}

	// Tenant Isolation: tenant-beta must NOT see tenant-alpha's customizations or uploaded theme
	reloadedPkg.Manifest.RawGo.ID = "alpha-private-upload"
	if err := reg.InstallTenantTheme("tenant-alpha", reloadedPkg); err != nil {
		t.Fatalf("InstallTenantTheme: %v", err)
	}
	if err := reg.SetActiveTheme("tenant-beta", "alpha-private-upload"); err == nil {
		t.Fatal("expected tenant-beta activation of tenant-alpha's private uploaded theme to fail")
	}
	snapBeta, err := reg.ResolveSnapshot("tenant-beta", "", false)
	if err != nil {
		t.Fatalf("ResolveSnapshot(tenant-beta): %v", err)
	}
	if strings.Contains(snapBeta.Bundle.CSS, "#4338ca") || strings.Contains(snapBeta.Bundle.CSS, ".pub-v1") {
		t.Fatal("tenant-alpha customization leaked into tenant-beta snapshot")
	}

	// 1-Click Reset
	if err := reg.ResetCustomizations("tenant-alpha", "agency-child", "alice@agency.example"); err != nil {
		t.Fatalf("ResetCustomizations: %v", err)
	}
	snapReset, _ := reg.ResolveSnapshot("tenant-alpha", "", false)
	if strings.Contains(snapReset.Bundle.CSS, "#4338ca") || strings.Contains(snapReset.Bundle.CSS, ".pub-v1") || snapReset.ResolvedManifest.RawGo.Tokens.Light["--raw-primary"] != "#0f766e" {
		t.Fatal("expected 1-click reset to restore Layer 3/4 token #0f766e")
	}
}

func TestCSSEscapeDecodingSanitizerZipSecurityAndExtendedWCAG(t *testing.T) {
	// 1. Escape-aware CSS injection vectors MUST be blocked
	maliciousSheets := []string{
		`body { background: url(https://evil.example/track.png); }`,
		`body { background: u\72l(https://evil.example/track.png); }`,
		`body { background: u\000072 l(https://evil.example/track.png); }`,
		`body { background: u/*comment*/rl(https://evil.example/track.png); }`,
		`@\69mport "https://evil.example/pwn.css";`,
		`.x { width: e\78pression(alert(1)); }`,
		`.x { background: image-set("https://evil.example/x.png" 1x); }`,
		`</style><script>alert(1)</script>`,
	}
	for _, payload := range maliciousSheets {
		if _, err := css.SanitizeStylesheetCSS(payload); err == nil {
			t.Fatalf("expected SanitizeStylesheetCSS to block malicious payload: %q", payload)
		}
	}

	// Modern valid CSS MUST pass
	validModern := `@layer components {
  .card-wrap { container-type: inline-size; }
  @container (min-width: 420px) {
    .card {
      background: color-mix(in oklab, var(--raw-surface) 92%, var(--raw-primary));
      padding-inline: clamp(1rem, 2.5cqi, 2rem);
    }
  }
}`
	if _, err := css.SanitizeStylesheetCSS(validModern); err != nil {
		t.Fatalf("expected valid modern CSS to pass SanitizeStylesheetCSS, got: %v", err)
	}

	// 2. Zip-slip & symlink defense
	makeZipWithEntry := func(name string, mode os.FileMode, content []byte) []byte {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(mode)
		w, _ := zw.CreateHeader(hdr)
		_, _ = w.Write(content)
		_ = zw.Close()
		return b.Bytes()
	}
	if _, err := css.LoadThemeZip(makeZipWithEntry("../../etc/passwd", 0o644, []byte("x"))); err == nil {
		t.Fatal("expected zip-slip traversal entry to fail")
	}
	if _, err := css.LoadThemeZip(makeZipWithEntry("theme\\..\\evil.css", 0o644, []byte("x"))); err == nil {
		t.Fatal("expected backslash traversal entry to fail")
	}
	if _, err := css.LoadThemeZip(makeZipWithEntry("theme/link.css", os.ModeSymlink|0o777, []byte("/etc/passwd"))); err == nil {
		t.Fatal("expected symlink zip entry to fail")
	}

	// 3. Extended Hex/RGB/HSL WCAG contrast ratio
	rRGB, err := css.ContrastRatio("rgb(255, 255, 255)", "rgb(15, 23, 42)")
	if err != nil || rRGB < 15.0 {
		t.Fatalf("expected high contrast ratio for rgb(), got %v (err=%v)", rRGB, err)
	}
	rHSL, err := css.ContrastRatio("hsl(0, 0%, 100%)", "hsl(0, 0%, 0%)")
	if err != nil || rHSL != 21.0 {
		t.Fatalf("expected 21.0 contrast ratio for white/black hsl(), got %v (err=%v)", rHSL, err)
	}
	rOKLCH, err := css.ContrastRatio("oklch(0.98 0.01 250)", "oklch(0.18 0.03 250)")
	if err != nil || rOKLCH < 12.0 {
		t.Fatalf("expected high WCAG contrast ratio for oklch(), got %v (err=%v)", rOKLCH, err)
	}

	// 4. Relative theme asset URL rewriting, magic-byte validation, and XML SVG sanitization
	fontThemeFS := fstest.MapFS{
		"theme.json": &fstest.MapFile{Data: []byte(`{"version":3,"$rawgo":{"id":"brand-studio","tokens":{"light":{"--raw-primary":"oklch(0.45 0.18 260)","--raw-bg":"#ffffff","--raw-text":"#0f172a"}}}}`)},
		"style.css": &fstest.MapFile{Data: []byte(`@font-face { font-family: "BrandSans"; src: url('./assets/fonts/brand.woff2') format("woff2"); }
.hero-mark { background-image: url("assets/logo.svg"); }`)},
		"assets/fonts/brand.woff2": &fstest.MapFile{Data: []byte("wOF2\x00\x01\x00\x00mockwoff2payload")},
		"assets/logo.svg":          &fstest.MapFile{Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M1 1h14v14H1z"/></svg>`)},
	}
	fontPkg, err := css.LoadThemeFS(fontThemeFS)
	if err != nil {
		t.Fatalf("LoadThemeFS(fontThemeFS): %v", err)
	}
	regAssets := css.NewThemeRegistry(css.ProfileFull)
	regAssets.SetAssetURLPrefix("/assets/_themes")
	if err := regAssets.RegisterTheme(fontPkg); err != nil {
		t.Fatalf("RegisterTheme(fontPkg): %v", err)
	}
	snapAssets, err := regAssets.ResolveSnapshot("", "brand-studio", false)
	if err != nil {
		t.Fatalf("ResolveSnapshot(brand-studio): %v", err)
	}
	if !strings.Contains(snapAssets.Bundle.CSS, `url("/assets/_themes/brand-studio/fonts/brand.woff2")`) ||
		!strings.Contains(snapAssets.Bundle.CSS, `url("/assets/_themes/brand-studio/logo.svg")`) {
		t.Fatalf("expected rewritten relative asset URLs in compiled theme CSS:\n%s", snapAssets.Bundle.CSS)
	}
	if len(snapAssets.ResolvedAssets["fonts/brand.woff2"]) == 0 || len(snapAssets.ResolvedAssets["logo.svg"]) == 0 {
		t.Fatalf("expected ResolvedAssets to carry inherited static theme assets, got keys=%d", len(snapAssets.ResolvedAssets))
	}

	// Reject poisoned SVG with <foreignObject>, onbegin=, or external href
	for _, evilSVG := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><div>xss</div></foreignObject></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><animate onbegin="alert(1)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><use href="https://evil.example/sprite.svg#x"/></svg>`,
	} {
		if err := css.ValidateSVGBytes([]byte(evilSVG)); err == nil {
			t.Fatalf("expected ValidateSVGBytes to reject %s", evilSVG)
		}
	}
}

func BenchmarkThemeRegistryAtomicSnapshotAndHTTP304(b *testing.B) {
	reg := css.NewThemeRegistry(css.ProfileFull)
	pkg, err := css.LoadThemeFS(fstest.MapFS{
		"theme.json": &fstest.MapFile{Data: []byte(`{"version":3,"$rawgo":{"id":"bench","tokens":{"light":{"--raw-primary":"#1d4ed8"}}}}`)},
	})
	if err != nil {
		b.Fatal(err)
	}
	_ = reg.RegisterTheme(pkg)
	snap, err := reg.ResolveSnapshot("tenant-bench", "bench", false)
	if err != nil {
		b.Fatal(err)
	}
	etag := snap.Bundle.ETag

	b.Run("AtomicSnapshotResolve", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				s, err := reg.ResolveSnapshot("tenant-bench", "bench", false)
				if err != nil || s.VersionHash == "" {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("ServeStylesheetHTTP304", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				req := httptest.NewRequest(http.MethodGet, "/assets/theme.css?ver="+snap.VersionHash, nil)
				req.Header.Set("If-None-Match", etag)
				rec := httptest.NewRecorder()
				reg.ServeStylesheetHTTP(rec, req, "tenant-bench", "bench", false)
				if rec.Code != http.StatusNotModified {
					b.Fatalf("status=%d", rec.Code)
				}
			}
		})
	})
}
