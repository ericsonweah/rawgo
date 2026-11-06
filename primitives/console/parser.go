package console

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type resolvedFlagValue struct {
	Spec     FlagSpec
	Raw      []string
	Value    any
	Source   ValueSource
	IsSet    bool
	SetCount int
}

type resolvedArgValue struct {
	Spec   ArgSpec
	Raw    []string
	Value  any
	Source ValueSource
	IsSet  bool
}

type parseResult struct {
	Lineage           []*Command
	Target            *Command
	CommandPath       []string
	Format            OutputFormat
	FormatSource      ValueSource
	Flags             map[string]*resolvedFlagValue
	Args              map[string]*resolvedArgValue
	PositionalStrings []string
	HelpRequested     bool
	VersionRequested  bool
	DeprecatedNotices []string
}

// detectEarlyOutputFormat pre-scans args (prior to "--") and optional environment
// to determine the requested OutputFormat even when command resolution or flag parsing fails early.
func detectEarlyOutputFormat(args []string, env EnvLookup, cfg AppConfig, reqFormat OutputFormat) (OutputFormat, ValueSource, error) {
	format := cfg.DefaultFormat
	if format == "" {
		format = FormatText
	}
	source := ValueSourceDefault
	if reqFormat != "" {
		parsed, err := ParseOutputFormat(string(reqFormat))
		if err != nil {
			return FormatText, ValueSourceDefault, err
		}
		format = parsed
		source = ValueSourceFlag
	}

	if cfg.DisableGlobalFormatFlags {
		return format, source, nil
	}

	if env != nil {
		if envVal, ok := env("RAWGO_OUTPUT_FORMAT"); ok && strings.TrimSpace(envVal) != "" {
			parsed, err := ParseOutputFormat(envVal)
			if err != nil {
				return FormatText, ValueSourceEnv, &Error{
					Code:     CodeInvalidOutputFormat,
					Category: CategoryConfiguration,
					Message:  fmt.Sprintf("invalid RAWGO_OUTPUT_FORMAT=%q: supported formats are text, json, ndjson", SanitizeSingleLine(envVal)),
					Exit:     ExitUsage,
					Sentinel: ErrInvalidOutputFormat,
					Cause:    err,
				}
			}
			format = parsed
			source = ValueSourceEnv
		}
	}

	sawJSONBool := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			break
		}
		if tok == "--json" || tok == "--json=true" || tok == "--json=1" {
			format = FormatJSON
			source = ValueSourceFlag
			sawJSONBool = true
			continue
		}
		if tok == "--json=false" || tok == "--json=0" {
			if format == FormatJSON {
				format = FormatText
			}
			continue
		}
		if strings.HasPrefix(tok, "--format=") {
			rawVal := strings.TrimPrefix(tok, "--format=")
			parsed, err := ParseOutputFormat(rawVal)
			if err != nil {
				fallback := FormatText
				if sawJSONBool {
					fallback = FormatJSON
				}
				return fallback, ValueSourceFlag, &Error{
					Code:     CodeInvalidOutputFormat,
					Category: CategoryUsage,
					Message:  fmt.Sprintf("invalid --format value %q: supported formats are text, json, ndjson", SanitizeSingleLine(rawVal)),
					Exit:     ExitUsage,
					Sentinel: ErrInvalidOutputFormat,
					Cause:    err,
				}
			}
			format = parsed
			source = ValueSourceFlag
			continue
		}
		if tok == "--format" {
			if i+1 >= len(args) {
				fallback := FormatText
				if sawJSONBool {
					fallback = FormatJSON
				}
				return fallback, ValueSourceFlag, NewUsageError(
					CodeMissingFlagValue,
					ErrMissingFlagValue,
					"",
					"flag --format requires a value (text, json, or ndjson)",
					"",
					map[string]any{"flag": "format"},
					nil,
				)
			}
			rawVal := args[i+1]
			parsed, err := ParseOutputFormat(rawVal)
			if err != nil {
				fallback := FormatText
				if sawJSONBool {
					fallback = FormatJSON
				}
				return fallback, ValueSourceFlag, &Error{
					Code:     CodeInvalidOutputFormat,
					Category: CategoryUsage,
					Message:  fmt.Sprintf("invalid --format value %q: supported formats are text, json, ndjson", SanitizeSingleLine(rawVal)),
					Exit:     ExitUsage,
					Sentinel: ErrInvalidOutputFormat,
					Cause:    err,
				}
			}
			format = parsed
			source = ValueSourceFlag
			i++
		}
	}

	return format, source, nil
}

func buildActiveFlagTable(lineage []*Command, cfg AppConfig) (map[string]FlagSpec, map[rune]string) {
	byLong := make(map[string]FlagSpec)
	byShort := make(map[rune]string)

	if !cfg.DisableGlobalFormatFlags {
		fmtSpec := FlagSpec{
			Name:        "format",
			Type:        TypeString,
			Default:     string(cfg.DefaultFormat),
			EnvVar:      "RAWGO_OUTPUT_FORMAT",
			Persistent:  true,
			Choices:     []string{"text", "json", "ndjson"},
			Description: "Output format (text, json, ndjson)",
			Placeholder: "<format>",
		}
		jsonSpec := FlagSpec{
			Name:        "json",
			Type:        TypeBool,
			Default:     "false",
			Persistent:  true,
			Description: "Emit machine-readable JSON output (shorthand for --format=json)",
		}
		byLong["format"] = fmtSpec
		byLong["json"] = jsonSpec
	}

	for idx, cmd := range lineage {
		isLeaf := idx == len(lineage)-1
		for _, fl := range cmd.Flags {
			if !isLeaf && !fl.Persistent {
				continue
			}
			// If shadowing was explicitly allowed and a child redefines a flag with a different short flag,
			// clean up stale short flag mappings if needed.
			byLong[fl.Name] = fl
			if fl.Short != 0 {
				byShort[fl.Short] = fl.Name
			}
		}
	}
	return byLong, byShort
}

