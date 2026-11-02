'use strict';

import { compileAll } from '../../libs/compile-all.js';
import { MorphCoordinator } from '../../rendering/MorphCoordinator.js';
import { byteLength, throwIfAborted } from '../../internal/utils.js';
import { sanitizeComponentTemplate } from './security.js';
import { ReactiveComponentError } from './ReactiveComponentError.js';

const TRUSTED_COMPONENT_HTML = Symbol.for('RawNodeReactive.TrustedComponentHtml');

export function componentHtml(value, options = {}) {
  return Object.freeze({
    [TRUSTED_COMPONENT_HTML]: true,
    html: String(value ?? ''),
    allowInlineStyles: options.allowInlineStyles === true,
    allowDataImages: options.allowDataImages === true,
  });
}

export function isComponentHtml(value) {
  return Boolean(value && value[TRUSTED_COMPONENT_HTML] === true);
}

export class ReactiveComponentRenderer {
  constructor(options = {}) {
    this.maxHtmlBytes = Math.max(1024, Number(options.maxHtmlBytes) || 512 * 1024);
    this.maxOperations = Math.max(100, Number(options.maxOperations) || 100_000);
    this.morph = options.morph || new MorphCoordinator({
      security: options.security || null,
      maxHtmlBytes: this.maxHtmlBytes,
      maxOperations: this.maxOperations,
      ignoreSelector: '[data-rn-ignore],[raw-ignore]',
      permanentSelector: '[data-rn-permanent],[raw-ignore]',
    });
    this.allowPlainStringTemplates = options.allowPlainStringTemplates !== false;
    this.embedded = new WeakMap();
  }

  async mount(component, output, context) {
    throwIfAborted(component.signal);
    const prepared = this.prepare(output, component.host?.ownerDocument || globalThis.document, component);
    component._unbindDirectives?.();
    component.host.replaceChildren(prepared.fragment);
    sanitizeComponentTemplate(component.host, prepared.policy);
    component._directiveDisposer = compileAll(component.host, context, context.router || null);
    component._refreshRefs();
    return component.host;
  }

  async update(component, output, context, options = {}) {
    throwIfAborted(component.signal);
    const prepared = this.prepare(output, component.host?.ownerDocument || globalThis.document, component);
    component._unbindDirectives?.();

    if (prepared.embedded === true) {
      await this._disposeEmbeddedTree(component.host, component);
      if (component.registry?.disposeTree) {
        await component.registry.disposeTree(component.host, {
          reason: 'component-embedded-render-update',
          exclude: component,
        });
      }
      component.host.replaceChildren(prepared.fragment);
      sanitizeComponentTemplate(component.host, prepared.policy);
      component._directiveDisposer = compileAll(component.host, context, context.router || null);
      component._refreshRefs();
      return {
        node: component.host,
        operations: 1,
        embedded: true,
      };
    }

    const target = component.host.cloneNode(false);
    target.appendChild(prepared.fragment);
    sanitizeComponentTemplate(target, prepared.policy);

    const removalTasks = [];
    let result;

    try {
      result = await this.morph.morph(component.host, target, {
        signal: component.signal,
        fallback: false,
        preserveScroll: options.preserveScroll !== false,
        preserveDirty: options.preserveDirty !== false,
        preserveAttributes: [
          'data-rn-component',
          'data-rn-component-id',
          'data-rn-component-state',
          'data-rn-props',
          'r-component',
          'raw-ignore',
        ],
        yieldEvery: Math.max(0, Number(options.yieldEvery) || 256),
        schedule: options.schedule || 'microtask',
        onNodeRemoved: (node) => {
          removalTasks.push(this._disposeEmbeddedTree(node, component));
          if (component.registry?.disposeTree) {
            removalTasks.push(Promise.resolve(component.registry.disposeTree(node, {
              reason: 'component-render-update',
              exclude: component,
            })));
          }
        },
      });
    } catch (error) {
      if (component.signal.aborted || component.isDisposed) throw error;
      removalTasks.push(this._disposeEmbeddedTree(component.host, component));
      if (component.registry?.disposeTree) {
        removalTasks.push(Promise.resolve(component.registry.disposeTree(component.host, {
          reason: 'component-render-fallback',
          exclude: component,
        })));
      }
      await settleRemovalTasks(removalTasks, component);
      const fallback = component.host.ownerDocument.createDocumentFragment();
      while (target.firstChild) fallback.appendChild(target.firstChild);
      component.host.replaceChildren(fallback);
      result = {
        node: component.host,
        operations: 0,
        fallback: true,
        error,
      };
    }

    await settleRemovalTasks(removalTasks, component);
    component._directiveDisposer = compileAll(component.host, context, context.router || null);
    component._refreshRefs();
    return result;
  }

