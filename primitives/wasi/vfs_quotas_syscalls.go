package wasi

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"path"
	"sort"
	"strings"
)

// Filetype represents a standard WASI preview1 file type byte.
type Filetype uint8

const (
	FiletypeUnknown      Filetype = 0
	FiletypeCharacterDev Filetype = 2
	FiletypeDirectory    Filetype = 3
	FiletypeRegularFile  Filetype = 4
)

// Filestat represents deterministic WASI preview1 file/directory metadata.
type Filestat struct {
	Filetype  Filetype `json:"filetype"`
	Size      uint64   `json:"size"`
	MtimeNano uint64   `json:"mtime_nano"`
}

// Dirent represents a single directory entry returned by FDReaddir with a resume Cookie.
type Dirent struct {
	Cookie   uint64   `json:"cookie"` // 1-based next-entry resume cookie (d_next)
	Name     string   `json:"name"`
	Filetype Filetype `json:"filetype"`
	Size     uint64   `json:"size"`
}

func registerAncestorDirs(dirs map[string]uint64, cleanRel string, mtime uint64) {
	if _, ok := dirs[""]; !ok {
		dirs[""] = mtime
	}
	cur := path.Dir(cleanRel)
	for cur != "." && cur != "/" && cur != "" {
		if _, exists := dirs[cur]; !exists {
			dirs[cur] = mtime
		}
		cur = path.Dir(cur)
	}
}

func hasRegularFileAncestor(files map[string]*vfsFile, cleanRel string) bool {
	cur := path.Dir(cleanRel)
	for cur != "." && cur != "/" && cur != "" {
		if _, exists := files[cur]; exists {
			return true
		}
		cur = path.Dir(cur)
	}
	return false
}

func (s *Sandbox) isDirPathLocked(mountIdx int, relPath string) bool {
	if relPath == "" {
		return true
	}
	if _, ok := s.mountDirs[mountIdx][relPath]; ok {
		return true
	}
	prefix := relPath + "/"
	for fPath := range s.mountFiles[mountIdx] {
		if strings.HasPrefix(fPath, prefix) {
			return true
		}
	}
	for dPath := range s.mountDirs[mountIdx] {
		if strings.HasPrefix(dPath, prefix) {
			return true
		}
	}
	return false
}

func (s *Sandbox) resolveRelativeDirTargetLocked(dirFD uint32, relPath string, requiredRight Right) (*fdEntry, string, Errno) {
	dir, ok := s.fds[dirFD]
	if !ok || !dir.isDir {
		return nil, "", ErrnoBadf
	}
	if (dir.rights & requiredRight) == 0 {
		return nil, "", ErrnoNotcapable
	}
	cleanRel, valid := sanitizeRelativePath(relPath)
	if !valid {
		return nil, "", ErrnoNotcapable
	}
	fullRel := cleanRel
	if dir.relPath != "" {
		fullRel = dir.relPath + "/" + cleanRel
	}
	return dir, fullRel, ErrnoSuccess
}

// PathCreateDirectory implements WASI path_create_directory relative to dirFD.
func (s *Sandbox) PathCreateDirectory(dirFD uint32, relPath string) Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, fullRel, errno := s.resolveRelativeDirTargetLocked(dirFD, relPath, RightPathCreateDirectory)
	if errno != ErrnoSuccess {
		return errno
	}
	files := s.mountFiles[dir.mountIdx]
	dirs := s.mountDirs[dir.mountIdx]

	if _, isFile := files[fullRel]; isFile {
		return ErrnoExist
	}
	if hasRegularFileAncestor(files, fullRel) {
		return ErrnoNotdir
	}
	if s.isDirPathLocked(dir.mountIdx, fullRel) {
		return ErrnoExist
	}
	registerAncestorDirs(dirs, fullRel, s.clockNano)
	dirs[fullRel] = s.clockNano
	return ErrnoSuccess
}

