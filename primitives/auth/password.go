package auth

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"hash"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// PasswordAlgorithm identifies a supported password hashing KDF.
type PasswordAlgorithm string

const (
	// AlgorithmArgon2id is RFC 9106 Argon2id (recommended default).
	AlgorithmArgon2id PasswordAlgorithm = "argon2id"
	// AlgorithmPBKDF2SHA256 is RFC 8018 PBKDF2-HMAC-SHA256.
	AlgorithmPBKDF2SHA256 PasswordAlgorithm = "pbkdf2-sha256"
	// AlgorithmPBKDF2SHA512 is RFC 8018 PBKDF2-HMAC-SHA512.
	AlgorithmPBKDF2SHA512 PasswordAlgorithm = "pbkdf2-sha512"
)

// Parameter safety bounds for parsing untrusted PHC hashes (DoS prevention).
const (
	minSaltLen           = 8
	defaultSaltLen       = 16
	maxSaltLen           = 64
	minKeyLen            = 16
	defaultKeyLen        = 32
	maxKeyLen            = 64
	maxArgon2MemoryKiB   = 262144 // 256 MiB upper bound on untrusted hash parsing
	maxArgon2Iterations  = 16
	maxArgon2Parallelism = 16
	minPBKDF2Iterations  = 10000
	maxPBKDF2Iterations  = 2000000
)

// PasswordPolicy defines password length, character-class, NUL-byte, and denylist rules.
type PasswordPolicy struct {
	// MinLength is the minimum number of Unicode runes required (default: 12).
	MinLength int
	// MaxLength is the maximum number of UTF-8 bytes allowed to prevent KDF DoS (default: 128).
	MaxLength int
	// RequireMixedCase requires at least one uppercase and one lowercase rune.
	RequireMixedCase bool
	// RequireDigit requires at least one numeric digit rune.
	RequireDigit bool
	// RequireSymbol requires at least one punctuation or symbol rune.
	RequireSymbol bool
	// RejectCommon rejects passwords matching common breached passwords (default: true).
	RejectCommon bool
	// CustomDenylist contains additional lowercased passwords or substrings to reject.
	CustomDenylist []string
}

// DefaultPasswordPolicy returns a production-grade NIST SP 800-63B aligned password policy.
func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{
		MinLength:        12,
		MaxLength:        128,
		RequireMixedCase: false,
		RequireDigit:     false,
		RequireSymbol:    false,
		RejectCommon:     true,
	}
}

var builtinCommonPasswords = map[string]struct{}{
	"password1234":     {},
	"password12345":    {},
	"123456789012":     {},
	"qwertyuiop12":     {},
	"admin1234567":     {},
	"welcome12345":     {},
	"letmein12345":     {},
	"changeme1234":     {},
	"iloveyou1234":     {},
	"passw0rd1234":     {},
	"trustno11234":     {},
	"correcthorse":     {},
	"rawgopassword":    {},
	"masterpassword":   {},
	"supersecret12":    {},
	"administrator1":   {},
	"passwordpassword": {},
}

// Validate checks a plaintext password against the policy.
func (p PasswordPolicy) Validate(password string) error {
	minLen := p.MinLength
	if minLen <= 0 {
		minLen = 12
	}
	maxLen := p.MaxLength
	if maxLen <= 0 {
		maxLen = 128
	}

	if strings.IndexByte(password, 0) >= 0 || !utf8.ValidString(password) {
		return ErrPasswordWeak
	}
	if len(password) > maxLen {
		return ErrPasswordTooLong
	}
	runeCount := utf8.RuneCountInString(password)
	if runeCount < minLen {
		return ErrPasswordTooShort
	}

	var hasUpper, hasLower, hasDigit, hasSymbol bool
	var firstRune rune
	allSame := true
	for i, r := range password {
		if i == 0 {
			firstRune = r
		} else if r != firstRune {
			allSame = false
		}
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSymbol = true
		}
	}
	if allSame {
		return ErrPasswordWeak
	}
	if p.RequireMixedCase && (!hasUpper || !hasLower) {
		return ErrPasswordWeak
	}
	if p.RequireDigit && !hasDigit {
		return ErrPasswordWeak
	}
	if p.RequireSymbol && !hasSymbol {
		return ErrPasswordWeak
	}

	lower := strings.ToLower(strings.TrimSpace(password))
	if p.RejectCommon {
		if _, found := builtinCommonPasswords[lower]; found {
			return ErrPasswordWeak
		}
	}
	for _, denied := range p.CustomDenylist {
		d := strings.ToLower(strings.TrimSpace(denied))
		if d != "" && strings.Contains(lower, d) {
			return ErrPasswordWeak
		}
	}
	return nil
}

