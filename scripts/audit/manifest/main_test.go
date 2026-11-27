package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRejectsEveryDependencyFieldAndNestedPackages(t *testing.T) {
	for _, field := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies", "bundledDependencies", "bundleDependencies"} {
		t.Run(field, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "nested")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			data := "{\n\"" + field + "\": {\n\"external\": \"1.0.0\"\n}\n}"
			if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := audit(root); err == nil {
				t.Fatal("dependency was not detected")
			}
		})
	}
}

func TestRejectsNodeModulesAndAcceptsEmptyManifests(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"dependencies":{},"bundledDependencies":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := audit(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "node_modules"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := audit(root); err == nil {
		t.Fatal("node_modules was not detected")
	}
}
