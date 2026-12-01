package assets

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type virtualEntry struct {
	relPath string
	name    string
	data    []byte
	modTime time.Time
}

type virtualFSState struct {
	files    map[string]virtualEntry
	children map[string][]string // dir -> sorted child names (files + immediate subdirs)
	dirs     map[string]time.Time
}

func buildVirtualFSState(files map[string]virtualEntry, fallbackTime time.Time) *virtualFSState {
	st := &virtualFSState{
		files:    make(map[string]virtualEntry, len(files)),
		children: make(map[string][]string),
		dirs:     map[string]time.Time{".": fallbackTime},
	}
	childSets := make(map[string]map[string]struct{})
	addChild := func(dir, child string) {
		m, ok := childSets[dir]
		if !ok {
			m = make(map[string]struct{})
			childSets[dir] = m
		}
		m[child] = struct{}{}
	}

	for rel, ent := range files {
		st.files[rel] = ent
		cur := rel
		for {
			parent := path.Dir(cur)
			base := path.Base(cur)
			if parent == "" {
				parent = "."
			}
			addChild(parent, base)
			if existing, ok := st.dirs[parent]; !ok || ent.modTime.After(existing) {
				st.dirs[parent] = ent.modTime
			}
			if parent == "." {
				break
			}
			cur = parent
		}
	}

	for dir, set := range childSets {
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		st.children[dir] = names
	}
	return st
}

// DynamicSource is a lock-free, in-memory asset Source backed by atomic copy-on-write snapshots.
// It is designed for serving virtual compiled stylesheets (such as active theme bundles)
// alongside embed.FS or disk Sources in Server without touching disk or taking locks on HTTP reads.
type DynamicSource struct {
	name   string
	writeM sync.Mutex
	epoch  atomic.Int64
	state  atomic.Pointer[virtualFSState]
	source *Source
}

// NewMemorySource constructs a DynamicSource populated with optional initial logical asset paths.
func NewMemorySource(name string, initial map[string][]byte) (*DynamicSource, error) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "memory"
	}
	ds := &DynamicSource{
		name: cleanName,
	}
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ds.epoch.Store(baseTime.UnixNano())

	entries := make(map[string]virtualEntry, len(initial))
	for rawPath, data := range initial {
		clean, err := validateVirtualAssetPath(rawPath, false)
		if err != nil {
			return nil, err
		}
		ts := time.Unix(0, ds.nextTimestampNano()).UTC()
		entries[clean] = virtualEntry{
			relPath: clean,
			name:    path.Base(clean),
			data:    append([]byte(nil), data...),
			modTime: ts,
		}
	}
	ds.state.Store(buildVirtualFSState(entries, baseTime))
	ds.source = &Source{
		name: cleanName,
		fsys: ds,
	}
	return ds, nil
}

func (ds *DynamicSource) nextTimestampNano() int64 {
	now := time.Now().UTC().UnixNano()
	for {
		prev := ds.epoch.Load()
		next := now
		if next <= prev {
			next = prev + int64(time.Microsecond)
		}
		if ds.epoch.CompareAndSwap(prev, next) {
			return next
		}
	}
}

// SupportsFileSeek reports true because all virtual files implement io.ReadSeeker over immutable byte slices.
func (ds *DynamicSource) SupportsFileSeek() bool { return true }

// Source returns the *Source wrapper suitable for ServerConfig.Sources or PrepareConfig.Source.
func (ds *DynamicSource) Source() *Source {
	if ds == nil {
		return nil
	}
	return ds.source
}

func validateVirtualAssetPath(rawPath string, allowSidecars bool) (string, error) {
	clean, err := CleanLogicalPath(rawPath)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %v", ErrPathTraversal, rawPath, err)
	}
	checkPath := clean
	if allowSidecars {
		if strings.HasSuffix(checkPath, ".gz") {
			checkPath = strings.TrimSuffix(checkPath, ".gz")
		} else if strings.HasSuffix(checkPath, ".zz") {
			checkPath = strings.TrimSuffix(checkPath, ".zz")
		}
	}
	if IsBlockedAssetPath(checkPath, false, true) {
		return "", fmt.Errorf("%w: %q", ErrHiddenOrBlockedFile, clean)
	}
	return clean, nil
}

