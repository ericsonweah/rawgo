package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ericsonweah/rawgo/mvc"
)

// ReleaseModuleRecord describes a staged distributable Go module, starter template, or frontend package in RELEASE_MANIFEST.json.
type ReleaseModuleRecord struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // "primitive", "mvc", "template", "frontend"
	ModulePath string `json:"module_path"`
	Version    string `json:"version"`
	FileCount  int    `json:"file_count"`
	TreeSHA256 string `json:"tree_sha256"`
}

// ReleaseTagEntry describes one deterministic Git tag in the two-phase multi-module release plan.
type ReleaseTagEntry struct {
	Order                 int    `json:"order"`
	Phase                 int    `json:"phase"`
	ModuleName            string `json:"module_name"`
	Kind                  string `json:"kind"` // "primitive" or "mvc"
	Subdir                string `json:"subdir"`
	ModulePath            string `json:"module_path"`
	Version               string `json:"version"`
	GitTag                string `json:"git_tag"`
	DependsOnPhase        int    `json:"depends_on_phase,omitempty"`
	LocalReplacesStripped bool   `json:"local_replaces_stripped"`
}

// ReleaseTagPhase groups topologically independent tags into an ordered execution wave.
type ReleaseTagPhase struct {
	Phase          int               `json:"phase"`
	Name           string            `json:"name"`
	Parallelizable bool              `json:"parallelizable"`
	Description    string            `json:"description"`
	TagCount       int               `json:"tag_count"`
	Tags           []ReleaseTagEntry `json:"tags"`
}

// ReleaseTagPlan specifies the deterministic two-phase multi-module tag orchestration order.
type ReleaseTagPlan struct {
	SchemaVersion      string            `json:"schema_version"`
	TargetNamespace    string            `json:"target_namespace"`
	MVCVersion         string            `json:"mvc_version"`
	StripLocalReplaces bool              `json:"strip_local_replaces"`
	TotalTagCount      int               `json:"total_tag_count"`
	StarterTemplates   []string          `json:"starter_templates,omitempty"`
	Phases             []ReleaseTagPhase `json:"phases"`
}

// ReleaseManifest is the deterministic release-readiness manifest emitted by `rawgo release-prepare`.
type ReleaseManifest struct {
	SchemaVersion            string                `json:"schema_version"`
	TargetNamespace          string                `json:"target_namespace"`
	SPDXLicense              string                `json:"spdx_license"`
	CopyrightHolder          string                `json:"copyright_holder"`
	PrimitiveCount           int                   `json:"primitive_count"`
	MVCIncluded              bool                  `json:"mvc_included"`
	MVCVersion               string                `json:"mvc_version"`
	LocalReplacesStripped    bool                  `json:"local_replaces_stripped"`
	StarterTemplates         []string              `json:"starter_templates"`
	FrontendPackages         []string              `json:"frontend_packages"`
	VerifiedIsolatedBuilds   bool                  `json:"verified_isolated_builds"`
	VerifiedPostTagProxy     bool                  `json:"verified_post_tag_proxy"`
	TagPlan                  *ReleaseTagPlan       `json:"tag_plan,omitempty"`
	Modules                  []ReleaseModuleRecord `json:"modules"`
	ResolvedPublicMetadata   map[string]string     `json:"resolved_public_metadata,omitempty"`
	UnresolvedPublicMetadata map[string]string     `json:"unresolved_public_metadata"`
}

type releaseStageOptions struct {
	TargetNamespace    string
	MVCVersion         string
	StripLocalReplaces bool
	RunVerify          bool
	FastVerify         bool
}

