package profiles

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/deploy"
)

var (
	ErrArchiveUnsafe        = errors.New("profiles: unsafe archive entry or traversal detected")
	ErrArchiveLimitExceeded = errors.New("profiles: archive exceeds maximum extracted size or file count")
	ErrBuildFailed          = errors.New("profiles: isolated build command failed")
)

const (
	MaxArchiveFiles            = 4096
	MaxArchiveSingleFileBytes  = 128 << 20 // 128 MiB
	MaxArchiveTotalExtractByte = 512 << 20 // 512 MiB
	MaxBuildLogBytes           = 256 << 10 // 256 KiB
)

// BuildInput specifies the inputs for an isolated, reproducible framework artifact build.
type BuildInput struct {
	OrgID            string
	ProjectID        string
	Service          domain.Service
	SourceDir        string
	SourceBranch     string
	SourceCommit     string
	TargetOS         string
	TargetArch       string
	AppSchemaVersion int
	MinSchemaVersion int
	ExtraEnv         map[string]string
	LayerStore       *deploy.LayerStore
	ArchiveDir       string
	WorkBaseDir      string
	BuilderID        string
	SigningKeyID     string
	SigningKey       ed25519.PrivateKey
	HostReport       HostEnvironmentReport
	RequestedBy      string
	Timeout          time.Duration
	LogSink          func(step, message string)
}

// BuildResult returns the attested domain.Artifact, deterministic bundle files, and scrubbed build logs.
type BuildResult struct {
	Artifact  domain.Artifact
	Files     map[string][]byte
	BuildLogs []string
}

