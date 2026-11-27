package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/stream"
)

type verifyDepsSummary struct {
	PrimitivesVerified int      `json:"primitives_verified"`
	ExamplesVerified   int      `json:"examples_verified"`
	MVCVerified        bool     `json:"mvc_verified"`
	GoFilesASTScanned  int      `json:"go_files_ast_scanned"`
	JSFilesScanned     int      `json:"js_files_scanned"`
	FrontendPackages   []string `json:"frontend_packages"`
	Workers            int      `json:"workers"`
	DurationMS         int64    `json:"duration_ms"`
}

type moduleAuditJob struct {
	label                     string
	modDir                    string
	allowFirstPartyPrimitives bool
}

var esmImportFromRe = regexp.MustCompile(`(?m)^\s*(?:import|export)\s+(?:[^'"]*?\s+from\s+)?['"]([^'"]+)['"]`)

func runVerifyDepsAudit(absRoot string, workers int, checkFrontend bool) (verifyDepsSummary, error) {
	start := time.Now()
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 4 {
			workers = 4
		}
		if workers < 1 {
			workers = 1
		}
	}

	var summary verifyDepsSummary
	summary.Workers = workers

	primDir := filepath.Join(absRoot, "primitives")
	entries, err := os.ReadDir(primDir)
	if err != nil {
		return summary, fmt.Errorf("cannot read primitives directory %q: %w", primDir, err)
	}

	var jobs []moduleAuditJob
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		modPath := filepath.Join(primDir, entry.Name())
		goModFile := filepath.Join(modPath, "go.mod")
		raw, err := os.ReadFile(goModFile)
		if err != nil {
			return summary, fmt.Errorf("missing go.mod in %s", modPath)
		}
		if hasGoModDirectives(string(raw)) {
			return summary, fmt.Errorf("primitive %s go.mod contains forbidden require/replace directives", entry.Name())
		}
		jobs = append(jobs, moduleAuditJob{
			label:                     "primitive " + entry.Name(),
			modDir:                    modPath,
			allowFirstPartyPrimitives: false,
		})
		summary.PrimitivesVerified++
	}

	mvcPath := filepath.Join(absRoot, "mvc")
	if _, err := os.Stat(filepath.Join(mvcPath, "go.mod")); err == nil {
		jobs = append(jobs, moduleAuditJob{
			label:                     "mvc",
			modDir:                    mvcPath,
			allowFirstPartyPrimitives: true,
		})
		summary.MVCVerified = true
	}

	examplesDir := filepath.Join(absRoot, "examples")
	if exEntries, err := os.ReadDir(examplesDir); err == nil {
		for _, ex := range exEntries {
			if !ex.IsDir() {
				continue
			}
			exPath := filepath.Join(examplesDir, ex.Name())
			if _, err := os.Stat(filepath.Join(exPath, "go.mod")); err == nil {
				jobs = append(jobs, moduleAuditJob{
					label:                     "examples/" + ex.Name(),
					modDir:                    exPath,
					allowFirstPartyPrimitives: true,
				})
				summary.ExamplesVerified++
			}
		}
	}

	// Parallelize go list + cross-tag AST verification with a bounded worker pool.
	jobCh := make(chan moduleAuditJob, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var (
		wg         sync.WaitGroup
		errMu      sync.Mutex
		firstErr   error
		astScanned int64
		astMu      sync.Mutex
	)
	setFirstErr := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				errMu.Lock()
				failed := firstErr != nil
				errMu.Unlock()
				if failed {
					return
				}
				nFiles, astErr := auditModuleASTAllBuildTags(job.modDir, job.allowFirstPartyPrimitives)
				if astErr != nil {
					setFirstErr(fmt.Errorf("in %s: %w", job.label, astErr))
					return
				}
				if depErr := auditModuleDeps(job.modDir, job.allowFirstPartyPrimitives); depErr != nil {
					setFirstErr(fmt.Errorf("in %s: %w", job.label, depErr))
					return
				}
				astMu.Lock()
				astScanned += int64(nFiles)
				astMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return summary, firstErr
	}
	summary.GoFilesASTScanned = int(astScanned)

	if checkFrontend {
		pkgs, jsScanned, feErr := auditFrontendZeroThirdParty(absRoot)
		if feErr != nil {
			return summary, feErr
		}
		summary.FrontendPackages = pkgs
		summary.JSFilesScanned = jsScanned
	}

	summary.DurationMS = time.Since(start).Milliseconds()
	return summary, nil
}