// PathUnlinkFile implements WASI path_unlink_file: removes a regular file relative to dirFD
// and reclaims its VFS quota bytes.
func (s *Sandbox) PathUnlinkFile(dirFD uint32, relPath string) Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, fullRel, errno := s.resolveRelativeDirTargetLocked(dirFD, relPath, RightPathUnlinkFile)
	if errno != ErrnoSuccess {
		return errno
	}
	if s.isDirPathLocked(dir.mountIdx, fullRel) {
		return ErrnoIsdir
	}
	files := s.mountFiles[dir.mountIdx]
	f, exists := files[fullRel]
	if !exists {
		return ErrnoNoent
	}
	if uint64(len(f.data)) <= s.vfsBytes {
		s.vfsBytes -= uint64(len(f.data))
	} else {
		s.vfsBytes = 0
	}
	delete(files, fullRel)
	return ErrnoSuccess
}

// PathRename implements WASI path_rename across same-mount or cross-mount directory FDs,
// enforcing path-traversal confinement and RightPathRenameSource / RightPathRenameTarget capabilities.
func (s *Sandbox) PathRename(oldDirFD uint32, oldRelPath string, newDirFD uint32, newRelPath string) Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	srcDir, srcRel, errno := s.resolveRelativeDirTargetLocked(oldDirFD, oldRelPath, RightPathRenameSource)
	if errno != ErrnoSuccess {
		return errno
	}
	dstDir, dstRel, errno := s.resolveRelativeDirTargetLocked(newDirFD, newRelPath, RightPathRenameTarget)
	if errno != ErrnoSuccess {
		return errno
	}

	srcFiles := s.mountFiles[srcDir.mountIdx]
	dstFiles := s.mountFiles[dstDir.mountIdx]
	srcDirs := s.mountDirs[srcDir.mountIdx]
	dstDirs := s.mountDirs[dstDir.mountIdx]

	if hasRegularFileAncestor(dstFiles, dstRel) {
		return ErrnoNotdir
	}

	// Case 1: Renaming a regular file
	if srcFile, isFile := srcFiles[srcRel]; isFile {
		if srcDir.mountIdx == dstDir.mountIdx && srcRel == dstRel {
			return ErrnoSuccess
		}
		if s.isDirPathLocked(dstDir.mountIdx, dstRel) {
			return ErrnoIsdir
		}
		if overwritten, exists := dstFiles[dstRel]; exists {
			if uint64(len(overwritten.data)) <= s.vfsBytes {
				s.vfsBytes -= uint64(len(overwritten.data))
			}
		}
		delete(srcFiles, srcRel)
		registerAncestorDirs(dstDirs, dstRel, s.clockNano)
		srcFile.mtimeNano = s.clockNano
		dstFiles[dstRel] = srcFile

		for _, fdEnt := range s.fds {
			if !fdEnt.isDir && fdEnt.mountIdx == srcDir.mountIdx && fdEnt.relPath == srcRel {
				fdEnt.mountIdx = dstDir.mountIdx
				fdEnt.relPath = dstRel
				fdEnt.guestPath = s.mounts[dstDir.mountIdx].GuestPath + "/" + dstRel
			}
		}
		return ErrnoSuccess
	}

	// Case 2: Renaming a directory subtree
	if s.isDirPathLocked(srcDir.mountIdx, srcRel) {
		if srcDir.mountIdx == dstDir.mountIdx && (srcRel == dstRel || strings.HasPrefix(dstRel, srcRel+"/")) {
			return ErrnoInval
		}
		if _, dstIsFile := dstFiles[dstRel]; dstIsFile {
			return ErrnoNotdir
		}
		if s.isDirPathLocked(dstDir.mountIdx, dstRel) {
			return ErrnoNotempty
		}

		registerAncestorDirs(dstDirs, dstRel, s.clockNano)
		dstDirs[dstRel] = s.clockNano

		srcPrefix := srcRel + "/"
		for dPath, mtime := range srcDirs {
			if dPath == srcRel {
				delete(srcDirs, dPath)
			} else if strings.HasPrefix(dPath, srcPrefix) {
				suffix := strings.TrimPrefix(dPath, srcPrefix)
				delete(srcDirs, dPath)
				dstDirs[dstRel+"/"+suffix] = mtime
			}
		}
		for fPath, vf := range srcFiles {
			if strings.HasPrefix(fPath, srcPrefix) {
				suffix := strings.TrimPrefix(fPath, srcPrefix)
				delete(srcFiles, fPath)
				vf.mtimeNano = s.clockNano
				dstFiles[dstRel+"/"+suffix] = vf
			}
		}
		for _, fdEnt := range s.fds {
			if fdEnt.mountIdx == srcDir.mountIdx {
				if fdEnt.relPath == srcRel {
					fdEnt.mountIdx = dstDir.mountIdx
					fdEnt.relPath = dstRel
					fdEnt.guestPath = s.mounts[dstDir.mountIdx].GuestPath + "/" + dstRel
				} else if strings.HasPrefix(fdEnt.relPath, srcPrefix) {
					suffix := strings.TrimPrefix(fdEnt.relPath, srcPrefix)
					fdEnt.mountIdx = dstDir.mountIdx
					fdEnt.relPath = dstRel + "/" + suffix
					fdEnt.guestPath = s.mounts[dstDir.mountIdx].GuestPath + "/" + fdEnt.relPath
				}
			}
		}
		return ErrnoSuccess
	}

	return ErrnoNoent
}

