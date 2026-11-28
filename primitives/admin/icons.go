package admin

import "fmt"

// Clean-room independently authored inline SVG iconography for wp-admin & Block Editor parity.
// All icons use geometric primitives authored from scratch in RawGo (zero third-party/Dashicons code).

func rawgoBrandEmblemSVG(size int) string {
	return fmt.Sprintf(
		`<svg class="rg-svg-emblem" width="%d" height="%d" viewBox="0 0 24 24" fill="none" aria-hidden="true" focusable="false">`+
			`<circle cx="12" cy="12" r="10" stroke="currentColor" stroke-width="1.9"/>`+
			`<path d="M8.5 16.5V7.5h4.2c1.8 0 3 1 3 2.6 0 1.2-.7 2.1-1.9 2.4l2.3 4h-2.2l-2-3.7h-1.4v3.7H8.5zm2-5.3h2c.8 0 1.3-.4 1.3-1.1 0-.7-.5-1.1-1.3-1.1h-2v2.2z" fill="currentColor"/>`+
			`</svg>`,
		size, size,
	)
}

func wpMenuSVG(kind string) string {
	switch kind {
	case "dashboard":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 3a8 8 0 0 0-8 8c0 2.2.9 4.2 2.3 5.7l1.4-1.4A6 6 0 1 1 16 11h2a8 8 0 0 0-8-8zm0 4a1 1 0 0 0-.9.6l-2 4.5a1.5 1.5 0 1 0 2.7 1.3l2-4.5A1 1 0 0 0 10 7z"/></svg>`
	case "post":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M11.8 2.5 17.5 8.2l-1.4 1.4-1.1-1.1-3.2 3.2.7 2.8-1.4 1.4-3.2-3.2-4.2 4.2-1.1-1.1 4.2-4.2-3.2-3.2 1.4-1.4 2.8.7 3.2-3.2-1.1-1.1 1.4-1.4z"/></svg>`
	case "media":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 4h9a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1zm1 6.5 2.2-2.6 1.8 2 1.5-1.6L11 10.5H4zM15 6h3v7.5a2.5 2.5 0 1 1-1.5-2.3V8h-1.5V6z"/></svg>`
	case "page":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M5 2h7l4 4v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1zm6.5 1.5V7H15l-3.5-3.5zM6.5 9h7v1.3h-7V9zm0 2.8h7v1.3h-7v-1.3zm0 2.8h4.5v1.3H6.5v-1.3z"/></svg>`
	case "comments":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h14a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H8l-4 3.5V14H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z"/></svg>`
	case "cpt":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 2h12a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1zm2 3v1.5h8V5H6zm0 3.5V10h8V8.5H6zm0 3.5v1.5h5V12H6z"/></svg>`
	case "appearance":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M16.7 3.3a1.8 1.8 0 0 0-2.5 0L8.8 8.7l2.5 2.5 5.4-5.4a1.8 1.8 0 0 0 0-2.5zM7.6 9.9c-1.5.2-2.7 1.3-3 2.8-.2 1.1-.8 1.9-1.8 2.3.9.9 2.3 1.4 3.7 1.2 1.8-.3 3.2-1.7 3.4-3.5l-2.3-2.8z"/></svg>`
	case "users":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 10a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zm0 1.8c-3.3 0-6.5 1.7-6.5 4.2V17h13v-1c0-2.5-3.2-4.2-6.5-4.2z"/></svg>`
	case "tools":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M16.8 6.4a4.5 4.5 0 0 1-5.6 5.6l-5.8 5.8a1.5 1.5 0 0 1-2.1-2.1L9.1 9.9a4.5 4.5 0 0 1 5.6-5.6l-2.3 2.3 2.1 2.1 2.3-2.3z"/></svg>`
	case "settings":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 4h14v1.6H3V4zm3 3.2h2.2v3.6H6V7.2zM3 8.2h2v1.6H3V8.2zm6.2 0H17v1.6H9.2V8.2zm2.6 3.2H14V15h-2.2v-3.6zM3 12.4h7.8V14H3v-1.6zm12 0h2V14h-2v-1.6z"/></svg>`
	case "resource":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h14a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zm1 3v3h5V6H4zm7 0v3h5V6h-5zm-7 5v4h5v-4H4zm7 0v4h5v-4h-5z"/></svg>`
	case "collapse":
		return `<svg class="rg-collapse-icon" width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2a8 8 0 1 0 0 16 8 8 0 0 0 0-16zm1.5 11.2L8.3 10l3.2-3.2 1.1 1.1L10.5 10l2.1 2.1-1.1 1.1z"/></svg>`
	case "home":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2.5 2 9h2.2v8h4.3v-5h3v5h4.3V9H18L10 2.5z"/></svg>`
	case "plus":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M11 4H9v5H4v2h5v5h2v-5h5V9h-5V4z"/></svg>`
	case "search":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M8.5 3a5.5 5.5 0 1 0 3.5 9.7l4.1 4.1 1.4-1.4-4.1-4.1A5.5 5.5 0 0 0 8.5 3zm0 2a3.5 3.5 0 1 1 0 7 3.5 3.5 0 0 1 0-7z"/></svg>`
	case "menu":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 5h14v2H3V5zm0 4h14v2H3V9zm0 4h14v2H3v-2z"/></svg>`
	case "grid":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h6v6H3V3zm8 0h6v6h-6V3zM3 11h6v6H3v-6zm8 0h6v6h-6v-6z"/></svg>`
	case "list":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 4h2v2H3V4zm4 0h10v2H7V4zM3 9h2v2H3V9zm4 0h10v2H7V9zm-4 5h2v2H3v-2zm4 0h10v2H7v-2z"/></svg>`
	case "avatar":
		return `<svg class="rg-avatar-svg" width="16" height="16" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><rect width="20" height="20" rx="1" fill="#646970"/><circle cx="10" cy="7.5" r="3.2" fill="#f0f0f1"/><path d="M4.2 17.5c0-3 2.6-5.2 5.8-5.2s5.8 2.2 5.8 5.2" fill="#f0f0f1"/></svg>`
	case "eye":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 4.5C5.5 4.5 2 8.2 1 10c1 1.8 4.5 5.5 9 5.5s8-3.7 9-5.5c-1-1.8-4.5-5.5-9-5.5zm0 9a3.5 3.5 0 1 1 0-7 3.5 3.5 0 0 1 0 7zm0-5.3a1.8 1.8 0 1 0 0 3.6 1.8 1.8 0 0 0 0-3.6z"/></svg>`
	default:
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><circle cx="10" cy="10" r="6"/></svg>`
	}
}

func gbIconSVG(kind string) string {
	switch kind {
	case "plus":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M18 11.2h-5.2V6h-1.6v5.2H6v1.6h5.2V18h1.6v-5.2H18z"/></svg>`
	case "close":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M13.1 12 18 7.1 16.9 6 12 10.9 7.1 6 6 7.1 10.9 12 6 16.9 7.1 18l4.9-4.9 4.9 4.9 1.1-1.1z"/></svg>`
	case "pencil":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="m19 7-3-3-9.5 9.5L5 18l4.5-1.5L19 7zm-2.1 0L9 14.9 7.1 13 15 5.1 16.9 7z"/></svg>`
	case "undo":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M18.3 11.7c-.6-.6-1.4-.9-2.3-.9H6.7l2.9-3.3-1.1-1-4.5 5L8.5 16l1-1-2.7-2.7H16c.5 0 .9.2 1.3.5 1 1 1 3.4 1 4.5v.3h1.5v-.2c0-1.5 0-4.3-1.5-5.7z"/></svg>`
	case "redo":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M15.6 6.5l-1.1 1 2.9 3.3H8c-.9 0-1.7.3-2.3.9-1.4 1.5-1.4 4.2-1.4 5.6v.2h1.5v-.3c0-1.1 0-3.5 1-4.5.3-.3.7-.5 1.3-.5h9.2L14.5 15l1.1 1 4.5-4.6-4.5-4.9z"/></svg>`
	case "list-view":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 6h11v1.5H3V6zm3.5 5.5h11V13h-11v-1.5zM10 17h11v1.5H10V17z"/></svg>`
	case "laptop":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M20.5 16h-.7V8c0-1.1-.9-2-2-2H6.2c-1.1 0-2 .9-2 2v8h-.7c-.8 0-1.5.7-1.5 1.5h20c0-.8-.7-1.5-1.5-1.5zM5.7 8c0-.3.2-.5.5-.5h11.6c.3 0 .5.2.5.5v7.6H5.7V8z"/></svg>`
	case "external":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M19.5 4.5h-7V6h4.44l-5.97 5.97 1.06 1.06L18 7.06v4.44h1.5v-7zm-13 1a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-3H17v3a.5.5 0 0 1-.5.5h-10a.5.5 0 0 1-.5-.5v-10a.5.5 0 0 1 .5-.5h3V5.5h-3z"/></svg>`
	case "sidebar":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M18 5.5H6a.5.5 0 0 0-.5.5v12a.5.5 0 0 0 .5.5h12a.5.5 0 0 0 .5-.5V6a.5.5 0 0 0-.5-.5zm-4.5 13H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v10.5a2 2 0 0 1-2 2h-4.5zM15 7h3v10h-3V7z"/></svg>`
	case "more-vertical":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M13 19h-2v-2h2v2zm0-6h-2v-2h2v2zm0-6h-2V5h2v2z"/></svg>`
	case "drag":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M8 7h2V5H8v2zm0 6h2v-2H8v2zm0 6h2v-2H8v2zm6-14v2h2V5h-2zm0 8h2v-2h-2v2zm0 6h2v-2h-2v2z"/></svg>`
	case "chevron-up":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6.5 14.4 12 9l5.5 5.4-1 1.1L12 11l-4.5 4.5z"/></svg>`
	case "chevron-down":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M17.5 9.6 12 15 6.5 9.6l1-1.1L12 13l4.5-4.5z"/></svg>`
	case "paragraph":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10.5 6A4.5 4.5 0 0 0 10.5 15H12v4h1.5V7.5H15V19h1.5V7.5H18V6h-7.5z"/></svg>`
	case "heading":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6.2 5.2v13.6h2V13h7.6v5.8h2V5.2h-2V11H8.2V5.2h-2z"/></svg>`
	case "list":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 6h2v2H4V6zm4 0.3h12v1.5H8V6.3zM4 11h2v2H4v-2zm4 .3h12v1.5H8v-1.5zM4 16h2v2H4v-2zm4 .3h12v1.5H8v-1.5z"/></svg>`
	case "quote":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6.5 10h3L8 15h2.2l1.5-5V6.5H6.5V10zm7 0h3L15 15h2.2l1.5-5V6.5h-5.2V10z"/></svg>`
	case "code":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="m9.4 16.6-4.6-4.6 4.6-4.6L8 6l-6 6 6 6 1.4-1.4zm5.2 0 4.6-4.6-4.6-4.6L16 6l6 6-6 6-1.4-1.4z"/></svg>`
	case "image":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M19 5H5c-1.1 0-2 .9-2 2v10c0 1.1.9 2 2 2h14c1.1 0 2-.9 2-2V7c0-1.1-.9-2-2-2zm.5 12c0 .3-.2.5-.5.5H5c-.3 0-.5-.2-.5-.5v-2.4l3.8-3.4 2.7 2.4 3.8-3.8 4.7 4.4V17z"/></svg>`
	case "table":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 5h16a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1zm1.5 2v3.5h5.8V7H5.5zm7.2 0v3.5h5.8V7h-5.8zM5.5 12v5h5.8v-5H5.5zm7.2 0v5h5.8v-5h-5.8z"/></svg>`
	case "callout":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zm-.8 4.5h1.6v1.6h-1.6V7.5zm0 3.2h1.6v6h-1.6v-6z"/></svg>`
	case "button":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M5 8h14a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4a2 2 0 0 1 2-2zm0 1.5a.5.5 0 0 0-.5.5v4c0 .3.2.5.5.5h14c.3 0 .5-.2.5-.5v-4a.5.5 0 0 0-.5-.5H5z"/></svg>`
	case "divider":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 11.2h16v1.6H4z"/></svg>`
	case "html":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4.8 11.5h2v-2h1.4v5H6.8v-1.7h-2v1.7H3.4v-5h1.4v2zm5.5-2h4.2v1.3h-1.4v3.7h-1.4v-3.7h-1.4V9.5zm5 0h1.5l1.1 2.2 1.1-2.2h1.5v5h-1.3v-2.7l-.9 1.8h-.8l-.9-1.8v2.7h-1.3v-5z"/></svg>`
	default:
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><rect x="5" y="5" width="14" height="14" rx="2"/></svg>`
	}
}