func findSubcommand(parent *Command, token string) *Command {
	for _, sub := range parent.Subcommands {
		if sub.Name == token {
			return sub
		}
		for _, al := range sub.Aliases {
			if al == token {
				return sub
			}
		}
	}
	return nil
}

func subcommandCandidateNames(parent *Command) []string {
	var names []string
	for _, sub := range parent.Subcommands {
		if sub.Hidden {
			continue
		}
		names = append(names, sub.Name)
		names = append(names, sub.Aliases...)
	}
	return names
}

func flagCandidateNames(byLong map[string]FlagSpec) []string {
	names := make([]string, 0, len(byLong))
	for k, fl := range byLong {
		if fl.Hidden {
			continue
		}
		names = append(names, "--"+k)
		if fl.Negatable {
			names = append(names, "--no-"+k)
		}
	}
	return names
}

func isNegativeNumberLiteral(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	c := s[1]
	if c < '0' || c > '9' {
		return false
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return true
	}
	return false
}

func isNegativeNumericOrDurationForType(s string, t FlagType) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	switch t {
	case TypeInt, TypeInt64, TypeFloat64, TypeIntSlice:
		return isNegativeNumberLiteral(s)
	case TypeDuration:
		if s[1] >= '0' && s[1] <= '9' {
			_, err := time.ParseDuration(s)
			return err == nil
		}
		return false
	case TypeCustom:
		return isNegativeNumberLiteral(s)
	default:
		return false
	}
}

