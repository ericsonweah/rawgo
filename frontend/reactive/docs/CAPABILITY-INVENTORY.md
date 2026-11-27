# Complete module and value-export inventory

The original tree had 296 JavaScript modules. The 2026-10-02 candidate had 313; the current candidate has 323, including ten added regression test modules. No original JavaScript module was removed; no export from a successfully executed original Node import was removed. This is an inventory of retained APIs, not a claim that every API has exhaustive behavioral tests.

The runtime import/export inventory below records the 2026-10-02 execution; later readiness changes retain those runtime module paths and value exports. Added regression files are included in the tests section and run by the current native test gate.

Each runtime module was imported in a separate native Node process with network/listen guards and a watchdog. Scripts/tools/tests were parsed without evaluation here. Native Node import success does not certify DOM, storage, History or WebSocket operations. The static linked inventory in the evidence ZIP complements browser-only modules that cannot execute in Node.

Read ARCHITECTURE.md for relationships and CONTRACTS.md for errors, ownership, environments and limits. Deep module paths map to `@rawnode/reactive/<path>`; exact curated package entries should be preferred. Added global names record legacy initialization effects.

## Entry files

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `browser.js` | Import OK | AbortScope, AssetCollector, AssetDescriptor, AssetDoctor, AssetGraph, AssetManager, AssetManifest, AssetRegistry, AssetSecurityPolicy, AssetTransaction, AssetType, ComponentBuilder, ComponentDefinition, ComponentInstance, ComponentRegistry, CrossTabBus, CspPolicy, DisposableStack, DomRenderer, DomSanitizer, EnterpriseRouter, ErrorBoundary, EventReplayBuffer, ExpressionInterpreter, FontManager, FrontendApplicationInspector, FrontendLifecycleInspector, FrontendStudioRuntime, HeadManager, HookBus, HttpClient, HttpError, HydrationManifest, HydrationRuntime, ImageManager, ImportPolicy, InterceptorManager, KeepAlive, LIVE_PROTOCOL_VERSION, LeakDetector, LifecycleScope, Link, LiveActionQueue, LiveConnection, LivePatchCoordinator, LiveRuntime, LiveStateRecovery, LocalStorageDriver, LongTaskObserver, MemoryPersistenceDriver, MorphCoordinator, NavigationTransaction, OfflineQueue, OptimisticMutation, PageBuilder, PageDefinition, PersistenceManager, PluginManager, Portal, PreloadManager, RadixRouteTable, ReactiveDoctor, ReactiveError, ReactiveHealth, ReactiveMetrics, ReactiveRuntime, ReactiveSecurityPolicy, Resource, ResourceCache, ResourceOwner, RouteBuilder, RouteContext, RouteDefinition, RuntimeBuilder, RuntimeConfiguration, RuntimeErrorHandler, RuntimeRegistry, RuntimeScope, Scheduler, SchedulerLane, SchedulerTask, ScriptManager, SourceGraphDoctor, SsrRuntime, StateSanitizer, StateSerializer, StringRenderer, StyleManager, SuspenseBoundary, TraceContext, TraceSpan, TrustedHtml, TrustedModule, TrustedStyle, TrustedUrl, UrlPolicy, _installNav, _installRouteSig, applyDirectiveAttr, applyDirectivesToElement, applyDirectivesTree, asset, batch, bootPlugins, compile, compilePattern, component, componentBuilder, computed, createApp, createComponent, createContext, createEffect, createEnterpriseRouter, createLifecycle, createLiveEnvelope, createLiveRuntime, createMemo, createReactiveRuntime, createResource, createRouteContext, createRouter, createScheduler, createSignal, createWebComponentClass, customRef, decodeLiveEnvelope, default, defineBladeComponent, defineComponent, definePage, defineWebComponent, defineWebComponents, detectRuntimeCapabilities, disposeBladeView, disposeNode, domxInstrument, domxTransitions, effect, effectScope, encodeLiveEnvelope, getActiveSignalsSnapshot, getDirective, getDirectiveSchedulerPolicy, getWebComponent, graphSnapshot, hasDirective, htmlUnsafe, hydrateBladeView, hydrateComponent, hydrateIslands, hydratePage, hydrateState, hydrateWebComponents, inferType, inspect, install, installAnimate, installForms, installLegacyGlobals, installRouterLink, installSanitize, isProxy, isReactive, isReadonly, isRef, isShallow, isShallowRef, isSignal, isTrustedHtml, isTrustedModule, isTrustedStyle, isTrustedUrl, markDirty, markRaw, memo, mountEnterprise, mountLegacy, navigate, nextTick, normalizePath, onCleanup, onScopeDispose, page, parseAttrDescriptor, peek, preload, provide, proxyCollectionRefs, proxyMapRefs, proxyRefs, proxySetRefs, rbind, reactive, reactiveError, reactiveMapRefs, reactiveRefs, reactiveSetRefs, readonly, ref, registerDirective, renderToStream, renderToString, restoreSignals, rif, rifLegacy, rlink, rlist, rlistLegacy, rmodel, rmodelLegacy, ron, route, rprefetch, rshow, rshowLegacy, runDoctor, runtime, serializeState, setDirectiveSchedulerPolicy, shallowReactive, shallowReactiveRefs, shallowReadonly, shallowRef, signal, slot, ssr, startTransition, toRaw, toRef, toRefs, toValue, triggerRef, unref, unregisterDirective, untrack, use, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useParams, useQuery, useReducer, useRef, useRoute, useState, useTransition, useTransitionState, validateLiveEnvelope, watch, watchEffect, watchPostEffect, watchSyncEffect, withTransitions | DOMXPlugins, rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveDirectives, rawnodeReactiveBindings, RawNodeReactiveSSR, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `index.js` | Import OK | AbortScope, AssetCollector, AssetDescriptor, AssetDoctor, AssetGraph, AssetManager, AssetManifest, AssetRegistry, AssetSecurityPolicy, AssetTransaction, AssetType, ComponentBuilder, ComponentDefinition, ComponentInstance, ComponentRegistry, CrossTabBus, CspPolicy, DisposableStack, DomRenderer, DomSanitizer, EnterpriseRouter, ErrorBoundary, EventReplayBuffer, ExpressionInterpreter, FontManager, FrontendApplicationInspector, FrontendLifecycleInspector, FrontendStudioRuntime, HeadManager, HookBus, HttpClient, HttpError, HydrationManifest, HydrationRuntime, ImageManager, ImportPolicy, InterceptorManager, KeepAlive, LIVE_PROTOCOL_VERSION, LeakDetector, LifecycleScope, Link, LiveActionQueue, LiveConnection, LivePatchCoordinator, LiveRuntime, LiveStateRecovery, LocalStorageDriver, LongTaskObserver, MemoryPersistenceDriver, MorphCoordinator, NavigationTransaction, OfflineQueue, OptimisticMutation, PageBuilder, PageDefinition, PersistenceManager, PluginManager, Portal, PreloadManager, RadixRouteTable, ReactiveDoctor, ReactiveError, ReactiveHealth, ReactiveMetrics, ReactiveRuntime, ReactiveSecurityPolicy, Resource, ResourceCache, ResourceOwner, RouteBuilder, RouteContext, RouteDefinition, RuntimeBuilder, RuntimeConfiguration, RuntimeErrorHandler, RuntimeRegistry, RuntimeScope, Scheduler, SchedulerLane, SchedulerTask, ScriptManager, SourceGraphDoctor, SsrRuntime, StateSanitizer, StateSerializer, StringRenderer, StyleManager, SuspenseBoundary, TraceContext, TraceSpan, TrustedHtml, TrustedModule, TrustedStyle, TrustedUrl, UrlPolicy, _installNav, _installRouteSig, applyDirectiveAttr, applyDirectivesToElement, applyDirectivesTree, asset, batch, bootPlugins, compile, compilePattern, component, componentBuilder, computed, createApp, createComponent, createContext, createEffect, createEnterpriseRouter, createLifecycle, createLiveEnvelope, createLiveRuntime, createMemo, createReactiveRuntime, createResource, createRouteContext, createRouter, createScheduler, createSignal, createWebComponentClass, customRef, decodeLiveEnvelope, default, defineBladeComponent, defineComponent, definePage, defineWebComponent, defineWebComponents, detectRuntimeCapabilities, disposeBladeView, disposeNode, domxInstrument, domxTransitions, effect, effectScope, encodeLiveEnvelope, getActiveSignalsSnapshot, getDirective, getDirectiveSchedulerPolicy, getWebComponent, graphSnapshot, hasDirective, htmlUnsafe, hydrateBladeView, hydrateComponent, hydrateIslands, hydratePage, hydrateState, hydrateWebComponents, inferType, inspect, install, installAnimate, installForms, installLegacyGlobals, installRouterLink, installSanitize, isProxy, isReactive, isReadonly, isRef, isShallow, isShallowRef, isSignal, isTrustedHtml, isTrustedModule, isTrustedStyle, isTrustedUrl, markDirty, markRaw, memo, mountEnterprise, mountLegacy, navigate, nextTick, normalizePath, onCleanup, onScopeDispose, page, parseAttrDescriptor, peek, preload, provide, proxyCollectionRefs, proxyMapRefs, proxyRefs, proxySetRefs, rbind, reactive, reactiveError, reactiveMapRefs, reactiveRefs, reactiveSetRefs, readonly, ref, registerDirective, renderToStream, renderToString, restoreSignals, rif, rifLegacy, rlink, rlist, rlistLegacy, rmodel, rmodelLegacy, ron, route, rprefetch, rshow, rshowLegacy, runDoctor, runtime, serializeState, setDirectiveSchedulerPolicy, shallowReactive, shallowReactiveRefs, shallowReadonly, shallowRef, signal, slot, ssr, startTransition, toRaw, toRef, toRefs, toValue, triggerRef, unref, unregisterDirective, untrack, use, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useParams, useQuery, useReducer, useRef, useRoute, useState, useTransition, useTransitionState, validateLiveEnvelope, watch, watchEffect, watchPostEffect, watchSyncEffect, withTransitions | DOMXPlugins, rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveDirectives, rawnodeReactiveBindings, RawNodeReactiveSSR, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `server.js` | Import OK | AbortScope, AssetCollector, AssetDescriptor, AssetGraph, AssetManager, AssetManifest, AssetRegistry, AssetSecurityPolicy, AssetTransaction, AssetType, ComponentBuilder, ComponentDefinition, CrossTabBus, CspPolicy, DisposableStack, DomSanitizer, EnterpriseRouter, FontManager, HeadManager, HookBus, HttpClient, HttpError, ImageManager, ImportPolicy, InterceptorManager, LeakDetector, LifecycleScope, LocalStorageDriver, LongTaskObserver, MemoryPersistenceDriver, NavigationTransaction, OfflineQueue, OptimisticMutation, PageBuilder, PageDefinition, PersistenceManager, PluginManager, PreloadManager, RadixRouteTable, ReactiveError, ReactiveHealth, ReactiveMetrics, ReactiveRuntime, ReactiveSecurityPolicy, Resource, ResourceCache, ResourceOwner, RouteBuilder, RouteContext, RouteDefinition, RuntimeBuilder, RuntimeConfiguration, RuntimeErrorHandler, RuntimeRegistry, RuntimeScope, Scheduler, SchedulerLane, SchedulerTask, ScriptManager, SsrRuntime, StateSanitizer, StateSerializer, StyleManager, TraceContext, TraceSpan, TrustedHtml, TrustedModule, TrustedStyle, TrustedUrl, UrlPolicy, asset, batch, bootPlugins, compilePattern, componentBuilder, computed, createContext, createEffect, createEnterpriseRouter, createLifecycle, createMemo, createReactiveRuntime, createResource, createRouteContext, createScheduler, createSignal, customRef, default, defineComponent, definePage, detectRuntimeCapabilities, domxInstrument, domxTransitions, effect, effectScope, getActiveSignalsSnapshot, graphSnapshot, hydrateState, inferType, inspect, install, installAnimate, installForms, installRouterLink, installSanitize, isProxy, isReactive, isReadonly, isRef, isShallow, isShallowRef, isSignal, isTrustedHtml, isTrustedModule, isTrustedStyle, isTrustedUrl, markDirty, markRaw, memo, nextTick, normalizePath, onCleanup, onScopeDispose, page, peek, provide, proxyCollectionRefs, proxyMapRefs, proxyRefs, proxySetRefs, reactive, reactiveError, reactiveMapRefs, reactiveRefs, reactiveSetRefs, readonly, ref, renderToStream, renderToString, restoreSignals, route, runtime, serializeState, shallowReactive, shallowReactiveRefs, shallowReadonly, shallowRef, signal, startTransition, toRaw, toRef, toRefs, toValue, triggerRef, unref, untrack, use, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, useTransition, useTransitionState, watch, watchEffect, watchPostEffect, watchSyncEffect | DOMXPlugins, rawnodeReactiveEffect, __DX__, __DOMX__ |

