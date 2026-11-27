package assets

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type managedDirMarker struct {
	ManagedBy     string `json:"managed_by"`
	SchemaVersion string `json:"schema_version"`
}

type sourceFileSnapshot struct {
	logicalPath string
	source      *Source
	rawBytes    []byte
	rawHash     [32]byte
	size        int64
	modTime     time.Time
	hasModTime  bool
	contentType string
	scanned     scannedReferences
	resolvedMap map[string]resolvedTarget // rawSpec -> resolvedTarget
}

type resolvedTarget struct {
	logicalTarget string
	suffix        string
	isCSS         bool
}

// Prepare executes the reproducible Go-native asset preparation workflow.
// It validates sources, parses and rewrites ES module and CSS references in dependency order,
// computes content-derived fingerprints, HTTP ETags, and W3C SRI digests, optionally precompresses
// sidecars (.gz, .zz), verifies source immutability during the run, and stages outputs crash-safely.
func Prepare(ctx context.Context, cfg PrepareConfig) (*PrepareResult, error) {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sources, err := resolvePrepareSources(cfg)
	if err != nil {
		return nil, err
	}

	fpLen := cfg.FingerprintHexLen
	if fpLen == 0 {
		fpLen = DefaultFingerprintHexLen
	}
	if fpLen < 12 || fpLen > 64 || fpLen%2 != 0 {
		return nil, fmt.Errorf("%w: FingerprintHexLen must be an even integer between 12 and 64 (got %d)", ErrInvalidConfig, fpLen)
	}

	sriAlg := cfg.SRIAlgorithm
	if sriAlg == "" {
		sriAlg = SRISHA256
	}
	if sriAlg != SRISHA256 && sriAlg != SRISHA384 && sriAlg != SRISHA256And384 {
		return nil, fmt.Errorf("%w: unsupported SRIAlgorithm %q", ErrInvalidConfig, sriAlg)
	}

	urlPrefix := NormalizeURLPrefix(cfg.URLPrefix)
	maxFileBytes := cfg.MaxFileBytes
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultMaxTransformAssetBytes
	}
	maxFiles := cfg.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFilesPerPrepare
	}
	minCompress := cfg.MinCompressBytes
	if minCompress <= 0 {
		minCompress = 256
	}

	var absOutputDir string
	if strings.TrimSpace(cfg.OutputDir) != "" {
		absOutputDir, err = validateAndPrepareOutputDir(cfg.OutputDir, sources)
		if err != nil {
			return nil, err
		}
	}

	// Step 1: Enumerate and snapshot all source files deterministically
	snapshots, logicalOrder, err := collectSourceSnapshots(ctx, sources, cfg.CollisionPolicy, cfg.CustomMIMETypes, maxFileBytes, maxFiles)
	if err != nil {
		return nil, err
	}

	// Step 2: Scan JS/CSS references and build the directed dependency graph
	edges := make(map[string][]string, len(logicalOrder))
	var allWarnings []ReferenceWarning

	for _, logicalPath := range logicalOrder {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		snap := snapshots[logicalPath]
		ext := strings.ToLower(path.Ext(logicalPath))
		var scanned scannedReferences
		switch ext {
		case ".js", ".mjs":
			scanned, err = scanJSReferences(logicalPath, snap.rawBytes, cfg.DynamicImportPolicy)
			if err != nil {
				return nil, err
			}
		case ".css":
			scanned, err = scanCSSReferences(logicalPath, snap.rawBytes)
			if err != nil {
				return nil, err
			}
		}
		allWarnings = append(allWarnings, scanned.warnings...)
		snap.scanned = scanned
		snap.resolvedMap = make(map[string]resolvedTarget)

		depSet := make(map[string]bool)
		for _, rep := range scanned.replacements {
			targetLogical, suffix, isLocal, resolveErr := resolveSpecifierLogicalPath(logicalPath, rep.specifier, rep.isCSS, urlPrefix)
			if resolveErr != nil {
				return nil, &ReferenceError{
					SourcePath: logicalPath,
					TargetSpec: rep.specifier,
					Reason:     "invalid relative asset path",
					Err:        resolveErr,
				}
			}
			if !isLocal {
				continue
			}
			if _, exists := snapshots[targetLogical]; !exists {
				if cfg.MissingReferencePolicy == MissingReferenceReject {
					return nil, &ReferenceError{
						SourcePath: logicalPath,
						TargetSpec: rep.specifier,
						Reason:     fmt.Sprintf("resolved target %q does not exist in source tree", targetLogical),
						Err:        ErrMissingReferencedAsset,
					}
				}
				allWarnings = append(allWarnings, ReferenceWarning{
					SourcePath: logicalPath,
					Specifier:  rep.specifier,
					Kind:       "missing_reference",
					Message:    fmt.Sprintf("target %q not found; reference left intact", targetLogical),
				})
				continue
			}
			snap.resolvedMap[rep.specifier] = resolvedTarget{
				logicalTarget: targetLogical,
				suffix:        suffix,
				isCSS:         rep.isCSS,
			}
			depSet[targetLogical] = true
		}

		if len(depSet) > 0 {
			deps := make([]string, 0, len(depSet))
			for d := range depSet {
				deps = append(deps, d)
			}
			sort.Strings(deps)
			snap.scanned.dependencies = deps
			edges[logicalPath] = deps
		}
	}

	// Step 3: Solve dependency order using Tarjan's Strongly Connected Components (leaves first)
	sccs := computeTarjanSCC(logicalOrder, edges)

	fingerprintedPaths := make(map[string]string, len(logicalOrder))
	reverseFingerprinted := make(map[string]string, len(logicalOrder))
	manifestAssets := make(map[string]ManifestAsset, len(logicalOrder))
	preparedFiles := make(map[string]PreparedFile, len(logicalOrder)*2)
	var totalBytes int64

	for _, scc := range sccs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		isCycle := len(scc) > 1
		if !isCycle && len(scc) == 1 {
			u := scc[0]
			for _, dep := range edges[u] {
				if dep == u {
					isCycle = true
					break
				}
			}
		}

		if isCycle {
			if cfg.CyclePolicy == CycleReject {
				return nil, &ReferenceError{
					SourcePath: scc[0],
					TargetSpec: strings.Join(scc, " <-> "),
					Reason:     "circular asset reference detected",
					Err:        ErrReferenceCycle,
				}
			}
			// Deterministic SCC structural fingerprint so cyclic modules can reference each other's fingerprinted URLs
			sccHasher := sha256.New()
			sccHasher.Write([]byte("rawgo-assets-scc-v1\n"))
			for _, member := range scc {
				ms := snapshots[member]
				sccHasher.Write([]byte(member))
				sccHasher.Write([]byte{0})
				sccHasher.Write(ms.rawHash[:])
				sccHasher.Write([]byte{0})
				for _, dep := range ms.scanned.dependencies {
					if fp, ok := fingerprintedPaths[dep]; ok {
						sccHasher.Write([]byte(dep + "->" + fp + "\n"))
					}
				}
			}
			sccSum := sccHasher.Sum(nil)
			for _, member := range scc {
				memberSum := sha256.Sum256(append(sccSum, []byte(":"+member)...))
				fp := hex.EncodeToString(memberSum[:])[:fpLen]
				fpPath := buildFingerprintedFilename(member, fp)
				if prev, collision := reverseFingerprinted[fpPath]; collision && prev != member {
					return nil, fmt.Errorf("%w: fingerprint collision between %q and %q on %q", ErrManifestCollision, prev, member, fpPath)
				}
				fingerprintedPaths[member] = fpPath
				reverseFingerprinted[fpPath] = member
			}
		}

		// Rewrite references and finalize bytes for every member of this SCC
		for _, member := range scc {
			snap := snapshots[member]
			finalBytes := applySpanReplacements(snap.rawBytes, snap.scanned.replacements, func(rep spanReplacement) (string, bool) {
				rt, ok := snap.resolvedMap[rep.specifier]
				if !ok {
					return "", false
				}
				targetFP, ok := fingerprintedPaths[rt.logicalTarget]
				if !ok {
					return "", false
				}
				rewritten := formatRewrittenSpecifier(member, rep.specifier, targetFP, rt.suffix, rep.isCSS, urlPrefix)
				return rewritten, true
			})

			finalSum256 := sha256.Sum256(finalBytes)
			contentHash := "sha256:" + hex.EncodeToString(finalSum256[:])
			if !isCycle {
				fp := hex.EncodeToString(finalSum256[:])[:fpLen]
				fpPath := buildFingerprintedFilename(member, fp)
				if prev, collision := reverseFingerprinted[fpPath]; collision && prev != member {
					return nil, fmt.Errorf("%w: fingerprint collision between %q and %q on %q", ErrManifestCollision, prev, member, fpPath)
				}
				fingerprintedPaths[member] = fpPath
				reverseFingerprinted[fpPath] = member
			}

			fpPath := fingerprintedPaths[member]
			identityETag := fmt.Sprintf(`"sha256-%s"`, hex.EncodeToString(finalSum256[:12]))
			integrity := computeSRI(finalBytes, finalSum256, sriAlg)

			encodings := make(map[string]EncodedRepresentation)
			if (cfg.EnableGzip || cfg.EnableDeflate) && int64(len(finalBytes)) >= minCompress && IsCompressibleContentType(member, snap.contentType) {
				if cfg.EnableGzip {
					gzBytes, gzErr := compressDeterministicGzip(finalBytes)
					if gzErr != nil {
						return nil, gzErr
					}
					if len(gzBytes) < len(finalBytes) {
						gzSum := sha256.Sum256(gzBytes)
						sidecar := fpPath + ".gz"
						gzETag := fmt.Sprintf(`"sha256-%s-gzip"`, hex.EncodeToString(gzSum[:12]))
						encodings["gzip"] = EncodedRepresentation{
							Encoding:    "gzip",
							SidecarPath: sidecar,
							Size:        int64(len(gzBytes)),
							ContentHash: "sha256:" + hex.EncodeToString(gzSum[:]),
							ETag:        gzETag,
						}
						preparedFiles[sidecar] = PreparedFile{
							RelativePath: sidecar,
							Content:      gzBytes,
							ContentType:  snap.contentType,
							ETag:         gzETag,
							IsSidecar:    true,
						}
					}
				}
				if cfg.EnableDeflate {
					zzBytes, zzErr := compressDeterministicDeflate(finalBytes)
					if zzErr != nil {
						return nil, zzErr
					}
					if len(zzBytes) < len(finalBytes) {
						zzSum := sha256.Sum256(zzBytes)
						sidecar := fpPath + ".zz"
						zzETag := fmt.Sprintf(`"sha256-%s-deflate"`, hex.EncodeToString(zzSum[:12]))
						encodings["deflate"] = EncodedRepresentation{
							Encoding:    "deflate",
							SidecarPath: sidecar,
							Size:        int64(len(zzBytes)),
							ContentHash: "sha256:" + hex.EncodeToString(zzSum[:]),
							ETag:        zzETag,
						}
						preparedFiles[sidecar] = PreparedFile{
							RelativePath: sidecar,
							Content:      zzBytes,
							ContentType:  snap.contentType,
							ETag:         zzETag,
							IsSidecar:    true,
						}
					}
				}
			}
			if len(encodings) == 0 {
				encodings = nil
			}

			manifestAssets[member] = ManifestAsset{
				LogicalPath:       member,
				FingerprintedPath: fpPath,
				ContentType:       snap.contentType,
				Size:              int64(len(finalBytes)),
				ContentHash:       contentHash,
				Integrity:         integrity,
				ETag:              identityETag,
				Dependencies:      snap.scanned.dependencies,
				Encodings:         encodings,
			}

			preparedFiles[fpPath] = PreparedFile{
				RelativePath: fpPath,
				Content:      finalBytes,
				ContentType:  snap.contentType,
				ETag:         identityETag,
				IsSidecar:    false,
			}
			if cfg.AlsoWriteLogicalCopies && fpPath != member {
				preparedFiles[member] = PreparedFile{
					RelativePath: member,
					Content:      finalBytes,
					ContentType:  snap.contentType,
					ETag:         identityETag,
					IsSidecar:    false,
				}
			}
			totalBytes += int64(len(finalBytes))
		}
	}

	// Step 4: Re-verify source files have not mutated during reference rewriting & compression
	if err := verifySourcesUnchanged(snapshots, logicalOrder); err != nil {
		return nil, err
	}

	// Step 5: Compute deterministic Manifest ContentHash and ReleaseID
	manifestContentHash, releaseID := computeManifestIdentity(urlPrefix, manifestAssets, logicalOrder)
	manifest := &Manifest{
		SchemaVersion:   ManifestSchemaV1,
		ReleaseID:       releaseID,
		URLPrefix:       urlPrefix,
		ContentHash:     manifestContentHash,
		Assets:          manifestAssets,
		byFingerprinted: reverseFingerprinted,
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("assets: marshal manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	result := &PrepareResult{
		Manifest:     manifest,
		ManifestJSON: manifestBytes,
		Files:        preparedFiles,
		Warnings:     allWarnings,
		TotalSource:  len(logicalOrder),
		TotalWritten: len(preparedFiles),
		TotalBytes:   totalBytes,
	}

	// Step 6: If OutputDir is configured, stage and publish atomically (assets first, manifest last)
	if absOutputDir != "" {
		manifestPath, archivePath, pubErr := publishPreparedRelease(ctx, absOutputDir, releaseID, manifestBytes, preparedFiles)
		if pubErr != nil {
			if cfg.Observer != nil {
				cfg.Observer(ctx, PrepareEvent{
					ReleaseID:   releaseID,
					TotalAssets: len(logicalOrder),
					TotalBytes:  totalBytes,
					Warnings:    len(allWarnings),
					Duration:    time.Since(start),
					Err:         pubErr,
				})
			}
			return nil, pubErr
		}
		result.ManifestPath = manifestPath
		result.ArchivePath = archivePath
	}

	if cfg.Observer != nil {
		cfg.Observer(ctx, PrepareEvent{
			ReleaseID:   releaseID,
			TotalAssets: len(logicalOrder),
			TotalBytes:  totalBytes,
			Warnings:    len(allWarnings),
			Duration:    time.Since(start),
		})
	}
	return result, nil
}

