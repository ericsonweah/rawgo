# Notice and Provenance

`@rawnode/reactive` is owned by **FIRST PRINCIPLE LAB, LLC** (`https://firstprinciplelab.com`, `https://firstprinciplelab.org`), authored by **Ericson Weah** (`<ericson.weah@firstprinciplelab.org>`).

Licensed under the **Apache License, Version 2.0** (`Apache-2.0`). See [`LICENSE`](./LICENSE) for the full license text.

## Architecture and Runtime Closure

- **Zero External Dependencies**: `@rawnode/reactive` is implemented with 100% zero external npm dependencies (`dependencies`, `optionalDependencies`, `peerDependencies`, and `devDependencies` are empty). It uses only Node.js built-in modules on the server/CLI and standard Web platform APIs (vanilla JavaScript, CSS, and HTML) in browsers.
- **Side Effects & Compatibility**: Legacy compatibility entrypoints (`@rawnode/reactive/compat`, `@rawnode/reactive/legacy`) may install global bindings when explicitly invoked; `sideEffects: true` is declared conservatively in `package.json`, while narrow subpath imports (`@rawnode/reactive/reactivity`, `@rawnode/reactive/server`, `@rawnode/reactive/router`, etc.) remain side-effect free on import.