// ExecuteIsolatedBuild stages source into an isolated 0700 work directory, runs the profile's
// build command in a dedicated process group with sanitized environment variables, records
// lockfile/dependency provenance, builds W3C SRI + OCI layers, and signs an Ed25519 attestation.
func ExecuteIsolatedBuild(ctx context.Context, in BuildInput) (BuildResult, error) {
	t0 := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if in.LayerStore == nil {
		return BuildResult{}, errors.New("profiles: LayerStore is required for artifact build")
	}
	if len(in.SigningKey) != ed25519.PrivateKeySize {
		return BuildResult{}, errors.New("profiles: Ed25519 SigningKey is required for artifact attestation")
	}

	targetOS := strings.TrimSpace(in.TargetOS)
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	targetArch := strings.TrimSpace(in.TargetArch)
	if targetArch == "" {
		targetArch = runtime.GOARCH
	}

	contract, err := ValidateServiceProfile(in.Service, in.HostReport.HostCapabilities)
	if err != nil {
		return BuildResult{}, err
	}
	prof := contract.BaseProfile
	if in.AppSchemaVersion > 0 {
		prof.AppSchemaVersion = in.AppSchemaVersion
	}
	if in.MinSchemaVersion > 0 {
		prof.MinSchemaVersion = in.MinSchemaVersion
	}
	if prof.Metadata == nil {
		prof.Metadata = make(map[string]string)
	}

	// Verify host runtime/source qualification for this target framework
	qual, foundQual := findQualification(in.HostReport, in.Service.Framework)
	if foundQual && !qual.QualifiedToExecute {
		return BuildResult{}, fmt.Errorf("%w: %s (%s)", ErrPrerequisiteUnavailable, in.Service.Framework, strings.Join(qual.MissingPrerequisites, "; "))
	}
	// Keep prof.Metadata["runtime_binary"] portable (e.g. "node", "python3", "php") for target Linux hosts & exports;
	// record the builder host's concrete resolved binary path separately for build provenance.
	if rtBin := strings.TrimSpace(prof.Metadata["runtime_binary"]); rtBin != "" && foundQual {
		if absBin := strings.TrimSpace(qual.DetectedBinaries[rtBin]); absBin != "" {
			prof.Metadata["builder_runtime_path"] = absBin
		}
	}

	workBase := strings.TrimSpace(in.WorkBaseDir)
	if workBase == "" {
		workBase = os.TempDir()
	}
	if err := os.MkdirAll(workBase, 0o700); err != nil {
		return BuildResult{}, err
	}
	cacheRoot := filepath.Join(workBase, "toolchain-caches")
	for _, d := range []string{
		filepath.Join(cacheRoot, "gocache"),
		filepath.Join(cacheRoot, "rust-target"),
		filepath.Join(cacheRoot, "cpp-build"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return BuildResult{}, err
		}
	}

	stageParent, err := os.MkdirTemp(workBase, "rf-build-*")
	if err != nil {
		return BuildResult{}, err
	}
	defer func() { _ = os.RemoveAll(stageParent) }()
	if err := os.Chmod(stageParent, 0o700); err != nil {
		return BuildResult{}, err
	}

	isolatedHome := filepath.Join(stageParent, "home")
	isolatedTmp := filepath.Join(stageParent, "tmp")
	srcWorkDir := filepath.Join(stageParent, "workspace")
	for _, d := range []string{isolatedHome, isolatedTmp, srcWorkDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return BuildResult{}, err
		}
	}

	srcRoot := filepath.Clean(strings.TrimSpace(in.SourceDir))
	if sub := strings.TrimSpace(in.Service.RootSubdir); sub != "" {
		cleanSub := filepath.Clean(strings.TrimPrefix(sub, "/"))
		if strings.HasPrefix(cleanSub, "..") {
			return BuildResult{}, fmt.Errorf("%w: invalid root_subdir %q", ErrUnsafeCommandFragment, sub)
		}
		srcRoot = filepath.Join(srcRoot, cleanSub)
	}
	emitLog := func(step, line string) {
		if in.LogSink != nil {
			in.LogSink(step, line)
		}
	}

	emitLog("stage_source", fmt.Sprintf("Staging source tree for %s (%s) into isolated 0700 workspace", contract.DisplayName, prof.Name))
	if err := copySafeSourceTree(srcRoot, srcWorkDir); err != nil {
		return BuildResult{}, err
	}

	var buildLogs []string
	if len(prof.BuildCommand) > 0 {
		if err := ValidateCommandTokens(prof.BuildCommand); err != nil {
			return BuildResult{}, err
		}
		timeout := in.Timeout
		if timeout <= 0 {
			timeout = 480 * time.Second
		}
		bctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		cmdBin := resolveBuildBinary(prof.BuildCommand[0], qual)
		cmd := exec.CommandContext(bctx, cmdBin, prof.BuildCommand[1:]...)
		cmd.Dir = srcWorkDir
		cmd.Env = buildSanitizedEnv(in, qual, isolatedHome, isolatedTmp, cacheRoot, targetOS, targetArch)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error {
			if cmd.Process != nil && cmd.Process.Pid > 0 {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			return nil
		}

		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw

		emitLog("compile", fmt.Sprintf("Running isolated build: %s %s", filepath.Base(cmdBin), strings.Join(prof.BuildCommand[1:], " ")))
		if err := cmd.Start(); err != nil {
			_ = pw.Close()
			_ = pr.Close()
			return BuildResult{}, fmt.Errorf("%w: start %s: %v", ErrBuildFailed, cmdBin, err)
		}
		var sensitiveVals []string
		for k, v := range in.ExtraEnv {
			up := strings.ToUpper(strings.TrimSpace(k))
			if strings.TrimSpace(v) != "" && (strings.Contains(up, "SECRET") || strings.Contains(up, "TOKEN") || strings.Contains(up, "PASSWORD") || strings.Contains(up, "KEY")) {
				sensitiveVals = append(sensitiveVals, v)
			}
		}
		sort.Slice(sensitiveVals, func(i, j int) bool { return len(sensitiveVals[i]) > len(sensitiveVals[j]) })
		scrubBuildLine := func(s string) string {
			out := s
			for _, sv := range sensitiveVals {
				out = strings.ReplaceAll(out, sv, "[REDACTED]")
			}
			return out
		}

		var logMu sync.Mutex
		var totalBytes int
		scanDone := make(chan struct{})
		go func() {
			defer close(scanDone)
			sc := bufio.NewScanner(pr)
			buf := make([]byte, 0, 64*1024)
			sc.Buffer(buf, 256*1024)
			for sc.Scan() {
				line := scrubBuildLine(sc.Text())
				logMu.Lock()
				if totalBytes < MaxBuildLogBytes {
					if totalBytes+len(line) > MaxBuildLogBytes {
						line = line[:MaxBuildLogBytes-totalBytes] + "... [truncated]"
					}
					totalBytes += len(line)
					buildLogs = append(buildLogs, line)
				}
				logMu.Unlock()
				emitLog("compile", line)
			}
		}()

		waitErr := cmd.Wait()
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = pw.Close()
		<-scanDone
		_ = pr.Close()

		if waitErr != nil {
			tail := ""
			if len(buildLogs) > 0 {
				start := max(0, len(buildLogs)-8)
				tail = ": " + strings.Join(buildLogs[start:], " | ")
			}
			return BuildResult{}, fmt.Errorf("%w (%s): %v%s", ErrBuildFailed, prof.Name, waitErr, tail)
		}
	}

	//Capture lockfile digest and declared customer dependencies
	lockName, lockDigest := detectLockfileDigest(srcWorkDir, contract.LockfileCandidates)
	selectedDeps := detectDeclaredDependencies(srcWorkDir, in.Service.SelectedDependencies)

	// When building on one host OS for a different target OS (e.g., macOS builder -> Linux VPS),
	// stage pure-JS first-party runtimes into .rawx_runtime/ so the immutable bundle runs standalone on the remote host.
	if foundQual && qual.SourceRoot != "" && (targetOS != runtime.GOOS || os.Getenv("RAWXFORGE_BUNDLE_RUNTIME") == "1") {
		if err := stageCrossTargetPureRuntime(srcWorkDir, in.Service.Framework, qual.SourceRoot); err != nil {
			return BuildResult{}, err
		}
	}

	// Collect built release files deterministically
	files, totalBytes, err := collectBuiltFiles(srcWorkDir)
	if err != nil {
		return BuildResult{}, err
	}
	epRel := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(prof.Entrypoint, "/")))
	if _, ok := files[epRel]; !ok {
		return BuildResult{}, fmt.Errorf("%w: expected entrypoint %q was not produced by build", ErrBuildFailed, epRel)
	}

	// Compute W3C Subresource Integrity manifest for public assets
	pubFiles := make(map[string][]byte)
	pubPrefix := filepath.ToSlash(strings.Trim(contract.PublicAssetsDir, "/"))
	for rel, content := range files {
		if pubPrefix != "" && strings.HasPrefix(rel, pubPrefix+"/") {
			pubFiles[rel] = content
		} else if strings.HasSuffix(rel, ".js") || strings.HasSuffix(rel, ".mjs") || strings.HasSuffix(rel, ".css") || strings.HasSuffix(rel, ".html") {
			pubFiles[rel] = content
		}
	}
	sriManifest := deploy.BuildSRIManifest(pubFiles)

	// Build deterministic tar.gz archive and verify traversal/bomb-safe extraction
	tarBytes, archiveSHA, err := CreateDeterministicTarGz(files)
	if err != nil {
		return BuildResult{}, err
	}
	var archivePath string
	if strings.TrimSpace(in.ArchiveDir) != "" {
		if err := os.MkdirAll(in.ArchiveDir, 0o700); err != nil {
			return BuildResult{}, err
		}
		archivePath = filepath.Join(in.ArchiveDir, archiveSHA+".tar.gz")
		if err := os.WriteFile(archivePath, tarBytes, 0o600); err != nil {
			return BuildResult{}, err
		}
	}

	// Store OCI layer & manifest in LayerStore
	sourceRev := strings.TrimSpace(in.SourceCommit)
	if sourceRev == "" {
		sourceRev = "local-HEAD"
	}
	annotations := map[string]string{
		"org.rawxforge.framework": contract.Framework,
		"org.rawxforge.profile":   prof.Name,
		"org.rawxforge.commit":    sourceRev,
		"org.rawxforge.branch":    in.SourceBranch,
	}
	if lockName != "" {
		annotations["org.rawxforge.lockfile"] = lockName
		annotations["org.rawxforge.lockfile.sha256"] = lockDigest
	}

	layerDesc, err := in.LayerStore.BuildLayerFromFiles(files, annotations)
	if err != nil {
		return BuildResult{}, err
	}
	imgCfg := deploy.OCIImageConfig{
		OS:           targetOS,
		Architecture: targetArch,
		Entrypoint:   append([]string{prof.Entrypoint}, prof.Args...),
		WorkingDir:   "/app",
		CreatedAt:    time.Now().UTC(),
	}
	artID := newPrefixedID("art")
	manifestDesc, _, err := in.LayerStore.BuildManifest(artID, imgCfg, []deploy.OCIDescriptor{layerDesc}, annotations)
	if err != nil {
		return BuildResult{}, err
	}

	builderID := strings.TrimSpace(in.BuilderID)
	if builderID == "" {
		builderID = "rawxforge-local-builder"
	}
	keyID := strings.TrimSpace(in.SigningKeyID)
	if keyID == "" {
		keyID = "rawxforge-ed25519-v1"
	}
	runtimeVer := contract.RuntimeName
	toolchainVer := ""
	if len(contract.ToolchainBinaries) > 0 && foundQual {
		toolchainVer = qual.DetectedVersions[contract.ToolchainBinaries[0]]
		runtimeVer = toolchainVer
	}

	att, err := deploy.SignArtifactEd25519(deploy.ArtifactAttestation{
		ManifestDigest: manifestDesc.Digest,
		ProfileName:    prof.Name,
		ProfileSchema:  prof.SchemaVersion,
		SourceRevision: sourceRev,
		BuilderID:      builderID,
		BuildInputs: map[string]string{
			"archive_sha256":   archiveSHA,
			"framework":        contract.Framework,
			"lockfile_digest":  lockDigest,
			"target_arch":      targetArch,
			"target_os":        targetOS,
			"toolchain":        toolchainVer,
			"composition_mode": in.Service.CompositionMode,
		},
	}, keyID, in.SigningKey)
	if err != nil {
		return BuildResult{}, err
	}

	durMS := max(int64(1), time.Since(t0).Milliseconds())
	emitLog("attest", fmt.Sprintf("Signed Ed25519 artifact %s (manifest=%s, files=%d, %d ms)", artID, manifestDesc.Digest, len(files), durMS))

	return BuildResult{
		Artifact: domain.Artifact{
			ArtifactID:           artID,
			OrgID:                in.OrgID,
			ProjectID:            in.ProjectID,
			ServiceID:            in.Service.ServiceID,
			Framework:            contract.Framework,
			ProfileName:          prof.Name,
			SourceBranch:         in.SourceBranch,
			SourceCommit:         sourceRev,
			TargetOS:             targetOS,
			TargetArch:           targetArch,
			RuntimeVersion:       runtimeVer,
			ToolchainVersion:     toolchainVer,
			ManifestDigest:       manifestDesc.Digest,
			ArchiveSHA256:        archiveSHA,
			ArchivePath:          archivePath,
			SizeBytes:            totalBytes,
			FileCount:            len(files),
			LockfileName:         lockName,
			LockfileDigest:       lockDigest,
			SelectedDependencies: selectedDeps,
			Annotations:          annotations,
			SRIManifest:          sriManifest,
			ImageConfig:          imgCfg,
			ProfileSnapshot:      prof,
			Attestation:          att,
			BuildDurationMS:      durMS,
			CreatedBy:            in.RequestedBy,
			CreatedAt:            time.Now().UTC(),
		},
		Files:     files,
		BuildLogs: buildLogs,
	}, nil
}

