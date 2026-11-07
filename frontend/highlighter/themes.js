import { ThemeRegistry, validateThemeDefinition } from './core/ThemeRegistry.js';
import { sanitizeColor, sanitizeFontFamily } from './core/safe.js';

// resources/assets/js/highlighter/themes.js

// RawNode DocsCode themes + optional VS Code tokenColor helpers (zero deps)
//
// Theme shape:
//   {
//     name: string,
//     font?: string,
//     colors: { ... },
//     // Optional (VS Code theme imports)
//     tokenColors?: Array<{ scope?: string|string[], settings?: { foreground?: string, fontStyle?: string } }>,
//     scopedColors?: boolean,
//     // Optional precompiled rules (if you want full control)
//     scopeStyles?: Array<{ scopes: string[], css: string }>,
//     scopeColors?: Array<{ scopes: string[], css: string }>,
//   }

const DEFAULT_FONT = "'Fira Code', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";

// const clampStr = (s) => (typeof s === "string" ? s.trim() : "");

// Minimal fallback palette (dark)
const FALLBACK_COLORS = {
    bg: "#1e1e1e",
    header: "#252526",
    border: "#454545",
    text: "#d4d4d4",

    comment: "#6a9955",
    string: "#ce9178",
    keyword: "#569cd6",
    variable: "#9cdcfe",
    func: "#dcdcaa",
    class: "#4ec9b0",
    property: "#9cdcfe",
    constant: "#4fc1ff",
    boolean: "#569cd6",
    number: "#b5cea8",
    operator: "#d4d4d4",
    punctuation: "#d4d4d4",
    tag: "#569cd6",
    attr: "#9cdcfe",

    directive: "#c586c0",
    echo: "#dcdcaa",
    live: "#4ec9b0",

    lineNumber: "rgba(255,255,255,0.35)",
    lineHighlight: "rgba(255,255,255,0.05)",

    // Component chrome. Older themes inherit these safely.
    accent: "#69b957",
    accentText: "#08110b",
    accentSoft: "rgba(105,185,87,0.12)",
    muted: "#8b96a5",
    selection: "rgba(105,185,87,0.24)",
    focus: "rgba(105,185,87,0.42)",
    shadow: "rgba(0,0,0,0.30)",
    buttonBg: "rgba(255,255,255,0.025)",
    buttonHoverBg: "rgba(105,185,87,0.12)",
    scrollbarThumb: "rgba(105,185,87,0.30)",
    scrollbarTrack: "transparent",
    success: "#7fc466",
    danger: "#ff7b72",
};

// Canonical scopes we emit in engine.js via data-scope.
// These are also the scopes we try to derive from VS Code tokenColors.
const CURATED_SCOPE_GROUPS = {
    comment: ["comment", "comment.line", "comment.block"],
    string: ["string", "string.quoted", "string.template"],
    keyword: ["keyword", "keyword.control"],
    function: ["entity.name.function", "support.function"],
    type: ["entity.name.type", "entity.name.class", "support.type", "support.class"],
    variable: ["variable", "variable.other.readwrite"],
    attribute: ["entity.other.attribute-name"],
    tag: ["entity.name.tag", "meta.tag"],
};

function clampStr(s) {
    return String(s ?? "").trim();
}