// PasswordConfig configures PasswordHasher parameters, pepper keyring, and concurrency limits.
type PasswordConfig struct {
	Algorithm         PasswordAlgorithm
	Argon2MemoryKiB   uint32
	Argon2Iterations  uint32
	Argon2Parallelism uint8
	PBKDF2Iterations  int
	SaltLength        int
	KeyLength         int

	// PepperID is the active server-side secret pepper identifier. If non-empty,
	// Peppers[PepperID] is mixed into the password via HMAC-SHA256 prior to KDF execution.
	PepperID string
	// Peppers maps key IDs to secret keys (supporting seamless key rotation).
	Peppers map[string][]byte

	// MaxConcurrent limits simultaneous heavy KDF executions to prevent CPU/RAM exhaustion.
	// Defaults to max(runtime.NumCPU()*2, 4).
	MaxConcurrent int
	// AcquireTimeout is the maximum wait duration to acquire a KDF concurrency slot.
	// Defaults to 2 seconds.
	AcquireTimeout time.Duration

	// Policy is evaluated on Hash / HashContext calls.
	Policy PasswordPolicy
}

// DefaultPasswordConfig returns OWASP-aligned Argon2id defaults (19 MiB, t=2, p=1).
func DefaultPasswordConfig() PasswordConfig {
	workers := runtime.NumCPU() * 2
	if workers < 4 {
		workers = 4
	}
	return PasswordConfig{
		Algorithm:         AlgorithmArgon2id,
		Argon2MemoryKiB:   19456, // 19 MiB
		Argon2Iterations:  2,
		Argon2Parallelism: 1,
		PBKDF2Iterations:  210000,
		SaltLength:        defaultSaltLen,
		KeyLength:         defaultKeyLen,
		MaxConcurrent:     workers,
		AcquireTimeout:    2 * time.Second,
		Policy:            DefaultPasswordPolicy(),
	}
}

// PasswordHasher performs bounded-concurrency password hashing, verification,
// transparent parameter/algorithm upgrades, and dummy constant-time verification.
type PasswordHasher struct {
	cfg       PasswordConfig
	sem       chan struct{}
	dummyHash string
}

