'use strict';

export function createReactiveComponentDomHarness(options = {}) {
  const previous = Object.create(null);
  const document = new TestDocument();
  const window = new TestWindow(document);
  const globals = {
    document,
    window,
    Node: TestNode,
    Element: TestElement,
    HTMLElement: TestElement,
    DocumentFragment: TestDocumentFragment,
    CustomEvent: TestCustomEvent,
    MutationObserver: TestMutationObserver,
    IntersectionObserver: TestIntersectionObserver,
    ResizeObserver: TestResizeObserver,
    NodeFilter: { SHOW_ELEMENT: 1, SHOW_COMMENT: 128 },
    CSS: { escape: (value) => String(value).replace(/[^a-zA-Z0-9_-]/g, '\\$&') },
    requestAnimationFrame: (callback) => setTimeout(() => callback(Date.now()), 0),
    cancelAnimationFrame: clearTimeout,
    requestIdleCallback: (callback) => setTimeout(() => callback({ didTimeout: false, timeRemaining: () => 50 }), 0),
    cancelIdleCallback: clearTimeout,
  };

  for (const [name, value] of Object.entries(globals)) {
    previous[name] = globalThis[name];
    globalThis[name] = value;
  }

  if (options.head !== false) document.documentElement.appendChild(document.head);
  if (options.body !== false) document.documentElement.appendChild(document.body);

  return {
    document,
    window,
    createElement: (tag, attributes = {}) => {
      const element = document.createElement(tag);
      for (const [name, value] of Object.entries(attributes)) element.setAttribute(name, value);
      return element;
    },
    flush: async (turns = 3) => {
      for (let index = 0; index < turns; index += 1) await new Promise((resolve) => setTimeout(resolve, 0));
    },
    restore() {
      for (const [name, value] of Object.entries(previous)) {
        if (value === undefined) delete globalThis[name];
        else globalThis[name] = value;
      }
      TestMutationObserver.instances.clear();
    },
  };
}

class TestNode extends EventTarget {
  constructor(nodeType, nodeName, ownerDocument = null) {
    super();
    this.nodeType = nodeType;
    this.nodeName = nodeName;
    this.ownerDocument = ownerDocument;
    this.parentNode = null;
    this.childNodes = [];
    this.isConnected = false;
  }

  get firstChild() { return this.childNodes[0] || null; }
  get children() { return this.childNodes.filter((node) => node.nodeType === 1); }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const index = this.parentNode.childNodes.indexOf(this);
    return index >= 0 ? this.parentNode.childNodes[index + 1] || null : null;
  }

  appendChild(node) {
    if (node.nodeType === 11) {
      for (const child of [...node.childNodes]) this.appendChild(child);
      return node;
    }
    node.parentNode?.removeChild?.(node);
    this.childNodes.push(node);
    node.parentNode = this;
    setConnected(node, this.isConnected);
    notifyMutation(this, [node], []);
    return node;
  }

  append(...nodes) {
    for (const node of nodes) this.appendChild(toNode(node, this.ownerDocument));
  }

  insertBefore(node, reference) {
    if (node.nodeType === 11) {
      for (const child of [...node.childNodes]) this.insertBefore(child, reference);
      return node;
    }
    node.parentNode?.removeChild?.(node);
    const index = reference ? this.childNodes.indexOf(reference) : -1;
    if (index < 0) this.childNodes.push(node);
    else this.childNodes.splice(index, 0, node);
    node.parentNode = this;
    setConnected(node, this.isConnected);
    notifyMutation(this, [node], []);
    return node;
  }

  removeChild(node) {
    const index = this.childNodes.indexOf(node);
    if (index < 0) return node;
    this.childNodes.splice(index, 1);
    node.parentNode = null;
    setConnected(node, false);
    notifyMutation(this, [], [node]);
    return node;
  }

  replaceChildren(...nodes) {
    const removed = [...this.childNodes];
    for (const child of removed) {
      child.parentNode = null;
      setConnected(child, false);
    }
    this.childNodes.length = 0;
    const added = [];
    for (const input of nodes) {
      const node = toNode(input, this.ownerDocument);
      if (node.nodeType === 11) {
        for (const child of [...node.childNodes]) {
          child.parentNode = this;
          setConnected(child, this.isConnected);
          this.childNodes.push(child);
          added.push(child);
        }
        node.childNodes.length = 0;
      } else {
        node.parentNode?.removeChild?.(node);
        node.parentNode = this;
        setConnected(node, this.isConnected);
        this.childNodes.push(node);
        added.push(node);
      }
    }
    notifyMutation(this, added, removed);
  }

  remove() { this.parentNode?.removeChild?.(this); }

  replaceWith(node) {
    if (!this.parentNode) return;
    const parent = this.parentNode;
    const reference = this.nextSibling;
    parent.removeChild(this);
    parent.insertBefore(node, reference);
  }

  contains(node) {
    if (node === this) return true;
    return this.childNodes.some((child) => child.contains?.(node));
  }

  cloneNode(deep = false) {
    const clone = new TestNode(this.nodeType, this.nodeName, this.ownerDocument);
    if (deep) for (const child of this.childNodes) clone.appendChild(child.cloneNode(true));
    return clone;
  }

  get textContent() {
    if (this.nodeType === 3 || this.nodeType === 8) return this.nodeValue || '';
    return this.childNodes.map((child) => child.textContent).join('');
  }

  set textContent(value) {
    if (this.nodeType === 3 || this.nodeType === 8) {
      this.nodeValue = String(value ?? '');
      return;
    }
    if (value == null || value === '') this.replaceChildren();
    else this.replaceChildren(this.ownerDocument.createTextNode(String(value)));
  }
}

