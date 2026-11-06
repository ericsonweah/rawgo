// Command rawgo provides developer tooling for the RawGo application ecosystem:
// environment doctor, zero-dependency & standalone-isolation auditing, primitive
// manifest inspection, and policy-compliant application scaffolding.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/primitives/bson"
	"rawgo.local/primitives/concurrency"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/console"
	"rawgo.local/primitives/dotenv"
	"rawgo.local/primitives/faker"
	"rawgo.local/primitives/hash"
	"rawgo.local/primitives/journal"
	"rawgo.local/primitives/jwt"
	"rawgo.local/primitives/pwa"
	"rawgo.local/primitives/rawmongo"
	"rawgo.local/primitives/reconcile"
	"rawgo.local/primitives/scheduler"
	"rawgo.local/primitives/security"
	rawtest "rawgo.local/primitives/test"
)

func main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

// Run executes the rawgo CLI with the given arguments and output streams.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "version":
		fmt.Fprintf(stdout, "rawgo v0.1.0 (%s %s/%s)\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
		return 0
	case "doctor":
		return cmdDoctor(stdout, stderr)
	case "primitives":
		return cmdPrimitives(stdout)
	case "routes":
		return cmdRoutes(stdout, stderr)
	case "env-check":
		return cmdEnvCheck(args[1:], stdout, stderr)
	case "config-check":
		return cmdConfigCheck(args[1:], stdout, stderr)
	case "bson-inspect":
		return cmdBSONInspect(args[1:], stdout, stderr)
	case "mongo-ping":
		return cmdMongoPing(args[1:], stdout, stderr)
	case "hash-manifest":
		return cmdHashManifest(args[1:], stdout, stderr)
	case "jwt-inspect":
		return cmdJWTInspect(args[1:], stdout, stderr)
	case "fake-dataset":
		return cmdFakeDataset(args[1:], stdout, stderr)
	case "journal-inspect":
		return cmdJournalInspect(args[1:], stdout, stderr)
	case "schedule-inspect":
		return cmdScheduleInspect(args[1:], stdout, stderr)
	case "reconcile-inspect":
		return cmdReconcileInspect(args[1:], stdout, stderr)
	case "pwa-inspect":
		return cmdPWAInspect(args[1:], stdout, stderr)
	case "test-inspect":
		return cmdTestInspect(args[1:], stdout, stderr)
	case "concurrency-inspect":
		return cmdConcurrencyInspect(args[1:], stdout, stderr)
	case "verify-deps":
		return cmdVerifyDeps(args[1:], stdout, stderr)
	case "audit":
		return cmdAudit(args[1:], stdout, stderr)
	case "scaffold":
		return cmdScaffold(args[1:], stdout, stderr)
	case "completion", "__complete":
		return buildRawGoCompletionMetaApp().Run(context.Background(), args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `RawGo Developer CLI (zero third-party dependencies)

Usage:
  rawgo <command> [flags]

Commands:
  version        Print RawGo CLI and Go runtime version
  doctor         Check Go toolchain and workspace environment
  primitives     List all standalone primitives integrated by MVC
  routes         Inspect built-in MVC system routes
  env-check      Validate .env layers, variable interpolation, permissions & .env.example (--dir <path>)
  config-check   Validate layered MVC configuration, schema & redacted snapshot (--dir <path> --env <profile>)
  bson-inspect   Validate and convert .bson streams <-> Canonical/Relaxed Extended JSON v2 (--in <file>)
  mongo-ping     Verify MongoDB wire handshake, SCRAM-SHA-256 auth & ping (--uri <uri> or --self-test)
  hash-manifest  Generate deterministic cryptographic file integrity manifest (--dir <path> --alg <alg>)
  jwt-inspect    Decode and inspect a compact JWT's JOSE header and claims (--token <jwt>)
  fake-dataset    Generate deterministic synthetic relational dataset (--seed <n> --locale <loc> --format json|jsonl|csv)
  journal-inspect Verify or repair a rawgo-journal directory (--dir <path> --action verify|repair-tail|truncate-after)
  schedule-inspect Validate cron expression & preview occurrences or inspect durable scheduler state (--expr <cron> --tz <iana> | --dir <path>)
  reconcile-inspect Inspect/recover a rawgo-reconcile effect ledger or run a self-test (--ledger <path> | --self-test)
  concurrency-inspect Run a rawgo-concurrency bounded executor, group, pipeline & budget self-test (--self-test)
  pwa-inspect     Audit a Web App Manifest JSON file or run a rawgo-pwa self-test (--manifest <path> | --self-test)
  verify-deps     Audit go.mod manifests and package dependency graphs (--root <dir>)
  audit          Run full enterprise security, dependency, redaction & handoff audit (--root <dir>)
  scaffold       Generate a runnable, policy-compliant RawGo starter app (--dir <path> --name <app>)
  completion     Generate shell completion script (bash, zsh, fish) via rawgo-console`)
}

