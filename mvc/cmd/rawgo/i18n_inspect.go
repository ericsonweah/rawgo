package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/ericsonweah/rawgo/primitives/i18n"
)

func cmdI18nInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("i18n-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run standalone i18n CLDR plural, ICU, and browser bundle self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cat := i18n.NewCatalog("en-US")
	_ = cat.SetMessages("en-US", map[string]string{
		"items": "{count, plural, =0 {none} one {# item} other {# items}}",
	})
	_ = cat.SetMessages("ru-RU", map[string]string{
		"items": "{count, plural, one {# элемент} few {# элемента} many {# элементов} other {# элемента}}",
	})
	_ = cat.SetMessages("ar-EG", map[string]string{
		"items": "{count, plural, zero {صفر} one {واحد} two {اثنان} few {# عناصر} many {# عنصرا} other {# عنصر}}",
	})

	ruText, err := cat.Format("ru-RU", "items", map[string]any{"count": 23})
	if err != nil || (ruText != "23\u00a0элемента" && ruText != "23 элемента") {
		fmt.Fprintf(stderr, "i18n-inspect self-test failed on ru-RU plural: %q err=%v\n", ruText, err)
		return 1
	}
	arBundle := cat.ExportBrowserBundle("ar-EG")
	if arBundle.Direction != i18n.DirectionRTL || len(arBundle.SHA256) != 64 {
		fmt.Fprintf(stderr, "i18n-inspect self-test failed on ar-EG bundle: %+v\n", arBundle)
		return 1
	}

	if *selfTest && !*asJSON {
		fmt.Fprintln(stdout, "[OK] rawgo i18n-inspect self-test PASSED (BCP 47, CLDR plurals, ICU, RTL/LTR, BrowserBundle SHA-256)")
		return 0
	}

	report := map[string]any{
		"primitive":         "github.com/ericsonweah/rawgo/primitives/i18n",
		"version":           "v0.1.0",
		"supported_locales": cat.SupportedLocales(),
		"ru_sample":         ruText,
		"ar_direction":      arBundle.Direction,
		"self_test":         "PASS",
		"status":            "OK",
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}
