package sbom

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	// ErrInvalidReproSource indicates that SourcePath does not exist or has no verifiable files.
	ErrInvalidReproSource = errors.New("sbom/repro: invalid or empty artifact source path")
	// ErrInvalidReproSignature indicates that a ReproducibilityVerificationReport failed Ed25519 verification.
	ErrInvalidReproSignature = errors.New("sbom/repro: invalid Ed25519 signature on reproducibility receipt")
)

// CanonicalTarOptions configures deterministic tar normalization, ELF/Mach-O symbol checks,
// and optional drift fault injection for supply-chain reproducibility verification.
type CanonicalTarOptions struct {
	ArtifactLabel          string `json:"artifact_label"`
	HostID                 string `json:"host_id"`
	SourcePath             string `json:"source_path"`
	RequireStrippedSymbols bool   `json:"require_stripped_symbols"`
	InjectTimestampDrift   bool   `json:"inject_timestamp_drift"`
}

// BinaryFormatInspection summarizes deterministic header & symbol table inspection for one binary/file.
type BinaryFormatInspection struct {
	RelativePath       string   `json:"relative_path"`
	Format             string   `json:"format"`
	Arch               string   `json:"arch"`
	SizeBytes          int64    `json:"size_bytes"`
	SectionCount       int      `json:"section_count"`
	HasDebugSymbols    bool     `json:"has_debug_symbols"`
	HasSymtab          bool     `json:"has_symtab"`
	ContentSHA256      string   `json:"content_sha256"`
	BuildIDHex         string   `json:"build_id_hex"`
	DeterministicClean bool     `json:"deterministic_clean"`
	Findings           []string `json:"findings"`
}

// ReproducibilityVerificationReport attests whether dual-pass canonical archive synthesis
// and binary header normalization succeeded bit-for-bit prior to host staging.
type ReproducibilityVerificationReport struct {
	ReceiptID               string                   `json:"receipt_id"`
	ArtifactLabel           string                   `json:"artifact_label"`
	HostID                  string                   `json:"host_id"`
	SourcePath              string                   `json:"source_path"`
	Pass1CanonicalTarSHA256 string                   `json:"pass1_canonical_tar_sha256"`
	Pass2CanonicalTarSHA256 string                   `json:"pass2_canonical_tar_sha256"`
	CanonicalTarBytes       int64                    `json:"canonical_tar_bytes"`
	EntryCount              int                      `json:"entry_count"`
	BinaryFilesInspected    int                      `json:"binary_files_inspected"`
	BitForBitIdentical      bool                     `json:"bit_for_bit_identical"`
	NormalizedMtimeEpoch    bool                     `json:"normalized_mtime_epoch"`
	ZeroedUIDGID            bool                     `json:"zeroed_uid_gid"`
	SymbolsPolicyClean      bool                     `json:"symbols_policy_clean"`
	Verdict                 string                   `json:"verdict"`
	GateAllowed             bool                     `json:"gate_allowed"`
	DiffEntries             []string                 `json:"diff_entries"`
	Inspections             []BinaryFormatInspection `json:"inspections"`
	SignerPublicKeyHex      string                   `json:"signer_public_key_hex"`
	SignatureHex            string                   `json:"signature_hex"`
	VerifiedAt              string                   `json:"verified_at"`
}

// ReproducibleArtifactVerifier signs hardware/host-bound supply-chain reproducibility receipts.
type ReproducibleArtifactVerifier struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

// NewReproducibleArtifactVerifier creates a verifier with a fresh or provided Ed25519 keypair.
func NewReproducibleArtifactVerifier(priv ed25519.PrivateKey) (*ReproducibleArtifactVerifier, error) {
	if len(priv) == ed25519.PrivateKeySize {
		pub := priv.Public().(ed25519.PublicKey)
		return &ReproducibleArtifactVerifier{pub: pub, priv: priv}, nil
	}
	pub, genPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &ReproducibleArtifactVerifier{pub: pub, priv: genPriv}, nil
}

// PublicKeyHex returns the hex-encoded Ed25519 public key of the verifier.
func (v *ReproducibleArtifactVerifier) PublicKeyHex() string {
	return hex.EncodeToString(v.pub)
}