func resolvePrepareSources(cfg PrepareConfig) ([]*Source, error) {
	var sources []*Source
	if cfg.Source != nil {
		sources = append(sources, cfg.Source)
	} else if strings.TrimSpace(cfg.SourceDir) != "" {
		src, err := NewDirSource(cfg.SourceDir)
		if err != nil {
			return nil, err
		}
		sources = append(sources, src)
	}
	for _, extra := range cfg.ExtraSources {
		if extra != nil {
			sources = append(sources, extra)
		}
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("%w: Prepare requires Source or SourceDir", ErrInvalidConfig)
	}
	for _, s := range sources {
		if !s.Capabilities().SupportsReadDir {
			return nil, fmt.Errorf("%w: source %q does not implement fs.ReadDirFS / directory enumeration", ErrEnumerationUnsupported, s.Name())
		}
	}
	return sources, nil
}

func validateAndPrepareOutputDir(outputDir string, sources []*Source) (string, error) {
	absOut, err := filepath.Abs(outputDir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve OutputDir %q: %v", ErrUnsafeOutputDir, outputDir, err)
	}
	absOut = resolveExistingOrParentSymlinks(filepath.Clean(absOut))
	if absOut == "/" || absOut == "." || len(absOut) < 4 {
		return "", fmt.Errorf("%w: OutputDir %q is too broad", ErrUnsafeOutputDir, absOut)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && filepath.Clean(home) == absOut {
		return "", fmt.Errorf("%w: OutputDir %q cannot be the user home directory", ErrUnsafeOutputDir, absOut)
	}
	for _, src := range sources {
		if src.osRoot == "" {
			continue
		}
		realSrc := filepath.Clean(src.osRoot)
		if absOut == realSrc {
			return "", fmt.Errorf("%w: OutputDir %q cannot equal Source root %q", ErrUnsafeOutputDir, absOut, realSrc)
		}
		if rel, err := filepath.Rel(realSrc, absOut); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: OutputDir %q cannot be inside Source root %q", ErrUnsafeOutputDir, absOut, realSrc)
		}
		if rel, err := filepath.Rel(absOut, realSrc); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: OutputDir %q cannot contain Source root %q", ErrUnsafeOutputDir, absOut, realSrc)
		}
	}

	info, err := os.Stat(absOut)
	if err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("%w: OutputDir %q exists and is not a directory", ErrUnsafeOutputDir, absOut)
		}
		entries, readErr := os.ReadDir(absOut)
		if readErr != nil {
			return "", readErr
		}
		if len(entries) > 0 {
			if !hasValidManagedMarker(absOut) {
				return "", fmt.Errorf("%w: non-empty OutputDir %q lacks %s marker", ErrUnmanagedOutputDir, absOut, ManagedMarkerFilename)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return absOut, nil
}

func resolveExistingOrParentSymlinks(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	parent := filepath.Dir(p)
	if parent != p {
		if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.Join(resolvedParent, filepath.Base(p))
		}
	}
	return p
}