## assets

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `assets/AssetDescriptor.js` | Import OK | AssetDescriptor, AssetType, asset, inferType | — |
| `assets/AssetGraph.js` | Import OK | AssetGraph | — |
| `assets/AssetLoaders.js` | Import OK | loadAsset | — |
| `assets/AssetManager.js` | Import OK | AssetManager, AssetTransaction | — |
| `assets/AssetManifest.js` | Import OK | AssetManifest | — |
| `assets/AssetRegistry.js` | Import OK | AssetRegistry | — |
| `assets/AssetSecurityPolicy.js` | Import OK | AssetSecurityPolicy | — |
| `assets/AssetTransaction.js` | Import OK | AssetTransaction | — |
| `assets/FontManager.js` | Import OK | FontManager | — |
| `assets/HeadManager.js` | Import OK | HeadManager | — |
| `assets/ImageManager.js` | Import OK | ImageManager | — |
| `assets/index.js` | Import OK | AssetDescriptor, AssetGraph, AssetManager, AssetManifest, AssetRegistry, AssetSecurityPolicy, AssetTransaction, AssetType, FontManager, HeadManager, ImageManager, PreloadManager, ScriptManager, StyleManager, asset, inferType | — |
| `assets/PreloadManager.js` | Import OK | PreloadManager | — |
| `assets/ScriptManager.js` | Import OK | ScriptManager | — |
| `assets/StyleManager.js` | Import OK | StyleManager | — |