func buildRawGoCompletionMetaApp() *console.App {
	root := console.NewCommand("rawgo", "RawGo Developer CLI")
	root.Version = "0.1.0"
	noop := func(c *console.CommandContext) error { return nil }
	for _, spec := range []struct {
		name string
		desc string
	}{
		{"version", "Print RawGo CLI and Go runtime version"},
		{"doctor", "Check Go toolchain and workspace environment"},
		{"primitives", "List all standalone primitives integrated by MVC"},
		{"routes", "Inspect built-in MVC system routes"},
		{"env-check", "Validate .env layers, variable interpolation, permissions & .env.example"},
		{"config-check", "Validate layered MVC configuration, schema & redacted snapshot"},
		{"bson-inspect", "Validate and convert .bson streams <-> Canonical/Relaxed Extended JSON v2"},
		{"mongo-ping", "Verify MongoDB wire handshake, SCRAM-SHA-256 auth & ping"},
		{"hash-manifest", "Generate deterministic cryptographic file integrity manifest"},
		{"jwt-inspect", "Decode and inspect a compact JWT's JOSE header and claims"},
		{"fake-dataset", "Generate deterministic synthetic relational dataset"},
		{"journal-inspect", "Verify or repair a rawgo-journal directory"},
		{"schedule-inspect", "Validate cron expression & preview occurrences or inspect durable scheduler state"},
		{"reconcile-inspect", "Inspect/recover a rawgo-reconcile effect ledger or run a self-test"},
		{"concurrency-inspect", "Run a rawgo-concurrency bounded executor, group, pipeline & budget self-test"},
		{"verify-deps", "Audit go.mod manifests and package dependency graphs"},
		{"audit", "Run full enterprise security, dependency, redaction & handoff audit"},
		{"scaffold", "Generate a runnable, policy-compliant RawGo starter app"},
	} {
		cmd := console.NewCommand(spec.name, spec.desc)
		cmd.Handler = noop
		root.AddCommand(cmd)
	}
	return console.NewApp(root)
}

func cmdDoctor(stdout, stderr io.Writer) int {
	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintf(stderr, "doctor FAILED: 'go' executable not found in PATH: %v\n", err)
		return 1
	}
	out, err := exec.Command(goBin, "version").CombinedOutput()
	if err != nil {
		fmt.Fprintf(stderr, "doctor FAILED: 'go version' failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Status: OK\nGo Binary: %s\nToolchain: %sHost OS/Arch: %s/%s\nIntegrated Primitives: %d\n",
		goBin, string(out), runtime.GOOS, runtime.GOARCH, len(mvc.IntegratedPrimitives()))
	return 0
}

func cmdPrimitives(stdout io.Writer) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(mvc.IntegratedPrimitives())
	return 0
}

