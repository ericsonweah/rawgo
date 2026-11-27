# Publication and reproducibility

`@rawnode/reactive` **v2.1.0** is prepared for npm publication under the **Apache-2.0**
license (`FIRST PRINCIPLE LAB, LLC`, `Ericson Weah <ericson.weah@firstprinciplelab.org>`),
with `"publishConfig": { "access": "public" }` and zero external dependencies.
In accordance with the release workflow, no `npm publish` was executed during
qualification (`Publication performed: NO`).

To validate and reproduce the release artifact:

1. Use a supported Node.js runtime (`>=20.0.0`; verified across `20.0.0`, `20.20.2`, `22.12.0`, `24.21.0`, and `26.10.0`).
2. Run `npm run check`, `npm test`, `npm run build`, `npm run doctor`, and `npm run check:types`.
3. Pack with `npm pack --pack-destination <owned-dir>` (which runs `prepack`: `npm run build && npm test`).
4. Run `node tools/check-package-consumer.js <exact-tgz>` and retain its SHA-256.
   It installs the exact tarball via `npm install` into a clean external consumer project,
   verifies `MANIFEST.json` byte and SHA-256 integrity, and resolves all public entrypoints.
5. Run the View composition and native browser qualification suites against the exact
   packed `@rawnode/reactive` and `@rawnode/view` tarballs.
6. Verify `MANIFEST.json`, repeat-pack byte reproducibility, and original-source SHA-256 preservation.

The evidence ZIP contains original Reactive source, original adjacent View
contracts, updated candidate source, baseline failures, after-tests, review notes,
consumer/composition evidence, exact npm tarball and readable handoff. Hashes are
of exact files; transfer metadata is kept alongside the final local ZIP after
Library saves it. Byte verification belongs to the receiving executor.