// CreateDeterministicTarGz writes files into a sorted, reproducible gzip-compressed tar archive.
func CreateDeterministicTarGz(files map[string][]byte) ([]byte, string, error) {
	paths := make([]string, 0, len(files))
	for rel := range files {
		clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(rel), "/")))
		if clean == "" || clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
			return nil, "", fmt.Errorf("%w: invalid archive path %q", ErrArchiveUnsafe, rel)
		}
		paths = append(paths, clean)
	}
	sort.Strings(paths)

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, "", err
	}
	gz.ModTime = time.Unix(1700000000, 0).UTC()
	tw := tar.NewWriter(gz)

	fixedTime := time.Unix(1700000000, 0).UTC()
	for _, rel := range paths {
		data := files[rel]
		mode := int64(0o644)
		if strings.HasPrefix(rel, "bin/") || strings.HasSuffix(rel, ".sh") || bytes.HasPrefix(data, []byte("#!")) {
			mode = 0o755
		}
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     rel,
			Size:     int64(len(data)),
			Mode:     mode,
			ModTime:  fixedTime,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, "", err
		}
		if _, err := tw.Write(data); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, "", err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return nil, "", err
	}
	if err := gz.Close(); err != nil {
		return nil, "", err
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

// ExtractVerifiedTarGz verifies SHA-256 integrity (when expectedSHA256 != "") and extracts
// a tar.gz archive into destDir while strictly rejecting zip-slip (`..`), absolute paths,
// symlinks, hardlinks, device nodes, and decompression bombs.
func ExtractVerifiedTarGz(archiveBytes []byte, expectedSHA256, destDir string) (int, error) {
	if expectedSHA256 != "" {
		sum := sha256.Sum256(archiveBytes)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(got, strings.TrimSpace(expectedSHA256)) {
			return 0, fmt.Errorf("%w: archive SHA-256 mismatch (got %s, expected %s)", deploy.ErrDigestMismatch, got, expectedSHA256)
		}
	}
	cleanDest, err := filepath.Abs(filepath.Clean(strings.TrimSpace(destDir)))
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(cleanDest, 0o700); err != nil {
		return 0, err
	}

	gz, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid gzip stream: %v", ErrArchiveUnsafe, err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(io.LimitReader(gz, MaxArchiveTotalExtractByte+1024))
	var totalExtracted int64
	var fileCount int

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fileCount, fmt.Errorf("%w: corrupt tar header: %v", ErrArchiveUnsafe, err)
		}
		rawName := strings.TrimSpace(hdr.Name)
		if rawName == "" || strings.HasPrefix(rawName, "/") || strings.HasPrefix(rawName, "\\") || strings.Contains(rawName, "\\") {
			return fileCount, fmt.Errorf("%w: forbidden absolute or backslash path %q", ErrArchiveUnsafe, hdr.Name)
		}
		for _, seg := range strings.Split(rawName, "/") {
			if seg == ".." {
				return fileCount, fmt.Errorf("%w: parent path traversal in %q", ErrArchiveUnsafe, hdr.Name)
			}
		}
		cleanRel := filepath.Clean(filepath.FromSlash(rawName))
		if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			return fileCount, fmt.Errorf("%w: escaped relative path %q", ErrArchiveUnsafe, hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			targetDir := filepath.Join(cleanDest, cleanRel)
			if err := ensureContainedNoSymlinks(cleanDest, targetDir); err != nil {
				return fileCount, err
			}
			if err := os.MkdirAll(targetDir, 0o750); err != nil {
				return fileCount, err
			}
		case tar.TypeReg, tar.TypeRegA:
			fileCount++
			if fileCount > MaxArchiveFiles {
				return fileCount, fmt.Errorf("%w: file count exceeds %d", ErrArchiveLimitExceeded, MaxArchiveFiles)
			}
			if hdr.Size < 0 || hdr.Size > MaxArchiveSingleFileBytes {
				return fileCount, fmt.Errorf("%w: entry %q size %d exceeds limit", ErrArchiveLimitExceeded, hdr.Name, hdr.Size)
			}
			totalExtracted += hdr.Size
			if totalExtracted > MaxArchiveTotalExtractByte {
				return fileCount, fmt.Errorf("%w: total extracted bytes exceed %d", ErrArchiveLimitExceeded, MaxArchiveTotalExtractByte)
			}
			targetFile := filepath.Join(cleanDest, cleanRel)
			if err := ensureContainedNoSymlinks(cleanDest, filepath.Dir(targetFile)); err != nil {
				return fileCount, err
			}
			if err := os.MkdirAll(filepath.Dir(targetFile), 0o750); err != nil {
				return fileCount, err
			}
			if err := ensureContainedNoSymlinks(cleanDest, targetFile); err != nil {
				return fileCount, err
			}
			perm := os.FileMode(0o640)
			if hdr.Mode&0o111 != 0 {
				perm = 0o750
			}
			f, err := os.OpenFile(targetFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return fileCount, err
			}
			written, copyErr := io.Copy(f, io.LimitReader(tr, hdr.Size+1))
			closeErr := f.Close()
			if copyErr != nil {
				return fileCount, copyErr
			}
			if closeErr != nil {
				return fileCount, closeErr
			}
			if written != hdr.Size {
				return fileCount, fmt.Errorf("%w: truncated or oversized tar stream for %q", ErrArchiveUnsafe, hdr.Name)
			}
		case tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return fileCount, fmt.Errorf("%w: forbidden tar entry type %d (%q)", ErrArchiveUnsafe, hdr.Typeflag, hdr.Name)
		default:
			// Ignore PAX metadata headers (TypeXHeader / TypeXGlobalHeader), reject anything else
			if hdr.Typeflag != tar.TypeXHeader && hdr.Typeflag != tar.TypeXGlobalHeader {
				return fileCount, fmt.Errorf("%w: unsupported tar entry type %d (%q)", ErrArchiveUnsafe, hdr.Typeflag, hdr.Name)
			}
		}
	}
	return fileCount, nil
}