func hasValidManagedMarker(dir string) bool {
	markerPath := filepath.Join(dir, ManagedMarkerFilename)
	data, err := os.ReadFile(markerPath)
	if err != nil {
		return false
	}
	var m managedDirMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return false
	}
	return m.ManagedBy == "rawgo-assets" && m.SchemaVersion == ManifestSchemaV1
}

func writeManagedMarker(dir string) error {
	markerPath := filepath.Join(dir, ManagedMarkerFilename)
	if hasValidManagedMarker(dir) {
		return nil
	}
	data, err := json.MarshalIndent(managedDirMarker{
		ManagedBy:     "rawgo-assets",
		SchemaVersion: ManifestSchemaV1,
	}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(markerPath, data, 0o644)
}

func collectSourceSnapshots(
	ctx context.Context,
	sources []*Source,
	collisionPolicy CollisionPolicy,
	customMIME map[string]string,
	maxFileBytes int64,
	maxFiles int,
) (map[string]*sourceFileSnapshot, []string, error) {
	snapshots := make(map[string]*sourceFileSnapshot)
	var logicalOrder []string

	for _, src := range sources {
		var pathsInSource []string
		err := fs.WalkDir(src.fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if p == "." {
				return nil
			}
			if d.IsDir() {
				base := path.Base(p)
				if strings.HasPrefix(base, ".") || base == "node_modules" || base == "manifests" {
					return fs.SkipDir
				}
				return nil
			}
			if IsBlockedAssetPath(p, false, true) {
				return nil
			}
			clean, err := CleanLogicalPath(p)
			if err != nil {
				return err
			}
			pathsInSource = append(pathsInSource, clean)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}

		sort.Strings(pathsInSource)
		for _, logicalPath := range pathsInSource {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if existing, exists := snapshots[logicalPath]; exists {
				if collisionPolicy == CollisionReject {
					return nil, nil, fmt.Errorf("%w: asset %q defined in both %q and %q",
						ErrSourceCollision, logicalPath, existing.source.Name(), src.Name())
				}
				continue
			}
			if len(snapshots)+1 > maxFiles {
				return nil, nil, fmt.Errorf("%w: file count exceeds limit %d", ErrInputTooLarge, maxFiles)
			}

			f1, info1, err := src.OpenAsset(logicalPath, false)
			if err != nil {
				return nil, nil, err
			}
			size1 := info1.Size()
			modTime1 := info1.ModTime()
			if size1 > maxFileBytes {
				_ = f1.Close()
				return nil, nil, fmt.Errorf("%w: asset %q (%d bytes) exceeds MaxFileBytes (%d)", ErrInputTooLarge, logicalPath, size1, maxFileBytes)
			}
			rawBytes, readErr := io.ReadAll(io.LimitReader(f1, maxFileBytes+1))
			_ = f1.Close()
			if readErr != nil {
				return nil, nil, readErr
			}
			if int64(len(rawBytes)) > maxFileBytes {
				return nil, nil, fmt.Errorf("%w: asset %q exceeds MaxFileBytes (%d)", ErrInputTooLarge, logicalPath, maxFileBytes)
			}
			if size1 >= 0 && int64(len(rawBytes)) != size1 {
				return nil, nil, fmt.Errorf("%w: asset %q size changed during read (%d -> %d)", ErrSourceMutatedDuringPrepare, logicalPath, size1, len(rawBytes))
			}

			// Re-stat immediately after reading to detect mid-read mutation
			f2, info2, err := src.OpenAsset(logicalPath, false)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: asset %q vanished during read: %v", ErrSourceMutatedDuringPrepare, logicalPath, err)
			}
			_ = f2.Close()
			if info2.Size() != int64(len(rawBytes)) || (!modTime1.IsZero() && !info2.ModTime().Equal(modTime1)) {
				return nil, nil, fmt.Errorf("%w: asset %q modified during read", ErrSourceMutatedDuringPrepare, logicalPath)
			}

			snapshots[logicalPath] = &sourceFileSnapshot{
				logicalPath: logicalPath,
				source:      src,
				rawBytes:    rawBytes,
				rawHash:     sha256.Sum256(rawBytes),
				size:        int64(len(rawBytes)),
				modTime:     modTime1,
				hasModTime:  !modTime1.IsZero(),
				contentType: ResolveContentType(logicalPath, customMIME),
			}
			logicalOrder = append(logicalOrder, logicalPath)
		}
	}

	sort.Strings(logicalOrder)
	return snapshots, logicalOrder, nil
}

