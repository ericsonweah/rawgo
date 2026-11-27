package hash

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

// PasswordAlgorithm identifies a slow, salted password-hashing algorithm.
type PasswordAlgorithm string

const (
	PasswordArgon2id     PasswordAlgorithm = "argon2id"
	PasswordArgon2i      PasswordAlgorithm = "argon2i"
	PasswordPBKDF2SHA256 PasswordAlgorithm = "pbkdf2-sha256"
	PasswordPBKDF2SHA512 PasswordAlgorithm = "pbkdf2-sha512"
)

const (
	DefaultPasswordSaltLength = 16
	DefaultPasswordKeyLength  = 32

	// Safety ceilings when parsing untrusted encoded hashes during Verify to prevent DoS.
	maxVerifyArgon2MemoryKiB = 1024 * 1024 // 1 GiB
	maxVerifyArgon2Time      = 32
	maxVerifyArgon2Lanes     = 32
	maxVerifyPBKDF2Iter      = 10_000_000
)

// PasswordInfo describes the algorithm and work-factor metadata extracted from an encoded password hash.
type PasswordInfo struct {
	Algorithm    PasswordAlgorithm
	Version      int
	MemoryKiB    uint32
	Time         uint32
	Parallelism  uint8
	Iterations   int
	SaltBytes    int
	KeyBytes     int
	LegacyFormat bool
}

type parsedPasswordHash struct {
	info PasswordInfo
	salt []byte
	tag  []byte
}

// InspectPasswordHash parses an encoded PHC password hash string and returns its metadata
// without requiring the plaintext password.
func InspectPasswordHash(encoded string) (PasswordInfo, error) {
	p, err := parsePasswordHash(encoded)
	if err != nil {
		return PasswordInfo{}, err
	}
	return p.info, nil
}

func decodePHCBase64(s string) ([]byte, error) {
	// Standard PHC format uses RawStdEncoding (unpadded standard base64).
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	// Fallback to RawURLEncoding for interoperability with RawGo security's PBKDF2 format.
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return nil, fmt.Errorf("%w: invalid base64 segment in password hash", ErrInvalidPasswordHash)
}