function cssAttrEscape(s) {
    // For CSS attribute selectors inside a <style> tag.
    return String(s || "")
        .replace(/\\/g, "\\\\")
        .replace(/\"/g, '\\"');
}

function sanitizeScopeName(value) {
    const scope = String(value || "").trim();
    return /^[a-z0-9_.:-]+$/i.test(scope) ? scope : "";
}

function sanitizeScopeDeclarations(value) {
    const declarations = String(value || "").split(";").map((entry) => entry.trim()).filter(Boolean);
    const output = [];
    for (const declaration of declarations) {
        const index = declaration.indexOf(":");
        if (index === -1) continue;
        const property = declaration.slice(0, index).trim().toLowerCase();
        const raw = declaration.slice(index + 1).trim();
        if (property === "color") {
            const color = sanitizeColor(raw, "");
            if (color) output.push(`color:${color}`);
        } else if (property === "font-style" && /^(?:normal|italic|oblique)$/i.test(raw)) output.push(`font-style:${raw}`);
        else if (property === "font-weight" && /^(?:normal|bold|[1-9]00)$/i.test(raw)) output.push(`font-weight:${raw}`);
        else if (property === "text-decoration" && /^(?:none|underline|line-through|underline line-through|line-through underline)$/i.test(raw)) output.push(`text-decoration:${raw}`);
    }
    return output.length ? `${output.join(";")};` : "";
}

function normalizeTheme(input) {
    const t = input && typeof input === "object" ? input : {};
    const mergedColors = { ...FALLBACK_COLORS, ...(t.colors || {}) };
    const colors = Object.fromEntries(Object.entries(mergedColors).map(([key, value]) => [key, sanitizeColor(value, FALLBACK_COLORS[key] || "inherit")]));
    return {
        name: clampStr(t.name) || "Theme",
        font: sanitizeFontFamily(t.font, DEFAULT_FONT),
        scheme: clampStr(t.scheme).toLowerCase() === "light" ? "light" : "dark",
        colors,
        // Optional VS Code bits:
        tokenColors: Array.isArray(t.tokenColors) ? t.tokenColors : undefined,
        scopedColors: !!t.scopedColors,
        scopeStyles: Array.isArray(t.scopeStyles) ? t.scopeStyles : undefined,
        scopeColors: Array.isArray(t.scopeColors) ? t.scopeColors : undefined,
    };
}

// ----- Built-in themes (feel free to extend) -----

// RawNode's official documentation palette. The `rawnode-auto` theme uses
// inherited CSS custom properties so <docs-code> follows the Node Emerald
// documentation skin without coupling the highlighter to a particular layout.
const RAWNODE_AUTO_COLORS = {
    bg: "var(--rn-docs-code-bg, #0b111a)",
    header: "var(--rn-docs-code-header, #101823)",
    border: "var(--rn-docs-border-strong, rgba(112,135,156,0.28))",
    text: "var(--rn-docs-code-text, #d8dee7)",

    comment: "var(--rn-code-comment, #718578)",
    string: "var(--rn-code-string, #9edb8f)",
    keyword: "var(--rn-code-keyword, #69b957)",
    variable: "var(--rn-code-variable, #d1dae5)",
    func: "var(--rn-code-function, #9bcfff)",
    class: "var(--rn-code-type, #78d1bd)",
    property: "var(--rn-code-property, #b7dca4)",
    constant: "var(--rn-code-constant, #e7c875)",
    boolean: "var(--rn-code-boolean, #f2a766)",
    number: "var(--rn-code-number, #c6a8e8)",
    operator: "var(--rn-code-operator, #9fb0c3)",
    punctuation: "var(--rn-code-punctuation, #8292a4)",
    tag: "var(--rn-code-tag, #7ccf97)",
    attr: "var(--rn-code-attribute, #d7bd73)",

    directive: "var(--rn-code-directive, #7fc466)",
    echo: "var(--rn-code-echo, #9bcfff)",
    live: "var(--rn-code-live, #78d1bd)",

    lineNumber: "var(--rn-code-line-number, rgba(216,222,231,0.32))",
    lineHighlight: "var(--rn-code-line-highlight, rgba(105,185,87,0.12))",

    accent: "var(--bs-primary, #69b957)",
    accentText: "var(--rn-code-accent-text, #08110b)",
    accentSoft: "var(--rn-code-accent-soft, rgba(105,185,87,0.12))",
    muted: "var(--rn-docs-code-muted, #7f8c9f)",
    selection: "var(--rn-code-selection, rgba(105,185,87,0.24))",
    focus: "var(--rn-code-focus, rgba(105,185,87,0.42))",
    shadow: "var(--rn-code-shadow, rgba(0,0,0,0.36))",
    buttonBg: "var(--rn-code-button-bg, rgba(255,255,255,0.025))",
    buttonHoverBg: "var(--rn-code-button-hover-bg, rgba(105,185,87,0.13))",
    scrollbarThumb: "var(--rn-code-scrollbar-thumb, rgba(105,185,87,0.30))",
    scrollbarTrack: "var(--rn-code-scrollbar-track, transparent)",
    success: "var(--rn-code-success, #7fc466)",
    danger: "var(--rn-code-danger, #ff7b72)",
};

const RAWNODE_EMERALD_COLORS = {
    bg: "#0b111a",
    header: "#101823",
    border: "rgba(112,135,156,0.28)",
    text: "#d8dee7",

    comment: "#718578",
    string: "#9edb8f",
    keyword: "#69b957",
    variable: "#d1dae5",
    func: "#9bcfff",
    class: "#78d1bd",
    property: "#b7dca4",
    constant: "#e7c875",
    boolean: "#f2a766",
    number: "#c6a8e8",
    operator: "#9fb0c3",
    punctuation: "#8292a4",
    tag: "#7ccf97",
    attr: "#d7bd73",

    directive: "#7fc466",
    echo: "#9bcfff",
    live: "#78d1bd",

    lineNumber: "rgba(216,222,231,0.32)",
    lineHighlight: "rgba(105,185,87,0.12)",

    accent: "#69b957",
    accentText: "#08110b",
    accentSoft: "rgba(105,185,87,0.12)",
    muted: "#7f8c9f",
    selection: "rgba(105,185,87,0.24)",
    focus: "rgba(105,185,87,0.42)",
    shadow: "rgba(0,0,0,0.36)",
    buttonBg: "rgba(255,255,255,0.025)",
    buttonHoverBg: "rgba(105,185,87,0.13)",
    scrollbarThumb: "rgba(105,185,87,0.30)",
    scrollbarTrack: "transparent",
    success: "#7fc466",
    danger: "#ff7b72",
};

const RAWNODE_EMERALD_LIGHT_COLORS = {
    bg: "#f7faf8",
    header: "#edf3ef",
    border: "#c8d7cd",
    text: "#26352c",

    comment: "#61766a",
    string: "#2f7d42",
    keyword: "#266a37",
    variable: "#324b5d",
    func: "#185d8f",
    class: "#126b61",
    property: "#3f6d37",
    constant: "#8a651c",
    boolean: "#a94f1f",
    number: "#76569b",
    operator: "#536776",
    punctuation: "#64727d",
    tag: "#267843",
    attr: "#89661d",

    directive: "#347b42",
    echo: "#185d8f",
    live: "#126b61",

    lineNumber: "rgba(38,53,44,0.34)",
    lineHighlight: "rgba(57,125,63,0.10)",

    accent: "#397d3f",
    accentText: "#ffffff",
    accentSoft: "rgba(57,125,63,0.10)",
    muted: "#6b786f",
    selection: "rgba(57,125,63,0.18)",
    focus: "rgba(57,125,63,0.32)",
    shadow: "rgba(25,46,32,0.16)",
    buttonBg: "rgba(57,125,63,0.035)",
    buttonHoverBg: "rgba(57,125,63,0.11)",
    scrollbarThumb: "rgba(57,125,63,0.26)",
    scrollbarTrack: "transparent",
    success: "#397d3f",
    danger: "#b42318",
};

const RAW_THEMES = {
    "rawnode-auto": {
        name: "RawNode Emerald (Auto)",
        scheme: "dark",
        colors: RAWNODE_AUTO_COLORS,
    },

    "rawnode-emerald": {
        name: "RawNode Emerald",
        scheme: "dark",
        colors: RAWNODE_EMERALD_COLORS,
    },

    "rawnode-emerald-light": {
        name: "RawNode Emerald Light",
        scheme: "light",
        colors: RAWNODE_EMERALD_LIGHT_COLORS,
    },
	"vs-dark": {
		name: "VS Dark",
		colors: {
			bg: "#1e1e1e",
			header: "#252526",
			border: "#454545",
			text: "#d4d4d4",

			comment: "#6a9955",
			string: "#ce9178",
			keyword: "#569cd6",
			variable: "#9cdcfe",
			func: "#dcdcaa",
			class: "#4ec9b0",
			number: "#b5cea8",
			operator: "#d4d4d4",
			punctuation: "#d4d4d4",
			tag: "#569cd6",
			attr: "#9cdcfe",
			directive: "#c586c0",
			echo: "#dcdcaa",
			live: "#4ec9b0",
			lineNumber: "rgba(255,255,255,0.35)",
			lineHighlight: "rgba(255,255,255,0.05)",
		},
	},

	"vs-modern": {
		name: "VS Modern",
		colors: {
			bg: "#1e1e1e",
			header: "#252526",
			border: "#454545",
			text: "#d4d4d4",

			comment: "#6a9955",
			string: "#ce9178",
			keyword: "#569cd6",
			variable: "#9cdcfe",
			func: "#dcdcaa",
			class: "#4ec9b0",
			number: "#b5cea8",
			operator: "#d4d4d4",
			punctuation: "#d4d4d4",
			tag: "#569cd6",
			attr: "#9cdcfe",
			directive: "#c586c0",
			echo: "#dcdcaa",
			live: "#4ec9b0",
			lineNumber: "rgba(255,255,255,0.35)",
			lineHighlight: "rgba(255,255,255,0.05)",
		},
	},

	"atom-one": {
		name: "Atom One",
		colors: {
			bg: "#282c34",
			header: "#21252b",
			border: "#3a3f4b",
			text: "#abb2bf",
			comment: "#5c6370",
			string: "#98c379",
			keyword: "#c678dd",
			variable: "#e06c75",
			func: "#61afef",
			class: "#e5c07b",
			number: "#d19a66",
			operator: "#abb2bf",
			punctuation: "#abb2bf",
			tag: "#e06c75",
			attr: "#d19a66",
			directive: "#c678dd",
			echo: "#61afef",
			live: "#e5c07b",
		},
	},

	"night-owl": {
		name: "Night Owl",
		colors: {
			bg: "#011627",
			header: "#0b253a",
			border: "#1d3b53",
			text: "#d6deeb",
			comment: "#637777",
			string: "#ecc48d",
			keyword: "#c792ea",
			variable: "#addb67",
			func: "#82aaff",
			class: "#ffcb8b",
			number: "#f78c6c",
			operator: "#d6deeb",
			punctuation: "#d6deeb",
			tag: "#7fdbca",
			attr: "#80cbc4",
			directive: "#c792ea",
			echo: "#82aaff",
			live: "#ffcb8b",
		},
	},

	"material-pale": {
		name: "Material Pale",
		colors: {
			bg: "#263238",
			header: "#1f2a30",
			border: "#37474f",
			text: "#eeffff",
			comment: "#546e7a",
			string: "#c3e88d",
			keyword: "#c792ea",
			variable: "#f07178",
			func: "#82aaff",
			class: "#ffcb6b",
			number: "#f78c6c",
			operator: "#eeffff",
			punctuation: "#eeffff",
			tag: "#f07178",
			attr: "#ffcb6b",
			directive: "#c792ea",
			echo: "#82aaff",
			live: "#ffcb6b",
		},
	},

	nord: {
		name: "Nord",
		colors: {
			bg: "#2e3440",
			header: "#3b4252",
			border: "#4c566a",
			text: "#d8dee9",
			comment: "#616e88",
			string: "#a3be8c",
			keyword: "#81a1c1",
			variable: "#d8dee9",
			func: "#88c0d0",
			class: "#8fbcbb",
			number: "#b48ead",
			operator: "#d8dee9",
			punctuation: "#d8dee9",
			tag: "#81a1c1",
			attr: "#8fbcbb",
			directive: "#b48ead",
			echo: "#88c0d0",
			live: "#8fbcbb",
		},
	},

	"vs-light": {
		name: "VS Light",
		colors: {
			bg: "#ffffff",
			header: "#f3f3f3",
			border: "#e5e5e5",
			text: "#1f1f1f",

			comment: "#008000",
			string: "#a31515",
			keyword: "#0000ff",
			variable: "#001080",
			func: "#795e26",
			class: "#267f99",
			number: "#098658",
			operator: "#1f1f1f",
			punctuation: "#1f1f1f",
			tag: "#800000",
			attr: "#e50000",
			directive: "#af00db",
			echo: "#795e26",
			live: "#267f99",
			lineNumber: "rgba(0,0,0,0.35)",
			lineHighlight: "rgba(0,0,0,0.05)",
		},
	},

	dracula: {
		name: "Dracula",
		colors: {
			bg: "#282a36",
			header: "#21222c",
			border: "#44475a",
			text: "#f8f8f2",
			comment: "#6272a4",
			string: "#f1fa8c",
			keyword: "#ff79c6",
			variable: "#8be9fd",
			func: "#50fa7b",
			class: "#bd93f9",
			number: "#bd93f9",
			operator: "#f8f8f2",
			punctuation: "#f8f8f2",
			tag: "#ff79c6",
			attr: "#8be9fd",
			directive: "#ff79c6",
			echo: "#50fa7b",
			live: "#bd93f9",
			lineNumber: "rgba(248,248,242,0.35)",
			lineHighlight: "rgba(255,255,255,0.06)",
		},
	},

	// --- Extra Modern Themes ---

	"tokyo-night": {
		name: "Tokyo Night",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#1a1b26",
			header: "#16161e",
			border: "#2f3549",
			text: "#c0caf5",
			comment: "#565f89",
			string: "#9ece6a",
			keyword: "#7aa2f7",
			variable: "#c0caf5",
			func: "#7aa2f7",
			class: "#2ac3de",
			number: "#ff9e64",
			operator: "#c0caf5",
			punctuation: "#c0caf5",
			directive: "#bb9af7",
			echo: "#7aa2f7",
			live: "#2ac3de",
			tag: "#7aa2f7",
			attr: "#9ece6a",
			lineHighlight: "rgba(192,202,245,0.06)",
		},
	},

	"catppuccin-mocha": {
		name: "Catppuccin Mocha",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#1e1e2e",
			header: "#181825",
			border: "#313244",
			text: "#cdd6f4",
			comment: "#6c7086",
			string: "#a6e3a1",
			keyword: "#cba6f7",
			variable: "#f5c2e7",
			func: "#89b4fa",
			class: "#74c7ec",
			number: "#fab387",
			operator: "#94e2d5",
			punctuation: "#bac2de",
			directive: "#cba6f7",
			echo: "#89b4fa",
			live: "#74c7ec",
			tag: "#f38ba8",
			attr: "#a6e3a1",
			lineHighlight: "rgba(205,214,244,0.06)",
		},
	},

	"catppuccin-latte": {
		name: "Catppuccin Latte",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#eff1f5",
			header: "#e6e9ef",
			border: "#bcc0cc",
			text: "#4c4f69",
			comment: "#8c8fa1",
			string: "#40a02b",
			keyword: "#8839ef",
			variable: "#d20f39",
			func: "#1e66f5",
			class: "#179299",
			number: "#fe640b",
			operator: "#179299",
			punctuation: "#4c4f69",
			directive: "#8839ef",
			echo: "#1e66f5",
			live: "#179299",
			tag: "#d20f39",
			attr: "#40a02b",
			lineNumber: "rgba(0,0,0,0.35)",
			lineHighlight: "rgba(0,0,0,0.04)",
		},
	},

	"github-dark": {
		name: "GitHub Dark",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#0d1117",
			header: "#161b22",
			border: "#30363d",
			text: "#c9d1d9",
			comment: "#8b949e",
			string: "#a5d6ff",
			keyword: "#ff7b72",
			variable: "#c9d1d9",
			func: "#d2a8ff",
			class: "#7ee787",
			number: "#79c0ff",
			operator: "#ff7b72",
			punctuation: "#c9d1d9",
			directive: "#d2a8ff",
			echo: "#d2a8ff",
			live: "#7ee787",
			tag: "#7ee787",
			attr: "#ffa657",
			lineHighlight: "rgba(255,255,255,0.05)",
		},
	},

	"github-light": {
		name: "GitHub Light",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#ffffff",
			header: "#f6f8fa",
			border: "#d0d7de",
			text: "#24292f",
			comment: "#6e7781",
			string: "#0a3069",
			keyword: "#cf222e",
			variable: "#0550ae",
			func: "#8250df",
			class: "#116329",
			number: "#0550ae",
			operator: "#24292f",
			punctuation: "#24292f",
			directive: "#8250df",
			echo: "#8250df",
			live: "#116329",
			tag: "#116329",
			attr: "#953800",
			lineNumber: "rgba(0,0,0,0.35)",
			lineHighlight: "rgba(0,0,0,0.04)",
		},
	},

	"ayu-mirage": {
		name: "Ayu Mirage",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#1f2430",
			header: "#171b24",
			border: "#2a2f3a",
			text: "#cccac2",
			comment: "#707a8c",
			string: "#d5ff80",
			keyword: "#ffad66",
			variable: "#cccac2",
			func: "#ffd173",
			class: "#73d0ff",
			number: "#dfbfff",
			operator: "#ffad66",
			punctuation: "#cccac2",
			directive: "#ffad66",
			echo: "#ffd173",
			live: "#73d0ff",
			tag: "#ffad66",
			attr: "#d5ff80",
			lineHighlight: "rgba(204,202,194,0.06)",
		},
	},

	"gruvbox-dark": {
		name: "Gruvbox Dark",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#282828",
			header: "#1d2021",
			border: "#3c3836",
			text: "#ebdbb2",
			comment: "#928374",
			string: "#b8bb26",
			keyword: "#fb4934",
			variable: "#83a598",
			func: "#fabd2f",
			class: "#8ec07c",
			property: "#83a598",
			number: "#d3869b",
			operator: "#fe8019",
			punctuation: "#ebdbb2",
			tag: "#fb4934",
			attr: "#fabd2f",
			directive: "#d3869b",
			echo: "#83a598",
			live: "#8ec07c",
			lineHighlight: "rgba(235,219,178,0.06)",
		},
	},

	"gruvbox-light": {
		name: "Gruvbox Light",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#fbf1c7",
			header: "#f2e5bc",
			border: "#d5c4a1",
			text: "#3c3836",
			comment: "#928374",
			string: "#79740e",
			keyword: "#9d0006",
			variable: "#076678",
			func: "#b57614",
			class: "#427b58",
			property: "#076678",
			number: "#8f3f71",
			operator: "#af3a03",
			punctuation: "#3c3836",
			tag: "#9d0006",
			attr: "#b57614",
			directive: "#8f3f71",
			echo: "#076678",
			live: "#427b58",
			lineNumber: "rgba(0,0,0,0.35)",
			lineHighlight: "rgba(0,0,0,0.04)",
		},
	},

	"monokai-pro": {
		name: "Monokai Pro",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#2d2a2e",
			header: "#221f22",
			border: "#403e41",
			text: "#fcfcfa",
			comment: "#727072",
			string: "#ffd866",
			keyword: "#ff6188",
			variable: "#a9dc76",
			func: "#fc9867",
			class: "#78dce8",
			property: "#a9dc76",
			number: "#ab9df2",
			operator: "#ff6188",
			punctuation: "#fcfcfa",
			tag: "#ff6188",
			attr: "#a9dc76",
			directive: "#ab9df2",
			echo: "#fc9867",
			live: "#78dce8",
			lineHighlight: "rgba(252,252,250,0.06)",
		},
	},

	"synthwave-84": {
		name: "Synthwave '84",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#2b213a",
			header: "#241b2f",
			border: "#4b3b61",
			text: "#fdfdfd",
			comment: "#848bbd",
			string: "#f97e72",
			keyword: "#fede5d",
			variable: "#fdfdfd",
			func: "#ff8b39",
			class: "#36f9f6",
			property: "#fede5d",
			number: "#c792ea",
			operator: "#fede5d",
			punctuation: "#fdfdfd",
			tag: "#fe4450",
			attr: "#fede5d",
			directive: "#c792ea",
			echo: "#ff8b39",
			live: "#36f9f6",
			lineHighlight: "rgba(253,253,253,0.06)",
		},
	},
	// Continuing from your existing export const themes = { ... }

	"one-dark-pro": {
		name: "One Dark Pro",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#282c34",
			header: "#21252b",
			border: "#3e4451",
			text: "#abb2bf",
			comment: "#5c6370",
			string: "#98c379",
			keyword: "#c678dd",
			variable: "#e06c75",
			func: "#61afef",
			class: "#e5c07b",
			tag: "#e06c75",
			attr: "#d19a66",
			number: "#d19a66",
			operator: "#56b6c2",
			lineNumber: "rgba(171,178,191,0.4)",
			lineHighlight: "rgba(171,178,191,0.08)",
		},
	},

	"dracula-soft": {
		name: "Dracula Soft",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#282936",
			header: "#21222c",
			border: "#3a3c4e",
			text: "#e9e9f4",
			comment: "#626483",
			string: "#f2f2f7",
			keyword: "#ff79c6",
			variable: "#e9e9f4",
			func: "#50fa7b",
			class: "#8be9fd",
			tag: "#ff79c6",
			attr: "#50fa7b",
			number: "#bd93f9",
			operator: "#ff79c6",
			lineNumber: "rgba(233,233,244,0.35)",
			lineHighlight: "rgba(233,233,244,0.06)",
		},
	},

	"rose-pine": {
		name: "Rosé Pine",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#191724",
			header: "#1f1d2e",
			border: "#26233a",
			text: "#e0def4",
			comment: "#6e6a86",
			string: "#ebbcba",
			keyword: "#c4a7e7",
			variable: "#e0def4",
			func: "#9ccfd8",
			class: "#f6c177",
			tag: "#eb6f92",
			attr: "#f6c177",
			number: "#f6c177",
			operator: "#908caa",
			lineNumber: "rgba(224,222,244,0.35)",
			lineHighlight: "rgba(224,222,244,0.06)",
		},
	},

	"rose-pine-dawn": {
		name: "Rosé Pine Dawn (Light)",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#faf4ed",
			header: "#f2e9e1",
			border: "#cecacd",
			text: "#575279",
			comment: "#9893a5",
			string: "#b4637a",
			keyword: "#907aa9",
			variable: "#575279",
			func: "#56949f",
			class: "#d7827e",
			tag: "#b4637a",
			attr: "#d7827e",
			number: "#ea9d34",
			operator: "#907aa9",
			lineNumber: "rgba(87,82,121,0.35)",
			lineHighlight: "rgba(87,82,121,0.06)",
		},
	},

	"noctis-obscuro": {
		name: "Noctis Obscuro",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#0f0f17",
			header: "#0b0b12",
			border: "#1e1e2e",
			text: "#c5c8d1",
			comment: "#5f6a7a",
			string: "#a5d6a7",
			keyword: "#c792ea",
			variable: "#c5c8d1",
			func: "#82aaff",
			class: "#addb67",
			tag: "#c792ea",
			attr: "#addb67",
			number: "#ffcb6b",
			operator: "#c792ea",
			lineHighlight: "rgba(197,200,209,0.06)",
		},
	},

	"synthwave-84-v2": {
		name: "Synthwave '84 (Vibrant)",
		font: "'Dank Mono', 'Fira Code', monospace",
		colors: {
			bg: "#241b2f",
			header: "#1a1425",
			border: "#4b3b61",
			text: "#fdfdfd",
			comment: "#848bbd",
			string: "#f97e72",
			keyword: "#fede5d",
			variable: "#fdfdfd",
			func: "#ff8b39",
			class: "#36f9f6",
			tag: "#fe4450",
			attr: "#fede5d",
			number: "#c792ea",
			operator: "#fede5d",
			lineHighlight: "rgba(253,253,253,0.08)",
		},
	},

	palenight: {
		name: "Palenight",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#292d3e",
			header: "#1b1e2b",
			border: "#444267",
			text: "#a6accd",
			comment: "#676e95",
			string: "#c3e88d",
			keyword: "#c792ea",
			variable: "#f07178",
			func: "#82aaff",
			class: "#ffcb6b",
			tag: "#f07178",
			attr: "#ffcb6b",
			number: "#f78c6c",
			operator: "#89ddff",
			lineHighlight: "rgba(166,172,205,0.06)",
		},
	},

	"material-ocean": {
		name: "Material Ocean",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#0f1117",
			header: "#0b0d13",
			border: "#21252b",
			text: "#c0caf5",
			comment: "#5c6370",
			string: "#a3d4ff",
			keyword: "#c678dd",
			variable: "#c0caf5",
			func: "#61afef",
			class: "#e5c07b",
			tag: "#e06c75",
			attr: "#d19a66",
			number: "#d19a66",
			operator: "#56b6c2",
			lineHighlight: "rgba(192,202,245,0.06)",
		},
	},

	"monokai-dimmed": {
		name: "Monokai Dimmed",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#1e1e1e",
			header: "#1a1a1a",
			border: "#2d2d2d",
			text: "#d4d4d4",
			comment: "#75715e",
			string: "#e6db74",
			keyword: "#f92672",
			variable: "#fd971f",
			func: "#a6e22e",
			class: "#66d9ef",
			tag: "#f92672",
			attr: "#a6e22e",
			number: "#ae81ff",
			operator: "#f92672",
			lineHighlight: "rgba(212,212,212,0.06)",
		},
	},

	darcula: {
		name: "Darcula (JetBrains)",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#2b2b2b",
			header: "#242424",
			border: "#3c3f41",
			text: "#a9b7c6",
			comment: "#808080",
			string: "#6a8759",
			keyword: "#cc7832",
			variable: "#9876aa",
			func: "#ffc66d",
			class: "#6897bb",
			tag: "#e8bf6a",
			attr: "#bababa",
			number: "#6897bb",
			operator: "#a9b7c6",
			lineHighlight: "rgba(169,183,198,0.06)",
		},
	},

	"rawpress-carbon": {
		name: "RawPress Carbon",
		font: "'Fira Code', Consolas, monospace",
		colors: {
			bg: "#141414",
			header: "#101010",
			border: "#2a2a2a",
			text: "#e0e0e0",

			comment: "#6b6b6b",
			string: "#c5a5c5",
			keyword: "#8fbcd4",
			variable: "#d4d4d4",
			func: "#dcdcaa",
			class: "#4ec9b0",
			number: "#b5cea8",
			operator: "#d4d4d4",

			lineNumber: "rgba(255,255,255,0.25)",
			lineHighlight: "rgba(255,255,255,0.05)",
		},
	},

	"rawpress-ink": {
		name: "RawPress Ink",
		font: "'JetBrains Mono', 'Fira Code', monospace",
		colors: {
			bg: "#0f1220",
			header: "#0b0e1a",
			border: "#1e2235",
			text: "#e6e8f0",

			comment: "#7a7f9a",
			string: "#a6e3a1",
			keyword: "#89b4fa",
			variable: "#e6e8f0",
			func: "#f9e2af",
			class: "#94e2d5",
			number: "#fab387",
			operator: "#cdd6f4",

			lineNumber: "rgba(230,232,240,0.3)",
			lineHighlight: "rgba(230,232,240,0.06)",
		},
	},

	"rawpress-ivory": {
		name: "RawPress Ivory",
		font: "'Source Code Pro', monospace",
		colors: {
			bg: "#fafafa",
			header: "#f0f0f0",
			border: "#d8d8d8",
			text: "#2b2b2b",

			comment: "#8a8a8a",
			string: "#0a7d5d",
			keyword: "#5a3fd6",
			variable: "#2b2b2b",
			func: "#7a4f01",
			class: "#006c86",
			number: "#9a6700",
			operator: "#2b2b2b",

			lineNumber: "rgba(0,0,0,0.3)",
			lineHighlight: "rgba(0,0,0,0.04)",
		},
	},

	"rawpress-aurora": {
		name: "RawPress Aurora",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#0b1020",
			header: "#070b18",
			border: "#1d2340",
			text: "#dfe6f1",

			comment: "#6f7ca6",
			string: "#9fe3c0",
			keyword: "#7aa2f7",
			variable: "#dfe6f1",
			func: "#ffd580",
			class: "#8bd5ca",
			number: "#ff9e64",
			operator: "#c0caf5",

			lineNumber: "rgba(223,230,241,0.3)",
			lineHighlight: "rgba(223,230,241,0.06)",
		},
	},

	"rawpress-slate": {
		name: "RawPress Slate",
		font: "'IBM Plex Mono', monospace",
		colors: {
			bg: "#1c1f26",
			header: "#171a21",
			border: "#2a2f3a",
			text: "#d7dae0",

			comment: "#7f8596",
			string: "#98c379",
			keyword: "#61afef",
			variable: "#d7dae0",
			func: "#e5c07b",
			class: "#56b6c2",
			number: "#d19a66",
			operator: "#abb2bf",

			lineNumber: "rgba(215,218,224,0.3)",
			lineHighlight: "rgba(215,218,224,0.05)",
		},
	},

	"rawpress-zen": {
		name: "RawPress Zen",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#1a1c1e",
			header: "#151718",
			border: "#2a2c2e",
			text: "#cfd2d6",

			comment: "#7a7f85",
			string: "#b8d8ba",
			keyword: "#8ab4f8",
			variable: "#cfd2d6",
			func: "#e8c07d",
			class: "#7ec8c3",
			number: "#d8a657",
			operator: "#cfd2d6",

			lineNumber: "rgba(207,210,214,0.25)",
			lineHighlight: "rgba(207,210,214,0.05)",
		},
	},

	"rawpress-solar-flare": {
		name: "RawPress Solar Flare",
		font: "'Fira Code', monospace",
		colors: {
			bg: "#241a14",
			header: "#1d140f",
			border: "#3a2618",
			text: "#f3e7d9",

			comment: "#a78a6e",
			string: "#f2c94c",
			keyword: "#ff784f",
			variable: "#f3e7d9",
			func: "#ffb703",
			class: "#ffa94d",
			number: "#f8961e",
			operator: "#f3e7d9",

			lineNumber: "rgba(243,231,217,0.3)",
			lineHighlight: "rgba(243,231,217,0.06)",
		},
	},

	"rawpress-material-core": {
  name: "RawPress Material Core",
  font: "'Roboto Mono', 'Fira Code', monospace",
  colors: {
    bg: "#121212",
    header: "#0e0e0e",
    border: "#242424",
    text: "#e6e6e6",

    comment: "#7a7a7a",
    string: "#a5d6a7",
    keyword: "#82b1ff",
    variable: "#e6e6e6",
    func: "#ffd54f",
    class: "#4dd0e1",
    number: "#ffb74d",
    operator: "#e6e6e6",

    lineNumber: "rgba(255,255,255,0.25)",
    lineHighlight: "rgba(255,255,255,0.05)",
  },
},