func verifySourcesUnchanged(snapshots map[string]*sourceFileSnapshot, logicalOrder []string) error {
	for _, logicalPath := range logicalOrder {
		snap := snapshots[logicalPath]
		f, info, err := snap.source.OpenAsset(logicalPath, false)
		if err != nil {
			return fmt.Errorf("%w: source asset %q became unreadable before commit: %v", ErrSourceMutatedDuringPrepare, logicalPath, err)
		}
		currentBytes, readErr := io.ReadAll(io.LimitReader(f, snap.size+1))
		_ = f.Close()
		if readErr != nil {
			return fmt.Errorf("%w: source asset %q read failed during verification: %v", ErrSourceMutatedDuringPrepare, logicalPath, readErr)
		}
		if info.Size() != snap.size || int64(len(currentBytes)) != snap.size {
			return fmt.Errorf("%w: source asset %q size changed (%d -> %d)", ErrSourceMutatedDuringPrepare, logicalPath, snap.size, info.Size())
		}
		if snap.hasModTime && !info.ModTime().Equal(snap.modTime) {
			return fmt.Errorf("%w: source asset %q mtime changed", ErrSourceMutatedDuringPrepare, logicalPath)
		}
		if sha256.Sum256(currentBytes) != snap.rawHash {
			return fmt.Errorf("%w: source asset %q content hash changed during preparation", ErrSourceMutatedDuringPrepare, logicalPath)
		}
	}
	return nil
}

