import test from 'node:test';
import assert from 'node:assert/strict';
import {DomSanitizer} from '../../security/DomSanitizer.js';
import {ReactiveSecurityPolicy} from '../../security/ReactiveSecurityPolicy.js';
import {TrustedHtml} from '../../security/TrustedValues.js';
test('DOM-less sanitization cannot bless executable URL or iframe markup',()=>{
 const value='<a href="javascript:alert(1)">click</a><iframe srcdoc="danger"></iframe>';
 const sanitized=new DomSanitizer().sanitize(value);assert.equal(sanitized.includes('<'),false);
 assert.equal(new ReactiveSecurityPolicy({profile:'strict'}).trustedHtml(value).toString().includes('<'),false);
});
test('DOM-less sanitizer honors explicit trusted values and injected sanitizer',()=>{
 assert.equal(new DomSanitizer().sanitize(new TrustedHtml('<b>owned</b>')),'<b>owned</b>');
 assert.equal(new DomSanitizer({sanitizeHtml:()=>'<b>clean</b>'}).sanitize('<b>dirty</b>'),'<b>clean</b>');
});
