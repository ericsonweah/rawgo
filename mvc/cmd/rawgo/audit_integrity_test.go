package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditDoesNotRewriteBrokenModule(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"primitives/sample/go.mod":    "module github.com/ericsonweah/rawgo/primitives/sample\n\ngo 1.27\n",
		"primitives/sample/sample.go": "package sample\n",
		"examples/demo/go.mod":        "module github.com/ericsonweah/rawgo/examples/demo\n\ngo 1.25\nrequire github.com/ericsonweah/rawgo/primitives/sample v0.1.0\nreplace github.com/ericsonweah/rawgo/primitives/sample => ../../primitives/sample\n",
		"examples/demo/main.go":       "package main\nimport _ \"github.com/ericsonweah/rawgo/primitives/sample\"\nfunc main() {}\n",
	}
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	err := auditModuleDeps(filepath.Join(root, "examples/demo"), true)
	if err == nil || !strings.Contains(err.Error(), "go list failed") {
		t.Fatalf("invalid minimum Go version silently repaired: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "examples/demo/go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != files["examples/demo/go.mod"] {
		t.Fatal("audit changed source manifest")
	}
}

func TestAuditRejectsWhitespaceManifestDirectives(t *testing.T) {
	for _, text := range []string{"require\texample.org/x v1.0.0", "replace\texample.org/x => ../x", "require\n(\nexample.org/x v1.0.0\n)"} {
		if !hasGoModDirectives(text) {
			t.Errorf("directive bypass: %q", text)
		}
	}
}

func TestAuditRejectsUnexaminedNestedModulesAndHiddenFrontendDependencies(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/root\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "go.mod"), []byte("module example.test/nested\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := auditModuleASTAllBuildTags(root, false); err == nil {
		t.Fatal("nested module silently omitted")
	}
	hidden := filepath.Join(root, "frontend", ".fixtures")
	if err := os.MkdirAll(hidden, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hidden, "package.json"), []byte(`{"bundleDependencies":["external"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := auditFrontendZeroThirdParty(root); err == nil {
		t.Fatal("hidden dependency manifest silently omitted")
	}
}

func TestAuditIncludesTestdataAndForeignBuildImports(t *testing.T) {
	for _, tc := range []struct{ name, source string }{
		{"testdata/generator.go", "package main\nimport _ \"example.org/external\"\n"},
		{"future_windows.go", "//go:build windows\npackage fake\nimport _ \"privatecorp/library\"\n"},
		{"generator.go", "package fake\n//go:generate go run example.org/generator@latest\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/ericsonweah/rawgo/primitives/fake\n\ngo 1.27\n"), 0600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, tc.name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := auditModuleASTAllBuildTags(dir, false); err == nil {
				t.Fatal("dependency audit accepted forbidden source")
			}
		})
	}
}