// NewPasswordHasher validates cfg and initializes a PasswordHasher with a pre-computed dummy hash.
func NewPasswordHasher(cfg PasswordConfig) (*PasswordHasher, error) {
	if cfg.Algorithm == "" {
		cfg.Algorithm = AlgorithmArgon2id
	}
	switch cfg.Algorithm {
	case AlgorithmArgon2id, AlgorithmPBKDF2SHA256, AlgorithmPBKDF2SHA512:
	default:
		return nil, fmt.Errorf("%w: unsupported algorithm %q", ErrPasswordHashMalformed, cfg.Algorithm)
	}

	if cfg.Argon2Parallelism == 0 {
		cfg.Argon2Parallelism = 1
	}
	if cfg.Argon2MemoryKiB == 0 {
		cfg.Argon2MemoryKiB = 19456
	}
	if cfg.Argon2Iterations == 0 {
		cfg.Argon2Iterations = 2
	}
	if cfg.PBKDF2Iterations == 0 {
		cfg.PBKDF2Iterations = 210000
	}
	if cfg.SaltLength == 0 {
		cfg.SaltLength = defaultSaltLen
	}
	if cfg.KeyLength == 0 {
		cfg.KeyLength = defaultKeyLen
	}
	if cfg.MaxConcurrent <= 0 {
		workers := runtime.NumCPU() * 2
		if workers < 4 {
			workers = 4
		}
		cfg.MaxConcurrent = workers
	}
	if cfg.AcquireTimeout <= 0 {
		cfg.AcquireTimeout = 2 * time.Second
	}
	if cfg.Policy.MinLength == 0 && cfg.Policy.MaxLength == 0 {
		cfg.Policy = DefaultPasswordPolicy()
	}

	if cfg.SaltLength < minSaltLen || cfg.SaltLength > maxSaltLen {
		return nil, fmt.Errorf("%w: salt length %d outside [%d, %d]", ErrPasswordHashMalformed, cfg.SaltLength, minSaltLen, maxSaltLen)
	}
	if cfg.KeyLength < minKeyLen || cfg.KeyLength > maxKeyLen {
		return nil, fmt.Errorf("%w: key length %d outside [%d, %d]", ErrPasswordHashMalformed, cfg.KeyLength, minKeyLen, maxKeyLen)
	}
	if cfg.Argon2Parallelism > maxArgon2Parallelism || cfg.Argon2MemoryKiB < 8*uint32(cfg.Argon2Parallelism) || cfg.Argon2MemoryKiB > maxArgon2MemoryKiB {
		return nil, fmt.Errorf("%w: invalid argon2 memory/parallelism parameters", ErrPasswordHashMalformed)
	}
	if cfg.Argon2Iterations > maxArgon2Iterations {
		return nil, fmt.Errorf("%w: argon2 iterations %d exceeds max %d", ErrPasswordHashMalformed, cfg.Argon2Iterations, maxArgon2Iterations)
	}
	if cfg.PBKDF2Iterations < minPBKDF2Iterations || cfg.PBKDF2Iterations > maxPBKDF2Iterations {
		return nil, fmt.Errorf("%w: pbkdf2 iterations %d outside [%d, %d]", ErrPasswordHashMalformed, cfg.PBKDF2Iterations, minPBKDF2Iterations, maxPBKDF2Iterations)
	}
	if cfg.PepperID != "" {
		if len(cfg.Peppers[cfg.PepperID]) == 0 {
			return nil, fmt.Errorf("%w: active PepperID %q not present in Peppers map", ErrPasswordHashMalformed, cfg.PepperID)
		}
	}

	ph := &PasswordHasher{
		cfg: cfg,
		sem: make(chan struct{}, cfg.MaxConcurrent),
	}

	// Precompute a valid dummy hash using the configured parameters so VerifyOrDummy
	// executes identical KDF work when an account does not exist.
	dummySalt := make([]byte, cfg.SaltLength)
	_, _ = rand.Read(dummySalt)
	dummyEncoded, err := ph.deriveAndFormat("dummy-timing-equalizer-password-value!", dummySalt)
	if err != nil {
		return nil, err
	}
	ph.dummyHash = dummyEncoded
	return ph, nil
}

// DefaultPasswordHasher returns a PasswordHasher with OWASP production defaults.
func DefaultPasswordHasher() *PasswordHasher {
	ph, err := NewPasswordHasher(DefaultPasswordConfig())
	if err != nil {
		panic(err)
	}
	return ph
}

// TestPasswordHasher returns a PasswordHasher calibrated for fast unit tests (4 MiB Argon2id, t=1, p=1).
func TestPasswordHasher() *PasswordHasher {
	cfg := DefaultPasswordConfig()
	cfg.Argon2MemoryKiB = 4096
	cfg.Argon2Iterations = 1
	cfg.Argon2Parallelism = 1
	cfg.PBKDF2Iterations = 15000
	ph, err := NewPasswordHasher(cfg)
	if err != nil {
		panic(err)
	}
	return ph
}

// Policy returns the active PasswordPolicy.
func (ph *PasswordHasher) Policy() PasswordPolicy {
	return ph.cfg.Policy
}

func (ph *PasswordHasher) acquire(ctx context.Context) error {
	select {
	case ph.sem <- struct{}{}:
		return nil
	default:
	}

	timer := time.NewTimer(ph.cfg.AcquireTimeout)
	defer timer.Stop()

	select {
	case ph.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrConcurrencyLimit
	}
}

func (ph *PasswordHasher) release() {
	<-ph.sem
}

func (ph *PasswordHasher) applyPepper(password string, pepperID string) ([]byte, error) {
	if pepperID == "" {
		return []byte(password), nil
	}
	secret := ph.cfg.Peppers[pepperID]
	if len(secret) == 0 {
		return nil, fmt.Errorf("%w: unknown pepper key ID %q", ErrPasswordHashMalformed, pepperID)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(password))
	return mac.Sum(nil), nil
}

