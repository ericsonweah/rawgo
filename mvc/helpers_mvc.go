package mvc

import (
	"context"
	"fmt"
	"html/template"

	"github.com/ericsonweah/rawgo/primitives/helpers"
)

func registerHelpersTemplateFuncs(funcs template.FuncMap) {
	if funcs == nil {
		return
	}
	funcs["format_thousands"] = func(n int64) string {
		return helpers.FormatThousands(n, ',')
	}
	funcs["format_bytes_iec"] = helpers.FormatBytesIEC
	funcs["format_percentage"] = helpers.FormatPercentage
	funcs["format_human_duration"] = helpers.FormatHumanDuration
	funcs["relative_time"] = helpers.RelativeTime
	funcs["mask_email"] = helpers.MaskEmail
	funcs["truncate_middle"] = helpers.TruncateMiddle
	funcs["truncate_words"] = helpers.TruncateWords
	funcs["pad_left"] = helpers.PadLeft
	funcs["pad_right"] = helpers.PadRight
}

func (app *App) configureHelpersIntegration() {
	app.RegisterOperation("helpers.summarize_numbers", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		vals, _ := input["values"].([]float64)
		return a.SummarizeMetricValues(vals)
	})

	app.RegisterOperation("helpers.safe_join_path", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		rel := fmt.Sprintf("%v", input["path"])
		return a.SafeDataPath(rel)
	})

	app.RegisterOperation("helpers.normalize_url", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		rawURL := fmt.Sprintf("%v", input["url"])
		norm, err := helpers.NormalizeURL(rawURL)
		if err != nil {
			return nil, err
		}
		redacted, err := a.RedactExternalURL(norm)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"normalized": norm,
			"redacted":   redacted,
		}, nil
	})
}

// SafeDataPath resolves elems strictly inside app.DataDir using helpers.SafeJoinPath,
// rejecting path traversal attempts with helpers.ErrPathTraversal.
func (app *App) SafeDataPath(elems ...string) (string, error) {
	if app != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_helpers_safe_path_checks_total").Inc()
	}
	return helpers.SafeJoinPath(app.DataDir, elems...)
}

// SummarizeMetricValues computes a helpers.StatsSummary (Welford variance, mean, median, P90/P95/P99)
// over values and increments an MVC telemetry counter.
func (app *App) SummarizeMetricValues(values []float64) (helpers.StatsSummary, error) {
	if app != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_helpers_stats_summaries_total").Inc()
	}
	return helpers.SummarizeNumbers(values)
}

// RedactExternalURL parses rawURL with helpers.ParseURLBuilder and masks userinfo credentials
// and sensitive query parameters.
func (app *App) RedactExternalURL(rawURL string) (string, error) {
	ub, err := helpers.ParseURLBuilder(rawURL)
	if err != nil {
		return "", err
	}
	return ub.RedactedString(), nil
}
