import createRuntime, {signal,computed,effect,watch,watchSyncEffect,component,defineComponent,PageBuilder,PluginManager,AssetType,installLegacyGlobals,createRouter,FrontendStudioRuntime} from '@rawnode/reactive';
import * as server from '@rawnode/reactive/server';
import {RuntimeScope} from '@rawnode/reactive/lifecycle';
import {Scheduler} from '@rawnode/reactive/scheduler';
import {ReactiveComponent,createComponent,mount} from '@rawnode/reactive/component';
import {Controller,Model,Router,createStore} from '@rawnode/reactive/mvc';
import {VanillaBlade,LegacyVanillaBlade} from '@rawnode/reactive/mvc/browser';
import {Lexer,Parser} from '@rawnode/reactive/parser';
import {Compiler} from '@rawnode/reactive/compiler';
import {createBladeSsrRenderer} from '@rawnode/reactive/isomorphic/server';
import {hydrateBladeView} from '@rawnode/reactive/isomorphic/client';
import {Resource,PersistenceManager,HttpClient} from '@rawnode/reactive/data';
const count=signal(1,{registry:false});count.set(v=>v+1);const doubled=computed(()=>count()*2);const n:number=doubled();
const dispose=effect(()=>count());dispose();watch(count,(next,previous)=>{void next;void previous;});watchSyncEffect(cleanup=>cleanup(()=>{}));
const runtime=createRuntime({profile:'strict',assets:{document:null}});runtime.signal('x',{name:'test'});void runtime.close();
new Scheduler();new RuntimeScope();new FrontendStudioRuntime({runtime});
const ast=new Parser(new Lexer('<p>{{ title }}</p>').tokenize()).parse();new Compiler(ast).compile();
new Resource(async()=>1);new PersistenceManager();new HttpClient();
class Greeting extends ReactiveComponent {}
void [Greeting,createComponent,mount,Controller,Model,Router,createStore,VanillaBlade,LegacyVanillaBlade,PageBuilder,PluginManager,AssetType,component,defineComponent,createRouter,createBladeSsrRenderer,hydrateBladeView,installLegacyGlobals];
server.createReactiveRuntime();
// @ts-expect-error the server entry does not promise browser hydration exports
server.hydrateBladeView;
// @ts-expect-error signal setters preserve the value type
count.set('wrong');
void n;