// FDReaddir implements WASI fd_readdir, returning deterministic lexicographically sorted entries
// starting from resume cookie (0 = beginning; entry.Cookie = resume after entry).
func (s *Sandbox) FDReaddir(dirFD uint32, cookie uint64, maxEntries int) ([]Dirent, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, ok := s.fds[dirFD]
	if !ok || !dir.isDir {
		return nil, ErrnoBadf
	}
	if (dir.rights & RightFDReaddir) == 0 {
		return nil, ErrnoNotcapable
	}

	prefix := ""
	if dir.relPath != "" {
		prefix = dir.relPath + "/"
	}

	childMap := make(map[string]Dirent)
	for dPath := range s.mountDirs[dir.mountIdx] {
		if dPath == "" || dPath == dir.relPath {
			continue
		}
		if prefix != "" && !strings.HasPrefix(dPath, prefix) {
			continue
		}
		rem := strings.TrimPrefix(dPath, prefix)
		firstSeg := rem
		if slash := strings.IndexByte(rem, '/'); slash >= 0 {
			firstSeg = rem[:slash]
		}
		if firstSeg != "" {
			childMap[firstSeg] = Dirent{
				Name:     firstSeg,
				Filetype: FiletypeDirectory,
				Size:     0,
			}
		}
	}

	for fPath, vf := range s.mountFiles[dir.mountIdx] {
		if prefix != "" && !strings.HasPrefix(fPath, prefix) {
			continue
		}
		rem := strings.TrimPrefix(fPath, prefix)
		if slash := strings.IndexByte(rem, '/'); slash >= 0 {
			dirSeg := rem[:slash]
			if dirSeg != "" {
				childMap[dirSeg] = Dirent{
					Name:     dirSeg,
					Filetype: FiletypeDirectory,
					Size:     0,
				}
			}
		} else if rem != "" {
			childMap[rem] = Dirent{
				Name:     rem,
				Filetype: FiletypeRegularFile,
				Size:     uint64(len(vf.data)),
			}
		}
	}

	names := make([]string, 0, len(childMap))
	for name := range childMap {
		names = append(names, name)
	}
	sort.Strings(names)

	all := make([]Dirent, len(names))
	for i, name := range names {
		ent := childMap[name]
		ent.Cookie = uint64(i + 1)
		all[i] = ent
	}

	if cookie >= uint64(len(all)) {
		return nil, ErrnoSuccess
	}
	out := all[cookie:]
	if maxEntries > 0 && len(out) > maxEntries {
		out = out[:maxEntries]
	}
	res := make([]Dirent, len(out))
	copy(res, out)
	return res, ErrnoSuccess
}