class TestText extends TestNode {
  constructor(value, ownerDocument) {
    super(3, '#text', ownerDocument);
    this.nodeValue = String(value ?? '');
  }
  cloneNode() { return new TestText(this.nodeValue, this.ownerDocument); }
}

class TestComment extends TestNode {
  constructor(value, ownerDocument) {
    super(8, '#comment', ownerDocument);
    this.nodeValue = String(value ?? '');
  }
  cloneNode() { return new TestComment(this.nodeValue, this.ownerDocument); }
}

class TestDocumentFragment extends TestNode {
  constructor(ownerDocument) { super(11, '#document-fragment', ownerDocument); }
  querySelectorAll(selector) { return queryAll(this, selector); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  cloneNode(deep = false) {
    const clone = new TestDocumentFragment(this.ownerDocument);
    if (deep) for (const child of this.childNodes) clone.appendChild(child.cloneNode(true));
    return clone;
  }
}

class TestElement extends TestNode {
  constructor(tagName, ownerDocument) {
    const tag = String(tagName || 'div').toUpperCase();
    super(1, tag, ownerDocument);
    this.tagName = tag;
    this._attributes = new Map();
    this.dataset = Object.create(null);
    this.style = new TestStyle();
    this.classList = new TestClassList(this);
    this.value = '';
    this.checked = false;
    this.selected = false;
    this.disabled = false;
    this.scrollLeft = 0;
    this.scrollTop = 0;
  }

  get attributes() { return [...this._attributes].map(([name, value]) => ({ name, value })); }
  get id() { return this.getAttribute('id') || ''; }
  set id(value) { this.setAttribute('id', value); }
  get className() { return this.getAttribute('class') || ''; }
  set className(value) { this.setAttribute('class', value); }
  get firstElementChild() { return this.childNodes.find((node) => node.nodeType === 1) || null; }
  set innerHTML(value) { this.replaceChildren(...parseSimpleHtml(String(value || ''), this.ownerDocument)); }
  get innerHTML() { return serializeSimpleHtml(this.childNodes); }

  setAttribute(name, value = '') {
    const key = String(name);
    const text = String(value ?? '');
    this._attributes.set(key, text);
    if (key.startsWith('data-')) this.dataset[dataKey(key)] = text;
    if (key === 'type') this.type = text;
    else if (key === 'name') this.name = text;
    else if (key === 'autocomplete') this.autocomplete = text;
    else if (key === 'value' && !this._valueDirty) this.value = text;
    else if (key === 'disabled') this.disabled = true;
    else if (key === 'readonly') this.readOnly = true;
    else if (key === 'checked') this.checked = true;
  }

  getAttribute(name) { return this._attributes.has(String(name)) ? this._attributes.get(String(name)) : null; }
  hasAttribute(name) { return this._attributes.has(String(name)); }
  removeAttribute(name) {
    const key = String(name);
    this._attributes.delete(key);
    if (key.startsWith('data-')) delete this.dataset[dataKey(key)];
    if (key === 'disabled') this.disabled = false;
    else if (key === 'readonly') this.readOnly = false;
  }