func hasGoModDirectives(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if idx := strings.Index(trimmed, "//"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		fields := strings.Fields(trimmed)
		if len(fields) > 0 && (strings.TrimSuffix(fields[0], "(") == "require" || strings.TrimSuffix(fields[0], "(") == "replace") {
			return true
		}
	}
	return false
}

// auditModuleASTAllBuildTags parses every .go source file in modDir regardless of GOOS/GOARCH build tags
// to prohibit import "C", external domain imports, external //go:generate tools, and sibling primitive imports.
func auditModuleASTAllBuildTags(modDir string, allowFirstPartyPrimitives bool) (int, error) {
	declaredMod := readGoModModulePath(filepath.Join(modDir, "go.mod"))
	repoPrefix := detectRepoModulePrefix(modDir)
	fset := token.NewFileSet()
	scanned := 0

	err := filepath.WalkDir(modDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != modDir {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				// Never silently omit a separately resolved dependency graph.
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return fmt.Errorf("nested module requires explicit separate audit: %s", path)
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		scanned++
		af, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		for _, cg := range af.Comments {
			for _, c := range cg.List {
				if strings.HasPrefix(c.Text, "//go:generate") {
					genCmd := strings.TrimSpace(strings.TrimPrefix(c.Text, "//go:generate"))
					if !isLocalGoGenerator(genCmd) {
						return fmt.Errorf("forbidden external //go:generate in %s: %s", path, c.Text)
					}
				}
			}
		}
		for _, imp := range af.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if impPath == "C" {
				return fmt.Errorf("forbidden CGo import \"C\" in %s", path)
			}
			if strings.HasPrefix(impPath, "golang.org/x/") {
				return fmt.Errorf("forbidden golang.org/x import %q in %s", impPath, path)
			}
			if impPath == repoPrefix || strings.HasPrefix(impPath, repoPrefix+"/") {
				if !allowFirstPartyPrimitives && declaredMod != "" {
					if impPath != declaredMod && !strings.HasPrefix(impPath, declaredMod+"/") {
						return fmt.Errorf("inter-primitive import prohibited in %s: %s imported %s", path, declaredMod, impPath)
					}
				}
			} else {
				// FindOnly checks membership in the actual toolchain source without
				// excluding standard packages for another GOOS. A dot-free prefix
				// alone does not establish standard-library provenance.
				pkg, err := build.Default.Import(impPath, "", build.FindOnly)
				if err != nil || !pkg.Goroot {
					return fmt.Errorf("non-stdlib import %q in %s", impPath, path)
				}
			}
		}
		return nil
	})
	return scanned, err
}