func parsePasswordHash(encoded string) (parsedPasswordHash, error) {
	if encoded == "" || encoded[0] != '$' {
		return parsedPasswordHash{}, fmt.Errorf("%w: must start with '$'", ErrInvalidPasswordHash)
	}
	parts := strings.Split(encoded, "$")
	// Expected PHC format:
	// 6 parts: ["", "<alg>", "v=<ver>", "<params>", "<salt>", "<tag>"]
	// Legacy 5 parts: ["", "<alg>", "<params>", "<salt>", "<tag>"]
	if len(parts) != 5 && len(parts) != 6 {
		return parsedPasswordHash{}, fmt.Errorf("%w: unexpected field count", ErrInvalidPasswordHash)
	}

	algName := parts[1]
	var version int
	var paramStr, saltB64, tagB64 string
	legacyFormat := false

	if len(parts) == 6 {
		if !strings.HasPrefix(parts[2], "v=") {
			return parsedPasswordHash{}, fmt.Errorf("%w: missing v= version segment", ErrInvalidPasswordHash)
		}
		v, err := strconv.Atoi(strings.TrimPrefix(parts[2], "v="))
		if err != nil || v <= 0 {
			return parsedPasswordHash{}, fmt.Errorf("%w: invalid version segment %q", ErrInvalidPasswordHash, parts[2])
		}
		version = v
		paramStr = parts[3]
		saltB64 = parts[4]
		tagB64 = parts[5]
	} else {
		// 5-part format: $<alg>$<params>$<salt>$<tag>
		legacyFormat = true
		paramStr = parts[2]
		saltB64 = parts[3]
		tagB64 = parts[4]
	}

	salt, err := decodePHCBase64(saltB64)
	if err != nil || len(salt) < MinSaltLength || len(salt) > 128 {
		return parsedPasswordHash{}, fmt.Errorf("%w: invalid salt length", ErrInvalidPasswordHash)
	}
	tag, err := decodePHCBase64(tagB64)
	if err != nil || len(tag) < int(MinArgon2KeyLen) || len(tag) > 128 {
		return parsedPasswordHash{}, fmt.Errorf("%w: invalid tag length", ErrInvalidPasswordHash)
	}

	info := PasswordInfo{
		Version:      version,
		SaltBytes:    len(salt),
		KeyBytes:     len(tag),
		LegacyFormat: legacyFormat,
	}

	switch PasswordAlgorithm(algName) {
	case PasswordArgon2id, PasswordArgon2i:
		info.Algorithm = PasswordAlgorithm(algName)
		if version == 0 {
			version = Argon2Version
			info.Version = version
		}
		if version != Argon2Version {
			return parsedPasswordHash{}, fmt.Errorf("%w: unsupported Argon2 version %d", ErrInvalidPasswordHash, version)
		}
		m, t, p, err := parseArgon2ParamSegment(paramStr)
		if err != nil {
			return parsedPasswordHash{}, err
		}
		if m < MinArgon2MemoryKiB || m > maxVerifyArgon2MemoryKiB {
			return parsedPasswordHash{}, fmt.Errorf("%w: Argon2 memory %d KiB outside safe verification bounds", ErrUnsafeWorkFactor, m)
		}
		if t < MinArgon2TimeCost || t > maxVerifyArgon2Time {
			return parsedPasswordHash{}, fmt.Errorf("%w: Argon2 time %d outside safe verification bounds", ErrUnsafeWorkFactor, t)
		}
		if p < MinArgon2Threads || p > maxVerifyArgon2Lanes || m < 8*uint32(p) {
			return parsedPasswordHash{}, fmt.Errorf("%w: Argon2 parallelism %d outside safe verification bounds", ErrUnsafeWorkFactor, p)
		}
		info.MemoryKiB = m
		info.Time = t
		info.Parallelism = p

	case PasswordPBKDF2SHA256, PasswordPBKDF2SHA512:
		info.Algorithm = PasswordAlgorithm(algName)
		if version == 0 {
			version = 1
			info.Version = 1
		}
		if version != 1 {
			return parsedPasswordHash{}, fmt.Errorf("%w: unsupported PBKDF2 format version %d", ErrInvalidPasswordHash, version)
		}
		iter, err := parsePBKDF2ParamSegment(paramStr)
		if err != nil {
			return parsedPasswordHash{}, err
		}
		if iter < MinPBKDF2Iterations || iter > maxVerifyPBKDF2Iter {
			return parsedPasswordHash{}, fmt.Errorf("%w: PBKDF2 iterations %d outside safe verification bounds", ErrUnsafeWorkFactor, iter)
		}
		info.Iterations = iter

	default:
		return parsedPasswordHash{}, fmt.Errorf("%w: unknown password algorithm %q", ErrUnsupportedAlgorithm, algName)
	}

	return parsedPasswordHash{
		info: info,
		salt: salt,
		tag:  tag,
	}, nil
}