## compat

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `compat/index.js` | Import OK | Link, _installNav, _installRouteSig, applyDirectiveAttr, applyDirectivesToElement, applyDirectivesTree, batch, bind, classMap, compile, compileAll, component, computed, createComponent, createContext, createEffect, createLifecycle, createMemo, createRouter, createScheduler, createSignal, createWebComponentClass, customRef, defineBladeComponent, defineSuspenseElement, defineWebComponent, defineWebComponents, disposeNode, effect, effectScope, getActiveSignalsSnapshot, getDirective, getDirectiveSchedulerPolicy, getWebComponent, graphSnapshot, h, hasDirective, html, htmlUnsafe, hydrateBladeView, hydrateIslands, hydrateWebComponents, inspect, install, installLegacyGlobals, isProxy, isReactive, isReadonly, isRef, isShallow, isShallowRef, isSignal, markDirty, markRaw, memo, mount, navigate, nextTick, onCleanup, onScopeDispose, parseAttrDescriptor, peek, preload, provide, proxyCollectionRefs, proxyMapRefs, proxyRefs, proxySetRefs, rbind, reactive, reactiveMapRefs, reactiveRefs, reactiveSetRefs, readonly, ref, registerDirective, registerPlugin, renderToString, renderWebComponentToString, restoreSignals, rif, rifLegacy, rlink, rlist, rlistLegacy, rmodel, rmodelLegacy, ron, rprefetch, rshow, rshowLegacy, runPageClientController, setDirectiveSchedulerPolicy, shallowReactive, shallowReactiveRefs, shallowReadonly, shallowRef, signal, slot, ssr, startTransition, styleMap, styleScope, toRaw, toRef, toRefs, toValue, triggerRef, unmount, unref, unregisterDirective, untrack, use, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useParams, usePlugin, useQuery, useReducer, useRef, useRoute, useState, useTransition, useTransitionState, watch, watchEffect, watchPostEffect, watchSyncEffect, withTransitions | RawNodeReactiveDirectives, rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveLiveDomAdapter, RawNodeReactive, rawnodeReactiveBindings, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveSSR |
| `compat/v1/index.js` | Import OK | Link, _installNav, _installRouteSig, applyDirectiveAttr, applyDirectivesToElement, applyDirectivesTree, batch, bind, classMap, compile, compileAll, component, computed, createComponent, createContext, createEffect, createLifecycle, createMemo, createRouter, createScheduler, createSignal, createWebComponentClass, customRef, defineBladeComponent, defineSuspenseElement, defineWebComponent, defineWebComponents, disposeNode, effect, effectScope, getActiveSignalsSnapshot, getDirective, getDirectiveSchedulerPolicy, getWebComponent, graphSnapshot, h, hasDirective, html, htmlUnsafe, hydrateBladeView, hydrateIslands, hydrateWebComponents, inspect, install, isProxy, isReactive, isReadonly, isRef, isShallow, isShallowRef, isSignal, markDirty, markRaw, memo, mount, navigate, nextTick, onCleanup, onScopeDispose, parseAttrDescriptor, peek, preload, provide, proxyCollectionRefs, proxyMapRefs, proxyRefs, proxySetRefs, rbind, reactive, reactiveMapRefs, reactiveRefs, reactiveSetRefs, readonly, ref, registerDirective, registerPlugin, renderToString, renderWebComponentToString, restoreSignals, rif, rifLegacy, rlink, rlist, rlistLegacy, rmodel, rmodelLegacy, ron, rprefetch, rshow, rshowLegacy, runPageClientController, setDirectiveSchedulerPolicy, shallowReactive, shallowReactiveRefs, shallowReadonly, shallowRef, signal, slot, ssr, startTransition, styleMap, styleScope, toRaw, toRef, toRefs, toValue, triggerRef, unmount, unref, unregisterDirective, untrack, use, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useParams, usePlugin, useQuery, useReducer, useRef, useRoute, useState, useTransition, useTransitionState, watch, watchEffect, watchPostEffect, watchSyncEffect, withTransitions | RawNodeReactiveDirectives, rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveLiveDomAdapter, RawNodeReactive, rawnodeReactiveBindings, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveSSR |
| `compat/v1/installLegacyGlobals.js` | Import OK | default, installLegacyGlobals | RawNodeReactiveDirectives, rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveLiveDomAdapter, RawNodeReactive, rawnodeReactiveBindings, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveSSR |

## compiler

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `compiler/Compiler.js` | Import OK | Compiler | — |

## component

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `component/client/boot.js` | Import OK | bootReactiveComponents, default, reactiveComponentBootState, stopReactiveComponents | rawnodeReactiveEffect, __DX__, __DOMX__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `component/client/defineComponent.js` | Import OK | default, defineClientComponent, defineComponent, defineReactiveComponent | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `component/client/index.js` | Import OK | BLOCKED_COMPONENT_KEYS, ReactiveComponent, ReactiveComponentActionError, ReactiveComponentError, ReactiveComponentLifecycleError, ReactiveComponentMetrics, ReactiveComponentRegistry, ReactiveComponentRenderer, ReactiveComponentSecurityError, ReactiveComponentStateError, assertActionName, bootReactiveComponents, componentHtml, defineClientComponent, defineComponent, defineReactiveComponent, getReactiveComponentRegistry, isComponentHtml, isReactiveComponentClass, normalizeActionDefinitions, normalizeComponentKey, parseComponentProps, reactiveComponentBootState, reactiveComponents, redactComponentState, safeStringify, sanitizeComponentTemplate, sanitizeComponentValue, stopReactiveComponents | rawnodeReactiveEffect, __DX__, __DOMX__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `component/client/ReactiveComponent.js` | Import OK | ReactiveComponent, default, isReactiveComponentClass | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `component/client/ReactiveComponentError.js` | Import OK | ReactiveComponentActionError, ReactiveComponentError, ReactiveComponentLifecycleError, ReactiveComponentStateError | — |
| `component/client/ReactiveComponentMetrics.js` | Import OK | ReactiveComponentMetrics, default | — |
| `component/client/ReactiveComponentRegistry.js` | Import OK | ReactiveComponentRegistry, default, getReactiveComponentRegistry, reactiveComponents | rawnodeReactiveEffect, __DX__, __DOMX__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `component/client/ReactiveComponentRenderer.js` | Import OK | ReactiveComponentRenderer, componentHtml, default, isComponentHtml | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `component/client/security.js` | Import OK | BLOCKED_COMPONENT_KEYS, ReactiveComponentSecurityError, assertActionName, normalizeActionDefinitions, normalizeComponentKey, parseComponentProps, redactComponentState, safeStringify, sanitizeComponentTemplate, sanitizeComponentValue | — |
| `component/component.js` | Import OK | batch, bind, classMap, compileAll, component, computed, createComponent, createWebComponentClass, default, defineBladeComponent, defineSuspenseElement, defineWebComponent, defineWebComponents, effect, getWebComponent, h, html, hydrateWebComponents, mount, onCleanup, registerPlugin, renderToString, renderWebComponentToString, signal, slot, styleMap, styleScope, unmount, usePlugin | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveLiveDomAdapter, RawNodeReactive, rawnodeReactiveBindings, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveSSR |
| `component/createComponent.js` | Import OK | component, createApp, createComponent | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive |
| `component/index.js` | Import OK | BLOCKED_COMPONENT_KEYS, ReactiveComponent, ReactiveComponentActionError, ReactiveComponentError, ReactiveComponentLifecycleError, ReactiveComponentMetrics, ReactiveComponentRegistry, ReactiveComponentRenderer, ReactiveComponentSecurityError, ReactiveComponentStateError, assertActionName, bootReactiveComponents, component, componentHtml, createComponent, createWebComponentClass, default, defineBladeComponent, defineClientComponent, defineComponent, defineReactiveComponent, defineWebComponent, defineWebComponents, getReactiveComponentRegistry, getWebComponent, html, hydrateWebComponents, isComponentHtml, isReactiveComponentClass, mount, normalizeActionDefinitions, normalizeComponentKey, parseComponentProps, reactiveComponentBootState, reactiveComponents, redactComponentState, safeStringify, sanitizeComponentTemplate, sanitizeComponentValue, slot, stopReactiveComponents | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `component/mount.js` | Import OK | mount, setMountScheduler, unmount | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, rawnodeReactiveBindings, RawNodeReactive |
| `component/plugins.js` | Import OK | DirectivePlugin, LoggerPlugin, PresencePlugin, SSRHeadPlugin, TimeSlicePlugin, _callPlugins, configurePluginScheduler, disable, enable, getInstalledPlugins, getPluginDiagnostics, register, unregister, use, useComponentPlugin, withPlugins | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `component/ssr.js` | Import OK | hydrate, renderToStream, renderToString, renderWebComponentToString | RawNodeReactiveSSR |
| `component/styleScope.js` | Import OK | applyScoped, collectCriticalCSS, hydrateCriticalCSS, installStyleScopeDirective, processScopedStyles, styleScope, useStyleScopePlugin | — |
| `component/webComponent.js` | Import OK | createWebComponentClass, defineBladeComponent, defineSuspenseElement, defineWebComponent, defineWebComponents, getWebComponent, hydrateWebComponents | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, __RAWNODE_WEB_COMPONENTS__ |

