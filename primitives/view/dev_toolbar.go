package view

import (
	"context"
	"fmt"
	"html"
	"strings"
	"sync/atomic"
)

// DevToolbarRendererFunc renders the HTML snippet for the injectable RawGo developer toolbar.
type DevToolbarRendererFunc func(ctx context.Context, props map[string]any) string

// SetDevToolbarRenderer configures a custom renderer (such as observe.InspectorHub) for
// @devtoolbar, <x-dev-toolbar />, {{devToolbar}}, and automatic dev toolbar injection.
func (e *Engine) SetDevToolbarRenderer(fn DevToolbarRendererFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.devToolbarRenderer = fn
}

// SetAutoInjectDevToolbar enables or disables automatic injection of the developer toolbar
// before </body> on full-page renders.
func (e *Engine) SetAutoInjectDevToolbar(enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.autoInjectDevToolbar = enabled
}

// AutoInjectDevToolbar reports whether automatic dev toolbar injection is enabled.
func (e *Engine) AutoInjectDevToolbar() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.autoInjectDevToolbar
}

// ReloadRevision returns the Engine's current hot-reload revision counter.
func (e *Engine) ReloadRevision() uint64 {
	return atomic.LoadUint64(&e.reloadRevision)
}

// BumpReloadRevision increments the Engine's hot-reload revision counter, clears cached disk view revisions, and notifies any observer.
func (e *Engine) BumpReloadRevision() uint64 {
	e.mu.Lock()
	clear(e.cachedFileRevs)
	clear(e.cachedLayeredViews)
	e.mu.Unlock()
	rev := atomic.AddUint64(&e.reloadRevision, 1)
	e.emitEvent(context.Background(), "view.hot_reload", map[string]any{
		"revision": rev,
	})
	return rev
}

// RenderDevToolbar renders the injectable Blade developer overlay toolbar using the configured
// DevToolbarRendererFunc or a standalone built-in fallback toolbar.
func (e *Engine) RenderDevToolbar(props map[string]any) string {
	e.mu.RLock()
	renderer := e.devToolbarRenderer
	e.mu.RUnlock()

	if renderer != nil {
		if out := renderer(context.Background(), props); strings.TrimSpace(out) != "" {
			return out
		}
	}

	consolePath := "/_rawgo/inspector"
	wsPath := "/ws/live"
	if props != nil {
		if cp, ok := props["consolePath"]; ok && strings.TrimSpace(fmt.Sprint(cp)) != "" {
			consolePath = strings.TrimSpace(fmt.Sprint(cp))
		} else if cp, ok := props["console_path"]; ok && strings.TrimSpace(fmt.Sprint(cp)) != "" {
			consolePath = strings.TrimSpace(fmt.Sprint(cp))
		}
		if wp, ok := props["wsPath"]; ok && strings.TrimSpace(fmt.Sprint(wp)) != "" {
			wsPath = strings.TrimSpace(fmt.Sprint(wp))
		} else if wp, ok := props["ws_path"]; ok && strings.TrimSpace(fmt.Sprint(wp)) != "" {
			wsPath = strings.TrimSpace(fmt.Sprint(wp))
		}
	}
	rev := e.ReloadRevision()

	return fmt.Sprintf(`<!-- RawGo Injectable Blade Dev Overlay Toolbar -->
<aside id="rawgo-dev-toolbar" data-console-path="%s" data-ws-path="%s" data-hot-reload-rev="%d" aria-label="RawGo Developer Overlay Toolbar">
  <strong>RawGo Inspector</strong>
  <span id="rawgo-badge-queries">Queries: 0</span>
  <span id="rawgo-badge-timetravel">MVCC Diffs: 0</span>
  <span id="rawgo-badge-outbox">Outbox: 0</span>
  <span id="rawgo-badge-agents">Agents: 0</span>
  <span id="rawgo-badge-traces">Traces: 0</span>
  <span id="rawgo-badge-hotreload">Reload #%d</span>
  <button type="button" commandfor="rawgo-dev-drawer" command="toggle-popover">Toggle Inspector</button>
  <button type="button" commandfor="rawgo-timetravel-dialog" command="show-modal">Time-Travel Debugger</button>
  <a href="%s">Open Console</a>
</aside>
<div id="rawgo-dev-drawer" popover="manual">
  <strong>RawGo Live Inspector Overlay</strong>
  <button type="button" commandfor="rawgo-dev-drawer" command="hide-popover">Close Overlay</button>
</div>
<dialog id="rawgo-timetravel-dialog">
  <h3>Interactive MVCC Time-Travel Debugger</h3>
  <button type="button" commandfor="rawgo-timetravel-dialog" command="close">Close Debugger</button>
</dialog>`,
		html.EscapeString(consolePath),
		html.EscapeString(wsPath),
		rev,
		rev,
		html.EscapeString(consolePath),
	)
}

// InjectDevToolbarBeforeBodyClose injects toolbarHTML immediately before the closing </body> tag
// (or appends it if </body> is absent), skipping injection if #rawgo-dev-toolbar is already present.
func InjectDevToolbarBeforeBodyClose(pageHTML, toolbarHTML string) string {
	if strings.TrimSpace(toolbarHTML) == "" || strings.Contains(pageHTML, `id="rawgo-dev-toolbar"`) {
		return pageHTML
	}
	lower := strings.ToLower(pageHTML)
	if idx := strings.LastIndex(lower, "</body>"); idx >= 0 {
		return pageHTML[:idx] + toolbarHTML + pageHTML[idx:]
	}
	return pageHTML + toolbarHTML
}