func parseInvocation(root *Command, args []string, env EnvLookup, cfg AppConfig, initialFormat OutputFormat) (*parseResult, error) {
	lineage := []*Command{root}
	current := root
	cmdPath := []string{root.Name}

	byLong, byShort := buildActiveFlagTable(lineage, cfg)
	rawFlagInputs := make(map[string][]string)

	var positionalRaw []string
	afterDashDash := false
	helpRequested := false
	versionRequested := false

	// Check for built-in top-level "help" or "version" subcommands prior to flag scanning
	// or after root persistent flags.
	for i := 0; i < len(args); i++ {
		tok := args[i]

		if afterDashDash {
			positionalRaw = append(positionalRaw, tok)
			continue
		}

		if tok == "--" {
			afterDashDash = true
			continue
		}

		// Check built-in help flags before "--"
		if !cfg.DisableBuiltinHelp && (tok == "--help" || tok == "-h" || strings.HasPrefix(tok, "--help=")) {
			if strings.HasPrefix(tok, "--help=") {
				valStr := strings.TrimPrefix(tok, "--help=")
				b, err := parseBoolString(valStr)
				if err != nil {
					if !helpRequested {
						return nil, NewUsageError(
							CodeInvalidFlagValue,
							ErrInvalidFlagValue,
							strings.Join(cmdPath, " "),
							fmt.Sprintf("invalid boolean value %q for --help", SanitizeSingleLine(valStr)),
							"use --help or --help=true",
							map[string]any{"flag": "help"},
							err,
						)
					}
				}
				helpRequested = b
			} else {
				helpRequested = true
			}
			continue
		}

		// Check built-in version flag on root command
		if len(lineage) == 1 && !cfg.DisableBuiltinVersion && root.Version != "" && (tok == "--version" || strings.HasPrefix(tok, "--version=")) {
			if strings.HasPrefix(tok, "--version=") {
				valStr := strings.TrimPrefix(tok, "--version=")
				b, err := parseBoolString(valStr)
				if err != nil {
					return nil, NewUsageError(
						CodeInvalidFlagValue,
						ErrInvalidFlagValue,
						strings.Join(cmdPath, " "),
						fmt.Sprintf("invalid boolean value %q for --version", SanitizeSingleLine(valStr)),
						"",
						map[string]any{"flag": "version"},
						err,
					)
				}
				versionRequested = b
			} else {
				versionRequested = true
			}
			continue
		}

		// Single "-" is always a positional argument (stdin/stdout convention)
		if tok == "-" {
			positionalRaw = append(positionalRaw, tok)
			if cfg.StopAtFirstPositional {
				afterDashDash = true
			}
			continue
		}

		// Long flag (--...)
		if strings.HasPrefix(tok, "--") {
			namePart := tok[2:]
			hasEq := false
			eqVal := ""
			if eqIdx := strings.IndexByte(namePart, '='); eqIdx >= 0 {
				hasEq = true
				eqVal = namePart[eqIdx+1:]
				namePart = namePart[:eqIdx]
			}
			if namePart == "" {
				if helpRequested {
					continue
				}
				return nil, NewUsageError(
					CodeInvalidFlagSyntax,
					ErrInvalidFlagSyntax,
					strings.Join(cmdPath, " "),
					fmt.Sprintf("invalid flag syntax %q", SanitizeSingleLine(tok)),
					"",
					map[string]any{"token": SanitizeSingleLine(tok)},
					nil,
				)
			}

			spec, ok := byLong[namePart]
			isNegatedBool := false
			if !ok && strings.HasPrefix(namePart, "no-") {
				baseName := strings.TrimPrefix(namePart, "no-")
				if baseSpec, exists := byLong[baseName]; exists && baseSpec.Negatable && baseSpec.effectiveType() == TypeBool {
					spec = baseSpec
					ok = true
					isNegatedBool = true
				}
			}
			if !ok {
				if helpRequested {
					continue
				}
				sug := SuggestClosest("--"+namePart, flagCandidateNames(byLong), 2)
				return nil, NewUsageError(
					CodeUnknownFlag,
					ErrUnknownFlag,
					strings.Join(cmdPath, " "),
					fmt.Sprintf("unknown flag %q", "--"+SanitizeSingleLine(namePart)),
					formatDidYouMean(sug),
					map[string]any{"flag": SanitizeSingleLine(namePart)},
					nil,
				)
			}

			if spec.effectiveType() == TypeBool {
				valStr := "true"
				if isNegatedBool {
					if hasEq {
						b, err := parseBoolString(eqVal)
						if err != nil {
							if helpRequested {
								continue
							}
							return nil, NewUsageError(
								CodeInvalidFlagValue,
								ErrInvalidFlagValue,
								strings.Join(cmdPath, " "),
								fmt.Sprintf("invalid boolean value %q for --%s", RedactValue(spec.Name, eqVal, spec.isSensitive()), namePart),
								"use true or false",
								map[string]any{"flag": spec.Name},
								err,
							)
						}
						if b {
							valStr = "false"
						} else {
							valStr = "true"
						}
					} else {
						valStr = "false"
					}
				} else if hasEq {
					valStr = eqVal
				}
				rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], valStr)
				continue
			}

			// Non-boolean long flag
			if hasEq {
				rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], eqVal)
				continue
			}
			if i+1 >= len(args) {
				if helpRequested {
					continue
				}
				return nil, NewUsageError(
					CodeMissingFlagValue,
					ErrMissingFlagValue,
					strings.Join(cmdPath, " "),
					fmt.Sprintf("flag --%s requires a value", spec.Name),
					"",
					map[string]any{"flag": spec.Name},
					nil,
				)
			}
			nextTok := args[i+1]
			if err := validateNextTokenAsFlagValue(spec, "--"+spec.Name, nextTok, strings.Join(cmdPath, " ")); err != nil {
				if helpRequested {
					continue
				}
				return nil, err
			}
			rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], nextTok)
			i++
			continue
		}

		// Short flag or negative number literal (-...)
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			firstRune := []rune(tok[1:])[0]
			_, isRegisteredShort := byShort[firstRune]
			if !isRegisteredShort && isNegativeNumberLiteral(tok) {
				positionalRaw = append(positionalRaw, tok)
				if cfg.StopAtFirstPositional {
					afterDashDash = true
				}
				continue
			}

			shortBody := tok[1:]
			hasEq := false
			eqVal := ""
			if eqIdx := strings.IndexByte(shortBody, '='); eqIdx >= 0 {
				hasEq = true
				eqVal = shortBody[eqIdx+1:]
				shortBody = shortBody[:eqIdx]
			}
			runes := []rune(shortBody)

			if len(runes) == 1 {
				r := runes[0]
				longName, ok := byShort[r]
				if !ok {
					if helpRequested {
						continue
					}
					return nil, NewUsageError(
						CodeUnknownFlag,
						ErrUnknownFlag,
						strings.Join(cmdPath, " "),
						fmt.Sprintf("unknown short flag -%s", SanitizeSingleLine(string(r))),
						"",
						map[string]any{"short_flag": SanitizeSingleLine(string(r))},
						nil,
					)
				}
				spec := byLong[longName]
				if spec.effectiveType() == TypeBool {
					valStr := "true"
					if hasEq {
						valStr = eqVal
					}
					rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], valStr)
					continue
				}
				if hasEq {
					rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], eqVal)
					continue
				}
				if i+1 >= len(args) {
					if helpRequested {
						continue
					}
					return nil, NewUsageError(
						CodeMissingFlagValue,
						ErrMissingFlagValue,
						strings.Join(cmdPath, " "),
						fmt.Sprintf("flag -%c (--%s) requires a value", r, spec.Name),
						"",
						map[string]any{"flag": spec.Name, "short_flag": string(r)},
						nil,
					)
				}
				nextTok := args[i+1]
				if err := validateNextTokenAsFlagValue(spec, "-"+string(r), nextTok, strings.Join(cmdPath, " ")); err != nil {
					if helpRequested {
						continue
					}
					return nil, err
				}
				rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], nextTok)
				i++
				continue
			}

			// Multi-character single-hyphen token (e.g. -abc or -verbose)
			if !cfg.AllowShortBundles {
				if helpRequested {
					continue
				}
				hint := fmt.Sprintf("use --%s for long flags", SanitizeSingleLine(shortBody))
				if _, exists := byLong[shortBody]; exists {
					hint = fmt.Sprintf("did you mean \"--%s\"?", shortBody)
				}
				return nil, NewUsageError(
					CodeInvalidFlagSyntax,
					ErrInvalidFlagSyntax,
					strings.Join(cmdPath, " "),
					fmt.Sprintf("invalid single-hyphen multi-character flag %q (short-flag bundling is disabled)", SanitizeSingleLine(tok)),
					hint,
					map[string]any{"token": SanitizeSingleLine(tok)},
					nil,
				)
			}

			// Short-flag bundle enabled: every rune must be a registered short flag, and all non-final runes must be boolean
			for rIdx, r := range runes {
				isLast := rIdx == len(runes)-1
				longName, ok := byShort[r]
				if !ok {
					if helpRequested {
						break
					}
					return nil, NewUsageError(
						CodeInvalidShortBundle,
						ErrInvalidShortBundle,
						strings.Join(cmdPath, " "),
						fmt.Sprintf("unknown short flag -%s in bundle %q", SanitizeSingleLine(string(r)), SanitizeSingleLine(tok)),
						"",
						map[string]any{"bundle": SanitizeSingleLine(tok), "short_flag": SanitizeSingleLine(string(r))},
						nil,
					)
				}
				spec := byLong[longName]
				if spec.effectiveType() == TypeBool {
					valStr := "true"
					if isLast && hasEq {
						valStr = eqVal
					}
					rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], valStr)
					continue
				}
				if !isLast {
					if helpRequested {
						break
					}
					return nil, NewUsageError(
						CodeInvalidShortBundle,
						ErrInvalidShortBundle,
						strings.Join(cmdPath, " "),
						fmt.Sprintf("non-boolean short flag -%c (--%s) must be last in short-flag bundle %q", r, spec.Name, SanitizeSingleLine(tok)),
						"",
						map[string]any{"bundle": SanitizeSingleLine(tok), "flag": spec.Name},
						nil,
					)
				}
				if hasEq {
					rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], eqVal)
				} else {
					if i+1 >= len(args) {
						if helpRequested {
							break
						}
						return nil, NewUsageError(
							CodeMissingFlagValue,
							ErrMissingFlagValue,
							strings.Join(cmdPath, " "),
							fmt.Sprintf("flag -%c (--%s) in bundle %q requires a value", r, spec.Name, SanitizeSingleLine(tok)),
							"",
							map[string]any{"flag": spec.Name},
							nil,
						)
					}
					nextTok := args[i+1]
					if err := validateNextTokenAsFlagValue(spec, "-"+string(r), nextTok, strings.Join(cmdPath, " ")); err != nil {
						if helpRequested {
							break
						}
						return nil, err
					}
					rawFlagInputs[spec.Name] = append(rawFlagInputs[spec.Name], nextTok)
					i++
				}
			}
			continue
		}

		// Non-flag token: check built-in commands or subcommand resolution if no positional args collected yet
		if len(positionalRaw) == 0 {
			// Built-in "help" subcommand at root (or on a parent command)
			if !cfg.DisableBuiltinHelp && tok == "help" && findSubcommand(current, "help") == nil {
				helpRequested = true
				// Resolve any remaining command path tokens passed to `help <subcommand...>`
				for j := i + 1; j < len(args); j++ {
					subTok := args[j]
					if subTok == "--" || strings.HasPrefix(subTok, "-") {
						continue
					}
					sub := findSubcommand(current, subTok)
					if sub == nil {
						sug := SuggestClosest(subTok, subcommandCandidateNames(current), 2)
						return nil, NewUsageError(
							CodeUnknownCommand,
							ErrUnknownCommand,
							strings.Join(cmdPath, " "),
							fmt.Sprintf("unknown help topic or command %q for %q", SanitizeSingleLine(subTok), strings.Join(cmdPath, " ")),
							formatDidYouMean(sug),
							map[string]any{"unknown_command": SanitizeSingleLine(subTok)},
							nil,
						)
					}
					current = sub
					lineage = append(lineage, sub)
					cmdPath = append(cmdPath, sub.Name)
				}
				break
			}

			// Built-in "version" subcommand at root
			if len(lineage) == 1 && !cfg.DisableBuiltinVersion && root.Version != "" && tok == "version" && findSubcommand(current, "version") == nil {
				versionRequested = true
				break
			}

			if len(current.Subcommands) > 0 {
				if sub := findSubcommand(current, tok); sub != nil {
					current = sub
					lineage = append(lineage, sub)
					cmdPath = append(cmdPath, sub.Name)
					byLong, byShort = buildActiveFlagTable(lineage, cfg)
					continue
				}
				// If current command has subcommands and either has no handler or defines no positional arguments,
				// an unrecognized token here is an unknown subcommand!
				if current.Handler == nil || len(current.Args) == 0 {
					if helpRequested {
						// When --help was already specified before a trailing token on a parent command,
						// only fail if it's an unknown command? Wait: per our documented rule,
						// if --help appears before `--`, help takes precedence for the deepest validly resolved command!
						continue
					}
					sug := SuggestClosest(tok, subcommandCandidateNames(current), 2)
					return nil, NewUsageError(
						CodeUnknownCommand,
						ErrUnknownCommand,
						strings.Join(cmdPath, " "),
						fmt.Sprintf("unknown command %q for %q", SanitizeSingleLine(tok), strings.Join(cmdPath, " ")),
						formatDidYouMean(sug),
						map[string]any{"unknown_command": SanitizeSingleLine(tok)},
						nil,
					)
				}
			}
		}

		positionalRaw = append(positionalRaw, tok)
		if cfg.StopAtFirstPositional {
			afterDashDash = true
		}
	}

	res := &parseResult{
		Lineage:           lineage,
		Target:            current,
		CommandPath:       cmdPath,
		Format:            initialFormat,
		FormatSource:      ValueSourceDefault,
		Flags:             make(map[string]*resolvedFlagValue, len(byLong)),
		Args:              make(map[string]*resolvedArgValue, len(current.Args)),
		PositionalStrings: positionalRaw,
		HelpRequested:     helpRequested,
		VersionRequested:  versionRequested,
	}

	// Collect command deprecation notices along the lineage
	for _, cmd := range lineage {
		if cmd.Deprecated != "" {
			res.DeprecatedNotices = append(res.DeprecatedNotices, fmt.Sprintf("command %q is deprecated: %s", cmd.Name, SanitizeSingleLine(cmd.Deprecated)))
		}
	}

	// If help or version was requested, skip required-flag, flag-value, and positional-arg validation!
	if helpRequested || versionRequested {
		return res, nil
	}

	// If the resolved target command has subcommands and NO Handler, fail with CodeNoSubcommand
	if current.Handler == nil && len(current.Subcommands) > 0 {
		return res, NewUsageError(
			CodeNoSubcommand,
			ErrNoSubcommand,
			strings.Join(cmdPath, " "),
			fmt.Sprintf("command %q requires a subcommand", strings.Join(cmdPath, " ")),
			fmt.Sprintf("run \"%s --help\" for available subcommands", strings.Join(cmdPath, " ")),
			map[string]any{"available_subcommands": subcommandCandidateNames(current)},
			nil,
		)
	}

	// Resolve all active flags according to strict precedence:
	// 1. Explicit CLI flag (ValueSourceFlag)
	// 2. Explicit Environment Variable (ValueSourceEnv, distinguishing empty "" from unset)
	// 3. Default Value (ValueSourceDefault)
	// 4. Zero Value (ValueSourceUnset)
	cmdPathStr := strings.Join(cmdPath, " ")
	for _, spec := range deterministicFlagOrder(lineage, byLong, cfg) {
		rf := &resolvedFlagValue{
			Spec:   spec,
			Source: ValueSourceUnset,
			Value:  zeroValueForType(spec.effectiveType()),
		}

		rawCLI, hasCLI := rawFlagInputs[spec.Name]
		if hasCLI && len(rawCLI) > 0 {
			if len(rawCLI) > 1 && !spec.isMultiValue() && !cfg.AllowDuplicateScalarLastWins {
				return res, NewUsageError(
					CodeDuplicateFlag,
					ErrDuplicateFlag,
					cmdPathStr,
					fmt.Sprintf("flag --%s cannot be specified multiple times (%d occurrences)", spec.Name, len(rawCLI)),
					"",
					map[string]any{"flag": spec.Name, "occurrences": len(rawCLI)},
					nil,
				)
			}
			rf.Raw = append([]string(nil), rawCLI...)
			rf.Source = ValueSourceFlag
			rf.IsSet = true
			rf.SetCount = len(rawCLI)

			if spec.Deprecated != "" {
				res.DeprecatedNotices = append(res.DeprecatedNotices, fmt.Sprintf("flag --%s is deprecated: %s", spec.Name, SanitizeSingleLine(spec.Deprecated)))
			}

			val, err := parseFlagSliceOrScalar(spec, rawCLI)
			if err != nil {
				return res, NewUsageError(
					CodeInvalidFlagValue,
					ErrInvalidFlagValue,
					cmdPathStr,
					fmt.Sprintf("invalid value for flag --%s: %v", spec.Name, err),
					"",
					map[string]any{
						"flag":  spec.Name,
						"value": RedactValue(spec.Name, strings.Join(rawCLI, ","), spec.isSensitive()),
					},
					err,
				)
			}
			rf.Value = val
		} else if spec.EnvVar != "" && env != nil {
			if envVal, envExists := env(spec.EnvVar); envExists {
				rf.Raw = []string{envVal}
				rf.Source = ValueSourceEnv
				rf.IsSet = true
				rf.SetCount = 1

				val, err := parseFlagSliceOrScalar(spec, []string{envVal})
				if err != nil {
					return res, &Error{
						Code:     CodeInvalidEnvValue,
						Category: CategoryConfiguration,
						Message:  fmt.Sprintf("invalid environment variable %s for flag --%s: %v", spec.EnvVar, spec.Name, err),
						Exit:     ExitConfigError,
						Command:  cmdPathStr,
						DetailsMap: map[string]any{
							"flag":    spec.Name,
							"env_var": spec.EnvVar,
							"value":   RedactValue(spec.EnvVar, envVal, spec.isSensitive()),
						},
						Sentinel: ErrInvalidEnvValue,
						Cause:    err,
					}
				}
				rf.Value = val
			}
		}

		if !rf.IsSet && spec.Default != "" {
			rf.Raw = []string{spec.Default}
			rf.Source = ValueSourceDefault
			val, err := parseFlagSliceOrScalar(spec, []string{spec.Default})
			if err != nil {
				return res, NewUsageError(
					CodeInvalidFlagValue,
					ErrInvalidFlagValue,
					cmdPathStr,
					fmt.Sprintf("invalid default value for flag --%s: %v", spec.Name, err),
					"",
					map[string]any{"flag": spec.Name},
					err,
				)
			}
			rf.Value = val
		}

		if spec.Required && !rf.IsSet {
			hint := ""
			if spec.EnvVar != "" {
				hint = fmt.Sprintf("pass --%s or set %s", spec.Name, spec.EnvVar)
			}
			return res, NewUsageError(
				CodeMissingRequiredFlag,
				ErrMissingRequiredFlag,
				cmdPathStr,
				fmt.Sprintf("missing required flag --%s", spec.Name),
				hint,
				map[string]any{"flag": spec.Name, "env_var": spec.EnvVar},
				nil,
			)
		}

		res.Flags[spec.Name] = rf
	}

	// Update final OutputFormat from resolved --format / --json flags
	if !cfg.DisableGlobalFormatFlags {
		if jsonRF, ok := res.Flags["json"]; ok && jsonRF.IsSet {
			if b, ok := jsonRF.Value.(bool); ok && b {
				res.Format = FormatJSON
				res.FormatSource = jsonRF.Source
			}
		}
		if fmtRF, ok := res.Flags["format"]; ok && fmtRF.IsSet {
			if s, ok := fmtRF.Value.(string); ok {
				if parsed, err := ParseOutputFormat(s); err == nil {
					res.Format = parsed
					res.FormatSource = fmtRF.Source
				}
			}
		}
	}

	// Resolve and validate positional arguments against current.Args
	if err := resolvePositionalArgs(current, cmdPathStr, positionalRaw, res); err != nil {
		return res, err
	}

	return res, nil
}

