package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/vcs"
)

func runDemo() (vcs.BranchMergeReport, string, error) {
	repo := vcs.NewRepository()
	_, err := repo.CommitFiles("main", "cms@rawgo.dev", "Initial CMS page", map[string][]byte{
		"pages/home.md": []byte("# Welcome to RawGo\nHero: Zero Dependencies\nFooter: v1\n"),
	})
	if err != nil {
		return vcs.BranchMergeReport{}, "", err
	}
	if _, err := repo.CreateBranch("draft/footer-v2", "main"); err != nil {
		return vcs.BranchMergeReport{}, "", err
	}
	_, _ = repo.CommitFiles("main", "cms@rawgo.dev", "Update hero", map[string][]byte{
		"pages/home.md": []byte("# Welcome to RawGo\nHero: Pure Go Full-Stack\nFooter: v1\n"),
	})
	_, _ = repo.CommitFiles("draft/footer-v2", "editor@rawgo.dev", "Update footer", map[string][]byte{
		"pages/home.md": []byte("# Welcome to RawGo\nHero: Zero Dependencies\nFooter: v2\n"),
	})
	report, err := repo.MergeBranches("main", "draft/footer-v2", "cms@rawgo.dev", "Merge draft/footer-v2")
	if err != nil {
		return vcs.BranchMergeReport{}, "", err
	}
	files, err := repo.Checkout("main")
	if err != nil {
		return vcs.BranchMergeReport{}, "", err
	}
	return report, string(files["pages/home.md"]), nil
}

func main() {
	report, merged, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("vcs-showcase: commit=%s conflicts=%v\n%s", report.Commit.Hash[:12], report.HasConflicts, merged)
}