// FDFilestatGet implements WASI fd_filestat_get on an open file, directory, or standard stream FD.
func (s *Sandbox) FDFilestatGet(fd uint32) (Filestat, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.fds[fd]
	if !ok {
		return Filestat{}, ErrnoBadf
	}
	if (entry.rights & RightFDFilestatGet) == 0 {
		return Filestat{}, ErrnoNotcapable
	}
	if fd <= 2 {
		var sz uint64
		if fd == 1 {
			sz = uint64(s.stdout.Len())
		} else if fd == 2 {
			sz = uint64(s.stderr.Len())
		}
		return Filestat{
			Filetype:  FiletypeCharacterDev,
			Size:      sz,
			MtimeNano: s.clockNano,
		}, ErrnoSuccess
	}
	if entry.isDir {
		mtime := s.mountDirs[entry.mountIdx][entry.relPath]
		if mtime == 0 {
			mtime = s.mountDirs[entry.mountIdx][""]
		}
		return Filestat{
			Filetype:  FiletypeDirectory,
			Size:      0,
			MtimeNano: mtime,
		}, ErrnoSuccess
	}
	vf, exists := s.mountFiles[entry.mountIdx][entry.relPath]
	if !exists {
		return Filestat{}, ErrnoNoent
	}
	return Filestat{
		Filetype:  FiletypeRegularFile,
		Size:      uint64(len(vf.data)),
		MtimeNano: vf.mtimeNano,
	}, ErrnoSuccess
}

// PathFilestatGet implements WASI path_filestat_get relative to dirFD.
func (s *Sandbox) PathFilestatGet(dirFD uint32, relPath string) (Filestat, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, fullRel, errno := s.resolveRelativeDirTargetLocked(dirFD, relPath, RightFDFilestatGet)
	if errno != ErrnoSuccess {
		return Filestat{}, errno
	}
	if vf, exists := s.mountFiles[dir.mountIdx][fullRel]; exists {
		return Filestat{
			Filetype:  FiletypeRegularFile,
			Size:      uint64(len(vf.data)),
			MtimeNano: vf.mtimeNano,
		}, ErrnoSuccess
	}
	if s.isDirPathLocked(dir.mountIdx, fullRel) {
		mtime := s.mountDirs[dir.mountIdx][fullRel]
		if mtime == 0 {
			mtime = s.mountDirs[dir.mountIdx][""]
		}
		return Filestat{
			Filetype:  FiletypeDirectory,
			Size:      0,
			MtimeNano: mtime,
		}, ErrnoSuccess
	}
	return Filestat{}, ErrnoNoent
}

// FDPread implements WASI fd_pread: reads up to maxBytes from explicit offset without mutating the FD seek cursor.
func (s *Sandbox) FDPread(fd uint32, maxBytes int, offset uint64) ([]byte, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.fds[fd]
	if !ok || entry.isDir || fd <= 2 {
		return nil, ErrnoBadf
	}
	if (entry.rights & RightFDRead) == 0 {
		return nil, ErrnoNotcapable
	}
	if maxBytes <= 0 {
		return nil, ErrnoSuccess
	}
	vf, exists := s.mountFiles[entry.mountIdx][entry.relPath]
	if !exists {
		return nil, ErrnoBadf
	}
	if offset >= uint64(len(vf.data)) {
		return nil, ErrnoSuccess
	}
	rem := uint64(len(vf.data)) - offset
	if rem > uint64(maxBytes) {
		rem = uint64(maxBytes)
	}
	out := make([]byte, int(rem))
	copy(out, vf.data[int(offset):int(offset+rem)])
	return out, ErrnoSuccess
}

