package console

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// CompletionDirective communicates completion behavior flags to the invoking shell integration script.
type CompletionDirective int

const (
	DirectiveDefault    CompletionDirective = 0
	DirectiveNoFileComp CompletionDirective = 4
)

// RenderCommandHelp generates deterministic, sanitized help text for the target command
// (the last element in lineage) directly from live command metadata.
func RenderCommandHelp(root *Command, lineage []*Command, cfg AppConfig) string {
	if len(lineage) == 0 && root != nil {
		lineage = []*Command{root}
	}
	if len(lineage) == 0 {
		return ""
	}
	target := lineage[len(lineage)-1]
	isRoot := len(lineage) == 1

	cmdPath := make([]string, len(lineage))
	for i, c := range lineage {
		cmdPath[i] = SanitizeSingleLine(c.Name)
	}
	cmdPathStr := strings.Join(cmdPath, " ")

	var b strings.Builder

	// Title / Summary line
	b.WriteString(cmdPathStr)
	if isRoot && target.Version != "" {
		b.WriteString(" (")
		b.WriteString(SanitizeSingleLine(target.Version))
		b.WriteString(")")
	}
	if target.Summary != "" {
		b.WriteString(" — ")
		b.WriteString(SanitizeSingleLine(target.Summary))
	}
	b.WriteString("\n")

	if target.Deprecated != "" {
		b.WriteString("\nDEPRECATED: ")
		b.WriteString(SanitizeSingleLine(target.Deprecated))
		b.WriteString("\n")
	}

	if target.Description != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(SanitizeTerminalText(target.Description)))
		b.WriteString("\n")
	}

	// Usage section
	b.WriteString("\nUsage:\n")
	hasVisibleSubcommands := false
	for _, sub := range target.Subcommands {
		if !sub.Hidden {
			hasVisibleSubcommands = true
			break
		}
	}
	if target.Handler != nil || !hasVisibleSubcommands {
		b.WriteString("  ")
		b.WriteString(cmdPathStr)
		b.WriteString(" [flags]")
		for _, arg := range target.Args {
			b.WriteString(" ")
			b.WriteString(formatArgUsageToken(arg))
		}
		b.WriteString("\n")
	}
	if hasVisibleSubcommands {
		b.WriteString("  ")
		b.WriteString(cmdPathStr)
		b.WriteString(" <command> [flags]\n")
	}

	// Aliases section
	if len(target.Aliases) > 0 {
		cleanAliases := make([]string, 0, len(target.Aliases))
		for _, al := range target.Aliases {
			cleanAliases = append(cleanAliases, SanitizeSingleLine(al))
		}
		b.WriteString("\nAliases:\n  ")
		b.WriteString(strings.Join(cleanAliases, ", "))
		b.WriteString("\n")
	}

	// Subcommands section
	type cmdRow struct {
		name string
		desc string
	}
	var cmdRows []cmdRow
	for _, sub := range target.Subcommands {
		if sub.Hidden {
			continue
		}
		label := SanitizeSingleLine(sub.Name)
		if len(sub.Aliases) > 0 {
			label += " (" + strings.Join(sub.Aliases, ", ") + ")"
		}
		desc := SanitizeSingleLine(sub.Summary)
		if sub.Deprecated != "" {
			desc += " [DEPRECATED: " + SanitizeSingleLine(sub.Deprecated) + "]"
		}
		cmdRows = append(cmdRows, cmdRow{name: label, desc: desc})
	}
	if isRoot {
		if !cfg.DisableBuiltinHelp && findSubcommand(target, "help") == nil {
			cmdRows = append(cmdRows, cmdRow{name: "help", desc: "Display help for any command"})
		}
		if !cfg.DisableBuiltinVersion && target.Version != "" && findSubcommand(target, "version") == nil {
			cmdRows = append(cmdRows, cmdRow{name: "version", desc: "Print application version"})
		}
		if !cfg.DisableBuiltinCompletion && findSubcommand(target, "completion") == nil {
			cmdRows = append(cmdRows, cmdRow{name: "completion", desc: "Generate shell completion script (bash, zsh, fish)"})
		}
	}
	if len(cmdRows) > 0 {
		b.WriteString("\nCommands:\n")
		maxW := 0
		for _, r := range cmdRows {
			if len(r.name) > maxW {
				maxW = len(r.name)
			}
		}
		for _, r := range cmdRows {
			fmt.Fprintf(&b, "  %-*s  %s\n", maxW, r.name, r.desc)
		}
	}

	// Positional Arguments section
	if len(target.Args) > 0 {
		b.WriteString("\nArguments:\n")
		maxW := 0
		tokens := make([]string, len(target.Args))
		for i, arg := range target.Args {
			tokens[i] = formatArgUsageToken(arg)
			if len(tokens[i]) > maxW {
				maxW = len(tokens[i])
			}
		}
		for i, arg := range target.Args {
			var meta []string
			meta = append(meta, string(arg.effectiveType()))
			if arg.Required {
				meta = append(meta, "required")
			} else {
				meta = append(meta, "optional")
			}
			if len(arg.Choices) > 0 {
				meta = append(meta, "choices: "+strings.Join(arg.Choices, "|"))
			}
			if arg.Default != "" {
				safeDef := RedactValue(arg.Name, arg.Default, arg.isSensitive())
				meta = append(meta, fmt.Sprintf("default: %q", safeDef))
			}
			desc := SanitizeSingleLine(arg.Description)
			fmt.Fprintf(&b, "  %-*s  %s (%s)\n", maxW, tokens[i], desc, strings.Join(meta, ", "))
		}
	}

	// Local Flags & Inherited Flags sections
	var localFlags []FlagSpec
	for _, fl := range target.Flags {
		if !fl.Hidden {
			localFlags = append(localFlags, fl)
		}
	}
	if !cfg.DisableBuiltinHelp {
		localFlags = append(localFlags, FlagSpec{
			Name:        "help",
			Short:       'h',
			Type:        TypeBool,
			Description: "Show help for this command",
		})
	}
	if isRoot && !cfg.DisableBuiltinVersion && target.Version != "" {
		localFlags = append(localFlags, FlagSpec{
			Name:        "version",
			Type:        TypeBool,
			Description: "Show version information",
		})
	}

	var inheritedFlags []FlagSpec
	seenInherited := make(map[string]bool)
	for _, fl := range target.Flags {
		seenInherited[fl.Name] = true
	}
	for i := 0; i < len(lineage)-1; i++ {
		for _, fl := range lineage[i].Flags {
			if fl.Persistent && !fl.Hidden && !seenInherited[fl.Name] {
				seenInherited[fl.Name] = true
				inheritedFlags = append(inheritedFlags, fl)
			}
		}
	}
	if !cfg.DisableGlobalFormatFlags {
		if !seenInherited["format"] {
			defFmt := string(cfg.DefaultFormat)
			if defFmt == "" {
				defFmt = "text"
			}
			inheritedFlags = append(inheritedFlags, FlagSpec{
				Name:        "format",
				Type:        TypeString,
				Default:     defFmt,
				EnvVar:      "RAWGO_OUTPUT_FORMAT",
				Choices:     []string{"text", "json", "ndjson"},
				Description: "Output format (text, json, ndjson)",
				Placeholder: "<format>",
			})
		}
		if !seenInherited["json"] {
			inheritedFlags = append(inheritedFlags, FlagSpec{
				Name:        "json",
				Type:        TypeBool,
				Description: "Emit structured JSON output (shorthand for --format=json)",
			})
		}
	}

	if len(localFlags) > 0 {
		b.WriteString("\nFlags:\n")
		writeFlagSection(&b, localFlags)
	}
	if len(inheritedFlags) > 0 {
		b.WriteString("\nGlobal Flags:\n")
		writeFlagSection(&b, inheritedFlags)
	}

	// Examples section
	if len(target.Examples) > 0 {
		b.WriteString("\nExamples:\n")
		for _, ex := range target.Examples {
			if ex.Description != "" {
				fmt.Fprintf(&b, "  # %s\n", SanitizeSingleLine(ex.Description))
			}
			fmt.Fprintf(&b, "  $ %s\n", SanitizeSingleLine(ex.Command))
			if ex.Output != "" {
				for _, line := range strings.Split(SanitizeTerminalText(ex.Output), "\n") {
					fmt.Fprintf(&b, "    %s\n", line)
				}
			}
		}
	}

	// Exit codes & output conventions footer
	b.WriteString("\nExit Codes:\n")
	b.WriteString("  0=OK  1=ExecutionError  2=Usage/Validation  3=ConfigError  4=OutputError  124=Timeout  130=Cancelled  143=Terminated\n")

	return b.String()
}