func buildFingerprintedFilename(logicalPath, hexFingerprint string) string {
	ext := path.Ext(logicalPath)
	base := strings.TrimSuffix(logicalPath, ext)
	return base + "." + hexFingerprint + ext
}

func computeSRI(data []byte, sum256 [32]byte, alg SRIAlgorithm) string {
	switch alg {
	case SRISHA384:
		sum384 := sha512.Sum384(data)
		return "sha384-" + base64.StdEncoding.EncodeToString(sum384[:])
	case SRISHA256And384:
		sum384 := sha512.Sum384(data)
		return "sha256-" + base64.StdEncoding.EncodeToString(sum256[:]) + " sha384-" + base64.StdEncoding.EncodeToString(sum384[:])
	default:
		return "sha256-" + base64.StdEncoding.EncodeToString(sum256[:])
	}
}

func compressDeterministicGzip(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	// Strip incidental timestamps and OS metadata for 100% deterministic output across hosts and runs
	gw.Header.ModTime = time.Time{}
	gw.Header.OS = 255
	gw.Header.Name = ""
	gw.Header.Comment = ""
	if _, err := gw.Write(src); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func compressDeterministicDeflate(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(src); err != nil {
		_ = fw.Close()
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func computeManifestIdentity(urlPrefix string, assets map[string]ManifestAsset, sortedKeys []string) (contentHash, releaseID string) {
	h := sha256.New()
	h.Write([]byte(ManifestSchemaV1 + "\n"))
	h.Write([]byte("prefix:" + urlPrefix + "\n"))
	for _, k := range sortedKeys {
		a := assets[k]
		fmt.Fprintf(h, "asset:%s|%s|%s|%d|%s|%s|%s\n",
			a.LogicalPath, a.FingerprintedPath, a.ContentType, a.Size, a.ContentHash, a.Integrity, a.ETag)
		for _, dep := range a.Dependencies {
			fmt.Fprintf(h, "dep:%s\n", dep)
		}
		if len(a.Encodings) > 0 {
			encKeys := make([]string, 0, len(a.Encodings))
			for ek := range a.Encodings {
				encKeys = append(encKeys, ek)
			}
			sort.Strings(encKeys)
			for _, ek := range encKeys {
				enc := a.Encodings[ek]
				fmt.Fprintf(h, "enc:%s|%s|%d|%s|%s\n", enc.Encoding, enc.SidecarPath, enc.Size, enc.ContentHash, enc.ETag)
			}
		}
	}
	sum := h.Sum(nil)
	hexSum := hex.EncodeToString(sum)
	return "sha256:" + hexSum, "rel-" + hexSum[:16]
}

func publishPreparedRelease(
	ctx context.Context,
	absOutputDir string,
	releaseID string,
	manifestBytes []byte,
	files map[string]PreparedFile,
) (manifestPath, archivePath string, err error) {
	if err := os.MkdirAll(absOutputDir, 0o755); err != nil {
		return "", "", err
	}
	if err := writeManagedMarker(absOutputDir); err != nil {
		return "", "", err
	}

	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	stagingDir := filepath.Join(absOutputDir, fmt.Sprintf(".staging-%s-%s", releaseID, hex.EncodeToString(nonce[:])))
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", "", err
	}
	defer func() {
		_ = os.RemoveAll(stagingDir)
	}()

	relPaths := make([]string, 0, len(files))
	for rel := range files {
		relPaths = append(relPaths, rel)
	}
	sort.Strings(relPaths)

	// Stage all artifacts inside stagingDir first so cancellation or disk-full never writes partial files to OutputDir
	for _, rel := range relPaths {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		pf := files[rel]
		cleanRel, cleanErr := CleanLogicalPath(rel)
		if cleanErr != nil {
			return "", "", cleanErr
		}
		stageFile := filepath.Join(stagingDir, filepath.FromSlash(cleanRel))
		if err := os.MkdirAll(filepath.Dir(stageFile), 0o755); err != nil {
			return "", "", err
		}
		if err := writeFileSynced(stageFile, pf.Content, 0o644); err != nil {
			return "", "", err
		}
	}

	// Move staged asset files into OutputDir BEFORE updating manifest.json
	for _, rel := range relPaths {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		cleanRel, _ := CleanLogicalPath(rel)
		stageFile := filepath.Join(stagingDir, filepath.FromSlash(cleanRel))
		finalFile := filepath.Join(absOutputDir, filepath.FromSlash(cleanRel))
		if err := os.MkdirAll(filepath.Dir(finalFile), 0o755); err != nil {
			return "", "", err
		}
		if err := os.Rename(stageFile, finalFile); err != nil {
			return "", "", err
		}
	}

	// Write durable historical manifest in OutputDir/manifests/manifest-<releaseID>.json
	manifestsDir := filepath.Join(absOutputDir, "manifests")
	if err := os.MkdirAll(manifestsDir, 0o755); err != nil {
		return "", "", err
	}
	archivePath = filepath.Join(manifestsDir, fmt.Sprintf("manifest-%s.json", releaseID))
	if err := writeFileAtomic(archivePath, manifestBytes, 0o644); err != nil {
		return "", "", err
	}

	// Finally, atomically switch OutputDir/manifest.json
	manifestPath = filepath.Join(absOutputDir, "manifest.json")
	if err := writeFileAtomic(manifestPath, manifestBytes, 0o644); err != nil {
		return "", "", err
	}
	syncDirBestEffort(absOutputDir)
	return manifestPath, archivePath, nil
}

func writeFileSynced(targetPath string, content []byte, perm os.FileMode) error {
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(targetPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(targetPath)
		return err
	}
	return f.Close()
}

func writeFileAtomic(targetPath string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	tmpPath := filepath.Join(dir, fmt.Sprintf(".staging-tmp-%s-%s", filepath.Base(targetPath), hex.EncodeToString(nonce[:])))
	if err := writeFileSynced(tmpPath, content, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func syncDirBestEffort(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Validate checks the structural, security, and collision invariants of a Manifest
// and populates its internal fingerprinted-to-logical lookup index.
func (m *Manifest) Validate() error {
	if m == nil {
		return fmt.Errorf("%w: nil manifest", ErrInvalidManifest)
	}
	if m.SchemaVersion != ManifestSchemaV1 {
		return fmt.Errorf("%w: got %q, want %q", ErrUnsupportedManifestSchema, m.SchemaVersion, ManifestSchemaV1)
	}
	if strings.TrimSpace(m.ReleaseID) == "" {
		return fmt.Errorf("%w: missing release_id", ErrInvalidManifest)
	}
	if m.Assets == nil {
		return fmt.Errorf("%w: nil assets map", ErrInvalidManifest)
	}
	m.URLPrefix = NormalizeURLPrefix(m.URLPrefix)

	byFP := make(map[string]string, len(m.Assets))
	keys := make([]string, 0, len(m.Assets))
	for k := range m.Assets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, logicalKey := range keys {
		asset := m.Assets[logicalKey]
		cleanLogical, err := CleanLogicalPath(logicalKey)
		if err != nil || asset.LogicalPath != cleanLogical {
			return fmt.Errorf("%w: invalid logical_path %q", ErrInvalidManifest, logicalKey)
		}
		cleanFP, err := CleanLogicalPath(asset.FingerprintedPath)
		if err != nil || asset.FingerprintedPath != cleanFP {
			return fmt.Errorf("%w: invalid fingerprinted_path %q for %q", ErrInvalidManifest, asset.FingerprintedPath, logicalKey)
		}
		if asset.Size < 0 {
			return fmt.Errorf("%w: negative size for %q", ErrInvalidManifest, logicalKey)
		}
		if !strings.HasPrefix(asset.ContentHash, "sha256:") || len(asset.ContentHash) != 7+64 {
			return fmt.Errorf("%w: invalid content_hash for %q", ErrInvalidManifest, logicalKey)
		}
		if !strings.HasPrefix(asset.Integrity, "sha256-") && !strings.HasPrefix(asset.Integrity, "sha384-") {
			return fmt.Errorf("%w: invalid integrity digest for %q", ErrInvalidManifest, logicalKey)
		}
		if !strings.HasPrefix(asset.ETag, `"`) || !strings.HasSuffix(asset.ETag, `"`) {
			return fmt.Errorf("%w: invalid strong ETag %q for %q", ErrInvalidManifest, asset.ETag, logicalKey)
		}
		if prev, exists := byFP[cleanFP]; exists && prev != cleanLogical {
			return fmt.Errorf("%w: duplicate fingerprinted_path %q shared by %q and %q", ErrManifestCollision, cleanFP, prev, cleanLogical)
		}
		byFP[cleanFP] = cleanLogical

		for encName, enc := range asset.Encodings {
			cleanSidecar, err := CleanLogicalPath(enc.SidecarPath)
			if err != nil || enc.SidecarPath != cleanSidecar {
				return fmt.Errorf("%w: invalid sidecar_path %q for %q (%s)", ErrInvalidManifest, enc.SidecarPath, logicalKey, encName)
			}
			if enc.ETag == asset.ETag || !strings.HasPrefix(enc.ETag, `"`) || !strings.HasSuffix(enc.ETag, `"`) {
				return fmt.Errorf("%w: encoded representation %q for %q must have a distinct strong ETag", ErrInvalidManifest, encName, logicalKey)
			}
		}
	}

	expectedHash, _ := computeManifestIdentity(m.URLPrefix, m.Assets, keys)
	if m.ContentHash != "" && m.ContentHash != expectedHash {
		return fmt.Errorf("%w: manifest content_hash mismatch (got %q, expected %q)", ErrInvalidManifest, m.ContentHash, expectedHash)
	}
	if m.ContentHash == "" {
		m.ContentHash = expectedHash
	}
	m.byFingerprinted = byFP
	return nil
}

// LookupLogical returns the ManifestAsset for a logical asset name (e.g. "js/app.js").
func (m *Manifest) LookupLogical(logicalPath string) (ManifestAsset, bool) {
	if m == nil || m.Assets == nil {
		return ManifestAsset{}, false
	}
	clean, err := CleanLogicalPath(logicalPath)
	if err != nil {
		return ManifestAsset{}, false
	}
	a, ok := m.Assets[clean]
	return a, ok
}

// LookupFingerprinted returns the ManifestAsset for a fingerprinted asset path (e.g. "js/app.a1b2c3d4e5f60718.js").
func (m *Manifest) LookupFingerprinted(fpPath string) (ManifestAsset, bool) {
	if m == nil || m.byFingerprinted == nil {
		return ManifestAsset{}, false
	}
	clean, err := CleanLogicalPath(fpPath)
	if err != nil {
		return ManifestAsset{}, false
	}
	logical, ok := m.byFingerprinted[clean]
	if !ok {
		return ManifestAsset{}, false
	}
	a, ok := m.Assets[logical]
	return a, ok
}

// ParseManifest parses and validates a JSON manifest with strict size bounds and reject-on-duplicate-key checking.
func ParseManifest(data []byte) (*Manifest, error) {
	if int64(len(data)) > DefaultMaxManifestBytes {
		return nil, fmt.Errorf("%w: manifest size %d exceeds %d bytes", ErrInputTooLarge, len(data), DefaultMaxManifestBytes)
	}
	if err := detectDuplicateJSONAssetKeys(data); err != nil {
		return nil, err
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func detectDuplicateJSONAssetKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("%w: root must be a JSON object", ErrInvalidManifest)
	}
	topSeen := make(map[string]bool)
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
		}
		key, ok := kTok.(string)
		if !ok {
			return fmt.Errorf("%w: expected string key", ErrInvalidManifest)
		}
		if topSeen[key] {
			return fmt.Errorf("%w: duplicate top-level key %q", ErrManifestCollision, key)
		}
		topSeen[key] = true
		if key == "assets" {
			aTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
			}
			if delim, ok := aTok.(json.Delim); !ok || delim != '{' {
				return fmt.Errorf("%w: assets field must be an object", ErrInvalidManifest)
			}
			assetSeen := make(map[string]bool)
			for dec.More() {
				akTok, err := dec.Token()
				if err != nil {
					return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
				}
				assetKey := akTok.(string)
				if assetSeen[assetKey] {
					return fmt.Errorf("%w: duplicate logical asset key %q in manifest", ErrManifestCollision, assetKey)
				}
				assetSeen[assetKey] = true
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
				}
			}
			if _, err := dec.Token(); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
			}
		} else {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
			}
		}
	}
	return nil
}

