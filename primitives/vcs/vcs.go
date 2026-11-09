package vcs

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// ObjectType identifies a Git-style content-addressable object kind.
type ObjectType string

const (
	ObjectBlob   ObjectType = "blob"
	ObjectTree   ObjectType = "tree"
	ObjectCommit ObjectType = "commit"
	ObjectTag    ObjectType = "tag"
)

var (
	ErrObjectNotFound  = errors.New("vcs: object not found")
	ErrRefNotFound     = errors.New("vcs: ref or branch not found")
	ErrCorruptPackfile = errors.New("vcs: corrupt packfile")
)

// RawObject represents a canonical `<type> <size>\x00<payload>` content-addressable object.
type RawObject struct {
	Hash    string     `json:"hash"`
	Type    ObjectType `json:"type"`
	Payload []byte     `json:"payload"`
}

// TreeEntry represents a single file or subtree entry inside a Tree object.
type TreeEntry struct {
	Path string     `json:"path"`
	Mode string     `json:"mode"`
	Type ObjectType `json:"type"`
	Hash string     `json:"hash"`
}

// Commit represents a versioned DAG commit node pointing to a root Tree and zero or more parent commits.
type Commit struct {
	Hash      string    `json:"hash"`
	TreeHash  string    `json:"tree_hash"`
	Parents   []string  `json:"parents,omitempty"`
	Author    string    `json:"author"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

// Tag represents an annotated tag pointing to a commit.
type Tag struct {
	Name      string    `json:"name"`
	Target    string    `json:"target"`
	Tagger    string    `json:"tagger"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

// Repository is a concurrency-safe Git-style content-addressable version control repository.
type Repository struct {
	mu      sync.RWMutex
	objects map[string]RawObject
	branches map[string]string // branchName -> commitHash
	tags    map[string]string  // tagName -> tagObjectHash
	head    string             // current branch name (default "main")
}

// NewRepository creates an initialized VCS Repository with default branch "main".
func NewRepository() *Repository {
	return &Repository{
		objects:  make(map[string]RawObject),
		branches: make(map[string]string),
		tags:     make(map[string]string),
		head:     "main",
	}
}

func hashObject(objType ObjectType, payload []byte) string {
	header := fmt.Sprintf("%s %d\x00", objType, len(payload))
	h := sha256.New()
	_, _ = h.Write([]byte(header))
	_, _ = h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func (r *Repository) putObjectLocked(objType ObjectType, payload []byte) string {
	copied := append([]byte(nil), payload...)
	hash := hashObject(objType, copied)
	r.objects[hash] = RawObject{
		Hash:    hash,
		Type:    objType,
		Payload: copied,
	}
	return hash
}

// WriteBlob stores raw file bytes as a content-addressable blob object and returns its SHA-256 hash.
func (r *Repository) WriteBlob(data []byte) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.putObjectLocked(ObjectBlob, data)
}

// ReadBlob retrieves the raw bytes of a blob object by its hash.
func (r *Repository) ReadBlob(hash string) ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	obj, ok := r.objects[strings.TrimSpace(hash)]
	if !ok || obj.Type != ObjectBlob {
		return nil, ErrObjectNotFound
	}
	return append([]byte(nil), obj.Payload...), nil
}