func formatArgUsageToken(arg ArgSpec) string {
	name := SanitizeSingleLine(arg.Placeholder)
	if name == "" {
		name = SanitizeSingleLine(arg.Name)
	}
	if arg.Variadic {
		name += "..."
	}
	if arg.Required {
		return "<" + name + ">"
	}
	return "[" + name + "]"
}

func writeFlagSection(b *strings.Builder, flags []FlagSpec) {
	type flagRow struct {
		left  string
		right string
	}
	rows := make([]flagRow, 0, len(flags))
	maxLeft := 0
	for _, fl := range flags {
		var left strings.Builder
		if fl.Short != 0 {
			fmt.Fprintf(&left, "-%c, ", fl.Short)
		} else {
			left.WriteString("    ")
		}
		left.WriteString("--")
		left.WriteString(SanitizeSingleLine(fl.Name))
		if fl.Negatable {
			left.WriteString(" / --no-")
			left.WriteString(SanitizeSingleLine(fl.Name))
		}
		if fl.effectiveType() != TypeBool {
			ph := SanitizeSingleLine(fl.Placeholder)
			if ph == "" {
				ph = "<" + string(fl.effectiveType()) + ">"
			}
			left.WriteString(" ")
			left.WriteString(ph)
		}
		leftStr := left.String()
		if len(leftStr) > maxLeft {
			maxLeft = len(leftStr)
		}

		var meta []string
		if fl.Required {
			meta = append(meta, "required")
		}
		if fl.Repeatable || fl.isMultiValue() {
			meta = append(meta, "repeatable")
		}
		if len(fl.Choices) > 0 {
			meta = append(meta, "choices: "+strings.Join(fl.Choices, "|"))
		}
		if fl.EnvVar != "" {
			meta = append(meta, "env: "+SanitizeSingleLine(fl.EnvVar))
		}
		if fl.Default != "" && !(fl.effectiveType() == TypeBool && fl.Default == "false") {
			safeDef := RedactValue(fl.Name, fl.Default, fl.isSensitive())
			meta = append(meta, fmt.Sprintf("default: %q", safeDef))
		}
		if fl.Deprecated != "" {
			meta = append(meta, "DEPRECATED: "+SanitizeSingleLine(fl.Deprecated))
		}

		desc := SanitizeSingleLine(fl.Description)
		if len(meta) > 0 {
			if desc != "" {
				desc += " (" + strings.Join(meta, ", ") + ")"
			} else {
				desc = "(" + strings.Join(meta, ", ") + ")"
			}
		}
		rows = append(rows, flagRow{left: leftStr, right: desc})
	}

	for _, r := range rows {
		fmt.Fprintf(b, "  %-*s  %s\n", maxLeft, r.left, r.right)
	}
}