"rawpress-material-deep": {
  name: "RawPress Material Deep",
  font: "'Roboto Mono', 'Fira Code', monospace",
  colors: {
    bg: "#0f111a",
    header: "#0b0d13",
    border: "#1f2230",
    text: "#dfe1e8",

    comment: "#6b7394",
    string: "#c3e88d",
    keyword: "#82aaff",
    variable: "#dfe1e8",
    func: "#ffcb6b",
    class: "#89ddff",
    number: "#f78c6c",
    operator: "#dfe1e8",

    lineNumber: "rgba(223,225,232,0.28)",
    lineHighlight: "rgba(223,225,232,0.06)",
  },
},
"rawpress-material-slate": {
  name: "RawPress Material Slate",
  font: "'IBM Plex Mono', monospace",
  colors: {
    bg: "#1a1d23",
    header: "#16181d",
    border: "#2a2e36",
    text: "#d0d4dc",

    comment: "#7c8396",
    string: "#9ccc65",
    keyword: "#64b5f6",
    variable: "#d0d4dc",
    func: "#ffd54f",
    class: "#4db6ac",
    number: "#ffb74d",
    operator: "#d0d4dc",

    lineNumber: "rgba(208,212,220,0.3)",
    lineHighlight: "rgba(208,212,220,0.05)",
  },
},
"rawpress-material-graphite": {
  name: "RawPress Material Graphite",
  font: "'Fira Code', monospace",
  colors: {
    bg: "#181a1f",
    header: "#14161a",
    border: "#2b2e35",
    text: "#c7cbd4",

    comment: "#8a8f9e",
    string: "#aed581",
    keyword: "#90caf9",
    variable: "#c7cbd4",
    func: "#ffe082",
    class: "#80cbc4",
    number: "#ffcc80",
    operator: "#c7cbd4",

    lineNumber: "rgba(199,203,212,0.28)",
    lineHighlight: "rgba(199,203,212,0.05)",
  },
},
"rawpress-material-light": {
  name: "RawPress Material Light",
  font: "'Roboto Mono', monospace",
  colors: {
    bg: "#fafafa",
    header: "#f1f3f4",
    border: "#dadce0",
    text: "#202124",

    comment: "#5f6368",
    string: "#188038",
    keyword: "#1a73e8",
    variable: "#202124",
    func: "#b06000",
    class: "#00695c",
    number: "#c5221f",
    operator: "#202124",

    lineNumber: "rgba(32,33,36,0.3)",
    lineHighlight: "rgba(32,33,36,0.04)",
  },
},


};



