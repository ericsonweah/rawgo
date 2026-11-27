// Package boundary enforces RawXForge's three-tier dependency and asset provenance policy:
//  1. RawGo primitives & MVC remain 100% zero-third-party-dependency.
//  2. RawXForge Go backend & first-party JS/CSS (web/forge) remain 100% zero-third-party-dependency.
//  3. Supplied Vuexy vendor assets live strictly inside web/vendor/vuexy with exact SHA-256 inventory parity.
package boundary

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type VendorInventoryFile struct {
	Product                string `json:"product"`
	TemplatePackage        string `json:"template_package"`
	Version                string `json:"version"`
	License                string `json:"license"`
	BoundaryScope          string `json:"boundary_scope"`
	RawGoContaminationRule string `json:"rawgo_contamination_rule"`
	Files                  []struct {
		Path   string `json:"path"`
		Bytes  int64  `json:"bytes"`
		SHA256 string `json:"sha256"`
	} `json:"files"`
}

// Report summarizes all boundary and provenance checks across RawGo and RawXForge.
type Report struct {
	OK                        bool     `json:"ok"`
	AppGoFilesChecked         int      `json:"app_go_files_checked"`
	FirstPartyWebFilesChecked int      `json:"first_party_web_files_checked"`
	VuexyVendorFilesVerified  int      `json:"vuexy_vendor_files_verified"`
	RawGoPrimitivesChecked    int      `json:"rawgo_primitives_checked"`
	HandoffManifestChecked    int      `json:"handoff_manifest_checked"`
	Violations                []string `json:"violations,omitempty"`
}

var (
	jsImportRe     = regexp.MustCompile(`(?m)(?:import\s+(?:[^'"]+from\s+)?|import\s*\(|export\s+[^'"]*from\s+)['"]([^'"]+)['"]`)
	cssURLRe       = regexp.MustCompile(`(?i)@import\s+(?:url\()?['"]?(https?:|//)`)
	htmlExtAssetRe = regexp.MustCompile(`(?i)<(?:script|link|img|iframe)\b[^>]*(?:src|href)\s*=\s*['"](https?:|//)`)
)