// FDPwrite implements WASI fd_pwrite: writes data at explicit offset without mutating the FD seek cursor,
// enforcing MaxVFSBytes quota before allocation.
func (s *Sandbox) FDPwrite(fd uint32, data []byte, offset uint64) (int, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.fds[fd]
	if !ok || entry.isDir || fd <= 2 {
		return 0, ErrnoBadf
	}
	if (entry.rights & RightFDWrite) == 0 {
		return 0, ErrnoNotcapable
	}
	vf, exists := s.mountFiles[entry.mountIdx][entry.relPath]
	if !exists {
		return 0, ErrnoBadf
	}
	// Guard integer overflow and quota before allocating
	end64 := offset + uint64(len(data))
	if end64 < offset || end64 > uint64(1<<30) {
		return 0, ErrnoNospec
	}
	if end64 > uint64(len(vf.data)) {
		delta := end64 - uint64(len(vf.data))
		if s.maxVFSBytes > 0 && s.vfsBytes+delta > s.maxVFSBytes {
			return 0, ErrnoNospec
		}
		grown := make([]byte, int(end64))
		copy(grown, vf.data)
		vf.data = grown
		s.vfsBytes += delta
	}
	copy(vf.data[int(offset):int(end64)], data)
	vf.mtimeNano = s.clockNano
	return len(data), ErrnoSuccess
}

// FDPreadIovs implements the linear-memory WASI `fd_pread(fd, iovs_ptr, iovs_len, offset, nread_ptr)` ABI
// without mutating the file descriptor's seek cursor.
func (s *Sandbox) FDPreadIovs(mem []byte, fd, iovsPtr, iovsLen uint32, offset uint64, nreadPtr uint32) Errno {
	if uint64(nreadPtr)+4 > uint64(len(mem)) || uint64(iovsPtr)+uint64(iovsLen)*8 > uint64(len(mem)) {
		return ErrnoFault
	}
	var totalCap int
	for i := uint32(0); i < iovsLen; i++ {
		off := iovsPtr + i*8
		bufPtr := binary.LittleEndian.Uint32(mem[off : off+4])
		bufLen := binary.LittleEndian.Uint32(mem[off+4 : off+8])
		if uint64(bufPtr)+uint64(bufLen) > uint64(len(mem)) {
			return ErrnoFault
		}
		totalCap += int(bufLen)
	}
	readBytes, errno := s.FDPread(fd, totalCap, offset)
	if errno != ErrnoSuccess {
		return errno
	}
	remaining := readBytes
	for i := uint32(0); i < iovsLen && len(remaining) > 0; i++ {
		off := iovsPtr + i*8
		bufPtr := binary.LittleEndian.Uint32(mem[off : off+4])
		bufLen := binary.LittleEndian.Uint32(mem[off+4 : off+8])
		chunk := int(bufLen)
		if chunk > len(remaining) {
			chunk = len(remaining)
		}
		copy(mem[bufPtr:bufPtr+uint32(chunk)], remaining[:chunk])
		remaining = remaining[chunk:]
	}
	binary.LittleEndian.PutUint32(mem[nreadPtr:nreadPtr+4], uint32(len(readBytes)))
	return ErrnoSuccess
}

// FDPwriteIovs implements the linear-memory WASI `fd_pwrite(fd, iovs_ptr, iovs_len, offset, nwritten_ptr)` ABI
// without mutating the file descriptor's seek cursor.
func (s *Sandbox) FDPwriteIovs(mem []byte, fd, iovsPtr, iovsLen uint32, offset uint64, nwrittenPtr uint32) Errno {
	if uint64(nwrittenPtr)+4 > uint64(len(mem)) || uint64(iovsPtr)+uint64(iovsLen)*8 > uint64(len(mem)) {
		return ErrnoFault
	}
	var combined bytes.Buffer
	for i := uint32(0); i < iovsLen; i++ {
		off := iovsPtr + i*8
		bufPtr := binary.LittleEndian.Uint32(mem[off : off+4])
		bufLen := binary.LittleEndian.Uint32(mem[off+4 : off+8])
		if uint64(bufPtr)+uint64(bufLen) > uint64(len(mem)) {
			return ErrnoFault
		}
		combined.Write(mem[bufPtr : bufPtr+bufLen])
	}
	n, errno := s.FDPwrite(fd, combined.Bytes(), offset)
	if errno != ErrnoSuccess {
		return errno
	}
	binary.LittleEndian.PutUint32(mem[nwrittenPtr:nwrittenPtr+4], uint32(n))
	return ErrnoSuccess
}

