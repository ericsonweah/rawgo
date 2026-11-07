// resources/assets/js/highlighter/engine.js

import { LanguageRegistry } from './core/LanguageRegistry.js';
import { HighlighterRuntime, CODE_HIGHLIGHTER_VERSION, CODE_HIGHLIGHTER_TOKEN_SCHEMA } from './core/HighlighterRuntime.js';
import { HighlighterBuilder } from './core/HighlighterBuilder.js';
import { LineRangeSet } from './core/LineRangeSet.js';
import { registerEnterpriseLanguagePacks } from './languages/register-enterprise.js';

/**
 * RawPress Syntax Highlighter v3.0
 * ------------------------------------------------------------
 * Zero-dependency, VS Code-ish tokenization (lexical + heuristics)
 *  - rawpress  : HTML + @directives + {{ echos }} (RawView/RNV)
 *  - php       : keywords, vars, classes/types, members, strings, comments
 *  - js        : JavaScript / TypeScript-ish snippets
 *  - html      : HTML / XML snippets
 *  - css       : CSS / SCSS-ish snippets
 *  - json      : JSON / JSONC / JSON5-ish snippets
 *  - bash      : shell / terminal snippets
 *  - env       : .env / INI-style key-value snippets
 *  - yaml      : YAML / YML snippets
 *  - sql       : SQL command/query snippets
 *  - http      : HTTP request/response snippets
 *  - diff      : unified diff / patch snippets
 *  - text      : plain escaped text, no semantic tokenization
 *
 * Extensible: registerLanguage(name, tokenizerFn)
 *
 * NOTE: This is intentionally a "lexer + light semantic hints" (not a full parser).
 */

/** Escape HTML entities (XSS-safe) */
function escapeHtml(str) {
  return String(str)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#039;");
}

/** @typedef {{type: string, value: string}} Token */

function push(tokens, type, value) {
  if (!value) return;
  const last = tokens[tokens.length - 1];
  if (last && last.type === type) last.value += value;
  else tokens.push({ type, value });
}

function isWs(ch) {
  return ch === " " || ch === "\t" || ch === "\n" || ch === "\r" || ch === "\f";
}
function isDigit(ch) {
  return ch >= "0" && ch <= "9";
}
function isAlpha(ch) {
  return (ch >= "a" && ch <= "z") || (ch >= "A" && ch <= "Z");
}
function isIdentStart(ch) {
  return isAlpha(ch) || ch === "_";
}
function isIdentChar(ch) {
  return isIdentStart(ch) || isDigit(ch);
}
function isHex(ch) {
  return isDigit(ch) || (ch >= "a" && ch <= "f") || (ch >= "A" && ch <= "F");
}
function readWhile(code, i, pred) {
  let j = i;
  while (j < code.length && pred(code[j])) j++;
  return j;
}
function readLineComment(code, i, prefixLen) {
  let j = i + prefixLen;
  while (j < code.length && code[j] !== "\n") j++;
  return j;
}
function readBlockComment(code, i, open, close) {
  const start = i + open.length;
  const idx = code.indexOf(close, start);
  if (idx === -1) return code.length;
  return idx + close.length;
}
function readQuoted(code, i, quote) {
  let j = i + 1;
  let esc = false;
  while (j < code.length) {
    const ch = code[j];
    if (esc) {
      esc = false;
      j++;
      continue;
    }
    if (ch === "\\") {
      esc = true;
      j++;
      continue;
    }
    if (ch === quote) {
      j++;
      break;
    }
    j++;
  }
  return j;
}
function readNumber(code, i) {
  let j = i;

  // 0xFF
  if (code[j] === "0" && (code[j + 1] === "x" || code[j + 1] === "X")) {
    j += 2;
    j = readWhile(code, j, isHex);
    return j;
  }

  // 0b1010
  if (code[j] === "0" && (code[j + 1] === "b" || code[j + 1] === "B")) {
    j += 2;
    j = readWhile(code, j, (c) => c === "0" || c === "1");
    return j;
  }

  // 123 / 1.23 / .5 / 1e10
  if (code[j] === ".") j++;
  j = readWhile(code, j, isDigit);
  if (code[j] === "." && isDigit(code[j + 1])) {
    j++;
    j = readWhile(code, j, isDigit);
  }
  if (code[j] === "e" || code[j] === "E") {
    let k = j + 1;
    if (code[k] === "+" || code[k] === "-") k++;
    const k2 = readWhile(code, k, isDigit);
    if (k2 > k) j = k2;
  }
  return j;
}
function skipWs(code, i) {
  return readWhile(code, i, isWs);
}
function nextNonWsChar(code, i) {
  let j = i;
  while (j < code.length && isWs(code[j])) j++;
  return code[j] || "";
}

/**
 * Reads a (...) or {...} balanced segment starting at open char, skipping strings/comments.
 * Returns the end index (position AFTER the closing char), or code.length if unterminated.
 */
function readBalanced(code, i, openCh, closeCh, lang) {
  let j = i;
  let depth = 0;

  while (j < code.length) {
    const ch = code[j];

    // strings
    if (ch === "'" || ch === '"' || (lang === "js" && ch === "`")) {
      j = readQuoted(code, j, ch);
      continue;
    }

    // comments
    if ((lang === "php" || lang === "js") && ch === "/" && code[j + 1] === "/") {
      j = readLineComment(code, j, 2);
      continue;
    }
    if ((lang === "php" || lang === "js") && ch === "/" && code[j + 1] === "*") {
      j = readBlockComment(code, j, "/*", "*/");
      continue;
    }
    if (lang === "php" && ch === "#") {
      j = readLineComment(code, j, 1);
      continue;
    }

    // depth changes
    if (ch === openCh) {
      depth++;
      j++;
      continue;
    }
    if (ch === closeCh) {
      depth--;
      j++;
      if (depth === 0) return j;
      continue;
    }

    j++;
  }

  return code.length;
}

/**
 * Finds close delimiter (e.g. '}}') from `start`, skipping simple quotes.
 * Returns index of the close delimiter, or -1.
 */
function findCloseOutsideQuotes(code, start, closeDelim) {
  let j = start;
  let quote = null;
  let esc = false;

  while (j < code.length) {
    const ch = code[j];

    if (quote) {
      if (esc) {
        esc = false;
        j++;
        continue;
      }
      if (ch === "\\") {
        esc = true;
        j++;
        continue;
      }
      if (ch === quote) {
        quote = null;
        j++;
        continue;
      }
      j++;
      continue;
    }

    if (ch === "'" || ch === '"') {
      quote = ch;
      j++;
      continue;
    }

    if (code.startsWith(closeDelim, j)) return j;

    j++;
  }

  return -1;
}

function matchAny(code, i, list) {
  for (const op of list) {
    if (code.startsWith(op, i)) return op;
  }
  return null;
}

const TOKEN_CLASS = {
  comment: "rp-token-comment",
  string: "rp-token-string",
  keyword: "rp-token-keyword",
  directive: "rp-token-directive rp-token-keyword",
  live: "rp-token-live",
  echo: "rp-token-echo",
  variable: "rp-token-variable",
  function: "rp-token-function rp-token-func",
  type: "rp-token-type rp-token-classname",
  property: "rp-token-property",
  constant: "rp-token-constant",
  number: "rp-token-number",
  boolean: "rp-token-boolean",
  null: "rp-token-null",
  operator: "rp-token-operator",
  punctuation: "rp-token-punctuation",
  tag: "rp-token-tag",
  component: "rp-token-component rp-token-tag",
  attr: "rp-token-attr",
};