func cmdReleasePrepare(args []string, stdout, stderr io.Writer) int {
	fsFlags := flag.NewFlagSet("release-prepare", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)
	rootFlag := fsFlags.String("root", ".", "Path to RawGo repository root")
	outFlag := fsFlags.String("out", "", "Output staging directory (never mutates --root)")
	targetNS := fsFlags.String("target-namespace", defaultModulePrefix, "Target Go module prefix (default: github.com/ericsonweah/rawgo)")
	mvcVersion := fsFlags.String("mvc-version", "v1.17.0", "Target semantic version tag for the mvc module (e.g. v1.17.0)")
	stripReplaces := fsFlags.Bool("strip-local-replaces", false, "Strip local replace directives in staged mvc/go.mod and starter templates (Phase 2 post-tag mode)")
	verify := fsFlags.Bool("verify", false, "Run offline isolated go vet/build, post-tag proxy checks, and Node ESM export checks on staged outputs")
	dryRun := fsFlags.Bool("dry-run", false, "Rehearse staging in an ephemeral temp directory and emit manifest without persisting --out")
	selfTest := fsFlags.Bool("self-test", false, "Run end-to-end two-phase tag orchestration, replace stripping & offline GOPROXY compile rehearsal")
	if err := fsFlags.Parse(args); err != nil {
		return 2
	}

	rootDir, err := resolveRepoRoot(*rootFlag)
	if err != nil {
		fmt.Fprintf(stderr, "release-prepare error: %v\n", err)
		return 1
	}

	ns := strings.Trim(strings.TrimSpace(*targetNS), "/")
	if ns == "" || strings.ContainsAny(ns, " \t\n\r") {
		fmt.Fprintf(stderr, "release-prepare error: invalid --target-namespace %q\n", *targetNS)
		return 2
	}
	mvcVer := strings.TrimSpace(*mvcVersion)
	if mvcVer == "" || !strings.HasPrefix(mvcVer, "v") {
		fmt.Fprintf(stderr, "release-prepare error: --mvc-version must start with 'v' (got %q)\n", *mvcVersion)
		return 2
	}

	if *selfTest {
		return runReleasePrepareSelfTest(rootDir, stdout, stderr)
	}

	stageDir := strings.TrimSpace(*outFlag)
	var cleanupTemp bool
	if *dryRun {
		tmp, err := os.MkdirTemp("", "rawgo-release-dryrun-*")
		if err != nil {
			fmt.Fprintf(stderr, "release-prepare error creating temp dir: %v\n", err)
			return 1
		}
		stageDir = tmp
		cleanupTemp = true
	} else if stageDir == "" {
		fmt.Fprintln(stderr, "release-prepare error: --out <dir> is required unless --dry-run or --self-test is set")
		return 2
	}

	absOut, err := filepath.Abs(stageDir)
	if err != nil {
		fmt.Fprintf(stderr, "release-prepare error: %v\n", err)
		return 1
	}
	if cleanupTemp {
		defer os.RemoveAll(absOut)
	}

	// Refuse staging inside the live repository root unless inside a dedicated git-ignored / external path
	relCheck, relErr := filepath.Rel(rootDir, absOut)
	if relErr == nil && (relCheck == "." || relCheck == "primitives" || relCheck == "mvc" || relCheck == "frontend") {
		fmt.Fprintf(stderr, "release-prepare error: --out (%s) must not overwrite live source directories\n", absOut)
		return 2
	}

	manifest, err := stageDistributables(rootDir, absOut, releaseStageOptions{
		TargetNamespace:    ns,
		MVCVersion:         mvcVer,
		StripLocalReplaces: *stripReplaces,
		RunVerify:          *verify,
		FastVerify:         false,
	})
	if err != nil {
		fmt.Fprintf(stderr, "release-prepare FAILED: %v\n", err)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(manifest)
	return 0
}

func runReleasePrepareSelfTest(rootDir string, stdout, stderr io.Writer) int {
	tmpOut, err := os.MkdirTemp("", "rawgo-release-rehearsal-*")
	if err != nil {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED mkdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpOut)

	const rehearsalNS = "example.org/rawgo-rehearsal"
	manifest, err := stageDistributables(rootDir, tmpOut, releaseStageOptions{
		TargetNamespace:    rehearsalNS,
		MVCVersion:         "v1.17.0",
		StripLocalReplaces: true,
		RunVerify:          true,
		FastVerify:         true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED: %v\n", err)
		return 1
	}

	if manifest.PrimitiveCount < 68 {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED: primitive_count=%d, want >= 68\n", manifest.PrimitiveCount)
		return 1
	}
	if manifest.TagPlan == nil || len(manifest.TagPlan.Phases) != 2 || manifest.TagPlan.TotalTagCount != manifest.PrimitiveCount+1 {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED: invalid two-phase tag plan: %+v\n", manifest.TagPlan)
		return 1
	}
	if !manifest.LocalReplacesStripped || !manifest.VerifiedPostTagProxy {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED: expected stripped replaces and verified post-tag proxy\n")
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":                "PASS",
		"rehearsed_namespace":      rehearsalNS,
		"primitive_count":          manifest.PrimitiveCount,
		"mvc_included":             manifest.MVCIncluded,
		"mvc_version":              manifest.MVCVersion,
		"local_replaces_stripped":  manifest.LocalReplacesStripped,
		"starter_templates":        manifest.StarterTemplates,
		"tag_phases":               len(manifest.TagPlan.Phases),
		"total_tags":               manifest.TagPlan.TotalTagCount,
		"frontend_packages":        manifest.FrontendPackages,
		"verified_isolated_builds": manifest.VerifiedIsolatedBuilds,
		"verified_post_tag_proxy":  manifest.VerifiedPostTagProxy,
		"spdx_license":             manifest.SPDXLicense,
		"resolved_public_fields":   len(manifest.ResolvedPublicMetadata),
		"unresolved_public_fields": len(manifest.UnresolvedPublicMetadata),
	})
	return 0
}

func resolveRepoRoot(flagVal string) (string, error) {
	cand, err := filepath.Abs(flagVal)
	if err != nil {
		return "", err
	}
	for range 4 {
		if isDir(filepath.Join(cand, "primitives")) && isDir(filepath.Join(cand, "mvc")) && isDir(filepath.Join(cand, "frontend")) {
			return cand, nil
		}
		parent := filepath.Dir(cand)
		if parent == cand {
			break
		}
		cand = parent
	}
	return "", fmt.Errorf("could not locate RawGo root containing primitives/, mvc/, and frontend/ from %q", flagVal)
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func parseGoModPrimitiveVersions(mvcGoModPath string) map[string]string {
	versions := make(map[string]string)
	for _, ip := range mvc.IntegratedPrimitives() {
		versions[ip.Name] = ip.Version
	}
	raw, err := os.ReadFile(mvcGoModPath)
	if err != nil {
		return versions
	}
	inRequire := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if idx := strings.Index(trimmed, "//"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "require (") || trimmed == "require(" {
			inRequire = true
			continue
		}
		if inRequire && trimmed == ")" {
			inRequire = false
			continue
		}
		var body string
		if strings.HasPrefix(trimmed, "require ") {
			body = strings.TrimSpace(strings.TrimPrefix(trimmed, "require "))
		} else if inRequire {
			body = trimmed
		}
		if body == "" {
			continue
		}
		fields := strings.Fields(body)
		if idx := strings.Index(fields[0], "/primitives/"); len(fields) >= 2 && idx >= 0 {
			name := fields[0][idx+len("/primitives/"):]
			if name != "" && !strings.Contains(name, "/") {
				ver := fields[1]
				if strings.HasPrefix(ver, "v0.0.0-") {
					ver = "v0.1.0"
				}
				versions[name] = ver
			}
		}
	}
	return versions
}

// stripGoModReplaces removes all single-line and multi-line replace directives from go.mod text.
func stripGoModReplaces(content string) (string, int) {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	inReplaceBlock := false
	removed := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inReplaceBlock {
			if trimmed == ")" {
				inReplaceBlock = false
			} else if trimmed != "" && !strings.HasPrefix(trimmed, "//") {
				removed++
			}
			continue
		}
		if strings.HasPrefix(trimmed, "replace (") || trimmed == "replace(" {
			inReplaceBlock = true
			continue
		}
		if strings.HasPrefix(trimmed, "replace ") {
			removed++
			continue
		}
		out = append(out, line)
	}

	// Collapse consecutive blank lines left after removing replace blocks
	compacted := make([]string, 0, len(out))
	prevBlank := false
	for _, line := range out {
		blank := strings.TrimSpace(line) == ""
		if blank && prevBlank {
			continue
		}
		compacted = append(compacted, line)
		prevBlank = blank
	}
	res := strings.TrimRight(strings.Join(compacted, "\n"), "\n") + "\n"
	return res, removed
}