## components

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `components/ComponentBuilder.js` | Import OK | ComponentBuilder, componentBuilder, defineComponent | — |
| `components/ComponentDefinition.js` | Import OK | ComponentDefinition | — |
| `components/ComponentInstance.js` | Import OK | ComponentInstance | — |
| `components/ComponentRegistry.js` | Import OK | ComponentRegistry | — |
| `components/defineComponent.js` | Import OK | ComponentBuilder, componentBuilder, defineComponent | — |
| `components/ErrorBoundary.js` | Import OK | ErrorBoundary | — |
| `components/index.js` | Import OK | ComponentBuilder, ComponentDefinition, ComponentInstance, ComponentRegistry, ErrorBoundary, KeepAlive, Portal, SuspenseBoundary, componentBuilder, createApp, createComponent, createWebComponentClass, defineBladeComponent, defineComponent, defineWebComponent, defineWebComponents, getWebComponent, hydrateWebComponents, mountEnterprise, mountLegacy, slot | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `components/KeepAlive.js` | Import OK | KeepAlive | — |
| `components/Portal.js` | Import OK | Portal | — |
| `components/SuspenseBoundary.js` | Import OK | SuspenseBoundary | — |

## core

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `core/Controller.js` | Import OK | Controller, ControllerError, ControllerTimeoutError, default | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `core/devDashboard.js` | Import OK | mountDevDashboard | — |
| `core/DevTools.js` | Import OK | DevTools | — |
| `core/Engine.js` | Import OK | VanillaBlade | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `core/index.js` | Import OK | AsyncCleanupStack, BLOCKED_KEYS, CircuitOpenError, Controller, ControllerError, ControllerTimeoutError, DevTools, EncryptedVault, GlobalStore, HTTPClient, HTTPError, HTTP_META, HttpError, LegacyVanillaBlade, LruMap, Model, ModelNotFoundError, ModelQuery, ModelValidationError, NavigationAbortedError, NavigationCancelledError, RadixRouter, RawSocket, RemoteSnapshotSync, Route, RouteConfigurationError, Router, RouterError, StoreError, StoreParamError, StyleScoper, VanillaBlade, WebSocketClient, abortError, appendQuery, byteLength, cloneStructured, composeAbortSignals, cooperativeYield, createClient, createEffect, createId, createLegacyStore, createMemo, createPersistedSignal, createResource, createRouter, createSignal, createSocket, createStore, deepEqual, deepFreeze, html, isPlainObject, isPromiseLike, loadView, mergeSafe, mountDevDashboard, normalizeClientViewName, normalizeMethod, normalizePath, normalizeViewName, nowMs, onCleanup, onMount, onceAsync, queryObject, reconcile, renderToString, safeDecode, safeObject, splitPath, store, throwIfAborted, view, withDeadline | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive, RawNodeReactiveLiveDomAdapter, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `core/Model.js` | Import OK | HTTP_META, HttpError, Model, ModelNotFoundError, ModelQuery, ModelValidationError, default | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `core/mvc.js` | Import OK | AsyncCleanupStack, BLOCKED_KEYS, Controller, ControllerError, ControllerTimeoutError, EncryptedVault, GlobalStore, HTTP_META, HttpError, LruMap, Model, ModelNotFoundError, ModelQuery, ModelValidationError, NavigationAbortedError, NavigationCancelledError, RadixRouter, RemoteSnapshotSync, Route, RouteConfigurationError, Router, RouterError, StoreError, StoreParamError, abortError, appendQuery, byteLength, cloneStructured, composeAbortSignals, cooperativeYield, createId, createStore, deepEqual, deepFreeze, isPlainObject, isPromiseLike, mergeSafe, normalizeMethod, normalizePath, normalizeViewName, nowMs, onceAsync, queryObject, safeDecode, safeObject, splitPath, store, throwIfAborted, withDeadline | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `core/MvcSupport.js` | Import OK | AsyncCleanupStack, BLOCKED_KEYS, LruMap, abortError, appendQuery, byteLength, cloneStructured, composeAbortSignals, cooperativeYield, createId, deepEqual, deepFreeze, isPlainObject, isPromiseLike, mergeSafe, normalizeMethod, normalizePath, normalizeViewName, nowMs, onceAsync, queryObject, safeDecode, safeObject, splitPath, throwIfAborted, withDeadline | — |
| `core/RadixRouter.js` | Import OK | RadixRouter, default | — |
| `core/Route.js` | Import OK | Route, RouteConfigurationError, default | — |
| `core/Router.js` | Import OK | NavigationAbortedError, NavigationCancelledError, Router, RouterError, default | — |
| `core/Store.js` | Import OK | EncryptedVault, GlobalStore, RemoteSnapshotSync, StoreError, StoreParamError, createStore, default, store | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `core/StyleScoper.js` | Import OK | StyleScoper | — |
| `core/VanillaBlade.js` | Import OK | VanillaBlade | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `core/View.js` | Import OK | CircuitOpenError, HTTPClient, HTTPError, RawSocket, WebSocketClient, createClient, createEffect, createMemo, createPersistedSignal, createResource, createRouter, createSignal, createSocket, createStore, html, onCleanup, onMount, reconcile, renderToString, view | — |
| `core/ViewLoader.js` | Import OK | loadView, normalizeViewName | — |

## data

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `data/CrossTabBus.js` | Import OK | CrossTabBus | — |
| `data/HttpClient.js` | Import OK | HttpClient, HttpError | — |
| `data/index.js` | Import OK | CrossTabBus, HttpClient, HttpError, InterceptorManager, LocalStorageDriver, MemoryPersistenceDriver, OfflineQueue, OptimisticMutation, PersistenceManager, Resource, ResourceCache, createResource | — |
| `data/InterceptorManager.js` | Import OK | InterceptorManager | — |
| `data/OfflineQueue.js` | Import OK | OfflineQueue | — |
| `data/OptimisticMutation.js` | Import OK | OptimisticMutation | — |
| `data/PersistenceManager.js` | Import OK | LocalStorageDriver, MemoryPersistenceDriver, PersistenceManager | — |
| `data/Resource.js` | Import OK | Resource, createResource | — |
| `data/ResourceCache.js` | Import OK | ResourceCache | — |

## diagnostics

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `diagnostics/AssetDoctor.js` | Import OK | AssetDoctor | — |
| `diagnostics/index.js` | Import OK | AssetDoctor, ReactiveDoctor, SourceGraphDoctor, runDoctor | — |
| `diagnostics/ReactiveDoctor.js` | Import OK | ReactiveDoctor, runDoctor | — |
| `diagnostics/SourceGraphDoctor.js` | Import OK | SourceGraphDoctor | — |

## directives

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `directives/compile-all.js` | Import OK | compileAll, default, rif, rlist, rmodel, rshow | RawNodeReactiveDirectives, rawnodeReactiveEffect |
| `directives/directives-animate.js` | Import OK | ranimate | — |
| `directives/directives-extra.js` | Import OK | compileExtra, rdefer, rhotkey, ridle, rintersect, rportal, rresize, rscroll, rsuspense, rtransition, trackDispose | — |
| `directives/directives-on-bind.js` | Import OK | compileOnBind, disposeOnBind, rbind, registerBinder, registerEventModifier, ron, setEventDelegationRoot, setNonBlockingMode | rawnodeReactiveEffect |
| `directives/directives.js` | Import OK | applyDirectiveAttr, applyDirectivesToElement, applyDirectivesTree, compile, disposeNode, getDirective, getDirectiveSchedulerPolicy, hasDirective, htmlUnsafe, parseAttrDescriptor, rbind, registerDirective, rif, rifLegacy, rlink, rlist, rlistLegacy, rmodel, rmodelLegacy, ron, rprefetch, rshow, rshowLegacy, setDirectiveSchedulerPolicy, unregisterDirective | RawNodeReactiveDirectives |