func parseArgon2ParamSegment(seg string) (uint32, uint32, uint8, error) {
	items := strings.Split(seg, ",")
	if len(items) != 3 {
		return 0, 0, 0, fmt.Errorf("%w: invalid Argon2 parameter segment %q", ErrInvalidPasswordHash, seg)
	}
	var m, t uint32
	var p uint8
	var seenM, seenT, seenP bool
	for _, item := range items {
		kv := strings.SplitN(item, "=", 2)
		if len(kv) != 2 {
			return 0, 0, 0, fmt.Errorf("%w: malformed Argon2 param %q", ErrInvalidPasswordHash, item)
		}
		val, err := strconv.ParseUint(kv[1], 10, 32)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("%w: invalid Argon2 numeric param %q", ErrInvalidPasswordHash, item)
		}
		switch kv[0] {
		case "m":
			m = uint32(val)
			seenM = true
		case "t":
			t = uint32(val)
			seenT = true
		case "p":
			if val > 255 {
				return 0, 0, 0, fmt.Errorf("%w: Argon2 lanes overflow", ErrInvalidPasswordHash)
			}
			p = uint8(val)
			seenP = true
		default:
			return 0, 0, 0, fmt.Errorf("%w: unknown Argon2 param %q", ErrInvalidPasswordHash, kv[0])
		}
	}
	if !seenM || !seenT || !seenP {
		return 0, 0, 0, fmt.Errorf("%w: missing m, t, or p in Argon2 params", ErrInvalidPasswordHash)
	}
	return m, t, p, nil
}

func parsePBKDF2ParamSegment(seg string) (int, error) {
	if !strings.HasPrefix(seg, "i=") {
		return 0, fmt.Errorf("%w: PBKDF2 param must start with i=", ErrInvalidPasswordHash)
	}
	iter, err := strconv.Atoi(strings.TrimPrefix(seg, "i="))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid PBKDF2 iteration count: %v", ErrInvalidPasswordHash, err)
	}
	return iter, nil
}

// PasswordConfig configures PasswordManager's hashing algorithm, work factors, input bounds,
// and optional server-side secret pepper.
type PasswordConfig struct {
	// Algorithm selects the target password hashing algorithm (defaults to PasswordArgon2id).
	Algorithm PasswordAlgorithm

	// Argon2 configures memory, iterations, parallelism, and key length for Argon2id/Argon2i.
	Argon2 Argon2Params

	// PBKDF2Iterations configures the iteration count when Algorithm is PasswordPBKDF2SHA256 or PasswordPBKDF2SHA512.
	PBKDF2Iterations int

	// SaltLength is the random salt byte length (defaults to 16).
	SaltLength int

	// KeyLength is the derived tag byte length (defaults to 32).
	KeyLength int

	// MaxPasswordBytes bounds input password byte length (defaults to MaxPasswordLength = 1024).
	MaxPasswordBytes int

	// Pepper is an optional server-side SecretKey mixed with the password via HMAC-SHA512
	// prior to password hashing so database-only compromises cannot crack weak passwords offline.
	Pepper SecretKey
}

// DefaultPasswordConfig returns OWASP-recommended defaults using Argon2id (64 MiB, t=3, p=4, 16B salt, 32B tag).
func DefaultPasswordConfig() PasswordConfig {
	return PasswordConfig{
		Algorithm:        PasswordArgon2id,
		Argon2:           DefaultArgon2Params(),
		PBKDF2Iterations: DefaultPBKDF2SHA256Iterations,
		SaltLength:       DefaultPasswordSaltLength,
		KeyLength:        DefaultPasswordKeyLength,
		MaxPasswordBytes: MaxPasswordLength,
	}
}

// InteractivePasswordConfig returns a fast-yet-secure Argon2id profile (19 MiB, t=2, p=1)
// following OWASP's second minimum recommendation for resource-constrained environments.
func InteractivePasswordConfig() PasswordConfig {
	return PasswordConfig{
		Algorithm: PasswordArgon2id,
		Argon2: Argon2Params{
			MemoryKiB: 19 * 1024,
			TimeCost:  2,
			Threads:   1,
			KeyLength: DefaultPasswordKeyLength,
		},
		PBKDF2Iterations: DefaultPBKDF2SHA256Iterations,
		SaltLength:       DefaultPasswordSaltLength,
		KeyLength:        DefaultPasswordKeyLength,
		MaxPasswordBytes: MaxPasswordLength,
	}
}

// PasswordManager provides password hashing, verification, timing-safe dummy verification,
// parameter inspection, and transparent hash migration/upgrades.
type PasswordManager struct {
	cfg       PasswordConfig
	dummyHash string
}

