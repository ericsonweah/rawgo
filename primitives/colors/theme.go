package colors

// StatusLevel identifies the semantic severity of a CLI or diagnostic status message.
type StatusLevel uint8

const (
	// StatusSuccess indicates a completed or healthy operation ("[OK]").
	StatusSuccess StatusLevel = iota
	// StatusInfo indicates an informational diagnostic ("[INFO]").
	StatusInfo
	// StatusWarning indicates a non-fatal warning or degraded condition ("[WARN]").
	StatusWarning
	// StatusError indicates an operation failure or error ("[ERR]").
	StatusError
	// StatusDebug indicates a low-priority developer or trace message ("[DBG]").
	StatusDebug
)

// DefaultLabel returns the non-color textual badge for l so status is never
// communicated through color alone.
func (l StatusLevel) DefaultLabel() string {
	switch l {
	case StatusSuccess:
		return "[OK]"
	case StatusInfo:
		return "[INFO]"
	case StatusWarning:
		return "[WARN]"
	case StatusError:
		return "[ERR]"
	case StatusDebug:
		return "[DBG]"
	default:
		return "[LOG]"
	}
}

// Theme groups application- or renderer-scoped semantic Style definitions.
// Themes are immutable value structs owned locally by the caller or Renderer.
type Theme struct {
	Success      Style
	SuccessBadge Style
	Info         Style
	InfoBadge    Style
	Warning      Style
	WarningBadge Style
	Error        Style
	ErrorBadge   Style
	Muted        Style
	Debug        Style
	Heading      Style
	Code         Style
	Key          Style
	Value        Style
}

// DefaultTheme returns the standard semantic CLI and diagnostic theme.
func DefaultTheme() Theme {
	return Theme{
		Success:      NewStyle().Foreground(Green),
		SuccessBadge: NewStyle().Foreground(Green).Bold(),
		Info:         NewStyle().Foreground(Cyan),
		InfoBadge:    NewStyle().Foreground(Cyan).Bold(),
		Warning:      NewStyle().Foreground(Yellow),
		WarningBadge: NewStyle().Foreground(Yellow).Bold(),
		Error:        NewStyle().Foreground(Red),
		ErrorBadge:   NewStyle().Foreground(Red).Bold(),
		Muted:        NewStyle().Foreground(BrightBlack).Dim(),
		Debug:        NewStyle().Foreground(Magenta).Dim(),
		Heading:      NewStyle().Bold().Underline(),
		Code:         NewStyle().Foreground(Cyan),
		Key:          NewStyle().Foreground(Blue).Bold(),
		Value:        NewStyle(),
	}
}

// HighContrastTheme returns a high-contrast semantic theme using bright ANSI
// colors and explicit attributes for improved legibility.
func HighContrastTheme() Theme {
	return Theme{
		Success:      NewStyle().Foreground(BrightGreen).Bold(),
		SuccessBadge: NewStyle().Foreground(Black).Background(BrightGreen).Bold(),
		Info:         NewStyle().Foreground(BrightCyan).Bold(),
		InfoBadge:    NewStyle().Foreground(Black).Background(BrightCyan).Bold(),
		Warning:      NewStyle().Foreground(BrightYellow).Bold(),
		WarningBadge: NewStyle().Foreground(Black).Background(BrightYellow).Bold(),
		Error:        NewStyle().Foreground(BrightRed).Bold(),
		ErrorBadge:   NewStyle().Foreground(BrightWhite).Background(Red).Bold(),
		Muted:        NewStyle().Foreground(White).Dim(),
		Debug:        NewStyle().Foreground(BrightMagenta),
		Heading:      NewStyle().Foreground(BrightWhite).Bold().Underline(),
		Code:         NewStyle().Foreground(BrightCyan).Bold(),
		Key:          NewStyle().Foreground(BrightBlue).Bold(),
		Value:        NewStyle().Foreground(BrightWhite),
	}
}

// PlainTheme returns an unstyled semantic theme with zero colors or attributes.
func PlainTheme() Theme {
	return Theme{}
}

// Status formats a status message with an explicit non-color label (defaulting to
// level.DefaultLabel(), e.g. "[OK]", "[WARN]", "[ERR]", "[INFO]") followed by
// sanitized message text. When color is disabled, the textual label remains intact.
func (r *Renderer) Status(level StatusLevel, customLabel, message string) string {
	t := r.Theme()
	label := SanitizeSingleLine(customLabel)
	if label == "" {
		label = level.DefaultLabel()
	}
	var badgeStyle, msgStyle Style
	switch level {
	case StatusSuccess:
		badgeStyle, msgStyle = t.SuccessBadge, t.Success
	case StatusInfo:
		badgeStyle, msgStyle = t.InfoBadge, t.Info
	case StatusWarning:
		badgeStyle, msgStyle = t.WarningBadge, t.Warning
	case StatusError:
		badgeStyle, msgStyle = t.ErrorBadge, t.Error
	case StatusDebug:
		badgeStyle, msgStyle = t.Debug, t.Muted
	}
	cleanMsg := Sanitize(message)
	if cleanMsg == "" {
		return r.Render(badgeStyle, label)
	}
	return r.RenderSpans(badgeStyle.Span(label), Text(" "), msgStyle.Span(cleanMsg))
}

// SuccessLine formats a StatusSuccess message with the "[OK]" badge.
func (r *Renderer) SuccessLine(message string) string {
	return r.Status(StatusSuccess, "[OK]", message)
}

// InfoLine formats a StatusInfo message with the "[INFO]" badge.
func (r *Renderer) InfoLine(message string) string {
	return r.Status(StatusInfo, "[INFO]", message)
}

// WarningLine formats a StatusWarning message with the "[WARN]" badge.
func (r *Renderer) WarningLine(message string) string {
	return r.Status(StatusWarning, "[WARN]", message)
}

// ErrorLine formats a StatusError message with the "[ERR]" badge.
func (r *Renderer) ErrorLine(message string) string {
	return r.Status(StatusError, "[ERR]", message)
}

// MutedText renders message using the theme's Muted style.
func (r *Renderer) MutedText(message string) string {
	return r.Render(r.Theme().Muted, message)
}

// KeyValue formats a "key=value" diagnostic pair using the theme's Key and Value styles.
func (r *Renderer) KeyValue(key, value string) string {
	t := r.Theme()
	return r.RenderSpans(
		t.Key.Span(SanitizeSingleLine(key)),
		t.Muted.Span("="),
		t.Value.Span(SanitizeSingleLine(value)),
	)
}