func cmdRoutes(stdout, stderr io.Writer) int {
	tmpDir, err := os.MkdirTemp("", "rawgo-routes-*")
	if err != nil {
		fmt.Fprintf(stderr, "routes error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-routes-inspection-secret-2026")
	cfg.Set("DATA_DIR", tmpDir)
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		fmt.Fprintf(stderr, "routes error: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	for _, rt := range app.Router.Routes() {
		name := rt.Name
		if name == "" {
			name = "-"
		}
		scope := ""
		if rt.Domain != "" {
			scope += " domain=" + rt.Domain
		}
		if rt.Version != "" {
			scope += " version=" + rt.Version
		}
		fmt.Fprintf(stdout, "%-8s %-28s %s%s\n", rt.Method, rt.Pattern, name, scope)
	}
	return 0
}

func cmdEnvCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("env-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "Directory containing .env files")
	profile := fs.String("env", "", "Environment profile (e.g. development, production, testing)")
	example := fs.String("example", "", "Optional .env.example path to validate against")
	strictPerms := fs.Bool("strict-perms", false, "Fail on group/world-readable .env file permissions")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	permPolicy := dotenv.PermissionWarn
	if *strictPerms {
		permPolicy = dotenv.PermissionStrict
	}
	env, err := dotenv.LoadLayered(dotenv.LayerOptions{
		Dir:                  *dir,
		Environment:          *profile,
		DetectEnvironmentKey: "APP_ENV",
		EnableLocalOverrides: true,
		Options: dotenv.Options{
			PermissionPolicy: permPolicy,
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "env-check FAILED: %v\n", err)
		return 1
	}

	if *example != "" {
		report, err := dotenv.ValidateExampleFile(env, *example, dotenv.ExampleCheckOptions{
			DisallowEmptyForRequired: true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "env-check FAILED reading example: %v\n", err)
			return 1
		}
		if err := report.Err(); err != nil {
			fmt.Fprintf(stderr, "env-check FAILED example contract: %v\n", err)
			return 1
		}
	}

	fmt.Fprintf(stdout, "env-check OK: %d variables resolved across %d file(s) (%d diagnostic notices)\n",
		env.Len(), len(env.LoadedFiles()), len(env.Diagnostics()))
	return 0
}

func cmdConfigCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Optional directory containing config.json / config.<env>.json")
	jsonFile := fs.String("json", "", "Optional explicit JSON configuration file")
	dotEnvDir := fs.String("dotenv-dir", "", "Optional directory containing .env files")
	profile := fs.String("env", "development", "Environment profile (development, test, production)")
	prefix := fs.String("prefix", "RAWGO_", "Environment variable prefix")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, settings, err := mvc.LoadFrameworkConfig(context.Background(), mvc.ConfigBootstrapOptions{
		Environment: *profile,
		ConfigDir:   *dir,
		JSONFile:    *jsonFile,
		DotEnvDir:   *dotEnvDir,
		EnvPrefix:   *prefix,
	})
	if err != nil {
		fmt.Fprintf(stderr, "config-check FAILED: %v\n", err)
		return 1
	}
	defer cfg.Close()

	out := map[string]any{
		"status":   "ok",
		"app_name": settings.App.Name,
		"env":      settings.App.Environment,
		"http":     settings.HTTP.Addr,
		"snapshot": cfg.RedactedSnapshot(),
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func cmdVerifyDeps(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify-deps", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootDir := fs.String("root", ".", "Path to RawGo repository root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	absRoot, err := filepath.Abs(*rootDir)
	if err != nil {
		fmt.Fprintf(stderr, "verify-deps: invalid root path: %v\n", err)
		return 1
	}

	primDir := filepath.Join(absRoot, "primitives")
	entries, err := os.ReadDir(primDir)
	if err != nil {
		fmt.Fprintf(stderr, "verify-deps: cannot read primitives directory %q: %v\n", primDir, err)
		return 1
	}

	primCount := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		modPath := filepath.Join(primDir, entry.Name())
		goModFile := filepath.Join(modPath, "go.mod")
		raw, err := os.ReadFile(goModFile)
		if err != nil {
			fmt.Fprintf(stderr, "verify-deps FAILED: missing go.mod in %s\n", modPath)
			return 1
		}
		content := string(raw)
		if strings.Contains(content, "require") || strings.Contains(content, "replace") {
			fmt.Fprintf(stderr, "verify-deps FAILED: primitive %s go.mod contains require/replace directives\n", entry.Name())
			return 1
		}
		if err := auditModuleDeps(modPath, false); err != nil {
			fmt.Fprintf(stderr, "verify-deps FAILED in primitive %s: %v\n", entry.Name(), err)
			return 1
		}
		primCount++
	}

	// Audit mvc and all examples/* modules (allowing rawgo.local/* first-party modules only)
	mvcPath := filepath.Join(absRoot, "mvc")
	if _, err := os.Stat(filepath.Join(mvcPath, "go.mod")); err == nil {
		if err := auditModuleDeps(mvcPath, true); err != nil {
			fmt.Fprintf(stderr, "verify-deps FAILED in mvc: %v\n", err)
			return 1
		}
	}
	examplesCount := 0
	examplesDir := filepath.Join(absRoot, "examples")
	if exEntries, err := os.ReadDir(examplesDir); err == nil {
		for _, ex := range exEntries {
			if !ex.IsDir() {
				continue
			}
			exPath := filepath.Join(examplesDir, ex.Name())
			if _, err := os.Stat(filepath.Join(exPath, "go.mod")); err == nil {
				if err := auditModuleDeps(exPath, true); err != nil {
					fmt.Fprintf(stderr, "verify-deps FAILED in examples/%s: %v\n", ex.Name(), err)
					return 1
				}
				examplesCount++
			}
		}
	}

	fmt.Fprintf(stdout, "verify-deps PASSED: %d standalone primitives verified with 0 external/sibling dependencies; MVC and %d example modules verified with 0 third-party dependencies.\n", primCount, examplesCount)
	return 0
}

type goListPkg struct {
	ImportPath string   `json:"ImportPath"`
	Standard   bool     `json:"Standard"`
	Deps       []string `json:"Deps"`
}

func auditModuleDeps(modDir string, allowFirstPartyPrimitives bool) error {
	cmd := exec.Command("go", "list", "-deps", "-test", "-json", "./...")
	cmd.Dir = modDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go list failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	dec := json.NewDecoder(bytes.NewReader(out))
	var selfPrefix string
	for {
		var pkg goListPkg
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		if pkg.Standard {
			continue
		}
		if strings.HasPrefix(pkg.ImportPath, "golang.org/x/") {
			return fmt.Errorf("forbidden golang.org/x dependency: %s", pkg.ImportPath)
		}
		if !strings.HasPrefix(pkg.ImportPath, "rawgo.local/") {
			return fmt.Errorf("forbidden third-party package: %s", pkg.ImportPath)
		}
		if !allowFirstPartyPrimitives {
			// Inside a standalone primitive, only its own module path is allowed
			basePath := strings.Split(pkg.ImportPath, " ")[0]
			basePath = strings.TrimSuffix(basePath, ".test")
			basePath = strings.TrimSuffix(basePath, "_test")
			parts := strings.Split(basePath, "/")
			if len(parts) >= 3 {
				modRoot := strings.Join(parts[:3], "/")
				if selfPrefix == "" {
					selfPrefix = modRoot
				} else if modRoot != selfPrefix {
					return fmt.Errorf("inter-primitive dependency prohibited: %s imported %s", selfPrefix, modRoot)
				}
			}
		}
	}
	return nil
}

func cmdScaffold(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scaffold", flag.ContinueOnError)
	fs.SetOutput(stderr)
	targetDir := fs.String("dir", "", "Target directory for generated application")
	appName := fs.String("name", "starter", "Application name")
	force := fs.Bool("force", false, "Allow overwriting existing scaffold files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*targetDir) == "" {
		fmt.Fprintln(stderr, "scaffold error: --dir is required")
		return 2
	}
	cleanName := strings.TrimSpace(*appName)
	if cleanName == "" || strings.ContainsAny(cleanName, " \t/\\") {
		fmt.Fprintln(stderr, "scaffold error: --name must be a valid single-word identifier")
		return 2
	}

	absTarget, err := filepath.Abs(*targetDir)
	if err != nil {
		fmt.Fprintf(stderr, "scaffold error: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(absTarget, 0o755); err != nil {
		fmt.Fprintf(stderr, "scaffold error: mkdir %s: %v\n", absTarget, err)
		return 1
	}

	goMod := fmt.Sprintf("module rawgo.local/generated/%s\n\ngo 1.27\n", cleanName)
	mainGo := fmt.Sprintf(`package main

import (
	"fmt"
	"html/template"
	"net/http"
	"os"
)

func NewHandler() http.Handler {
	mux := http.NewServeMux()
	tmpl := template.Must(template.New("index").Parse("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>{{.Name}}</title></head><body><h1>{{.Name}}</h1><p>Zero-dependency RawGo starter application ready.</p></body></html>"))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = tmpl.Execute(w, map[string]string{"Name": %q})
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = fmt.Fprint(w, "{\"status\":\"ok\"}")
	})
	return mux
}

func main() {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	_ = http.ListenAndServe(addr, NewHandler())
}
`, cleanName)

	mainTestGo := fmt.Sprintf(`package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeneratedStarterApp(t *testing.T) {
	h := NewHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), %q) {
		t.Fatalf("GET / status=%%d body=%%s", rec.Code, rec.Body.String())
	}

	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), "\"status\":\"ok\"") {
		t.Fatalf("GET /healthz status=%%d body=%%s", hRec.Code, hRec.Body.String())
	}
}
`, cleanName)

	files := map[string]string{
		"go.mod":       goMod,
		"main.go":      mainGo,
		"main_test.go": mainTestGo,
	}
	if !*force {
		for _, name := range []string{"go.mod", "main.go", "main_test.go"} {
			dst := filepath.Join(absTarget, name)
			if _, err := os.Stat(dst); err == nil {
				fmt.Fprintf(stderr, "scaffold error: file %s already exists (use --force to overwrite)\n", dst)
				return 1
			}
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(absTarget, name), []byte(content), 0o644); err != nil {
			fmt.Fprintf(stderr, "scaffold error writing %s: %v\n", name, err)
			return 1
		}
	}

	fmt.Fprintf(stdout, "Generated RawGo starter application %q in %s\n", cleanName, absTarget)
	return 0
}

func cmdAudit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootDir := fs.String("root", ".", "Path to RawGo repository root")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	// 1. Dependency and standalone primitive isolation audit
	var depBuf bytes.Buffer
	if code := cmdVerifyDeps([]string{"--root", *rootDir}, &depBuf, stderr); code != 0 {
		return code
	}

	// 2. Configuration secret redaction audit
	cfg := config.New()
	cfg.Set("APP_SECRET", "audit-super-secret-value-123456")
	cfg.Set("APP_PREVIOUS_SECRET", "audit-old-secret-value-123456")
	cfg.Set("DATA_DIR", "/tmp/rawgo-audit")
	if err := cfg.Validate(mvc.DefaultSchema()...); err != nil {
		fmt.Fprintf(stderr, "audit FAILED: default MVC schema validation error: %v\n", err)
		return 1
	}
	snap := cfg.RedactedSnapshot()
	if snap["APP_SECRET"] != "[REDACTED]" || snap["APP_PREVIOUS_SECRET"] != "[REDACTED]" {
		fmt.Fprintf(stderr, "audit FAILED: sensitive keys not redacted in snapshot: %+v\n", snap)
		return 1
	}

	// 3. Default HTTP security headers audit
	rec := httptest.NewRecorder()
	security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, hdr := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Permissions-Policy"} {
		if strings.TrimSpace(rec.Header().Get(hdr)) == "" {
			fmt.Fprintf(stderr, "audit FAILED: missing default security header %s\n", hdr)
			return 1
		}
	}

	// 4. Handoff manifest file checksum audit (if HANDOFF_MANIFEST.json exists in root)
	absRoot, _ := filepath.Abs(*rootDir)
	manifestPath := filepath.Join(absRoot, "HANDOFF_MANIFEST.json")
	handoffChecked := 0
	if raw, err := os.ReadFile(manifestPath); err == nil {
		var mf struct {
			Files []struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
			} `json:"files"`
		}
		if err := json.Unmarshal(raw, &mf); err != nil {
			fmt.Fprintf(stderr, "audit FAILED: invalid HANDOFF_MANIFEST.json: %v\n", err)
			return 1
		}
		for _, f := range mf.Files {
			fBytes, err := os.ReadFile(filepath.Join(absRoot, f.Path))
			if err != nil {
				fmt.Fprintf(stderr, "audit FAILED: missing handoff file %s: %v\n", f.Path, err)
				return 1
			}
			sum := sha256.Sum256(fBytes)
			if hex.EncodeToString(sum[:]) != f.SHA256 {
				fmt.Fprintf(stderr, "audit FAILED: checksum mismatch on handoff file %s\n", f.Path)
				return 1
			}
			handoffChecked++
		}
	}

	// 5. Frontend @rawgo/reactive zero-dependency audit (if frontend/reactive/package.json exists)
	reactivePkgPath := filepath.Join(absRoot, "frontend", "reactive", "package.json")
	reactiveStatus := "not present"
	if rawPkg, err := os.ReadFile(reactivePkgPath); err == nil {
		var pkg struct {
			Name                 string            `json:"name"`
			Version              string            `json:"version"`
			Dependencies         map[string]string `json:"dependencies"`
			DevDependencies      map[string]string `json:"devDependencies"`
			PeerDependencies     map[string]string `json:"peerDependencies"`
			OptionalDependencies map[string]string `json:"optionalDependencies"`
		}
		if err := json.Unmarshal(rawPkg, &pkg); err != nil {
			fmt.Fprintf(stderr, "audit FAILED: invalid frontend/reactive/package.json: %v\n", err)
			return 1
		}
		if len(pkg.Dependencies)+len(pkg.DevDependencies)+len(pkg.PeerDependencies)+len(pkg.OptionalDependencies) > 0 {
			fmt.Fprintf(stderr, "audit FAILED: frontend/reactive/package.json has non-zero npm dependencies\n")
			return 1
		}
		reactiveStatus = fmt.Sprintf("%s@%s (0 npm deps)", pkg.Name, pkg.Version)
	}

	fmt.Fprintf(stdout, "audit PASSED: %saudit PASSED: secret redaction verified, 5 HTTP security header defaults verified, %d handoff files verified unmodified, frontend=%s.\n",
		depBuf.String(), handoffChecked, reactiveStatus)
	return 0
}

func cmdBSONInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bson-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inPath := fs.String("in", "", "Input .bson or .json/.ejson file path")
	mode := fs.String("mode", "canonical", "Output mode: canonical, relaxed, or bson")
	pretty := fs.Bool("pretty", false, "Pretty-print Extended JSON output")
	strict := fs.Bool("strict", false, "Enforce StrictLimits validation")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*inPath) == "" {
		fmt.Fprintln(stderr, "bson-inspect error: --in is required")
		return 2
	}
	rawIn, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(stderr, "bson-inspect error: %v\n", err)
		return 1
	}

	lim := bson.DefaultLimits()
	if *strict {
		lim = bson.StrictLimits()
	}

	trimmed := bytes.TrimSpace(rawIn)
	if *mode == "bson" || (len(trimmed) > 0 && trimmed[0] == '{' && *mode == "bson") {
		rawDoc, err := bson.ParseExtJSONToRawWithLimits(trimmed, true, lim)
		if err != nil {
			fmt.Fprintf(stderr, "bson-inspect FAILED: %v\n", err)
			return 1
		}
		_, _ = stdout.Write(rawDoc)
		return 0
	}

	canonical := *mode != "relaxed"
	dec := bson.NewDecoder(bytes.NewReader(rawIn))
	dec.SetLimits(lim)
	count := 0
	for {
		doc, err := dec.ReadRaw()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fmt.Fprintf(stderr, "bson-inspect FAILED at document %d: %v\n", count, err)
			return 1
		}
		var out []byte
		if *pretty {
			out, err = doc.ToExtJSONIndent(canonical, "", "  ")
		} else {
			out, err = doc.ToExtJSON(canonical)
		}
		if err != nil {
			fmt.Fprintf(stderr, "bson-inspect FAILED formatting document %d: %v\n", count, err)
			return 1
		}
		fmt.Fprintln(stdout, string(out))
		count++
	}
	return 0
}

