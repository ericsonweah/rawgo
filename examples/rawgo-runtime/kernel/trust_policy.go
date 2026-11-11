package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrUntrustedExecutable indicates a worker command, working directory, or digest violated ExecutableTrustPolicy.
var ErrUntrustedExecutable = errors.New("kernel: executable or launch policy rejected")

// ExecutableTrustPolicy enforces explicit binary/interpreter path allowlisting, symlink
// canonicalization, file permission hygiene, optional SHA-256 binary/script digest pinning,
// working-directory confinement, and environment variable allowlisting + secret redaction.
type ExecutableTrustPolicy struct {
	// AllowedExecutables lists canonical (or symlink-resolvable) absolute paths of permitted
	// worker binaries/interpreters (e.g., php, python3, compiled worker binaries).
	AllowedExecutables []string

	// PinnedSHA256 maps a canonical file path (binary OR first script argument) to its
	// required lowercase hex SHA-256 digest.
	PinnedSHA256 map[string]string

	// AllowedWorkDirPrefixes confines worker working directories when non-empty.
	AllowedWorkDirPrefixes []string

	// AllowedEnvKeys restricts environment variable keys passed to worker subprocesses.
	// Keys outside AllowedEnvKeys and SecretEnvKeys are rejected so host secrets are never leaked.
	AllowedEnvKeys []string

	// SecretEnvKeys lists permitted secret environment variable keys whose values are passed
	// to the worker process in-memory and redacted to "[REDACTED]" in all status/diagnostic views.
	SecretEnvKeys []string

	// AllowWorldWritable, when false (default), rejects binaries or scripts with mode 0o002 set.
	AllowWorldWritable bool
}

// ValidatedLaunch holds canonicalized, policy-verified process execution parameters.
type ValidatedLaunch struct {
	CanonicalCommand string
	Args             []string
	CanonicalWorkDir string
	RuntimeEnv       map[string]string
	RedactedEnv      map[string]string
}