// Complete computes context-aware completion candidates for the given tokenized command-line words,
// where the final element of words is the current partial word at the cursor (use "" if the cursor
// follows a trailing space).
//
// Complete never invokes command PreRun or Handler callbacks and never emits sensitive defaults/values.
func (a *App) Complete(ctx context.Context, words []string) ([]CompletionCandidate, CompletionDirective) {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.RLock()
	root := a.root
	cfg := a.config
	a.mu.RUnlock()

	if root == nil {
		return nil, DirectiveNoFileComp
	}
	return computeCompletions(ctx, root, cfg, words)
}

func (a *App) executeBuiltinCompleteProtocol(ctx context.Context, root *Command, cfg AppConfig, rawArgs []string, stdout, stderr *checkedWriter) Result {
	words := rawArgs
	if len(words) > 0 && words[0] == "--" {
		words = words[1:]
	}
	candidates, directive := computeCompletions(ctx, root, cfg, words)
	for _, cand := range candidates {
		val := SanitizeSingleLine(cand.Value)
		if val == "" {
			continue
		}
		desc := SanitizeSingleLine(cand.Description)
		if desc != "" {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\n", val, desc)
		} else {
			_, _ = fmt.Fprintf(stdout, "%s\n", val)
		}
	}
	_, _ = fmt.Fprintf(stdout, ":%d\n", int(directive))

	if outErr := checkStreams(stdout, stderr); outErr != nil {
		return Result{
			ExitCode:           ExitOutputError,
			CommandPath:        []string{root.Name, "__complete"},
			Format:             FormatText,
			Err:                outErr,
			OutputErr:          outErr,
			CompletionRendered: true,
		}
	}
	return Result{
		ExitCode:           ExitOK,
		CommandPath:        []string{root.Name, "__complete"},
		Format:             FormatText,
		CompletionRendered: true,
	}
}