func validateNextTokenAsFlagValue(spec FlagSpec, flagToken, nextTok, cmdPathStr string) error {
	// "--" cannot be implicitly consumed as a flag's value; it is the end-of-options delimiter.
	if nextTok == "--" {
		return NewUsageError(
			CodeMissingFlagValue,
			ErrMissingFlagValue,
			cmdPathStr,
			fmt.Sprintf("flag %s requires a value before \"--\"", flagToken),
			fmt.Sprintf("use %s=<value> to pass a literal value", flagToken),
			map[string]any{"flag": spec.Name},
			nil,
		)
	}
	// Literal "-" is valid (e.g. --file - for stdin/stdout).
	if nextTok == "-" {
		return nil
	}
	// If nextTok starts with '-', allow it if and only if spec is numeric/duration and nextTok is a valid negative literal.
	if strings.HasPrefix(nextTok, "-") {
		if isNegativeNumericOrDurationForType(nextTok, spec.effectiveType()) {
			return nil
		}
		return NewUsageError(
			CodeMissingFlagValue,
			ErrMissingFlagValue,
			cmdPathStr,
			fmt.Sprintf("flag %s requires a value; got flag-like token %q", flagToken, SanitizeSingleLine(nextTok)),
			fmt.Sprintf("use %s=%s to pass a value beginning with '-'", flagToken, SanitizeSingleLine(nextTok)),
			map[string]any{"flag": spec.Name, "next_token": SanitizeSingleLine(nextTok)},
			nil,
		)
	}
	return nil
}

