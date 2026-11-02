import legacy, { createComponent, component, ReactiveComponent, defineReactiveComponent, ReactiveComponentRegistry, componentHtml, parseComponentProps } from '@rawnode/reactive/component';
import { page, PageDefinition } from '@rawnode/reactive/pages';
import { VanillaBlade, LegacyVanillaBlade, createLegacyStore, createStore, normalizeViewName, normalizeClientViewName } from '@rawnode/reactive/mvc/browser';
import { createReactiveRuntime, ComponentBuilder, definePage } from '@rawnode/reactive/server';
import { build } from '@rawnode/reactive/scripts/build.js';
import { generate } from '@rawnode/reactive/scripts/generate.js';
import { createWSClient } from '@rawnode/reactive/libs/ws/client.js';
import { configureSocket } from '@rawnode/reactive/libs/socket.js';
import { LIVE_PROTOCOL_VERSION, LiveRuntime, type LiveRuntimeOptions } from '@rawnode/reactive/live';

const protocolVersion: 2 = LIVE_PROTOCOL_VERSION;
const liveOptions: LiveRuntimeOptions = { closeTimeoutMs: 50, applicationExtension: true };
const liveRuntime = new LiveRuntime(liveOptions);
const shutdownBound: number = liveRuntime.closeTimeoutMs;
void [protocolVersion, shutdownBound];
// @ts-expect-error Shutdown bounds are numeric milliseconds.
new LiveRuntime({ closeTimeoutMs: '50' });

const Counter = component<{ count: number }>('counter', (props) => String(props.count));
const Card = createComponent<{ title: string }>({ template: (context) => context.props.title });
const fallback = legacy.createComponent({ template: () => 'loading' });
void [Counter, Card, fallback];

class ClassCounter extends ReactiveComponent<{ initial: number }, { count: number }> {
  state(props?: { initial: number }) { return { count: props?.initial ?? 0 }; }
  render() { return componentHtml(`<p>${this.context().state.count}</p>`); }
}
const registry = new ReactiveComponentRegistry();
registry.register('counter', ClassCounter);
registry.register('message', defineReactiveComponent({ state: { message: 'hello' }, render: () => 'ready' }));
registry.resolveService<string>('status', 'idle');
parseComponentProps('{"initial":1}');

const definition: PageDefinition = page('/ready').name('ready').policy(async () => true).build();
definePage(definition);
new ComponentBuilder('server-component').template('ready').build();
createReactiveRuntime({ server: true });

const engine = new VanillaBlade({ profile: 'strict' });
void engine.renderToString('<p>{{ count }}</p>', { count: 0 });
const oldEngine = new LegacyVanillaBlade();
void oldEngine.compile('<p>retained</p>');
createLegacyStore({ count: 0 });
createStore();
normalizeViewName('home');
normalizeClientViewName('home');

void build({ outDir: '/tmp/example-build' });
void generate({ outDir: '/tmp/example-site', routes: { '/': () => 'ready' }, template: '<div id="app"></div>' });
createWSClient({ url: 'ws://fixture.invalid', WebSocket, autoConnect: false });
configureSocket({ url: 'ws://fixture.invalid', WebSocket, autoConnect: false });

// The server entry must not advertise browser-only root symbols.
// @ts-expect-error hydrateBladeView is available from the browser/isomorphic entry, not server.
import { hydrateBladeView } from '@rawnode/reactive/server';
// @ts-expect-error enterprise ComponentDefinition is a distinct ./components API.
import { ComponentDefinition } from '@rawnode/reactive/component';