## dist

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `dist/rawnode.js` | Import OK | CircuitOpenError, HTTPClient, HTTPError, RawSocket, WebSocketClient, createClient, createEffect, createMemo, createPersistedSignal, createResource, createRouter, createSignal, createSocket, createStore, html, onCleanup, onMount, reconcile, renderToString, view | — |

## hydration

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `hydration/EventReplayBuffer.js` | Import OK | EventReplayBuffer | — |
| `hydration/HydrationManifest.js` | Import OK | HydrationManifest | — |
| `hydration/HydrationRuntime.js` | Import OK | HydrationRuntime, hydrateComponent, hydrateIslands, hydratePage | — |
| `hydration/index.js` | Import OK | EventReplayBuffer, HydrationManifest, HydrationRuntime, hydrateComponent, hydrateIslands, hydratePage | — |

## internal

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `internal/EventBus.js` | Import OK | EventBus, default | — |
| `internal/utils.js` | Import OK | BLOCKED_KEYS, abortError, byteLength, cloneStructured, composeAbortSignals, createId, deepFreeze, deepMerge, deferred, isPlainObject, normalizeUrl, now, once, redact, sleep, stableStringify, throwIfAborted, toArray, withTimeout | — |

## isomorphic

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `isomorphic/client/boot.js` | Import OK | boot, close | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveDirectives, Symbol(RawNodeReactive.ReactiveComponentRegistry) |
| `isomorphic/hydrateBladeView.js` | Import OK | disposeBladeView, ensureViewRuntimeLoaded, getPageMeta, hydrateBladeView, hydrateIslands, runPageClientController | RawNodeReactiveDirectives, rawnodeReactiveEffect |
| `isomorphic/server/createBladeSsrRenderer.js` | Import OK | createBladeSsrRenderer | rawnodeReactiveEffect, __DX__, __DOMX__ |