func resolvePositionalArgs(cmd *Command, cmdPathStr string, positionalRaw []string, res *parseResult) error {
	specs := cmd.Args
	if len(specs) == 0 {
		if len(positionalRaw) > 0 {
			return NewUsageError(
				CodeTooManyArgs,
				ErrTooManyArgs,
				cmdPathStr,
				fmt.Sprintf("command %q accepts 0 positional arguments, got %d", cmdPathStr, len(positionalRaw)),
				"",
				map[string]any{"expected": 0, "actual": len(positionalRaw)},
				nil,
			)
		}
		return nil
	}

	hasVariadic := specs[len(specs)-1].Variadic
	maxArgs := len(specs)
	if !hasVariadic && len(positionalRaw) > maxArgs {
		return NewUsageError(
			CodeTooManyArgs,
			ErrTooManyArgs,
			cmdPathStr,
			fmt.Sprintf("too many positional arguments for %q: expected at most %d, got %d", cmdPathStr, maxArgs, len(positionalRaw)),
			"",
			map[string]any{"expected_max": maxArgs, "actual": len(positionalRaw)},
			nil,
		)
	}

	for i, spec := range specs {
		if spec.Variadic {
			var sliceRaw []string
			if i < len(positionalRaw) {
				sliceRaw = positionalRaw[i:]
			}
			if len(sliceRaw) == 0 {
				if spec.Required {
					return NewUsageError(
						CodeMissingRequiredArg,
						ErrMissingRequiredArg,
						cmdPathStr,
						fmt.Sprintf("missing required variadic argument <%s...>", spec.Name),
						"",
						map[string]any{"argument": spec.Name, "position": i},
						nil,
					)
				}
				if spec.Default != "" {
					sliceRaw = []string{spec.Default}
				}
			}
			parsedItems := make([]any, 0, len(sliceRaw))
			strItems := make([]string, 0, len(sliceRaw))
			for _, itemRaw := range sliceRaw {
				v, err := parseTypedValue(itemRaw, spec.effectiveType(), false, spec.Choices, spec.Parser, spec.Validator)
				if err != nil {
					return NewUsageError(
						CodeInvalidArgValue,
						ErrInvalidArgValue,
						cmdPathStr,
						fmt.Sprintf("invalid value for argument <%s>: %v", spec.Name, err),
						"",
						map[string]any{
							"argument": spec.Name,
							"value":    RedactValue(spec.Name, itemRaw, spec.isSensitive()),
						},
						err,
					)
				}
				parsedItems = append(parsedItems, v)
				strItems = append(strItems, itemRaw)
			}
			var finalVal any = strItems
			if spec.effectiveType() == TypeInt || spec.effectiveType() == TypeIntSlice {
				intItems := make([]int, len(parsedItems))
				for idx, pv := range parsedItems {
					if iv, ok := pv.(int); ok {
						intItems[idx] = iv
					}
				}
				finalVal = intItems
			} else if spec.effectiveType() != TypeString && spec.effectiveType() != TypeStringSlice {
				finalVal = parsedItems
			}
			src := ValueSourceUnset
			isSet := false
			if i < len(positionalRaw) {
				src = ValueSourceArg
				isSet = true
			} else if spec.Default != "" {
				src = ValueSourceDefault
			}
			res.Args[spec.Name] = &resolvedArgValue{
				Spec:   spec,
				Raw:    strItems,
				Value:  finalVal,
				Source: src,
				IsSet:  isSet,
			}
			continue
		}

		// Non-variadic positional argument at index i
		if i >= len(positionalRaw) {
			if spec.Required {
				return NewUsageError(
					CodeMissingRequiredArg,
					ErrMissingRequiredArg,
					cmdPathStr,
					fmt.Sprintf("missing required argument <%s>", spec.Name),
					"",
					map[string]any{"argument": spec.Name, "position": i},
					nil,
				)
			}
			if spec.Default != "" {
				v, err := parseTypedValue(spec.Default, spec.effectiveType(), false, spec.Choices, spec.Parser, spec.Validator)
				if err != nil {
					return NewUsageError(
						CodeInvalidArgValue,
						ErrInvalidArgValue,
						cmdPathStr,
						fmt.Sprintf("invalid default for argument <%s>: %v", spec.Name, err),
						"",
						map[string]any{"argument": spec.Name},
						err,
					)
				}
				res.Args[spec.Name] = &resolvedArgValue{
					Spec:   spec,
					Raw:    []string{spec.Default},
					Value:  v,
					Source: ValueSourceDefault,
					IsSet:  false,
				}
			} else {
				res.Args[spec.Name] = &resolvedArgValue{
					Spec:   spec,
					Value:  zeroValueForType(spec.effectiveType()),
					Source: ValueSourceUnset,
					IsSet:  false,
				}
			}
			continue
		}

		rawArg := positionalRaw[i]
		v, err := parseTypedValue(rawArg, spec.effectiveType(), false, spec.Choices, spec.Parser, spec.Validator)
		if err != nil {
			return NewUsageError(
				CodeInvalidArgValue,
				ErrInvalidArgValue,
				cmdPathStr,
				fmt.Sprintf("invalid value for argument <%s>: %v", spec.Name, err),
				"",
				map[string]any{
					"argument": spec.Name,
					"position": i,
					"value":    RedactValue(spec.Name, rawArg, spec.isSensitive()),
				},
				err,
			)
		}
		res.Args[spec.Name] = &resolvedArgValue{
			Spec:   spec,
			Raw:    []string{rawArg},
			Value:  v,
			Source: ValueSourceArg,
			IsSet:  true,
		}
	}

	return nil
}