// LoadManifest reads, parses, and validates a manifest file from disk.
func LoadManifest(filePath string) (*Manifest, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > DefaultMaxManifestBytes {
		return nil, fmt.Errorf("%w: manifest file exceeds %d bytes", ErrInputTooLarge, DefaultMaxManifestBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, DefaultMaxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	return ParseManifest(data)
}

// LoadManifestFS reads, parses, and validates a manifest file from an io/fs.FS.
func LoadManifestFS(fsys fs.FS, name string) (*Manifest, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: nil fs.FS", ErrInvalidConfig)
	}
	if name == "" {
		name = "manifest.json"
	}
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, DefaultMaxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	return ParseManifest(data)
}

// VerifyRelease verifies that every fingerprinted asset and encoded sidecar referenced in m
// exists in src and matches its recorded byte size and SHA-256 content hash.
func VerifyRelease(src *Source, m *Manifest) error {
	if src == nil {
		return fmt.Errorf("%w: nil Source", ErrInvalidConfig)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	keys := make([]string, 0, len(m.Assets))
	for k := range m.Assets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		asset := m.Assets[k]
		if err := verifySingleArtifact(src, asset.FingerprintedPath, asset.Size, asset.ContentHash); err != nil {
			return fmt.Errorf("%w: logical asset %q (%s): %v", ErrReleaseVerificationFailed, k, asset.FingerprintedPath, err)
		}
		for encName, enc := range asset.Encodings {
			if err := verifySingleArtifact(src, enc.SidecarPath, enc.Size, enc.ContentHash); err != nil {
				return fmt.Errorf("%w: encoded sidecar %q (%s) for %q: %v", ErrReleaseVerificationFailed, encName, enc.SidecarPath, k, err)
			}
		}
	}
	return nil
}

func verifySingleArtifact(src *Source, relPath string, expectedSize int64, expectedHash string) error {
	f, info, err := src.OpenAsset(relPath, false)
	if err != nil {
		return err
	}
	defer f.Close()
	if info.Size() != expectedSize {
		return fmt.Errorf("size mismatch: got %d, want %d", info.Size(), expectedSize)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, expectedSize+1))
	if err != nil {
		return err
	}
	if n != expectedSize {
		return fmt.Errorf("read length mismatch: got %d, want %d", n, expectedSize)
	}
	gotHash := "sha256:" + hex.EncodeToString(h.Sum(nil))
	if gotHash != expectedHash {
		return fmt.Errorf("content_hash mismatch: got %s, want %s", gotHash, expectedHash)
	}
	return nil
}