// NewPasswordManager validates cfg and constructs a PasswordManager.
// If cfg is omitted, DefaultPasswordConfig() is used.
func NewPasswordManager(cfg ...PasswordConfig) (*PasswordManager, error) {
	c := DefaultPasswordConfig()
	if len(cfg) > 0 {
		c = cfg[0]
		if c.Algorithm == "" {
			c.Algorithm = PasswordArgon2id
		}
		if c.SaltLength == 0 {
			c.SaltLength = DefaultPasswordSaltLength
		}
		if c.KeyLength == 0 {
			if c.Argon2.KeyLength > 0 {
				c.KeyLength = int(c.Argon2.KeyLength)
			} else {
				c.KeyLength = DefaultPasswordKeyLength
			}
		}
		if c.MaxPasswordBytes == 0 {
			c.MaxPasswordBytes = MaxPasswordLength
		}
	}

	if c.SaltLength < MinSaltLength || c.SaltLength > 64 {
		return nil, fmt.Errorf("%w: SaltLength (%d) must be in %d..64", ErrUnsafeWorkFactor, c.SaltLength, MinSaltLength)
	}
	if c.KeyLength < int(MinArgon2KeyLen) || c.KeyLength > 64 {
		return nil, fmt.Errorf("%w: KeyLength (%d) must be in %d..64", ErrUnsafeWorkFactor, c.KeyLength, MinArgon2KeyLen)
	}
	if c.MaxPasswordBytes < 16 || c.MaxPasswordBytes > 4096 {
		return nil, fmt.Errorf("%w: MaxPasswordBytes (%d) must be in 16..4096", ErrUnsafeWorkFactor, c.MaxPasswordBytes)
	}

	switch c.Algorithm {
	case PasswordArgon2id, PasswordArgon2i:
		if c.Argon2.MemoryKiB == 0 && c.Argon2.TimeCost == 0 && c.Argon2.Threads == 0 {
			c.Argon2 = DefaultArgon2Params()
		}
		c.Argon2.KeyLength = uint32(c.KeyLength)
		if err := c.Argon2.Validate(); err != nil {
			return nil, err
		}
	case PasswordPBKDF2SHA256:
		if c.PBKDF2Iterations == 0 {
			c.PBKDF2Iterations = DefaultPBKDF2SHA256Iterations
		}
		if c.PBKDF2Iterations < MinPBKDF2Iterations {
			return nil, fmt.Errorf("%w: PBKDF2Iterations (%d) below minimum (%d)", ErrUnsafeWorkFactor, c.PBKDF2Iterations, MinPBKDF2Iterations)
		}
	case PasswordPBKDF2SHA512:
		if c.PBKDF2Iterations == 0 {
			c.PBKDF2Iterations = DefaultPBKDF2SHA512Iterations
		}
		if c.PBKDF2Iterations < MinPBKDF2Iterations {
			return nil, fmt.Errorf("%w: PBKDF2Iterations (%d) below minimum (%d)", ErrUnsafeWorkFactor, c.PBKDF2Iterations, MinPBKDF2Iterations)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported password algorithm %q", ErrUnsupportedAlgorithm, c.Algorithm)
	}

	pm := &PasswordManager{cfg: c}
	// Pre-encode a synthetic dummy hash with the manager's configured work factors
	// so VerifyOrDummy executes identical work when a user record does not exist.
	dummySalt := make([]byte, c.SaltLength)
	dummyTag := make([]byte, c.KeyLength)
	for i := range dummySalt {
		dummySalt[i] = byte(i + 1)
	}
	for i := range dummyTag {
		dummyTag[i] = byte(0xA5 ^ i)
	}
	pm.dummyHash = pm.encodePHC(dummySalt, dummyTag)
	return pm, nil
}

func (pm *PasswordManager) preparePasswordInput(password string) ([]byte, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if len(password) > pm.cfg.MaxPasswordBytes {
		return nil, fmt.Errorf("%w: length %d exceeds configured maximum %d", ErrPasswordTooLong, len(password), pm.cfg.MaxPasswordBytes)
	}
	if pm.cfg.Pepper.IsZero() {
		out := make([]byte, len(password))
		copy(out, password)
		return out, nil
	}
	// Mix the secret pepper with the password using HMAC-SHA512 so length remains bounded (64 bytes).
	d, err := ComputeHMAC(SHA512, pm.cfg.Pepper.raw, []byte(password))
	if err != nil {
		return nil, err
	}
	return d.Bytes(), nil
}

func (pm *PasswordManager) encodePHC(salt, tag []byte) string {
	saltB64 := base64.RawStdEncoding.EncodeToString(salt)
	tagB64 := base64.RawStdEncoding.EncodeToString(tag)
	switch pm.cfg.Algorithm {
	case PasswordArgon2id, PasswordArgon2i:
		return fmt.Sprintf(
			"$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
			pm.cfg.Algorithm,
			Argon2Version,
			pm.cfg.Argon2.MemoryKiB,
			pm.cfg.Argon2.TimeCost,
			pm.cfg.Argon2.Threads,
			saltB64,
			tagB64,
		)
	case PasswordPBKDF2SHA256, PasswordPBKDF2SHA512:
		return fmt.Sprintf(
			"$%s$v=1$i=%d$%s$%s",
			pm.cfg.Algorithm,
			pm.cfg.PBKDF2Iterations,
			saltB64,
			tagB64,
		)
	default:
		return ""
	}
}

// Hash salts and hashes a plaintext password into a self-describing PHC format string.
func (pm *PasswordManager) Hash(password string) (string, error) {
	pwInput, err := pm.preparePasswordInput(password)
	defer ZeroBytes(pwInput)
	if err != nil {
		return "", err
	}
	salt, err := GenerateSalt(pm.cfg.SaltLength)
	if err != nil {
		return "", err
	}
	tag, err := pm.deriveWithSpec(PasswordInfo{
		Algorithm:   pm.cfg.Algorithm,
		Version:     Argon2Version,
		MemoryKiB:   pm.cfg.Argon2.MemoryKiB,
		Time:        pm.cfg.Argon2.TimeCost,
		Parallelism: pm.cfg.Argon2.Threads,
		Iterations:  pm.cfg.PBKDF2Iterations,
		SaltBytes:   len(salt),
		KeyBytes:    pm.cfg.KeyLength,
	}, pwInput, salt)
	if err != nil {
		return "", err
	}
	defer ZeroBytes(tag)
	return pm.encodePHC(salt, tag), nil
}

func (pm *PasswordManager) deriveWithSpec(info PasswordInfo, pwInput, salt []byte) ([]byte, error) {
	switch info.Algorithm {
	case PasswordArgon2id:
		return Argon2idKey(pwInput, salt, Argon2Params{
			MemoryKiB: info.MemoryKiB,
			TimeCost:  info.Time,
			Threads:   info.Parallelism,
			KeyLength: uint32(info.KeyBytes),
		})
	case PasswordArgon2i:
		return Argon2iKey(pwInput, salt, Argon2Params{
			MemoryKiB: info.MemoryKiB,
			TimeCost:  info.Time,
			Threads:   info.Parallelism,
			KeyLength: uint32(info.KeyBytes),
		})
	case PasswordPBKDF2SHA256:
		return PBKDF2Key(SHA256, pwInput, salt, info.Iterations, info.KeyBytes)
	case PasswordPBKDF2SHA512:
		return PBKDF2Key(SHA512, pwInput, salt, info.Iterations, info.KeyBytes)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, info.Algorithm)
	}
}

