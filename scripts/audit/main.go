// RawGo audit inventory and bounded module runner. Only the Go standard library
// is required. Run from the repository root: go run ./scripts/audit/main.go -h.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type module struct {
	Path, Module, Go                                             string
	GoFiles, Tests                                               int
	Documents, Imports, PublicAPI, BuildConstraints, Entrypoints []string
}
type result struct {
	Module, Status, Error string
	Duration              time.Duration
	Commands              [][]string
	Log                   string
}
type report struct {
	Started                                          time.Time
	Revision, WorkingTree, Toolchain, Platform, Mode string
	Modules                                          []module `json:",omitempty"`
	Results                                          []result `json:",omitempty"`
}

func main() {
	root := flag.String("root", ".", "repository root")
	out := flag.String("out", "", "new evidence directory (required; must not already exist)")
	mode := flag.String("mode", "inventory", "inventory, test, or isolation")
	match := flag.String("match", ".", "regexp selecting repository-relative module directories")
	workers := flag.Int("workers", 2, "bounded module workers")
	timeout := flag.Duration("timeout", 5*time.Minute, "timeout for EACH Go command")
	race := flag.Bool("race", false, "supplemental race mode (requires host C toolchain)")
	flag.Parse()
	if err := run(*root, *out, *mode, *match, *workers, *timeout, *race); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(root, out, mode, match string, workers int, timeout time.Duration, race bool) error {
	if out == "" || workers < 1 || timeout <= 0 {
		return errors.New("out, positive workers and timeout are required")
	}
	if mode != "inventory" && mode != "test" && mode != "isolation" {
		return errors.New("unknown mode")
	}
	filter, err := regexp.Compile(match)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0755); err != nil {
		return err
	}
	r := report{Started: time.Now().UTC(), Platform: runtime.GOOS + "/" + runtime.GOARCH, Mode: mode}
	r.Revision = capture(root, "git", "rev-parse", "HEAD")
	r.WorkingTree = capture(root, "git", "status", "--short")
	r.Toolchain = capture(root, "go", "version")
	var mods []module
	for _, top := range []string{"primitives", "mvc", "examples"} {
		err = filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if d.Name() != "go.mod" {
				return nil
			}
			rel, err := filepath.Rel(root, filepath.Dir(path))
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if !filter.MatchString(rel) || (mode == "isolation" && !strings.HasPrefix(rel, "primitives/")) {
				return nil
			}
			m, err := inspect(root, rel)
			if err != nil {
				return err
			}
			mods = append(mods, m)
			return nil
		})
		if err != nil {
			return err
		}
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].Path < mods[j].Path })
	if len(mods) == 0 {
		return errors.New("no selected modules")
	}
	if mode == "inventory" {
		r.Modules = mods
		if err := writeReport(out, r); err != nil {
			return err
		}
		fmt.Printf("inventoried %d modules in %s/report.json\n", len(mods), out)
		return nil
	}
	jobs := make(chan module)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var writeErr error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for m := range jobs {
				res := check(root, out, mode, m, timeout, race)
				mu.Lock()
				r.Results = append(r.Results, res)
				if err := writeReport(out, r); err != nil {
					writeErr = errors.Join(writeErr, err)
				}
				fmt.Printf("%s %s (%s)\n", res.Status, m.Path, res.Duration.Round(time.Millisecond))
				mu.Unlock()
			}
		}()
	}
	for _, m := range mods {
		jobs <- m
	}
	close(jobs)
	wg.Wait()
	if writeErr != nil {
		return writeErr
	}
	failed := 0
	for _, v := range r.Results {
		if v.Status != "pass" {
			failed++
		}
	}
	fmt.Printf("%d modules: %d passed, %d failed; %s/report.json\n", len(mods), len(mods)-failed, failed, out)
	if failed != 0 {
		return errors.New("module checks failed; inspect report and logs")
	}
	return nil
}

func capture(dir, name string, args ...string) string {
	c := exec.Command(name, args...)
	c.Dir = dir
	b, err := c.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("%v: %s", err, b)
	}
	return strings.TrimSpace(string(b))
}

func writeReport(out string, r report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(out, "report.json.tmp"), append(b, '\n'), 0644); err != nil {
		return err
	}
	return os.Rename(filepath.Join(out, "report.json.tmp"), filepath.Join(out, "report.json"))
}