func ensureContainedNoSymlinks(rootAbs, candidateAbs string) error {
	rel, err := filepath.Rel(rootAbs, candidateAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: path %q escapes %q", ErrArchiveUnsafe, candidateAbs, rootAbs)
	}
	if rel == "." {
		return nil
	}
	cur := rootAbs
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink traversal rejected at %q", ErrArchiveUnsafe, cur)
		}
	}
	return nil
}

func copySafeSourceTree(srcDir, dstDir string) error {
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return err
	}
	st, err := os.Stat(absSrc)
	if err != nil || !st.IsDir() {
		return fmt.Errorf("profiles: source directory %q does not exist", srcDir)
	}
	return filepath.WalkDir(absSrc, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absSrc, p)
		if err != nil || rel == "." {
			return err
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == "target" || name == "__pycache__") {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: source repository contains forbidden symlink %q", ErrArchiveUnsafe, rel)
		}
		destPath := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(destPath, 0o750)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > MaxArchiveSingleFileBytes {
			return fmt.Errorf("%w: source file %q exceeds size limit", ErrArchiveLimitExceeded, rel)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		perm := os.FileMode(0o640)
		if info.Mode()&0o111 != 0 {
			perm = 0o750
		}
		return os.WriteFile(destPath, raw, perm)
	})
}

