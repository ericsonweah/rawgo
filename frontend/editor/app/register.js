'use strict';
export async function registerEditorDefinitions(registry) {
  const modules = import.meta.glob ? import.meta.glob('./definitions/*Client.js') : {};
  for (const load of Object.values(modules)) registry.register?.((await load()).default);
  return registry;
}
export default registerEditorDefinitions;