export const themes = Object.fromEntries(
    Object.entries(RAW_THEMES).map(([k, v]) => [k.toLowerCase(), normalizeTheme(v)])
);

const THEME_ALIASES = Object.freeze({
    auto: "rawnode-auto",
    rawnode: "rawnode-auto",
    emerald: "rawnode-auto",
    "node-emerald": "rawnode-auto",
    "rawnode-node-emerald": "rawnode-auto",
    "rawnode-dark": "rawnode-emerald",
    "emerald-dark": "rawnode-emerald",
    "rawnode-light": "rawnode-emerald-light",
    "emerald-light": "rawnode-emerald-light",
});

const PREFERRED_THEME_ORDER = Object.freeze([
    "rawnode-auto",
    "rawnode-emerald",
    "rawnode-emerald-light",
]);

// Stable UI order: official RawNode themes first, then the remaining themes.
export const themeKeys = Object.freeze([
    ...PREFERRED_THEME_ORDER.filter((key) => Object.prototype.hasOwnProperty.call(themes, key)),
    ...Object.keys(themes)
        .filter((key) => !PREFERRED_THEME_ORDER.includes(key))
        .sort(),
]);

export const themeRegistry = new ThemeRegistry({
    duplicatePolicy: "replace",
    security: "validate",
    limits: { maxThemeBytes: 2 * 1024 * 1024, maxScopeRules: 50_000 },
});
for (const key of themeKeys) themeRegistry.register(key, themes[key], { duplicate: "replace", security: "validate" });
for (const [alias, target] of Object.entries(THEME_ALIASES)) themeRegistry.alias(alias, target, { replace: true });

