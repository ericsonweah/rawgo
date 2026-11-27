package sdspa

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// SdspaBrowserConfig is the configuration payload exported by Go to
// `window.__RAWGO_SDSPA_CONFIG__` / `window.__RAWNODE_SDSPA_CONFIG__` and consumed by
// frontend/sdspa/index.js (`SdspaRuntime` & `bootSdspa`).
type SdspaBrowserConfig struct {
	Endpoint      string   `json:"endpoint"`
	Version       string   `json:"version"`
	DefaultLayout string   `json:"defaultLayout"`
	EnableSSE     bool     `json:"enableSse"`
	SSEEndpoint   string   `json:"sseEndpoint,omitempty"`
	Outlets       []string `json:"outlets,omitempty"`
}

// ExportBrowserConfig returns the SdspaBrowserConfig for this Engine instance.
func (e *Engine) ExportBrowserConfig(outlets ...string) SdspaBrowserConfig {
	endpoint := "/_sdspa"
	version := "v1"
	layout := "default"
	enableSSE := false
	if e != nil {
		if strings.TrimSpace(e.cfg.Endpoint) != "" {
			endpoint = strings.TrimSpace(e.cfg.Endpoint)
		}
		if strings.TrimSpace(e.version) != "" {
			version = strings.TrimSpace(e.version)
		}
		if strings.TrimSpace(e.cfg.DefaultLayout) != "" {
			layout = strings.TrimSpace(e.cfg.DefaultLayout)
		}
		enableSSE = e.cfg.EnableSSE
	}
	var sseEndpoint string
	if enableSSE {
		sseEndpoint = strings.TrimRight(endpoint, "/") + "/events"
	}
	if len(outlets) == 0 {
		outlets = []string{"main"}
	}
	return SdspaBrowserConfig{
		Endpoint:      endpoint,
		Version:       version,
		DefaultLayout: layout,
		EnableSSE:     enableSSE,
		SSEEndpoint:   sseEndpoint,
		Outlets:       outlets,
	}
}

// RenderBrowserBootstrapScript emits a CSP-nonce-aware `<script type="module">` tag that
// boots `/_frontend/sdspa/index.js` (`bootSdspa`) with the Engine's SdspaBrowserConfig.
func (e *Engine) RenderBrowserBootstrapScript(cspNonce string, outlets ...string) (string, error) {
	cfg := e.ExportBrowserConfig(outlets...)
	rawJSON, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("sdspa: marshal browser config: %w", err)
	}
	safeJSON := strings.ReplaceAll(string(rawJSON), "</", `<\/`)
	nonceAttr := ""
	if trimmed := strings.TrimSpace(cspNonce); trimmed != "" {
		nonceAttr = fmt.Sprintf(` nonce="%s"`, html.EscapeString(trimmed))
	}
	return fmt.Sprintf(
		`<script type="module"%s>import { bootSdspa } from "/_frontend/sdspa/index.js"; globalThis.__RAWGO_SDSPA_CONFIG__ = %s; globalThis.__RAWNODE_SDSPA_CONFIG__ = globalThis.__RAWGO_SDSPA_CONFIG__; await bootSdspa({ config: globalThis.__RAWGO_SDSPA_CONFIG__ });</script>`,
		nonceAttr,
		safeJSON,
	), nil
}