func cmdMongoPing(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mongo-ping", flag.ContinueOnError)
	fs.SetOutput(stderr)
	uri := fs.String("uri", "", "MongoDB connection string (mongodb:// or mongodb+srv://)")
	selfTest := fs.Bool("self-test", false, "Run an ephemeral in-process MiniMongo SCRAM-SHA-256 + Ping + CRUD check")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx := context.Background()
	targetURI := strings.TrimSpace(*uri)
	if *selfTest {
		mini, err := rawmongo.StartMiniMongo()
		if err != nil {
			fmt.Fprintf(stderr, "mongo-ping FAILED starting MiniMongo: %v\n", err)
			return 1
		}
		defer func() { _ = mini.Close() }()
		mini.AddUser("cli_admin", "cli_secret_2026")
		targetURI = "mongodb://cli_admin:cli_secret_2026@" + mini.Addr() + "/cli_test?authMechanism=SCRAM-SHA-256&replicaSet=rs0"
	}
	if targetURI == "" {
		fmt.Fprintln(stderr, "mongo-ping error: --uri <mongodb-uri> or --self-test is required")
		return 2
	}

	client, err := rawmongo.Connect(ctx, targetURI)
	if err != nil {
		fmt.Fprintf(stderr, "mongo-ping FAILED connecting: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close(ctx) }()

	if err := client.Ping(ctx); err != nil {
		fmt.Fprintf(stderr, "mongo-ping FAILED ping: %v\n", err)
		return 1
	}

	topo := client.TopologyDescription()
	fmt.Fprintf(stdout, "mongo-ping OK: uri=%s replica_set=%q servers=%d\n",
		client.RedactedURI(), topo.SetName, len(topo.Servers))
	return 0
}

func cmdHashManifest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hash-manifest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "Directory to generate and verify cryptographic manifest for")
	algName := fs.String("alg", "sha256", "Digest algorithm (sha256, sha384, sha512, sha3-256, blake2b-256, blake2b-512)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	alg, err := hash.ParseAlgorithm(*algName)
	if err != nil {
		fmt.Fprintf(stderr, "hash-manifest FAILED: %v\n", err)
		return 1
	}

	ctx := context.Background()
	manifest, err := hash.GenerateManifest(ctx, *dir, hash.WalkOptions{
		Algorithm:  alg,
		SkipHidden: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "hash-manifest FAILED generating manifest: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "# TreeDigest: %s (%d files)\n", manifest.TreeDigest.Prefixed(), len(manifest.Entries))
	_, _ = io.WriteString(stdout, manifest.FormatChecksums())
	return 0
}

func cmdJWTInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jwt-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tokenFlag := fs.String("token", "", "Compact JWT string to inspect")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rawTok := strings.TrimSpace(*tokenFlag)
	if rawTok == "" && fs.NArg() > 0 {
		rawTok = strings.TrimSpace(fs.Arg(0))
	}
	if rawTok == "" {
		fmt.Fprintln(stderr, "jwt-inspect error: --token <jwt> is required")
		return 2
	}
	inspected, err := jwt.InspectUnverified[map[string]any](rawTok)
	if err != nil {
		fmt.Fprintf(stderr, "jwt-inspect FAILED: %v\n", err)
		return 1
	}
	out := map[string]any{
		"verified": false,
		"warning":  "UNVERIFIED TOKEN: signature and temporal claims have not been verified",
		"header":   inspected.UnverifiedHeader(),
		"claims":   inspected.UnverifiedClaims(),
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func cmdFakeDataset(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fake-dataset", flag.ContinueOnError)
	fs.SetOutput(stderr)
	seed := fs.Uint64("seed", faker.DefaultSeed, "Deterministic 64-bit PRNG seed")
	locale := fs.String("locale", faker.LocaleEnUS, "Locale catalog code (en_US, en_GB, fr_FR, de_DE, es_ES, ja_JP)")
	format := fs.String("format", "json", "Output format: json, jsonl, or csv")
	count := fs.Int("count", 5, "Record count for jsonl/csv streaming")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg := faker.DefaultConfig()
	cfg.Seed = *seed
	cfg.Locale = *locale
	f := faker.NewWithConfig(cfg)
	ctx := context.Background()

	switch strings.ToLower(strings.TrimSpace(*format)) {
	case "jsonl", "ndjson":
		if err := faker.StreamJSONLines(ctx, stdout, *count, func(seq int) (faker.PersonProfile, error) {
			return f.Fork(uint64(seq)).Person(), nil
		}); err != nil {
			fmt.Fprintf(stderr, "fake-dataset FAILED: %v\n", err)
			return 1
		}
		return 0
	case "csv":
		headers := []string{"id", "full_name", "email", "city", "country_code"}
		if err := faker.StreamCSV(ctx, stdout, headers, *count, func(seq int) ([]string, error) {
			p := f.Fork(uint64(seq)).Person()
			return []string{p.ID, p.FullName, p.Email, p.Address.City, p.Address.CountryCode}, nil
		}); err != nil {
			fmt.Fprintf(stderr, "fake-dataset FAILED: %v\n", err)
			return 1
		}
		return 0
	default:
		ds, err := faker.BuildRelationalDataset(ctx, f, faker.DefaultDatasetSpec())
		if err != nil {
			fmt.Fprintf(stderr, "fake-dataset FAILED: %v\n", err)
			return 1
		}
		if err := ds.VerifyIntegrity(); err != nil {
			fmt.Fprintf(stderr, "fake-dataset integrity FAILED: %v\n", err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(ds)
		return 0
	}
}

func cmdJournalInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("journal-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to rawgo-journal directory")
	action := fs.String("action", "verify", "Operation: verify, repair-tail, or truncate-after")
	targetSeq := fs.Uint64("target-seq", 0, "Target sequence number for destructive truncate-after")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "journal-inspect error: --dir <path> is required")
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	switch strings.ToLower(strings.TrimSpace(*action)) {
	case "verify", "":
		rep, err := journal.Verify(*dir)
		_ = enc.Encode(rep)
		if err != nil {
			fmt.Fprintf(stderr, "journal-inspect verify FAILED: %v\n", err)
			return 1
		}
		return 0
	case "repair-tail":
		rep, err := journal.RepairUncommittedTail(*dir)
		if err != nil {
			fmt.Fprintf(stderr, "journal-inspect repair-tail FAILED: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	case "truncate-after":
		rep, err := journal.TruncateAfter(*dir, *targetSeq)
		if err != nil {
			fmt.Fprintf(stderr, "journal-inspect truncate-after FAILED: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	default:
		fmt.Fprintf(stderr, "journal-inspect error: unknown --action %q\n", *action)
		return 2
	}
}

func cmdScheduleInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schedule-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	expr := fs.String("expr", "", "Cron expression to validate and preview")
	tz := fs.String("tz", "UTC", "IANA time zone or fixed offset for evaluation")
	count := fs.Int("count", 5, "Number of upcoming occurrences to preview")
	dir := fs.String("dir", "", "Optional durable rawgo-scheduler directory to inspect")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*dir) != "" {
		rep, err := scheduler.InspectPersistedDirectory(*dir)
		if err != nil {
			fmt.Fprintf(stderr, "schedule-inspect FAILED: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	}

	if strings.TrimSpace(*expr) == "" {
		fmt.Fprintln(stderr, "schedule-inspect error: --expr <cron> or --dir <path> is required")
		return 2
	}
	loc, err := scheduler.ResolveLocation(*tz)
	if err != nil {
		fmt.Fprintf(stderr, "schedule-inspect FAILED resolving time zone: %v\n", err)
		return 1
	}
	cs, err := scheduler.ParseCronWithOptions(*expr, scheduler.CronOptions{Location: loc})
	if err != nil {
		fmt.Fprintf(stderr, "schedule-inspect FAILED parsing cron: %v\n", err)
		return 1
	}
	preview := cs.Preview(time.Now().UTC(), *count)
	formatted := make([]string, len(preview))
	for i, t := range preview {
		formatted[i] = t.Format(time.RFC3339)
	}
	_ = enc.Encode(map[string]any{
		"expression": cs.String(),
		"time_zone":  loc.String(),
		"upcoming":   formatted,
	})
	return 0
}

func cmdReconcileInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reconcile-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ledgerPath := fs.String("ledger", "", "Path to durable rawgo-reconcile FileEffectLedger (.ndjson)")
	selfTest := fs.Bool("self-test", false, "Run an in-process reconciliation convergence self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*ledgerPath) != "" {
		ledger, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
			Path: *ledgerPath,
		})
		if err != nil {
			fmt.Fprintf(stderr, "reconcile-inspect FAILED opening ledger: %v\n", err)
			return 1
		}
		defer func() { _ = ledger.Close() }()
		uncertain, err := ledger.Recover(context.Background())
		if err != nil {
			fmt.Fprintf(stderr, "reconcile-inspect FAILED recovering ledger: %v\n", err)
			return 1
		}
		_ = enc.Encode(map[string]any{
			"ledger_path":        *ledgerPath,
			"uncertain_count":    len(uncertain),
			"uncertain_records":  uncertain,
		})
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "reconcile-inspect error: --ledger <path> or --self-test is required")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	key := reconcile.NewKey("default", "SelfTestResource", "probe")
	cfg := reconcile.DefaultConfig(func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		return reconcile.Converged("rev-1",
			reconcile.WithDesiredRevision(attempt.KnownDesiredRevision),
			reconcile.WithResultIncarnation(attempt.KnownIncarnation),
			reconcile.WithNote("reconcile-inspect self-test converged"),
		), nil
	})
	eng, err := reconcile.NewEngine(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "reconcile-inspect FAILED creating engine: %v\n", err)
		return 1
	}
	if err := eng.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "reconcile-inspect FAILED starting engine: %v\n", err)
		return 1
	}
	sum, err := eng.ReconcileSync(ctx, key,
		reconcile.WithTriggerDesiredRevision("rev-1"),
		reconcile.WithTriggerIncarnation("inc-1"),
	)
	shRep, shErr := eng.Shutdown(ctx)
	if err != nil || shErr != nil {
		fmt.Fprintf(stderr, "reconcile-inspect FAILED self-test: syncErr=%v shutdownErr=%v\n", err, shErr)
		return 1
	}
	_ = enc.Encode(map[string]any{
		"self_test": "PASS",
		"summary":   sum,
		"shutdown":  shRep,
	})
	return 0
}

func cmdPWAInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pwa-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifestPath := fs.String("manifest", "", "Path to a Web App Manifest JSON file to validate and audit")
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-pwa verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*manifestPath) != "" {
		raw, err := os.ReadFile(*manifestPath)
		if err != nil {
			fmt.Fprintf(stderr, "pwa-inspect FAILED reading manifest: %v\n", err)
			return 1
		}
		var m pwa.Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			fmt.Fprintf(stderr, "pwa-inspect FAILED decoding manifest JSON: %v\n", err)
			return 1
		}
		valErr := pwa.ValidateManifest(m)
		audit := pwa.AuditInstallability(m)
		_ = enc.Encode(map[string]any{
			"manifest_path":  *manifestPath,
			"valid":          valErr == nil,
			"installability": audit,
		})
		if valErr != nil {
			fmt.Fprintf(stderr, "pwa-inspect manifest validation FAILED: %v\n", valErr)
			return 1
		}
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "pwa-inspect error: --manifest <path> or --self-test is required")
		return 2
	}

	eng, err := pwa.NewEngine(pwa.Config{
		Namespace:  "rawgo-cli-probe",
		AppVersion: "v0.1.0",
		Manifest: pwa.Manifest{
			Name:      "RawGo PWA Probe",
			ShortName: "PWAProbe",
		},
		ServiceWorker: pwa.ServiceWorkerConfig{
			Enabled:          true,
			ActivationPolicy: pwa.ActivationPrompt,
		},
		Outbox: pwa.OutboxConfig{
			Enabled: true,
			Operations: []pwa.OutboxOperationSpec{
				{Name: "probe.write", Method: http.MethodPost, PathPrefix: "/api/probe"},
			},
		},
		Push: pwa.PushConfig{
			Enabled:      true,
			VAPIDSubject: "mailto:probe@rawgo.local",
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "pwa-inspect FAILED creating engine: %v\n", err)
		return 1
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	m := eng.Manifest()
	_ = enc.Encode(map[string]any{
		"self_test":      "PASS",
		"build_hash":     eng.BuildHash(),
		"installability": pwa.AuditInstallability(m),
		"stats":          eng.Stats(),
	})
	return 0
}

func cmdTestInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	streamPath := fs.String("stream", "", "Path to a go test -json NDJSON file to parse and audit")
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-test verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*streamPath) != "" {
		f, err := os.Open(*streamPath)
		if err != nil {
			fmt.Fprintf(stderr, "test-inspect FAILED opening stream: %v\n", err)
			return 1
		}
		defer f.Close()
		rep, err := rawtest.ParseTestJSONStream(f, rawtest.ReportParseOptions{
			ProcessExitCode: 0,
		})
		if err != nil {
			fmt.Fprintf(stderr, "test-inspect FAILED parsing stream: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		if !rep.OverallPassed {
			return 1
		}
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "test-inspect error: --stream <path> or --self-test is required")
		return 2
	}

	okEq, _ := rawtest.DeepCompare([]int(nil), []int{}, rawtest.WithEquateEmpty())
	diff := rawtest.DiffStrings("line A\nline B", "line A\nline C", 1024)
	stream := strings.Join([]string{
		`{"Action":"start","Package":"rawgo.local/primitives/test"}`,
		`{"Action":"run","Package":"rawgo.local/primitives/test","Test":"TestProbe"}`,
		`{"Action":"pass","Package":"rawgo.local/primitives/test","Test":"TestProbe","Elapsed":0.001}`,
		`{"Action":"pass","Package":"rawgo.local/primitives/test","Elapsed":0.002}`,
	}, "\n")
	rep, err := rawtest.ParseTestJSONStream(strings.NewReader(stream), rawtest.ReportParseOptions{ProcessExitCode: 0})
	if err != nil || !rep.OverallPassed || !okEq || !strings.Contains(diff, "+ line C") {
		fmt.Fprintf(stderr, "test-inspect self-test FAILED\n")
		return 1
	}
	_ = enc.Encode(map[string]any{
		"self_test":    "PASS",
		"equate_empty": okEq,
		"report":       rep,
	})
	return 0
}

func cmdConcurrencyInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("concurrency-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-concurrency verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "concurrency-inspect error: --self-test is required")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	budget, err := concurrency.NewBudget(concurrency.BudgetConfig{
		Name:       "cli-probe-budget",
		Capacity:   16,
		MaxWaiters: 32,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating budget: %v\n", err)
		return 1
	}
	defer budget.Close()

	exec, err := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "cli-probe-executor",
		MaxWorkers:    4,
		QueueCapacity: 16,
		MaxWaiters:    32,
		Budget:        budget,
		NestedPolicy:  concurrency.NestedPolicyInlineOnSaturation,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating executor: %v\n", err)
		return 1
	}

	rg, err := concurrency.NewResultGroup[int](ctx, concurrency.ResultGroupConfig[int]{
		GroupConfig: concurrency.GroupConfig{
			Name:     "cli-probe-group",
			Mode:     concurrency.CancelOnError,
			Executor: exec,
		},
		MaxRetainedResults: 16,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating group: %v\n", err)
		return 1
	}
	for _, n := range []int{1, 2, 3, 4} {
		v := n
		if err := rg.Submit(ctx, func(_ context.Context) (int, error) {
			return v * v, nil
		}); err != nil {
			fmt.Fprintf(stderr, "concurrency-inspect FAILED submitting group task: %v\n", err)
			return 1
		}
	}
	squares, _, err := rg.Wait(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED waiting group: %v\n", err)
		return 1
	}

	src := concurrency.SourceFromSlice(ctx, []int{10, 20, 30}, 4)
	out, handle, err := concurrency.Pipe(ctx, src, concurrency.StageConfig{
		Name:             "cli-probe-stage",
		Workers:          2,
		OutputBuffer:     4,
		Order:            concurrency.OrderPreserveInput,
		MaxReorderBuffer: 8,
		Budget:           budget,
		ItemWeight:       1,
	}, func(_ context.Context, item int) (int, error) {
		return item + 5, nil
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating pipeline: %v\n", err)
		return 1
	}
	pipeRes, err := concurrency.CollectStream(ctx, out, 16, handle)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED collecting pipeline: %v\n", err)
		return 1
	}

	shRep, shErr := exec.Shutdown(ctx)
	if shErr != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED executor shutdown: %v\n", shErr)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":       "PASS",
		"group_squares":   squares,
		"pipeline_output": pipeRes,
		"executor_stats":  exec.Stats(),
		"budget_stats":    budget.Stats(),
		"shutdown":        shRep,
	})
	return 0
}