func (a *App) executeBuiltinCompletionScript(ctx context.Context, root *Command, cfg AppConfig, args []string, format OutputFormat, req RunRequest, stdout, stderr *checkedWriter) Result {
	cmdPath := []string{root.Name, "completion"}
	var shellArg string
	for _, tok := range args {
		if tok == "--help" || tok == "-h" {
			helpCmd := &Command{
				Name:        "completion",
				Summary:     "Generate shell completion script (bash, zsh, fish)",
				Description: "Generates a shell completion script for bash, zsh, or fish using the non-eval __complete protocol.",
				Args: []ArgSpec{
					{Name: "shell", Type: TypeString, Required: true, Choices: []string{"bash", "zsh", "fish"}, Description: "Target shell (bash, zsh, fish)"},
				},
			}
			txt := RenderCommandHelp(root, []*Command{root, helpCmd}, cfg)
			_, _ = io.WriteString(stdout, txt)
			if outErr := checkStreams(stdout, stderr); outErr != nil {
				return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: format, Err: outErr, OutputErr: outErr, HelpRendered: true}
			}
			return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: format, HelpRendered: true}
		}
		if !strings.HasPrefix(tok, "-") && shellArg == "" {
			shellArg = tok
		}
	}

	if shellArg == "" {
		err := NewUsageError(
			CodeMissingRequiredArg,
			ErrMissingRequiredArg,
			strings.Join(cmdPath, " "),
			"missing required shell argument (supported shells: bash, zsh, fish)",
			fmt.Sprintf("run %q", root.Name+" completion bash"),
			map[string]any{"supported_shells": []string{"bash", "zsh", "fish"}},
			nil,
		)
		return a.finalizeResult(ctx, cmdPath, format, req, cfg, stdout, stderr, err, nil)
	}

	script, err := CompletionScriptForCommand(root.Name, Shell(strings.ToLower(strings.TrimSpace(shellArg))))
	if err != nil {
		return a.finalizeResult(ctx, cmdPath, format, req, cfg, stdout, stderr, err, nil)
	}

	if format == FormatJSON {
		envDoc := &ResponseEnvelope{
			SchemaVersion: SchemaVersion,
			OK:            true,
			Command:       strings.Join(cmdPath, " "),
			ExitCode:      ExitOK,
			Data: map[string]any{
				"shell":  strings.ToLower(strings.TrimSpace(shellArg)),
				"script": script,
			},
		}
		_ = writeJSONEnvelope(stdout, envDoc)
		if outErr := checkStreams(stdout, stderr); outErr != nil {
			return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: format, Err: outErr, OutputErr: outErr, CompletionRendered: true}
		}
		return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: format, Envelope: envDoc, CompletionRendered: true}
	}

	_, _ = io.WriteString(stdout, script)
	if outErr := checkStreams(stdout, stderr); outErr != nil {
		return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: format, Err: outErr, OutputErr: outErr, CompletionRendered: true}
	}
	return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: format, CompletionRendered: true}
}