// RollbackReleaseOnDisk verifies that all assets for targetReleaseID (or the most recent prior release
// when targetReleaseID is empty) exist and match their hashes in outputDir, then atomically switches
// outputDir/manifest.json to that release.
func RollbackReleaseOnDisk(outputDir, targetReleaseID string) (*Manifest, error) {
	absOut, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, err
	}
	if !hasValidManagedMarker(absOut) {
		return nil, fmt.Errorf("%w: %q lacks %s", ErrUnmanagedOutputDir, absOut, ManagedMarkerFilename)
	}
	activeManifestPath := filepath.Join(absOut, "manifest.json")
	activeManifest, _ := LoadManifest(activeManifestPath)

	manifestsDir := filepath.Join(absOut, "manifests")
	var targetPath string
	if strings.TrimSpace(targetReleaseID) != "" {
		targetPath = filepath.Join(manifestsDir, fmt.Sprintf("manifest-%s.json", strings.TrimSpace(targetReleaseID)))
	} else {
		entries, err := os.ReadDir(manifestsDir)
		if err != nil {
			return nil, fmt.Errorf("%w: read manifests dir: %v", ErrNoPreviousRelease, err)
		}
		type archivedRelease struct {
			path      string
			releaseID string
			modTime   time.Time
		}
		var candidates []archivedRelease
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "manifest-") || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			relID := strings.TrimSuffix(strings.TrimPrefix(e.Name(), "manifest-"), ".json")
			if activeManifest != nil && relID == activeManifest.ReleaseID {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			candidates = append(candidates, archivedRelease{
				path:      filepath.Join(manifestsDir, e.Name()),
				releaseID: relID,
				modTime:   info.ModTime(),
			})
		}
		if len(candidates) == 0 {
			return nil, ErrNoPreviousRelease
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].modTime.Equal(candidates[j].modTime) {
				return candidates[i].releaseID > candidates[j].releaseID
			}
			return candidates[i].modTime.After(candidates[j].modTime)
		})
		targetPath = candidates[0].path
	}

	rawBytes, err := os.ReadFile(targetPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoPreviousRelease, err)
	}
	targetManifest, err := ParseManifest(rawBytes)
	if err != nil {
		return nil, err
	}
	dirSource, err := NewDirSource(absOut)
	if err != nil {
		return nil, err
	}
	if err := VerifyRelease(dirSource, targetManifest); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(activeManifestPath, rawBytes, 0o644); err != nil {
		return nil, err
	}
	syncDirBestEffort(absOut)
	return targetManifest, nil
}