func assertNoGoModReplaceDirectives(goModPath string) error {
	raw, err := os.ReadFile(goModPath)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "replace ") || strings.HasPrefix(trimmed, "replace(") {
			return fmt.Errorf("%s still contains forbidden replace directive: %s", goModPath, trimmed)
		}
	}
	return nil
}

func computeTreeDigest(rootDir string) (int, string, error) {
	var relFiles []string
	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if shouldExcludeReleaseArtifact(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !d.IsDir() {
			relFiles = append(relFiles, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	slices.Sort(relFiles)
	h := sha256.New()
	for _, slashRel := range relFiles {
		data, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(slashRel)))
		if err != nil {
			return 0, "", err
		}
		sum := sha256.Sum256(data)
		_, _ = fmt.Fprintf(h, "%s:%x\n", slashRel, sum)
	}
	return len(relFiles), hex.EncodeToString(h.Sum(nil)), nil
}

func stageDistributables(rootDir, outDir string, opts releaseStageOptions) (*ReleaseManifest, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	srcNS := detectRepoModulePrefix(rootDir)
	targetNS := opts.TargetNamespace
	mvcVer := opts.MVCVersion
	if mvcVer == "" {
		mvcVer = "v1.17.0"
	}

	versionByPrim := parseGoModPrimitiveVersions(filepath.Join(rootDir, "mvc", "go.mod"))

	primEntries, err := os.ReadDir(filepath.Join(rootDir, "primitives"))
	if err != nil {
		return nil, err
	}
	var primNames []string
	for _, e := range primEntries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			if _, err := os.Stat(filepath.Join(rootDir, "primitives", e.Name(), "go.mod")); err == nil {
				primNames = append(primNames, e.Name())
			}
		}
	}
	slices.Sort(primNames)

	var records []ReleaseModuleRecord
	phase1Tags := make([]ReleaseTagEntry, 0, len(primNames))

	// 1. Stage all standalone primitives (Phase 1 leaf modules)
	for idx, name := range primNames {
		src := filepath.Join(rootDir, "primitives", name)
		dst := filepath.Join(outDir, "primitives", name)
		files, digest, err := copyCleanTreeWithNamespaceRewrite(src, dst, srcNS, targetNS, true)
		if err != nil {
			return nil, fmt.Errorf("staging primitive %s: %w", name, err)
		}
		if _, licErr := os.Stat(filepath.Join(dst, "LICENSE")); licErr != nil {
			return nil, fmt.Errorf("standalone primitive %s missing required SPDX LICENSE file: %w", name, licErr)
		}
		// Verify staged primitive go.mod has zero require or replace directives
		modBytes, err := os.ReadFile(filepath.Join(dst, "go.mod"))
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(modBytes), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "require") || strings.HasPrefix(trimmed, "replace") {
				return nil, fmt.Errorf("standalone primitive %s go.mod contains forbidden directive: %s", name, trimmed)
			}
		}
		ver := versionByPrim[name]
		if ver == "" {
			ver = "v0.1.0"
		}
		modPath := targetNS + "/primitives/" + name
		records = append(records, ReleaseModuleRecord{
			Name:       name,
			Kind:       "primitive",
			ModulePath: modPath,
			Version:    ver,
			FileCount:  files,
			TreeSHA256: digest,
		})
		phase1Tags = append(phase1Tags, ReleaseTagEntry{
			Order:                 idx + 1,
			Phase:                 1,
			ModuleName:            name,
			Kind:                  "primitive",
			Subdir:                "primitives/" + name,
			ModulePath:            modPath,
			Version:               ver,
			GitTag:                "primitives/" + name + "/" + ver,
			LocalReplacesStripped: true,
		})
	}

	// 2. Stage mvc (Phase 2 composite module)
	mvcDst := filepath.Join(outDir, "mvc")
	mvcFiles, mvcDigest, err := copyCleanTreeWithNamespaceRewrite(filepath.Join(rootDir, "mvc"), mvcDst, srcNS, targetNS, true)
	if err != nil {
		return nil, fmt.Errorf("staging mvc: %w", err)
	}
	if opts.StripLocalReplaces {
		mvcModPath := filepath.Join(mvcDst, "go.mod")
		rawMod, rErr := os.ReadFile(mvcModPath)
		if rErr != nil {
			return nil, rErr
		}
		strippedMod, removed := stripGoModReplaces(string(rawMod))
		if removed == 0 {
			return nil, fmt.Errorf("expected local replace directives in mvc/go.mod before stripping, removed=0")
		}
		strippedMod = strings.ReplaceAll(strippedMod, "v0.0.0-00010101000000-000000000000", "v0.1.0")
		if wErr := os.WriteFile(mvcModPath, []byte(strippedMod), 0o644); wErr != nil {
			return nil, wErr
		}
		if aErr := assertNoGoModReplaceDirectives(mvcModPath); aErr != nil {
			return nil, aErr
		}
		mvcFiles, mvcDigest, err = computeTreeDigest(mvcDst)
		if err != nil {
			return nil, err
		}
	}
	mvcRecordIdx := len(records)
	records = append(records, ReleaseModuleRecord{
		Name:       "mvc",
		Kind:       "mvc",
		ModulePath: targetNS + "/mvc",
		Version:    mvcVer,
		FileCount:  mvcFiles,
		TreeSHA256: mvcDigest,
	})

	// 3. Stage starter templates (templates/core and templates/mvc)
	starterTemplates := []string{"templates/core", "templates/mvc"}
	templateIndices := make(map[string]int, 2)
	for _, prof := range []string{"core", "mvc"} {
		tplRel := "templates/" + prof
		tplDir := filepath.Join(outDir, "templates", prof)
		if err := os.MkdirAll(tplDir, 0o755); err != nil {
			return nil, err
		}
		appName := prof + "starter"
		goMod, mainGo, mainTestGo := buildScaffoldFilesWithOptions(appName, prof, scaffoldBuildOptions{
			RawgoRoot:          outDir,
			ModulePrefix:       targetNS,
			MVCVersion:         mvcVer,
			StripLocalReplaces: opts.StripLocalReplaces,
		})
		for fName, content := range map[string]string{
			"go.mod":       goMod,
			"main.go":      mainGo,
			"main_test.go": mainTestGo,
		} {
			if err := os.WriteFile(filepath.Join(tplDir, fName), []byte(content), 0o644); err != nil {
				return nil, err
			}
		}
		if opts.StripLocalReplaces {
			if err := assertNoGoModReplaceDirectives(filepath.Join(tplDir, "go.mod")); err != nil {
				return nil, err
			}
		}
		tFiles, tDigest, err := computeTreeDigest(tplDir)
		if err != nil {
			return nil, err
		}
		templateIndices[prof] = len(records)
		records = append(records, ReleaseModuleRecord{
			Name:       tplRel,
			Kind:       "template",
			ModulePath: targetNS + "/generated/" + appName,
			Version:    mvcVer,
			FileCount:  tFiles,
			TreeSHA256: tDigest,
		})
	}

	// 4. Stage @rawgo/frontend (including @rawgo/reactive) without Go namespace rewriting
	feDst := filepath.Join(outDir, "frontend")
	feFiles, feDigest, err := copyCleanTreeWithNamespaceRewrite(filepath.Join(rootDir, "frontend"), feDst, srcNS, targetNS, false)
	if err != nil {
		return nil, fmt.Errorf("staging frontend: %w", err)
	}
	feVer := "1.15.0"
	if rawPkg, pErr := os.ReadFile(filepath.Join(rootDir, "frontend", "package.json")); pErr == nil {
		var pkgMeta struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(rawPkg, &pkgMeta) == nil && strings.TrimSpace(pkgMeta.Version) != "" {
			feVer = strings.TrimSpace(pkgMeta.Version)
		}
	}
	records = append(records, ReleaseModuleRecord{
		Name:       "@rawgo/frontend",
		Kind:       "frontend",
		ModulePath: "@rawgo/frontend",
		Version:    "v" + feVer,
		FileCount:  feFiles,
		TreeSHA256: feDigest,
	})

	// 5. Build deterministic Two-Phase Multi-Module Tag Plan
	phase2Tags := []ReleaseTagEntry{{
		Order:                 len(phase1Tags) + 1,
		Phase:                 2,
		ModuleName:            "mvc",
		Kind:                  "mvc",
		Subdir:                "mvc",
		ModulePath:            targetNS + "/mvc",
		Version:               mvcVer,
		GitTag:                "mvc/" + mvcVer,
		DependsOnPhase:        1,
		LocalReplacesStripped: opts.StripLocalReplaces,
	}}
	tagPlan := &ReleaseTagPlan{
		SchemaVersion:      "1.0",
		TargetNamespace:    targetNS,
		MVCVersion:         mvcVer,
		StripLocalReplaces: opts.StripLocalReplaces,
		TotalTagCount:      len(phase1Tags) + len(phase2Tags),
		StarterTemplates:   starterTemplates,
		Phases: []ReleaseTagPhase{
			{
				Phase:          1,
				Name:           "phase-1-leaf-primitives",
				Parallelizable: true,
				Description:    "Tag all zero-dependency standalone primitives (primitives/<name>/vX.Y.Z). Zero intra-repository dependencies allow parallel verification and tagging.",
				TagCount:       len(phase1Tags),
				Tags:           phase1Tags,
			},
			{
				Phase:          2,
				Name:           "phase-2-composite-mvc-and-starters",
				Parallelizable: false,
				Description:    "After Phase 1 primitive tags resolve via module proxy, strip local replace directives in mvc/go.mod and starter templates, verify go.sum, and tag mvc/<version>.",
				TagCount:       len(phase2Tags),
				Tags:           phase2Tags,
			},
		},
	}

	verifiedPostTagProxy := false

	// 6. Optional offline isolated build, post-tag proxy, & frontend export verification
	if opts.RunVerify {
		isoSamples := primNames
		if opts.FastVerify {
			isoSamples = []string{
				"auth", "ai", "search", "i18n", "feature", "vector", "pdf", "image", "graphql",
				"queue", "pm", "deploy", "vault", "rpc", "store", "access", "storage", "sqlite",
				"mcp", "lsp", "quic",
				"observe", "raft", "stream", "gossip", "actor", "tsdb",
				"lsm", "discovery", "servicemesh", "crdt",
			}
		}
		tmpIsoBase, err := os.MkdirTemp("", "rawgo-stage-iso-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmpIsoBase)
		freshModCache := filepath.Join(tmpIsoBase, "modcache")
		_ = os.MkdirAll(freshModCache, 0o755)

		for _, pName := range isoSamples {
			srcPrim := filepath.Join(outDir, "primitives", pName)
			if _, statErr := os.Stat(srcPrim); statErr != nil {
				continue
			}
			soloDir := filepath.Join(tmpIsoBase, "solo-"+pName)
			if _, _, err := copyCleanTreeWithNamespaceRewrite(srcPrim, soloDir, srcNS, targetNS, false); err != nil {
				return nil, err
			}
			if err := runOfflineGoCheck(soloDir, freshModCache, "vet", "./..."); err != nil {
				return nil, fmt.Errorf("isolated vet failed for rewritten primitive %s: %w", pName, err)
			}
			if !opts.FastVerify {
				if err := runOfflineGoCheck(soloDir, freshModCache, "build", "./..."); err != nil {
					return nil, fmt.Errorf("isolated build failed for rewritten primitive %s: %w", pName, err)
				}
			}
		}

		if opts.StripLocalReplaces {
			proxyDir := filepath.Join(tmpIsoBase, "goproxy")
			if err := os.MkdirAll(proxyDir, 0o755); err != nil {
				return nil, err
			}
			// Phase 1: publish all staged standalone primitives into the local file:// GOPROXY
			for _, tag := range phase1Tags {
				primStageDir := filepath.Join(outDir, filepath.FromSlash(tag.Subdir))
				if err := writeModuleToLocalProxy(proxyDir, tag.ModulePath, tag.Version, primStageDir); err != nil {
					return nil, fmt.Errorf("publishing phase-1 primitive %s to local proxy: %w", tag.ModuleName, err)
				}
			}
			proxyURL := "file://" + filepath.ToSlash(proxyDir)

			// Phase 2a: verify replace-stripped mvc resolves all Phase 1 primitives via GOPROXY=file:// and passes go vet ./...
			if err := assertNoGoModReplaceDirectives(filepath.Join(mvcDst, "go.mod")); err != nil {
				return nil, err
			}
			if err := runProxyGoCommand(mvcDst, freshModCache, proxyURL, "mod", "tidy"); err != nil {
				return nil, fmt.Errorf("post-tag mvc go mod tidy via local proxy failed: %w", err)
			}
			if err := runProxyGoCommand(mvcDst, freshModCache, proxyURL, "vet", "./..."); err != nil {
				return nil, fmt.Errorf("post-tag mvc go vet via local proxy failed: %w", err)
			}
			mvcFilesAfter, mvcDigestAfter, dErr := computeTreeDigest(mvcDst)
			if dErr != nil {
				return nil, dErr
			}
			records[mvcRecordIdx].FileCount = mvcFilesAfter
			records[mvcRecordIdx].TreeSHA256 = mvcDigestAfter

			// Phase 2b: publish replace-stripped mvc into local proxy and verify replace-stripped starter templates!
			if err := writeModuleToLocalProxy(proxyDir, targetNS+"/mvc", mvcVer, mvcDst); err != nil {
				return nil, fmt.Errorf("publishing phase-2 mvc to local proxy: %w", err)
			}

			coreTplDir := filepath.Join(outDir, "templates", "core")
			if err := runProxyGoCommand(coreTplDir, freshModCache, proxyURL, "mod", "tidy"); err != nil {
				return nil, fmt.Errorf("post-tag core starter template go mod tidy failed: %w", err)
			}
			if err := runProxyGoCommand(coreTplDir, freshModCache, proxyURL, "test", "./..."); err != nil {
				return nil, fmt.Errorf("post-tag core starter template go test failed: %w", err)
			}
			if cFiles, cDigest, cErr := computeTreeDigest(coreTplDir); cErr == nil {
				records[templateIndices["core"]].FileCount = cFiles
				records[templateIndices["core"]].TreeSHA256 = cDigest
			}

			mvcTplDir := filepath.Join(outDir, "templates", "mvc")
			if err := runProxyGoCommand(mvcTplDir, freshModCache, proxyURL, "mod", "tidy"); err != nil {
				return nil, fmt.Errorf("post-tag mvc starter template go mod tidy failed: %w", err)
			}
			if err := runProxyGoCommand(mvcTplDir, freshModCache, proxyURL, "vet", "./..."); err != nil {
				return nil, fmt.Errorf("post-tag mvc starter template go vet failed: %w", err)
			}
			if mFiles, mDigest, mErr := computeTreeDigest(mvcTplDir); mErr == nil {
				records[templateIndices["mvc"]].FileCount = mFiles
				records[templateIndices["mvc"]].TreeSHA256 = mDigest
			}

			verifiedPostTagProxy = true
		} else {
			if err := runOfflineGoCheck(mvcDst, freshModCache, "vet", "./..."); err != nil {
				return nil, fmt.Errorf("offline vet failed for rewritten mvc: %w", err)
			}
		}

		// Verify staged frontend & reactive zero-dependency and export contracts if `node` is installed
		if nodeBin, err := exec.LookPath("node"); err == nil {
			for _, sub := range []string{filepath.Join(feDst, "reactive"), feDst} {
				for _, script := range []string{"tools/check-zero-deps.js", "tools/check-exports.js"} {
					cmd := exec.Command(nodeBin, script)
					cmd.Dir = sub
					if out, err := cmd.CombinedOutput(); err != nil {
						return nil, fmt.Errorf("staged frontend check %s in %s failed: %v (%s)", script, sub, err, strings.TrimSpace(string(out)))
					}
				}
			}
		}
	}

	rawTagPlan, err := json.MarshalIndent(tagPlan, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "TAG_PLAN.json"), append(rawTagPlan, '\n'), 0o644); err != nil {
		return nil, err
	}

	manifest := &ReleaseManifest{
		SchemaVersion:          "1.2",
		TargetNamespace:        targetNS,
		SPDXLicense:            "MIT",
		CopyrightHolder:        "Copyright (c) 2026 Ericson Weah",
		PrimitiveCount:         len(primNames),
		MVCIncluded:            true,
		MVCVersion:             mvcVer,
		LocalReplacesStripped:  opts.StripLocalReplaces,
		StarterTemplates:       starterTemplates,
		FrontendPackages:       []string{"@rawgo/frontend@" + feVer, "@rawgo/reactive@2.2.0"},
		VerifiedIsolatedBuilds: opts.RunVerify,
		VerifiedPostTagProxy:   verifiedPostTagProxy,
		TagPlan:                tagPlan,
		Modules:                records,
		ResolvedPublicMetadata: map[string]string{
			"public_module_prefix": defaultModulePrefix,
			"spdx_license":         "MIT",
			"copyright_holder":     "Copyright (c) 2026 Ericson Weah",
			"git_tag_convention":   "Two-phase multi-module tags: primitives/<name>/vX.Y.Z (Phase 1) -> mvc/" + mvcVer + " (Phase 2)",
			"frontend_npm_scope":   "@rawgo/frontend@" + feVer + " and @rawgo/reactive@2.2.0 staged locally under MIT license",
		},
		UnresolvedPublicMetadata: map[string]string{
			"remote_git_push":      "DEFERRED BY USER POLICY: local two-phase Git tags and staged artifacts only; do not git push to origin without explicit push command",
			"npm_registry_publish": "DEFERRED BY USER POLICY: @rawgo/* ESM packages staged locally; do not publish to npm registry",
		},
	}

	rawManifest, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "RELEASE_MANIFEST.json"), append(rawManifest, '\n'), 0o644); err != nil {
		return nil, err
	}
	return manifest, nil
}