  matches(selector) { return matchesSelector(this, selector); }
  closest(selector) {
    let cursor = this;
    while (cursor) {
      if (cursor.nodeType === 1 && cursor.matches(selector)) return cursor;
      cursor = cursor.parentNode;
    }
    return null;
  }
  querySelectorAll(selector) { return queryAll(this, selector); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  focus() { if (this.ownerDocument) this.ownerDocument.activeElement = this; }
  setSelectionRange(start, end = start, direction = 'none') {
    this.selectionStart = start;
    this.selectionEnd = end;
    this.selectionDirection = direction;
  }

  cloneNode(deep = false) {
    const clone = new TestElement(this.tagName, this.ownerDocument);
    for (const [name, value] of this._attributes) clone.setAttribute(name, value);
    clone.value = this.value;
    clone.checked = this.checked;
    clone.selected = this.selected;
    clone.disabled = this.disabled;
    clone.scrollLeft = this.scrollLeft;
    clone.scrollTop = this.scrollTop;
    if (deep) for (const child of this.childNodes) clone.appendChild(child.cloneNode(true));
    return clone;
  }
}

class TestTemplateElement extends TestElement {
  constructor(ownerDocument) {
    super('template', ownerDocument);
    this.content = new TestDocumentFragment(ownerDocument);
  }
  set innerHTML(value) { this.content.replaceChildren(...parseSimpleHtml(String(value || ''), this.ownerDocument)); }
  get innerHTML() { return serializeSimpleHtml(this.content.childNodes); }
}

class TestDocument extends TestNode {
  constructor() {
    super(9, '#document', null);
    this.ownerDocument = this;
    this.baseURI = 'http://rawnode.test/';
    this.documentElement = new TestElement('html', this);
    this.head = new TestElement('head', this);
    this.body = new TestElement('body', this);
    this.documentElement.parentNode = this;
    this.childNodes = [this.documentElement];
    this.isConnected = true;
    setConnected(this.documentElement, true);
    this.activeElement = this.body;
    this.readyState = 'complete';
    this.title = '';
  }
  createElement(tag) { return String(tag).toLowerCase() === 'template' ? new TestTemplateElement(this) : new TestElement(tag, this); }
  createTextNode(value) { return new TestText(value, this); }
  createComment(value) { return new TestComment(value, this); }
  createDocumentFragment() { return new TestDocumentFragment(this); }
  createTreeWalker(root, whatToShow = 1) {
    const nodes = [];
    const collect = (node) => {
      for (const child of node.childNodes || []) {
        if ((whatToShow === 1 && child.nodeType === 1) || (whatToShow === 128 && child.nodeType === 8) || whatToShow === 0xFFFFFFFF) nodes.push(child);
        collect(child);
      }
    };
    collect(root);
    let index = -1;
    return {
      get currentNode() { return index >= 0 ? nodes[index] || null : root; },
      nextNode() {
        index += 1;
        return nodes[index] || null;
      },
    };
  }
  querySelectorAll(selector) {
    const output = [];
    if (this.documentElement.matches(selector)) output.push(this.documentElement);
    output.push(...this.documentElement.querySelectorAll(selector));
    return output;
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  getElementById(id) { return this.querySelector(`#${id}`); }
}

class TestWindow extends EventTarget {
  constructor(document) {
    super();
    this.document = document;
    this.Event = Event;
    this.CustomEvent = TestCustomEvent;
    this.location = { origin: 'http://rawnode.test', href: 'http://rawnode.test/', pathname: '/', search: '', hash: '' };
    const updateUrl = (url) => {
      if (!url) return;
      const parsed = new URL(String(url), this.location.origin);
      this.location.href = parsed.href;
      this.location.pathname = parsed.pathname;
      this.location.search = parsed.search;
      this.location.hash = parsed.hash;
    };
    this.history = {
      pushState(_state, _title, url) { updateUrl(url); },
      replaceState(_state, _title, url) { updateUrl(url); },
    };
    this.scrollX = 0;
    this.scrollY = 0;
  }
  scrollTo() {}
}

class TestCustomEvent extends Event {
  constructor(type, options = {}) {
    super(type, options);
    this.detail = options.detail;
  }
}

class TestMutationObserver {
  static instances = new Set();
  constructor(callback) { this.callback = callback; this.target = null; this.options = null; TestMutationObserver.instances.add(this); }
  observe(target, options) { this.target = target; this.options = options; }
  disconnect() { this.target = null; TestMutationObserver.instances.delete(this); }
  takeRecords() { return []; }
}

class TestIntersectionObserver {
  constructor(callback) { this.callback = callback; this.targets = new Set(); }
  observe(target) { this.targets.add(target); }
  unobserve(target) { this.targets.delete(target); }
  disconnect() { this.targets.clear(); }
  trigger(target, isIntersecting = true) { this.callback([{ target, isIntersecting }], this); }
}

class TestResizeObserver extends TestIntersectionObserver {}

class TestStyle {
  constructor() { this.values = new Map(); }
  setProperty(name, value) { this.values.set(String(name), String(value)); }
  removeProperty(name) { this.values.delete(String(name)); }
}

class TestClassList {
  constructor(element) { this.element = element; }
  _set() { return new Set(String(this.element.className || '').split(/\s+/).filter(Boolean)); }
  _write(set) { this.element.className = [...set].join(' '); }
  add(...values) { const set = this._set(); values.forEach((value) => set.add(String(value))); this._write(set); }
  remove(...values) { const set = this._set(); values.forEach((value) => set.delete(String(value))); this._write(set); }
  contains(value) { return this._set().has(String(value)); }
  toggle(value, force) { const set = this._set(); const key = String(value); const next = force === undefined ? !set.has(key) : Boolean(force); next ? set.add(key) : set.delete(key); this._write(set); return next; }
}

function queryAll(root, selector) {
  const selectors = splitSelectors(selector);
  const output = [];
  const visit = (node) => {
    for (const child of node.childNodes || []) {
      if (child.nodeType === 1) {
        if (selectors.some((item) => matchesSelector(child, item))) output.push(child);
        visit(child);
      }
    }
  };
  visit(root);
  return output;
}

function matchesSelector(element, selector) {
  const input = String(selector || '').trim();
  if (!input) return false;
  if (input.includes(',')) return splitSelectors(input).some((part) => matchesSelector(element, part));
  if (input === '*') return true;
  if (input === ':focus') return element.ownerDocument?.activeElement === element;
  if (input.startsWith('#')) return element.id === unescapeCss(input.slice(1));
  const attributes = [...input.matchAll(/\[([^\]=]+)(?:=["']?([^\]"']*)["']?)?\]/g)];
  const tag = input.replace(/\[[^\]]+\]/g, '').trim();
  if (tag && tag !== '*' && element.tagName.toLowerCase() !== tag.toLowerCase()) return false;
  for (const match of attributes) {
    const name = unescapeCss(match[1]);
    if (!element.hasAttribute(name)) return false;
    if (match[2] !== undefined && element.getAttribute(name) !== unescapeCss(match[2])) return false;
  }
  return Boolean(tag || attributes.length);
}

function splitSelectors(selector) {
  return String(selector).split(',').map((item) => item.trim()).filter(Boolean);
}

function unescapeCss(value) { return String(value).replace(/\\(.)/g, '$1'); }
function dataKey(name) { return String(name).slice(5).replace(/-([a-z])/g, (_, char) => char.toUpperCase()); }
function toNode(value, document) { return value?.nodeType != null ? value : document.createTextNode(String(value ?? '')); }
function setConnected(node, connected) { node.isConnected = connected; for (const child of node.childNodes || []) setConnected(child, connected); }

function notifyMutation(target, addedNodes, removedNodes) {
  for (const observer of TestMutationObserver.instances) {
    if (!observer.target) continue;
    if (observer.target !== target && !(observer.options?.subtree && observer.target.contains?.(target))) continue;
    observer.callback([{ target, addedNodes, removedNodes, type: 'childList' }], observer);
  }
}

function parseSimpleHtml(html, document) {
  const input = html.trim();
  if (!input) return [];
  const root = document.createDocumentFragment();
  const stack = [root];
  const pattern = /<\/?[A-Za-z][^>]*>|[^<]+/g;
  for (const token of input.match(pattern) || []) {
    if (token.startsWith('</')) { if (stack.length > 1) stack.pop(); continue; }
    if (token.startsWith('<')) {
      const match = token.match(/^<([A-Za-z][\w-]*)([^>]*?)(\/?)>$/);
      if (!match) continue;
      const element = document.createElement(match[1]);
      for (const attribute of match[2].matchAll(/([^\s=/]+)(?:=["']([^"']*)["'])?/g)) element.setAttribute(attribute[1], attribute[2] ?? '');
      stack.at(-1).appendChild(element);
      if (!match[3] && !/^(?:input|img|br|hr|meta|link)$/i.test(match[1])) stack.push(element);
      continue;
    }
    stack.at(-1).appendChild(document.createTextNode(token));
  }
  return [...root.childNodes];
}

function serializeSimpleHtml(nodes) {
  return (nodes || []).map((node) => {
    if (node.nodeType === 3) return node.nodeValue || '';
    if (node.nodeType === 8) return `<!--${node.nodeValue || ''}-->`;
    if (node.nodeType === 1) {
      const tag = node.tagName.toLowerCase();
      const attrs = (node.attributes || []).map(({ name, value }) => `${name}="${String(value).replace(/"/g, '&quot;')}"`).join(' ');
      const open = attrs ? `<${tag} ${attrs}>` : `<${tag}>`;
      if (/^(?:input|img|br|hr|meta|link)$/i.test(tag)) return open;
      return `${open}${serializeSimpleHtml(node.childNodes)}</${tag}>`;
    }
    return '';
  }).join('');
}

export {
  TestNode,
  TestElement,
  TestDocument,
  TestDocumentFragment,
  TestMutationObserver,
};