// VerifyAll audits RawXForge's Go AST/go.mod, first-party frontend assets, Vuexy vendor SHA-256 inventory,
// and RawGo's zero-dependency primitive/handoff boundaries.
func VerifyAll(rawgoRoot, appRoot string) (Report, error) {
	absRawGo, err := filepath.Abs(rawgoRoot)
	if err != nil {
		return Report{}, err
	}
	absApp, err := filepath.Abs(appRoot)
	if err != nil {
		return Report{}, err
	}

	var rep Report

	// 1. Check apps/rawxforge/go.mod for zero external dependencies
	goModRaw, err := os.ReadFile(filepath.Join(absApp, "go.mod"))
	if err != nil {
		rep.Violations = append(rep.Violations, "missing apps/rawxforge/go.mod: "+err.Error())
	} else {
		checkAppGoMod(string(goModRaw), &rep)
	}

	// 2. AST-scan all .go files in apps/rawxforge
	fset := token.NewFileSet()
	_ = filepath.WalkDir(absApp, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rep.AppGoFilesChecked++
		f, perr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if perr != nil {
			rep.Violations = append(rep.Violations, fmt.Sprintf("parse %s: %v", p, perr))
			return nil
		}
		for _, imp := range f.Imports {
			pkg := strings.Trim(imp.Path.Value, `"`)
			if pkg == "C" {
				rep.Violations = append(rep.Violations, fmt.Sprintf("forbidden CGo import in %s", p))
				continue
			}
			firstSeg := strings.Split(pkg, "/")[0]
			if strings.Contains(firstSeg, ".") && !strings.HasPrefix(pkg, "github.com/ericsonweah/rawgo/") {
				rep.Violations = append(rep.Violations, fmt.Sprintf("forbidden third-party Go import %q in %s", pkg, p))
			}
		}
		return nil
	})

	// 3. Ensure zero npm/node_modules/bundler lockfiles inside apps/rawxforge and scan web/forge
	for _, banned := range []string{"package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "node_modules"} {
		if _, serr := os.Stat(filepath.Join(absApp, banned)); serr == nil {
			rep.Violations = append(rep.Violations, "forbidden npm/bundler artifact in apps/rawxforge: "+banned)
		}
	}

	forgeWebDir := filepath.Join(absApp, "web", "forge")
	if _, serr := os.Stat(forgeWebDir); serr == nil {
		_ = filepath.WalkDir(forgeWebDir, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".js" && ext != ".mjs" && ext != ".css" {
				return nil
			}
			rep.FirstPartyWebFilesChecked++
			raw, rerr := os.ReadFile(p)
			if rerr != nil {
				return nil
			}
			src := string(raw)
			if ext == ".css" && cssURLRe.MatchString(src) {
				rep.Violations = append(rep.Violations, fmt.Sprintf("external CSS @import in %s", p))
			}
			if ext == ".js" || ext == ".mjs" {
				for _, m := range jsImportRe.FindAllStringSubmatch(src, -1) {
					spec := m[1]
					if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") && !strings.HasPrefix(spec, "/") {
						rep.Violations = append(rep.Violations, fmt.Sprintf("forbidden bare/CDN JS import %q in %s", spec, p))
					}
				}
			}
			return nil
		})
	}

	viewsWebDir := filepath.Join(absApp, "web", "views")
	if _, serr := os.Stat(viewsWebDir); serr == nil {
		_ = filepath.WalkDir(viewsWebDir, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".html") {
				return nil
			}
			rep.FirstPartyWebFilesChecked++
			raw, rerr := os.ReadFile(p)
			if rerr == nil && htmlExtAssetRe.Match(raw) {
				rep.Violations = append(rep.Violations, fmt.Sprintf("external CDN/remote asset tag in HTML view %s", p))
			}
			return nil
		})
	}

	// 4. Verify Vuexy vendor directory matches VENDOR_INVENTORY.json 1:1 with SHA-256 digests and NOTICE.md
	vendorDir := filepath.Join(absApp, "web", "vendor", "vuexy")
	if _, serr := os.Stat(filepath.Join(vendorDir, "NOTICE.md")); serr != nil {
		rep.Violations = append(rep.Violations, "missing web/vendor/vuexy/NOTICE.md license attribution")
	}
	invRaw, err := os.ReadFile(filepath.Join(vendorDir, "VENDOR_INVENTORY.json"))
	if err != nil {
		rep.Violations = append(rep.Violations, "missing web/vendor/vuexy/VENDOR_INVENTORY.json: "+err.Error())
	} else {
		var inv VendorInventoryFile
		if jerr := json.Unmarshal(invRaw, &inv); jerr != nil {
			rep.Violations = append(rep.Violations, "malformed VENDOR_INVENTORY.json: "+jerr.Error())
		} else {
			expected := make(map[string]string, len(inv.Files))
			for _, f := range inv.Files {
				expected[f.Path] = strings.ToLower(f.SHA256)
				diskPath := filepath.Join(vendorDir, filepath.FromSlash(f.Path))
				data, ferr := os.ReadFile(diskPath)
				if ferr != nil {
					rep.Violations = append(rep.Violations, "missing inventoried Vuexy file: "+f.Path)
					continue
				}
				sum := sha256.Sum256(data)
				gotHex := hex.EncodeToString(sum[:])
				if gotHex != strings.ToLower(f.SHA256) {
					rep.Violations = append(rep.Violations, fmt.Sprintf("Vuexy SHA-256 mismatch for %s: got %s expected %s", f.Path, gotHex, f.SHA256))
					continue
				}
				rep.VuexyVendorFilesVerified++
			}
			// Reject any uninventoried file anywhere under web/vendor/vuexy (except NOTICE.md and VENDOR_INVENTORY.json)
			_ = filepath.WalkDir(vendorDir, func(p string, d fs.DirEntry, werr error) error {
				if werr != nil || d.IsDir() {
					return nil
				}
				rel, _ := filepath.Rel(vendorDir, p)
				relSlash := filepath.ToSlash(rel)
				if relSlash == "NOTICE.md" || relSlash == "VENDOR_INVENTORY.json" {
					return nil
				}
				if _, ok := expected[relSlash]; !ok {
					rep.Violations = append(rep.Violations, "uninventoried vendor asset in web/vendor/vuexy: "+relSlash)
				}
				return nil
			})
		}
	}

	// 5. Verify zero Vuexy contamination inside RawGo primitives/, mvc/, frontend/, examples/
	for _, dirName := range []string{"primitives", "mvc", "frontend", "examples"} {
		_ = filepath.WalkDir(filepath.Join(absRawGo, dirName), func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			low := strings.ToLower(d.Name())
			if strings.Contains(low, "vuexy") || low == "tabler-icons.css" {
				rep.Violations = append(rep.Violations, "Vuexy asset leaked into RawGo distribution path: "+p)
			}
			return nil
		})
	}

	// 6. Verify RawGo primitives/*/go.mod independence (zero require/replace)
	entries, _ := os.ReadDir(filepath.Join(absRawGo, "primitives"))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		gm := filepath.Join(absRawGo, "primitives", ent.Name(), "go.mod")
		raw, rerr := os.ReadFile(gm)
		if rerr != nil {
			continue
		}
		rep.RawGoPrimitivesChecked++
		txt := string(raw)
		if strings.Contains(txt, "require") || strings.Contains(txt, "replace") {
			rep.Violations = append(rep.Violations, fmt.Sprintf("primitive %s/go.mod contains forbidden require/replace", ent.Name()))
		}
	}

	// 7. Verify HANDOFF_MANIFEST.json SHA-256 digests if present
	manifestPath := filepath.Join(absRawGo, "HANDOFF_MANIFEST.json")
	if mRaw, merr := os.ReadFile(manifestPath); merr == nil {
		var hm struct {
			Files []struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
			} `json:"files"`
		}
		if json.Unmarshal(mRaw, &hm) == nil {
			for _, item := range hm.Files {
				ext := filepath.Ext(item.Path)
				base := strings.TrimSuffix(item.Path, ext)
				candidates := []string{
					filepath.Join(absRawGo, filepath.FromSlash(item.Path)),
					filepath.Join(absRawGo, filepath.FromSlash(base+"-old"+ext)),
				}
				matched := false
				for _, cand := range candidates {
					if data, ferr := os.ReadFile(cand); ferr == nil {
						sum := sha256.Sum256(data)
						if hex.EncodeToString(sum[:]) == strings.ToLower(item.SHA256) {
							matched = true
							break
						}
					}
				}
				if !matched {
					rep.Violations = append(rep.Violations, "HANDOFF_MANIFEST digest mismatch: "+item.Path)
					continue
				}
				rep.HandoffManifestChecked++
			}
		}
	}

	sort.Strings(rep.Violations)
	rep.OK = len(rep.Violations) == 0
	return rep, nil
}

func checkAppGoMod(content string, rep *Report) {
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "module ") || strings.HasPrefix(line, "go ") || line == "require (" || line == "replace (" || line == ")" {
			continue
		}
		line = strings.TrimPrefix(line, "require ")
		line = strings.TrimPrefix(line, "replace ")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		modPath := fields[0]
		if !strings.HasPrefix(modPath, "github.com/ericsonweah/rawgo/") {
			rep.Violations = append(rep.Violations, "forbidden external module in apps/rawxforge/go.mod: "+modPath)
		}
		// Reject machine-specific absolute filesystem paths or external modules in replace directives
		for i, tok := range fields {
			if tok == "=>" && i+1 < len(fields) {
				target := fields[i+1]
				if filepath.IsAbs(target) {
					rep.Violations = append(rep.Violations, "forbidden absolute filesystem replace path in apps/rawxforge/go.mod: "+target)
				} else if !strings.HasPrefix(target, "./") && !strings.HasPrefix(target, "../") && !strings.HasPrefix(target, "github.com/ericsonweah/rawgo/") {
					rep.Violations = append(rep.Violations, "forbidden external replace target in apps/rawxforge/go.mod: "+target)
				}
			}
		}
	}
}