// Set atomically inserts or replaces a single virtual asset by logical path.
func (ds *DynamicSource) Set(logicalPath string, data []byte) error {
	if ds == nil {
		return ErrInvalidConfig
	}
	clean, err := validateVirtualAssetPath(logicalPath, false)
	if err != nil {
		return err
	}

	ds.writeM.Lock()
	defer ds.writeM.Unlock()

	cur := ds.state.Load()
	nextFiles := make(map[string]virtualEntry, len(cur.files)+1)
	for k, v := range cur.files {
		nextFiles[k] = v
	}
	ts := time.Unix(0, ds.nextTimestampNano()).UTC()
	nextFiles[clean] = virtualEntry{
		relPath: clean,
		name:    path.Base(clean),
		data:    append([]byte(nil), data...),
		modTime: ts,
	}
	ds.state.Store(buildVirtualFSState(nextFiles, ts))
	return nil
}

// SetBatch atomically inserts or updates multiple virtual assets in a single snapshot swap.
func (ds *DynamicSource) SetBatch(entries map[string][]byte) error {
	if ds == nil {
		return ErrInvalidConfig
	}
	validated := make(map[string][]byte, len(entries))
	for rawPath, data := range entries {
		clean, err := validateVirtualAssetPath(rawPath, false)
		if err != nil {
			return err
		}
		validated[clean] = append([]byte(nil), data...)
	}

	ds.writeM.Lock()
	defer ds.writeM.Unlock()

	cur := ds.state.Load()
	nextFiles := make(map[string]virtualEntry, len(cur.files)+len(validated))
	for k, v := range cur.files {
		nextFiles[k] = v
	}
	ts := time.Unix(0, ds.nextTimestampNano()).UTC()
	for clean, cp := range validated {
		ts = time.Unix(0, ds.nextTimestampNano()).UTC()
		nextFiles[clean] = virtualEntry{
			relPath: clean,
			name:    path.Base(clean),
			data:    cp,
			modTime: ts,
		}
	}
	ds.state.Store(buildVirtualFSState(nextFiles, ts))
	return nil
}

// Delete atomically removes a virtual asset if present.
func (ds *DynamicSource) Delete(logicalPath string) error {
	if ds == nil {
		return ErrInvalidConfig
	}
	clean, err := CleanLogicalPath(logicalPath)
	if err != nil {
		return err
	}

	ds.writeM.Lock()
	defer ds.writeM.Unlock()

	cur := ds.state.Load()
	if _, ok := cur.files[clean]; !ok {
		return nil
	}
	nextFiles := make(map[string]virtualEntry, len(cur.files))
	for k, v := range cur.files {
		if k != clean {
			nextFiles[k] = v
		}
	}
	ts := time.Unix(0, ds.nextTimestampNano()).UTC()
	ds.state.Store(buildVirtualFSState(nextFiles, ts))
	return nil
}

// Get returns a defensive copy of the virtual asset's bytes by logical path without taking locks.
func (ds *DynamicSource) Get(logicalPath string) ([]byte, bool) {
	if ds == nil {
		return nil, false
	}
	clean, err := CleanLogicalPath(logicalPath)
	if err != nil {
		return nil, false
	}
	st := ds.state.Load()
	ent, ok := st.files[clean]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), ent.data...), true
}

