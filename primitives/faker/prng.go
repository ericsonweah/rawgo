package faker

import (
	"crypto/rand"
	"encoding/binary"
	"math"
	"math/bits"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultSeed is the canonical default seed ("RAWGO_26") used by New() and NewSeeded(0).
	DefaultSeed uint64 = 0x524157474f5f3236

	// DefaultMaxBatchSize bounds single-call slice/batch generation to prevent accidental OOM.
	DefaultMaxBatchSize = 100_000

	// DefaultMaxUniqueAttempts bounds retry loops when enforcing uniqueness constraints.
	DefaultMaxUniqueAttempts = 10_000
)

// DefaultReferenceTime returns the canonical deterministic anchor timestamp (2026-01-15T12:00:00Z)
// used when Config.ReferenceTime is omitted.
func DefaultReferenceTime() time.Time {
	return time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
}

// PRNGState captures the complete 256-bit state of a DeterministicPRNG so callers can
// checkpoint and restore exact pseudorandom sequences in tests.
type PRNGState [4]uint64

// DeterministicPRNG implements a portable, zero-allocation SplitMix64-seeded xoshiro256**
// pseudorandom number generator. Its bit-exact output sequence is guaranteed across all
// operating systems, CPU architectures, and Go versions.
//
// DeterministicPRNG satisfies math/rand/v2.Source (Uint64() uint64).
type DeterministicPRNG struct {
	s PRNGState
}

// NewDeterministicPRNG initializes a DeterministicPRNG from a 64-bit seed using SplitMix64.
func NewDeterministicPRNG(seed uint64) *DeterministicPRNG {
	var p DeterministicPRNG
	p.Seed(seed)
	return &p
}

// Seed resets the 256-bit state using SplitMix64 expansion of seed.
func (p *DeterministicPRNG) Seed(seed uint64) {
	z := seed
	for i := 0; i < 4; i++ {
		z += 0x9e3779b97f4a7c15
		x := z
		x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
		x = (x ^ (x >> 27)) * 0x94d049bb133111eb
		p.s[i] = x ^ (x >> 31)
	}
	if p.s[0] == 0 && p.s[1] == 0 && p.s[2] == 0 && p.s[3] == 0 {
		p.s[0] = DefaultSeed
	}
}

// State returns a snapshot of the current 256-bit PRNG state.
func (p *DeterministicPRNG) State() PRNGState {
	return p.s
}

// Restore sets the 256-bit PRNG state to st. If st is all zeros, DefaultSeed is used.
func (p *DeterministicPRNG) Restore(st PRNGState) {
	if st[0] == 0 && st[1] == 0 && st[2] == 0 && st[3] == 0 {
		p.Seed(DefaultSeed)
		return
	}
	p.s = st
}

// Uint64 returns the next pseudorandom uint64 in the xoshiro256** sequence.
func (p *DeterministicPRNG) Uint64() uint64 {
	result := bits.RotateLeft64(p.s[1]*5, 7) * 9
	t := p.s[1] << 17

	p.s[2] ^= p.s[0]
	p.s[3] ^= p.s[1]
	p.s[1] ^= p.s[2]
	p.s[0] ^= p.s[3]

	p.s[2] ^= t
	p.s[3] = bits.RotateLeft64(p.s[3], 45)
	return result
}

// Uint64N returns a uniform pseudorandom uint64 in [0, n) using Lemire's nearly-divisionless
// unbiased rejection method. If n == 0, it returns 0.
func (p *DeterministicPRNG) Uint64N(n uint64) uint64 {
	if n <= 1 {
		return 0
	}
	if n&(n-1) == 0 {
		return p.Uint64() & (n - 1)
	}
	x := p.Uint64()
	hi, lo := bits.Mul64(x, n)
	if lo < n {
		thresh := (-n) % n
		for lo < thresh {
			x = p.Uint64()
			hi, lo = bits.Mul64(x, n)
		}
	}
	return hi
}

// Float64 returns a uniform pseudorandom float64 in [0.0, 1.0) with 53 bits of significand precision.
func (p *DeterministicPRNG) Float64() float64 {
	return float64(p.Uint64()>>11) * (1.0 / (1 << 53))
}