// ValidateLaunch verifies cmdPath, args, workDir, and env against p without starting any process.
// Shell execution is unconditionally forbidden; callers must pass explicit argv tokens.
func (p ExecutableTrustPolicy) ValidateLaunch(
	cmdPath string,
	args []string,
	workDir string,
	env map[string]string,
) (*ValidatedLaunch, error) {
	trimmedCmd := strings.TrimSpace(cmdPath)
	if trimmedCmd == "" {
		return nil, fmt.Errorf("%w: empty command path", ErrUntrustedExecutable)
	}
	if !filepath.IsAbs(trimmedCmd) {
		return nil, fmt.Errorf("%w: command path %q must be absolute", ErrUntrustedExecutable, cmdPath)
	}
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return nil, fmt.Errorf("%w: argument contains NUL byte", ErrUntrustedExecutable)
		}
	}

	canonCmd, err := filepath.EvalSymlinks(trimmedCmd)
	if err != nil {
		return nil, fmt.Errorf("%w: failed resolving command path %q: %v", ErrUntrustedExecutable, trimmedCmd, err)
	}
	info, err := os.Stat(canonCmd)
	if err != nil {
		return nil, fmt.Errorf("%w: stat %q failed: %v", ErrUntrustedExecutable, canonCmd, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: command path %q is a directory", ErrUntrustedExecutable, canonCmd)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("%w: command %q is not executable (mode %o)", ErrUntrustedExecutable, canonCmd, info.Mode().Perm())
	}
	if !p.AllowWorldWritable && runtime.GOOS != "windows" && info.Mode().Perm()&0o002 != 0 {
		return nil, fmt.Errorf("%w: command %q is world-writable (mode %o)", ErrUntrustedExecutable, canonCmd, info.Mode().Perm())
	}

	// Enforce explicit executable allowlist.
	if len(p.AllowedExecutables) == 0 {
		return nil, fmt.Errorf("%w: AllowedExecutables allowlist is empty (fail-closed)", ErrUntrustedExecutable)
	}
	allowed := false
	for _, candidate := range p.AllowedExecutables {
		cTrim := strings.TrimSpace(candidate)
		if cTrim == "" {
			continue
		}
		cCanon, cErr := filepath.EvalSymlinks(cTrim)
		if cErr != nil {
			cCanon = filepath.Clean(cTrim)
		}
		if canonCmd == cCanon {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, fmt.Errorf("%w: canonical executable %q is not in AllowedExecutables", ErrUntrustedExecutable, canonCmd)
	}

	// Verify optional SHA-256 pins on executable and any referenced local script arguments.
	if err := p.verifyPinnedDigestIfPresent(canonCmd); err != nil {
		return nil, err
	}
	cleanArgs := make([]string, len(args))
	for i, a := range args {
		cleanArgs[i] = a
		if filepath.IsAbs(a) {
			if canonArg, evalErr := filepath.EvalSymlinks(a); evalErr == nil {
				if st, stErr := os.Stat(canonArg); stErr == nil && !st.IsDir() {
					if !p.AllowWorldWritable && runtime.GOOS != "windows" && st.Mode().Perm()&0o002 != 0 {
						return nil, fmt.Errorf("%w: script argument %q is world-writable", ErrUntrustedExecutable, canonArg)
					}
					if dErr := p.verifyPinnedDigestIfPresent(canonArg); dErr != nil {
						return nil, dErr
					}
				}
			}
		}
	}

	var canonWorkDir string
	if strings.TrimSpace(workDir) != "" {
		wdTrim := strings.TrimSpace(workDir)
		if !filepath.IsAbs(wdTrim) {
			return nil, fmt.Errorf("%w: working directory %q must be absolute", ErrUntrustedExecutable, workDir)
		}
		resolvedWD, wdErr := filepath.EvalSymlinks(wdTrim)
		if wdErr != nil {
			return nil, fmt.Errorf("%w: failed resolving working directory %q: %v", ErrUntrustedExecutable, wdTrim, wdErr)
		}
		canonWorkDir = resolvedWD
		if len(p.AllowedWorkDirPrefixes) > 0 {
			wdOK := false
			for _, pfx := range p.AllowedWorkDirPrefixes {
				canonPfx, pErr := filepath.EvalSymlinks(strings.TrimSpace(pfx))
				if pErr != nil {
					canonPfx = filepath.Clean(strings.TrimSpace(pfx))
				}
				if canonWorkDir == canonPfx || strings.HasPrefix(canonWorkDir, canonPfx+string(filepath.Separator)) {
					wdOK = true
					break
				}
			}
			if !wdOK {
				return nil, fmt.Errorf("%w: working directory %q is outside AllowedWorkDirPrefixes", ErrUntrustedExecutable, canonWorkDir)
			}
		}
	}

	allowedKeys := make(map[string]bool, len(p.AllowedEnvKeys))
	for _, k := range p.AllowedEnvKeys {
		allowedKeys[strings.TrimSpace(k)] = true
	}
	secretKeys := make(map[string]bool, len(p.SecretEnvKeys))
	for _, k := range p.SecretEnvKeys {
		secretKeys[strings.TrimSpace(k)] = true
	}

	runtimeEnv := make(map[string]string, len(env)+2)
	redactedEnv := make(map[string]string, len(env)+2)

	// Provide minimal safe PATH & LANG baseline unless overridden.
	runtimeEnv["PATH"] = "/usr/local/bin:/usr/bin:/bin"
	redactedEnv["PATH"] = runtimeEnv["PATH"]

	for k, v := range env {
		key := strings.TrimSpace(k)
		if key == "" || strings.Contains(key, "=") || strings.ContainsRune(key, 0) || strings.ContainsRune(v, 0) {
			return nil, fmt.Errorf("%w: invalid environment variable %q", ErrUntrustedExecutable, k)
		}
		isSecret := secretKeys[key] || looksSensitiveEnvKey(key)
		if !allowedKeys[key] && !secretKeys[key] {
			return nil, fmt.Errorf("%w: environment variable %q is not permitted by AllowedEnvKeys or SecretEnvKeys", ErrUntrustedExecutable, key)
		}
		runtimeEnv[key] = v
		if isSecret {
			redactedEnv[key] = "[REDACTED]"
		} else {
			redactedEnv[key] = v
		}
	}

	return &ValidatedLaunch{
		CanonicalCommand: canonCmd,
		Args:             cleanArgs,
		CanonicalWorkDir: canonWorkDir,
		RuntimeEnv:       runtimeEnv,
		RedactedEnv:      redactedEnv,
	}, nil
}

func (p ExecutableTrustPolicy) verifyPinnedDigestIfPresent(canonPath string) error {
	if len(p.PinnedSHA256) == 0 {
		return nil
	}
	var wantHex string
	for k, v := range p.PinnedSHA256 {
		kCanon, err := filepath.EvalSymlinks(strings.TrimSpace(k))
		if err != nil {
			kCanon = filepath.Clean(strings.TrimSpace(k))
		}
		if kCanon == canonPath {
			wantHex = strings.ToLower(strings.TrimSpace(v))
			break
		}
	}
	if wantHex == "" {
		return nil
	}
	gotHex, err := FileSHA256Hex(canonPath)
	if err != nil {
		return fmt.Errorf("%w: hashing %q failed: %v", ErrUntrustedExecutable, canonPath, err)
	}
	if gotHex != wantHex {
		return fmt.Errorf("%w: SHA-256 digest mismatch for %q (got %s, want %s)", ErrUntrustedExecutable, canonPath, gotHex, wantHex)
	}
	return nil
}

// FileSHA256Hex computes the lowercase hex SHA-256 digest of path.
func FileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func looksSensitiveEnvKey(k string) bool {
	u := strings.ToUpper(k)
	return strings.Contains(u, "SECRET") || strings.Contains(u, "TOKEN") ||
		strings.Contains(u, "PASSWORD") || strings.Contains(u, "API_KEY") ||
		strings.Contains(u, "PRIVATE_KEY")
}
