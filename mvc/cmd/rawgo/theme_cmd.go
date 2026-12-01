package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/css"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func cmdTheme(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "init":
			return cmdThemeInit(args[1:], stdout, stderr)
		case "inspect", "check":
			return cmdThemeInspect(args[1:], stdout, stderr)
		case "pack":
			return cmdThemePack(args[1:], stdout, stderr)
		case "diff":
			return cmdThemeDiff(args[1:], stdout, stderr)
		case "export":
			return cmdThemeExport(args[1:], stdout, stderr)
		case "help", "-h", "--help":
			printThemeUsage(stdout)
			return 0
		}
	}

	fs := flag.NewFlagSet("theme", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Dual-Persona Theme init, WCAG/CSS inspect, .zip pack, diff, and Admin SQLite export self-test")
	asJSON := fs.Bool("json", false, "Emit self-test output as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *selfTest {
		return runThemeSelfTest(stdout, stderr, *asJSON)
	}
	printThemeUsage(stderr)
	return 2
}

func printThemeUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage:
  rawgo theme init [--single-file] [flags] <target-dir-or-file.blade.html>
  rawgo theme inspect [--json] <dir-or-blade-or-zip>
  rawgo theme pack --out <file.zip> [--json] <dir-or-blade>
  rawgo theme diff --data-dir <dir> [--sqlite <file>] [--theme <id>] [--tenant <id>] [--json]
  rawgo theme export --data-dir <dir> [--sqlite <file>] [--theme <id>] [--tenant <id>] [--mode standalone|overlay] [--strict] --out <dir-or-blade-or-zip> [--json]
  rawgo theme --self-test [--json]`)
}

func cmdThemeInit(args []string, stdout, stderr io.Writer) int {
	flagArgs, posArgs := splitLeadingPositional(args)
	fs := flag.NewFlagSet("theme init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dirFlag := fs.String("dir", "", "Target theme directory or .blade.html path")
	idFlag := fs.String("id", "", "Theme slug identifier")
	titleFlag := fs.String("title", "", "Human-readable theme title")
	parentFlag := fs.String("parent", "", "Optional parent theme slug (scaffolds a child theme)")
	toneFlag := fs.String("tone", "light", "Default palette tone: light or dark")
	pkgFlag := fs.String("package", "", "Optional Go package name for embed.go (defaults to sanitized slug)")
	singleFileFlag := fs.Bool("single-file", false, "Scaffold a zero-config Tier 1 Blade layout theme (<Name>.blade.html)")
	forceFlag := fs.Bool("force", false, "Overwrite existing files")
	asJSON := fs.Bool("json", false, "Emit output as JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	rest := append(posArgs, fs.Args()...)
	targetPath := strings.TrimSpace(*dirFlag)
	if targetPath == "" && len(rest) > 0 {
		targetPath = strings.TrimSpace(rest[0])
	}
	if targetPath == "" {
		fmt.Fprintln(stderr, "rawgo theme init: target path is required (pass <dir-or-blade> or --dir <path>)")
		return 2
	}

	isSingleFile := *singleFileFlag || strings.HasSuffix(strings.ToLower(targetPath), ".blade.html")
	baseName := filepath.Base(targetPath)
	baseSlug := view.ThemeNameSlug(*idFlag)
	if baseSlug == "" {
		baseSlug = view.ThemeNameSlug(baseName)
	}
	if baseSlug == "" {
		baseSlug = "custom-theme"
	}
	title := strings.TrimSpace(*titleFlag)
	if title == "" {
		title = view.ThemeHumanTitle(baseName)
		if title == "" {
			title = view.ThemeHumanTitle(baseSlug)
		}
	}
	parentSlug := view.ThemeNameSlug(*parentFlag)
	tone := strings.ToLower(strings.TrimSpace(*toneFlag))
	if tone != "dark" {
		tone = "light"
	}

	if isSingleFile {
		bladePath := targetPath
		if !strings.HasSuffix(strings.ToLower(bladePath), ".blade.html") {
			bladePath = filepath.Join(bladePath, "MyFirstTheme.blade.html")
		}
		if !*forceFlag {
			if _, err := os.Stat(bladePath); err == nil {
				fmt.Fprintf(stderr, "rawgo theme init: %s already exists (use --force to overwrite)\n", bladePath)
				return 1
			}
		}
		if err := os.MkdirAll(filepath.Dir(bladePath), 0o755); err != nil {
			fmt.Fprintf(stderr, "rawgo theme init mkdir FAILED: %v\n", err)
			return 1
		}
		singleBlade := buildSingleFileThemeBlade(baseSlug, title, parentSlug, tone)
		if err := os.WriteFile(bladePath, []byte(singleBlade), 0o644); err != nil {
			fmt.Fprintf(stderr, "rawgo theme init write FAILED: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = writeIndentedJSON(stdout, map[string]any{
				"status": "ok",
				"tier":   "single-file",
				"id":     baseSlug,
				"title":  title,
				"parent": parentSlug,
				"tone":   tone,
				"file":   bladePath,
			})
			return 0
		}
		fmt.Fprintf(stdout, "rawgo theme init OK (single-file): id=%s file=%s\n", baseSlug, bladePath)
		return 0
	}

	targetDir := targetPath
	goPkg := sanitizeGoPackageIdent(*pkgFlag)
	if goPkg == "" {
		goPkg = sanitizeGoPackageIdent(strings.ReplaceAll(baseSlug, "-", ""))
	}

	if !*forceFlag {
		if _, err := os.Stat(filepath.Join(targetDir, "theme.json")); err == nil {
			fmt.Fprintf(stderr, "rawgo theme init: %s already exists (use --force to overwrite)\n", filepath.Join(targetDir, "theme.json"))
			return 1
		}
	}

	lightBg, lightSurf, lightTxt, lightMuted, lightPrim, lightPrimHover := "#ffffff", "#f8fafc", "#0f172a", "#475569", "#0f766e", "#115e59"

	manifest := css.ThemeManifest{
		Schema:  "https://schemas.wp.org/trunk/theme.json",
		Version: 3,
		RawGo: css.ThemeRawGoMeta{
			Schema:       css.ThemeSchemaV1,
			ID:           baseSlug,
			Title:        title,
			Description:  fmt.Sprintf("%s — Dual-Persona RawGo theme for MVC & Admin.", title),
			ThemeVersion: "1.0.0",
			Author:       "RawGo Developer",
			Parent:       parentSlug,
			PaletteTone:  tone,
			Tags:         []string{"block-theme", "mvc-unified", "wcag-aa"},
			Tokens: css.ThemeTokenSet{
				Shared: map[string]string{
					"--raw-font-sans":      `system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif`,
					"--raw-font-heading":   `system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif`,
					"--raw-font-mono":      `ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace`,
					"--raw-container-md":   "720px",
					"--raw-container-xl":   "1200px",
					"--raw-text-base":      "1rem",
					"--raw-leading-normal": "1.65",
					"--raw-radius-md":      "0.5rem",
					"--raw-space-4":        "1rem",
				},
				Light: map[string]string{
					"--raw-bg":               lightBg,
					"--raw-surface":          lightSurf,
					"--raw-text":             lightTxt,
					"--raw-muted":            lightMuted,
					"--raw-primary":          lightPrim,
					"--raw-primary-hover":    lightPrimHover,
					"--raw-primary-contrast": "#ffffff",
					"--raw-border":           "#64748b",
				},
				Dark: map[string]string{
					"--raw-bg":               "#0b0f19",
					"--raw-surface":          "#111827",
					"--raw-text":             "#f8fafc",
					"--raw-muted":            "#cbd5e1",
					"--raw-primary":          "#38bdf8",
					"--raw-primary-hover":    "#7dd3fc",
					"--raw-primary-contrast": "#090d16",
					"--raw-border":           "#64748b",
				},
			},
		},
	}
	manifest.NormalizeAndSync()

	styleCSS := fmt.Sprintf(`/*
Theme Name: %s
Theme URI: https://rawgo.local/themes/%s
Description: %s
Version: 1.0.0
Template: %s
*/
@layer components {
  .theme-card-wrap {
    container-type: inline-size;
    container-name: theme-card;
  }
  .theme-card {
    display: grid;
    gap: var(--raw-space-4, 1rem);
    padding: 1.25rem;
    background: var(--raw-surface);
    color: var(--raw-text);
    border: 1px solid var(--raw-border);
    border-radius: var(--raw-radius-md, 0.5rem);
  }
  @container theme-card (min-width: 520px) {
    .theme-card {
      grid-template-columns: 1fr auto;
      align-items: center;
    }
  }
}
`, title, baseSlug, manifest.RawGo.Description, parentSlug)

	layoutBlade := canonicalScaffoldLayoutBlade(parentSlug)
	headerHTML := `<header class="wp-block-template-header" data-theme-part="header"><div class="wp-block-header-inner"><div><p class="wp-block-site-title"><a href="{{home_url}}">{{site_title}}</a></p><p class="wp-block-site-tagline">{{site_tagline}}</p></div><nav class="wp-block-navigation" aria-label="Primary">{{nav_primary}}</nav></div></header>`
	footerHTML := `<footer class="wp-block-template-footer" data-theme-part="footer">{{footer_widgets}}{{nav_footer}}<div class="wp-block-footer-inner"><span>{{footer_credit}}</span></div></footer>`
	heroPattern := `{
  "slug": "` + baseSlug + `-hero",
  "title": "` + title + ` Hero Callout",
  "description": "Responsive container-queried hero block pattern.",
  "categories": ["featured", "banners"],
  "blocks": [
    {"type": "heading", "level": 1, "text": "Welcome to ` + title + `"},
    {"type": "paragraph", "text": "Unified across custom Go MVC routes and Admin CMS pages."}
  ]
}
`
	pkg := &css.ThemePackage{
		Manifest: manifest,
		StyleCSS: styleCSS,
		Templates: map[string]string{
			"layout.blade.html": layoutBlade,
		},
		Parts: map[string]string{
			"header.html": headerHTML,
			"footer.html": footerHTML,
		},
		Patterns: map[string]string{
			"hero.json": heroPattern,
		},
	}
	if err := pkg.WriteToDir(targetDir); err != nil {
		fmt.Fprintf(stderr, "rawgo theme init FAILED: %v\n", err)
		return 1
	}

	embedGo := fmt.Sprintf(`package %s

