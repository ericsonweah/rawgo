export class StudioCommandError extends Error{constructor(message,code='ERR_EDITOR_STUDIO_COMMAND'){super(message);this.name='StudioCommandError';this.code=code;}}
export class StudioCommandRegistry{
 #commands=new Map();
 register(command){if(!command||typeof command.id!=='string'||!command.id)throw new StudioCommandError('Command id is required.');if(typeof command.execute!=='function')throw new StudioCommandError(`Command "${command.id}" requires execute().`);if(this.#commands.has(command.id))throw new StudioCommandError(`Command "${command.id}" is already registered.`);this.#commands.set(command.id,Object.freeze({...command}));return()=>this.#commands.delete(command.id);}
 registerMany(commands){return commands.map((x)=>this.register(x));}
 get(id){return this.#commands.get(id)??null;}
 list({query='',context={}}={}){const needle=query.trim().toLowerCase();return[...this.#commands.values()].filter((x)=>!x.when||x.when(context)).filter((x)=>!needle||`${x.label??x.id} ${x.description??''} ${(x.keywords??[]).join(' ')}`.toLowerCase().includes(needle)).sort((a,b)=>(a.group??'').localeCompare(b.group??'')||(a.order??100)-(b.order??100)||(a.label??a.id).localeCompare(b.label??b.id));}
 async execute(id,context={},...args){const command=this.get(id);if(!command)throw new StudioCommandError(`Unknown command "${id}".`,'ERR_EDITOR_STUDIO_COMMAND_NOT_FOUND');if(command.when&&!command.when(context))throw new StudioCommandError(`Command "${id}" is unavailable.`,'ERR_EDITOR_STUDIO_COMMAND_UNAVAILABLE');return command.execute(context,...args);}
}