## libs

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `libs/bindings.js` | Import OK | aria, attr, bind, classMap, dataset, postMeasure, prop, registerBinder, setBindingScheduler, styleMap, text, useBindingsPlugin | rawnodeReactiveEffect, __DX__, __DOMX__, rawnodeReactiveBindings |
| `libs/cache-observer.js` | Import OK | createCacheObserver, createObserverBus | rawnodeReactiveEffect |
| `libs/cache.js` | Import OK | compactIDB, configureDefaultCache, configureIDBScheduler, configureScheduler, createCache, createCacheObserver, createIDBDriver, createObserverBus, createOfflineQueue, createReactiveMap, createResource, dehydrate, emit, estimateIDBUsage, exportIDBSnapshot, get, getDefaultCache, getPolicy, hydrate, idbPersistence, importIDBSnapshot, invalidate, invalidateMany, invalidateTag, listIDBKeys, mutate, off, on, onIDBBroadcast, prefetch, registerCrossTabAdapter, registerPersistenceAdapter, rehydrate, resource, set, setPolicy, snapshot, subscribe, sweepExpired, tag, untag, useCachePlugin, useResourcePlugin, withNamespace | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `libs/compile-all.js` | Import OK | compileAll, default, rif, rlist, rmodel, rshow | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `libs/core.js` | Import OK | h, mount, mountChunked, mountChunkedSync, mountChunkedSyncReverse, useDOM | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `libs/create-cache.js` | Import OK | createCache, default | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `libs/css.js` | Import OK | css, default | rawnodeReactiveEffect, RawNodeReactiveCSS |
| `libs/defer-dom.js` | Import OK | default, deferDOM, deferMorph, getDeferDomPolicy, setDeferDomPolicy, useDeferDomHook | — |
| `libs/directives-animate.js` | Import OK | ranimate | — |
| `libs/directives-extra.js` | Import OK | rdefer, rhotkey, ridle, rintersect, rportal, rresize, rscroll, rsuspense, rtransition | — |
| `libs/directives-on-bind.js` | Import OK | compileOnBind, disposeOnBind, rbind, registerBinder, registerEventModifier, ron, setEventDelegationRoot, setNonBlockingMode | — |
| `libs/directives.js` | Import OK | applyDirectiveAttr, applyDirectivesTree, compile, disposeNode, getDirective, getDirectiveSchedulerPolicy, hasDirective, htmlUnsafe, parseAttrDescriptor, rbind, registerDirective, rif, rifLegacy, rlink, rlist, rlistLegacy, rmodel, rmodelLegacy, ron, rprefetch, rshow, rshowLegacy, setDirectiveSchedulerPolicy, unregisterDirective | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `libs/dom.js` | Import OK | default, rawnodelivedom | — |
| `libs/domx.js` | Import OK | $, DomX, configureDomxAutoDispose, configureDomxPipeline, configureDomxScheduler, default, directivePhase, domx, emit, flushDomxPipeline, measure, mutate, off, on, use | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `libs/effect-shim.js` | Import OK | batch, computed, configureScheduler, deferEffects, effect, enableDebugOverlay, flush, getGraphSnapshot, isSignal, memo, onCleanup, onError, peek, signal, subscribe, untrack, use | rawnodeReactiveEffect |
| `libs/forms.js` | Import OK | installForms | rawnodeReactiveEffect |
| `libs/helpers.js` | Import OK | LRU, Ring, assert, camelToKebab, deepMergeShallowLeaf, default, delegate, escapeAttr, escapeHtml, getHelpersPolicy, hasDoc, idle, isElement, isNode, isPromise, isSignal, kebabToCamel, measure, memoWeak, microtask, nextFrame, noop, now, off, on, once, qs, qsa, raf, safeUrl, setHelpersPolicy, shallowMerge, sleep, stableStringify, timeSlice, timeSliceFallback, trimNullish, wait, withBudget | — |
| `libs/html.js` | Import OK | h, html, htmlUnsafe, hydrate, renderInto | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML |
| `libs/index.js` | Import OK | compactIDB, configureDefaultCache, configureIDBScheduler, configureScheduler, createCache, createCacheObserver, createIDBDriver, createObserverBus, createOfflineQueue, createReactiveMap, createResource, dehydrate, emit, estimateIDBUsage, exportIDBSnapshot, get, getDefaultCache, getPolicy, hydrate, idbPersistence, importIDBSnapshot, invalidate, invalidateMany, invalidateTag, listIDBKeys, mutate, off, on, onIDBBroadcast, prefetch, registerCrossTabAdapter, registerPersistenceAdapter, resource, set, setPolicy, snapshot, subscribe, sweepExpired, tag, untag, useCachePlugin, withNamespace | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `libs/inline-component-runtime.js` | Import OK | component, defineComponent, mountInline | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveInline |
| `libs/live-component.js` | Import OK | ClientLiveComponent, createLiveComponent | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RAWNODE_LIVE_CONFIG |
| `libs/live-sync-cache.js` | Import OK | attachLiveSyncedCache | — |
| `libs/live/applyDomPatch.js` | Import OK | applyDomPatch | — |
| `libs/live/index.js` | Import OK | liveBus, startLiveRuntime, stopLiveRuntime | — |
| `libs/live/live-runtime.js` | Import OK | assertLiveTransport, startLiveRuntime, stopLiveRuntime | — |
| `libs/live/LiveBus.js` | Import OK | LiveBus, default, liveBus | — |
| `libs/live/transports/index.js` | Import OK | Transports, registerHttpClient, registerLiveTransport | — |
| `libs/liveDomAdapter.js` | Import OK | createLiveDomAdapter, default, liveDomAdapter | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter |
| `libs/metricsPlugin.js` | Import OK | metricsPlugin | — |
| `libs/morph-defer.js` | Import OK | morphDefer, morphDeferLIS, morphDeferLISAsync | rawnodeReactiveEffect |
| `libs/offline-queue.js` | Import OK | createOfflineQueue | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `libs/persistence‑idb.js` | Import OK | __test, compactIDB, configureIDBScheduler, createIDBDriver, default, estimateIDBUsage, exportIDBSnapshot, idbPersistence, importIDBSnapshot, listIDBKeys, onIDBBroadcast, sweepExpired | — |
| `libs/persistenceidb.js` | Import OK | __test, compactIDB, configureIDBScheduler, createIDBDriver, default, estimateIDBUsage, exportIDBSnapshot, idbPersistence, importIDBSnapshot, listIDBKeys, onIDBBroadcast, sweepExpired | — |
| `libs/profile.js` | Import OK | Profiler, enableOverlay, getSnapshot, mark, now, onSample, setBudgets, span, startProfiling, stopProfiling, useProfilerPlugin, withSpan | — |
| `libs/profiler-new.js` | Import OK | profiler | — |
| `libs/raw-fetch.js` | Import OK | CircuitOpenError, HTTPClient, HTTPError, WebSocketClient, createPersistedStore, createStore, default | — |
| `libs/raw-socket-client.js` | Import OK | ACK_EVENT, RAW_SOCKET_CLIENT_VERSION, RAW_SOCKET_STATE, RawSocketClient, connect, default, io | — |
| `libs/rawnode-live-bootstrapper.js` | ReferenceError: window is not defined | — | — |
| `libs/rawnode-live-factory.js` | Import OK | createLiveFactory, setMorphOptions, setSchedulePolicy, withPlugins | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, rawnodeReactiveBindings, RawNodeReactiveLive, rawnodelive |
| `libs/rawnode-live-lazy-loader.js` | Import OK | createLazyLoader | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeLazy |
| `libs/rawnode-live-lis-variant.js` | Import OK | rawnodelivedomLIS, rawnodelivedomLISAsync, utils, version | rawnodelivedomLIS, rawnodelivedomLISAsync, rawnodelivedomLISUtils, rawnodelivedomLISVersion |
| `libs/rawnode-websocket-client.js` | Import OK | default | — |
| `libs/rawnode.js` | Import OK | CircuitOpenError, HTTPClient, HTTPError, RawNodeLive, RawSocket, WebSocketClient, createClient, createEffect, createMemo, createPersistedSignal, createResource, createRouter, createSignal, createSocket, createStore, default, html, onCleanup, onMount, reconcile, renderToString, view | — |
| `libs/reactive-map.js` | Import OK | createReactiveMap, default, resource | — |
| `libs/reactivity.js` | Import OK | batch, computed, createContext, createEffect, createLifecycle, createMemo, createScheduler, createSignal, customRef, effect, effectScope, getActiveSignalsSnapshot, graphSnapshot, inspect, install, isProxy, isReactive, isReadonly, isRef, isShallow, isShallowRef, isSignal, markDirty, markRaw, memo, nextTick, onCleanup, onScopeDispose, peek, provide, proxyCollectionRefs, proxyMapRefs, proxyRefs, proxySetRefs, reactive, reactiveMapRefs, reactiveRefs, reactiveSetRefs, readonly, ref, restoreSignals, shallowReactive, shallowReactiveRefs, shallowReadonly, shallowRef, signal, startTransition, toRaw, toRef, toRefs, toValue, triggerRef, unref, untrack, use, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, useTransition, useTransitionState, watch, watchEffect, watchPostEffect, watchSyncEffect | — |
| `libs/resource.js` | Import OK | dehydrate, rehydrate, resource, useResourcePlugin | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `libs/socket.js` | Import OK | closeSocket, configureSocket, createWSClient, getSocketClient, io, socket | — |
| `libs/storage.js` | Import OK | __test, compactIDB, configureIDBScheduler, createIDBDriver, default, estimateIDBUsage, exportIDBSnapshot, idbPersistence, importIDBSnapshot, listIDBKeys, onIDBBroadcast, sweepExpired | — |
| `libs/utils/active-class.js` | Import OK | asClass | rawnodeReactiveEffect |
| `libs/utils/defer-dom.js` | Import OK | default, deferDOM, deferMorph, getDeferDomPolicy, setDeferDomPolicy, useDeferDomHook | rawnodeDeferDom |
| `libs/utils/index.js` | Import OK | $, $$, __getDomxPrototype, configureDomxScheduler, extendDomx, installDXPlugin | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `libs/utils/inline-component-runtime.js` | Import OK | component, defineComponent, mountInline | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveInline |
| `libs/utils/morph-defer.js` | Import OK | morphDefer, morphDeferLIS, morphDeferLISAsync | rawnodeReactiveEffect |
| `libs/utils/profile.js` | Import OK | Profiler, enableOverlay, getSnapshot, mark, now, onSample, setBudgets, span, startProfiling, stopProfiling, useProfilerPlugin, withSpan | — |
| `libs/utils/raw-fetch.js` | Import OK | CircuitOpenError, HTTPClient, HTTPError, WebSocketClient, createClient, default | RawFetch |
| `libs/with-transitions.js` | Import OK | attachPageTransitions, withTransitions | — |
| `libs/ws/ALOPlugin.js` | Import OK | ALOPlugin | — |
| `libs/ws/applyDomPatch.js` | Import OK | applyDomPatch | — |
| `libs/ws/client.js` | Import OK | createWSClient, createWSClientasdfdsaf | — |
| `libs/ws/constants.js` | Import OK | PACKET_ACK, PACKET_CLOSE, PACKET_EVENT, PACKET_MESSAGE, PACKET_OPEN, PACKET_PING, PACKET_PONG | — |
| `libs/ws/decoder.js` | Import OK | decode | — |
| `libs/ws/encoder.js` | Import OK | encode | — |
| `libs/ws/index.js` | Import OK | ALOPlugin, AckTrackerPlugin, OfflinePlugin, PACKET_ACK, PACKET_CLOSE, PACKET_EVENT, PACKET_MESSAGE, PACKET_OPEN, PACKET_PING, PACKET_PONG, QoSManager, RawSocketCore, applyDomPatch, createWSClient, createWSClientasdfdsaf, decode, encode | — |
| `libs/ws/plugins/OfflinePlugin.js` | Import OK | OfflinePlugin | — |
| `libs/ws/qos/plugins/AckTrackerPlugin.js` | Import OK | AckTrackerPlugin | — |
| `libs/ws/qos/plugins/ALOPlugin.js` | Import OK | ALOPlugin | — |
| `libs/ws/qos/plugins/OfflinePlugin.js` | Import OK | OfflinePlugin | — |
| `libs/ws/qos/QoSManager.js` | Import OK | QoSManager | — |
| `libs/ws/QoSManager.js` | Import OK | QoSManager | — |
| `libs/ws/RawSocketCore.js` | Import OK | RawSocketCore | — |

## lifecycle

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `lifecycle/AbortScope.js` | Import OK | AbortScope | — |
| `lifecycle/DisposableStack.js` | Import OK | DisposableStack, default | — |
| `lifecycle/index.js` | Import OK | AbortScope, DisposableStack, LifecycleScope, ResourceOwner, RuntimeScope | — |
| `lifecycle/RuntimeScope.js` | Import OK | RuntimeScope, default | — |