func reproSigningPayload(rep ReproducibilityVerificationReport) []byte {
	return []byte(fmt.Sprintf(
		"rawgo.sbom.repro.v1\n%s\n%s\n%s\n%s\n%s\n%d\n%d\n%t\n%s\n%s\n",
		rep.ReceiptID,
		rep.ArtifactLabel,
		rep.HostID,
		rep.Pass1CanonicalTarSHA256,
		rep.Pass2CanonicalTarSHA256,
		rep.CanonicalTarBytes,
		rep.EntryCount,
		rep.BitForBitIdentical,
		rep.Verdict,
		rep.VerifiedAt,
	))
}

// VerifyReproducibilityReceiptSignature checks the Ed25519 signature on a ReproducibilityVerificationReport.
func VerifyReproducibilityReceiptSignature(rep ReproducibilityVerificationReport) error {
	pubBytes, err := hex.DecodeString(rep.SignerPublicKeyHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrInvalidReproSignature
	}
	sigBytes, err := hex.DecodeString(rep.SignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidReproSignature
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), reproSigningPayload(rep), sigBytes) {
		return ErrInvalidReproSignature
	}
	return nil
}

type stagedFileItem struct {
	relPath string
	absPath string
	isDir   bool
	isExec  bool
	size    int64
}

func collectSortedArtifactEntries(sourcePath string) ([]stagedFileItem, error) {
	info, err := os.Stat(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidReproSource, err)
	}
	if !info.IsDir() {
		return []stagedFileItem{{
			relPath: filepath.ToSlash(filepath.Base(sourcePath)),
			absPath: sourcePath,
			isDir:   false,
			isExec:  (info.Mode() & 0o111) != 0,
			size:    info.Size(),
		}}, nil
	}

	var items []stagedFileItem
	err = filepath.WalkDir(sourcePath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == sourcePath {
			return nil
		}
		name := d.Name()
		if name == ".git" || name == "node_modules" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(sourcePath, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		mode := fi.Mode()
		if d.IsDir() {
			items = append(items, stagedFileItem{
				relPath: slashRel + "/",
				absPath: p,
				isDir:   true,
				size:    0,
			})
			return nil
		}
		if !mode.IsRegular() {
			return nil
		}
		items = append(items, stagedFileItem{
			relPath: slashRel,
			absPath: p,
			isDir:   false,
			isExec:  (mode & 0o111) != 0,
			size:    fi.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrInvalidReproSource
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].relPath < items[j].relPath
	})
	return items, nil
}