export function resolveThemeKey(key, fallback = "rawnode-auto") {
    return themeRegistry.resolveKey(key, fallback);
}

// Case-insensitive theme lookup helper with RawNode-friendly aliases.
export function getTheme(key, fallback = "rawnode-auto") {
    return themeRegistry.get(key, fallback) || themes[fallback];
}

/** Register an application theme without mutating the immutable built-in ordering contract. */
export function registerTheme(key, theme, options = {}) {
    const rawReport = validateThemeDefinition(theme, { strict: options.strict === true });
    if (!rawReport.ok) {
        const error = new TypeError(`Theme '${key}' failed validation.`);
        error.code = "HIGHLIGHTER_THEME_VALIDATION_ERROR";
        error.details = rawReport;
        throw error;
    }
    const normalized = normalizeTheme(theme);
    const registered = themeRegistry.register(key, normalized, { ...options, duplicate: options.duplicate || "reject" });
    themes[String(key).toLowerCase()] = registered;
    for (const alias of options.aliases || []) themeRegistry.alias(alias, key, { replace: options.replaceAliases === true });
    return registered;
}

export function unregisterTheme(key) {
    const canonical = themeRegistry.resolveKey(key, null);
    if (!canonical || PREFERRED_THEME_ORDER.includes(canonical) || Object.prototype.hasOwnProperty.call(RAW_THEMES, canonical)) return false;
    const removed = themeRegistry.unregister(canonical);
    if (removed) delete themes[canonical];
    return removed;
}
export function listThemeKeys() { return Object.freeze(themeRegistry.keys()); }
export function listThemes() { return Object.freeze(themeRegistry.list()); }
export function validateTheme(theme, options = {}) { return validateThemeDefinition(theme, options); }
export function freezeThemes() { themeRegistry.freeze(); return themeRegistry; }
export function themeSnapshot() { return themeRegistry.snapshot(); }