func collectBuiltFiles(workDir string) (map[string][]byte, int64, error) {
	files := make(map[string][]byte)
	var total int64
	err := filepath.WalkDir(workDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(workDir, p)
		if err != nil || rel == "." {
			return err
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == "__pycache__" || name == "target" || name == "rust-target" || name == "cpp-build") {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: build output produced forbidden symlink %q", ErrArchiveUnsafe, rel)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		total += int64(len(raw))
		if total > MaxArchiveTotalExtractByte {
			return fmt.Errorf("%w: built output exceeds %d bytes", ErrArchiveLimitExceeded, MaxArchiveTotalExtractByte)
		}
		files[filepath.ToSlash(rel)] = raw
		return nil
	})
	return files, total, err
}

func findQualification(rep HostEnvironmentReport, fw string) (FrameworkQualificationStatus, bool) {
	for _, q := range rep.Frameworks {
		if strings.EqualFold(q.Framework, fw) {
			return q, true
		}
	}
	return FrameworkQualificationStatus{}, false
}

func resolveBuildBinary(argv0 string, qual FrameworkQualificationStatus) string {
	if p, ok := qual.DetectedBinaries[argv0]; ok && p != "" {
		return p
	}
	if p := findExecutable(argv0, "/usr/local/opt/php@8.4/bin/"+argv0, "/usr/local/bin/"+argv0, "/usr/bin/"+argv0, "/bin/"+argv0); p != "" {
		return p
	}
	return argv0
}