// TextMate-compatible semantic scopes. These make the optional VS Code
// tokenColor support in themes.js functional without changing the existing
// rp-token-* class contract.
const TOKEN_SCOPE = {
  comment: "comment",
  string: "string string.quoted",
  keyword: "keyword keyword.control",
  directive: "keyword keyword.control keyword.control.directive",
  live: "support.function support.function.live",
  echo: "support.function support.function.echo",
  variable: "variable variable.other.readwrite",
  function: "entity.name.function support.function",
  type: "entity.name.type entity.name.class support.type",
  property: "variable.other.property support.variable.property",
  constant: "constant constant.language",
  number: "constant constant.numeric",
  boolean: "constant constant.language constant.language.boolean",
  null: "constant constant.language constant.language.null",
  operator: "keyword.operator",
  punctuation: "punctuation",
  tag: "entity.name.tag meta.tag",
  component: "entity.name.tag meta.tag support.class.component",
  attr: "entity.other.attribute-name",
};

function renderTokenPart(type, value) {
  if (!value) return "";
  if (type === "text") return escapeHtml(value);

  const cls = TOKEN_CLASS[type] || "";
  if (!cls) return escapeHtml(value);

  const scope = TOKEN_SCOPE[type] || type;
  return `<span class="${cls}" data-token="${type}" data-scope="${scope}">${escapeHtml(value)}</span>`;
}

function renderFlat(tokens) {
  let out = "";
  for (const t of tokens) out += renderTokenPart(t.type, t.value);
  return out;
}

function renderWrappedLines(tokens, opts) {
  const startLine = Number.isFinite(opts?.startLine) ? opts.startLine : 1;
  const hl = opts?.highlightLines && typeof opts.highlightLines.has === "function" ? opts.highlightLines : null;

  let lineNo = startLine;
  let lineBuf = "";
  const lines = [];

  const flush = () => {
    const classes = ["rp-line"];
    if (hl && hl.has(lineNo)) classes.push("rp-line--hl");
    lines.push(`<span class="${classes.join(" ")}" data-line="${lineNo}">${lineBuf}</span>`);
    lineBuf = "";
    lineNo++;
  };

  if (!tokens.length) {
    flush();
    return lines.join("\n");
  }

  for (const t of tokens) {
    const parts = String(t.value).split("\n");
    for (let p = 0; p < parts.length; p++) {
      lineBuf += renderTokenPart(t.type, parts[p]);
      if (p < parts.length - 1) flush();
    }
  }

  // Always flush final line (even if empty)
  flush();

  return lines.join("\n");
}

// ---------------------------------------------------------------------------
// Language tokenizers
// ---------------------------------------------------------------------------

const LANG_REGISTRY = new Map();
let DEFAULT_RUNTIME = null;
const LANG_ALIASES = {
  javascript: "js",
  jsx: "js",
  mjs: "js",
  cjs: "js",
  node: "js",
  ts: "js",
  typescript: "js",
  tsx: "js",

  blade: "rawpress",
  rnv: "rawpress",
  rawview: "rawpress",
  rawnode: "rawpress",
  rp: "rawpress",

  markup: "html",
  xml: "html",
  xhtml: "html",
  svg: "html",

  scss: "css",
  sass: "css",
  less: "css",

  jsonc: "json",
  json5: "json",
  bson: "json",
  mongodb: "json",
  mongo: "json",

  sh: "bash",
  shell: "bash",
  terminal: "bash",
  console: "bash",
  zsh: "bash",

  dotenv: "env",
  ini: "env",
  conf: "env",
  config: "env",
  properties: "env",

  yml: "yaml",

  httpie: "http",
  request: "http",
  response: "http",

  patch: "diff",

  md: "text",
  markdown: "text",

  txt: "text",
  plain: "text",
  plaintext: "text",
  mdtext: "text",
  output: "text",
  log: "text",
  none: "text",
};

export function registerLanguage(lang, tokenizer, options = {}) {
  if (!lang || typeof tokenizer !== "function") return undefined;
  const name = String(lang).toLowerCase().trim();
  if (!name) return undefined;
  if (DEFAULT_RUNTIME) {
    try {
      return DEFAULT_RUNTIME.registerLanguage(name, tokenizer, {
        duplicate: options.duplicate || "replace",
        version: options.version || "application",
        aliases: options.aliases,
        extensions: options.extensions,
        mimeTypes: options.mimeTypes,
        workerSafe: options.workerSafe === true,
        owner: options.owner || "application",
      });
    } catch (error) {
      if (options.throw === true) throw error;
      return undefined;
    }
  }
  LANG_REGISTRY.set(name, tokenizer);
  return tokenizer;
}

function resolveLang(lang) {
  const k = String(lang || "rawpress").toLowerCase().trim();
  return LANG_ALIASES[k] || k;
}


// -------------------- TEXT / PLAIN --------------------

function tokenizeText(code) {
  const source = String(code ?? '');
  return source ? [{ type: "text", value: source }] : [];
}

// -------------------- JSON --------------------

const JSON_PUNCT = new Set(["{", "}", "[", "]", ",", ":"]);