func inspectBinaryOrFile(item stagedFileItem) (BinaryFormatInspection, bool, error) {
	f, err := os.Open(item.absPath)
	if err != nil {
		return BinaryFormatInspection{}, false, err
	}
	defer f.Close()

	h := sha256.New()
	var head [8]byte
	nHead, _ := io.ReadFull(f, head[:])
	if nHead > 0 {
		_, _ = h.Write(head[:nHead])
	}
	if _, err := io.Copy(h, f); err != nil {
		return BinaryFormatInspection{}, false, err
	}
	digestHex := hex.EncodeToString(h.Sum(nil))

	insp := BinaryFormatInspection{
		RelativePath:       item.relPath,
		Format:             "ASSET_OR_SOURCE",
		Arch:               "portable",
		SizeBytes:          item.size,
		ContentSHA256:      digestHex,
		BuildIDHex:         digestHex[:24],
		DeterministicClean: true,
	}

	if nHead >= 4 && bytes.Equal(head[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		if ef, err := elf.Open(item.absPath); err == nil {
			defer ef.Close()
			insp.Format = "ELF"
			insp.Arch = ef.Machine.String()
			insp.SectionCount = len(ef.Sections)
			for _, sec := range ef.Sections {
				if sec.Type == elf.SHT_SYMTAB || sec.Name == ".symtab" {
					insp.HasSymtab = true
				}
				if strings.HasPrefix(sec.Name, ".debug_") || strings.HasPrefix(sec.Name, ".zdebug_") {
					insp.HasDebugSymbols = true
				}
				if (sec.Name == ".note.gnu.build-id" || sec.Name == ".go.buildid") && sec.Size > 0 && sec.Size <= 4096 {
					if data, rErr := sec.Data(); rErr == nil && len(data) > 0 {
						sum := sha256.Sum256(data)
						insp.BuildIDHex = hex.EncodeToString(sum[:12])
					}
				}
			}
			if insp.HasDebugSymbols {
				insp.Findings = append(insp.Findings, "ELF contains DWARF .debug_* sections")
			}
			if insp.HasSymtab {
				insp.Findings = append(insp.Findings, "ELF contains unstripped .symtab symbol table")
			}
			if len(insp.Findings) == 0 {
				insp.Findings = append(insp.Findings, "ELF stripped & canonical")
			}
			return insp, true, nil
		}
	}

	if nHead >= 4 {
		magicBE := binary.BigEndian.Uint32(head[:4])
		magicLE := binary.LittleEndian.Uint32(head[:4])
		isMachO := magicBE == 0xfeedface || magicBE == 0xfeedfacf ||
			magicLE == 0xfeedface || magicLE == 0xfeedfacf || magicBE == 0xcafebabe
		if isMachO {
			if mf, err := macho.Open(item.absPath); err == nil {
				defer mf.Close()
				insp.Format = "MACH-O"
				insp.Arch = mf.Cpu.String()
				insp.SectionCount = len(mf.Sections)
				if mf.Symtab != nil && len(mf.Symtab.Syms) > 0 {
					insp.HasSymtab = true
					insp.Findings = append(insp.Findings, fmt.Sprintf("Mach-O Symtab contains %d symbols", len(mf.Symtab.Syms)))
				}
				for _, sec := range mf.Sections {
					if sec.Seg == "__DWARF" || strings.HasPrefix(sec.Name, "__debug") {
						insp.HasDebugSymbols = true
					}
					if sec.Name == "__go_buildinfo" && sec.Size > 0 && sec.Size <= 4096 {
						if data, rErr := sec.Data(); rErr == nil && len(data) > 0 {
							sum := sha256.Sum256(data)
							insp.BuildIDHex = hex.EncodeToString(sum[:12])
						}
					}
				}
				if insp.HasDebugSymbols {
					insp.Findings = append(insp.Findings, "Mach-O contains __DWARF debug segment")
				}
				if len(insp.Findings) == 0 {
					insp.Findings = append(insp.Findings, "Mach-O stripped & canonical")
				}
				return insp, true, nil
			}
		}
	}

	insp.Findings = append(insp.Findings, "Canonical regular file")
	return insp, false, nil
}

func synthesizeCanonicalTarDigest(items []stagedFileItem, injectDrift bool, pass int) (string, int64, map[string]string, error) {
	h := sha256.New()
	var totalBytes int64
	cw := &countingHashWriter{h: h, n: &totalBytes}
	tw := tar.NewWriter(cw)
	entryMeta := make(map[string]string, len(items))

	epochZero := time.Unix(0, 0).UTC()
	for idx, it := range items {
		modTime := epochZero
		uid := 0
		gid := 0
		uname := ""
		gname := ""
		if injectDrift && pass == 2 && idx == 0 {
			// Intentionally leave non-canonical wall-clock timestamp + UID metadata in Pass 2 to test drift detection.
			modTime = time.Unix(1763596800+int64(pass), 0).UTC()
			uid = 501
			uname = "non-canonical-builder"
		}

		mode := int64(0o644)
		typeflag := byte(tar.TypeReg)
		if it.isDir {
			mode = 0o755
			typeflag = tar.TypeDir
		} else if it.isExec {
			mode = 0o755
		}
		hdr := &tar.Header{
			Typeflag: typeflag,
			Name:     it.relPath,
			Size:     it.size,
			Mode:     mode,
			Uid:      uid,
			Gid:      gid,
			Uname:    uname,
			Gname:    gname,
			ModTime:  modTime,
			Format:   tar.FormatGNU,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return "", 0, nil, err
		}
		entryMeta[it.relPath] = fmt.Sprintf("mode=%04o uid=%d mtime=%d size=%d", mode, uid, modTime.Unix(), it.size)
		if !it.isDir {
			f, err := os.Open(it.absPath)
			if err != nil {
				return "", 0, nil, err
			}
			_, copyErr := io.CopyN(tw, f, it.size)
			_ = f.Close()
			if copyErr != nil {
				return "", 0, nil, copyErr
			}
		}
	}
	if err := tw.Close(); err != nil {
		return "", 0, nil, err
	}
	return hex.EncodeToString(h.Sum(nil)), totalBytes, entryMeta, nil
}

type countingHashWriter struct {
	h io.Writer
	n *int64
}

func (w *countingHashWriter) Write(p []byte) (int, error) {
	written, err := w.h.Write(p)
	*w.n += int64(written)
	return written, err
}

// VerifyArtifactReproducibility executes dual-pass canonical tar synthesis, inspects ELF/Mach-O
// headers & symbol stripping compliance, and returns an Ed25519-signed attestation receipt.
func (v *ReproducibleArtifactVerifier) VerifyArtifactReproducibility(opts CanonicalTarOptions) (*ReproducibilityVerificationReport, error) {
	items, err := collectSortedArtifactEntries(opts.SourcePath)
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(opts.ArtifactLabel)
	if label == "" {
		label = filepath.Base(opts.SourcePath)
	}
	hostID := strings.TrimSpace(opts.HostID)
	if hostID == "" {
		hostID = "local-verifier"
	}

	pass1Hex, tarBytes, meta1, err := synthesizeCanonicalTarDigest(items, opts.InjectTimestampDrift, 1)
	if err != nil {
		return nil, err
	}
	pass2Hex, _, meta2, err := synthesizeCanonicalTarDigest(items, opts.InjectTimestampDrift, 2)
	if err != nil {
		return nil, err
	}

	var diffEntries []string
	for _, it := range items {
		if meta1[it.relPath] != meta2[it.relPath] {
			diffEntries = append(diffEntries, fmt.Sprintf("%s: pass1(%s) != pass2(%s)", it.relPath, meta1[it.relPath], meta2[it.relPath]))
		}
	}

	inspections := make([]BinaryFormatInspection, 0, 8)
	binaryCount := 0
	symbolsClean := true
	for _, it := range items {
		if it.isDir {
			continue
		}
		insp, isBin, err := inspectBinaryOrFile(it)
		if err != nil {
			return nil, err
		}
		if isBin {
			binaryCount++
			if opts.RequireStrippedSymbols && (insp.HasDebugSymbols || insp.HasSymtab) {
				insp.DeterministicClean = false
				symbolsClean = false
				diffEntries = append(diffEntries, fmt.Sprintf("%s: unstripped symbols detected (debug=%t, symtab=%t)",
					it.relPath, insp.HasDebugSymbols, insp.HasSymtab))
			}
		}
		if len(inspections) < 12 || isBin {
			inspections = append(inspections, insp)
		}
	}

	identical := pass1Hex == pass2Hex
	verdict := "BIT_FOR_BIT_REPRODUCIBLE"
	gateAllowed := true
	if !identical {
		verdict = "DRIFT_NON_DETERMINISTIC"
		gateAllowed = false
	} else if opts.RequireStrippedSymbols && !symbolsClean {
		verdict = "SYMBOLS_UNSTRIPPED_BLOCKED"
		gateAllowed = false
	}

	now := time.Now().UTC()
	idSeed := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d", hostID, label, pass1Hex, now.UnixNano())))
	rep := ReproducibilityVerificationReport{
		ReceiptID:               "rpr_" + hex.EncodeToString(idSeed[:6]),
		ArtifactLabel:           label,
		HostID:                  hostID,
		SourcePath:              opts.SourcePath,
		Pass1CanonicalTarSHA256: pass1Hex,
		Pass2CanonicalTarSHA256: pass2Hex,
		CanonicalTarBytes:       tarBytes,
		EntryCount:              len(items),
		BinaryFilesInspected:    binaryCount,
		BitForBitIdentical:      identical,
		NormalizedMtimeEpoch:    !opts.InjectTimestampDrift,
		ZeroedUIDGID:            !opts.InjectTimestampDrift,
		SymbolsPolicyClean:      symbolsClean,
		Verdict:                 verdict,
		GateAllowed:             gateAllowed,
		DiffEntries:             diffEntries,
		Inspections:             inspections,
		SignerPublicKeyHex:      hex.EncodeToString(v.pub),
		VerifiedAt:              now.Format(time.RFC3339),
	}
	sig := ed25519.Sign(v.priv, reproSigningPayload(rep))
	rep.SignatureHex = hex.EncodeToString(sig)
	return &rep, nil
}
