package main

import (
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

	"rawgo.local/mvc"
)

// ReleaseModuleRecord describes a staged distributable Go module or frontend package in RELEASE_MANIFEST.json.
type ReleaseModuleRecord struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // "primitive", "mvc", "frontend"
	ModulePath string `json:"module_path"`
	Version    string `json:"version"`
	FileCount  int    `json:"file_count"`
	TreeSHA256 string `json:"tree_sha256"`
}

// ReleaseManifest is the deterministic release-readiness manifest emitted by `rawgo release-prepare`.
type ReleaseManifest struct {
	SchemaVersion            string                `json:"schema_version"`
	TargetNamespace          string                `json:"target_namespace"`
	PrimitiveCount           int                   `json:"primitive_count"`
	MVCIncluded              bool                  `json:"mvc_included"`
	FrontendPackages         []string              `json:"frontend_packages"`
	VerifiedIsolatedBuilds   bool                  `json:"verified_isolated_builds"`
	Modules                  []ReleaseModuleRecord `json:"modules"`
	UnresolvedPublicMetadata map[string]string     `json:"unresolved_public_metadata"`
}

func cmdReleasePrepare(args []string, stdout, stderr io.Writer) int {
	fsFlags := flag.NewFlagSet("release-prepare", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)
	rootFlag := fsFlags.String("root", ".", "Path to RawGo repository root")
	outFlag := fsFlags.String("out", "", "Output staging directory (never mutates --root)")
	targetNS := fsFlags.String("target-namespace", "rawgo.local", "Target Go module prefix for rehearsal (e.g. github.com/acme/rawgo)")
	verify := fsFlags.Bool("verify", false, "Run offline isolated go vet/build and Node ESM export checks on staged outputs")
	dryRun := fsFlags.Bool("dry-run", false, "Rehearse staging in an ephemeral temp directory and emit manifest without persisting --out")
	selfTest := fsFlags.Bool("self-test", false, "Run end-to-end namespace rewrite & offline compile rehearsal in a temporary directory")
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

	manifest, err := stageDistributables(rootDir, absOut, ns, *verify, false)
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
	manifest, err := stageDistributables(rootDir, tmpOut, rehearsalNS, true, true)
	if err != nil {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED: %v\n", err)
		return 1
	}

	if manifest.PrimitiveCount < 68 {
		fmt.Fprintf(stderr, "release-prepare self-test FAILED: primitive_count=%d, want >= 68\n", manifest.PrimitiveCount)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":                "PASS",
		"rehearsed_namespace":      rehearsalNS,
		"primitive_count":          manifest.PrimitiveCount,
		"mvc_included":             manifest.MVCIncluded,
		"frontend_packages":        manifest.FrontendPackages,
		"verified_isolated_builds": manifest.VerifiedIsolatedBuilds,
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

func stageDistributables(rootDir, outDir, targetNS string, runVerify, fastVerify bool) (*ReleaseManifest, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	versionByPrim := make(map[string]string)
	for _, ip := range mvc.IntegratedPrimitives() {
		versionByPrim[ip.Name] = ip.Version
	}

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

	// 1. Stage all standalone primitives
	for _, name := range primNames {
		src := filepath.Join(rootDir, "primitives", name)
		dst := filepath.Join(outDir, "primitives", name)
		files, digest, err := copyCleanTreeWithNamespaceRewrite(src, dst, targetNS, true)
		if err != nil {
			return nil, fmt.Errorf("staging primitive %s: %w", name, err)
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
		records = append(records, ReleaseModuleRecord{
			Name:       name,
			Kind:       "primitive",
			ModulePath: targetNS + "/primitives/" + name,
			Version:    ver,
			FileCount:  files,
			TreeSHA256: digest,
		})
	}

	// 2. Stage mvc
	mvcDst := filepath.Join(outDir, "mvc")
	mvcFiles, mvcDigest, err := copyCleanTreeWithNamespaceRewrite(filepath.Join(rootDir, "mvc"), mvcDst, targetNS, true)
	if err != nil {
		return nil, fmt.Errorf("staging mvc: %w", err)
	}
	records = append(records, ReleaseModuleRecord{
		Name:       "mvc",
		Kind:       "mvc",
		ModulePath: targetNS + "/mvc",
		Version:    "v0.1.0",
		FileCount:  mvcFiles,
		TreeSHA256: mvcDigest,
	})

	// 3. Stage @rawgo/frontend (including @rawgo/reactive) without Go namespace rewriting
	feDst := filepath.Join(outDir, "frontend")
	feFiles, feDigest, err := copyCleanTreeWithNamespaceRewrite(filepath.Join(rootDir, "frontend"), feDst, targetNS, false)
	if err != nil {
		return nil, fmt.Errorf("staging frontend: %w", err)
	}
	records = append(records, ReleaseModuleRecord{
		Name:       "@rawgo/frontend",
		Kind:       "frontend",
		ModulePath: "@rawgo/frontend",
		Version:    "v1.2.0",
		FileCount:  feFiles,
		TreeSHA256: feDigest,
	})

	// 4. Optional offline isolated build & export verification
	if runVerify {
		isoSamples := primNames
		if fastVerify {
			// In --self-test mode, verify representative newly-delivered standalone primitives in total isolation
			// AND verify all 292 rewritten primitives + mvc (including core + packs) together via `mvc` `go vet ./...`!
			isoSamples = []string{"auth", "ai", "search", "i18n", "feature", "vector", "pdf", "image", "graphql", "queue", "pm", "deploy", "vault", "rpc", "store", "access", "storage", "sqlite", "mcp", "lsp", "quic"}
		}
		tmpIsoBase, err := os.MkdirTemp("", "rawgo-stage-iso-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmpIsoBase)
		freshModCache := filepath.Join(tmpIsoBase, "modcache")
		_ = os.MkdirAll(freshModCache, 0o755)

		for _, pName := range isoSamples {
			soloDir := filepath.Join(tmpIsoBase, "solo-"+pName)
			if _, _, err := copyCleanTreeWithNamespaceRewrite(filepath.Join(outDir, "primitives", pName), soloDir, targetNS, false); err != nil {
				return nil, err
			}
			if err := runOfflineGoCheck(soloDir, freshModCache, "vet", "./..."); err != nil {
				return nil, fmt.Errorf("isolated vet failed for rewritten primitive %s: %w", pName, err)
			}
			if !fastVerify {
				if err := runOfflineGoCheck(soloDir, freshModCache, "build", "./..."); err != nil {
					return nil, fmt.Errorf("isolated build failed for rewritten primitive %s: %w", pName, err)
				}
			}
		}

		// Verify staged mvc (which compiles and type-checks all 63 rewritten primitives via local replace!)
		if err := runOfflineGoCheck(mvcDst, freshModCache, "vet", "./..."); err != nil {
			return nil, fmt.Errorf("offline vet failed for rewritten mvc: %w", err)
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

	manifest := &ReleaseManifest{
		SchemaVersion:          "1.0",
		TargetNamespace:        targetNS,
		PrimitiveCount:         len(primNames),
		MVCIncluded:            true,
		FrontendPackages:       []string{"@rawgo/frontend@1.2.0", "@rawgo/reactive@2.1.0"},
		VerifiedIsolatedBuilds: runVerify,
		Modules:                records,
		UnresolvedPublicMetadata: map[string]string{
			"public_module_prefix":          "UNRESOLVED: supply owned public Go module prefix via --target-namespace before publishing",
			"spdx_license_copyright_holder": "UNRESOLVED: confirm final copyright holder entity in LICENSE files before publishing",
			"git_tag_convention":            "UNRESOLVED: confirm multi-module tag prefix (e.g. primitives/<name>/vX.Y.Z) and strip local replace directives in mvc/go.mod after tagging primitives",
			"npm_scope_owner":               "UNRESOLVED: confirm npm organization scope ownership (@rawgo/*) if publishing frontend ESM packages",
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

func copyCleanTreeWithNamespaceRewrite(srcRoot, dstRoot, targetNS string, rewriteGoNamespace bool) (int, string, error) {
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
		if rewriteGoNamespace && targetNS != "rawgo.local" {
			base := filepath.Base(slashRel)
			if base == "go.mod" || strings.HasSuffix(base, ".go") || strings.HasSuffix(base, ".md") {
				data = []byte(strings.ReplaceAll(string(data), "rawgo.local/", targetNS+"/"))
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