import "embed"

// FS embeds the %s theme manifest, stylesheet, Blade layouts, template parts, and block patterns
// for single-binary deployment via pack.MountThemeFS(%q, FS) or app.MountAdminThemeFS(%q, FS).
//
//go:embed theme.json style.css templates parts patterns
var FS embed.FS
`, goPkg, title, baseSlug, baseSlug)
	if err := os.WriteFile(filepath.Join(targetDir, "embed.go"), []byte(embedGo), 0o644); err != nil {
		fmt.Fprintf(stderr, "rawgo theme init FAILED writing embed.go: %v\n", err)
		return 1
	}

	if *asJSON {
		_ = writeIndentedJSON(stdout, map[string]any{
			"status":  "ok",
			"tier":    "package",
			"id":      baseSlug,
			"title":   title,
			"parent":  parentSlug,
			"tone":    tone,
			"dir":     targetDir,
			"package": goPkg,
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo theme init OK: id=%s dir=%s parent=%q\n", baseSlug, targetDir, parentSlug)
	return 0
}

func cmdThemeInspect(args []string, stdout, stderr io.Writer) int {
	flagArgs, posArgs := splitLeadingPositional(args)
	fs := flag.NewFlagSet("theme inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit inspection report as JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	rest := append(posArgs, fs.Args()...)
	if len(rest) == 0 {
		fmt.Fprintln(stderr, "rawgo theme inspect: <dir-or-blade-or-zip> is required")
		return 2
	}
	target := strings.TrimSpace(rest[0])
	pkg, tier, err := loadThemeTarget(target)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo theme inspect FAILED: %v\n", err)
		return 1
	}

	reg := css.NewThemeRegistry(css.ProfileFull)
	reg.SetAssetURLPrefix("/assets/_themes")
	if err := reg.RegisterTheme(pkg); err != nil {
		fmt.Fprintf(stderr, "rawgo theme inspect register FAILED: %v\n", err)
		return 1
	}
	var checks []css.ContrastAuditItem
	var passes bool
	if pkg.Manifest.RawGo.Parent == "" {
		if err := reg.SetActiveTheme("", pkg.Manifest.RawGo.ID); err != nil {
			fmt.Fprintf(stderr, "rawgo theme inspect activate FAILED: %v\n", err)
			return 1
		}
		snap, err := reg.ResolveSnapshot("", "", false)
		if err != nil {
			fmt.Fprintf(stderr, "rawgo theme inspect compile FAILED: %v\n", err)
			return 1
		}
		checks = snap.ContrastAudit
		passes = snap.ContrastPasses
	} else {
		checks, passes = css.AuditThemeContrast(css.ThemeConfig{
			SharedTokens: pkg.Manifest.RawGo.Tokens.Shared,
			LightTokens:  pkg.Manifest.RawGo.Tokens.Light,
			DarkTokens:   pkg.Manifest.RawGo.Tokens.Dark,
		})
	}

	report := map[string]any{
		"status":          "ok",
		"tier":            tier,
		"id":              pkg.Manifest.RawGo.ID,
		"title":           pkg.Manifest.RawGo.Title,
		"version":         pkg.Manifest.RawGo.ThemeVersion,
		"parent":          pkg.Manifest.RawGo.Parent,
		"palette_tone":    pkg.Manifest.RawGo.PaletteTone,
		"templates_count": len(pkg.Templates),
		"parts_count":     len(pkg.Parts),
		"patterns_count":  len(pkg.Patterns),
		"assets_count":    len(pkg.Assets),
		"wcag_aa_passes":  passes,
		"contrast_checks": checks,
	}
	if !passes {
		report["status"] = "wcag_contrast_warning"
	}
	if *asJSON {
		_ = writeIndentedJSON(stdout, report)
	} else {
		fmt.Fprintf(stdout, "rawgo theme inspect: id=%s tier=%s version=%s parent=%q templates=%d parts=%d assets=%d wcag_aa=%v\n",
			pkg.Manifest.RawGo.ID, tier, pkg.Manifest.RawGo.ThemeVersion, pkg.Manifest.RawGo.Parent, len(pkg.Templates), len(pkg.Parts), len(pkg.Assets), passes)
	}
	if !passes {
		return 1
	}
	return 0
}

func cmdThemePack(args []string, stdout, stderr io.Writer) int {
	flagArgs, posArgs := splitLeadingPositional(args)
	fs := flag.NewFlagSet("theme pack", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outFlag := fs.String("out", "", "Output .zip file path")
	asJSON := fs.Bool("json", false, "Emit output as JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	rest := append(posArgs, fs.Args()...)
	if len(rest) == 0 || strings.TrimSpace(*outFlag) == "" {
		fmt.Fprintln(stderr, "rawgo theme pack: <dir-or-blade> and --out <file.zip> are required")
		return 2
	}
	pkg, tier, err := loadThemeTarget(strings.TrimSpace(rest[0]))
	if err != nil {
		fmt.Fprintf(stderr, "rawgo theme pack FAILED: %v\n", err)
		return 1
	}
	zipBytes, err := pkg.ExportZip()
	if err != nil {
		fmt.Fprintf(stderr, "rawgo theme pack export FAILED: %v\n", err)
		return 1
	}
	outPath := strings.TrimSpace(*outFlag)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(stderr, "rawgo theme pack mkdir FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(outPath, zipBytes, 0o644); err != nil {
		fmt.Fprintf(stderr, "rawgo theme pack write FAILED: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = writeIndentedJSON(stdout, map[string]any{
			"status":     "ok",
			"tier":       tier,
			"id":         pkg.Manifest.RawGo.ID,
			"out":        outPath,
			"size_bytes": len(zipBytes),
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo theme pack OK: id=%s tier=%s out=%s (%d bytes)\n", pkg.Manifest.RawGo.ID, tier, outPath, len(zipBytes))
	return 0
}

func cmdThemeDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("theme diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Application or Admin DataDir containing admin.sqlite or cms_state.json")
	sqlitePath := fs.String("sqlite", "", "Explicit path to admin.sqlite (optional)")
	themeID := fs.String("theme", "", "Theme slug to diff (defaults to active theme)")
	tenantID := fs.String("tenant", "", "Tenant ID (defaults to global/default tenant)")
	asJSON := fs.Bool("json", false, "Emit diff report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dataDir) == "" && strings.TrimSpace(*sqlitePath) == "" {
		fmt.Fprintln(stderr, "rawgo theme diff: --data-dir <dir> (or --sqlite <file>) is required")
		return 2
	}

	panel, closeFn, err := openAdminPanelForCLIExport(*dataDir, *sqlitePath)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo theme diff FAILED opening Admin state: %v\n", err)
		return 1
	}
	defer closeFn()

	tid := strings.TrimSpace(*tenantID)
	thID := rawadmin.ThemeSlugify(*themeID)
	if thID == "" {
		thID = panel.ActiveThemeForTenant(tid).ID
	}
	_, overlayFiles, err := panel.ExportThemeOverlayFiles(tid, thID)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo theme diff FAILED: %v\n", err)
		return 1
	}
	revs := panel.ListThemeRevisions(tid, thID)
	checks, wcagPasses := panel.AuditTenantThemeContrast(tid, thID, false)

	keys := make([]string, 0, len(overlayFiles))
	for k := range overlayFiles {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	report := map[string]any{
		"status":          "ok",
		"theme_id":        thID,
		"tenant_id":       tid,
		"revisions_count": len(revs),
		"overlay_files":   keys,
		"has_custom_css":  len(overlayFiles["customizer.css"]) > 0,
		"wcag_aa_passes":  wcagPasses,
		"contrast_checks": checks,
	}
	if *asJSON {
		_ = writeIndentedJSON(stdout, report)
		return 0
	}
	fmt.Fprintf(stdout, "rawgo theme diff: theme=%s revisions=%d overlay_files=%v has_custom_css=%v wcag_aa=%v\n",
		thID, len(revs), keys, len(overlayFiles["customizer.css"]) > 0, wcagPasses)
	return 0
}

func cmdThemeExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("theme export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "Application or Admin DataDir containing admin.sqlite or cms_state.json")
	sqlitePath := fs.String("sqlite", "", "Explicit path to admin.sqlite (optional)")
	themeID := fs.String("theme", "", "Theme slug to export (defaults to active theme for tenant)")
	tenantID := fs.String("tenant", "", "Tenant ID (defaults to global/default tenant)")
	modeFlag := fs.String("mode", "standalone", "Export mode: standalone (full theme dir/.zip) or overlay (theme.json + customizer.css + FSE overrides)")
	strictFlag := fs.Bool("strict", false, "Fail export if resolved theme fails WCAG 2.1 AA contrast checks")
	outPath := fs.String("out", "", "Destination directory, .blade.html sidecar target, or .zip file path")
	asJSON := fs.Bool("json", false, "Emit output as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if (strings.TrimSpace(*dataDir) == "" && strings.TrimSpace(*sqlitePath) == "") || strings.TrimSpace(*outPath) == "" {
		fmt.Fprintln(stderr, "rawgo theme export: --data-dir <dir> (or --sqlite <file>) and --out <dir-or-blade-or-zip> are required")
		return 2
	}

	mode := strings.ToLower(strings.TrimSpace(*modeFlag))
	if mode != "standalone" && mode != "overlay" {
		fmt.Fprintf(stderr, "rawgo theme export: invalid --mode %q (expected standalone or overlay)\n", *modeFlag)
		return 2
	}

	panel, closeFn, err := openAdminPanelForCLIExport(*dataDir, *sqlitePath)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo theme export FAILED opening Admin state: %v\n", err)
		return 1
	}
	defer closeFn()

	tid := strings.TrimSpace(*tenantID)
	thID := rawadmin.ThemeSlugify(*themeID)
	if thID == "" {
		thID = panel.ActiveThemeForTenant(tid).ID
	}
	if *strictFlag {
		if _, passes := panel.AuditTenantThemeContrast(tid, thID, false); !passes {
			fmt.Fprintf(stderr, "rawgo theme export FAILED (--strict): theme %q fails WCAG 2.1 AA contrast requirements\n", thID)
			return 1
		}
	}
	dest := strings.TrimSpace(*outPath)

	if strings.HasSuffix(strings.ToLower(dest), ".zip") {
		zipBytes, zErr := panel.ExportThemeBundleZip(tid, thID)
		if zErr != nil {
			fmt.Fprintf(stderr, "rawgo theme export .zip FAILED: %v\n", zErr)
			return 1
		}
		filename := rawadmin.ThemeSlugify(thID) + ".zip"
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			fmt.Fprintf(stderr, "rawgo theme export mkdir FAILED: %v\n", err)
			return 1
		}
		if err := os.WriteFile(dest, zipBytes, 0o644); err != nil {
			fmt.Fprintf(stderr, "rawgo theme export write FAILED: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = writeIndentedJSON(stdout, map[string]any{
				"status":     "ok",
				"mode":       "zip",
				"theme_id":   thID,
				"tenant_id":  tid,
				"filename":   filename,
				"out":        dest,
				"size_bytes": len(zipBytes),
			})
			return 0
		}
		fmt.Fprintf(stdout, "rawgo theme export OK: theme=%s out=%s (%d bytes)\n", thID, dest, len(zipBytes))
		return 0
	}

	// Tier 1 -> Tier 2 Sidecar Overlay Export: if --out points to <Name>.blade.html, write <Name>.theme.json
	// and <Name>.customizer.css alongside <Name>.blade.html without modifying the developer's Blade layout!
	if strings.HasSuffix(strings.ToLower(dest), ".blade.html") {
		_, overlayFiles, oErr := panel.ExportThemeOverlayFiles(tid, thID)
		if oErr != nil {
			fmt.Fprintf(stderr, "rawgo theme export sidecar FAILED: %v\n", oErr)
			return 1
		}
		prefix := dest[:len(dest)-len(".blade.html")]
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			fmt.Fprintf(stderr, "rawgo theme export mkdir FAILED: %v\n", err)
			return 1
		}
		var written []string
		if rawJSON := overlayFiles["theme.json"]; len(rawJSON) > 0 {
			p := prefix + ".theme.json"
			if err := os.WriteFile(p, rawJSON, 0o644); err != nil {
				fmt.Fprintf(stderr, "rawgo theme export write %s FAILED: %v\n", p, err)
				return 1
			}
			written = append(written, p)
		}
		if rawCust := overlayFiles["customizer.css"]; len(rawCust) > 0 {
			p := prefix + ".customizer.css"
			if err := os.WriteFile(p, rawCust, 0o644); err != nil {
				fmt.Fprintf(stderr, "rawgo theme export write %s FAILED: %v\n", p, err)
				return 1
			}
			written = append(written, p)
		}
		if *asJSON {
			_ = writeIndentedJSON(stdout, map[string]any{
				"status":        "ok",
				"mode":          "sidecar-overlay",
				"theme_id":      thID,
				"tenant_id":     tid,
				"written_files": written,
			})
			return 0
		}
		fmt.Fprintf(stdout, "rawgo theme export OK (sidecar-overlay): theme=%s files=%v\n", thID, written)
		return 0
	}

	if err := panel.ExportThemeToDirWithMode(tid, thID, dest, mode); err != nil {
		fmt.Fprintf(stderr, "rawgo theme export directory FAILED: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = writeIndentedJSON(stdout, map[string]any{
			"status":    "ok",
			"mode":      mode,
			"theme_id":  thID,
			"tenant_id": tid,
			"out":       dest,
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo theme export OK: theme=%s mode=%s dir=%s\n", thID, mode, dest)
	return 0
}

func openAdminPanelForCLIExport(dataDir, explicitSQLite string) (*rawadmin.Panel, func(), error) {
	noop := func() {}
	dbCandidates := []string{}
	if s := strings.TrimSpace(explicitSQLite); s != "" {
		dbCandidates = append(dbCandidates, s)
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		dbCandidates = append(dbCandidates,
			filepath.Join(d, "admin", "admin.sqlite"),
			filepath.Join(d, "admin.sqlite"),
		)
	}
	for _, cand := range dbCandidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			sqDB, oErr := sqlite.Open(cand)
			if oErr != nil {
				return nil, noop, oErr
			}
			sqlStore, stErr := rawadmin.NewSQLDataStore(sqDB, rawadmin.SQLDialectQuestion)
			if stErr != nil {
				_ = sqDB.Close()
				return nil, noop, stErr
			}
			sqlCMS, cmsErr := rawadmin.NewSQLCMSBackend(context.Background(), sqDB, rawadmin.SQLDialectQuestion)
			if cmsErr != nil {
				_ = sqDB.Close()
				return nil, noop, cmsErr
			}
			pnl, pErr := rawadmin.New(rawadmin.Config{
				BrandTitle:           "RawGo CLI Export",
				DataDir:              filepath.Dir(cand),
				Store:                sqlStore,
				CMSBackend:           sqlCMS,
				AllowUnauthenticated: true,
			})
			if pErr != nil {
				_ = sqDB.Close()
				return nil, noop, pErr
			}
			return pnl, func() { _ = sqDB.Close() }, nil
		}
	}

	resolvedDir := strings.TrimSpace(dataDir)
	for _, sub := range []string{"admin_panel", "admin"} {
		cand := filepath.Join(resolvedDir, sub)
		if info, err := os.Stat(filepath.Join(cand, "cms_state.json")); err == nil && !info.IsDir() {
			resolvedDir = cand
			break
		}
	}
	pnl, err := rawadmin.New(rawadmin.Config{
		BrandTitle:           "RawGo CLI Export",
		DataDir:              resolvedDir,
		AllowUnauthenticated: true,
	})
	return pnl, noop, err
}

func runThemeSelfTest(stdout, stderr io.Writer, asJSON bool) int {
	tmp, err := os.MkdirTemp("", "rawgo-theme-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "theme self-test mkdir FAILED: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)

	singleBladePath := filepath.Join(tmp, "resources", "views", "layouts", "themes", "MyFirstTheme.blade.html")
	parentDir := filepath.Join(tmp, "nordic-parent")
	childDir := filepath.Join(tmp, "nordic-child")
	zipFile := filepath.Join(tmp, "nordic-child.zip")
	dataDir := filepath.Join(tmp, "appdata")
	exportDir := filepath.Join(tmp, "exported-git-theme")

	var discard io.Writer = io.Discard
	if code := cmdThemeInit([]string{"--single-file", singleBladePath}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemeInspect([]string{singleBladePath}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemeInit([]string{"--dir", parentDir, "--id", "nordic-parent", "--title", "Nordic Parent"}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemeInit([]string{"--dir", childDir, "--id", "nordic-child", "--title", "Nordic Child", "--parent", "nordic-parent"}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemeInspect([]string{parentDir}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemeInspect([]string{childDir}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemePack([]string{"--out", zipFile, childDir}, discard, stderr); code != 0 {
		return code
	}

	if err := os.MkdirAll(filepath.Join(dataDir, "admin"), 0o700); err != nil {
		fmt.Fprintf(stderr, "theme self-test mkdir dataDir FAILED: %v\n", err)
		return 1
	}
	sqDB, err := sqlite.Open(filepath.Join(dataDir, "admin", "admin.sqlite"))
	if err != nil {
		fmt.Fprintf(stderr, "theme self-test sqlite.Open FAILED: %v\n", err)
		return 1
	}
	sqlStore, _ := rawadmin.NewSQLDataStore(sqDB, rawadmin.SQLDialectQuestion)
	sqlCMS, _ := rawadmin.NewSQLCMSBackend(context.Background(), sqDB, rawadmin.SQLDialectQuestion)
	pnl, err := rawadmin.New(rawadmin.Config{
		BrandTitle:           "SelfTest Studio",
		DataDir:              filepath.Join(dataDir, "admin"),
		Store:                sqlStore,
		CMSBackend:           sqlCMS,
		AllowUnauthenticated: true,
	})
	if err != nil {
		_ = sqDB.Close()
		fmt.Fprintf(stderr, "theme self-test admin.New FAILED: %v\n", err)
		return 1
	}
	sys := &rawadmin.Principal{ID: "cli-op", IsSuperAdmin: true}
	zipRaw, _ := os.ReadFile(zipFile)
	if _, err := pnl.InstallUploadedThemeBundle(context.Background(), sys, "nordic-child.zip", zipRaw); err != nil {
		_ = sqDB.Close()
		fmt.Fprintf(stderr, "theme self-test InstallUploadedThemeBundle FAILED: %v\n", err)
		return 1
	}
	_, _ = pnl.ActivateThemeForTenant(context.Background(), sys, "nordic-child")
	_, err = pnl.SaveCustomizerChangeset(context.Background(), sys, rawadmin.CustomizerChangeset{
		ThemeID:       "nordic-child",
		PrimaryColor:  "#1d4ed8",
		AdditionalCSS: ".cli-exported-banner { border-radius: 0.75rem; }",
	}, true)
	_ = sqDB.Close()
	if err != nil {
		fmt.Fprintf(stderr, "theme self-test SaveCustomizerChangeset FAILED: %v", err)
		return 1
	}

	if code := cmdThemeDiff([]string{"--data-dir", dataDir}, discard, stderr); code != 0 {
		return code
	}
	if code := cmdThemeExport([]string{"--data-dir", dataDir, "--strict", "--out", exportDir}, discard, stderr); code != 0 {
		return code
	}
	// Also verify Tier 1 -> Tier 2 sidecar overlay export preserves MyFirstTheme.blade.html untouched!
	origBlade, _ := os.ReadFile(singleBladePath)
	if code := cmdThemeExport([]string{"--data-dir", dataDir, "--mode", "overlay", "--out", singleBladePath}, discard, stderr); code != 0 {
		return code
	}
	afterBlade, _ := os.ReadFile(singleBladePath)
	if string(origBlade) != string(afterBlade) {
		fmt.Fprintln(stderr, "theme self-test sidecar overlay export mutated MyFirstTheme.blade.html!")
		return 1
	}
	if _, err := os.Stat(strings.TrimSuffix(singleBladePath, ".blade.html") + ".theme.json"); err != nil {
		fmt.Fprintf(stderr, "theme self-test expected MyFirstTheme.theme.json sidecar: %v\n", err)
		return 1
	}

	exportedJSON, err := os.ReadFile(filepath.Join(exportDir, "theme.json"))
	if err != nil || !strings.Contains(string(exportedJSON), "#1d4ed8") {
		fmt.Fprintf(stderr, "theme self-test exported theme.json missing #1d4ed8: err=%v\n", err)
		return 1
	}
	exportedCSS, err := os.ReadFile(filepath.Join(exportDir, "style.css"))
	if err != nil || !strings.Contains(string(exportedCSS), ".cli-exported-banner") {
		fmt.Fprintf(stderr, "theme self-test exported style.css missing Customizer CSS: err=%v\n", err)
		return 1
	}

	if asJSON {
		_ = writeIndentedJSON(stdout, map[string]any{
			"self_test":        "PASS",
			"scaffolded":       []string{"my-first-theme", "nordic-parent", "nordic-child"},
			"wcag_aa_verified": true,
			"zip_packed":       true,
			"sqlite_exported":  true,
			"sidecar_overlay":  true,
		})
		return 0
	}
	fmt.Fprintln(stdout, "rawgo theme self-test OK: single_file=PASS init=PASS inspect=PASS pack=PASS diff=PASS sqlite_export=PASS sidecar_overlay=PASS")
	return 0
}

func loadThemeTarget(target string) (*css.ThemePackage, string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, "", err
	}
	if info.IsDir() {
		pkg, dErr := css.LoadThemeDir(target)
		return pkg, "package", dErr
	}
	if strings.HasSuffix(strings.ToLower(target), ".blade.html") {
		pkg, tier, bErr := loadBladeThemeFile(target)
		return pkg, tier, bErr
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return nil, "", err
	}
	pkg, zErr := css.LoadThemeZip(raw)
	return pkg, "zip", zErr
}

func loadBladeThemeFile(bladePath string) (*css.ThemePackage, string, error) {
	rawBlade, err := os.ReadFile(bladePath)
	if err != nil {
		return nil, "", err
	}
	baseName := strings.TrimSuffix(filepath.Base(bladePath), ".blade.html")
	meta, extCSS, cleaned := view.ExtractBladeThemeMetadataAndStyles(string(rawBlade))
	slug := view.ThemeNameSlug(baseName)
	if m := view.ThemeNameSlug(meta["id"]); m != "" {
		slug = m
	}
	title := view.ThemeHumanTitle(baseName)
	if t := strings.TrimSpace(meta["title"]); t != "" {
		title = t
	}
	parent := view.ThemeNameSlug(meta["parent"])
	tone := strings.ToLower(strings.TrimSpace(meta["palette"]))
	if tone != "dark" {
		tone = "light"
	}

	manifest := css.ThemeManifest{
		Schema:  "https://schemas.wp.org/trunk/theme.json",
		Version: 3,
		RawGo: css.ThemeRawGoMeta{
			Schema:       css.ThemeSchemaV1,
			ID:           slug,
			Title:        title,
			ThemeVersion: "1.0.0",
			Parent:       parent,
			PaletteTone:  tone,
			Tokens: css.ThemeTokenSet{
				Light: map[string]string{
					"--raw-bg":      "#ffffff",
					"--raw-surface": "#f8fafc",
					"--raw-text":    "#0f172a",
					"--raw-muted":   "#475569",
					"--raw-primary": "#0f766e",
					"--raw-border":  "#64748b",
				},
				Dark: map[string]string{
					"--raw-bg":      "#0b0f19",
					"--raw-surface": "#111827",
					"--raw-text":    "#f8fafc",
					"--raw-muted":   "#cbd5e1",
					"--raw-primary": "#38bdf8",
					"--raw-border":  "#64748b",
				},
			},
		},
	}
	tier := "single-file"
	prefix := strings.TrimSuffix(bladePath, ".blade.html")
	if sideJSON, jErr := os.ReadFile(prefix + ".theme.json"); jErr == nil {
		tier = "sidecar"
		if err := json.Unmarshal(sideJSON, &manifest); err != nil {
			return nil, "", err
		}
		if manifest.RawGo.ID == "" {
			manifest.RawGo.ID = slug
		}
	}
	manifest.NormalizeAndSync()

	var cssParts []string
	if sideCSS, cErr := os.ReadFile(prefix + ".css"); cErr == nil {
		tier = "sidecar"
		clean, sErr := css.SanitizeThemePackageCSS(string(sideCSS))
		if sErr != nil {
			return nil, "", sErr
		}
		cssParts = append(cssParts, clean)
	}
	if strings.TrimSpace(extCSS) != "" {
		clean, sErr := css.SanitizeThemePackageCSS(extCSS)
		if sErr != nil {
			return nil, "", sErr
		}
		cssParts = append(cssParts, clean)
	}
	if custCSS, cErr := os.ReadFile(prefix + ".customizer.css"); cErr == nil {
		tier = "sidecar"
		clean, sErr := css.SanitizeThemePackageCSS(string(custCSS))
		if sErr != nil {
			return nil, "", sErr
		}
		cssParts = append(cssParts, clean)
	}
	return &css.ThemePackage{
		Manifest: manifest,
		StyleCSS: strings.Join(cssParts, "\n"),
		Templates: map[string]string{
			"layout.blade.html": cleaned,
		},
	}, tier, nil
}

func splitLeadingPositional(args []string) (flagArgs []string, posArgs []string) {
	i := 0
	for i < len(args) && !strings.HasPrefix(args[i], "-") {
		posArgs = append(posArgs, args[i])
		i++
	}
	return args[i:], posArgs
}

func sanitizeGoPackageIdent(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && b.Len() > 0) || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" {
		return "theme"
	}
	return out
}

func buildSingleFileThemeBlade(slug, title, parentSlug, tone string) string {
	parentLine := ""
	if parentSlug != "" {
		parentLine = "Parent: " + parentSlug + "\n"
	}
	return fmt.Sprintf(`{{--
@theme
ID: %s
Title: %s
%sPalette: %s
Version: 1.0.0
--}}
<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>@if($Title){{ $Title }} — @endif{{ themeOption("site_title", %q) }}</title>
  @themeHead
  <style @themeStyle>
    @layer components {
      .theme-shell-header {
        border-block-end: 1px solid var(--raw-border);
        padding-block: 1rem;
      }
      .theme-shell-main {
        max-width: var(--raw-container-xl, 1200px);
        margin-inline: auto;
        padding: 1.5rem;
      }
    }
  </style>
  @yield('head')