func inspect(root, rel string) (module, error) {
	m := module{Path: rel}
	dir := filepath.Join(root, filepath.FromSlash(rel))
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return m, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) > 1 {
			switch f[0] {
			case "module":
				m.Module = strings.Trim(f[1], `"`)
			case "go":
				m.Go = f[1]
			}
		}
	}
	imports := map[string]bool{}
	set := token.NewFileSet()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != dir {
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		name, _ := filepath.Rel(root, path)
		name = filepath.ToSlash(name)
		if strings.HasSuffix(path, ".md") {
			m.Documents = append(m.Documents, name)
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		m.GoFiles++
		isTest := strings.HasSuffix(path, "_test.go")
		if isTest {
			m.Tests++
		}
		f, err := parser.ParseFile(set, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		for _, i := range f.Imports {
			v, err := strconv.Unquote(i.Path.Value)
			if err != nil {
				return err
			}
			imports[v] = true
		}
		for _, c := range f.Comments {
			for _, l := range c.List {
				if strings.HasPrefix(l.Text, "//go:build") || strings.HasPrefix(l.Text, "//go:generate") {
					m.BuildConstraints = append(m.BuildConstraints, name+":"+l.Text)
				}
			}
		}
		if isTest {
			return nil
		}
		for _, decl := range f.Decls {
			loc := fmt.Sprintf("%s:%d", name, set.Position(decl.Pos()).Line)
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if f.Name.Name == "main" && d.Name.Name == "main" {
					m.Entrypoints = append(m.Entrypoints, loc)
				}
				if ast.IsExported(d.Name.Name) {
					m.PublicAPI = append(m.PublicAPI, d.Name.Name+" @ "+loc)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						if ast.IsExported(s.Name.Name) {
							m.PublicAPI = append(m.PublicAPI, s.Name.Name+" @ "+loc)
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if ast.IsExported(n.Name) {
								m.PublicAPI = append(m.PublicAPI, n.Name+" @ "+loc)
							}
						}
					}
				}
			}
		}
		return nil
	})
	for i := range imports {
		m.Imports = append(m.Imports, i)
	}
	sort.Strings(m.Imports)
	return m, err
}

func copyModule(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular distributed source: %s", path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
}

func check(root, out, mode string, m module, timeout time.Duration, race bool) (r result) {
	start := time.Now()
	r.Module = m.Path
	r.Status = "fail"
	r.Log = strings.ReplaceAll(m.Path, "/", "_") + ".log"
	defer func() { r.Duration = time.Since(start) }()
	log, err := os.Create(filepath.Join(out, r.Log))
	if err != nil {
		r.Error = err.Error()
		return
	}
	defer log.Close()
	dir := filepath.Join(root, filepath.FromSlash(m.Path))
	work, err := os.MkdirTemp("", "rawgo-audit-module-")
	if err != nil {
		r.Error = err.Error()
		return
	}
	defer os.RemoveAll(work)
	if mode == "isolation" {
		dir = filepath.Join(work, "primitive")
		if err := copyModule(filepath.Join(root, filepath.FromSlash(m.Path)), dir); err != nil {
			r.Error = err.Error()
			return
		}
	}
	env := append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS=", "GOMAXPROCS=2", "GOMODCACHE="+filepath.Join(work, "empty-cache"), "CGO_ENABLED=0")
	if race {
		env = append(env, "CGO_ENABLED=1")
	}
	command := func(args ...string) ([]byte, error) {
		r.Commands = append(r.Commands, append([]string{"go"}, args...))
		fmt.Fprintf(log, "\n$ go %s\n", strings.Join(args, " "))
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir
		cmd.Env = env
		cmd.WaitDelay = 2 * time.Second
		var b bytes.Buffer
		cmd.Stdout = io.MultiWriter(log, &b)
		cmd.Stderr = io.MultiWriter(log, &b)
		err := cmd.Run()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return b.Bytes(), err
	}
	fail := func(err error) bool {
		if err != nil {
			r.Error = err.Error()
			return true
		}
		return false
	}
	if mode == "isolation" {
		b, err := command("mod", "edit", "-json")
		if fail(err) {
			return
		}
		var manifest struct{ Require, Replace []json.RawMessage }
		if fail(json.Unmarshal(b, &manifest)) {
			return
		}
		if len(manifest.Require)+len(manifest.Replace) > 0 {
			r.Error = "primitive has require or replace directives"
			return
		}
		b, err = command("list", "-deps", "-test", "-json", "./...")
		if fail(err) {
			return
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		for {
			var p struct {
				ImportPath string
				Standard   bool
				Module     *struct{ Path string }
			}
			err := dec.Decode(&p)
			if errors.Is(err, io.EOF) {
				break
			}
			if fail(err) {
				return
			}
			if !p.Standard && (p.Module == nil || p.Module.Path != m.Module) {
				r.Error = "non-self dependency: " + p.ImportPath
				return
			}
		}
	}
	// A directory -o rejects library-only modules. The toolchain's null output
	// builds both libraries and commands without writing executables into source.
	_, err = command("build", "-p=2", "-o", os.DevNull, "./...")
	if fail(err) {
		return
	}
	_, err = command("vet", "-p=2", "./...")
	if fail(err) {
		return
	}
	args := []string{"test", "-p=2", "-count=1", "-timeout=" + timeout.String(), "-json"}
	if race {
		args = append(args, "-race")
	}
	args = append(args, "./...")
	_, err = command(args...)
	if fail(err) {
		return
	}
	r.Status = "pass"
	return
}