func vfsMerkleCombine(left, right [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("rawgo-wasi-vfs-node-v1\x00"))
	h.Write(left[:])
	h.Write(right[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// StateDigest computes a canonical deterministic Merkle SHA-256 commitment over all VFS mounts,
// directory/file paths, entry types, file contents, stdout, and stderr.
func (s *Sandbox) StateDigest() [32]byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	type vfsRecord struct {
		fullPath string
		isDir    bool
		data     []byte
	}
	var records []vfsRecord

	for mi, m := range s.mounts {
		root := strings.TrimRight(m.GuestPath, "/")
		if root == "" {
			root = "/"
		}
		dirSet := make(map[string]bool)
		for dPath := range s.mountDirs[mi] {
			dirSet[dPath] = true
		}
		for fPath := range s.mountFiles[mi] {
			cur := path.Dir(fPath)
			for cur != "." && cur != "/" && cur != "" {
				dirSet[cur] = true
				cur = path.Dir(cur)
			}
		}

		for dPath := range dirSet {
			full := root
			if dPath != "" {
				if root == "/" {
					full = "/" + dPath
				} else {
					full = root + "/" + dPath
				}
			}
			records = append(records, vfsRecord{fullPath: full, isDir: true})
		}
		for fPath, vf := range s.mountFiles[mi] {
			full := root + "/" + fPath
			if root == "/" {
				full = "/" + fPath
			}
			records = append(records, vfsRecord{fullPath: full, isDir: false, data: vf.data})
		}
	}

	sort.Slice(records, func(i, j int) bool {
		if records[i].fullPath != records[j].fullPath {
			return records[i].fullPath < records[j].fullPath
		}
		return records[i].isDir && !records[j].isDir
	})

	var leaves [][32]byte
	var b8 [8]byte
	for _, rec := range records {
		h := sha256.New()
		if rec.isDir {
			h.Write([]byte("dir\x00"))
			h.Write([]byte(rec.fullPath))
		} else {
			h.Write([]byte("file\x00"))
			h.Write([]byte(rec.fullPath))
			h.Write([]byte{0})
			binary.BigEndian.PutUint64(b8[:], uint64(len(rec.data)))
			h.Write(b8[:])
			h.Write(rec.data)
		}
		var leaf [32]byte
		copy(leaf[:], h.Sum(nil))
		leaves = append(leaves, leaf)
	}

	var vfsRoot [32]byte
	if len(leaves) == 0 {
		vfsRoot = sha256.Sum256([]byte("rawgo-wasi-vfs-empty-v1"))
	} else {
		cur := leaves
		for len(cur) > 1 {
			if len(cur)%2 == 1 {
				cur = append(cur, cur[len(cur)-1])
			}
			next := make([][32]byte, len(cur)/2)
			for i := 0; i < len(cur); i += 2 {
				next[i/2] = vfsMerkleCombine(cur[i], cur[i+1])
			}
			cur = next
		}
		vfsRoot = cur[0]
	}

	stdoutHash := sha256.Sum256(append([]byte("stdout\x00"), s.stdout.Bytes()...))
	stderrHash := sha256.Sum256(append([]byte("stderr\x00"), s.stderr.Bytes()...))

	finalH := sha256.New()
	finalH.Write([]byte("rawgo-wasi-state-merkle-v1\x00"))
	finalH.Write(vfsRoot[:])
	finalH.Write(stdoutHash[:])
	finalH.Write(stderrHash[:])
	var digest [32]byte
	copy(digest[:], finalH.Sum(nil))
	return digest
}
