# Examples

From the source package root or an extracted package run `node examples/reactivity.mjs`,
`node examples/server.mjs`, and `node examples/mvc.mjs`. These resolve the package's
own canonical exports and use no network or dependencies. The browser example is
an ES module page intended for a host-owned static server; no server is started
by importing the package. The external native-browser harness serves this exact
packed example, checks its counter, and verifies pagehide cleanup. Engine-specific
receipts in the source bundle identify the tested archive and outcomes.

The full View recipe is in docs/VIEW-INTEROPERABILITY.md. Data/queue injection
recipes are in docs/DATA-HYDRATION.md. Native CLI helpers require explicit output
paths; invoke `node scripts/build.js --help` and `node scripts/generate.js --help`.
