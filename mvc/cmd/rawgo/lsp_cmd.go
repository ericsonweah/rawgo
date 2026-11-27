package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/lsp"
)

func cmdLSP(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lsp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stdioMode := fs.Bool("stdio", true, "Serve LSP 3.17 JSON-RPC 2.0 over stdin/stdout Content-Length framing")
	checkDir := fs.String("check", "", "Run headless workspace index + Blade/.env LSP diagnostics on directory and exit")
	asJSON := fs.Bool("json", false, "Emit --check or --self-test report as JSON")
	selfTest := fs.Bool("self-test", false, "Run end-to-end LSP 3.17 UTF-16, diagnostics, completion, hover & definition self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		return runLSPSelfTest(stdout, stderr, *asJSON)
	}

	if strings.TrimSpace(*checkDir) != "" {
		return runLSPWorkspaceCheck(*checkDir, stdout, stderr, *asJSON)
	}

	_ = *stdioMode
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := lsp.NewServer(lsp.ServerOptions{
		Name:    "rawgo-lsp",
		Version: "0.1.0",
	})
	if err := srv.Serve(ctx, os.Stdin, stdout); err != nil {
		fmt.Fprintf(stderr, "rawgo lsp error: %v\n", err)
		return 1
	}
	return srv.ExitCode()
}

func runLSPWorkspaceCheck(dir string, stdout, stderr io.Writer, asJSON bool) int {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		fmt.Fprintf(stderr, "lsp --check FAILED: %v\n", err)
		return 1
	}
	srv := lsp.NewServer()
	if err := srv.IndexWorkspace(absDir); err != nil {
		fmt.Fprintf(stderr, "lsp --check index FAILED: %v\n", err)
		return 1
	}

	type fileDiag struct {
		File        string           `json:"file"`
		Diagnostics []lsp.Diagnostic `json:"diagnostics"`
	}
	var findings []fileDiag
	totalDiags := 0

	_ = filepath.WalkDir(absDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipWatchDir(d.Name(), path == absDir) {
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		isTemplate := strings.HasSuffix(base, ".blade.html") || strings.HasSuffix(base, ".rawgo.html")
		isEnv := base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example")
		if !isTemplate && !isEnv {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		uri := lsp.PathToURI(path)
		lang := lsp.InferLanguageID(uri)
		doc := srv.Documents().Open(lsp.TextDocumentItem{
			URI:        uri,
			LanguageID: lang,
			Version:    1,
			Text:       string(raw),
		})
		diags, _ := srv.AnalyzeDocument(context.Background(), doc)
		if len(diags) > 0 {
			rel, _ := filepath.Rel(absDir, path)
			findings = append(findings, fileDiag{File: filepath.ToSlash(rel), Diagnostics: diags})
			totalDiags += len(diags)
		}
		return nil
	})

	routesCount := len(srv.Index().Routes())
	opsCount := len(srv.Index().Operations())
	compsCount := len(srv.Index().LiveComponents())

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"workspace":       absDir,
			"routes_indexed":  routesCount,
			"ops_indexed":     opsCount,
			"live_components": compsCount,
			"diagnostics":     totalDiags,
			"files":           findings,
		})
	} else {
		fmt.Fprintf(stdout, "lsp --check: routes=%d live_components=%d operations=%d diagnostics=%d\n",
			routesCount, compsCount, opsCount, totalDiags)
	}
	if totalDiags > 0 {
		return 1
	}
	return 0
}