// Read fills buf with pseudorandom bytes derived from Uint64().
func (p *DeterministicPRNG) Read(buf []byte) {
	i := 0
	for ; i+8 <= len(buf); i += 8 {
		binary.LittleEndian.PutUint64(buf[i:i+8], p.Uint64())
	}
	if i < len(buf) {
		rem := p.Uint64()
		for ; i < len(buf); i++ {
			buf[i] = byte(rem)
			rem >>= 8
		}
	}
}

// ForkMix derives a deterministic child seed from a base state and streamIndex.
func (p *DeterministicPRNG) ForkSeed(streamIndex uint64) uint64 {
	z := p.s[0] ^ bits.RotateLeft64(p.s[1], 13) ^ bits.RotateLeft64(p.s[2], 29) ^ bits.RotateLeft64(p.s[3], 47)
	z ^= (streamIndex + 1) * 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// ProviderFunc is a custom generator callback registered on a Faker instance.
type ProviderFunc func(f *Faker) (any, error)

// Config configures a Faker instance.
type Config struct {
	// Seed initializes the deterministic PRNG. When Seed == 0, DefaultSeed is used.
	Seed uint64
	// Locale selects the primary locale catalog (e.g. "en_US", "en_GB", "fr_FR", "de_DE", "es_ES", "ja_JP").
	Locale string
	// FallbackLocale selects the fallback locale catalog when a key is absent (defaults to "en_US").
	FallbackLocale string
	// ReferenceTime anchors relative temporal generators (PastTime, FutureTime, BirthDate, UUIDv7, ULID).
	// Defaults to DefaultReferenceTime() (2026-01-15T12:00:00Z) for reproducible temporal fixtures.
	ReferenceTime time.Time
	// MaxBatchSize bounds single-call batch/slice counts (defaults to DefaultMaxBatchSize = 100,000).
	MaxBatchSize int
	// MaxUniqueAttempts bounds uniqueness retry loops (defaults to DefaultMaxUniqueAttempts = 10,000).
	MaxUniqueAttempts int
}

// DefaultConfig returns the standard deterministic Config.
func DefaultConfig() Config {
	return Config{
		Seed:              DefaultSeed,
		Locale:            LocaleEnUS,
		FallbackLocale:    LocaleEnUS,
		ReferenceTime:     DefaultReferenceTime(),
		MaxBatchSize:      DefaultMaxBatchSize,
		MaxUniqueAttempts: DefaultMaxUniqueAttempts,
	}
}

// Faker is a concurrency-safe, locale-aware, deterministic synthetic data generator.
// Each Faker instance owns its own PRNG state, locale catalog overrides, custom providers,
// and scoped uniqueness sets, requiring zero global state.
type Faker struct {
	mu                sync.Mutex
	prng              DeterministicPRNG
	initialSeed       uint64
	locale            string
	fallbackLocale    string
	primaryCatalog    *LocaleCatalog
	fallbackCatalog   *LocaleCatalog
	customLocales     map[string]*LocaleCatalog
	customProviders   map[string]ProviderFunc
	uniqueTrackers    map[string]map[any]struct{}
	seqCounters       map[string]uint64
	refTime           time.Time
	maxBatchSize      int
	maxUniqueAttempts int
}

// New constructs a deterministic Faker using DefaultConfig() (Seed = DefaultSeed, Locale = "en_US").
func New() *Faker {
	return NewWithConfig(DefaultConfig())
}

// NewSeeded constructs a deterministic Faker initialized with seed and Locale = "en_US".
func NewSeeded(seed uint64) *Faker {
	cfg := DefaultConfig()
	if seed != 0 {
		cfg.Seed = seed
	}
	return NewWithConfig(cfg)
}

// NewRandom constructs a Faker initialized with a non-deterministic seed from crypto/rand
// and ReferenceTime set to time.Now().UTC().
//
// Note: Even when seeded from crypto/rand, Faker outputs are synthetic test fixtures and must
// NEVER be used as cryptographic keys, passwords, or authentication tokens.
func NewRandom() *Faker {
	var b [8]byte
	_, _ = rand.Read(b[:])
	seed := binary.LittleEndian.Uint64(b[:])
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	cfg := DefaultConfig()
	cfg.Seed = seed
	cfg.ReferenceTime = time.Now().UTC()
	return NewWithConfig(cfg)
}

// NewWithConfig constructs a Faker from cfg, applying safe defaults for omitted fields.
func NewWithConfig(cfg Config) *Faker {
	seed := cfg.Seed
	if seed == 0 {
		seed = DefaultSeed
	}
	loc := normalizeLocaleTag(cfg.Locale)
	if loc == "" {
		loc = LocaleEnUS
	}
	fbLoc := normalizeLocaleTag(cfg.FallbackLocale)
	if fbLoc == "" {
		fbLoc = LocaleEnUS
	}
	refTime := cfg.ReferenceTime
	if refTime.IsZero() {
		refTime = DefaultReferenceTime()
	} else {
		refTime = refTime.UTC()
	}
	maxBatch := cfg.MaxBatchSize
	if maxBatch <= 0 {
		maxBatch = DefaultMaxBatchSize
	}
	maxUnique := cfg.MaxUniqueAttempts
	if maxUnique <= 0 {
		maxUnique = DefaultMaxUniqueAttempts
	}

	fbCat := builtinLocaleOrFallback(fbLoc)
	primCat, ok := builtinLocales[loc]
	if !ok {
		primCat = fbCat
	}

	f := &Faker{
		initialSeed:       seed,
		locale:            loc,
		fallbackLocale:    fbLoc,
		primaryCatalog:    primCat,
		fallbackCatalog:   fbCat,
		customLocales:     make(map[string]*LocaleCatalog),
		customProviders:   make(map[string]ProviderFunc),
		uniqueTrackers:    make(map[string]map[any]struct{}),
		seqCounters:       make(map[string]uint64),
		refTime:           refTime,
		maxBatchSize:      maxBatch,
		maxUniqueAttempts: maxUnique,
	}
	f.prng.Seed(seed)
	return f
}

// Seed resets the Faker's PRNG state to seed and clears scoped uniqueness trackers and sequence counters.
func (f *Faker) Seed(seed uint64) {
	if seed == 0 {
		seed = DefaultSeed
	}
	f.mu.Lock()
	f.initialSeed = seed
	f.prng.Seed(seed)
	clear(f.uniqueTrackers)
	clear(f.seqCounters)
	f.mu.Unlock()
}

// InitialSeed returns the 64-bit seed most recently used to initialize or reset this Faker.
func (f *Faker) InitialSeed() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initialSeed
}

