// Command manifest checks frontend dependency manifests using only Go's standard
// library. It does not claim to prove JavaScript implementation provenance.
package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func audit(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "node_modules" {
				return fmt.Errorf("forbidden dependency directory: %s", path)
			}
			return nil
		}
		if entry.Name() != "package.json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var manifest map[string]json.RawMessage
		if err := json.Unmarshal(data, &manifest); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		for _, field := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies", "bundledDependencies", "bundleDependencies"} {
			raw, exists := manifest[field]
			if !exists {
				continue
			}
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			empty := value == nil
			switch v := value.(type) {
			case map[string]any:
				empty = len(v) == 0
			case []any:
				empty = len(v) == 0
			}
			if !empty {
				return fmt.Errorf("%s: forbidden or invalid %s", path, field)
			}
		}
		return nil
	})
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: manifest FRONTEND_DIRECTORY...")
		os.Exit(2)
	}
	for _, root := range os.Args[1:] {
		if err := audit(root); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fmt.Println("Frontend dependency manifests: PASS (source/import provenance is a separate check)")
}