// WriteTree stores a sorted list of TreeEntries as a content-addressable tree object.
func (r *Repository) WriteTree(entries []TreeEntry) (string, error) {
	sorted := make([]TreeEntry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	raw, err := json.Marshal(sorted)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.putObjectLocked(ObjectTree, raw), nil
}

// ReadTree retrieves the entries of a tree object by its hash.
func (r *Repository) ReadTree(hash string) ([]TreeEntry, error) {
	r.mu.RLock()
	obj, ok := r.objects[strings.TrimSpace(hash)]
	r.mu.RUnlock()
	if !ok || obj.Type != ObjectTree {
		return nil, ErrObjectNotFound
	}
	var entries []TreeEntry
	if err := json.Unmarshal(obj.Payload, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// CommitFiles writes blobs and a tree for files (merging onto the current branch parent tree unless replaceAll is true)
// and advances branch to the new Commit.
func (r *Repository) CommitFiles(branch, author, message string, files map[string][]byte) (Commit, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = "main"
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	mergedFiles := make(map[string]string) // path -> blobHash
	var parents []string
	if parentHash, ok := r.branches[branch]; ok && parentHash != "" {
		parents = []string{parentHash}
		if parentCommit, err := r.readCommitLocked(parentHash); err == nil {
			if prevEntries, err := r.readTreeLocked(parentCommit.TreeHash); err == nil {
				for _, e := range prevEntries {
					mergedFiles[e.Path] = e.Hash
				}
			}
		}
	}

	for path, content := range files {
		cleanPath := strings.TrimPrefix(strings.TrimSpace(path), "/")
		if content == nil {
			delete(mergedFiles, cleanPath)
			continue
		}
		blobHash := r.putObjectLocked(ObjectBlob, content)
		mergedFiles[cleanPath] = blobHash
	}

	entries := make([]TreeEntry, 0, len(mergedFiles))
	for p, bh := range mergedFiles {
		entries = append(entries, TreeEntry{
			Path: p,
			Mode: "100644",
			Type: ObjectBlob,
			Hash: bh,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	treeBytes, err := json.Marshal(entries)
	if err != nil {
		return Commit{}, err
	}
	treeHash := r.putObjectLocked(ObjectTree, treeBytes)

	c := Commit{
		TreeHash:  treeHash,
		Parents:   parents,
		Author:    strings.TrimSpace(author),
		Message:   strings.TrimSpace(message),
		Timestamp: time.Now().UTC(),
	}
	commitBytes, err := json.Marshal(c)
	if err != nil {
		return Commit{}, err
	}
	c.Hash = r.putObjectLocked(ObjectCommit, commitBytes)
	r.branches[branch] = c.Hash
	r.head = branch
	return c, nil
}

func (r *Repository) readCommitLocked(hash string) (Commit, error) {
	obj, ok := r.objects[strings.TrimSpace(hash)]
	if !ok || obj.Type != ObjectCommit {
		return Commit{}, ErrObjectNotFound
	}
	var c Commit
	if err := json.Unmarshal(obj.Payload, &c); err != nil {
		return Commit{}, err
	}
	c.Hash = obj.Hash
	return c, nil
}

func (r *Repository) readTreeLocked(hash string) ([]TreeEntry, error) {
	obj, ok := r.objects[strings.TrimSpace(hash)]
	if !ok || obj.Type != ObjectTree {
		return nil, ErrObjectNotFound
	}
	var entries []TreeEntry
	if err := json.Unmarshal(obj.Payload, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (r *Repository) resolveRefLocked(refOrHash string) (string, error) {
	refOrHash = strings.TrimSpace(refOrHash)
	if refOrHash == "" || strings.EqualFold(refOrHash, "HEAD") {
		refOrHash = r.head
	}
	if h, ok := r.branches[refOrHash]; ok && h != "" {
		return h, nil
	}
	if tagObjHash, ok := r.tags[refOrHash]; ok {
		if obj, exists := r.objects[tagObjHash]; exists && obj.Type == ObjectTag {
			var t Tag
			if err := json.Unmarshal(obj.Payload, &t); err == nil {
				return t.Target, nil
			}
		}
	}
	if obj, ok := r.objects[refOrHash]; ok && obj.Type == ObjectCommit {
		return refOrHash, nil
	}
	return "", fmt.Errorf("%w: %s", ErrRefNotFound, refOrHash)
}

// CreateBranch creates a new branch pointing at fromRef (or HEAD if empty).
func (r *Repository) CreateBranch(newBranch, fromRef string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	commitHash, err := r.resolveRefLocked(fromRef)
	if err != nil {
		return "", err
	}
	r.branches[strings.TrimSpace(newBranch)] = commitHash
	return commitHash, nil
}

// CreateTag creates an annotated Tag object pointing at ref.
func (r *Repository) CreateTag(name, ref, tagger, message string) (Tag, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	commitHash, err := r.resolveRefLocked(ref)
	if err != nil {
		return Tag{}, err
	}
	t := Tag{
		Name:      strings.TrimSpace(name),
		Target:    commitHash,
		Tagger:    strings.TrimSpace(tagger),
		Message:   strings.TrimSpace(message),
		Timestamp: time.Now().UTC(),
	}
	raw, _ := json.Marshal(t)
	tagHash := r.putObjectLocked(ObjectTag, raw)
	r.tags[t.Name] = tagHash
	return t, nil
}

// Checkout materializes the working tree files map[path][]byte for a branch, tag, or commit hash.
func (r *Repository) Checkout(refOrHash string) (map[string][]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.checkoutLocked(refOrHash)
}

func (r *Repository) checkoutLocked(refOrHash string) (map[string][]byte, error) {
	commitHash, err := r.resolveRefLocked(refOrHash)
	if err != nil {
		return nil, err
	}
	c, err := r.readCommitLocked(commitHash)
	if err != nil {
		return nil, err
	}
	entries, err := r.readTreeLocked(c.TreeHash)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if blob, ok := r.objects[e.Hash]; ok && blob.Type == ObjectBlob {
			files[e.Path] = append([]byte(nil), blob.Payload...)
		}
	}
	return files, nil
}

// Log returns the first-parent commit history starting from refOrHash.
func (r *Repository) Log(refOrHash string) ([]Commit, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cur, err := r.resolveRefLocked(refOrHash)
	if err != nil {
		return nil, err
	}
	var out []Commit
	seen := make(map[string]bool)
	for cur != "" && !seen[cur] {
		seen[cur] = true
		c, err := r.readCommitLocked(cur)
		if err != nil {
			break
		}
		out = append(out, c)
		if len(c.Parents) > 0 {
			cur = c.Parents[0]
		} else {
			cur = ""
		}
	}
	return out, nil
}

// ExportPackfile compresses all repository objects, branches, and tags into a portable zlib packfile.
func (r *Repository) ExportPackfile() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	type packPayload struct {
		Objects  map[string]RawObject `json:"objects"`
		Branches map[string]string    `json:"branches"`
		Tags     map[string]string    `json:"tags"`
		Head     string               `json:"head"`
	}
	raw, err := json.Marshal(packPayload{
		Objects:  r.objects,
		Branches: r.branches,
		Tags:     r.tags,
		Head:     r.head,
	})
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("RGPACK01")
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ImportPackfile unpacks a zlib packfile created by ExportPackfile into the repository.
func (r *Repository) ImportPackfile(data []byte) (int, error) {
	if len(data) < 8 || string(data[:8]) != "RGPACK01" {
		return 0, ErrCorruptPackfile
	}
	zr, err := zlib.NewReader(bytes.NewReader(data[8:]))
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrCorruptPackfile, err)
	}
	defer func() { _ = zr.Close() }()
	unpacked, err := io.ReadAll(zr)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrCorruptPackfile, err)
	}

	var payload struct {
		Objects  map[string]RawObject `json:"objects"`
		Branches map[string]string    `json:"branches"`
		Tags     map[string]string    `json:"tags"`
		Head     string               `json:"head"`
	}
	if err := json.Unmarshal(unpacked, &payload); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrCorruptPackfile, err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for k, obj := range payload.Objects {
		r.objects[k] = obj
	}
	for k, v := range payload.Branches {
		r.branches[k] = v
	}
	for k, v := range payload.Tags {
		r.tags[k] = v
	}
	if payload.Head != "" {
		r.head = payload.Head
	}
	return len(payload.Objects), nil
}

// ============================================================================
// 2. Myers O(ND) Line Diff Algorithm & Unified Diff Formatter
// ============================================================================

// EditKind classifies a single diff operation.
type EditKind string

const (
	EditEqual  EditKind = "EQUAL"
	EditInsert EditKind = "INSERT"
	EditDelete EditKind = "DELETE"
)

// DiffEdit represents a single line operation in a Myers diff script.
type DiffEdit struct {
	Kind EditKind `json:"kind"`
	Line string   `json:"line"`
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// DiffLines computes the minimal edit script between oldText and newText using Myers' O(ND) algorithm.
func DiffLines(oldText, newText string) []DiffEdit {
	a := splitLines(oldText)
	b := splitLines(newText)
	n := len(a)
	m := len(b)
	maxD := n + m
	if maxD == 0 {
		return nil
	}

	offset := maxD
	v := make([]int, 2*maxD+1)
	var trace [][]int

	found := false
	for d := 0; d <= maxD; d++ {
		vCopy := make([]int, len(v))
		copy(vCopy, v)
		trace = append(trace, vCopy)

		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
		if found {
			break
		}
	}

	// Backtrack across trace to reconstruct forward edit script
	var rev []DiffEdit
	x, y := n, m
	for d := len(trace) - 1; d > 0; d-- {
		vPrev := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vPrev[offset+k-1] < vPrev[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vPrev[offset+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			rev = append(rev, DiffEdit{Kind: EditEqual, Line: a[x-1]})
			x--
			y--
		}
		if x == prevX {
			rev = append(rev, DiffEdit{Kind: EditInsert, Line: b[y-1]})
		} else {
			rev = append(rev, DiffEdit{Kind: EditDelete, Line: a[x-1]})
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		rev = append(rev, DiffEdit{Kind: EditEqual, Line: a[x-1]})
		x--
		y--
	}

	edits := make([]DiffEdit, len(rev))
	for i := range rev {
		edits[i] = rev[len(rev)-1-i]
	}
	return edits
}

// FormatUnifiedDiff renders a standard unified diff header and body for path.
func FormatUnifiedDiff(path, oldText, newText string) string {
	edits := DiffLines(oldText, newText)
	hasChange := false
	for _, e := range edits {
		if e.Kind != EditEqual {
			hasChange = true
			break
		}
	}
	if !hasChange {
		return ""
	}
	var b strings.Builder
	b.WriteString("--- a/" + path + "\n")
	b.WriteString("+++ b/" + path + "\n")
	for _, e := range edits {
		switch e.Kind {
		case EditEqual:
			b.WriteString(" " + e.Line + "\n")
		case EditDelete:
			b.WriteString("-" + e.Line + "\n")
		case EditInsert:
			b.WriteString("+" + e.Line + "\n")
		}
	}
	return b.String()
}

// DiffCommits computes a map of file path -> unified diff between two refs or commits.
func (r *Repository) DiffCommits(refA, refB string) (map[string]string, error) {
	filesA, err := r.Checkout(refA)
	if err != nil {
		return nil, err
	}
	filesB, err := r.Checkout(refB)
	if err != nil {
		return nil, err
	}
	allPaths := make(map[string]struct{}, len(filesA)+len(filesB))
	for p := range filesA {
		allPaths[p] = struct{}{}
	}
	for p := range filesB {
		allPaths[p] = struct{}{}
	}
	diffs := make(map[string]string)
	for p := range allPaths {
		patch := FormatUnifiedDiff(p, string(filesA[p]), string(filesB[p]))
		if patch != "" {
			diffs[p] = patch
		}
	}
	return diffs, nil
}

// ============================================================================
// 3. Deterministic 3-Way Merge & Branch Merge Engine
// ============================================================================

// MergeResult reports the merged content and conflict status of a 3-way merge.
type MergeResult struct {
	MergedText   string `json:"merged_text"`
	HasConflicts bool   `json:"has_conflicts"`
}

// Merge3Way performs a line-by-line 3-way merge between base, ours, and theirs.
// Non-overlapping edits on ours and theirs merge cleanly; conflicting edits on the same line emit conflict markers.
func Merge3Way(baseText, oursText, theirsText string) MergeResult {
	if oursText == theirsText {
		return MergeResult{MergedText: oursText, HasConflicts: false}
	}
	if baseText == oursText {
		return MergeResult{MergedText: theirsText, HasConflicts: false}
	}
	if baseText == theirsText {
		return MergeResult{MergedText: oursText, HasConflicts: false}
	}

	baseLines := splitLines(baseText)
	oursLines := splitLines(oursText)
	theirsLines := splitLines(theirsText)

	maxLen := len(baseLines)
	if len(oursLines) > maxLen {
		maxLen = len(oursLines)
	}
	if len(theirsLines) > maxLen {
		maxLen = len(theirsLines)
	}

	var outLines []string
	hasConflict := false

	for i := 0; i < maxLen; i++ {
		var bLine, oLine, tLine string
		hasB := i < len(baseLines)
		hasO := i < len(oursLines)
		hasT := i < len(theirsLines)
		if hasB {
			bLine = baseLines[i]
		}
		if hasO {
			oLine = oursLines[i]
		}
		if hasT {
			tLine = theirsLines[i]
		}

		switch {
		case hasO && hasT && oLine == tLine:
			outLines = append(outLines, oLine)
		case hasB && hasO && oLine == bLine && hasT:
			// Unchanged in ours, modified in theirs -> take theirs
			outLines = append(outLines, tLine)
		case hasB && hasT && tLine == bLine && hasO:
			// Unchanged in theirs, modified in ours -> take ours
			outLines = append(outLines, oLine)
		default:
			hasConflict = true
			outLines = append(outLines, "<<<<<<< OURS")
			if hasO {
				outLines = append(outLines, oLine)
			}
			outLines = append(outLines, "=======")
			if hasT {
				outLines = append(outLines, tLine)
			}
			outLines = append(outLines, ">>>>>>> THEIRS")
		}
	}

	merged := strings.Join(outLines, "\n")
	if strings.HasSuffix(oursText, "\n") || strings.HasSuffix(theirsText, "\n") {
		merged += "\n"
	}
	return MergeResult{
		MergedText:   merged,
		HasConflicts: hasConflict,
	}
}

// FindCommonAncestor finds the Lowest Common Ancestor (LCA) commit hash between two refs/commits.
func (r *Repository) FindCommonAncestor(refA, refB string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.findLCALocked(refA, refB)
}

func (r *Repository) findLCALocked(refA, refB string) (string, error) {
	hashA, err := r.resolveRefLocked(refA)
	if err != nil {
		return "", err
	}
	hashB, err := r.resolveRefLocked(refB)
	if err != nil {
		return "", err
	}

	ancestorsA := make(map[string]bool)
	qA := []string{hashA}
	for len(qA) > 0 {
		cur := qA[0]
		qA = qA[1:]
		if ancestorsA[cur] {
			continue
		}
		ancestorsA[cur] = true
		if c, err := r.readCommitLocked(cur); err == nil {
			qA = append(qA, c.Parents...)
		}
	}

	qB := []string{hashB}
	visitedB := make(map[string]bool)
	for len(qB) > 0 {
		cur := qB[0]
		qB = qB[1:]
		if visitedB[cur] {
			continue
		}
		visitedB[cur] = true
		if ancestorsA[cur] {
			return cur, nil
		}
		if c, err := r.readCommitLocked(cur); err == nil {
			qB = append(qB, c.Parents...)
		}
	}
	return "", nil
}

// BranchMergeReport summarizes a 3-way branch merge commit operation.
type BranchMergeReport struct {
	Commit        Commit   `json:"commit"`
	BaseCommit    string   `json:"base_commit"`
	HasConflicts  bool     `json:"has_conflicts"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
}

// MergeBranches performs a 3-way merge of sourceBranch into targetBranch using their Lowest Common Ancestor commit.
func (r *Repository) MergeBranches(targetBranch, sourceBranch, author, message string) (BranchMergeReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	oursCommit, err := r.resolveRefLocked(targetBranch)
	if err != nil {
		return BranchMergeReport{}, err
	}
	theirsCommit, err := r.resolveRefLocked(sourceBranch)
	if err != nil {
		return BranchMergeReport{}, err
	}
	baseCommit, _ := r.findLCALocked(oursCommit, theirsCommit)

	var baseFiles map[string][]byte
	if baseCommit != "" {
		baseFiles, _ = r.checkoutLocked(baseCommit)
	}
	oursFiles, err := r.checkoutLocked(oursCommit)
	if err != nil {
		return BranchMergeReport{}, err
	}
	theirsFiles, err := r.checkoutLocked(theirsCommit)
	if err != nil {
		return BranchMergeReport{}, err
	}

	allPaths := make(map[string]struct{})
	for p := range baseFiles {
		allPaths[p] = struct{}{}
	}
	for p := range oursFiles {
		allPaths[p] = struct{}{}
	}
	for p := range theirsFiles {
		allPaths[p] = struct{}{}
	}

	var entries []TreeEntry
	var conflictFiles []string
	for p := range allPaths {
		bStr := string(baseFiles[p])
		oStr, hasO := oursFiles[p]
		tStr, hasT := theirsFiles[p]
		if !hasO && !hasT {
			continue
		}
		res := Merge3Way(bStr, string(oStr), string(tStr))
		if res.HasConflicts {
			conflictFiles = append(conflictFiles, p)
		}
		blobHash := r.putObjectLocked(ObjectBlob, []byte(res.MergedText))
		entries = append(entries, TreeEntry{
			Path: p,
			Mode: "100644",
			Type: ObjectBlob,
			Hash: blobHash,
		})
	}
	sort.Strings(conflictFiles)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	treeBytes, _ := json.Marshal(entries)
	treeHash := r.putObjectLocked(ObjectTree, treeBytes)

	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf("Merge branch %q into %q", sourceBranch, targetBranch)
	}
	c := Commit{
		TreeHash:  treeHash,
		Parents:   []string{oursCommit, theirsCommit},
		Author:    strings.TrimSpace(author),
		Message:   message,
		Timestamp: time.Now().UTC(),
	}
	commitBytes, _ := json.Marshal(c)
	c.Hash = r.putObjectLocked(ObjectCommit, commitBytes)
	r.branches[targetBranch] = c.Hash

	return BranchMergeReport{
		Commit:        c,
		BaseCommit:    baseCommit,
		HasConflicts:  len(conflictFiles) > 0,
		ConflictFiles: conflictFiles,
	}, nil
}

// Branches returns a copy of all branch names mapped to their commit hashes.
func (r *Repository) Branches() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.branches))
	for k, v := range r.branches {
		out[k] = v
	}
	return out
}

// Tags returns a copy of all tag names mapped to their tag object hashes.
func (r *Repository) Tags() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.tags))
	for k, v := range r.tags {
		out[k] = v
	}
	return out
}

// ObjectCount returns the total number of content-addressable objects stored in the repository.
func (r *Repository) ObjectCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.objects)
}