</head>
<body class="wp-block-theme-body">
  @themeBodyOpen
  <div class="wp-site-blocks">
    <header class="wp-block-template-header theme-shell-header">
      <div class="wp-block-header-inner">
        <p class="wp-block-site-title"><a href="/">{{ themeOption("site_title", %q) }}</a></p>
        <nav class="wp-block-navigation" aria-label="Primary">@themeMenu('primary')</nav>
      </div>
    </header>
    <main id="wp--skip-link--target" class="wp-block-main theme-shell-main" data-spa-outlet="main">
      @yield('content')
    </main>
    <aside class="theme-shell-widgets">@themeWidgets('primary-sidebar')</aside>
    <footer class="wp-block-template-footer">
      <div class="wp-block-footer-inner">
        <span>{{ themeOption("footer_credit", "Powered by RawGo.") }}</span>
      </div>
    </footer>
  </div>
  @stack('scripts')
  @yield('scripts')
  @liveScripts
</body>
</html>
`, slug, title, parentLine, tone, title, title)
}

func canonicalScaffoldLayoutBlade(parentSlug string) string {
	if parentSlug != "" {
		return `@extends('parent::layout')
@section('content')
  <div class="theme-card-wrap">
    @yield('child_content')
  </div>
@endsection
`
	}
	return `<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>@if($Title){{ $Title }} — @endif{{ cmsSiteTitle($__root__) }}</title>
  @themeHead
  @yield('head')
</head>
<body class="wp-block-theme-body">
  @themeBodyOpen
  <div class="wp-site-blocks">
    {!! cmsHeaderHTML($__root__) !!}
    <main id="wp--skip-link--target" class="wp-block-main" data-spa-outlet="main">
      @yield('content')
    </main>
    {!! cmsFooterHTML($__root__) !!}
  </div>
  @stack('scripts')
  @yield('scripts')
</body>
</html>
`
}

func writeIndentedJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