// Verify checks whether password matches encodedHash using constant-time tag comparison.
// It returns (false, nil) when the password does not match a valid encodedHash, and
// (false, err) when the password input or encodedHash is malformed or violates safety bounds.
func (pm *PasswordManager) Verify(encodedHash, password string) (bool, error) {
	parsed, err := parsePasswordHash(encodedHash)
	if err != nil {
		return false, err
	}
	pwInput, err := pm.preparePasswordInput(password)
	defer ZeroBytes(pwInput)
	if err != nil {
		return false, err
	}
	derived, err := pm.deriveWithSpec(parsed.info, pwInput, parsed.salt)
	defer ZeroBytes(derived)
	if err != nil {
		return false, err
	}
	return EqualBytes(derived, parsed.tag), nil
}

// VerifyOrDummy verifies password against encodedHash, or if encodedHash is empty
// (for example, when a username lookup returned no user), executes a full password derivation
// against a pre-generated dummy hash with the manager's configured work factors and returns (false, nil).
// This prevents attackers from enumerating valid usernames via login response timing.
func (pm *PasswordManager) VerifyOrDummy(encodedHash, password string) (bool, error) {
	if encodedHash == "" {
		_, err := pm.Verify(pm.dummyHash, password)
		if err != nil {
			return false, err
		}
		return false, nil
	}
	return pm.Verify(encodedHash, password)
}