func computeCompletions(ctx context.Context, root *Command, cfg AppConfig, words []string) ([]CompletionCandidate, CompletionDirective) {
	prefix := ""
	var prior []string
	if len(words) > 0 {
		prefix = words[len(words)-1]
		prior = words[:len(words)-1]
	}

	current := root
	lineage := []*Command{root}
	cmdPath := []string{root.Name}
	byLong, byShort := buildActiveFlagTable(lineage, cfg)

	afterDashDash := false
	var pendingFlag *FlagSpec
	positionalIndex := 0
	parsedSafeFlags := make(map[string]string)

	for _, w := range prior {
		if afterDashDash {
			positionalIndex++
			continue
		}
		if w == "--" {
			afterDashDash = true
			pendingFlag = nil
			continue
		}
		if pendingFlag != nil {
			if !pendingFlag.isSensitive() {
				parsedSafeFlags[pendingFlag.Name] = SanitizeSingleLine(w)
			}
			pendingFlag = nil
			continue
		}
		if strings.HasPrefix(w, "--") {
			namePart := w[2:]
			if eqIdx := strings.IndexByte(namePart, '='); eqIdx >= 0 {
				fname := namePart[:eqIdx]
				fval := namePart[eqIdx+1:]
				if fl, ok := byLong[fname]; ok && !fl.isSensitive() {
					parsedSafeFlags[fl.Name] = SanitizeSingleLine(fval)
				}
				continue
			}
			if fl, ok := byLong[namePart]; ok {
				if fl.effectiveType() != TypeBool {
					flCopy := fl
					pendingFlag = &flCopy
				} else {
					parsedSafeFlags[fl.Name] = "true"
				}
			}
			continue
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			firstR := []rune(w[1:])[0]
			if _, ok := byShort[firstR]; !ok && isNegativeNumberLiteral(w) {
				positionalIndex++
				continue
			}
			if strings.Contains(w, "=") {
				continue
			}
			runes := []rune(w[1:])
			lastR := runes[len(runes)-1]
			if longName, ok := byShort[lastR]; ok {
				fl := byLong[longName]
				if fl.effectiveType() != TypeBool {
					flCopy := fl
					pendingFlag = &flCopy
				}
			}
			continue
		}

		if positionalIndex == 0 && len(current.Subcommands) > 0 {
			if sub := findSubcommand(current, w); sub != nil {
				current = sub
				lineage = append(lineage, sub)
				cmdPath = append(cmdPath, sub.Name)
				byLong, byShort = buildActiveFlagTable(lineage, cfg)
				continue
			}
			if len(lineage) == 1 && !cfg.DisableBuiltinCompletion && w == "completion" && findSubcommand(current, "completion") == nil {
				// Completing shell argument for built-in `completion <shell>`
				var out []CompletionCandidate
				for _, sh := range []string{"bash", "zsh", "fish"} {
					if strings.HasPrefix(sh, prefix) {
						out = append(out, CompletionCandidate{Value: sh, Description: "Generate " + sh + " completion script"})
					}
				}
				return out, DirectiveNoFileComp
			}
		}
		positionalIndex++
	}

	// Case 1: Completing the value of a preceding flag (e.g. `--format <TAB>`)
	if !afterDashDash && pendingFlag != nil {
		return completeFlagValues(ctx, cfg.CompletionTimeout, *pendingFlag, cmdPath, prefix, "", parsedSafeFlags), DirectiveNoFileComp
	}

	// Case 2: Completing an inline `--flag=value` (e.g. `--format=js<TAB>`)
	if !afterDashDash && strings.HasPrefix(prefix, "--") {
		if eqIdx := strings.IndexByte(prefix, '='); eqIdx > 2 {
			flagName := prefix[2:eqIdx]
			valPrefix := prefix[eqIdx+1:]
			if fl, ok := byLong[flagName]; ok && !fl.Hidden {
				return completeFlagValues(ctx, cfg.CompletionTimeout, fl, cmdPath, valPrefix, "--"+flagName+"=", parsedSafeFlags), DirectiveNoFileComp
			}
			return nil, DirectiveNoFileComp
		}
	}

	// Case 3: Completing flag names when prefix starts with "-" prior to "--"
	if !afterDashDash && strings.HasPrefix(prefix, "-") {
		return completeFlagNames(current, lineage, byLong, cfg, prefix), DirectiveNoFileComp
	}

	// Case 4: Completing subcommands and/or positional arguments
	var candidates []CompletionCandidate

	if !afterDashDash && positionalIndex == 0 {
		for _, sub := range current.Subcommands {
			if sub.Hidden {
				continue
			}
			if strings.HasPrefix(sub.Name, prefix) {
				candidates = append(candidates, CompletionCandidate{
					Value:       SanitizeSingleLine(sub.Name),
					Description: SanitizeSingleLine(sub.Summary),
				})
			}
			for _, al := range sub.Aliases {
				if strings.HasPrefix(al, prefix) {
					candidates = append(candidates, CompletionCandidate{
						Value:       SanitizeSingleLine(al),
						Description: SanitizeSingleLine("Alias for " + sub.Name),
					})
				}
			}
		}
		if len(lineage) == 1 {
			if !cfg.DisableBuiltinHelp && findSubcommand(current, "help") == nil && strings.HasPrefix("help", prefix) {
				candidates = append(candidates, CompletionCandidate{Value: "help", Description: "Display help for any command"})
			}
			if !cfg.DisableBuiltinVersion && current.Version != "" && findSubcommand(current, "version") == nil && strings.HasPrefix("version", prefix) {
				candidates = append(candidates, CompletionCandidate{Value: "version", Description: "Print application version"})
			}
			if !cfg.DisableBuiltinCompletion && findSubcommand(current, "completion") == nil && strings.HasPrefix("completion", prefix) {
				candidates = append(candidates, CompletionCandidate{Value: "completion", Description: "Generate shell completion script"})
			}
		}
	}

	// Positional argument completion when applicable
	if len(current.Args) > 0 && (afterDashDash || len(current.Subcommands) == 0 || current.Handler != nil || positionalIndex > 0) {
		var targetArg *ArgSpec
		if positionalIndex < len(current.Args) {
			a := current.Args[positionalIndex]
			targetArg = &a
		} else if current.Args[len(current.Args)-1].Variadic {
			a := current.Args[len(current.Args)-1]
			targetArg = &a
		}
		if targetArg != nil && !targetArg.isSensitive() {
			argCands := completeArgValues(ctx, cfg.CompletionTimeout, *targetArg, positionalIndex, cmdPath, prefix, parsedSafeFlags)
			candidates = append(candidates, argCands...)
		}
	}

	return deduplicateAndSanitizeCandidates(candidates), DirectiveNoFileComp
}

