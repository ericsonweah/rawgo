import test from 'node:test';
import assert from 'node:assert/strict';
import {RuntimeConfiguration} from '../../runtime/RuntimeConfiguration.js';
import {ComponentDefinition} from '../../components/ComponentDefinition.js';
import {deepFreeze as freezeMvc} from '../../core/MvcSupport.js';
test('configuration and component schemas do not freeze injected constructors or service instances',()=>{
 class Service { constructor(){this.closed=false;}close(){this.closed=true;} }
 const service=new Service();const validator=()=>true;
 new RuntimeConfiguration({custom:{service,validator}});
 new ComponentDefinition({props:{value:{type:Service,validate:validator}}});
 assert.equal(Object.isFrozen(Service),false);assert.equal(Object.isFrozen(Service.prototype),false);assert.equal(Object.isFrozen(service),false);assert.equal(Object.isFrozen(validator),false);service.close();assert.equal(service.closed,true);
});
test('MVC immutable data does not freeze regular expression match state',()=>{
 const regex=/x/g;freezeMvc({constraint:regex});assert.equal(regex.test('x'),true);
});