// SaveState snapshots the current 256-bit PRNG state for deterministic replay.
func (f *Faker) SaveState() PRNGState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prng.State()
}

// RestoreState restores a previously captured 256-bit PRNG state.
func (f *Faker) RestoreState(st PRNGState) {
	f.mu.Lock()
	f.prng.Restore(st)
	f.mu.Unlock()
}

// Locale returns the configured primary locale code.
func (f *Faker) Locale() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.locale
}

// ReferenceTime returns the anchor timestamp used for relative temporal generation.
func (f *Faker) ReferenceTime() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refTime
}

// SetReferenceTime updates the anchor timestamp used for relative temporal generation.
func (f *Faker) SetReferenceTime(t time.Time) {
	f.mu.Lock()
	f.refTime = t.UTC()
	f.mu.Unlock()
}

// MaxBatchSize returns the maximum single-call batch size permitted by this Faker.
func (f *Faker) MaxBatchSize() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxBatchSize
}

// Fork creates an independent child Faker whose seed is deterministically derived from
// this Faker's initial seed and streamIndex, without mutating the parent Faker's PRNG sequence!
// Forked Fakers share registered custom locales and providers by value copy and can be used
// concurrently across goroutines without lock contention.
func (f *Faker) Fork(streamIndex uint64) *Faker {
	f.mu.Lock()
	var base DeterministicPRNG
	base.Seed(f.initialSeed)
	childSeed := base.ForkSeed(streamIndex)

	child := &Faker{
		initialSeed:       childSeed,
		locale:            f.locale,
		fallbackLocale:    f.fallbackLocale,
		primaryCatalog:    f.primaryCatalog,
		fallbackCatalog:   f.fallbackCatalog,
		customLocales:     make(map[string]*LocaleCatalog, len(f.customLocales)),
		customProviders:   make(map[string]ProviderFunc, len(f.customProviders)),
		uniqueTrackers:    make(map[string]map[any]struct{}),
		seqCounters:       make(map[string]uint64),
		refTime:           f.refTime,
		maxBatchSize:      f.maxBatchSize,
		maxUniqueAttempts: f.maxUniqueAttempts,
	}
	for k, v := range f.customLocales {
		child.customLocales[k] = v
	}
	for k, v := range f.customProviders {
		child.customProviders[k] = v
	}
	f.mu.Unlock()

	child.prng.Seed(childSeed)
	return child
}