func buildSanitizedEnv(in BuildInput, qual FrameworkQualificationStatus, homeDir, tmpDir, cacheRoot, targetOS, targetArch string) []string {
	pathDirs := []string{
		"/usr/local/opt/php@8.4/bin",
		"/usr/local/opt/php@8.4/sbin",
		"/Library/Frameworks/Python.framework/Versions/3.12/bin",
		"/usr/local/cargo/bin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	}
	goCacheDir := filepath.Join(cacheRoot, "gocache")
	if envGoCache := strings.TrimSpace(os.Getenv("GOCACHE")); envGoCache != "" {
		goCacheDir = envGoCache
	} else if uCache, uerr := os.UserCacheDir(); uerr == nil {
		cand := filepath.Join(uCache, "go-build")
		if st, serr := os.Stat(cand); serr == nil && st.IsDir() {
			goCacheDir = cand
		}
	}
	envMap := map[string]string{
		"PATH":                    strings.Join(pathDirs, string(os.PathListSeparator)),
		"HOME":                    homeDir,
		"TMPDIR":                  tmpDir,
		"LANG":                    "en_US.UTF-8",
		"LC_ALL":                  "en_US.UTF-8",
		"CI":                      "true",
		"GIT_TERMINAL_PROMPT":     "0",
		"GOCACHE":                 goCacheDir,
		"CGO_ENABLED":             "0",
		"GOWORK":                  "off",
		"GOPROXY":                 "off",
		"GOSUMDB":                 "off",
		"GOTOOLCHAIN":             "local",
		"GOOS":                    targetOS,
		"GOARCH":                  targetArch,
		"CARGO_TARGET_DIR":        filepath.Join(cacheRoot, "rust-target"),
		"RAWCPP_ISOLATED_BUILD":   filepath.Join(cacheRoot, "cpp-build"),
		"PYTHONDONTWRITEBYTECODE": "1",
		"NODE_ENV":                "production",
	}
	if rustupHome := strings.TrimSpace(os.Getenv("RUSTUP_HOME")); rustupHome != "" {
		envMap["RUSTUP_HOME"] = rustupHome
	} else if st, err := os.Stat("/usr/local/rustup"); err == nil && st.IsDir() {
		envMap["RUSTUP_HOME"] = "/usr/local/rustup"
	}
	if cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME")); cargoHome != "" {
		envMap["CARGO_HOME"] = cargoHome
	} else if st, err := os.Stat("/usr/local/cargo"); err == nil && st.IsDir() {
		envMap["CARGO_HOME"] = "/usr/local/cargo"
	}
	if qual.SourceRoot != "" {
		envMap["FRAMEWORK_SOURCE_ROOT"] = qual.SourceRoot
		switch in.Service.Framework {
		case domain.FrameworkNexosJS:
			envMap["NEXOSJS_ROOT"] = qual.SourceRoot
			envMap["NODE_PATH"] = filepath.Join(filepath.Dir(qual.SourceRoot), "node_modules")
		case domain.FrameworkRawNode:
			envMap["RAWNODE_ROOT"] = qual.SourceRoot
		case domain.FrameworkRawGo:
			envMap["RAWGO_ROOT"] = qual.SourceRoot
		case domain.FrameworkRawPy:
			envMap["RAWPY_ROOT"] = qual.SourceRoot
		case domain.FrameworkRawPHP:
			envMap["RAWPHP_ROOT"] = qual.SourceRoot
		case domain.FrameworkRawPress:
			envMap["RAWPRESS_SOURCE_ROOT"] = qual.SourceRoot
		case domain.FrameworkRawRust:
			envMap["RAWRUST_ROOT"] = qual.SourceRoot
		case domain.FrameworkRawCPP:
			envMap["RAWCPP_ROOT"] = qual.SourceRoot
			if cxxBin := strings.TrimSpace(qual.DetectedBinaries["clang++"]); cxxBin != "" {
				envMap["CXX"] = cxxBin
			}
		}
	}
	for k, v := range in.ExtraEnv {
		up := strings.ToUpper(strings.TrimSpace(k))
		if strings.HasPrefix(up, "SSH_") || strings.HasPrefix(up, "GIT_ASKPASS") || strings.Contains(up, "GITHUB_TOKEN") {
			continue
		}
		envMap[k] = v
	}
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func detectLockfileDigest(workDir string, candidates []string) (string, string) {
	for _, cand := range candidates {
		p := filepath.Join(workDir, filepath.FromSlash(cand))
		if raw, err := os.ReadFile(p); err == nil {
			sum := sha256.Sum256(raw)
			return cand, hex.EncodeToString(sum[:])
		}
	}
	return "", ""
}

func detectDeclaredDependencies(workDir string, explicit map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range explicit {
		out[k] = v
	}
	if raw, err := os.ReadFile(filepath.Join(workDir, "package.json")); err == nil {
		var pkg struct {
			Dependencies map[string]string `json:"dependencies"`
		}
		if json.Unmarshal(raw, &pkg) == nil {
			for k, v := range pkg.Dependencies {
				out["npm:"+k] = v
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(workDir, "composer.json")); err == nil {
		var comp struct {
			Require map[string]string `json:"require"`
		}
		if json.Unmarshal(raw, &comp) == nil {
			for k, v := range comp.Require {
				if k != "php" {
					out["composer:"+k] = v
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func newPrefixedID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func stageCrossTargetPureRuntime(workDir, framework, sourceRoot string) error {
	copyCleanSubtree := func(src, dst string) error {
		st, err := os.Stat(src)
		if err != nil || !st.IsDir() {
			return nil
		}
		return filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			rel, rerr := filepath.Rel(src, p)
			if rerr != nil || rel == "." {
				return rerr
			}
			name := d.Name()
			if d.IsDir() && (name == ".git" || name == ".bin" || name == "__pycache__" || name == "test" || name == "tests" || name == "examples" || name == "docs") {
				return filepath.SkipDir
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			target := filepath.Join(dst, rel)
			if d.IsDir() {
				return os.MkdirAll(target, 0o750)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			return os.WriteFile(target, raw, 0o640)
		})
	}

	switch strings.ToLower(strings.TrimSpace(framework)) {
	case domain.FrameworkNexosJS:
		rtRoot := filepath.Join(workDir, ".rawx_runtime", "nexosjs")
		if err := copyCleanSubtree(sourceRoot, filepath.Join(rtRoot, "source")); err != nil {
			return err
		}
		siblingNM := filepath.Join(filepath.Dir(sourceRoot), "node_modules")
		return copyCleanSubtree(siblingNM, filepath.Join(rtRoot, "node_modules"))

	case domain.FrameworkRawNode:
		rtRoot := filepath.Join(workDir, ".rawx_runtime", "rawnode")
		if err := copyCleanSubtree(filepath.Join(sourceRoot, "http", "package"), filepath.Join(rtRoot, "primitives", "http", "package")); err != nil {
			return err
		}
		siblingMVC := filepath.Join(filepath.Dir(sourceRoot), "rawnode-mvc")
		if rawPkg, err := os.ReadFile(filepath.Join(siblingMVC, "package.json")); err == nil {
			if mkErr := os.MkdirAll(filepath.Join(rtRoot, "rawnode-mvc"), 0o750); mkErr != nil {
				return mkErr
			}
			if werr := os.WriteFile(filepath.Join(rtRoot, "rawnode-mvc", "package.json"), rawPkg, 0o640); werr != nil {
				return werr
			}
		}
		return copyCleanSubtree(filepath.Join(siblingMVC, "src"), filepath.Join(rtRoot, "rawnode-mvc", "src"))

	case domain.FrameworkRawPy:
		rtRoot := filepath.Join(workDir, ".rawx_runtime", "rawpy")
		for _, pkg := range []string{"rawpy-http", "rawpy-ws", "rawpy-mvc"} {
			srcSub := filepath.Join(sourceRoot, "packages", pkg, "src")
			if st, serr := os.Stat(srcSub); serr == nil && st.IsDir() {
				if cerr := copyCleanSubtree(srcSub, filepath.Join(rtRoot, "packages", pkg, "src")); cerr != nil {
					return cerr
				}
			}
		}
		return nil

	case domain.FrameworkRawPHP:
		rtRoot := filepath.Join(workDir, ".rawx_runtime", "rawphp")
		for _, pkg := range []string{"validation", "mvc", "http-server"} {
			pkgSrc := filepath.Join(sourceRoot, "packages", pkg)
			pkgDst := filepath.Join(rtRoot, "packages", pkg)
			if raw, err := os.ReadFile(filepath.Join(pkgSrc, "autoload.php")); err == nil {
				if mkErr := os.MkdirAll(pkgDst, 0o750); mkErr != nil {
					return mkErr
				}
				if werr := os.WriteFile(filepath.Join(pkgDst, "autoload.php"), raw, 0o640); werr != nil {
					return werr
				}
			}
			if err := copyCleanSubtree(filepath.Join(pkgSrc, "src"), filepath.Join(pkgDst, "src")); err != nil {
				return err
			}
		}
		return nil

	case domain.FrameworkRawPress:
		rtRoot := filepath.Join(workDir, ".rawx_runtime", "rawpress")
		if raw, err := os.ReadFile(filepath.Join(sourceRoot, "wp-includes", "version.php")); err == nil {
			_ = os.MkdirAll(filepath.Join(rtRoot, "wp-includes"), 0o750)
			_ = os.WriteFile(filepath.Join(rtRoot, "wp-includes", "version.php"), raw, 0o640)
		}
		if raw, err := os.ReadFile(filepath.Join(sourceRoot, "wp-content", "plugins", "rawpress", "rawpress.php")); err == nil {
			_ = os.MkdirAll(filepath.Join(rtRoot, "wp-content", "plugins", "rawpress"), 0o750)
			_ = os.WriteFile(filepath.Join(rtRoot, "wp-content", "plugins", "rawpress", "rawpress.php"), raw, 0o640)
		} else if raw, err2 := os.ReadFile(filepath.Join(sourceRoot, "bootstrap", "app.php")); err2 == nil {
			_ = os.MkdirAll(filepath.Join(rtRoot, "bootstrap"), 0o750)
			_ = os.WriteFile(filepath.Join(rtRoot, "bootstrap", "app.php"), raw, 0o640)
		}
		return nil
	}
	return nil
}
