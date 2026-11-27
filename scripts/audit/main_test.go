package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChecksBuildLibraryAndCommandWithoutSourceOutputs(t *testing.T) {
	for _, pkg := range []string{"library", "main"} {
		t.Run(pkg, func(t *testing.T) {
			root, out := t.TempDir(), t.TempDir()
			dir := filepath.Join(root, "primitives", "sample")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{
				"go.mod":    "module example.test/sample\n\ngo 1.27\n",
				"sample.go": "package " + pkg + "\nfunc main() {}\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			r := check(root, out, "test", module{Path: "primitives/sample", Module: "example.test/sample"}, time.Minute, false)
			if r.Status != "pass" {
				b, _ := os.ReadFile(filepath.Join(out, r.Log))
				t.Fatalf("check: %+v\n%s", r, b)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 2 {
				t.Fatalf("build changed source directory: %v %v", entries, err)
			}
		})
	}
}

func TestIsolationRejectsHiddenSiblingAndRecordsFailure(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "primitives", "sample")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"go.mod":    "module example.test/sample\n\ngo 1.27\nrequire example.test/sibling v0.0.0\nreplace example.test/sibling => ../sibling\n",
		"sample.go": "package sample\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := check(root, out, "isolation", module{Path: "primitives/sample", Module: "example.test/sample"}, time.Minute, false)
	if r.Status != "fail" || !strings.Contains(r.Error, "require or replace") {
		t.Fatalf("hidden sibling not rejected: %+v", r)
	}
	if len(r.Commands) == 0 || r.Log == "" || r.Duration <= 0 {
		t.Fatalf("failure lacks evidence: %+v", r)
	}
}

func TestInventoryIncludesForeignBuildTestsAndPublicAPI(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "primitives", "sample")
	if err := os.MkdirAll(filepath.Join(dir, "testdata"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":               "module example.test/sample\n\ngo 1.27\n",
		"sample_windows.go":    "//go:build windows\npackage sample\nimport \"os\"\nfunc Open() *os.File { return nil }\n",
		"sample_test.go":       "package sample\nimport \"testing\"\nfunc TestSample(t *testing.T) {}\n",
		"testdata/generate.go": "package main\nimport _ \"example.test/external\"\nfunc main() {}\n",
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := inspect(root, "primitives/sample")
	if err != nil {
		t.Fatal(err)
	}
	if m.GoFiles != 3 || m.Tests != 1 || len(m.PublicAPI) != 1 || len(m.BuildConstraints) != 1 || len(m.Entrypoints) != 1 {
		t.Fatalf("incomplete inventory: %+v", m)
	}
	if !strings.Contains(strings.Join(m.Imports, ","), "example.test/external") {
		t.Fatal("testdata dependency omitted")
	}
}