// Only source-local Go generators are accepted automatically. Other forms need
// explicit review rather than an assumed exemption for commands starting "go".
func isLocalGoGenerator(command string) bool {
	fields := strings.Fields(command)
	if len(fields) < 3 || fields[0] != "go" || fields[1] != "run" {
		return false
	}
	target := fields[2]
	if !strings.HasPrefix(target, "./") || strings.Contains(target, "@") || strings.ContainsAny(target, "\\\"'$") {
		return false
	}
	clean := filepath.Clean(target)
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func auditFrontendZeroThirdParty(absRoot string) ([]string, int, error) {
	var packages []string
	jsFiles := 0

	checkDirs := []string{
		filepath.Join(absRoot, "frontend"),
		filepath.Join(absRoot, "examples"),
	}
	for _, base := range checkDirs {
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			name := d.Name()
			if d.IsDir() {
				if name == "node_modules" {
					return fmt.Errorf("forbidden node_modules directory found at %s", path)
				}
				if name == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			switch name {
			case "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lockb":
				return fmt.Errorf("forbidden external JS package lockfile found at %s", path)
			case "package.json":
				rawPkg, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				var pkg struct {
					Name                 string            `json:"name"`
					Version              string            `json:"version"`
					Dependencies         map[string]string `json:"dependencies"`
					DevDependencies      map[string]string `json:"devDependencies"`
					PeerDependencies     map[string]string `json:"peerDependencies"`
					OptionalDependencies map[string]string `json:"optionalDependencies"`
					BundledDependencies  []string          `json:"bundledDependencies"`
					BundleDependencies   []string          `json:"bundleDependencies"`
				}
				if err := json.Unmarshal(rawPkg, &pkg); err != nil {
					return fmt.Errorf("invalid %s: %w", path, err)
				}
				total := len(pkg.Dependencies) + len(pkg.DevDependencies) + len(pkg.PeerDependencies) + len(pkg.OptionalDependencies) + len(pkg.BundledDependencies) + len(pkg.BundleDependencies)
				if total > 0 {
					return fmt.Errorf("%s declares %d external npm dependencies", path, total)
				}
				if pkg.Name != "" {
					packages = append(packages, fmt.Sprintf("%s@%s (0 npm deps)", pkg.Name, pkg.Version))
				}
			}
			if strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".mjs") {
				rawJS, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				jsFiles++
				cleanedJS := stripJSCommentsAndTemplateLiterals(string(rawJS))
				matches := esmImportFromRe.FindAllStringSubmatch(cleanedJS, -1)
				for _, m := range matches {
					spec := strings.TrimSpace(m[1])
					if !isAllowedRawGoJSSpecifier(spec, path) {
						return fmt.Errorf("forbidden external JS module specifier %q in %s", spec, path)
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, jsFiles, err
		}
	}
	sort.Strings(packages)
	return packages, jsFiles, nil
}

var nodeBuiltinSpecifiers = map[string]struct{}{
	"assert":          {},
	"assert/strict":   {},
	"buffer":          {},
	"child_process":   {},
	"crypto":          {},
	"events":          {},
	"fs":              {},
	"fs/promises":     {},
	"http":            {},
	"http2":           {},
	"https":           {},
	"net":             {},
	"os":              {},
	"path":            {},
	"process":         {},
	"querystring":     {},
	"stream":          {},
	"stream/promises": {},
	"stream/web":      {},
	"tls":             {},
	"url":             {},
	"util":            {},
	"vm":              {},
	"worker_threads":  {},
	"zlib":            {},
}

func isAllowedRawGoJSSpecifier(spec, filePath string) bool {
	if spec == "" {
		return true
	}
	if strings.HasPrefix(spec, "http://") || strings.HasPrefix(spec, "https://") {
		return false
	}
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") || strings.HasPrefix(spec, "/") {
		return true
	}
	if strings.HasPrefix(spec, "#") || strings.HasPrefix(spec, "node:") {
		return true
	}
	if strings.HasPrefix(spec, "@rawgo/") || strings.HasPrefix(spec, "@rawnode/reactive") {
		return true
	}
	if _, ok := nodeBuiltinSpecifiers[spec]; ok {
		slashed := filepath.ToSlash(filePath)
		if strings.Contains(slashed, "/ssr/") ||
			strings.Contains(slashed, "/server/") ||
			strings.Contains(slashed, "/tools/") ||
			strings.Contains(slashed, "/tests/") {
			return true
		}
	}
	return false
}

// stripJSCommentsAndTemplateLiterals blanks out // line comments, /* ... */ block comments,
// and `...` template literals while preserving newlines and normal string literals so top-level
// ES module import/export specifiers are audited without matching JSDoc examples or template fixtures.
func stripJSCommentsAndTemplateLiterals(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	n := len(src)
	for i := 0; i < n; {
		ch := src[i]
		// Line comment
		if ch == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// Block comment
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i < n {
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					i += 2
					break
				}
				if src[i] == '\n' {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
				i++
			}
			continue
		}
		// Single or double quoted string literal (preserve for import/export specifier matching)
		if ch == '\'' || ch == '"' {
			quote := ch
			b.WriteByte(ch)
			i++
			for i < n {
				c := src[i]
				b.WriteByte(c)
				i++
				if c == '\\' && i < n {
					b.WriteByte(src[i])
					i++
					continue
				}
				if c == quote || c == '\n' {
					break
				}
			}
			continue
		}
		// Template literal (`...`) — blank contents so multi-line fixture strings do not masquerade as top-level imports
		if ch == '`' {
			b.WriteByte(' ')
			i++
			for i < n {
				c := src[i]
				i++
				if c == '\\' && i < n {
					if src[i] == '\n' {
						b.WriteByte('\n')
					}
					i++
					continue
				}
				if c == '\n' {
					b.WriteByte('\n')
					continue
				}
				if c == '`' {
					b.WriteByte(' ')
					break
				}
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func verifyAllHandoffChecksums(absRoot string) (int, error) {
	checked := 0
	archiveDir := filepath.Join(absRoot, "docs", "archive", "handoff")

	// 1. Verify v0 HANDOFF_MANIFEST.json (supporting archived docs/archive/handoff and *-old.* paths)
	manifestPath := filepath.Join(absRoot, "HANDOFF_MANIFEST.json")
	if _, err := os.Stat(manifestPath); err != nil {
		manifestPath = filepath.Join(archiveDir, "HANDOFF_MANIFEST.json")
	}
	if raw, err := os.ReadFile(manifestPath); err == nil {
		var mf struct {
			Files []struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
			} `json:"files"`
		}
		if err := json.Unmarshal(raw, &mf); err != nil {
			return checked, fmt.Errorf("invalid HANDOFF_MANIFEST.json: %w", err)
		}
		for _, f := range mf.Files {
			ext := filepath.Ext(f.Path)
			base := strings.TrimSuffix(f.Path, ext)
			candidates := []string{
				filepath.Join(absRoot, f.Path),
				filepath.Join(absRoot, base+"-old"+ext),
				filepath.Join(archiveDir, f.Path),
				filepath.Join(archiveDir, base+"-old"+ext),
			}
			matched := false
			for _, cand := range candidates {
				if fBytes, err := os.ReadFile(cand); err == nil {
					sum := sha256.Sum256(fBytes)
					if hex.EncodeToString(sum[:]) == f.SHA256 {
						matched = true
						break
					}
				}
			}
			if !matched {
				return checked, fmt.Errorf("missing or modified handoff file %s (expected sha256 %s)", f.Path, f.SHA256)
			}
			checked++
		}
	}

	// 2. Verify Nov 5 SHA256SUMS.txt instruction & prompt files
	sumsPath := filepath.Join(absRoot, "SHA256SUMS.txt")
	if _, err := os.Stat(sumsPath); err != nil {
		sumsPath = filepath.Join(archiveDir, "SHA256SUMS.txt")
	}
	if f, err := os.Open(sumsPath); err == nil {
		defer func() { _ = f.Close() }()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			wantHash := fields[0]
			relPath := strings.TrimPrefix(fields[1], "*")
			candidates := []string{
				filepath.Join(absRoot, relPath),
				filepath.Join(archiveDir, relPath),
			}
			if relPath == "README.md" {
				candidates = append(candidates,
					filepath.Join(absRoot, "docs", "GO_STRENGTHS_HANDOFF_GUIDE.md"),
					filepath.Join(absRoot, "README-handoff.md"),
					filepath.Join(archiveDir, "README-handoff.md"),
				)
			}
			matched := false
			for _, cand := range candidates {
				if rawBytes, err := os.ReadFile(cand); err == nil {
					sum := sha256.Sum256(rawBytes)
					if hex.EncodeToString(sum[:]) == wantHash {
						matched = true
						break
					}
				}
			}
			if !matched {
				return checked, fmt.Errorf("SHA256SUMS.txt mismatch for %s (expected %s)", relPath, wantHash)
			}
			checked++
		}
		if err := sc.Err(); err != nil {
			return checked, err
		}
	}

	return checked, nil
}

func cmdRaftInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("raft-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Durable primitives/raft WAL directory to inspect")
	selfTest := fs.Bool("self-test", false, "Run 3-node durable WAL + TCPTransport + HMAC-SHA256 + idempotent session self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *selfTest {
		tmpDir, err := os.MkdirTemp("", "rawgo-raft-selftest-*")
		if err != nil {
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpDir)

		ids := []string{"n1", "n2", "n3"}
		nodes := make(map[string]*raft.Node, 3)
		trs := make(map[string]*raft.TCPTransport, 3)
		addrs := make(map[string]string, 3)
		secret := "rawgo-raft-cli-selftest-secret-key"

		cleanup := func() {
			for _, tr := range trs {
				_ = tr.Close()
			}
			for _, n := range nodes {
				_ = n.Close()
			}
		}

		for _, id := range ids {
			n, err := raft.OpenNode(raft.Config{
				NodeID:           id,
				Peers:            ids,
				DataDir:          filepath.Join(tmpDir, id),
				WALOptions:       raft.WALOptions{SyncPolicy: raft.SyncAlways},
				PreVote:          true,
				LeaseReadEnabled: true,
			})
			if err != nil {
				cleanup()
				fmt.Fprintf(stderr, "raft-inspect self-test FAILED OpenNode(%s): %v\n", id, err)
				return 1
			}
			nodes[id] = n
			tr, err := raft.NewTCPTransport(n, raft.TCPTransportConfig{
				NodeID:        id,
				ListenAddr:    "127.0.0.1:0",
				ClusterSecret: secret,
			})
			if err != nil {
				cleanup()
				fmt.Fprintf(stderr, "raft-inspect self-test FAILED NewTCPTransport(%s): %v\n", id, err)
				return 1
			}
			n.SetTransport(tr)
			trs[id] = tr
			addrs[id] = tr.Addr()
		}
		for _, tr := range trs {
			tr.SetPeers(addrs)
		}

		leader := nodes["n1"]
		if err := leader.Campaign(ctx); err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED Campaign: %v\n", err)
			return 1
		}
		res1, err := leader.Propose(ctx, raft.CommandOp{
			Op:          "kv_put",
			Key:         "cluster/epoch",
			Value:       []byte("v2"),
			ClientID:    "cli-1",
			SequenceNum: 1,
		})
		if err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED Propose: %v\n", err)
			return 1
		}
		resDup, err := leader.Propose(ctx, raft.CommandOp{
			Op:          "kv_put",
			Key:         "cluster/epoch",
			Value:       []byte("v2"),
			ClientID:    "cli-1",
			SequenceNum: 1,
		})
		if err != nil || !resDup.Deduplicated || resDup.Index != res1.Index {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED idempotent session dedup: %+v err=%v\n", resDup, err)
			return 1
		}
		snap, err := leader.TakeSnapshot(0)
		if err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED TakeSnapshot: %v\n", err)
			return 1
		}
		val, readIdx, ok, err := leader.LinearizableGet(ctx, "cluster/epoch")
		if err != nil || !ok || string(val) != "v2" {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED LinearizableGet: ok=%v val=%q err=%v\n", ok, string(val), err)
			return 1
		}

		// v0.3.0: spin up 4th node n4, run 2-phase Joint-Consensus AddLearner + PromoteLearner, and verify lease-free ReadIndex.
		n4, err := raft.OpenNode(raft.Config{
			NodeID:           "n4",
			Peers:            ids,
			NonVoter:         true,
			DataDir:          filepath.Join(tmpDir, "n4"),
			WALOptions:       raft.WALOptions{SyncPolicy: raft.SyncAlways},
			PreVote:          true,
			LeaseReadEnabled: true,
		})
		if err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED OpenNode(n4): %v\n", err)
			return 1
		}
		nodes["n4"] = n4
		tr4, err := raft.NewTCPTransport(n4, raft.TCPTransportConfig{
			NodeID:        "n4",
			ListenAddr:    "127.0.0.1:0",
			ClusterSecret: secret,
		})
		if err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED NewTCPTransport(n4): %v\n", err)
			return 1
		}
		n4.SetTransport(tr4)
		trs["n4"] = tr4
		addr4 := tr4.Addr()
		addrs["n4"] = addr4
		for _, tr := range trs {
			tr.SetPeers(addrs)
		}
		if _, err := leader.AddLearner(ctx, "n4", addr4); err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED AddLearner(n4): %v\n", err)
			return 1
		}
		if _, err := leader.PromoteLearner(ctx, "n4"); err != nil {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED PromoteLearner(n4): %v\n", err)
			return 1
		}
		votingMembers := leader.ClusterConfiguration().VotingMembers()
		if len(votingMembers) != 4 {
			cleanup()
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED expected 4 voting members, got %v\n", votingMembers)
			return 1
		}
		valRI, readIdxLeaseFree, okRI, err := leader.LinearizableGetReadIndex(ctx, "cluster/epoch")
		readRounds := leader.ReadIndexRounds()
		cleanup()
		if err != nil || !okRI || string(valRI) != "v2" || readRounds < 1 {
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED LinearizableGetReadIndex: ok=%v val=%q rounds=%d err=%v\n", okRI, string(valRI), readRounds, err)
			return 1
		}
		insp, err := raft.InspectWALDir(filepath.Join(tmpDir, "n1"))
		if err != nil {
			fmt.Fprintf(stderr, "raft-inspect self-test FAILED InspectWALDir: %v\n", err)
			return 1
		}
		return writeInspectResult(stdout, *asJSON, map[string]any{
			"self_test":             "PASS",
			"transport":             "tcp+hmac-sha256",
			"read_index":            readIdx,
			"read_index_lease_free": readIdxLeaseFree,
			"read_index_rounds":     readRounds,
			"voting_members":        votingMembers,
			"snapshot":              snap.Metadata,
			"wal_inspect":           insp,
		})
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "raft-inspect error: specify --dir <path> or --self-test")
		return 2
	}
	insp, err := raft.InspectWALDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "raft-inspect FAILED: %v\n", err)
		return 1
	}
	return writeInspectResult(stdout, *asJSON, insp)
}

func cmdStreamInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stream-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Durable primitives/stream directory to inspect")
	selfTest := fs.Bool("self-test", false, "Run durable stream WAL, crash tx rollback, key compaction & PollContext self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *selfTest {
		tmpDir, err := os.MkdirTemp("", "rawgo-stream-selftest-*")
		if err != nil {
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpDir)

		b1, err := stream.OpenBroker(stream.BrokerOptions{
			DataDir:           tmpDir,
			SyncPolicy:        stream.SyncAlways,
			DefaultPartitions: 2,
		})
		if err != nil {
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED OpenBroker: %v\n", err)
			return 1
		}
		p0 := 0
		for _, val := range []string{"v1", "v2"} {
			if _, err := b1.PublishContext(ctx, stream.PublishRequest{
				Topic:     "ledger.cdc",
				Partition: &p0,
				Key:       "acct-42",
				Value:     []byte(val),
			}); err != nil {
				_ = b1.Close()
				fmt.Fprintf(stderr, "stream-inspect self-test FAILED PublishContext: %v\n", err)
				return 1
			}
		}
		removed, err := b1.CompactPartition("ledger.cdc", 0)
		if err != nil || removed != 1 {
			_ = b1.Close()
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED CompactPartition: removed=%d err=%v\n", removed, err)
			return 1
		}
		// Leave an uncommitted transaction open before closing to verify crash rollback on reopen.
		_ = b1.BeginTransaction("tx-dangling", "prod-1", 1)
		_, _ = b1.PublishContext(ctx, stream.PublishRequest{
			Topic:         "ledger.cdc",
			Partition:     &p0,
			Key:           "acct-99",
			Value:         []byte("dangling"),
			ProducerID:    "prod-1",
			ProducerEpoch: 1,
			TransactionID: "tx-dangling",
		})
		_ = b1.Close()

		b2, err := stream.OpenBroker(stream.BrokerOptions{
			DataDir:           tmpDir,
			SyncPolicy:        stream.SyncAlways,
			DefaultPartitions: 2,
		})
		if err != nil {
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED reopen: %v\n", err)
			return 1
		}
		st, err := b2.JoinGroup("cg-audit", "ledger.cdc", "worker-1")
		if err != nil {
			_ = b2.Close()
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED JoinGroup: %v\n", err)
			return 1
		}
		recs, err := b2.PollContext(ctx, "cg-audit", "worker-1", 10, 50*time.Millisecond, stream.IsolationReadCommitted)
		stats := b2.Stats()
		_ = b2.Close()
		if err != nil || len(recs) != 1 || recs[0].Offset != 1 || string(recs[0].Value) != "v2" {
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED PollContext after compaction/recovery: recs=%+v err=%v\n", recs, err)
			return 1
		}
		insp, err := stream.InspectStreamDir(tmpDir)
		if err != nil {
			fmt.Fprintf(stderr, "stream-inspect self-test FAILED InspectStreamDir: %v\n", err)
			return 1
		}
		return writeInspectResult(stdout, *asJSON, map[string]any{
			"self_test": "PASS",
			"group":     st.GroupID,
			"stats":     stats,
			"inspect":   insp,
		})
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "stream-inspect error: specify --dir <path> or --self-test")
		return 2
	}
	insp, err := stream.InspectStreamDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "stream-inspect FAILED: %v\n", err)
		return 1
	}
	return writeInspectResult(stdout, *asJSON, insp)
}

func cmdObserveInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("observe-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run O(1) ring redaction, bounded cardinality metrics, P50/P95/P99 & drain probe self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "observe-inspect error: specify --self-test")
		return 2
	}

	var logBuf bytes.Buffer
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:         &logBuf,
		JSONFormat:     true,
		RingCapacity:   8,
		MaxRecordBytes: 512,
	})
	for i := 0; i < 20; i++ {
		logger.InfoContext(context.Background(), "request handled", "seq", i, "api_key", "super-secret-key")
	}
	if bytes.Contains(logBuf.Bytes(), []byte("super-secret-key")) {
		fmt.Fprintln(stderr, "observe-inspect self-test FAILED: sensitive key leaked in log output")
		return 1
	}
	lStats := logger.Stats()
	if lStats.RingEvictedTotal != 12 || lStats.RingDepth != 8 {
		fmt.Fprintf(stderr, "observe-inspect self-test FAILED ring stats: %+v\n", lStats)
		return 1
	}

	reg := observe.NewBoundedMetricsRegistry(observe.MetricsOptions{MaxSeries: 4})
	h := reg.Histogram("rpc_latency_seconds", 0.005, 0.01, 0.05, 0.1)
	for i := 1; i <= 100; i++ {
		h.Observe(float64(i) * 0.001)
	}
	for i := 0; i < 25; i++ {
		reg.Counter(fmt.Sprintf("dynamic_series_%d", i)).Inc()
	}
	hSnap := h.Snapshot()
	if reg.OverflowSeriesTotal() == 0 || hSnap.P95 <= hSnap.P50 || hSnap.P99 < hSnap.P95 {
		fmt.Fprintf(stderr, "observe-inspect self-test FAILED metrics/quantiles: overflow=%d snap=%+v\n", reg.OverflowSeriesTotal(), hSnap)
		return 1
	}

	hc := observe.NewHealthChecker(500 * time.Millisecond)
	hc.RegisterLiveness("proc", func(_ context.Context) error { return nil })
	hc.RegisterReadiness("upstream", func(_ context.Context) error { return nil })
	hc.SetDraining(true)

	liveRec := httptest.NewRecorder()
	hc.LivenessHandler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	readyRec := httptest.NewRecorder()
	hc.ReadinessHandler().ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if liveRec.Code != http.StatusOK || readyRec.Code != http.StatusServiceUnavailable {
		fmt.Fprintf(stderr, "observe-inspect self-test FAILED drain probes: live=%d ready=%d\n", liveRec.Code, readyRec.Code)
		return 1
	}

	return writeInspectResult(stdout, *asJSON, map[string]any{
		"self_test":             "PASS",
		"logger_stats":          lStats,
		"overflow_series_total": reg.OverflowSeriesTotal(),
		"histogram":             hSnap,
		"draining_livez_code":   liveRec.Code,
		"draining_readyz_code":  readyRec.Code,
	})
}

func writeInspectResult(stdout io.Writer, asJSON bool, payload any) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	fmt.Fprintf(stdout, "%+v\n", payload)
	return 0
}