// Open implements fs.FS lock-free over the current snapshot.
func (ds *DynamicSource) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	st := ds.state.Load()
	if ent, ok := st.files[name]; ok {
		return &virtualOpenFile{
			entry:  ent,
			reader: bytes.NewReader(ent.data),
		}, nil
	}
	if modTime, ok := st.dirs[name]; ok {
		dirName := path.Base(name)
		if name == "." {
			dirName = "."
		}
		entries := ds.buildDirEntries(st, name)
		return &virtualOpenDir{
			name:    dirName,
			modTime: modTime,
			entries: entries,
		}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// Stat implements fs.StatFS lock-free over the current snapshot.
func (ds *DynamicSource) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	st := ds.state.Load()
	if ent, ok := st.files[name]; ok {
		return virtualFileInfo{
			name:    ent.name,
			size:    int64(len(ent.data)),
			mode:    0o444,
			modTime: ent.modTime,
		}, nil
	}
	if modTime, ok := st.dirs[name]; ok {
		dirName := path.Base(name)
		if name == "." {
			dirName = "."
		}
		return virtualFileInfo{
			name:    dirName,
			size:    0,
			mode:    fs.ModeDir | 0o555,
			modTime: modTime,
			isDir:   true,
		}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}

// ReadDir implements fs.ReadDirFS lock-free over the current snapshot.
func (ds *DynamicSource) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	st := ds.state.Load()
	if _, ok := st.dirs[name]; !ok {
		if _, isFile := st.files[name]; isFile {
			return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
		}
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	return ds.buildDirEntries(st, name), nil
}

func (ds *DynamicSource) buildDirEntries(st *virtualFSState, dir string) []fs.DirEntry {
	names := st.children[dir]
	out := make([]fs.DirEntry, 0, len(names))
	for _, child := range names {
		full := child
		if dir != "." {
			full = dir + "/" + child
		}
		if ent, ok := st.files[full]; ok {
			out = append(out, fs.FileInfoToDirEntry(virtualFileInfo{
				name:    ent.name,
				size:    int64(len(ent.data)),
				mode:    0o444,
				modTime: ent.modTime,
			}))
		} else if modTime, ok := st.dirs[full]; ok {
			out = append(out, fs.FileInfoToDirEntry(virtualFileInfo{
				name:    child,
				mode:    fs.ModeDir | 0o555,
				modTime: modTime,
				isDir:   true,
			}))
		}
	}
	return out
}

// MemorySource materializes an in-memory PrepareResult (including fingerprinted assets and sidecars)
// into a lock-free DynamicSource ready to mount on Server.
func (pr *PrepareResult) MemorySource(name string) (*DynamicSource, error) {
	if pr == nil {
		return nil, ErrInvalidConfig
	}
	ds, err := NewMemorySource(name, nil)
	if err != nil {
		return nil, err
	}
	ds.writeM.Lock()
	defer ds.writeM.Unlock()
	cur := ds.state.Load()
	nextFiles := make(map[string]virtualEntry, len(pr.Files))
	for k, v := range cur.files {
		nextFiles[k] = v
	}
	var ts time.Time
	for rel, pf := range pr.Files {
		clean, err := validateVirtualAssetPath(rel, pf.IsSidecar)
		if err != nil {
			return nil, err
		}
		ts = time.Unix(0, ds.nextTimestampNano()).UTC()
		nextFiles[clean] = virtualEntry{
			relPath: clean,
			name:    path.Base(clean),
			data:    append([]byte(nil), pf.Content...),
			modTime: ts,
		}
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	ds.state.Store(buildVirtualFSState(nextFiles, ts))
	return ds, nil
}

type virtualFileInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
	isDir   bool
}

func (fi virtualFileInfo) Name() string       { return fi.name }
func (fi virtualFileInfo) Size() int64        { return fi.size }
func (fi virtualFileInfo) Mode() fs.FileMode  { return fi.mode }
func (fi virtualFileInfo) ModTime() time.Time { return fi.modTime }
func (fi virtualFileInfo) IsDir() bool        { return fi.isDir }
func (fi virtualFileInfo) Sys() any           { return nil }

type virtualOpenFile struct {
	entry  virtualEntry
	reader *bytes.Reader
}

func (f *virtualOpenFile) Stat() (fs.FileInfo, error) {
	return virtualFileInfo{
		name:    f.entry.name,
		size:    int64(len(f.entry.data)),
		mode:    0o444,
		modTime: f.entry.modTime,
	}, nil
}

func (f *virtualOpenFile) Read(p []byte) (int, error) {
	return f.reader.Read(p)
}

func (f *virtualOpenFile) Seek(offset int64, whence int) (int64, error) {
	return f.reader.Seek(offset, whence)
}

func (f *virtualOpenFile) ReadAt(p []byte, off int64) (int, error) {
	return f.reader.ReadAt(p, off)
}

func (f *virtualOpenFile) Close() error { return nil }

type virtualOpenDir struct {
	name    string
	modTime time.Time
	entries []fs.DirEntry
	offset  int
}

func (d *virtualOpenDir) Stat() (fs.FileInfo, error) {
	return virtualFileInfo{
		name:    d.name,
		mode:    fs.ModeDir | 0o555,
		modTime: d.modTime,
		isDir:   true,
	}, nil
}

func (d *virtualOpenDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}

func (d *virtualOpenDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		rem := d.entries[d.offset:]
		d.offset = len(d.entries)
		return rem, nil
	}
	if d.offset >= len(d.entries) {
		return nil, io.EOF
	}
	end := d.offset + n
	if end > len(d.entries) {
		end = len(d.entries)
	}
	out := d.entries[d.offset:end]
	d.offset = end
	if d.offset >= len(d.entries) && len(out) < n {
		return out, io.EOF
	}
	return out, nil
}

func (d *virtualOpenDir) Close() error { return nil }