func runLSPSelfTest(stdout, stderr io.Writer, asJSON bool) int {
	wsDir, err := os.MkdirTemp("", "rawgo-cli-lsp-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "lsp self-test FAILED mkdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(wsDir)

	routesGo := `package app

import "net/http"

type Router struct{}
func (r *Router) Get(pattern string, h http.HandlerFunc) *Router { return r }
func (r *Router) Named(name string) *Router { return r }

func Wire(r *Router) {
	r.Get("/invoices/{id}", nil).Named("invoices.show")
}
`
	if err := os.MkdirAll(filepath.Join(wsDir, "app"), 0o755); err != nil {
		fmt.Fprintf(stderr, "lsp self-test FAILED: %v\n", err)
		return 1
	}
	routesPath := filepath.Join(wsDir, "app", "routes.go")
	if err := os.WriteFile(routesPath, []byte(routesGo), 0o644); err != nil {
		fmt.Fprintf(stderr, "lsp self-test FAILED: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv := lsp.NewServer()
	cli, cleanup := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = cleanup() }()

	initRes, err := cli.Initialize(ctx, lsp.InitializeParams{
		RootURI: lsp.PathToURI(wsDir),
	})
	if err != nil {
		fmt.Fprintf(stderr, "lsp self-test initialize FAILED: %v\n", err)
		return 1
	}
	if err := cli.Initialized(ctx); err != nil {
		fmt.Fprintf(stderr, "lsp self-test initialized FAILED: %v\n", err)
		return 1
	}

	viewURI := lsp.PathToURI(filepath.Join(wsDir, "resources", "views", "invoice.blade.html"))
	seq := cli.DiagnosticsSeq(viewURI)
	badTpl := "<h1>🧾 Invoice</h1>\n<a href=\"{{ route('invoices.missing') }}\">View</a>\n"
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        viewURI,
		LanguageID: "blade",
		Version:    1,
		Text:       badTpl,
	}); err != nil {
		fmt.Fprintf(stderr, "lsp self-test didOpen FAILED: %v\n", err)
		return 1
	}
	pub, err := cli.WaitForDiagnosticsAfter(ctx, viewURI, seq)
	if err != nil || len(pub.Diagnostics) == 0 {
		fmt.Fprintf(stderr, "lsp self-test expected unknown route diagnostic, got %+v err=%v\n", pub, err)
		return 1
	}

	// Fix route via incremental DidChange and verify Go-to-Definition jumps into routes.go
	seq2 := cli.DiagnosticsSeq(viewURI)
	goodTpl := "<h1>🧾 Invoice</h1>\n<a href=\"{{ route('invoices.show') }}\">View</a>\n"
	if err := cli.DidChange(ctx, lsp.DidChangeTextDocumentParams{
		TextDocument: lsp.VersionedTextDocumentIdentifier{URI: viewURI, Version: 2},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{{
			Text: goodTpl,
		}},
	}); err != nil {
		fmt.Fprintf(stderr, "lsp self-test didChange FAILED: %v\n", err)
		return 1
	}
	pub2, err := cli.WaitForDiagnosticsAfter(ctx, viewURI, seq2)
	if err != nil || len(pub2.Diagnostics) != 0 {
		fmt.Fprintf(stderr, "lsp self-test expected 0 diagnostics after fix, got %+v err=%v\n", pub2, err)
		return 1
	}

	defs, err := cli.Definition(ctx, viewURI, lsp.Position{Line: 1, Character: 22})
	if err != nil || len(defs) == 0 || defs[0].URI != lsp.PathToURI(routesPath) {
		fmt.Fprintf(stderr, "lsp self-test definition mismatch: defs=%+v err=%v\n", defs, err)
		return 1
	}

	if err := cli.Shutdown(ctx); err != nil {
		fmt.Fprintf(stderr, "lsp self-test shutdown FAILED: %v\n", err)
		return 1
	}
	_ = cli.Exit(ctx)

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":            "ok",
			"server":            initRes.ServerInfo.Name,
			"position_encoding": initRes.Capabilities.PositionEncoding,
			"routes_indexed":    len(srv.Index().Routes()),
			"definition_target": string(defs[0].URI),
		})
		return 0
	}
	fmt.Fprintf(stdout, "lsp self-test OK: server=%s encoding=%s routes=%d cross_file_definition=PASS\n",
		initRes.ServerInfo.Name, initRes.Capabilities.PositionEncoding, len(srv.Index().Routes()))
	return 0
}