// Hash validates password against Policy and produces a PHC-encoded password hash.
func (ph *PasswordHasher) Hash(password string) (string, error) {
	return ph.HashContext(context.Background(), password)
}

// HashContext validates password against Policy and produces a PHC-encoded password hash,
// respecting ctx cancellation and the KDF concurrency limit.
func (ph *PasswordHasher) HashContext(ctx context.Context, password string) (string, error) {
	if err := ph.cfg.Policy.Validate(password); err != nil {
		return "", err
	}
	if err := ph.acquire(ctx); err != nil {
		return "", err
	}
	defer ph.release()

	salt := make([]byte, ph.cfg.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	return ph.deriveAndFormat(password, salt)
}

func (ph *PasswordHasher) deriveAndFormat(password string, salt []byte) (string, error) {
	input, err := ph.applyPepper(password, ph.cfg.PepperID)
	if err != nil {
		return "", err
	}
	defer zeroSlice(input)

	saltB64 := base64.RawStdEncoding.EncodeToString(salt)
	kidSuffix := ""
	if ph.cfg.PepperID != "" {
		kidSuffix = ",kid=" + ph.cfg.PepperID
	}

	switch ph.cfg.Algorithm {
	case AlgorithmArgon2id:
		dk, err := argon2Derive(input, salt, Argon2Params{
			TimeCost:  ph.cfg.Argon2Iterations,
			MemoryKiB: ph.cfg.Argon2MemoryKiB,
			Threads:   ph.cfg.Argon2Parallelism,
			KeyLength: uint32(ph.cfg.KeyLength),
		}, argon2TypeID)
		if err != nil {
			return "", err
		}
		dkB64 := base64.RawStdEncoding.EncodeToString(dk)
		return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d%s$%s$%s",
			ph.cfg.Argon2MemoryKiB, ph.cfg.Argon2Iterations, ph.cfg.Argon2Parallelism, kidSuffix, saltB64, dkB64), nil

	case AlgorithmPBKDF2SHA256:
		dk, err := pbkdf2.Key(sha256.New, string(input), salt, ph.cfg.PBKDF2Iterations, ph.cfg.KeyLength)
		if err != nil {
			return "", err
		}
		dkB64 := base64.RawStdEncoding.EncodeToString(dk)
		return fmt.Sprintf("$pbkdf2-sha256$v=1$i=%d%s$%s$%s",
			ph.cfg.PBKDF2Iterations, kidSuffix, saltB64, dkB64), nil

	case AlgorithmPBKDF2SHA512:
		dk, err := pbkdf2.Key(sha512.New, string(input), salt, ph.cfg.PBKDF2Iterations, ph.cfg.KeyLength)
		if err != nil {
			return "", err
		}
		dkB64 := base64.RawStdEncoding.EncodeToString(dk)
		return fmt.Sprintf("$pbkdf2-sha512$v=1$i=%d%s$%s$%s",
			ph.cfg.PBKDF2Iterations, kidSuffix, saltB64, dkB64), nil

	default:
		return "", ErrPasswordHashMalformed
	}
}

// Verify checks whether password matches encodedHash in constant time and reports
// whether the hash should be upgraded to match current PasswordConfig parameters.
func (ph *PasswordHasher) Verify(password, encodedHash string) (matched bool, needsRehash bool, err error) {
	return ph.VerifyContext(context.Background(), password, encodedHash)
}

