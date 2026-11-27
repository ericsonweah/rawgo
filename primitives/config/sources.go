package config

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"strconv"
	"strings"
)

// DefaultMaxFileBytes is the default maximum byte size (4 MiB) accepted from a
// configuration file or stream unless overridden via WithMaxFileBytes.
const DefaultMaxFileBytes int64 = 4 << 20

// Source represents a structured or flat configuration provider evaluated during
// LoadSources, Reload, or Replace.
type Source interface {
	LoadSource(ctx context.Context, dst *LayerBuilder) error
}

// FileWatchSource is an optional interface implemented by file-backed Sources so
// Config.Watch can monitor their underlying paths for changes.
type FileWatchSource interface {
	WatchedFiles() []string
}

type namedSource interface {
	SourceName() string
}

// LoaderFunc populates flat key/value entries into a configuration map.
// LoaderFunc also implements Source so legacy loaders and structured Sources
// compose seamlessly in the same pipeline.
type LoaderFunc func(dst map[string]string) error

// LoadSource implements Source for any LoaderFunc.
func (fn LoaderFunc) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if fn == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stage := make(map[string]string)
	if err := fn(stage); err != nil {
		return err
	}
	for k, v := range stage {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// CustomSource wraps an application-defined provider function (such as a database,
// HTTP endpoint, or external secret-manager adapter) as a named Source.
func CustomSource(name string, fn func(ctx context.Context, dst *LayerBuilder) error) Source {
	if strings.TrimSpace(name) == "" {
		name = "custom"
	}
	return &customSource{name: name, fn: fn}
}

type customSource struct {
	name string
	fn   func(ctx context.Context, dst *LayerBuilder) error
}

func (s *customSource) SourceName() string { return s.name }

func (s *customSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if s.fn == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fn(ctx, dst)
}

// Defaults supplies structured or flat default values (e.g. nested map[string]any).
func Defaults(values map[string]any) Source {
	return &mapSource{name: "defaults", values: values}
}

// FlatDefaults supplies flat string default key/value pairs as a Source.
func FlatDefaults(values map[string]string) Source {
	return &flatMapSource{name: "defaults", values: values}
}

// MapSource supplies in-memory structured values as an explicit configuration layer.
func MapSource(values map[string]any) Source {
	return &mapSource{name: "map", values: values}
}

// FlatMapSource supplies in-memory flat string values as an explicit configuration layer.
func FlatMapSource(values map[string]string) Source {
	return &flatMapSource{name: "map", values: values}
}

type mapSource struct {
	name   string
	values map[string]any
}

func (s *mapSource) SourceName() string { return s.name }

func (s *mapSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for k, v := range s.values {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

type flatMapSource struct {
	name   string
	values map[string]string
}

func (s *flatMapSource) SourceName() string { return s.name }

func (s *flatMapSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for k, v := range s.values {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// StructDefaults extracts initial default values from a Go struct value (using field
// values when non-zero, or `config:"...,default=..."` tag defaults) as a Source layer.
func StructDefaults(v any) Source {
	return &structDefaultsSource{sample: v}
}

type structDefaultsSource struct {
	sample any
}

func (s *structDefaultsSource) SourceName() string { return "struct-defaults" }

func (s *structDefaultsSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.sample == nil {
		return nil
	}
	rv := reflect.ValueOf(s.sample)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return &DecodeError{Code: ErrCodeDecodeTarget, Message: "StructDefaults requires a struct or pointer to struct"}
	}
	return extractStructDefaults(rv, "", "config", dst)
}

func extractStructDefaults(rv reflect.Value, prefix, tagName string, dst *LayerBuilder) error {
	meta := getStructMeta(rv.Type(), tagName)
	for _, f := range meta.fields {
		fv := rv.FieldByIndex(f.index)
		fullPath := f.name
		if prefix != "" && !f.anonymous {
			fullPath = prefix + "." + f.name
		} else if prefix != "" && f.anonymous {
			fullPath = prefix
		}

		// Dereference non-nil pointer to struct
		deref := fv
		for deref.Kind() == reflect.Pointer {
			if deref.IsNil() {
				break
			}
			deref = deref.Elem()
		}
		if deref.IsValid() && deref.Kind() == reflect.Struct && !isScalarStructType(deref.Type()) {
			if err := extractStructDefaults(deref, fullPath, tagName, dst); err != nil {
				return err
			}
			continue
		}
		// If pointer to struct is nil, still inspect struct type for tag defaults
		if fv.Kind() == reflect.Pointer && fv.IsNil() && fv.Type().Elem().Kind() == reflect.Struct && !isScalarStructType(fv.Type().Elem()) {
			zeroSub := reflect.Zero(fv.Type().Elem())
			if err := extractStructDefaults(zeroSub, fullPath, tagName, dst); err != nil {
				return err
			}
			continue
		}

		if !fv.IsZero() {
			if f.sensitive {
				if err := dst.SetSensitive(fullPath, fv.Interface()); err != nil {
					return err
				}
			} else {
				if err := dst.Set(fullPath, fv.Interface()); err != nil {
					return err
				}
			}
		} else if f.hasDefault {
			if f.sensitive {
				if err := dst.SetSensitive(fullPath, f.defaultVal); err != nil {
					return err
				}
			} else {
				if err := dst.Set(fullPath, f.defaultVal); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// JSONOption configures JSON file, reader, byte-slice, and fs.FS sources.
type JSONOption func(*jsonSourceConfig)

type jsonSourceConfig struct {
	optional bool
	maxBytes int64
}

func defaultJSONSourceConfig() jsonSourceConfig {
	return jsonSourceConfig{
		maxBytes: DefaultMaxFileBytes,
	}
}

// WithOptional marks a file-based source as optional so os.ErrNotExist is ignored cleanly.
func WithOptional() JSONOption {
	return func(c *jsonSourceConfig) {
		c.optional = true
	}
}

// WithMaxFileBytes overrides DefaultMaxFileBytes for bounded JSON reading.
func WithMaxFileBytes(n int64) JSONOption {
	return func(c *jsonSourceConfig) {
		if n > 0 {
			c.maxBytes = n
		}
	}
}

// JSONFile loads structured JSON configuration from an OS file path with regular-file
// validation, bounded byte size protection, exact 64-bit integer preservation, and
// full nested map/slice preservation.
func JSONFile(path string, opts ...JSONOption) Source {
	cfg := defaultJSONSourceConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &jsonFileSource{path: path, cfg: cfg}
}

type jsonFileSource struct {
	path string
	cfg  jsonSourceConfig
}

func (s *jsonFileSource) SourceName() string { return "json:" + s.path }

func (s *jsonFileSource) WatchedFiles() []string { return []string{s.path} }

func (s *jsonFileSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, ok, err := readBoundedRegularFile(s.path, s.cfg.optional, s.cfg.maxBytes)
	if err != nil || !ok {
		return err
	}
	raw, err := decodeStrictJSONBytes(data, s.path)
	if err != nil {
		return err
	}
	for k, v := range raw {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// JSONBytes loads structured JSON configuration from an in-memory byte slice.
func JSONBytes(data []byte, opts ...JSONOption) Source {
	cfg := defaultJSONSourceConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	cp := append([]byte(nil), data...)
	return &jsonBytesSource{data: cp, cfg: cfg}
}

type jsonBytesSource struct {
	data []byte
	cfg  jsonSourceConfig
}

func (s *jsonBytesSource) SourceName() string { return "json:bytes" }

func (s *jsonBytesSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if int64(len(s.data)) > s.cfg.maxBytes {
		return &AccessError{
			Key:          "json:bytes",
			Code:         ErrCodeFileLimit,
			ExpectedType: "json",
			Detail:       fmt.Sprintf("payload exceeds max %d bytes", s.cfg.maxBytes),
		}
	}
	raw, err := decodeStrictJSONBytes(s.data, "json:bytes")
	if err != nil {
		return err
	}
	for k, v := range raw {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// JSONReader loads structured JSON configuration from an io.Reader with bounded memory consumption.
// Note: Because an io.Reader stream is consumed once, prefer JSONFile, JSONFS, or JSONBytes when
// repeated Reload calls are needed, or wrap a factory in CustomSource.
func JSONReader(r io.Reader, opts ...JSONOption) Source {
	cfg := defaultJSONSourceConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &jsonReaderSource{r: r, cfg: cfg}
}

type jsonReaderSource struct {
	r   io.Reader
	cfg jsonSourceConfig
}

func (s *jsonReaderSource) SourceName() string { return "json:reader" }

func (s *jsonReaderSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.r == nil {
		return errors.New("config: nil JSON reader")
	}
	data, err := readBoundedStream(s.r, "json:reader", s.cfg.maxBytes)
	if err != nil {
		return err
	}
	raw, err := decodeStrictJSONObject(bytes.NewReader(data), "json:reader")
	if err != nil {
		return err
	}
	for k, v := range raw {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// JSONFS loads structured JSON configuration from any standard io/fs.FS (e.g. embed.FS,
// os.DirFS, or testing/fstest.MapFS).
func JSONFS(fsys fs.FS, path string, opts ...JSONOption) Source {
	cfg := defaultJSONSourceConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &jsonFSSource{fsys: fsys, path: path, cfg: cfg}
}

type jsonFSSource struct {
	fsys fs.FS
	path string
	cfg  jsonSourceConfig
}

func (s *jsonFSSource) SourceName() string { return "json:fs:" + s.path }

func (s *jsonFSSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.fsys == nil {
		return errors.New("config: nil fs.FS")
	}
	f, err := s.fsys.Open(s.path)
	if err != nil {
		if s.cfg.optional && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("config: open json fs %q: %w", s.path, err)
	}
	defer f.Close()

	if info, statErr := f.Stat(); statErr == nil {
		if info.IsDir() || !info.Mode().IsRegular() {
			return &AccessError{Key: s.path, Code: ErrCodeIrregularFile, ExpectedType: "regular file", Detail: "not a regular file"}
		}
		if info.Size() > s.cfg.maxBytes {
			return &AccessError{
				Key:          s.path,
				Code:         ErrCodeFileLimit,
				ExpectedType: "regular file",
				Detail:       fmt.Sprintf("file size %d exceeds max %d bytes", info.Size(), s.cfg.maxBytes),
			}
		}
	}

	data, err := readBoundedStream(f, s.path, s.cfg.maxBytes)
	if err != nil {
		return err
	}
	raw, err := decodeStrictJSONObject(bytes.NewReader(data), s.path)
	if err != nil {
		return err
	}
	for k, v := range raw {
		if err := dst.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// EnvOption configures OS environment variable loading.
type EnvOption func(*envSourceConfig)

type envSourceConfig struct {
	stripPrefix bool
	mapper      EnvKeyMapper
	environFunc func() []string
	allowlist   map[string]bool
}

// WithStripPrefix controls whether the matched prefix is stripped from loaded env keys (default true).
func WithStripPrefix(strip bool) EnvOption {
	return func(c *envSourceConfig) {
		c.stripPrefix = strip
	}
}

// WithEnvKeyMapper transforms each incoming environment key (after optional prefix stripping)
// into a canonical configuration key or dot-path (for example mapping "__" to ".").
func WithEnvKeyMapper(mapper EnvKeyMapper) EnvOption {
	return func(c *envSourceConfig) {
		c.mapper = mapper
	}
}

// WithEnviron supplies an explicit environment slice (such as in isolated tests)
// instead of reading os.Environ().
func WithEnviron(entries []string) EnvOption {
	cp := append([]string(nil), entries...)
	return func(c *envSourceConfig) {
		c.environFunc = func() []string { return cp }
	}
}

// WithEnvAllowlist restricts loaded environment keys (after optional prefix stripping)
// to an explicit set of permitted keys, preventing untrusted ambient variable injection.
func WithEnvAllowlist(keys ...string) EnvOption {
	return func(c *envSourceConfig) {
		c.allowlist = make(map[string]bool, len(keys))
		for _, k := range keys {
			c.allowlist[normalizeFlatKey(k)] = true
		}
	}
}

// Env loads environment variables as a Source. By default, if prefix is non-empty,
// only variables matching prefix (case-insensitively) are loaded and the prefix is stripped.
func Env(prefix string, opts ...EnvOption) Source {
	cfg := envSourceConfig{
		stripPrefix: true,
		environFunc: os.Environ,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &envSource{
		prefix: strings.ToUpper(strings.TrimSpace(prefix)),
		cfg:    cfg,
	}
}

type envSource struct {
	prefix string
	cfg    envSourceConfig
}

func (s *envSource) SourceName() string {
	if s.prefix == "" {
		return "env"
	}
	return "env:" + s.prefix
}

func (s *envSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, kv := range s.cfg.environFunc() {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		rawK := kv[:eq]
		rawV := kv[eq+1:]
		if s.prefix != "" {
			if !hasPrefixFoldASCII(rawK, s.prefix) {
				continue
			}
			if s.cfg.stripPrefix {
				rawK = rawK[len(s.prefix):]
			}
		}
		if strings.TrimSpace(rawK) == "" {
			continue
		}
		targetKey := rawK
		if s.cfg.mapper != nil {
			targetKey = s.cfg.mapper(rawK)
		}
		if len(s.cfg.allowlist) > 0 {
			if !s.cfg.allowlist[normalizeFlatKey(targetKey)] {
				continue
			}
		}
		if err := dst.Set(targetKey, rawV); err != nil {
			return err
		}
	}
	return nil
}

// FlagOption configures command-line flag.FlagSet integration.
type FlagOption func(*flagSourceConfig)

type flagSourceConfig struct {
	includeUnsetDefaults bool
	keyMapper            func(flagName string) string
}

// WithIncludeFlagDefaults instructs FlagSet to also populate unset flag default values
// ONLY when no earlier configuration layer has already set that key. Explicitly passed
// command-line flags always override earlier layers.
func WithIncludeFlagDefaults() FlagOption {
	return func(c *flagSourceConfig) {
		c.includeUnsetDefaults = true
	}
}

// WithFlagKeyMapper customizes how flag names (e.g. "http-port") map to config paths
// (default replaces '-' with '_' while preserving '.' namespace separators).
func WithFlagKeyMapper(fn func(flagName string) string) FlagOption {
	return func(c *flagSourceConfig) {
		c.keyMapper = fn
	}
}

// FlagSet integrates a standard library *flag.FlagSet. By default, ONLY flags explicitly
// provided on the command line (via fs.Visit) are applied so unset flag defaults never
// accidentally overwrite JSON or environment configuration layers.
func FlagSet(fs *flag.FlagSet, opts ...FlagOption) Source {
	cfg := flagSourceConfig{
		keyMapper: defaultFlagKeyMapper,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &flagSetSource{fs: fs, cfg: cfg}
}

func defaultFlagKeyMapper(name string) string {
	return strings.ReplaceAll(strings.TrimSpace(name), "-", "_")
}

type flagSetSource struct {
	fs  *flag.FlagSet
	cfg flagSourceConfig
}

func (s *flagSetSource) SourceName() string {
	if s.fs == nil || s.fs.Name() == "" {
		return "flags"
	}
	return "flags:" + s.fs.Name()
}

func (s *flagSetSource) LoadSource(ctx context.Context, dst *LayerBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.fs == nil {
		return nil
	}
	visited := make(map[string]bool)
	var visitErr error
	s.fs.Visit(func(f *flag.Flag) {
		if visitErr != nil {
			return
		}
		visited[f.Name] = true
		key := f.Name
		if s.cfg.keyMapper != nil {
			key = s.cfg.keyMapper(f.Name)
		}
		visitErr = dst.Set(key, extractFlagValue(f))
	})
	if visitErr != nil {
		return visitErr
	}

	if s.cfg.includeUnsetDefaults {
		defBuilder := &LayerBuilder{
			sourceName:     dst.sourceName + ":defaults",
			state:          dst.state,
			asDefaultsOnly: true,
		}
		s.fs.VisitAll(func(f *flag.Flag) {
			if visitErr != nil || visited[f.Name] || f.DefValue == "" {
				return
			}
			key := f.Name
			if s.cfg.keyMapper != nil {
				key = s.cfg.keyMapper(f.Name)
			}
			visitErr = defBuilder.Set(key, f.DefValue)
		})
	}
	return visitErr
}

func extractFlagValue(f *flag.Flag) any {
	if getter, ok := f.Value.(flag.Getter); ok {
		if got := getter.Get(); got != nil {
			return got
		}
	}
	return f.Value.String()
}

// ============================================================================
// Backward-Compatible LoaderFunc Constructors
// ============================================================================

// WithDefaults supplies default flat key/value pairs.
func WithDefaults(defaults map[string]string) LoaderFunc {
	return func(dst map[string]string) error {
		for k, v := range defaults {
			norm := normalizeFlatKey(k)
			if norm != "" {
				dst[norm] = v
			}
		}
		return nil
	}
}

// WithMap supplies explicit flat key/value pairs.
func WithMap(values map[string]string) LoaderFunc {
	return WithDefaults(values)
}

// WithEnv loads OS environment variables. If prefix is non-empty (e.g. "RAWGO_"),
// only variables starting with that prefix are loaded, and stripPrefix controls
// whether the prefix is stripped from the resulting key.
func WithEnv(prefix string, stripPrefix bool) LoaderFunc {
	normPrefix := strings.ToUpper(prefix)
	return func(dst map[string]string) error {
		for _, kv := range os.Environ() {
			eq := strings.IndexByte(kv, '=')
			if eq <= 0 {
				continue
			}
			k := kv[:eq]
			if normPrefix != "" {
				// Zero-allocation case-insensitive prefix filter skips non-matching env vars!
				if !hasPrefixFoldASCII(k, normPrefix) {
					continue
				}
				if stripPrefix {
					k = k[len(normPrefix):]
				}
			}
			upperK := normalizeFlatKey(k)
			if upperK != "" {
				dst[upperK] = kv[eq+1:]
			}
		}
		return nil
	}
}

func hasPrefixFoldASCII(s, upperPrefix string) bool {
	if len(s) < len(upperPrefix) {
		return false
	}
	for i := 0; i < len(upperPrefix); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c != upperPrefix[i] {
			return false
		}
	}
	return true
}

// WithDotEnvFile loads flat key/value pairs from a basic .env formatted file.
// For full multi-file dotenv layering, variable expansion, quoting, and .env.example
// verification, compose the standalone rawgo-dotenv primitive at the application/MVC boundary.
func WithDotEnvFile(path string, optional bool) LoaderFunc {
	return func(dst map[string]string) error {
		data, ok, err := readBoundedRegularFile(path, optional, DefaultMaxFileBytes)
		if err != nil {
			return fmt.Errorf("config: open dotenv %q: %w", path, err)
		}
		if !ok {
			return nil
		}
		parsed, err := ParseDotEnv(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("config: parse dotenv %q: %w", path, err)
		}
		for k, v := range parsed {
			dst[k] = v
		}
		return nil
	}
}

// ParseDotEnv parses a basic .env stream into normalized uppercase keys and string values.
func ParseDotEnv(r io.Reader) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(io.LimitReader(r, DefaultMaxFileBytes))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: missing '=' assignment", lineNo)
		}
		rawKey := strings.TrimSpace(line[:eq])
		if rawKey == "" || strings.ContainsAny(rawKey, " \t\"'") {
			return nil, fmt.Errorf("line %d: invalid key %q", lineNo, rawKey)
		}
		rawVal := strings.TrimSpace(line[eq+1:])
		val, err := parseDotEnvValue(rawVal, lineNo)
		if err != nil {
			return nil, err
		}
		out[normalizeFlatKey(rawKey)] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseDotEnvValue(raw string, lineNo int) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw[0] == '"' {
		if len(raw) < 2 || raw[len(raw)-1] != '"' {
			return "", fmt.Errorf("line %d: unterminated double-quoted value", lineNo)
		}
		inner := raw[1 : len(raw)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				default:
					b.WriteByte(inner[i])
				}
			} else {
				b.WriteByte(inner[i])
			}
		}
		return b.String(), nil
	}
	if raw[0] == '\'' {
		if len(raw) < 2 || raw[len(raw)-1] != '\'' {
			return "", fmt.Errorf("line %d: unterminated single-quoted value", lineNo)
		}
		return raw[1 : len(raw)-1], nil
	}
	if idx := strings.Index(raw, " #"); idx >= 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	return raw, nil
}

// WithJSONFile loads configuration from a JSON file into flat keys (e.g.
// {"http": {"port": 8080}} -> "HTTP_PORT": "8080") with regular-file and bounded-size safety.
// For full hierarchical slice/map/null preservation and Reload file tracking, prefer JSONFile.
func WithJSONFile(path string, optional bool) LoaderFunc {
	return func(dst map[string]string) error {
		data, ok, err := readBoundedRegularFile(path, optional, DefaultMaxFileBytes)
		if err != nil {
			return fmt.Errorf("config: read json %q: %w", path, err)
		}
		if !ok {
			return nil
		}
		raw, err := decodeStrictJSONBytes(data, path)
		if err != nil {
			return err
		}
		flattenJSON("", raw, dst)
		return nil
	}
}

func flattenJSON(prefix string, m map[string]any, dst map[string]string) {
	for k, v := range m {
		fullKey := normalizeFlatKey(k)
		if prefix != "" {
			fullKey = prefix + "_" + fullKey
		}
		switch typed := v.(type) {
		case map[string]any:
			flattenJSON(fullKey, typed, dst)
		case string:
			dst[fullKey] = typed
		case float64:
			if typed == float64(int64(typed)) {
				dst[fullKey] = strconv.FormatInt(int64(typed), 10)
			} else {
				dst[fullKey] = strconv.FormatFloat(typed, 'f', -1, 64)
			}
		case json.Number:
			dst[fullKey] = typed.String()
		case bool:
			if typed {
				dst[fullKey] = "true"
			} else {
				dst[fullKey] = "false"
			}
		case []any:
			parts := make([]string, 0, len(typed))
			for _, item := range typed {
				if s, ok := item.(string); ok {
					parts = append(parts, s)
				} else {
					parts = append(parts, fmt.Sprint(item))
				}
			}
			dst[fullKey] = strings.Join(parts, ",")
		case nil:
			// ignore null in flat string loader
		default:
			dst[fullKey] = fmt.Sprint(typed)
		}
	}
}

func readBoundedRegularFile(path string, optional bool, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, false, &AccessError{
			Key:          path,
			Code:         ErrCodeIrregularFile,
			ExpectedType: "regular file",
			Detail:       "path is not a regular file",
		}
	}
	size := info.Size()
	if size > maxBytes {
		return nil, false, &AccessError{
			Key:          path,
			Code:         ErrCodeFileLimit,
			ExpectedType: "regular file",
			Detail:       fmt.Sprintf("file size %d exceeds max %d bytes", size, maxBytes),
		}
	}
	// Pre-size single allocation buffer using Stat size (+1 byte sentinel to catch concurrent growth).
	if size >= 0 && size < maxBytes {
		buf := make([]byte, size+1)
		n, rErr := io.ReadFull(f, buf)
		if rErr == nil {
			// File grew concurrently beyond Stat() size; fall back to bounded stream read for remainder.
			rest, sErr := readBoundedStream(f, path, maxBytes-int64(n))
			if sErr != nil {
				return nil, false, sErr
			}
			return append(buf[:n], rest...), true, nil
		}
		if errors.Is(rErr, io.EOF) || errors.Is(rErr, io.ErrUnexpectedEOF) {
			return buf[:n], true, nil
		}
		return nil, false, rErr
	}
	data, err := readBoundedStream(f, path, maxBytes)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func readBoundedStream(r io.Reader, name string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, &AccessError{
			Key:          name,
			Code:         ErrCodeFileLimit,
			ExpectedType: "stream",
			Detail:       fmt.Sprintf("stream exceeds max %d bytes", maxBytes),
		}
	}
	return data, nil
}

// hasLargeNumericLiteral scans raw JSON bytes for a contiguous digit run >= 15 digits
// (near IEEE-754 float64 53-bit integer precision boundary) without allocating.
func hasLargeNumericLiteral(data []byte) bool {
	digits := 0
	inStr := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inStr {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			digits = 0
			continue
		}
		if c >= '0' && c <= '9' {
			digits++
			if digits >= 15 {
				return true
			}
		} else {
			digits = 0
		}
	}
	return false
}

func decodeStrictJSONBytes(data []byte, label string) (map[string]any, error) {
	if hasLargeNumericLiteral(data) {
		return decodeStrictJSONObject(bytes.NewReader(data), label)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("config: decode json %q: %w", label, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("config: decode json %q: top-level JSON value must be an object", label)
	}
	return raw, nil
}

func decodeStrictJSONObject(r io.Reader, label string) (map[string]any, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("config: decode json %q: %w", label, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("config: decode json %q: top-level JSON value must be an object", label)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("config: decode json %q: unexpected trailing JSON data", label)
	}
	return raw, nil
}