// WithLocale returns a forked Faker configured to use locale (with fallback to FallbackLocale).
func (f *Faker) WithLocale(locale string) *Faker {
	loc := normalizeLocaleTag(locale)
	if loc == "" {
		loc = LocaleEnUS
	}
	f.mu.Lock()
	child := &Faker{
		prng:              f.prng,
		initialSeed:       f.initialSeed,
		locale:            loc,
		fallbackLocale:    f.fallbackLocale,
		fallbackCatalog:   f.fallbackCatalog,
		customLocales:     make(map[string]*LocaleCatalog, len(f.customLocales)),
		customProviders:   make(map[string]ProviderFunc, len(f.customProviders)),
		uniqueTrackers:    make(map[string]map[any]struct{}),
		seqCounters:       make(map[string]uint64),
		refTime:           f.refTime,
		maxBatchSize:      f.maxBatchSize,
		maxUniqueAttempts: f.maxUniqueAttempts,
	}
	for k, v := range f.customLocales {
		child.customLocales[k] = v
	}
	for k, v := range f.customProviders {
		child.customProviders[k] = v
	}
	if custom, ok := child.customLocales[loc]; ok {
		child.primaryCatalog = custom
	} else if builtin, ok := builtinLocales[loc]; ok {
		child.primaryCatalog = builtin
	} else {
		child.primaryCatalog = child.fallbackCatalog
	}
	f.mu.Unlock()
	return child
}

// ResetUnique clears recorded values for the specified uniqueness scope (or all scopes if scope == "*").
func (f *Faker) ResetUnique(scope string) {
	f.mu.Lock()
	if scope == "*" || scope == "" {
		clear(f.uniqueTrackers)
	} else {
		delete(f.uniqueTrackers, scope)
	}
	f.mu.Unlock()
}

// NextSequence increments and returns the monotonic 1-based counter for scope.
func (f *Faker) NextSequence(scope string) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seqCounters[scope]++
	return f.seqCounters[scope]
}

// RegisterProvider registers a named custom generator function on this Faker instance.
func (f *Faker) RegisterProvider(name string, fn ProviderFunc) error {
	clean := strings.TrimSpace(name)
	if clean == "" || fn == nil {
		return ErrUnknownProvider
	}
	f.mu.Lock()
	f.customProviders[clean] = fn
	f.mu.Unlock()
	return nil
}

// GenerateCustom invokes a named custom ProviderFunc registered via RegisterProvider.
func (f *Faker) GenerateCustom(name string) (any, error) {
	clean := strings.TrimSpace(name)
	f.mu.Lock()
	fn, ok := f.customProviders[clean]
	f.mu.Unlock()
	if !ok {
		return nil, ErrUnknownProvider
	}
	return fn(f)
}

func (f *Faker) nextUint64() uint64 {
	f.mu.Lock()
	v := f.prng.Uint64()
	f.mu.Unlock()
	return v
}

func (f *Faker) nextUint64N(n uint64) uint64 {
	f.mu.Lock()
	v := f.prng.Uint64N(n)
	f.mu.Unlock()
	return v
}

func (f *Faker) nextFloat64() float64 {
	f.mu.Lock()
	v := f.prng.Float64()
	f.mu.Unlock()
	return v
}

func (f *Faker) nextNormalFloat64() float64 {
	f.mu.Lock()
	u1 := f.prng.Float64()
	if u1 <= 1e-15 {
		u1 = 1e-15
	}
	u2 := f.prng.Float64()
	f.mu.Unlock()
	return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
}