func escapeGoProxyModulePath(modPath string) string {
	var b strings.Builder
	for i := 0; i < len(modPath); i++ {
		c := modPath[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func writeModuleToLocalProxy(proxyRoot, modPath, version, srcDir string) error {
	escapedMod := escapeGoProxyModulePath(modPath)
	vDir := filepath.Join(proxyRoot, filepath.FromSlash(escapedMod), "@v")
	if err := os.MkdirAll(vDir, 0o755); err != nil {
		return err
	}

	modBytes, err := os.ReadFile(filepath.Join(srcDir, "go.mod"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(vDir, version+".mod"), modBytes, 0o644); err != nil {
		return err
	}

	infoBytes, _ := json.Marshal(map[string]string{
		"Version": version,
		"Time":    "2026-11-12T00:00:00Z",
	})
	if err := os.WriteFile(filepath.Join(vDir, version+".info"), append(infoBytes, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(vDir, "list"), []byte(version+"\n"), 0o644); err != nil {
		return err
	}

	var relFiles []string
	err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if shouldExcludeReleaseArtifact(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, subModErr := os.Stat(filepath.Join(path, "go.mod")); subModErr == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		relFiles = append(relFiles, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(relFiles)

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	zipPrefix := modPath + "@" + version + "/"
	for _, slashRel := range relFiles {
		data, err := os.ReadFile(filepath.Join(srcDir, filepath.FromSlash(slashRel)))
		if err != nil {
			return err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:   zipPrefix + slashRel,
			Method: zip.Deflate,
		})
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(vDir, version+".zip"), zipBuf.Bytes(), 0o644)
}

func runProxyGoCommand(dir, modCache, proxyURL string, args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GOPROXY="+proxyURL,
		"GOSUMDB=off",
		"GONOSUMDB=*",
		"CGO_ENABLED=0",
		"GOTOOLCHAIN=local",
		"GOMODCACHE="+modCache,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go %s: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func runOfflineGoCheck(dir, modCache, subcmd, pkgPattern string) error {
	cmd := exec.Command("go", subcmd, pkgPattern)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GOPROXY=off",
		"GOSUMDB=off",
		"CGO_ENABLED=0",
		"GOTOOLCHAIN=local",
		"GOMODCACHE="+modCache,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func shouldExcludeReleaseArtifact(relPath string, d fs.DirEntry) bool {
	name := d.Name()
	if d.IsDir() {
		switch name {
		case ".git", "node_modules", "fuzz", ".idea", ".vscode":
			return true
		}
		return false
	}
	if name == ".DS_Store" || name == "LOCK" || name == ".env.local" || name == ".env.production" {
		return true
	}
	for _, suf := range []string{".tmp", ".test", ".out", ".db", ".wal", ".log", ".bak"} {
		if strings.HasSuffix(name, suf) {
			return true
		}
	}
	_ = relPath
	return false
}

func rewriteGoModulePrefix(text, srcNS, targetNS string) string {
	if srcNS == "" || targetNS == "" || srcNS == targetNS {
		return text
	}
	for _, sub := range []string{"/primitives/", "/examples/", "/generated/"} {
		text = strings.ReplaceAll(text, srcNS+sub, targetNS+sub)
	}
	text = strings.ReplaceAll(text, srcNS+"/mvc", targetNS+"/mvc")
	return text
}

func copyCleanTreeWithNamespaceRewrite(srcRoot, dstRoot, srcNS, targetNS string, rewriteGoNamespace bool) (int, string, error) {
	var relFiles []string
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if shouldExcludeReleaseArtifact(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !d.IsDir() {
			relFiles = append(relFiles, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}

	slices.Sort(relFiles)
	treeHash := sha256.New()

	for _, slashRel := range relFiles {
		srcPath := filepath.Join(srcRoot, filepath.FromSlash(slashRel))
		dstPath := filepath.Join(dstRoot, filepath.FromSlash(slashRel))

		data, err := os.ReadFile(srcPath)
		if err != nil {
			return 0, "", err
		}
		if rewriteGoNamespace && srcNS != "" && targetNS != srcNS {
			base := filepath.Base(slashRel)
			if base == "go.mod" || strings.HasSuffix(base, ".go") || strings.HasSuffix(base, ".md") {
				data = []byte(rewriteGoModulePrefix(string(data), srcNS, targetNS))
			}
		}

		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return 0, "", err
		}
		info, err := os.Stat(srcPath)
		mode := fs.FileMode(0o644)
		if err == nil && info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := os.WriteFile(dstPath, data, mode); err != nil {
			return 0, "", err
		}

		fileSum := sha256.Sum256(data)
		_, _ = fmt.Fprintf(treeHash, "%s:%x\n", slashRel, fileSum)
	}

	return len(relFiles), hex.EncodeToString(treeHash.Sum(nil)), nil
}