  prepare(output, document, component = null) {
    if (!document || typeof document.createDocumentFragment !== 'function') {
      throw new ReactiveComponentError('A DOM document is required to render a browser component.', {
        code: 'REACTIVE_COMPONENT_DOM_UNAVAILABLE',
      });
    }

    if (output == null || output === false) {
      return {
        fragment: document.createDocumentFragment(),
        policy: Object.freeze({ allowInlineStyles: false, allowDataImages: false }),
      };
    }

    if (output?.nodeType != null) {
      const fragment = document.createDocumentFragment();
      fragment.appendChild(output);
      const policy = Object.freeze({ allowInlineStyles: false, allowDataImages: false });
      sanitizeComponentTemplate(fragment, policy);
      return { fragment, policy };
    }

    if (output?.node?.nodeType != null) {
      const fragment = document.createDocumentFragment();
      fragment.appendChild(output.node);
      const policy = Object.freeze({ allowInlineStyles: false, allowDataImages: false });
      sanitizeComponentTemplate(fragment, policy);
      return { fragment, policy };
    }

    if (typeof output?.mount === 'function') {
      if (!component) {
        throw new ReactiveComponentError('Embedded component output requires an owning ReactiveComponent.', {
          code: 'REACTIVE_COMPONENT_EMBEDDED_OWNER_REQUIRED',
        });
      }
      const placeholder = document.createElement('span');
      placeholder.style.display = 'contents';
      const record = {
        cancelled: false,
        disposer: null,
        settled: false,
      };
      this.embedded.set(placeholder, record);
      component.scope.defer(
        () => this._disposeEmbedded(placeholder, component),
        { type: 'embedded-component-output' },
      );

      queueMicrotask(async () => {
        if (record.cancelled || component.signal.aborted || component.isDisposed) return;
        try {
          placeholder.style.display = 'contents';
          const mounted = await output.mount(placeholder);
          record.disposer = normalizeEmbeddedDisposer(mounted);
          record.settled = true;
          if (record.cancelled || component.signal.aborted || component.isDisposed) {
            await this._disposeEmbedded(placeholder, component);
          }
        } catch (error) {
          record.settled = true;
          this.embedded.delete(placeholder);
          await component._handleError?.(error, { phase: 'embedded-component-mount' });
        }
      });

      const fragment = document.createDocumentFragment();
      fragment.appendChild(placeholder);
      return {
        fragment,
        embedded: true,
        policy: Object.freeze({ allowInlineStyles: false, allowDataImages: false }),
      };
    }

    const trusted = isComponentHtml(output);
    if (typeof output !== 'string' && !trusted) {
      throw new ReactiveComponentError('Component render() must return a Node, DocumentFragment, componentHtml(), string template, or null.', {
        code: 'REACTIVE_COMPONENT_RENDER_TYPE_INVALID',
        details: { type: typeof output },
      });
    }
    if (!trusted && !this.allowPlainStringTemplates) {
      throw new ReactiveComponentError('Plain string component templates are disabled. Use componentHtml() or DOM nodes.', {
        code: 'REACTIVE_COMPONENT_PLAIN_HTML_DISABLED',
      });
    }

    const html = trusted ? output.html : String(output);
    if (byteLength(html) > this.maxHtmlBytes) {
      throw new ReactiveComponentError(`Component template exceeds ${this.maxHtmlBytes} bytes.`, {
        code: 'REACTIVE_COMPONENT_TEMPLATE_TOO_LARGE',
        details: { maxHtmlBytes: this.maxHtmlBytes },
      });
    }

    const template = document.createElement('template');
    template.innerHTML = html.trim();
    sanitizeComponentTemplate(template.content, {
      allowInlineStyles: trusted && output.allowInlineStyles === true,
      allowDataImages: trusted && output.allowDataImages === true,
    });

    return {
      fragment: template.content,
      policy: Object.freeze({
        allowInlineStyles: trusted && output.allowInlineStyles === true,
        allowDataImages: trusted && output.allowDataImages === true,
      }),
    };
  }

  async dispose(component, options = {}) {
    component._unbindDirectives?.();
    await this._disposeEmbeddedTree(component.host, component);
    if (options.clear !== false) component.host?.replaceChildren?.();
  }

  async _disposeEmbeddedTree(root, component) {
    if (!root) return;
    const candidates = [root];
    root.querySelectorAll?.('*').forEach((node) => candidates.push(node));
    for (const node of candidates.reverse()) {
      await this._disposeEmbedded(node, component);
    }
  }

  async _disposeEmbedded(node, component) {
    const record = this.embedded.get(node);
    if (!record) return;
    record.cancelled = true;
    if (!record.settled) return;
    this.embedded.delete(node);
    const disposer = record.disposer;
    record.disposer = null;
    if (!disposer) return;
    try {
      await disposer();
    } catch (error) {
      await component?._handleError?.(error, { phase: 'embedded-component-dispose' });
    }
  }
}

function normalizeEmbeddedDisposer(value) {
  if (typeof value === 'function') return value;
  if (typeof value?.dispose === 'function') return () => value.dispose();
  if (typeof value?.unmount === 'function') return () => value.unmount();
  if (typeof value?.close === 'function') return () => value.close();
  return null;
}

async function settleRemovalTasks(tasks, component) {
  if (!tasks.length) return;
  const results = await Promise.allSettled(tasks.splice(0));
  for (const result of results) {
    if (result.status === 'rejected') {
      await component?._handleError?.(result.reason, { phase: 'removed-component-dispose' });
    }
  }
}

export default ReactiveComponentRenderer;