// PruneReleases removes unreferenced fingerprinted asset files and expired historical manifests
// from a managed OutputDir while preserving the active release, the last KeepReleases releases,
// any release within RetentionWindow, and any PinnedReleaseIDs.
func PruneReleases(ctx context.Context, opts PruneOptions) (*PruneResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absOut, err := filepath.Abs(opts.OutputDir)
	if err != nil {
		return nil, err
	}
	if !hasValidManagedMarker(absOut) {
		return nil, fmt.Errorf("%w: refuses to prune directory %q without %s", ErrUnmanagedOutputDir, absOut, ManagedMarkerFilename)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	activeManifest, err := LoadManifest(filepath.Join(absOut, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("assets: load active manifest before prune: %w", err)
	}

	pinned := make(map[string]bool, len(opts.PinnedReleaseIDs)+1)
	pinned[activeManifest.ReleaseID] = true
	for _, id := range opts.PinnedReleaseIDs {
		pinned[strings.TrimSpace(id)] = true
	}

	manifestsDir := filepath.Join(absOut, "manifests")
	entries, _ := os.ReadDir(manifestsDir)
	type archiveItem struct {
		filePath string
		manifest *Manifest
		modTime  time.Time
	}
	var archives []archiveItem
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "manifest-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		fp := filepath.Join(manifestsDir, e.Name())
		m, loadErr := LoadManifest(fp)
		if loadErr != nil {
			continue
		}
		info, statErr := e.Info()
		var mt time.Time
		if statErr == nil {
			mt = info.ModTime()
		}
		archives = append(archives, archiveItem{
			filePath: fp,
			manifest: m,
			modTime:  mt,
		})
	}

	sort.Slice(archives, func(i, j int) bool {
		if archives[i].modTime.Equal(archives[j].modTime) {
			return archives[i].manifest.ReleaseID > archives[j].manifest.ReleaseID
		}
		return archives[i].modTime.After(archives[j].modTime)
	})

	keepCount := opts.KeepReleases
	if keepCount <= 0 {
		keepCount = 2
	}

	retainedManifests := []*Manifest{activeManifest}
	retainedIDs := map[string]bool{activeManifest.ReleaseID: true}
	var removedReleases []string
	var reclaimed int64

	keptHistorical := 0
	for _, item := range archives {
		relID := item.manifest.ReleaseID
		if relID == activeManifest.ReleaseID {
			continue
		}
		withinWindow := opts.RetentionWindow > 0 && !item.modTime.IsZero() && now.Sub(item.modTime) <= opts.RetentionWindow
		if pinned[relID] || withinWindow || keptHistorical < keepCount-1 {
			keptHistorical++
			retainedIDs[relID] = true
			retainedManifests = append(retainedManifests, item.manifest)
		} else {
			if info, err := os.Stat(item.filePath); err == nil {
				reclaimed += info.Size()
			}
			_ = os.Remove(item.filePath)
			removedReleases = append(removedReleases, relID)
		}
	}

	// Collect all file paths referenced by any retained manifest
	referencedFiles := make(map[string]bool)
	for _, m := range retainedManifests {
		for _, a := range m.Assets {
			referencedFiles[a.FingerprintedPath] = true
			referencedFiles[a.LogicalPath] = true
			for _, enc := range a.Encodings {
				referencedFiles[enc.SidecarPath] = true
			}
		}
	}

	var removedFiles []string
	err = filepath.WalkDir(absOut, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == absOut {
			return nil
		}
		rel, err := filepath.Rel(absOut, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if relSlash == "manifests" || strings.HasPrefix(relSlash, ".staging-") {
				return fs.SkipDir
			}
			return nil
		}
		if relSlash == ManagedMarkerFilename || relSlash == "manifest.json" {
			return nil
		}
		if !referencedFiles[relSlash] {
			if info, err := d.Info(); err == nil {
				reclaimed += info.Size()
			}
			if err := os.Remove(p); err == nil {
				removedFiles = append(removedFiles, relSlash)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	retainedList := make([]string, 0, len(retainedIDs))
	for id := range retainedIDs {
		retainedList = append(retainedList, id)
	}
	sort.Strings(retainedList)
	sort.Strings(removedReleases)
	sort.Strings(removedFiles)

	return &PruneResult{
		ActiveReleaseID:   activeManifest.ReleaseID,
		RetainedReleases:  retainedList,
		RemovedReleases:   removedReleases,
		RemovedAssetFiles: removedFiles,
		ReclaimedBytes:    reclaimed,
	}, nil
}
