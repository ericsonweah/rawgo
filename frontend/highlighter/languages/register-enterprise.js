'use strict';

import { tokenizeJavaScriptPlus, tokenizeTypeScript, tokenizeJsx, tokenizeTsx } from './javascript-plus.js';
import { tokenizeMarkdown } from './markdown.js';

export function registerEnterpriseLanguagePacks(target, options = {}) {
  const register = typeof target?.registerLanguage === 'function'
    ? target.registerLanguage.bind(target)
    : typeof target?.register === 'function'
      ? target.register.bind(target)
      : null;
  if (!register) throw new TypeError('Language pack registration requires a HighlighterRuntime or LanguageRegistry.');
  const duplicate = options.duplicate || 'ignore';
  register('javascript-v4', tokenizeJavaScriptPlus, { builtIn: true, workerSafe: true, version: '4.0.0', aliases: ['ecmascript-v4'], extensions: ['js', 'mjs', 'cjs'], mimeTypes: ['application/javascript', 'text/javascript'], duplicate });
  register('typescript-v4', tokenizeTypeScript, { builtIn: true, workerSafe: true, version: '4.0.0', aliases: ['ts-v4'], extensions: ['ts'], mimeTypes: ['application/typescript', 'text/typescript'], duplicate });
  register('jsx-v4', tokenizeJsx, { builtIn: true, workerSafe: true, version: '4.0.0', extensions: ['jsx'], duplicate });
  register('tsx-v4', tokenizeTsx, { builtIn: true, workerSafe: true, version: '4.0.0', extensions: ['tsx'], duplicate });
  register('markdown-v4', tokenizeMarkdown, { builtIn: true, workerSafe: true, version: '4.0.0', aliases: ['md-v4'], extensions: ['md', 'markdown'], mimeTypes: ['text/markdown'], duplicate });
  return target;
}

export default registerEnterpriseLanguagePacks;