func deterministicFlagOrder(lineage []*Command, byLong map[string]FlagSpec, cfg AppConfig) []FlagSpec {
	seen := make(map[string]bool, len(byLong))
	var out []FlagSpec
	if !cfg.DisableGlobalFormatFlags {
		for _, k := range []string{"format", "json"} {
			if fl, ok := byLong[k]; ok {
				seen[k] = true
				out = append(out, fl)
			}
		}
	}
	for _, cmd := range lineage {
		for _, fl := range cmd.Flags {
			if active, ok := byLong[fl.Name]; ok && !seen[fl.Name] {
				seen[fl.Name] = true
				out = append(out, active)
			}
		}
	}
	return out
}

func zeroValueForType(t FlagType) any {
	switch t {
	case TypeBool:
		return false
	case TypeInt:
		return 0
	case TypeInt64:
		return int64(0)
	case TypeUint:
		return uint(0)
	case TypeUint64:
		return uint64(0)
	case TypeFloat64:
		return float64(0)
	case TypeDuration:
		return time.Duration(0)
	case TypeStringSlice:
		return []string(nil)
	case TypeIntSlice:
		return []int(nil)
	case TypeKeyValue:
		return map[string]string{}
	default:
		return ""
	}
}

func parseFlagSliceOrScalar(spec FlagSpec, rawInputs []string) (any, error) {
	t := spec.effectiveType()
	switch t {
	case TypeStringSlice:
		var out []string
		for _, r := range rawInputs {
			v, err := parseTypedValue(r, TypeStringSlice, spec.CSV, spec.Choices, spec.Parser, nil)
			if err != nil {
				return nil, err
			}
			out = append(out, v.([]string)...)
		}
		if spec.Validator != nil {
			if err := spec.Validator(out); err != nil {
				return nil, err
			}
		}
		return out, nil

	case TypeIntSlice:
		var out []int
		for _, r := range rawInputs {
			v, err := parseTypedValue(r, TypeIntSlice, spec.CSV, spec.Choices, spec.Parser, nil)
			if err != nil {
				return nil, err
			}
			out = append(out, v.([]int)...)
		}
		if spec.Validator != nil {
			if err := spec.Validator(out); err != nil {
				return nil, err
			}
		}
		return out, nil

	case TypeKeyValue:
		out := make(map[string]string, len(rawInputs))
		for _, r := range rawInputs {
			v, err := parseTypedValue(r, TypeKeyValue, spec.CSV, spec.Choices, spec.Parser, nil)
			if err != nil {
				return nil, err
			}
			for mk, mv := range v.(map[string]string) {
				out[mk] = mv
			}
		}
		if spec.Validator != nil {
			if err := spec.Validator(out); err != nil {
				return nil, err
			}
		}
		return out, nil

	default:
		if spec.Repeatable && len(rawInputs) > 1 && t == TypeString {
			var out []string
			for _, r := range rawInputs {
				v, err := parseTypedValue(r, TypeString, false, spec.Choices, spec.Parser, nil)
				if err != nil {
					return nil, err
				}
				out = append(out, v.(string))
			}
			if spec.Validator != nil {
				if err := spec.Validator(out); err != nil {
					return nil, err
				}
			}
			return out[len(out)-1], nil
		}
		lastRaw := rawInputs[len(rawInputs)-1]
		return parseTypedValue(lastRaw, t, spec.CSV, spec.Choices, spec.Parser, spec.Validator)
	}
}

