package css_test

import (
	"fmt"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/css"
)

func ExampleStylesheet() {
	sheet := css.Stylesheet()
	fmt.Println("Has @layer header:", strings.Contains(sheet, "@layer reset, tokens, base, themes, layouts, components, utilities;"))
	// Output:
	// Has @layer header: true
}

func ExampleBuildThemeCSS() {
	themeCSS, err := css.BuildThemeCSS(css.ThemeConfig{
		Selector: "[data-brand=\"ocean\"]",
		LightTokens: map[string]string{
			"--raw-primary": "#0284c7",
		},
		DarkTokens: map[string]string{
			"--raw-primary": "#38bdf8",
		},
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(strings.Contains(themeCSS, "--raw-primary-light: #0284c7;"))
	fmt.Println(strings.Contains(themeCSS, "light-dark(var(--raw-primary-light), var(--raw-primary-dark))"))
	// Output:
	// true
	// true
}

func ExampleBuildBundle() {
	bundle, err := css.BuildBundle(css.BundleOptions{
		Profile: css.ProfileScopedCoexistence,
		Minify:  true,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println("Profile:", bundle.Profile)
	fmt.Println("Minified smaller than uncompressed:", bundle.MinifiedSize < bundle.UncompressedSize)
	// Output:
	// Profile: scoped-coexistence
	// Minified smaller than uncompressed: true
}