func completeFlagNames(current *Command, lineage []*Command, byLong map[string]FlagSpec, cfg AppConfig, prefix string) []CompletionCandidate {
	var cands []CompletionCandidate
	names := make([]string, 0, len(byLong))
	for k := range byLong {
		names = append(names, k)
	}
	sort.Strings(names)

	for _, name := range names {
		fl := byLong[name]
		if fl.Hidden {
			continue
		}
		longTok := "--" + fl.Name
		if strings.HasPrefix(longTok, prefix) {
			cands = append(cands, CompletionCandidate{
				Value:       longTok,
				Description: SanitizeSingleLine(fl.Description),
			})
		}
		if fl.Negatable {
			negTok := "--no-" + fl.Name
			if strings.HasPrefix(negTok, prefix) {
				cands = append(cands, CompletionCandidate{
					Value:       negTok,
					Description: SanitizeSingleLine("Negate --" + fl.Name),
				})
			}
		}
		if prefix == "-" && fl.Short != 0 {
			shortTok := "-" + string(fl.Short)
			cands = append(cands, CompletionCandidate{
				Value:       shortTok,
				Description: SanitizeSingleLine(fl.Description),
			})
		}
	}

	if !cfg.DisableBuiltinHelp {
		if strings.HasPrefix("--help", prefix) {
			cands = append(cands, CompletionCandidate{Value: "--help", Description: "Show help for this command"})
		}
		if prefix == "-" {
			cands = append(cands, CompletionCandidate{Value: "-h", Description: "Show help for this command"})
		}
	}
	if len(lineage) == 1 && !cfg.DisableBuiltinVersion && current.Version != "" {
		if strings.HasPrefix("--version", prefix) {
			cands = append(cands, CompletionCandidate{Value: "--version", Description: "Show version information"})
		}
	}

	return deduplicateAndSanitizeCandidates(cands)
}