// ----- VS Code tokenColors -> scope rules (optional) -----

// We avoid mutating theme objects by keeping caches in WeakMaps.
const CACHE = new WeakMap();

function ensureCache(theme) {
    if (!CACHE.has(theme)) CACHE.set(theme, {});
    return CACHE.get(theme);
}

function parseScopes(scopeField) {
    // VS Code tokenColors.scope can be string or string[]
    const out = [];
    if (Array.isArray(scopeField)) {
        for (const s of scopeField) {
            const parts = String(s || "")
                .split(",")
                .map((x) => x.trim())
                .filter(Boolean);
            out.push(...parts);
        }
        return out;
    }

    const s = String(scopeField || "");
    return s
        .split(",")
        .map((x) => x.trim())
        .filter(Boolean);
}

function fontStyleToCss(fontStyleValue) {
    // VS Code tokenColors: "italic bold underline" or "" or "none"
    const raw = String(fontStyleValue ?? "");
    const words = new Set(raw.trim().split(/\s+/).filter(Boolean));

    // If fontStyle is present (even empty), it *resets* the style set.
    const italic = words.has("italic");
    const bold = words.has("bold");
    const underline = words.has("underline");
    const strike = words.has("strikethrough") || words.has("strike");

    // "none" explicitly turns everything off.
    const none = words.has("none");

    const css = [];
    css.push(`font-style: ${none ? "normal" : italic ? "italic" : "normal"};`);
    css.push(`font-weight: ${none ? "normal" : bold ? "700" : "normal"};`);

    if (none || (!underline && !strike)) css.push("text-decoration: none;");
    else {
        const dec = [];
        if (underline) dec.push("underline");
        if (strike) dec.push("line-through");
        css.push(`text-decoration: ${dec.join(" ")};`);
    }

    return css.join("");
}