func parseBoolString(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("expected boolean (true, false, 1, 0), got %q", SanitizeSingleLine(raw))
	}
}

func checkChoices(val string, choices []string) error {
	if len(choices) == 0 {
		return nil
	}
	for _, c := range choices {
		if val == c {
			return nil
		}
	}
	return fmt.Errorf("value %q is not one of the allowed choices [%s]", SanitizeSingleLine(val), strings.Join(choices, ", "))
}

func parseTypedValue(raw string, t FlagType, csv bool, choices []string, customParser func(string) (any, error), validator func(any) error) (any, error) {
	var parsed any
	var err error

	switch t {
	case TypeString, "":
		if err := checkChoices(raw, choices); err != nil {
			return nil, err
		}
		parsed = raw

	case TypeBool:
		if err := checkChoices(raw, choices); err != nil {
			return nil, err
		}
		parsed, err = parseBoolString(raw)
		if err != nil {
			return nil, err
		}

	case TypeInt:
		if err := checkChoices(strings.TrimSpace(raw), choices); err != nil {
			return nil, err
		}
		v, pErr := strconv.Atoi(strings.TrimSpace(raw))
		if pErr != nil {
			return nil, fmt.Errorf("expected integer: %w", pErr)
		}
		parsed = v

	case TypeInt64:
		if err := checkChoices(strings.TrimSpace(raw), choices); err != nil {
			return nil, err
		}
		v, pErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if pErr != nil {
			return nil, fmt.Errorf("expected 64-bit integer: %w", pErr)
		}
		parsed = v

	case TypeUint:
		if err := checkChoices(strings.TrimSpace(raw), choices); err != nil {
			return nil, err
		}
		v, pErr := strconv.ParseUint(strings.TrimSpace(raw), 10, 0)
		if pErr != nil {
			return nil, fmt.Errorf("expected unsigned integer: %w", pErr)
		}
		parsed = uint(v)

	case TypeUint64:
		if err := checkChoices(strings.TrimSpace(raw), choices); err != nil {
			return nil, err
		}
		v, pErr := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
		if pErr != nil {
			return nil, fmt.Errorf("expected 64-bit unsigned integer: %w", pErr)
		}
		parsed = v

	case TypeFloat64:
		if err := checkChoices(strings.TrimSpace(raw), choices); err != nil {
			return nil, err
		}
		v, pErr := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if pErr != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			if pErr != nil {
				return nil, fmt.Errorf("expected float64: %w", pErr)
			}
			return nil, fmt.Errorf("expected finite float64, got %q", SanitizeSingleLine(raw))
		}
		parsed = v

	case TypeDuration:
		if err := checkChoices(strings.TrimSpace(raw), choices); err != nil {
			return nil, err
		}
		v, pErr := time.ParseDuration(strings.TrimSpace(raw))
		if pErr != nil {
			return nil, fmt.Errorf("expected duration (e.g. 500ms, 5s, 2m): %w", pErr)
		}
		parsed = v

	case TypeStringSlice:
		var parts []string
		if csv && strings.Contains(raw, ",") {
			parts = strings.Split(raw, ",")
		} else {
			parts = []string{raw}
		}
		for _, p := range parts {
			if err := checkChoices(p, choices); err != nil {
				return nil, err
			}
		}
		parsed = parts

	case TypeIntSlice:
		var parts []string
		if csv && strings.Contains(raw, ",") {
			parts = strings.Split(raw, ",")
		} else {
			parts = []string{raw}
		}
		ints := make([]int, 0, len(parts))
		for _, p := range parts {
			trimmed := strings.TrimSpace(p)
			if err := checkChoices(trimmed, choices); err != nil {
				return nil, err
			}
			iv, pErr := strconv.Atoi(trimmed)
			if pErr != nil {
				return nil, fmt.Errorf("expected integer in slice: %w", pErr)
			}
			ints = append(ints, iv)
		}
		parsed = ints

	case TypeKeyValue:
		eqIdx := strings.IndexByte(raw, '=')
		if eqIdx <= 0 {
			return nil, fmt.Errorf("expected key=value pair with non-empty key")
		}
		k := raw[:eqIdx]
		v := raw[eqIdx+1:]
		if err := checkChoices(k, choices); err != nil {
			return nil, err
		}
		parsed = map[string]string{k: v}

	case TypeCustom:
		if customParser == nil {
			return nil, fmt.Errorf("missing custom parser")
		}
		if err := checkChoices(raw, choices); err != nil {
			return nil, err
		}
		parsed, err = customParser(raw)
		if err != nil {
			return nil, err
		}

	default:
		return nil, fmt.Errorf("unsupported flag type %q", t)
	}

	if validator != nil {
		if err := validator(parsed); err != nil {
			return nil, err
		}
	}
	return parsed, nil
}
