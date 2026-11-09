package vcs

import (
	"strings"
	"testing"
)

func TestRepositoryObjectsBranchesMyersDiff3WayMergeAndPackfile(t *testing.T) {
	repo := NewRepository()

	// 1. Content-addressable blob deduplication
	h1 := repo.WriteBlob([]byte("hello world\n"))
	h2 := repo.WriteBlob([]byte("hello world\n"))
	if h1 != h2 {
		t.Fatalf("expected identical content-addressable blob hashes, got %s vs %s", h1, h2)
	}
	raw, err := repo.ReadBlob(h1)
	if err != nil || string(raw) != "hello world\n" {
		t.Fatalf("ReadBlob failed: %v (%q)", err, string(raw))
	}

	// 2. Commit on main branch
	baseCommit, err := repo.CommitFiles("main", "alice@rawgo.dev", "Initial policy & docs", map[string][]byte{
		"policies/auth.rgp": []byte("package auth\ndefault allow = false\nallow { input.role == \"admin\" }\n"),
		"docs/readme.md":    []byte("# RawGo Studio\nVersion 1.0\nStatus: Draft\n"),
	})
	if err != nil {
		t.Fatalf("initial CommitFiles failed: %v", err)
	}

	// 3. Create feature branch and tag
	if _, err := repo.CreateBranch("feature/auditor", "main"); err != nil {
		t.Fatalf("CreateBranch failed: %v", err)
	}
	if _, err := repo.CreateTag("v1.0.0", "main", "alice@rawgo.dev", "Release v1.0.0"); err != nil {
		t.Fatalf("CreateTag failed: %v", err)
	}

	// 4. Non-conflicting edits on main and feature/auditor
	mainCommit2, err := repo.CommitFiles("main", "alice@rawgo.dev", "Promote docs to Production", map[string][]byte{
		"docs/readme.md": []byte("# RawGo Studio\nVersion 1.1\nStatus: Draft\n"),
	})
	if err != nil {
		t.Fatalf("main commit 2 failed: %v", err)
	}

	featCommit, err := repo.CommitFiles("feature/auditor", "bob@rawgo.dev", "Update status line on feature branch", map[string][]byte{
		"docs/readme.md": []byte("# RawGo Studio\nVersion 1.0\nStatus: Published\n"),
	})
	if err != nil {
		t.Fatalf("feature commit failed: %v", err)
	}

	// 5. Verify Lowest Common Ancestor (LCA)
	lca, err := repo.FindCommonAncestor(mainCommit2.Hash, featCommit.Hash)
	if err != nil || lca != baseCommit.Hash {
		t.Fatalf("expected LCA %s, got %s (err=%v)", baseCommit.Hash, lca, err)
	}

	// 6. Verify Myers Diff & Unified Diff between base and feature
	diffs, err := repo.DiffCommits(baseCommit.Hash, featCommit.Hash)
	if err != nil {
		t.Fatalf("DiffCommits failed: %v", err)
	}
	readmePatch := diffs["docs/readme.md"]
	if !strings.Contains(readmePatch, "-Status: Draft") || !strings.Contains(readmePatch, "+Status: Published") {
		t.Fatalf("unexpected unified diff:\n%s", readmePatch)
	}

	// 7. Clean 3-way merge of feature/auditor into main
	mergeReport, err := repo.MergeBranches("main", "feature/auditor", "alice@rawgo.dev", "Merge feature/auditor")
	if err != nil {
		t.Fatalf("MergeBranches failed: %v", err)
	}
	if mergeReport.HasConflicts {
		t.Fatalf("expected clean 3-way merge without conflicts, got conflicts=%v", mergeReport.ConflictFiles)
	}
	checkedOut, err := repo.Checkout("main")
	if err != nil {
		t.Fatalf("Checkout main failed: %v", err)
	}
	mergedDoc := string(checkedOut["docs/readme.md"])
	if !strings.Contains(mergedDoc, "Version 1.1") || !strings.Contains(mergedDoc, "Status: Published") {
		t.Fatalf("expected both lines merged cleanly, got:\n%s", mergedDoc)
	}

	// 8. Conflicting 3-way merge test
	conflictRes := Merge3Way(
		"line1\nshared\nline3\n",
		"line1\nours-edit\nline3\n",
		"line1\ntheirs-edit\nline3\n",
	)
	if !conflictRes.HasConflicts || !strings.Contains(conflictRes.MergedText, "<<<<<<< OURS") || !strings.Contains(conflictRes.MergedText, ">>>>>>> THEIRS") {
		t.Fatalf("expected conflict markers in Merge3Way, got:\n%s", conflictRes.MergedText)
	}

	// 9. Packfile export & import into a fresh repository
	packBytes, err := repo.ExportPackfile()
	if err != nil {
		t.Fatalf("ExportPackfile failed: %v", err)
	}
	cloned := NewRepository()
	importedCount, err := cloned.ImportPackfile(packBytes)
	if err != nil || importedCount == 0 {
		t.Fatalf("ImportPackfile failed: count=%d err=%v", importedCount, err)
	}
	clonedFiles, err := cloned.Checkout("v1.0.0")
	if err != nil || !strings.Contains(string(clonedFiles["docs/readme.md"]), "Version 1.0") {
		t.Fatalf("cloned Checkout at tag v1.0.0 failed: %v", err)
	}
}