// VerifyContext checks whether password matches encodedHash in constant time while
// enforcing bounded KDF concurrency and password byte-length bounds.
func (ph *PasswordHasher) VerifyContext(ctx context.Context, password, encodedHash string) (matched bool, needsRehash bool, err error) {
	maxLen := ph.cfg.Policy.MaxLength
	if maxLen <= 0 {
		maxLen = 128
	}
	if len(password) == 0 || len(password) > maxLen || strings.IndexByte(password, 0) >= 0 {
		return false, false, nil
	}

	parsed, err := parsePHCHash(encodedHash)
	if err != nil {
		return false, false, err
	}

	if err := ph.acquire(ctx); err != nil {
		return false, false, err
	}
	defer ph.release()

	input, err := ph.applyPepper(password, parsed.pepperID)
	if err != nil {
		return false, false, err
	}
	defer zeroSlice(input)

	var candidate []byte
	switch parsed.alg {
	case AlgorithmArgon2id:
		candidate, err = argon2Derive(input, parsed.salt, Argon2Params{
			TimeCost:  parsed.iterations,
			MemoryKiB: parsed.memoryKiB,
			Threads:   parsed.parallelism,
			KeyLength: uint32(len(parsed.hash)),
		}, argon2TypeID)
		if err != nil {
			return false, false, ErrPasswordHashMalformed
		}
	case "argon2i":
		candidate, err = argon2Derive(input, parsed.salt, Argon2Params{
			TimeCost:  parsed.iterations,
			MemoryKiB: parsed.memoryKiB,
			Threads:   parsed.parallelism,
			KeyLength: uint32(len(parsed.hash)),
		}, argon2TypeI)
		if err != nil {
			return false, false, ErrPasswordHashMalformed
		}
	case AlgorithmPBKDF2SHA256:
		candidate, err = pbkdf2.Key(sha256.New, string(input), parsed.salt, int(parsed.iterations), len(parsed.hash))
		if err != nil {
			return false, false, ErrPasswordHashMalformed
		}
	case AlgorithmPBKDF2SHA512:
		candidate, err = pbkdf2.Key(sha512.New, string(input), parsed.salt, int(parsed.iterations), len(parsed.hash))
		if err != nil {
			return false, false, ErrPasswordHashMalformed
		}
	default:
		return false, false, ErrPasswordHashMalformed
	}

	if subtle.ConstantTimeCompare(candidate, parsed.hash) != 1 {
		return false, false, nil
	}

	return true, ph.checkNeedsRehash(parsed), nil
}

// VerifyAndUpgrade verifies password against encodedHash and, if matched and outdated,
// automatically re-hashes the password with current parameters.
func (ph *PasswordHasher) VerifyAndUpgrade(ctx context.Context, password, encodedHash string) (matched bool, upgradedHash string, err error) {
	ok, rehash, err := ph.VerifyContext(ctx, password, encodedHash)
	if err != nil || !ok {
		return false, "", err
	}
	if !rehash {
		return true, "", nil
	}
	if err := ph.acquire(ctx); err != nil {
		// Verification succeeded; return matched=true without failing login if upgrade slot times out.
		return true, "", nil
	}
	defer ph.release()

	salt := make([]byte, ph.cfg.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return true, "", nil
	}
	upgraded, err := ph.deriveAndFormat(password, salt)
	if err != nil {
		return true, "", nil
	}
	return true, upgraded, nil
}

// VerifyOrDummy prevents timing-based user enumeration during login. When accountFound is false
// or encodedHash is empty, it executes a full KDF derivation against the pre-computed dummy hash
// before returning matched=false.
func (ph *PasswordHasher) VerifyOrDummy(ctx context.Context, password, encodedHash string, accountFound bool) (matched bool, needsRehash bool, err error) {
	if !accountFound || encodedHash == "" {
		// Clamp input so overlong or empty passwords still perform dummy KDF work.
		sample := password
		if len(sample) == 0 || len(sample) > 64 || strings.IndexByte(sample, 0) >= 0 {
			sample = "dummy-fallback-input-password"
		}
		_, _, callErr := ph.VerifyContext(ctx, sample, ph.dummyHash)
		if callErr != nil {
			return false, false, callErr
		}
		return false, false, nil
	}
	return ph.VerifyContext(ctx, password, encodedHash)
}

type parsedHash struct {
	alg          PasswordAlgorithm
	memoryKiB    uint32
	iterations   uint32
	parallelism  uint8
	pepperID     string
	salt         []byte
	hash         []byte
	legacyFormat bool
}

func (ph *PasswordHasher) checkNeedsRehash(p parsedHash) bool {
	if p.legacyFormat || p.alg != ph.cfg.Algorithm || p.pepperID != ph.cfg.PepperID {
		return true
	}
	if len(p.salt) < ph.cfg.SaltLength || len(p.hash) < ph.cfg.KeyLength {
		return true
	}
	switch p.alg {
	case AlgorithmArgon2id:
		return p.memoryKiB < ph.cfg.Argon2MemoryKiB ||
			p.iterations < ph.cfg.Argon2Iterations ||
			p.parallelism != ph.cfg.Argon2Parallelism
	case AlgorithmPBKDF2SHA256, AlgorithmPBKDF2SHA512:
		return int(p.iterations) < ph.cfg.PBKDF2Iterations
	default:
		return true
	}
}