## live

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `live/defer-dom.js` | Import OK | default, deferDOM, deferMorph, getDeferDomPolicy, setDeferDomPolicy, useDeferDomHook | rawnodeDeferDom |
| `live/index.js` | Import OK | LIVE_PROTOCOL_VERSION, LiveActionQueue, LiveConnection, LivePatchCoordinator, LiveRuntime, LiveStateRecovery, createLiveEnvelope, createLiveRuntime, decodeLiveEnvelope, encodeLiveEnvelope, validateLiveEnvelope | — |
| `live/live-component.js` | Import OK | ClientLiveComponent, createLiveComponent | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactiveDirectives, RAWNODE_LIVE_CONFIG |
| `live/LiveActionQueue.js` | Import OK | LiveActionQueue | — |
| `live/LiveClientBridge.js` | Import OK | LiveClientBridge, default, getLiveClientBridgeHub | — |
| `live/LiveClientComponent.js` | Import OK | LiveClientComponent, default | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `live/LiveConnection.js` | Import OK | LiveConnection | — |
| `live/LivePatchCoordinator.js` | Import OK | LivePatchCoordinator | — |
| `live/LiveProtocol.js` | Import OK | LIVE_PROTOCOL_VERSION, createLiveEnvelope, decodeLiveEnvelope, encodeLiveEnvelope, validateLiveEnvelope | — |
| `live/LiveRuntime.js` | Import OK | LiveRuntime, createLiveRuntime | — |
| `live/LiveStateRecovery.js` | Import OK | LiveStateRecovery | — |
| `live/rawnode-live-bootstrapper.js` | ReferenceError: window is not defined | — | — |
| `live/rawnode-live-dom.js` | ReferenceError: self is not defined | — | — |
| `live/rawnode-live-factory.js` | Import OK | createLiveFactory, setMorphOptions, setSchedulePolicy, withPlugins | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactiveDirectives, rawnodeReactiveBindings, RawNodeReactiveLive, rawnodelive |
| `live/rawnode-live-lazy-loader.js` | Import OK | createLazyLoader | RawNodeReactiveDirectives, rawnodeReactiveEffect, rawnodeDeferDom, RawNodeLazy |
| `live/rawnode-live-lis-variant.js` | Import OK | — | rawnodelivedomLIS, rawnodelivedomLISAsync, rawnodelivedomLISUtils, rawnodelivedomLISVersion |
| `live/rawnode-websocket-client.iife.js` | Import OK | — | RawSocketClient |

## observability

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `observability/index.js` | Import OK | LeakDetector, LongTaskObserver, ReactiveHealth, ReactiveMetrics, TraceContext, TraceSpan | — |
| `observability/LeakDetector.js` | Import OK | LeakDetector | — |
| `observability/LongTaskObserver.js` | Import OK | LongTaskObserver | — |
| `observability/ReactiveHealth.js` | Import OK | ReactiveHealth | — |
| `observability/ReactiveMetrics.js` | Import OK | ReactiveMetrics | — |
| `observability/TraceContext.js` | Import OK | TraceContext, TraceSpan | — |

## pages

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `pages/index.js` | Import OK | PageBuilder, PageDefinition, definePage, page | — |
| `pages/PageBuilder.js` | Import OK | PageBuilder, definePage, page | — |
| `pages/PageDefinition.js` | Import OK | PageDefinition | — |

## parser

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `parser/index.js` | Import OK | Lexer, Parser, Token, TokenType | — |
| `parser/Lexer.js` | Import OK | Lexer | — |
| `parser/Parser.js` | Import OK | Parser | — |
| `parser/Token.js` | Import OK | Token, TokenType | — |

## plugins

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `plugins/animate.js` | Import OK | installAnimate | — |
| `plugins/forms.js` | Import OK | installForms | — |
| `plugins/HookBus.js` | Import OK | HookBus | — |
| `plugins/index.js` | Import OK | HookBus, PluginManager, bootPlugins, domxInstrument, domxTransitions, installAnimate, installForms, installRouterLink, installSanitize | DOMXPlugins, rawnodeReactiveEffect, __DX__, __DOMX__ |
| `plugins/install-animate-counter.js` | Import OK | installAnimateCounter | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `plugins/instrument.js` | Import OK | domxInstrument | DOMXPlugins |
| `plugins/PluginManager.js` | Import OK | PluginManager | — |
| `plugins/router-link.js` | Import OK | installRouterLink | — |
| `plugins/sanitize.js` | Import OK | installSanitize | — |
| `plugins/transitions.js` | Import OK | domxTransitions | DOMXPlugins |

## providers

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `providers/RouteServiceProvider.js` | Import OK | Router, default, router | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveLiveDomAdapter, RawNodeReactive, RawNodeReactiveHTML, __RAWNODE_WEB_COMPONENTS__, RawNodeReactiveDirectives, Symbol(RawNodeReactive.ReactiveComponentRegistry) |

## renderer

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `renderer/view.js` | Import OK | CircuitOpenError, HTTPClient, HTTPError, RawSocket, WebSocketClient, createClient, createEffect, createMemo, createPersistedSignal, createResource, createRouter, createSignal, createSocket, createStore, html, onCleanup, onMount, reconcile, renderToString, view | — |

## rendering

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `rendering/DomRenderer.js` | Import OK | DomRenderer | — |
| `rendering/ExpressionInterpreter.js` | Import OK | ExpressionInterpreter | — |
| `rendering/index.js` | Import OK | DomRenderer, ExpressionInterpreter, MorphCoordinator, StringRenderer | — |
| `rendering/MorphCoordinator.js` | Import OK | MorphCoordinator | — |
| `rendering/StringRenderer.js` | Import OK | StringRenderer | — |

## router

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `router/active-link.js` | Import OK | asClass, makeNavLink, makeNavList, makeNavSections, useActive | rawnodeReactiveEffect |
| `router/createRouter.js` | Import OK | createRouter, getRouterSnapshot, restoreRouterState | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `router/enterprise.js` | Import OK | EnterpriseRouter, NavigationTransaction, RadixRouteTable, RouteBuilder, RouteContext, RouteDefinition, compilePattern, createEnterpriseRouter, createRouteContext, normalizePath, route | — |
| `router/EnterpriseRouter.js` | Import OK | EnterpriseRouter, createEnterpriseRouter | — |
| `router/guards.js` | Import OK | createGuards | — |
| `router/history.js` | Import OK | _installNav, _installRouteSig, createHistory, navigate, preload | — |
| `router/index.js` | Import OK | EnterpriseRouter, Link, NavigationTransaction, RadixRouteTable, RouteBuilder, RouteContext, RouteDefinition, _installNav, _installRouteSig, asClass, attachPageTransitions, buildRecords, chainFrom, compilePattern, createEnterpriseRouter, createHistory, createPrefetch, createRouteContext, createRouter, getRouterSnapshot, hydrate, makeNavLink, makeNavList, makeNavSections, makeNavSectionsWithFilter, matchOne, navigate, normalizeBase, normalizePath, prefetchHydrate, preload, resetNavSectionBaselines, restoreRouterState, route, sameChain, serializeInitialMatch, ssr, useParams, useQuery, useRoute, withPersistedOpen, withTransitions | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `router/link.js` | Import OK | Link | — |
| `router/matcher.js` | Import OK | buildRecords, chainFrom, matchOne, normalizeBase, sameChain | — |
| `router/nav-sections-extras.js` | Import OK | makeNavSectionsWithFilter, resetNavSectionBaselines, withPersistedOpen | rawnodeReactiveEffect |
| `router/NavigationTransaction.js` | Import OK | NavigationTransaction | — |
| `router/prefetch-hydrate.js` | Import OK | prefetchHydrate | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactive |
| `router/prefetch.js` | Import OK | createPrefetch | — |
| `router/RadixRouteTable.js` | Import OK | RadixRouteTable | — |
| `router/RouteBuilder.js` | Import OK | RouteBuilder, route | — |
| `router/RouteContext.js` | Import OK | RouteContext, createRouteContext, default | — |
| `router/RouteDefinition.js` | Import OK | RouteDefinition, compilePattern, normalizePath | — |
| `router/router.js` | Import OK | Link, _installNav, _installRouteSig, createRouter, navigate, preload, ssr, useParams, useQuery, useRoute, withTransitions | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `router/signals.js` | Import OK | _installRouteSig, useParams, useQuery, useRoute | — |
| `router/ssr.js` | Import OK | hydrate, serializeInitialMatch | — |
| `router/use-active.js` | Import OK | useActive | rawnodeReactiveEffect |
| `router/with-transitions-additive.js` | Import OK | attachPageTransitions | — |
| `router/with-transitions.js` | Import OK | attachPageTransitions, withTransitions | — |

