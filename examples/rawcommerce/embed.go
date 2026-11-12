package main

import "embed"

// EmbeddedAssets bundles server-rendered templates and zero-dependency browser static assets
// so RawCommerce runs identically from any working directory while keeping resources/views and static/
// inspectable on disk for rawgo typegen and rawgo lsp.
//
//go:embed resources/views/*.rawgo.html static/*
var EmbeddedAssets embed.FS