function compileScopeStyleRulesFromTokenColors(theme) {
    const tokenColors = Array.isArray(theme?.tokenColors) ? theme.tokenColors : [];
    const out = [];

    for (const rule of tokenColors) {
        const settings = rule?.settings || {};
        // IMPORTANT: tokenColors often omit fontStyle; we only compile when it exists.
        if (!Object.prototype.hasOwnProperty.call(settings, "fontStyle")) continue;

        const scopes = parseScopes(rule?.scope);
        if (!scopes.length) continue;

        const css = fontStyleToCss(settings.fontStyle);
        if (!css) continue;

        out.push({ scopes, css });
    }

    return out;
}

function scopeMatchesGroup(scope, groupKey) {
    const s = String(scope || "");
    // Simple contains checks are sufficient for the curated set.
    if (groupKey === "comment") return s.includes("comment");
    if (groupKey === "string") return s.includes("string");
    if (groupKey === "keyword") return s.includes("keyword");
    if (groupKey === "function") return s.includes("function");
    if (groupKey === "type") return s.includes("type") || s.includes("class");
    if (groupKey === "variable") return s.includes("variable");
    if (groupKey === "attribute") return s.includes("attribute");
    if (groupKey === "tag") return s.includes("tag");
    return false;
}

function compileCuratedScopeColorRulesFromTokenColors(theme) {
    const tokenColors = Array.isArray(theme?.tokenColors) ? theme.tokenColors : [];

    // Determine the final foreground for each curated group.
    const final = {
        comment: undefined,
        string: undefined,
        keyword: undefined,
        function: undefined,
        type: undefined,
        variable: undefined,
        attribute: undefined,
        tag: undefined,
    };

    for (const rule of tokenColors) {
        const settings = rule?.settings || {};
        const fg = clampStr(settings.foreground);
        if (!fg) continue;

        const scopes = parseScopes(rule?.scope);
        if (!scopes.length) continue;

        for (const key of Object.keys(final)) {
            if (scopes.some((sc) => scopeMatchesGroup(sc, key))) {
                final[key] = fg;
            }
        }
    }

    const out = [];
    for (const [key, fg] of Object.entries(final)) {
        if (!fg) continue;
        const scopes = CURATED_SCOPE_GROUPS[key] || [];
        if (!scopes.length) continue;
        out.push({ scopes, css: `color:${fg};` });
    }
    return out;
}