// parsePHCHash parses both standard 6-part PHC strings ($alg$v=...$params$salt$hash)
// and legacy 5-part strings ($pbkdf2-sha256$i=120000$salt$hash from primitives/security).
func parsePHCHash(encoded string) (parsedHash, error) {
	var out parsedHash
	if len(encoded) == 0 || len(encoded) > 512 || !strings.HasPrefix(encoded, "$") {
		return out, ErrPasswordHashMalformed
	}
	parts := strings.Split(encoded, "$")
	var algPart, versionPart, paramPart, saltPart, hashPart string
	switch len(parts) {
	case 6:
		algPart = parts[1]
		versionPart = parts[2]
		paramPart = parts[3]
		saltPart = parts[4]
		hashPart = parts[5]
	case 5:
		// Legacy 5-part format without version field, e.g. $pbkdf2-sha256$i=120000$salt$hash
		algPart = parts[1]
		paramPart = parts[2]
		saltPart = parts[3]
		hashPart = parts[4]
		out.legacyFormat = true
	default:
		return out, ErrPasswordHashMalformed
	}

	out.alg = PasswordAlgorithm(algPart)
	salt, err := base64.RawStdEncoding.DecodeString(saltPart)
	if err != nil || len(salt) < minSaltLen || len(salt) > maxSaltLen {
		return out, ErrPasswordHashMalformed
	}
	dk, err := base64.RawStdEncoding.DecodeString(hashPart)
	if err != nil || len(dk) < minKeyLen || len(dk) > maxKeyLen {
		return out, ErrPasswordHashMalformed
	}
	out.salt = salt
	out.hash = dk

	switch out.alg {
	case AlgorithmArgon2id, "argon2i":
		if versionPart != "v=19" {
			return out, ErrPasswordHashMalformed
		}
		var hasM, hasT, hasP bool
		for _, kv := range strings.Split(paramPart, ",") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return out, ErrPasswordHashMalformed
			}
			switch k {
			case "m":
				n, err := strconv.ParseUint(v, 10, 32)
				if err != nil || n < 8 || n > maxArgon2MemoryKiB {
					return out, ErrPasswordHashMalformed
				}
				out.memoryKiB = uint32(n)
				hasM = true
			case "t":
				n, err := strconv.ParseUint(v, 10, 32)
				if err != nil || n < 1 || n > maxArgon2Iterations {
					return out, ErrPasswordHashMalformed
				}
				out.iterations = uint32(n)
				hasT = true
			case "p":
				n, err := strconv.ParseUint(v, 10, 8)
				if err != nil || n < 1 || n > maxArgon2Parallelism {
					return out, ErrPasswordHashMalformed
				}
				out.parallelism = uint8(n)
				hasP = true
			case "kid":
				if v == "" || len(v) > 64 {
					return out, ErrPasswordHashMalformed
				}
				out.pepperID = v
			default:
				return out, ErrPasswordHashMalformed
			}
		}
		if !hasM || !hasT || !hasP || out.memoryKiB < 8*uint32(out.parallelism) {
			return out, ErrPasswordHashMalformed
		}
		return out, nil

	case AlgorithmPBKDF2SHA256, AlgorithmPBKDF2SHA512:
		if versionPart != "" && versionPart != "v=1" {
			return out, ErrPasswordHashMalformed
		}
		var hasI bool
		for _, kv := range strings.Split(paramPart, ",") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return out, ErrPasswordHashMalformed
			}
			switch k {
			case "i":
				n, err := strconv.ParseUint(v, 10, 32)
				if err != nil || n < minPBKDF2Iterations || n > maxPBKDF2Iterations {
					return out, ErrPasswordHashMalformed
				}
				out.iterations = uint32(n)
				hasI = true
			case "kid":
				if v == "" || len(v) > 64 {
					return out, ErrPasswordHashMalformed
				}
				out.pepperID = v
			default:
				return out, ErrPasswordHashMalformed
			}
		}
		if !hasI {
			return out, ErrPasswordHashMalformed
		}
		return out, nil

	default:
		return out, ErrPasswordHashMalformed
	}
}

func zeroSlice(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// compile-time check that sha256.New satisfies func() hash.Hash
var _ func() hash.Hash = sha256.New