// NeedsRehash reports whether encodedHash uses an older format, a different algorithm,
// smaller salt/tag sizes, or lower work factors than pm's current configuration.
func (pm *PasswordManager) NeedsRehash(encodedHash string) (bool, error) {
	info, err := InspectPasswordHash(encodedHash)
	if err != nil {
		return false, err
	}
	if info.LegacyFormat {
		return true, nil
	}
	if info.Algorithm != pm.cfg.Algorithm {
		return true, nil
	}
	if info.SaltBytes < pm.cfg.SaltLength || info.KeyBytes < pm.cfg.KeyLength {
		return true, nil
	}
	switch pm.cfg.Algorithm {
	case PasswordArgon2id, PasswordArgon2i:
		if info.MemoryKiB < pm.cfg.Argon2.MemoryKiB ||
			info.Time < pm.cfg.Argon2.TimeCost ||
			info.Parallelism != pm.cfg.Argon2.Threads {
			return true, nil
		}
	case PasswordPBKDF2SHA256, PasswordPBKDF2SHA512:
		if info.Iterations < pm.cfg.PBKDF2Iterations {
			return true, nil
		}
	}
	return false, nil
}

// VerifyAndUpgrade verifies password against encodedHash and, if valid and NeedsRehash(encodedHash)
// is true, automatically generates and returns an upgraded hash string under pm's current policy.
func (pm *PasswordManager) VerifyAndUpgrade(encodedHash, password string) (matched bool, upgradedHash string, err error) {
	ok, err := pm.Verify(encodedHash, password)
	if err != nil || !ok {
		return false, "", err
	}
	rehash, err := pm.NeedsRehash(encodedHash)
	if err != nil {
		return true, "", err
	}
	if !rehash {
		return true, "", nil
	}
	upgraded, err := pm.Hash(password)
	if err != nil {
		return true, "", err
	}
	return true, upgraded, nil
}

// HashPassword hashes password using DefaultPasswordConfig() (Argon2id, 64 MiB, t=3, p=4).
func HashPassword(password string) (string, error) {
	pm, err := NewPasswordManager()
	if err != nil {
		return "", err
	}
	return pm.Hash(password)
}

// VerifyPassword verifies password against any supported PHC or legacy encoded password hash.
func VerifyPassword(encodedHash, password string) (bool, error) {
	pm, err := NewPasswordManager()
	if err != nil {
		return false, err
	}
	return pm.Verify(encodedHash, password)
}

// PasswordNeedsRehash checks whether encodedHash needs to be upgraded to match DefaultPasswordConfig().
func PasswordNeedsRehash(encodedHash string) (bool, error) {
	pm, err := NewPasswordManager()
	if err != nil {
		return false, err
	}
	return pm.NeedsRehash(encodedHash)
}