func completeFlagValues(ctx context.Context, timeout time.Duration, fl FlagSpec, cmdPath []string, valPrefix, valueOutPrefix string, parsedSafeFlags map[string]string) []CompletionCandidate {
	if fl.isSensitive() {
		return nil
	}
	var raw []CompletionCandidate
	for _, ch := range fl.Choices {
		if strings.HasPrefix(ch, valPrefix) {
			raw = append(raw, CompletionCandidate{
				Value:       valueOutPrefix + ch,
				Description: "Allowed value for --" + fl.Name,
			})
		}
	}
	if fl.effectiveType() == TypeBool && len(fl.Choices) == 0 {
		for _, b := range []string{"true", "false"} {
			if strings.HasPrefix(b, valPrefix) {
				raw = append(raw, CompletionCandidate{
					Value:       valueOutPrefix + b,
					Description: "Boolean value for --" + fl.Name,
				})
			}
		}
	}
	if fl.Completer != nil {
		dyn := invokeCompleterBounded(ctx, timeout, fl.Completer, CompletionRequest{
			CommandPath: append([]string(nil), cmdPath...),
			FlagName:    fl.Name,
			Prefix:      valPrefix,
			ParsedFlags: parsedSafeFlags,
		})
		for _, dc := range dyn {
			if strings.HasPrefix(dc.Value, valPrefix) {
				raw = append(raw, CompletionCandidate{
					Value:       valueOutPrefix + dc.Value,
					Description: dc.Description,
				})
			}
		}
	}
	return deduplicateAndSanitizeCandidates(raw)
}

func completeArgValues(ctx context.Context, timeout time.Duration, arg ArgSpec, argIndex int, cmdPath []string, prefix string, parsedSafeFlags map[string]string) []CompletionCandidate {
	if arg.isSensitive() {
		return nil
	}
	var raw []CompletionCandidate
	for _, ch := range arg.Choices {
		if strings.HasPrefix(ch, prefix) {
			raw = append(raw, CompletionCandidate{
				Value:       ch,
				Description: "Allowed value for <" + arg.Name + ">",
			})
		}
	}
	if arg.Completer != nil {
		dyn := invokeCompleterBounded(ctx, timeout, arg.Completer, CompletionRequest{
			CommandPath: append([]string(nil), cmdPath...),
			ArgName:     arg.Name,
			ArgIndex:    argIndex,
			Prefix:      prefix,
			ParsedFlags: parsedSafeFlags,
		})
		for _, dc := range dyn {
			if strings.HasPrefix(dc.Value, prefix) {
				raw = append(raw, dc)
			}
		}
	}
	return deduplicateAndSanitizeCandidates(raw)
}

func invokeCompleterBounded(parent context.Context, timeout time.Duration, provider CompletionProvider, req CompletionRequest) []CompletionCandidate {
	if provider == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	cctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	type compResult struct {
		cands []CompletionCandidate
		err   error
	}
	ch := make(chan compResult, 1)
	go func() {
		cands, err := provider(cctx, req)
		ch <- compResult{cands: cands, err: err}
	}()

	select {
	case <-cctx.Done():
		return nil
	case res := <-ch:
		if res.err != nil {
			return nil
		}
		return res.cands
	}
}

