package main

import "embed"

// embeddedViewsFS bundles Sovereign Press's Blade pages and Layout-as-Theme files
// (resources/views/layouts/themes/*) into a single zero-dependency Go binary.
//
//go:embed resources/views
var embeddedViewsFS embed.FS