## runtime

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `runtime/index.js` | Import OK | ReactiveError, ReactiveRuntime, RuntimeBuilder, RuntimeConfiguration, RuntimeErrorHandler, RuntimeRegistry, createReactiveRuntime, detectRuntimeCapabilities, reactiveError, runtime | — |
| `runtime/ReactiveRuntime.js` | Import OK | ReactiveRuntime, createReactiveRuntime, default | — |
| `runtime/RuntimeBuilder.js` | Import OK | RuntimeBuilder, runtime | — |
| `runtime/RuntimeCapabilities.js` | Import OK | detectRuntimeCapabilities | — |
| `runtime/RuntimeConfiguration.js` | Import OK | RuntimeConfiguration | — |
| `runtime/RuntimeError.js` | Import OK | ReactiveError, reactiveError | — |
| `runtime/RuntimeErrorHandler.js` | Import OK | RuntimeErrorHandler | — |
| `runtime/RuntimeRegistry.js` | Import OK | RuntimeRegistry | — |

## scheduler

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `scheduler/index.js` | Import OK | Scheduler, SchedulerLane, SchedulerTask | — |
| `scheduler/Scheduler.js` | Import OK | Scheduler, SchedulerLane, SchedulerTask, default | — |

## scripts

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `scripts/build.js` | Parsed; not executed | — | — |
| `scripts/generate.js` | Parsed; not executed | — | — |

## security

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `security/CspPolicy.js` | Import OK | CspPolicy | — |
| `security/DomSanitizer.js` | Import OK | DomSanitizer | — |
| `security/ImportPolicy.js` | Import OK | ImportPolicy | — |
| `security/index.js` | Import OK | CspPolicy, DomSanitizer, ImportPolicy, ReactiveSecurityPolicy, StateSanitizer, TrustedHtml, TrustedModule, TrustedStyle, TrustedUrl, UrlPolicy, isTrustedHtml, isTrustedModule, isTrustedStyle, isTrustedUrl | — |
| `security/ReactiveSecurityPolicy.js` | Import OK | ReactiveSecurityPolicy | — |
| `security/StateSanitizer.js` | Import OK | StateSanitizer | — |
| `security/TrustedValues.js` | Import OK | TrustedHtml, TrustedModule, TrustedStyle, TrustedUrl, isTrustedHtml, isTrustedModule, isTrustedStyle, isTrustedUrl | — |
| `security/UrlPolicy.js` | Import OK | UrlPolicy | — |

## src

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `src/routes.js` | Import OK | default, routes | — |

## ssr

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `ssr/App.js` | Import OK | App | — |
| `ssr/AssetCollector.js` | Import OK | AssetCollector | — |
| `ssr/hydrate.js` | Import OK | hydrate | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `ssr/hydrateState.js` | Import OK | hydrateState | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `ssr/index.js` | Import OK | AssetCollector, SsrRuntime, StateSerializer, hydrateState, renderToStream, renderToString, serializeState | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `ssr/inline-ssr.js` | Import OK | renderInlineToString | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveInline |
| `ssr/renderToString.js` | Import OK | renderToString | rawnodeReactiveEffect, __DX__, __DOMX__, RawNodeReactiveHTML, RawNodeReactiveInline |
| `ssr/serializeState.js` | Import OK | serializeState | rawnodeReactiveEffect, __DX__, __DOMX__ |
| `ssr/SsrRuntime.js` | Import OK | SsrRuntime, renderToStream, renderToString | — |
| `ssr/StateSerializer.js` | Import OK | StateSerializer | — |

## studio

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `studio/FrontendApplicationInspector.js` | Import OK | FrontendApplicationInspector, default | — |
| `studio/FrontendLifecycleInspector.js` | Import OK | FrontendLifecycleInspector, default | — |
| `studio/FrontendStudioRuntime.js` | Import OK | FrontendStudioRuntime, default | — |
| `studio/index.js` | Import OK | FrontendApplicationInspector, FrontendLifecycleInspector, FrontendStudioRuntime | — |

## testing

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `testing/createTestRuntime.js` | Import OK | createTestRuntime | — |
| `testing/FakeAssetLoader.js` | Import OK | FakeAssetLoader | — |
| `testing/FakeHistory.js` | Import OK | FakeHistory | — |
| `testing/FakeLiveConnection.js` | Import OK | FakeLiveConnection | — |
| `testing/FakeScheduler.js` | Import OK | FakeScheduler | — |
| `testing/index.js` | Import OK | FakeAssetLoader, FakeHistory, FakeLiveConnection, FakeScheduler, MemoryStorage, RuntimeRecorder, createTestRuntime | — |
| `testing/ReactiveComponentDomHarness.js` | Import OK | TestDocument, TestDocumentFragment, TestElement, TestMutationObserver, TestNode, createReactiveComponentDomHarness | — |
| `testing/RuntimeRecorder.js` | Import OK | RuntimeRecorder | — |

## tests

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `tests/compiler.test.js` | Parsed; not executed | — | — |
| `tests/contract/package-surface.test.js` | Parsed; not executed | — | — |
| `tests/enterprise/assets-router.test.js` | Parsed; not executed | — | — |
| `tests/enterprise/live.test.js` | Parsed; not executed | — | — |
| `tests/enterprise/runtime.test.js` | Parsed; not executed | — | — |
| `tests/framework.js` | Parsed; not executed | — | — |
| `tests/mvc-enterprise-core.test.js` | Parsed; not executed | — | — |
| `tests/regression/components.test.js` | Parsed; not executed | — | — |
| `tests/regression/configuration-ownership.test.js` | Parsed; not executed | — | — |
| `tests/regression/data-hydration.test.js` | Parsed; not executed | — | — |
| `tests/regression/engine-defaults.test.js` | Parsed; not executed | — | — |
| `tests/regression/enterprise-router.test.js` | Parsed; not executed | — | — |
| `tests/regression/head-compat.test.js` | Parsed; not executed | — | — |
| `tests/regression/isolation-bridge.test.js` | Parsed; not executed | — | — |
| `tests/regression/legacy-router.test.js` | Parsed; not executed | — | — |
| `tests/regression/legacy-socket.test.js` | Parsed; not executed | — | — |
| `tests/regression/package-helpers.test.js` | Parsed; not executed | — | — |
| `tests/regression/reactivity.test.js` | Parsed; not executed | — | — |
| `tests/regression/scheduler-lifecycle.test.js` | Parsed; not executed | — | — |
| `tests/regression/server-sanitizer.test.js` | Parsed; not executed | — | — |
| `tests/regression/ssr-assets.test.js` | Parsed; not executed | — | — |
| `tests/security/security-ssr.test.js` | Parsed; not executed | — | — |
| `tests/regression/graph-scope-readiness.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/live-adapter-hydration.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/live-connection-lifecycle.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/live-runtime-lifecycle.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/morph-control-state.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/navigation-cleanup.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/scope-reentrant-close.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/ssr-cleanup-readiness.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/storage-driver-lifecycle.test.js` | Native regression; see current test receipt | — | — |
| `tests/regression/web-component-props.test.js` | Native regression; see current test receipt | — | — |

## tools

| Module | Native import / parse result | Exported values | Added globals |
| --- | --- | --- | --- |
| `tools/build-manifest.js` | Parsed; not executed | — | — |
| `tools/check-declarations.js` | Parsed; not executed | — | — |
| `tools/check-exports.js` | Parsed; not executed | — | — |
| `tools/check-package-consumer.js` | Parsed; not executed | — | — |
| `tools/check-source-parser.js` | Parsed; not executed | — | — |
| `tools/check-source.js` | Parsed; not executed | — | — |
| `tools/check-types.js` | Parsed; not executed | — | — |
| `tools/check-zero-deps.js` | Parsed; not executed | — | — |
| `tools/doctor.js` | Parsed; not executed | — | — |
| `tools/reject-publish.js` | Parsed; not executed | — | — |
| `tools/run-tests.js` | Parsed; not executed | — | — |