func deduplicateAndSanitizeCandidates(in []CompletionCandidate) []CompletionCandidate {
	seen := make(map[string]bool, len(in))
	out := make([]CompletionCandidate, 0, len(in))
	for _, c := range in {
		val := SanitizeSingleLine(c.Value)
		if val == "" || seen[val] {
			continue
		}
		seen[val] = true
		out = append(out, CompletionCandidate{
			Value:       val,
			Description: SanitizeSingleLine(c.Description),
		})
	}
	return out
}

// CompletionScript returns the shell completion integration script for the App's root command.
func (a *App) CompletionScript(shell Shell) (string, error) {
	a.mu.RLock()
	name := "app"
	if a.root != nil && a.root.Name != "" {
		name = a.root.Name
	}
	a.mu.RUnlock()
	return CompletionScriptForCommand(name, shell)
}

// CompletionScriptForCommand generates a verified, eval-free shell completion script
// for the given program name and target shell (ShellBash, ShellZsh, or ShellFish).
func CompletionScriptForCommand(programName string, shell Shell) (string, error) {
	prog := SanitizeSingleLine(programName)
	if !isValidIdentifierToken(prog) {
		return "", NewUsageError(
			CodeValidationFailed,
			ErrValidationFailed,
			prog,
			fmt.Sprintf("invalid program name %q for completion script", prog),
			"",
			nil,
			nil,
		)
	}
	fnSafe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			return r
		}
		return '_'
	}, prog)

	switch shell {
	case ShellBash:
		return fmt.Sprintf(`# bash completion for %s (generated by rawgo-console; data-only protocol)
_%s_completions() {
    local cur
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    local -a args
    args=("${COMP_WORDS[@]:1}")
    local line val
    while IFS= read -r line; do
        if [[ "$line" == :* ]]; then
            continue
        fi
        val="${line%%%%$'\t'*}"
        if [[ -n "$val" ]]; then
            COMPREPLY+=("$val")
        fi
    done < <("%s" __complete -- "${args[@]}" 2>/dev/null)
}
complete -o default -F _%s_completions %s
`, prog, fnSafe, prog, fnSafe, prog), nil

	case ShellZsh:
		return fmt.Sprintf(`#compdef %s
# zsh completion for %s (generated by rawgo-console; data-only protocol)
_%s() {
    local -a completions
    local -a args
    args=("${words[@]:1}")
    local line val desc
    while IFS= read -r line; do
        if [[ "$line" == :* ]]; then
            continue
        fi
        val="${line%%%%$'\t'*}"
        if [[ "$line" == *$'\t'* ]]; then
            desc="${line#*$'\t'}"
            completions+=("${val}:${desc}")
        elif [[ -n "$val" ]]; then
            completions+=("${val}")
        fi
    done < <("%s" __complete -- "${args[@]}" 2>/dev/null)
    _describe 'values' completions
}
compdef _%s %s
`, prog, prog, fnSafe, prog, fnSafe, prog), nil

	case ShellFish:
		return fmt.Sprintf(`# fish completion for %s (generated by rawgo-console; data-only protocol)
function __%s_perform_completion
    set -l tokens (commandline -opc)
    set -l cur (commandline -ct)
    set -e tokens[1]
    for line in ("%s" __complete -- $tokens "$cur" 2>/dev/null)
        if not string match -qr '^:' -- "$line"
            printf "%%s\n" "$line"
        end
    end
end
complete -c %s -f -a "(__%s_perform_completion)"
`, prog, fnSafe, prog, prog, fnSafe), nil

	default:
		return "", NewUsageError(
			CodeValidationFailed,
			ErrValidationFailed,
			prog,
			fmt.Sprintf("unsupported shell %q (supported shells: bash, zsh, fish)", SanitizeSingleLine(string(shell))),
			"use bash, zsh, or fish",
			map[string]any{"shell": SanitizeSingleLine(string(shell)), "supported_shells": []string{"bash", "zsh", "fish"}},
			nil,
		)
	}
}