function getScopeRules(theme, wantColors) {
    const cache = ensureCache(theme);

    if (!cache.scopeStyles) {
        cache.scopeStyles = Array.isArray(theme?.scopeStyles)
            ? theme.scopeStyles
            : compileScopeStyleRulesFromTokenColors(theme);
    }

    if (wantColors && !cache.scopeColors) {
        cache.scopeColors = Array.isArray(theme?.scopeColors)
            ? theme.scopeColors
            : compileCuratedScopeColorRulesFromTokenColors(theme);
    }

    return {
        styleRules: cache.scopeStyles || [],
        colorRules: wantColors ? cache.scopeColors || [] : [],
    };
}

export function applyScopeStylesCss(theme, opts = {}) {
    if (!theme) return "";

    // const wantColors = opts.scopedColorsEnabled === undefined ? !!theme.scopedColors : !!opts.scopedColorsEnabled;
	const hasEnabled = Object.prototype.hasOwnProperty.call(opts, "scopedColorsEnabled");
const hasAlias = Object.prototype.hasOwnProperty.call(opts, "scopedColors");

const wantColors = hasEnabled
  ? !!opts.scopedColorsEnabled
  : hasAlias
  ? !!opts.scopedColors
  : !!theme.scopedColors;


    const cache = ensureCache(theme);
    if (!wantColors && typeof cache.cssBase === "string") return cache.cssBase;
    if (wantColors && typeof cache.cssFull === "string") return cache.cssFull;

    const { styleRules, colorRules } = getScopeRules(theme, wantColors);
    if (!styleRules.length && !colorRules.length) {
        const empty = "";
        if (wantColors) cache.cssFull = empty;
        else cache.cssBase = empty;
        return empty;
    }

    let css = "\n/* Theme scope rules (data-scope) */\n";

    const emit = (rules) => {
        for (const r of rules) {
            const scopes = (Array.isArray(r?.scopes) ? r.scopes : []).map(sanitizeScopeName).filter(Boolean);
            const decl = sanitizeScopeDeclarations(r?.css || "");
            if (!scopes.length || !decl) continue;

            const selectors = scopes.map((sc) => `pre code span[data-scope~="${cssAttrEscape(sc)}"]`).join(", ");
            if (!selectors) continue;

            css += `${selectors} { ${decl} }\n`;
        }
    };

    if (styleRules.length) {
        css += "/* - font styles */\n";
        emit(styleRules);
    }

    if (colorRules.length) {
        css += "/* - scoped foregrounds (curated) */\n";
        emit(colorRules);
    }

    if (wantColors) cache.cssFull = css;
    else cache.cssBase = css;

    return css;
}

export function applyScopeStylesInline(rootEl, theme, opts = {}) {
    if (!rootEl || !theme) return;

    // const wantColors = opts.scopedColorsEnabled === undefined ? !!theme.scopedColors : !!opts.scopedColorsEnabled;

	const hasEnabled = Object.prototype.hasOwnProperty.call(opts, "scopedColorsEnabled");
const hasAlias = Object.prototype.hasOwnProperty.call(opts, "scopedColors");

const wantColors = hasEnabled
  ? !!opts.scopedColorsEnabled
  : hasAlias
  ? !!opts.scopedColors
  : !!theme.scopedColors;

    const { styleRules, colorRules } = getScopeRules(theme, wantColors);
    const rules = [...styleRules, ...colorRules];
    if (!rules.length) return;

    // Pre-normalize for cheap runtime.
    const compiled = rules
        .map((r) => {
            const scopes = (Array.isArray(r?.scopes) ? r.scopes : []).map(sanitizeScopeName).filter(Boolean);
            const css = sanitizeScopeDeclarations(r?.css || "");
            if (!scopes.length || !css) return null;
            return { scopes, css };
        })
        .filter(Boolean);

    if (!compiled.length) return;

    rootEl.querySelectorAll("span[data-scope]").forEach((el) => {
        const ds = String(el.getAttribute("data-scope") || "").trim();
        if (!ds) return;
        const words = new Set(ds.split(/\s+/).filter(Boolean));

        // Preserve rule order: later rules override earlier ones.
        let extra = "";
        for (const r of compiled) {
            let hit = false;
            for (const sc of r.scopes) {
                if (words.has(sc)) {
                    hit = true;
                    break;
                }
            }
            if (hit) extra += r.css;
        }

        if (extra) el.setAttribute("style", (el.getAttribute("style") || "") + extra);
    });
}

export { importVsCodeTheme, auditThemeContrast, contrastRatio, parseCssColor } from './core/ThemeTools.js';