function tokenizeJson(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  while (i < code.length) {
    const ch = code[i];

    // whitespace
    if (isWs(ch)) {
      const j = skipWs(code, i);
      push(tokens, "text", code.slice(i, j));
      i = j;
      continue;
    }

    // JSONC-friendly comments. Plain JSON does not allow these, but highlighting them
    // safely is better than freezing or falling back to RawPress parsing.
    if (ch === "/" && code[i + 1] === "/") {
      const j = readLineComment(code, i, 2);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }
    if (ch === "/" && code[i + 1] === "*") {
      const j = readBlockComment(code, i, "/*", "*/");
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    // strings; when followed by ':' they are object keys/properties
    if (ch === '"') {
      const j = readQuoted(code, i, ch);
      const after = nextNonWsChar(code, j);
      push(tokens, after === ":" ? "property" : "string", code.slice(i, j));
      i = j;
      continue;
    }

    // tolerate single-quoted strings for JSON5-ish snippets
    if (ch === "'") {
      const j = readQuoted(code, i, ch);
      const after = nextNonWsChar(code, j);
      push(tokens, after === ":" ? "property" : "string", code.slice(i, j));
      i = j;
      continue;
    }

    // numbers, including negative numbers
    if (isDigit(ch) || ch === "-" || (ch === "." && isDigit(code[i + 1]))) {
      let j = i;
      if (code[j] === "-") j++;
      const nEnd = readNumber(code, j);
      if (nEnd > j) {
        push(tokens, "number", code.slice(i, nEnd));
        i = nEnd;
        continue;
      }
    }

    // literals
    if (isIdentStart(ch)) {
      const j = readWhile(code, i, isIdentChar);
      const word = code.slice(i, j);
      const lower = word.toLowerCase();

      if (lower === "true" || lower === "false") {
        push(tokens, "boolean", word);
        i = j;
        continue;
      }

      if (lower === "null") {
        push(tokens, "null", word);
        i = j;
        continue;
      }

      // JSON5-ish unquoted keys
      if (nextNonWsChar(code, j) === ":") {
        push(tokens, "property", word);
        i = j;
        continue;
      }

      push(tokens, "text", word);
      i = j;
      continue;
    }

    if (JSON_PUNCT.has(ch)) {
      push(tokens, "punctuation", ch);
      i++;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- CSS --------------------

const CSS_AT_RULES = new Set([
  "charset", "import", "media", "supports", "container", "layer", "scope", "keyframes",
  "font-face", "page", "property", "namespace", "starting-style"
]);

const CSS_VALUE_KEYWORDS = new Set([
  "auto", "none", "block", "inline", "inline-block", "flex", "grid", "contents", "hidden",
  "visible", "relative", "absolute", "fixed", "sticky", "static", "inherit", "initial",
  "unset", "revert", "solid", "dashed", "dotted", "transparent", "currentcolor",
  "center", "left", "right", "top", "bottom", "middle", "cover", "contain", "repeat",
  "no-repeat", "important"
]);

const CSS_NAMED_COLORS = new Set([
  "black", "white", "red", "green", "blue", "orange", "yellow", "purple", "pink",
  "gray", "grey", "slate", "cyan", "teal", "indigo", "violet", "lime", "transparent"
]);

const CSS_PUNCT = new Set(["{", "}", "(", ")", "[", "]", ",", ";"]);

function readCssIdent(code, i) {
  return readWhile(code, i, (c) => isAlpha(c) || isDigit(c) || c === "_" || c === "-" || c === ".");
}

function nextNonWsIndex(code, i) {
  let j = i;
  while (j < code.length && isWs(code[j])) j++;
  return j;
}

function tokenizeCss(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  while (i < code.length) {
    const ch = code[i];

    if (isWs(ch)) {
      const j = skipWs(code, i);
      push(tokens, "text", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "/" && code[i + 1] === "*") {
      const j = readBlockComment(code, i, "/*", "*/");
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "/" && code[i + 1] === "/") {
      const j = readLineComment(code, i, 2);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === '"' || ch === "'") {
      const j = readQuoted(code, i, ch);
      push(tokens, "string", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "@") {
      let j = readCssIdent(code, i + 1);
      const word = code.slice(i + 1, j).toLowerCase();
      push(tokens, CSS_AT_RULES.has(word) ? "directive" : "keyword", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "#" && (isHex(code[i + 1]) || isIdentStart(code[i + 1] || ""))) {
      let j = i + 1;
      j = readWhile(code, j, (c) => isHex(c) || isIdentChar(c) || c === "-" || c === "_");
      const raw = code.slice(i, j);
      push(tokens, /^#[0-9a-fA-F]{3,8}$/.test(raw) ? "number" : "constant", raw);
      i = j;
      continue;
    }

    if (ch === "." && (isIdentStart(code[i + 1] || "") || code[i + 1] === "-")) {
      const j = readCssIdent(code, i + 1);
      push(tokens, "constant", code.slice(i, j));
      i = j;
      continue;
    }

    if (isDigit(ch) || (ch === "." && isDigit(code[i + 1])) || (ch === "-" && isDigit(code[i + 1]))) {
      let j = i;
      if (code[j] === "-") j++;
      const nEnd = readNumber(code, j);
      if (nEnd > j) {
        let k = readWhile(code, nEnd, (c) => isAlpha(c) || c === "%");
        push(tokens, "number", code.slice(i, k));
        i = k;
        continue;
      }
    }

    if (ch === ":" || ch === "=" || ch === ">" || ch === "+" || ch === "~" || ch === "*" || ch === "|") {
      if (ch === ":" && (isIdentStart(code[i + 1] || "") || code[i + 1] === "-")) {
        const j = readCssIdent(code, i + 1);
        push(tokens, "function", code.slice(i, j));
        i = j;
        continue;
      }
      push(tokens, "operator", ch);
      i++;
      continue;
    }

    if (CSS_PUNCT.has(ch)) {
      push(tokens, "punctuation", ch);
      i++;
      continue;
    }

    if (isIdentStart(ch) || ch === "-") {
      const j = readCssIdent(code, i);
      const word = code.slice(i, j);
      const lower = word.toLowerCase();
      const next = code[nextNonWsIndex(code, j)] || "";

      if (word.startsWith("--") || next === ":") {
        push(tokens, "property", word);
      } else if (next === "(") {
        push(tokens, "function", word);
      } else if (CSS_VALUE_KEYWORDS.has(lower)) {
        push(tokens, "keyword", word);
      } else if (CSS_NAMED_COLORS.has(lower)) {
        push(tokens, "constant", word);
      } else {
        push(tokens, "tag", word);
      }

      i = j;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- SHELL / BASH --------------------

const BASH_KEYWORDS = new Set([
  "if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done", "case",
  "esac", "function", "select", "in", "time", "coproc", "export", "local", "readonly",
  "unset", "alias", "source", "return", "exit", "trap", "set", "shift"
]);

const BASH_COMMANDS = new Set([
  "node", "npm", "npx", "rawnode", "curl", "git", "docker", "docker-compose", "mongod",
  "mongo", "mongosh", "redis-cli", "cd", "ls", "mkdir", "rm", "cp", "mv", "cat", "echo",
  "touch", "chmod", "chown", "grep", "sed", "awk", "tar", "zip", "unzip", "ssh", "scp",
  "pm2", "systemctl", "openssl"
]);

function tokenizeBash(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;
  let commandPosition = true;

  while (i < code.length) {
    const ch = code[i];

    if (isWs(ch)) {
      const j = skipWs(code, i);
      const chunk = code.slice(i, j);
      if (chunk.includes("\n")) commandPosition = true;
      push(tokens, "text", chunk);
      i = j;
      continue;
    }

    if (ch === "#") {
      const j = readLineComment(code, i, 1);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "$" || ch === "%") {
      if ((i === 0 || code[i - 1] === "\n") && isWs(code[i + 1] || "")) {
        push(tokens, "punctuation", ch);
        i++;
        continue;
      }

      if (ch === "$" && code[i + 1] === "{") {
        const end = code.indexOf("}", i + 2);
        const j = end === -1 ? code.length : end + 1;
        push(tokens, "variable", code.slice(i, j));
        i = j;
        continue;
      }

      if (ch === "$") {
        const j = readWhile(code, i + 1, (c) => isIdentChar(c) || c === "?" || c === "!" || c === "#");
        push(tokens, "variable", code.slice(i, Math.max(i + 1, j)));
        i = Math.max(i + 1, j);
        continue;
      }
    }

    if (ch === '"' || ch === "'" || ch === "`") {
      const j = readQuoted(code, i, ch);
      push(tokens, "string", code.slice(i, j));
      i = j;
      commandPosition = false;
      continue;
    }

    if (code.startsWith("--", i)) {
      const j = readWhile(code, i, (c) => !isWs(c) && c !== ";" && c !== "|");
      push(tokens, "property", code.slice(i, j));
      i = j;
      commandPosition = false;
      continue;
    }

    if (ch === "-" && isAlpha(code[i + 1] || "")) {
      const j = readWhile(code, i, (c) => !isWs(c) && c !== ";" && c !== "|");
      push(tokens, "property", code.slice(i, j));
      i = j;
      commandPosition = false;
      continue;
    }

    if (isDigit(ch)) {
      const j = readNumber(code, i);
      push(tokens, "number", code.slice(i, j));
      i = j;
      commandPosition = false;
      continue;
    }

    if (isIdentStart(ch) || ch === "." || ch === "/" || ch === "~") {
      const j = readWhile(code, i, (c) => !isWs(c) && ![";", "|", "&", "<", ">", "(", ")"].includes(c));
      const word = code.slice(i, j);
      const lower = word.toLowerCase();

      if (BASH_KEYWORDS.has(lower)) push(tokens, "keyword", word);
      else if (commandPosition || BASH_COMMANDS.has(lower)) push(tokens, "function", word);
      else push(tokens, "text", word);

      i = j;
      commandPosition = false;
      continue;
    }

    if (";|&<>()=".includes(ch)) {
      push(tokens, "operator", ch);
      commandPosition = ch === ";" || ch === "|" || ch === "&";
      i++;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- ENV / INI --------------------

function tokenizeEnv(code) {
  /** @type {Token[]} */
  const tokens = [];
  const lines = String(code ?? "").split(/(\n)/);

  for (const line of lines) {
    if (line === "\n") {
      push(tokens, "text", line);
      continue;
    }

    const raw = line.replace(/\r$/, "");
    const eol = line.endsWith("\r") ? "\r" : "";
    const trimmed = raw.trim();

    if (!trimmed) {
      push(tokens, "text", line);
      continue;
    }

    if (trimmed.startsWith("#") || trimmed.startsWith(";")) {
      push(tokens, "comment", raw);
      push(tokens, "text", eol);
      continue;
    }

    if (/^\[[^\]]+\]\s*$/.test(trimmed)) {
      const leading = raw.slice(0, raw.indexOf("["));
      const section = raw.slice(raw.indexOf("["));
      push(tokens, "text", leading);
      push(tokens, "type", section);
      push(tokens, "text", eol);
      continue;
    }

    const m = raw.match(/^(\s*)(?:export\s+)?([A-Za-z_][A-Za-z0-9_.-]*)(\s*[=:]\s*)(.*)$/);
    if (m) {
      push(tokens, "text", m[1]);

      if (raw.trimStart().startsWith("export ")) {
        push(tokens, "keyword", "export");
        push(tokens, "text", " ");
      }

      push(tokens, "property", m[2]);
      push(tokens, "operator", m[3]);

      const value = m[4] || "";
      const commentIdx = value.search(/\s+#/);

      if (commentIdx >= 0) {
        push(tokens, "string", value.slice(0, commentIdx));
        push(tokens, "comment", value.slice(commentIdx));
      } else {
        push(tokens, "string", value);
      }

      push(tokens, "text", eol);
      continue;
    }

    push(tokens, "text", line);
  }

  return tokens;
}

// -------------------- YAML --------------------

function tokenizeYaml(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  while (i < code.length) {
    const ch = code[i];

    if (isWs(ch)) {
      const j = skipWs(code, i);
      push(tokens, "text", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "#") {
      const j = readLineComment(code, i, 1);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === '"' || ch === "'") {
      const j = readQuoted(code, i, ch);
      push(tokens, "string", code.slice(i, j));
      i = j;
      continue;
    }

    if (isDigit(ch) || (ch === "-" && isDigit(code[i + 1]))) {
      let j = i;
      if (code[j] === "-") j++;
      const nEnd = readNumber(code, j);
      if (nEnd > j) {
        push(tokens, "number", code.slice(i, nEnd));
        i = nEnd;
        continue;
      }
    }

    if (isIdentStart(ch)) {
      const j = readWhile(code, i, (c) => isIdentChar(c) || c === "-" || c === ".");
      const word = code.slice(i, j);
      const lower = word.toLowerCase();
      const next = code[nextNonWsIndex(code, j)] || "";

      if (next === ":") push(tokens, "property", word);
      else if (lower === "true" || lower === "false" || lower === "yes" || lower === "no" || lower === "on" || lower === "off") push(tokens, "boolean", word);
      else if (lower === "null" || lower === "~") push(tokens, "null", word);
      else push(tokens, "text", word);

      i = j;
      continue;
    }

    if (":-[]{}|>,&*!?".includes(ch)) {
      push(tokens, ch === ":" ? "operator" : "punctuation", ch);
      i++;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- SQL --------------------

const SQL_KEYWORDS = new Set([
  "select", "from", "where", "insert", "into", "values", "update", "set", "delete", "create",
  "alter", "drop", "table", "index", "view", "database", "schema", "primary", "key", "foreign",
  "references", "join", "inner", "left", "right", "full", "outer", "on", "as", "and", "or", "not",
  "null", "is", "in", "like", "between", "exists", "group", "by", "order", "having", "limit",
  "offset", "union", "all", "distinct", "case", "when", "then", "else", "end", "transaction",
  "commit", "rollback", "begin"
]);

const SQL_TYPES = new Set([
  "int", "integer", "bigint", "smallint", "varchar", "char", "text", "boolean", "date", "datetime",
  "timestamp", "json", "jsonb", "uuid", "decimal", "numeric", "float", "double", "blob"
]);

function tokenizeSql(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  while (i < code.length) {
    const ch = code[i];

    if (isWs(ch)) {
      const j = skipWs(code, i);
      push(tokens, "text", code.slice(i, j));
      i = j;
      continue;
    }

    if (code.startsWith("--", i)) {
      const j = readLineComment(code, i, 2);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === "/" && code[i + 1] === "*") {
      const j = readBlockComment(code, i, "/*", "*/");
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    if (ch === '"' || ch === "'" || ch === "`") {
      const j = readQuoted(code, i, ch);
      push(tokens, ch === "'" ? "string" : "property", code.slice(i, j));
      i = j;
      continue;
    }

    if (isDigit(ch)) {
      const j = readNumber(code, i);
      push(tokens, "number", code.slice(i, j));
      i = j;
      continue;
    }

    if (isIdentStart(ch)) {
      const j = readWhile(code, i, (c) => isIdentChar(c) || c === "$" || c === "_");
      const word = code.slice(i, j);
      const lower = word.toLowerCase();

      if (SQL_KEYWORDS.has(lower)) push(tokens, lower === "null" ? "null" : "keyword", word);
      else if (SQL_TYPES.has(lower)) push(tokens, "type", word);
      else if (nextNonWsChar(code, j) === "(") push(tokens, "function", word);
      else push(tokens, "text", word);

      i = j;
      continue;
    }

    if ("(),.;*+-/%=<>!".includes(ch)) {
      push(tokens, "operator", ch);
      i++;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- HTTP --------------------

const HTTP_METHODS = new Set(["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "TRACE", "CONNECT"]);

function tokenizeHttp(code) {
  /** @type {Token[]} */
  const tokens = [];
  const lines = String(code ?? "").split(/(\n)/);
  let atLineStart = true;

  for (const part of lines) {
    if (part === "\n") {
      push(tokens, "text", part);
      atLineStart = true;
      continue;
    }

    const line = part.replace(/\r$/, "");
    const eol = part.endsWith("\r") ? "\r" : "";

    const request = line.match(/^([A-Z]+)(\s+)(\S+)(\s+HTTP\/\d(?:\.\d)?)?$/);
    if (request && HTTP_METHODS.has(request[1])) {
      push(tokens, "keyword", request[1]);
      push(tokens, "text", request[2]);
      push(tokens, "string", request[3]);
      if (request[4]) push(tokens, "text", request[4]);
      push(tokens, "text", eol);
      atLineStart = false;
      continue;
    }

    const response = line.match(/^(HTTP\/\d(?:\.\d)?)(\s+)(\d{3})(.*)$/);
    if (response) {
      push(tokens, "keyword", response[1]);
      push(tokens, "text", response[2]);
      push(tokens, "number", response[3]);
      push(tokens, "text", response[4] || "");
      push(tokens, "text", eol);
      atLineStart = false;
      continue;
    }

    const header = line.match(/^([A-Za-z0-9-]+)(:\s*)(.*)$/);
    if (header) {
      push(tokens, "property", header[1]);
      push(tokens, "operator", header[2]);
      push(tokens, "string", header[3] || "");
      push(tokens, "text", eol);
      atLineStart = false;
      continue;
    }

    if (atLineStart && line.trim().startsWith("{")) {
      for (const t of tokenizeJson(line)) push(tokens, t.type, t.value);
      push(tokens, "text", eol);
      continue;
    }

    push(tokens, "text", part);
    atLineStart = false;
  }

  return tokens;
}

// -------------------- DIFF / PATCH --------------------

function tokenizeDiff(code) {
  /** @type {Token[]} */
  const tokens = [];
  const lines = String(code ?? "").split(/(\n)/);

  for (const part of lines) {
    if (part === "\n") {
      push(tokens, "text", part);
      continue;
    }

    if (part.startsWith("+++") || part.startsWith("---") || part.startsWith("diff ") || part.startsWith("index ")) {
      push(tokens, "keyword", part);
    } else if (part.startsWith("@@")) {
      push(tokens, "directive", part);
    } else if (part.startsWith("+")) {
      push(tokens, "string", part);
    } else if (part.startsWith("-")) {
      push(tokens, "comment", part);
    } else {
      push(tokens, "text", part);
    }
  }

  return tokens;
}

// -------------------- PHP --------------------

const PHP_KEYWORDS = new Set(
  [
    "use",
    "namespace",
    "class",
    "interface",
    "trait",
    "extends",
    "implements",
    "public",
    "private",
    "protected",
    "function",
    "fn",
    "return",
    "new",
    "static",
    "const",
    "readonly",
    "var",
    "if",
    "else",
    "elseif",
    "endif",
    "for",
    "foreach",
    "while",
    "do",
    "switch",
    "case",
    "default",
    "break",
    "continue",
    "try",
    "catch",
    "finally",
    "throw",
    "match",
    "as",
    "instanceof",
    "insteadof",
    "yield",
    "global",
    "isset",
    "empty",
    "unset",
    "declare",
    "echo",
    "print",
  ].map((s) => s.toLowerCase())
);

const PHP_BUILTINS = new Set(
  [
    "print_r",
    "var_dump",
    "json_encode",
    "json_decode",
    "count",
    "strlen",
    "substr",
    "trim",
    "explode",
    "implode",
    "in_array",
    "array_map",
    "array_filter",
    "array_merge",
    "view",
    "route",
    "dd",
    "dump",
    "wp_query",
  ].map((s) => s.toLowerCase())
);

const PHP_OPS = [
  "?->",
  "->",
  "::",
  "=>",
  "===",
  "!==",
  "==",
  "!=",
  "<=",
  ">=",
  "&&",
  "||",
  "??",
  "++",
  "--",
  "+=",
  "-=",
  "*=",
  "/=",
  ".=",
];

const PHP_PUNCT = new Set(["(", ")", "{", "}", "[", "]", ",", ";"]);

function tokenizePhp(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  let expect = null; // 'type' | 'function' | 'var' | null
  let expectMember = false; // after -> or ::

  while (i < code.length) {
    const ch = code[i];

    // whitespace
    if (isWs(ch)) {
      const j = skipWs(code, i);
      push(tokens, "text", code.slice(i, j));
      i = j;
      continue;
    }

    // php open/close tags
    if (code.startsWith("<?php", i) || code.startsWith("<?", i)) {
      const tag = code.startsWith("<?php", i) ? "<?php" : "<?";
      push(tokens, "punctuation", tag);
      i += tag.length;
      continue;
    }
    if (code.startsWith("?>", i)) {
      push(tokens, "punctuation", "?>");
      i += 2;
      continue;
    }

    // comments
    if (ch === "/" && code[i + 1] === "/") {
      const j = readLineComment(code, i, 2);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }
    if (ch === "/" && code[i + 1] === "*") {
      const j = readBlockComment(code, i, "/*", "*/");
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }
    if (ch === "#") {
      const j = readLineComment(code, i, 1);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    // strings
    if (ch === "'" || ch === '"') {
      const j = readQuoted(code, i, ch);
      push(tokens, "string", code.slice(i, j));
      i = j;
      continue;
    }

    // variables
    if (ch === "$" && (isIdentStart(code[i + 1]) || code[i + 1] === "_")) {
      const j = readWhile(code, i + 1, isIdentChar);
      push(tokens, "variable", code.slice(i, j));
      i = j;
      continue;
    }

    // numbers
    if (isDigit(ch) || (ch === "." && isDigit(code[i + 1]))) {
      const j = readNumber(code, i);
      push(tokens, "number", code.slice(i, j));
      i = j;
      continue;
    }

    // operators
    const op = matchAny(code, i, PHP_OPS);
    if (op) {
      push(tokens, "operator", op);
      i += op.length;

      if (op === "->" || op === "::" || op === "?->") {
        expectMember = true;
      }
      continue;
    }

    // namespace separator
    if (ch === "\\") {
      push(tokens, "punctuation", "\\");
      i++;
      continue;
    }

    // punctuation
    if (PHP_PUNCT.has(ch)) {
      push(tokens, "punctuation", ch);
      i++;
      continue;
    }

    // identifiers / keywords / constants
    if (isIdentStart(ch)) {
      const j = readWhile(code, i, isIdentChar);
      const word = code.slice(i, j);
      const lower = word.toLowerCase();

      // booleans/null
      if (lower === "true" || lower === "false") {
        push(tokens, "boolean", word);
        i = j;
        continue;
      }
      if (lower === "null") {
        push(tokens, "null", word);
        i = j;
        continue;
      }

      // member after -> / ::
      if (expectMember) {
        const after = nextNonWsChar(code, j);
        push(tokens, after === "(" ? "function" : "property", word);
        expectMember = false;
        i = j;
        continue;
      }

      // expected semantic
      if (expect === "function") {
        push(tokens, "function", word);
        expect = null;
        i = j;
        continue;
      }
      if (expect === "type") {
        // allow Foo\Bar\Baz
        let k = j;
        push(tokens, "type", word);
        while (code[k] === "\\") {
          push(tokens, "punctuation", "\\");
          k++;
          const k2 = readWhile(code, k, isIdentChar);
          if (k2 === k) break;
          push(tokens, "type", code.slice(k, k2));
          k = k2;
        }
        expect = null;
        i = k;
        continue;
      }
      if (expect === "var") {
        push(tokens, "variable", word);
        expect = null;
        i = j;
        continue;
      }

      // keywords
      if (PHP_KEYWORDS.has(lower)) {
        push(tokens, "keyword", word);
        // set expectation
        if (
          lower === "class" ||
          lower === "interface" ||
          lower === "trait" ||
          lower === "extends" ||
          lower === "implements" ||
          lower === "new" ||
          lower === "instanceof" ||
          lower === "catch"
        ) {
          expect = "type";
        } else if (lower === "function" || lower === "fn") {
          expect = "function";
        } else if (lower === "use" || lower === "namespace") {
          expect = "type";
        } else if (lower === "const") {
          expect = "var";
        }
        i = j;
        continue;
      }

      // builtins
      if (PHP_BUILTINS.has(lower)) {
        push(tokens, "function", word);
        i = j;
        continue;
      }

      // CONSTANT_LIKE
      if (/^[A-Z_][A-Z0-9_]*$/.test(word)) {
        push(tokens, "constant", word);
        i = j;
        continue;
      }

      // Type heuristics
      if (word[0] >= "A" && word[0] <= "Z") {
        push(tokens, "type", word);
        i = j;
        continue;
      }

      // default identifier
      push(tokens, "text", word);
      i = j;
      continue;
    }

    // fallback single char
    if (
      ch === ":" ||
      ch === "." ||
      ch === "=" ||
      ch === "?" ||
      ch === "!" ||
      ch === "<" ||
      ch === ">" ||
      ch === "+" ||
      ch === "-" ||
      ch === "*" ||
      ch === "/" ||
      ch === "%"
    ) {
      push(tokens, "operator", ch);
      i++;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- JS --------------------

const JS_KEYWORDS = new Set(
  [
    "const",
    "let",
    "var",
    "function",
    "return",
    "if",
    "else",
    "for",
    "while",
    "do",
    "switch",
    "case",
    "default",
    "break",
    "continue",
    "try",
    "catch",
    "finally",
    "throw",
    "class",
    "extends",
    "new",
    "import",
    "from",
    "export",
    "default",
    "await",
    "async",
    "yield",
    "typeof",
    "instanceof",
    "in",
    "of",
    "this",
    "super",
    "get",
    "set",
    "static",
  ].map((s) => s.toLowerCase())
);

const JS_OPS = [
  "?.",
  "=>",
  "===",
  "!==",
  "==",
  "!=",
  "<=",
  ">=",
  "&&",
  "||",
  "??",
  "++",
  "--",
  "+=",
  "-=",
  "*=",
  "/=",
];

const JS_PUNCT = new Set(["(", ")", "{", "}", "[", "]", ",", ";"]);

function tokenizeJs(code) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  let expect = null; // 'type'|'function'|'declVar'|null
  let expectMember = false; // after . or ?.

  while (i < code.length) {
    const ch = code[i];

    // whitespace
    if (isWs(ch)) {
      const j = skipWs(code, i);
      push(tokens, "text", code.slice(i, j));
      i = j;
      continue;
    }

    // comments
    if (ch === "/" && code[i + 1] === "/") {
      const j = readLineComment(code, i, 2);
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }
    if (ch === "/" && code[i + 1] === "*") {
      const j = readBlockComment(code, i, "/*", "*/");
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    // strings
    if (ch === "'" || ch === '"' || ch === "`") {
      const j = readQuoted(code, i, ch);
      push(tokens, "string", code.slice(i, j));
      i = j;
      continue;
    }

    // numbers
    if (isDigit(ch) || (ch === "." && isDigit(code[i + 1]))) {
      const j = readNumber(code, i);
      push(tokens, "number", code.slice(i, j));
      i = j;
      continue;
    }

    // operators
    const op = matchAny(code, i, JS_OPS);
    if (op) {
      push(tokens, "operator", op);
      i += op.length;
      if (op === "?.") expectMember = true;
      continue;
    }

    // punctuation
    if (JS_PUNCT.has(ch)) {
      push(tokens, "punctuation", ch);
      i++;
      continue;
    }

    // dot member access
    if (ch === ".") {
      push(tokens, "operator", ".");
      i++;
      expectMember = true;
      continue;
    }

    // identifiers
    if (isIdentStart(ch) || ch === "$") {
      const j = readWhile(code, i, (c) => isIdentChar(c) || c === "$");
      const word = code.slice(i, j);
      const lower = word.toLowerCase();

      // booleans/null/undefined
      if (lower === "true" || lower === "false") {
        push(tokens, "boolean", word);
        i = j;
        continue;
      }
      if (lower === "null") {
        push(tokens, "null", word);
        i = j;
        continue;
      }
      if (lower === "undefined") {
        push(tokens, "constant", word);
        i = j;
        continue;
      }

      // member after '.' or '?.'
      if (expectMember) {
        const after = nextNonWsChar(code, j);
        push(tokens, after === "(" ? "function" : "property", word);
        expectMember = false;
        i = j;
        continue;
      }

      // expected semantic
      if (expect === "type") {
        push(tokens, "type", word);
        expect = null;
        i = j;
        continue;
      }
      if (expect === "function") {
        push(tokens, "function", word);
        expect = null;
        i = j;
        continue;
      }
      if (expect === "declVar") {
        push(tokens, "variable", word);
        expect = null;
        i = j;
        continue;
      }

      // keywords
      if (JS_KEYWORDS.has(lower)) {
        push(tokens, "keyword", word);
        if (lower === "class" || lower === "extends" || lower === "new") expect = "type";
        if (lower === "function") expect = "function";
        if (lower === "const" || lower === "let" || lower === "var") expect = "declVar";
        i = j;
        continue;
      }

      // CONSTANT_LIKE
      if (/^[A-Z_][A-Z0-9_]*$/.test(word)) {
        push(tokens, "constant", word);
        i = j;
        continue;
      }

      // function call heuristic: foo(...)
      if (nextNonWsChar(code, j) === "(") {
        push(tokens, "function", word);
        i = j;
        continue;
      }

      // Type heuristic: PascalCase
      if (word[0] >= "A" && word[0] <= "Z") {
        push(tokens, "type", word);
        i = j;
        continue;
      }

      push(tokens, "text", word);
      i = j;
      continue;
    }

    // single-char operators
    if (
      ch === ":" ||
      ch === "=" ||
      ch === "?" ||
      ch === "!" ||
      ch === "<" ||
      ch === ">" ||
      ch === "+" ||
      ch === "-" ||
      ch === "*" ||
      ch === "/" ||
      ch === "%"
    ) {
      push(tokens, "operator", ch);
      i++;
      continue;
    }

    push(tokens, "text", ch);
    i++;
  }

  return tokens;
}

// -------------------- HTML --------------------

function tokenizeHtml(code, opts = { rawpress: false }) {
  /** @type {Token[]} */
  const tokens = [];
  let i = 0;

  const rawpressMode = !!opts?.rawpress;

  while (i < code.length) {
    // html comment
    if (code.startsWith("<!--", i)) {
      const j = readBlockComment(code, i, "<!--", "-->");
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    // rawpress comment (Blade-like)
    if (rawpressMode && code.startsWith("{{--", i)) {
      const end = code.indexOf("--}}", i + 4);
      const j = end === -1 ? code.length : end + 4;
      push(tokens, "comment", code.slice(i, j));
      i = j;
      continue;
    }

    // RawPress echos (outside tags)
    if (rawpressMode && (code.startsWith("{!!", i) || code.startsWith("{{", i))) {
      const isRaw = code.startsWith("{!!", i);
      const open = isRaw ? "{!!" : "{{";
      const close = isRaw ? "!!}" : "}}";

      push(tokens, "echo", open);
      const closePos = findCloseOutsideQuotes(code, i + open.length, close);
      const innerEnd = closePos === -1 ? code.length : closePos;
      const inner = code.slice(i + open.length, innerEnd);

      // tokenize inner as PHP expr
      for (const t of tokenizePhp(inner)) push(tokens, t.type, t.value);

      if (closePos !== -1) {
        push(tokens, "echo", close);
        i = closePos + close.length;
      } else {
        i = code.length;
      }
      continue;
    }

    // RawPress directives (outside tags)
    if (rawpressMode && code[i] === "@" && isAlpha(code[i + 1] || "")) {
      i++; // '@'

      // name segment
      let j = readWhile(code, i, (c) => isIdentChar(c));
      let name = code.slice(i, j);

      // optional :subsegment with dashes
      if (code[j] === ":") {
        let k = j + 1;
        k = readWhile(code, k, (c) => isIdentChar(c) || c === "-");
        name += ":" + code.slice(j + 1, k);
        j = k;
      }

      const full = "@" + name;
      const type = full.startsWith("@live") ? "live" : "directive";
      push(tokens, type, full);

      i = j;

      // optional args: (...), allow whitespace before '('
      const afterWs = skipWs(code, i);
      if (code[afterWs] === "(") {
        push(tokens, "text", code.slice(i, afterWs));
        push(tokens, "punctuation", "(");
        const end = readBalanced(code, afterWs, "(", ")", "php");
        const inner = code.slice(afterWs + 1, Math.max(afterWs + 1, end - 1));
        for (const t of tokenizePhp(inner)) push(tokens, t.type, t.value);
        if (end <= code.length && code[end - 1] === ")") push(tokens, "punctuation", ")");
        i = end;
      } else {
        // keep whitespace (if any)
        if (afterWs > i) {
          push(tokens, "text", code.slice(i, afterWs));
          i = afterWs;
        }
      }
      continue;
    }

    // tags
    if (code[i] === "<") {
      const { endIndex, tagTokens } = rawpressMode ? readTagRawpress(code, i) : readTagHtml(code, i);
      for (const t of tagTokens) push(tokens, t.type, t.value);
      i = endIndex;
      continue;
    }

    // plain text chunk: consume until next interesting char
    const nextIdx = (() => {
      const a = code.indexOf("<", i);
      const b = rawpressMode ? code.indexOf("@", i) : -1;
      const c = rawpressMode ? code.indexOf("{", i) : -1;

      let n = code.length;
      if (a !== -1) n = Math.min(n, a);
      if (b !== -1) n = Math.min(n, b);
      if (c !== -1) n = Math.min(n, c);
      return n;
    })();

    // Defensive progress guard:
    // In RawPress mode a single "{" that is not {{...}} / {!!...!!}
    // used to make nextIdx === i, causing an infinite tokenizer loop.
    // This matters for unsupported languages and JSON-like snippets.
    if (nextIdx <= i) {
      push(tokens, "text", code[i]);
      i++;
      continue;
    }

    push(tokens, "text", code.slice(i, nextIdx));
    i = nextIdx;
  }

  return tokens;
}

function readTagHtml(code, i) {
  /** @type {Token[]} */
  const tokens = [];
  let j = i;

  // DOCTYPE / processing instruction / etc
  if (code.startsWith("<!", j) || code.startsWith("<?", j)) {
    const end = code.indexOf(">", j + 2);
    const k = end === -1 ? code.length : end + 1;
    push(tokens, "tag", code.slice(j, k));
    return { endIndex: k, tagTokens: tokens };
  }

  // open
  if (code.startsWith("</", j)) {
    push(tokens, "punctuation", "</");
    j += 2;
  } else {
    push(tokens, "punctuation", "<");
    j += 1;
  }

  // tag name (preserve malformed-but-present whitespace exactly)
  const nameWhitespaceEnd = skipWs(code, j);
  if (nameWhitespaceEnd > j) push(tokens, "text", code.slice(j, nameWhitespaceEnd));
  j = nameWhitespaceEnd;
  const nameStart = j;
  j = readWhile(code, j, (c) => isAlpha(c) || isDigit(c) || c === "-" || c === ":" || c === "_");
  const tagName = code.slice(nameStart, j);
  if (tagName) push(tokens, "tag", tagName);

  // attrs
  while (j < code.length) {
    const iterationStart = j;
    // close
    if (code.startsWith("/>", j)) {
      push(tokens, "punctuation", "/>");
      j += 2;
      break;
    }
    if (code[j] === ">") {
      push(tokens, "punctuation", ">");
      j++;
      break;
    }

    // whitespace
    if (isWs(code[j])) {
      const k = skipWs(code, j);
      push(tokens, "text", code.slice(j, k));
      j = k;
      continue;
    }

    // attr name
    const aStart = j;
    j = readWhile(code, j, (c) => !isWs(c) && c !== "=" && c !== ">" && c !== "/");
    const attrName = code.slice(aStart, j);
    if (attrName) push(tokens, "attr", attrName);

    // whitespace
    const ws1 = skipWs(code, j);
    if (ws1 > j) {
      push(tokens, "text", code.slice(j, ws1));
      j = ws1;
    }

    // equals
    if (code[j] === "=") {
      push(tokens, "punctuation", "=");
      j++;

      // whitespace
      const ws2 = skipWs(code, j);
      if (ws2 > j) {
        push(tokens, "text", code.slice(j, ws2));
        j = ws2;
      }

      // value
      const q = code[j];
      if (q === '"' || q === "'") {
        push(tokens, "punctuation", q);
        const endQ = readQuoted(code, j, q);
        const closed = endQ > j && code[endQ - 1] === q;
        const innerEnd = closed ? endQ - 1 : endQ;
        const inner = code.slice(j + 1, innerEnd);
        push(tokens, "string", inner);
        if (closed) push(tokens, "punctuation", q);
        j = endQ;
      } else {
        const vStart = j;
        j = readWhile(code, j, (c) => !isWs(c) && c !== ">" && c !== "/");
        push(tokens, "string", code.slice(vStart, j));
      }
    }

    // Universal progress invariant: malformed attributes must never pin the cursor.
    if (j <= iterationStart) {
      push(tokens, "text", code[j]);
      j++;
    }
  }

  return { endIndex: j, tagTokens: tokens };
}

function tokenizeInterpolationsInto(tokens, content, baseType) {
  let k = 0;

  const pushBase = (s) => push(tokens, baseType, s);

  while (k < content.length) {
    const idx = content.indexOf("{", k);
    if (idx === -1) {
      pushBase(content.slice(k));
      break;
    }

    // not an interpolation start
    if (!content.startsWith("{{", idx) && !content.startsWith("{!!", idx)) {
      pushBase(content.slice(k, idx + 1));
      k = idx + 1;
      continue;
    }

    if (idx > k) pushBase(content.slice(k, idx));

    const isRaw = content.startsWith("{!!", idx);
    const open = isRaw ? "{!!" : "{{";
    const close = isRaw ? "!!}" : "}}";

    push(tokens, "echo", open);

    const closePos = findCloseOutsideQuotes(content, idx + open.length, close);
    const innerEnd = closePos === -1 ? content.length : closePos;
    const inner = content.slice(idx + open.length, innerEnd);

    for (const t of tokenizePhp(inner)) push(tokens, t.type, t.value);

    if (closePos !== -1) {
      push(tokens, "echo", close);
      k = closePos + close.length;
    } else {
      k = content.length;
    }
  }
}

function readTagRawpress(code, i) {
  /** @type {Token[]} */
  const tokens = [];
  let j = i;

  // DOCTYPE / processing instruction / etc
  if (code.startsWith("<!", j) || code.startsWith("<?", j)) {
    const end = code.indexOf(">", j + 2);
    const k = end === -1 ? code.length : end + 1;
    push(tokens, "tag", code.slice(j, k));
    return { endIndex: k, tagTokens: tokens };
  }

  // open
  if (code.startsWith("</", j)) {
    push(tokens, "punctuation", "</");
    j += 2;
  } else {
    push(tokens, "punctuation", "<");
    j += 1;
  }

  // tag name (preserve malformed-but-present whitespace exactly)
  const nameWhitespaceEnd = skipWs(code, j);
  if (nameWhitespaceEnd > j) push(tokens, "text", code.slice(j, nameWhitespaceEnd));
  j = nameWhitespaceEnd;
  const nameStart = j;
  j = readWhile(code, j, (c) => isAlpha(c) || isDigit(c) || c === "-" || c === ":" || c === "_");
  const tagName = code.slice(nameStart, j);
  if (tagName) {
    const isComponent = tagName.startsWith("x-") || tagName === "r-code" || tagName.startsWith("rp-");
    push(tokens, isComponent ? "component" : "tag", tagName);
  }

  // attrs
  while (j < code.length) {
    const iterationStart = j;
    // close
    if (code.startsWith("/>", j)) {
      push(tokens, "punctuation", "/>");
      j += 2;
      break;
    }
    if (code[j] === ">") {
      push(tokens, "punctuation", ">");
      j++;
      break;
    }

    // whitespace
    if (isWs(code[j])) {
      const k = skipWs(code, j);
      push(tokens, "text", code.slice(j, k));
      j = k;
      continue;
    }

    // attr name
    const aStart = j;
    j = readWhile(code, j, (c) => !isWs(c) && c !== "=" && c !== ">" && c !== "/");
    const attrName = code.slice(aStart, j);
    if (attrName) {
      const isRpAttr = attrName.startsWith("rp:") || attrName.startsWith("raw-") || attrName.startsWith("r-");
      push(tokens, isRpAttr ? "directive" : "attr", attrName);
    }

    // whitespace
    const ws1 = skipWs(code, j);
    if (ws1 > j) {
      push(tokens, "text", code.slice(j, ws1));
      j = ws1;
    }

    // equals
    if (code[j] === "=") {
      push(tokens, "punctuation", "=");
      j++;

      // whitespace
      const ws2 = skipWs(code, j);
      if (ws2 > j) {
        push(tokens, "text", code.slice(j, ws2));
        j = ws2;
      }

      // value
      const q = code[j];
      if (q === '"' || q === "'") {
        push(tokens, "punctuation", q);
        const endQ = readQuoted(code, j, q);
        const closed = endQ > j && code[endQ - 1] === q;
        const innerEnd = closed ? endQ - 1 : endQ;
        const inner = code.slice(j + 1, innerEnd);

        // Interpolations inside attribute values: keep static as string
        tokenizeInterpolationsInto(tokens, inner, "string");

        if (closed) push(tokens, "punctuation", q);
        j = endQ;
      } else {
        const vStart = j;
        j = readWhile(code, j, (c) => !isWs(c) && c !== ">" && c !== "/");
        const inner = code.slice(vStart, j);
        tokenizeInterpolationsInto(tokens, inner, "string");
      }
    }

    // Universal progress invariant: malformed attributes must never pin the cursor.
    if (j <= iterationStart) {
      push(tokens, "text", code[j]);
      j++;
    }
  }

  return { endIndex: j, tagTokens: tokens };
}

// -------------------- RAWPRESS --------------------

function tokenizeRawpress(code) {
  // RawPress is HTML with extra rules; we reuse tokenizeHtml in rawpress mode.
  return tokenizeHtml(code, { rawpress: true });
}

// Register built-ins
registerLanguage("text", tokenizeText);
registerLanguage("rawpress", tokenizeRawpress);
registerLanguage("php", tokenizePhp);
registerLanguage("js", tokenizeJs);
registerLanguage("json", tokenizeJson);
registerLanguage("html", (code) => tokenizeHtml(code, { rawpress: false }));
registerLanguage("css", tokenizeCss);
registerLanguage("bash", tokenizeBash);
registerLanguage("env", tokenizeEnv);
registerLanguage("yaml", tokenizeYaml);
registerLanguage("sql", tokenizeSql);
registerLanguage("http", tokenizeHttp);
registerLanguage("diff", tokenizeDiff);

/**
 * Build the enterprise runtime around the exact v3 tokenizer implementations.
 * The compatibility functions below remain the canonical public surface.
 */
export const languageRegistry = new LanguageRegistry({
  duplicatePolicy: "replace",
  validateCustom: false,
  maxLanguageNameBytes: 256,
});

for (const [name, tokenizer] of LANG_REGISTRY) {
  languageRegistry.register(name, tokenizer, {
    builtIn: true,
    workerSafe: true,
    version: "3.0.0-compat",
    duplicate: "replace",
  });
}
for (const [alias, target] of Object.entries(LANG_ALIASES)) {
  try { languageRegistry.alias(alias, target, { replace: true }); } catch {}
}

export const defaultHighlighter = new HighlighterRuntime({
  profile: "compat",
  registry: languageRegistry,
});
DEFAULT_RUNTIME = defaultHighlighter;
registerEnterpriseLanguagePacks(defaultHighlighter, { duplicate: "ignore" });

/**
 * Tokenize code into semantic-ish tokens.
 * @param {string} code
 * @param {string} lang
 * @returns {Token[]}
 */
export function tokenize(code, lang = "rawpress", options = {}) {
  if (!code) return [];
  return defaultHighlighter.tokenize(String(code), lang, options);
}

/** Detailed tokenization result with grammar, timing, source hash and fallback metadata. */
export function tokenizeDetailed(code, lang = "rawpress", options = {}) {
  return defaultHighlighter.tokenizeDetailed(String(code ?? ""), lang, options);
}

/**
 * Highlight to HTML (<span> tokens). Supports optional line wrapping.
 * Existing output classes, semantic scopes and empty-input behavior remain stable.
 */
export function highlight(code, lang = "rawpress", opts = {}) {
  if (!code) return "";
  return defaultHighlighter.highlight(String(code), lang, opts);
}

/** Detailed highlighting result including cache, timing, grammar and SSR metadata. */
export function highlightDetailed(code, lang = "rawpress", options = {}) {
  return defaultHighlighter.highlightDetailed(String(code ?? ""), lang, options);
}

/** Cancellable asynchronous API. Pass WorkerHighlighter as options.worker for off-main-thread execution. */
export function highlightAsync(code, lang = "rawpress", options = {}) {
  return defaultHighlighter.highlightAsync(String(code ?? ""), lang, options);
}

/** Render to html, plain text, immutable tokens, semantic tokens, or ANSI. */
export function renderCode(code, lang = "rawpress", target = "html", options = {}) {
  return defaultHighlighter.render(String(code ?? ""), lang, target, options);
}
export function codeToPlain(code, lang = "rawpress", options = {}) { return defaultHighlighter.toPlain(String(code ?? ""), lang, options); }
export function codeToTokens(code, lang = "rawpress", options = {}) { return defaultHighlighter.toTokens(String(code ?? ""), lang, options); }
export function codeToSemanticTokens(code, lang = "rawpress", options = {}) { return defaultHighlighter.toSemanticTokens(String(code ?? ""), lang, options); }
export function codeToAnsi(code, lang = "rawpress", options = {}) { return defaultHighlighter.toAnsi(String(code ?? ""), lang, options); }

export function registerLanguageDefinition(name, tokenizer, options = {}) {
  return defaultHighlighter.registerLanguage(name, tokenizer, { ...options, duplicate: options.duplicate || "reject" });
}
export function unregisterLanguage(name) { return languageRegistry.unregister(name); }
export function listLanguages() { return defaultHighlighter.languages(); }
export function detectLanguage(code, options = {}) { return defaultHighlighter.detect(String(code ?? ""), options); }
export function parseHighlightLines(spec, options = {}) { return LineRangeSet.parse(spec, options); }
export function highlighterSnapshot() { return defaultHighlighter.snapshot(); }
export function highlighterHealth() { return defaultHighlighter.health(); }

/** Create an isolated runtime seeded with all RawNode built-in and enterprise language packs. */
export function createHighlighter(options = {}) {
  const registry = new LanguageRegistry({
    duplicatePolicy: options.duplicateLanguagePolicy || "reject",
    validateCustom: options.validateCustomTokenizers !== false,
    maxLanguageNameBytes: options.limits?.maxLanguageNameBytes || 256,
  });
  for (const [name, tokenizer] of LANG_REGISTRY) {
    registry.register(name, tokenizer, { builtIn: true, workerSafe: true, version: "3.0.0-compat", duplicate: "replace" });
  }
  for (const [alias, target] of Object.entries(LANG_ALIASES)) {
    try { registry.alias(alias, target, { replace: true }); } catch {}
  }
  registerEnterpriseLanguagePacks(registry, { duplicate: "ignore" });
  return new HighlighterRuntime({ ...options, registry });
}

export function highlighter(options = {}) {
  return new HighlighterBuilder(options);
}

export { CODE_HIGHLIGHTER_VERSION, CODE_HIGHLIGHTER_TOKEN_SCHEMA, LineRangeSet };
